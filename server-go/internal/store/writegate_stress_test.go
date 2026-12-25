package store

import (
	"context"
	"database/sql"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// 写闸压力测试（一）：公共计量助手。
// 套件其余部分见同目录其余压测文件。

func percentileOf(xs []time.Duration, p float64) time.Duration {
	if len(xs) == 0 {
		return 0
	}
	sort.Slice(xs, func(i, j int) bool { return xs[i] < xs[j] })
	return xs[int(p/100*float64(len(xs)-1))]
}

func isBusyError(err error) bool {
	return err != nil && strings.Contains(strings.ToLower(err.Error()), "busy")
}

// writeSample 拆一次写事务的等待段（排队+取位+建连接+BEGIN IMMEDIATE）与执行段（语句+COMMIT）。
type writeSample struct {
	wait time.Duration
	txn  time.Duration
}

// timedWrite 计量一次 WithWrite；fn 未进入的失败不计样本。
func timedWrite(ctx context.Context, g *WriteGate, prio WritePriority, fn func(*sql.Conn) error) (writeSample, error) {
	start := time.Now()
	var entered time.Time
	err := g.WithWrite(ctx, prio, func(conn *sql.Conn) error {
		entered = time.Now()
		return fn(conn)
	})
	if entered.IsZero() {
		return writeSample{}, err
	}
	wait := entered.Sub(start)
	return writeSample{wait: wait, txn: time.Since(start) - wait}, err
}

// 同量行数「逐行一事务」与「整批一事务」的吞吐对照（批量事务建议的量化验证）。
func TestStressBatchVsSingleRowThroughput(t *testing.T) {
	if testing.Short() {
		t.Skip("压测在 -short 下跳过")
	}
	db, path := openTestDB(t)
	if _, err := db.Exec("CREATE TABLE IF NOT EXISTS sg_games(app_id INTEGER PRIMARY KEY, name TEXT, source_version INTEGER)"); err != nil {
		t.Fatal(err)
	}
	g := NewWriteGate(db, path)
	ctx := context.Background()
	const totalRows, batchRows = 2000, 200

	writeRows := func(lo, hi int) error {
		return g.WithWrite(ctx, PriorityBackground, func(conn *sql.Conn) error {
			for id := lo; id < hi; id++ {
				name := "game-" + strconv.Itoa(id)
				if _, e := conn.ExecContext(ctx, "INSERT INTO sg_games(app_id,name,source_version) VALUES(?,?,?)", id, name, id%7); e != nil {
					return e
				}
			}
			return nil
		})
	}

	measure := func(name string, batched bool) float64 {
		var txnDurs []time.Duration
		start := time.Now()
		if batched {
			for lo := 0; lo < totalRows; lo += batchRows {
				t0 := time.Now()
				// 整批模式用独立 id 段，避免与逐行模式已落库的行撞唯一约束
				if err := writeRows(100000+lo, 100000+min(lo+batchRows, totalRows)); err != nil {
					t.Fatalf("%s 批事务失败: %v", name, err)
				}
				txnDurs = append(txnDurs, time.Since(t0))
			}
		} else {
			for id := 0; id < totalRows; id++ {
				t0 := time.Now()
				if err := writeRows(id, id+1); err != nil {
					t.Fatalf("%s 逐行事务失败: %v", name, err)
				}
				txnDurs = append(txnDurs, time.Since(t0))
			}
		}
		rate := float64(totalRows) / time.Since(start).Seconds()
		t.Logf("%s：%.0f 行/秒，单事务耗时 P50=%v P95=%v", name, rate,
			percentileOf(txnDurs, 50), percentileOf(txnDurs, 95))
		return rate
	}

	rowRate := measure("逐行一事务", false)
	batchRate := measure("整批一事务", true)
	if batchRate < rowRate {
		t.Fatalf("整批吞吐 %.0f 行/秒低于逐行 %.0f 行/秒", batchRate, rowRate)
	}
	var count int64
	if err := db.QueryRow("SELECT COUNT(*) FROM sg_games").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 2*totalRows {
		t.Fatalf("落库 %d 行应为 %d", count, 2*totalRows)
	}
}

// 混合负载：8 路后台批量游戏全量 6 秒，期间 3 路交互（登记/改资料/关注）与 4 路读者并行：
// 交互写零失败零 BUSY、等待须远小于后台等待，读不受写阻塞，WAL 检查点正常收敛。
func TestStressMixedWorkloadInteractiveFirst(t *testing.T) {
	if testing.Short() {
		t.Skip("压测在 -short 下跳过")
	}
	db, path := openTestDB(t)
	if _, err := db.Exec("CREATE TABLE IF NOT EXISTS mg_games(app_id INTEGER PRIMARY KEY, name TEXT, source_version INTEGER)"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("CREATE TABLE IF NOT EXISTS mg_users(id INTEGER PRIMARY KEY, name TEXT UNIQUE, region TEXT NOT NULL DEFAULT '')"); err != nil {
		t.Fatal(err)
	}
	if _, execErr := db.Exec("CREATE TABLE IF NOT EXISTS mg_prefs(user_id INTEGER PRIMARY KEY REFERENCES mg_users(id), currency TEXT)"); execErr != nil {
		t.Fatal(execErr)
	}
	if _, err := db.Exec("CREATE TABLE IF NOT EXISTS mg_follows(user_id INTEGER REFERENCES mg_users(id), app_id INTEGER, PRIMARY KEY(user_id, app_id))"); err != nil {
		t.Fatal(err)
	}
	g := NewWriteGate(db, path)

	const (
		loadWindow       = 6 * time.Second
		bgWorkers        = 8
		batchRows        = 200
		interactiveUsers = 30 // 3 goroutine × 10 用户：登记+改资料+关注共 90 笔交互写
	)

	ctx, cancel := context.WithTimeout(context.Background(), loadWindow)
	defer cancel()

	var (
		bgRows, bgErrs, bgBusy atomic.Int64
		bgWaitDurs, bgTxnDurs  []time.Duration
		interErrs, interBusy   atomic.Int64
		interWaitDurs          []time.Duration
		interTxnDurs           []time.Duration
		readLatDurs            []time.Duration
		readErrs               atomic.Int64
		sampleMu               sync.Mutex
	)

	// 后台：批量 UPSERT 带来源版本守卫，单事务 200 行短批提交；
	// 批事务用不随窗截止的上下文（在途批次收尾后再停），保证行数对账精确。
	stopAt := time.Now().Add(loadWindow - 500*time.Millisecond)
	var bgWG sync.WaitGroup
	for w := 0; w < bgWorkers; w++ {
		bgWG.Add(1)
		go func(worker int) {
			defer bgWG.Done()
			appIDBase := 100000 * (worker + 1)
			seq := 0
			for time.Now().Before(stopAt) {
				lo, hi := seq*batchRows, (seq+1)*batchRows
				seq++
				sample, err := timedWrite(context.Background(), g, PriorityBackground, func(conn *sql.Conn) error {
					for id := lo; id < hi; id++ {
						gameName := "game-" + strconv.Itoa(worker) + "-" + strconv.Itoa(id)
						if _, e := conn.ExecContext(context.Background(),
							"INSERT INTO mg_games(app_id,name,source_version) VALUES(?,?,?) ON CONFLICT(app_id) DO UPDATE SET name=excluded.name, source_version=excluded.source_version WHERE excluded.source_version >= mg_games.source_version",
							appIDBase+id, gameName, id%1000); e != nil {
							return e
						}
					}
					return nil
				})
				if err != nil {
					if isBusyError(err) {
						bgBusy.Add(1)
					}
					if ctx.Err() == nil {
						bgErrs.Add(1)
						t.Errorf("后台批事务失败: %v", err)
					}
					return
				}
				bgRows.Add(batchRows)
				sampleMu.Lock()
				bgWaitDurs = append(bgWaitDurs, sample.wait)
				bgTxnDurs = append(bgTxnDurs, sample.txn)
				sampleMu.Unlock()
			}
		}(w)
	}

	// 交互：登记（用户+偏好+关注一事务）、资料修改、关注，全程与后台满载并行。
	registered := make([]int64, interactiveUsers)
	pause := func(idx int) { time.Sleep(time.Duration(120+70*(idx%3)) * time.Millisecond) }
	record := func(s writeSample, waits, txns *[]time.Duration) {
		sampleMu.Lock()
		*waits = append(*waits, s.wait)
		*txns = append(*txns, s.txn)
		sampleMu.Unlock()
	}
	var interWG sync.WaitGroup
	for w := 0; w < 3; w++ {
		interWG.Add(1)
		go func(worker int) {
			defer interWG.Done()
			bg := context.Background()
			for i := 0; i < 10; i++ {
				idx := worker*10 + i
				userName := "user-" + strconv.Itoa(idx)
				var uid int64
				sample, err := timedWrite(bg, g, PriorityInteractive, func(conn *sql.Conn) error {
					if _, e := conn.ExecContext(bg, "INSERT INTO mg_users(name) VALUES(?)", userName); e != nil {
						return e
					}
					if e := conn.QueryRowContext(bg, "SELECT last_insert_rowid()").Scan(&uid); e != nil {
						return e
					}
					if _, e := conn.ExecContext(bg, "INSERT INTO mg_prefs(user_id,currency) VALUES(?,?)", uid, "CNY"); e != nil {
						return e
					}
					if _, e := conn.ExecContext(bg, "INSERT INTO mg_follows(user_id,app_id) VALUES(?,?)", uid, 570+i); e != nil {
						return e
					}
					return nil
				})
				if err != nil {
					interErrs.Add(1)
					if isBusyError(err) {
						interBusy.Add(1)
					}
					t.Errorf("账号登记失败: %v", err)
					return
				}
				registered[idx] = uid
				record(sample, &interWaitDurs, &interTxnDurs)
				pause(idx)
				sample, err = timedWrite(bg, g, PriorityInteractive, func(conn *sql.Conn) error {
					_, e := conn.ExecContext(bg, "UPDATE mg_users SET region=? WHERE id=?", "cn", uid)
					return e
				})
				if err != nil {
					interErrs.Add(1)
					if isBusyError(err) {
						interBusy.Add(1)
					}
					t.Errorf("资料修改失败: %v", err)
					return
				}
				record(sample, &interWaitDurs, &interTxnDurs)
				pause(idx)
				sample, err = timedWrite(bg, g, PriorityInteractive, func(conn *sql.Conn) error {
					_, e := conn.ExecContext(bg, "INSERT OR IGNORE INTO mg_follows(user_id,app_id) VALUES(?,?)", uid, 570+100+i)
					return e
				})
				if err != nil {
					interErrs.Add(1)
					if isBusyError(err) {
						interBusy.Add(1)
					}
					t.Errorf("关注失败: %v", err)
					return
				}
				record(sample, &interWaitDurs, &interTxnDurs)
				pause(idx)
			}
		}(w)
	}

	// 读负载：WAL 下读写并行，读延迟独立计量。
	var readWG sync.WaitGroup
	for r := 0; r < 4; r++ {
		readWG.Add(1)
		go func() {
			defer readWG.Done()
			for ctx.Err() == nil {
				t0 := time.Now()
				var n int64
				if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM mg_games").Scan(&n); err != nil {
					if ctx.Err() == nil {
						readErrs.Add(1)
						t.Errorf("读查询失败: %v", err)
					}
					return
				}
				if err := db.QueryRowContext(ctx, "SELECT name FROM mg_games WHERE app_id=?", 100001).Scan(new(string)); err != nil && err != sql.ErrNoRows {
					if ctx.Err() == nil {
						readErrs.Add(1)
						t.Errorf("读查询失败: %v", err)
					}
					return
				}
				sampleMu.Lock()
				readLatDurs = append(readLatDurs, time.Since(t0))
				sampleMu.Unlock()
			}
		}()
	}

	// 观测：队列深度、写者位占用率、WAL 高水位采样。
	stopSample := make(chan struct{})
	sampleDone := make(chan struct{})
	var maxWaitingI, maxWaitingB, busySamples, totalSamples int
	var maxWAL int64
	go func() {
		defer close(sampleDone)
		ticker := time.NewTicker(50 * time.Millisecond)
		defer ticker.Stop()
		walTicker := time.NewTicker(500 * time.Millisecond)
		defer walTicker.Stop()
		for {
			select {
			case <-stopSample:
				return
			case <-ticker.C:
				snap := g.Diagnostics(context.Background())
				if snap == nil {
					continue
				}
				totalSamples++
				if v, _ := snap["busy"].(bool); v {
					busySamples++
				}
				if v, ok := snap["waiting_interactive"].(int); ok && v > maxWaitingI {
					maxWaitingI = v
				}
				if v, ok := snap["waiting_background"].(int); ok && v > maxWaitingB {
					maxWaitingB = v
				}
			case <-walTicker.C:
				if size, err := walSize(path + "-wal"); err == nil && size > maxWAL {
					maxWAL = size
				}
			}
		}
	}()

	bgWG.Wait()
	interWG.Wait()
	readWG.Wait()
	close(stopSample)
	<-sampleDone
	cancel()

	sampleMu.Lock()
	interWaitP50, interWaitP95 := percentileOf(interWaitDurs, 50), percentileOf(interWaitDurs, 95)
	interTxnP95 := percentileOf(interTxnDurs, 95)
	bgWaitP50, bgWaitP95 := percentileOf(bgWaitDurs, 50), percentileOf(bgWaitDurs, 95)
	bgTxnP50, bgTxnP95 := percentileOf(bgTxnDurs, 50), percentileOf(bgTxnDurs, 95)
	readP50, readP95 := percentileOf(readLatDurs, 50), percentileOf(readLatDurs, 95)
	readSamples := len(readLatDurs)
	sampleMu.Unlock()

	t.Logf("交互写 %d 笔：等待 P50=%v P95=%v，执行+提交 P95=%v，失败 %d，BUSY %d",
		len(interWaitDurs), interWaitP50, interWaitP95, interTxnP95, interErrs.Load(), interBusy.Load())
	t.Logf("后台批写 %d 行（%.0f 行/秒）：等待 P50=%v P95=%v，事务 P50=%v P95=%v，失败 %d，BUSY %d",
		bgRows.Load(), float64(bgRows.Load())/loadWindow.Seconds(), bgWaitP50, bgWaitP95, bgTxnP50, bgTxnP95,
		bgErrs.Load(), bgBusy.Load())
	t.Logf("读查询 %d 次：P50=%v P95=%v，失败 %d", readSamples, readP50, readP95, readErrs.Load())
	t.Logf("队列深度峰值：交互 %d / 后台 %d；写者位占用 %.0f%%；WAL 高水位 %.1f MB",
		maxWaitingI, maxWaitingB, 100*float64(busySamples)/float64(max(1, totalSamples)), float64(maxWAL)/1e6)

	if bgErrs.Load() != 0 || interErrs.Load() != 0 {
		t.Fatalf("写入失败：后台 %d 笔，交互 %d 笔", bgErrs.Load(), interErrs.Load())
	}
	if busy := bgBusy.Load() + interBusy.Load(); busy != 0 {
		t.Fatalf("出现 SQLITE_BUSY %d 次", busy)
	}
	if interWaitP95 >= 2*time.Second {
		t.Fatalf("交互写等待 P95=%v 超过 2s，用户操作被后台批量写入阻塞", interWaitP95)
	}
	if bgTxnP95 >= 2*time.Second {
		t.Fatalf("后台批量事务执行 P95=%v 超过 2s，单事务过长", bgTxnP95)
	}
	minBgRows := int64(10000)
	if raceDetector {
		minBgRows = 3000
	}
	if bgRows.Load() < minBgRows {
		t.Fatalf("6 秒仅批量写入 %d 行，吞吐异常（阈值 %d）", bgRows.Load(), minBgRows)
	}
	if readErrs.Load() != 0 {
		t.Fatalf("读负载失败 %d 次", readErrs.Load())
	}

	// 落库完整性对账：后台行数、登记用户、偏好、关注、资料修改数逐项核对。
	var games, users, prefs, follows, edited int64
	if err := db.QueryRow("SELECT COUNT(*) FROM mg_games").Scan(&games); err != nil || games != bgRows.Load() {
		t.Fatalf("games 对账失败: count=%d err=%v bgRows=%d", games, err, bgRows.Load())
	}
	if err := db.QueryRow("SELECT COUNT(*) FROM mg_users").Scan(&users); err != nil || users != interactiveUsers {
		t.Fatalf("users 对账失败: count=%d err=%v", users, err)
	}
	if err := db.QueryRow("SELECT COUNT(*) FROM mg_prefs").Scan(&prefs); err != nil || prefs != interactiveUsers {
		t.Fatalf("prefs 对账失败: count=%d err=%v", prefs, err)
	}
	if err := db.QueryRow("SELECT COUNT(*) FROM mg_follows").Scan(&follows); err != nil || follows != 2*interactiveUsers {
		t.Fatalf("follows 对账失败: count=%d err=%v", follows, err)
	}
	if err := db.QueryRow("SELECT COUNT(*) FROM mg_users WHERE region<>''").Scan(&edited); err != nil || edited != interactiveUsers {
		t.Fatalf("资料修改对账失败: count=%d err=%v", edited, err)
	}
	_ = registered

	walBefore, err := walSize(path + "-wal")
	if err != nil {
		t.Fatal(err)
	}
	result, err := g.TruncateWAL(context.Background(), path)
	if err != nil {
		t.Fatalf("WAL 检查点失败: %v", err)
	}
	walAfter, _ := result["afterBytes"].(int64)
	stillBusy, _ := result["busy"].(bool)
	t.Logf("WAL 检查点：截断前 %.1f MB → 截断后 %.1f MB（busy=%v）",
		float64(walBefore)/1e6, float64(walAfter)/1e6, stillBusy)
	if stillBusy || walAfter > 1<<20 {
		t.Fatalf("检查点未收敛：busy=%v afterBytes=%d", stillBusy, walAfter)
	}
}

// 带间隔的交互写入期间，后台批量写仍须取得进度。
func TestStressBackgroundProgressUnderInteractiveLoad(t *testing.T) {
	if testing.Short() {
		t.Skip("压测在 -short 下跳过")
	}
	db, path := openTestDB(t)
	if _, err := db.Exec("CREATE TABLE IF NOT EXISTS fl_counter(n INTEGER)"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("CREATE TABLE IF NOT EXISTS fl_bg(id INTEGER PRIMARY KEY, n INTEGER)"); err != nil {
		t.Fatal(err)
	}
	g := NewWriteGate(db, path)
	ctx := context.Background()

	const window = 3 * time.Second
	deadline := time.Now().Add(window)
	var interactiveOps, bgBatches atomic.Int64

	var wg sync.WaitGroup
	for w := 0; w < 4; w++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for time.Now().Before(deadline) {
				if _, err := timedWrite(ctx, g, PriorityInteractive, func(conn *sql.Conn) error {
					_, e := conn.ExecContext(ctx, "INSERT INTO fl_counter(n) VALUES(1)")
					return e
				}); err != nil {
					t.Errorf("交互写失败: %v", err)
					return
				}
				interactiveOps.Add(1)
				time.Sleep(time.Duration(2+worker%3) * time.Millisecond)
			}
		}(w)
	}
	for w := 0; w < 2; w++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			seq := 0
			for time.Now().Before(deadline) {
				lo := worker*10000000 + seq*100
				seq++
				if _, err := timedWrite(ctx, g, PriorityBackground, func(conn *sql.Conn) error {
					for i := 0; i < 100; i++ {
						if _, e := conn.ExecContext(ctx, "INSERT INTO fl_bg(id,n) VALUES(?,?)", lo+i, i); e != nil {
							return e
						}
					}
					return nil
				}); err != nil {
					t.Errorf("后台批事务失败: %v", err)
					return
				}
				bgBatches.Add(1)
			}
		}(w)
	}
	wg.Wait()

	t.Logf("3 秒交互并发 %d 笔（间隔节拍），后台完成 %d 个 100 行批次（%.0f 行/秒）",
		interactiveOps.Load(), bgBatches.Load(), float64(bgBatches.Load()*100)/window.Seconds())
	if bgBatches.Load() < 10 {
		t.Fatalf("交互并发期间后台仅完成 %d 批，后台饥饿", bgBatches.Load())
	}
}

// 极限交互洪水：紧循环交互满压下，加权轮转保证后台仍持续推进（份额下界 1/(burst+1) 的授权换算）。
func TestStressBackgroundProgressUnderExtremeFlood(t *testing.T) {
	if testing.Short() {
		t.Skip("压测在 -short 下跳过")
	}
	db, path := openTestDB(t)
	if _, err := db.Exec("CREATE TABLE IF NOT EXISTS fl_counter(n INTEGER)"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("CREATE TABLE IF NOT EXISTS fl_bg(id INTEGER PRIMARY KEY, n INTEGER)"); err != nil {
		t.Fatal(err)
	}
	g := NewWriteGate(db, path)
	ctx := context.Background()

	const window = 3 * time.Second
	deadline := time.Now().Add(window)
	var interactiveOps, bgBatches atomic.Int64

	var wg sync.WaitGroup
	for w := 0; w < 4; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for time.Now().Before(deadline) {
				if _, err := timedWrite(ctx, g, PriorityInteractive, func(conn *sql.Conn) error {
					_, e := conn.ExecContext(ctx, "INSERT INTO fl_counter(n) VALUES(1)")
					return e
				}); err != nil {
					t.Errorf("交互写失败: %v", err)
					return
				}
				interactiveOps.Add(1)
			}
		}()
	}
	for w := 0; w < 2; w++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			seq := 0
			for time.Now().Before(deadline) {
				lo := worker*10000000 + seq*100
				seq++
				if _, err := timedWrite(ctx, g, PriorityBackground, func(conn *sql.Conn) error {
					for i := 0; i < 100; i++ {
						if _, e := conn.ExecContext(ctx, "INSERT INTO fl_bg(id,n) VALUES(?,?)", lo+i, i); e != nil {
							return e
						}
					}
					return nil
				}); err != nil {
					t.Errorf("后台批事务失败: %v", err)
					return
				}
				bgBatches.Add(1)
			}
		}(w)
	}
	wg.Wait()

	t.Logf("极限洪水：3 秒交互 %d 笔，后台完成 %d 个 100 行批次（%.0f 行/秒）——加权轮转下的后台份额",
		interactiveOps.Load(), bgBatches.Load(), float64(bgBatches.Load()*100)/window.Seconds())
	minBatches := int64(100)
	if raceDetector {
		minBatches = 50
	}
	if bgBatches.Load() < minBatches {
		t.Fatalf("交互洪水期间后台仅完成 %d 批（要求 ≥%d），防饿死份额未达成", bgBatches.Load(), minBatches)
	}
}
