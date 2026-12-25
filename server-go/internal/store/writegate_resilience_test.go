package store

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// 故障注入与持久性韧性测试：FULL/NORMAL 提交代价对照、长读持锁下的 WAL 增长与回收。
// 全部 SQL 为单行字面量直调 + 参数绑定。

// openWithSync 以指定 synchronous 档位打开独立连接池（对照实验用）。
func openWithSync(t *testing.T, path, mode string) *sql.DB {
	t.Helper()
	abs, err := filepath.Abs(path)
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.ToSlash(abs)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	uri := url.URL{Scheme: "file", Path: p}
	q := url.Values{}
	for _, pragma := range []string{
		"busy_timeout(60000)", "journal_mode(WAL)", "synchronous(" + mode + ")",
		"journal_size_limit(67108864)", "foreign_keys(ON)", "cache_size(-262144)",
		"mmap_size(0)", "temp_store(MEMORY)",
	} {
		q.Add("_pragma", pragma)
	}
	db, err := sql.Open("sqlite", uri.String()+"?"+q.Encode())
	if err != nil {
		t.Fatal(err)
	}
	if err := db.PingContext(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

// FULL 与 NORMAL 的提交吞吐对照：同量独立小事务逐笔提交。
func TestStressSyncFullVsNormalCommitRate(t *testing.T) {
	if testing.Short() {
		t.Skip("压测在 -short 下跳过")
	}
	ctx := context.Background()
	result := map[string]float64{}
	for _, mode := range []string{"FULL", "NORMAL"} {
		db, path := openTestDB(t)
		if _, err := db.Exec("CREATE TABLE sc(id INTEGER PRIMARY KEY, v TEXT)"); err != nil {
			t.Fatal(err)
		}
		gateDB := openWithSync(t, path, mode)
		g := NewWriteGate(gateDB, path)
		const rounds = 1500
		start := time.Now()
		for i := 0; i < rounds; i++ {
			v := "value-" + fmt.Sprint(i)
			if err := g.WithWrite(ctx, PriorityBackground, func(conn *sql.Conn) error {
				_, e := conn.ExecContext(ctx, "INSERT INTO sc(id,v) VALUES(?,?)", i, v)
				return e
			}); err != nil {
				t.Fatalf("%s 提交失败: %v", mode, err)
			}
		}
		rate := float64(rounds) / time.Since(start).Seconds()
		result[mode] = rate
		t.Logf("synchronous=%s：%.0f 笔独立事务/秒", mode, rate)
	}
	t.Logf("FULL/NORMAL 吞吐比：%.2f", result["FULL"]/result["NORMAL"])
}

// 长读持锁：读事务长期不关会阻止检查点推进、WAL 持续增长；读事务关闭并截断后收敛。
func TestLongReadHoldsWALGrowth(t *testing.T) {
	if testing.Short() {
		t.Skip("压测在 -short 下跳过")
	}
	db, path := openTestDB(t)
	if _, err := db.Exec("CREATE TABLE lr(id INTEGER PRIMARY KEY, v TEXT)"); err != nil {
		t.Fatal(err)
	}
	g := NewWriteGate(db, path)
	ctx := context.Background()

	// 先产生一批 WAL 帧，读者再开读事务才能把 read-mark 钉在当前尾部——
	// 快照开在空库上的挂起读事务 read-mark=0，不阻止 WAL 重置（SQLite 机制，非缺陷）。
	if err := g.WithWrite(ctx, PriorityBackground, func(conn *sql.Conn) error {
		for i := 0; i < 2000; i++ {
			if _, e := conn.ExecContext(ctx, "INSERT INTO lr(id,v) VALUES(?,?)", i, "pin"); e != nil {
				return e
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	readerConn, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer readerConn.Close()
	if _, err := readerConn.ExecContext(ctx, "BEGIN"); err != nil {
		t.Fatal(err)
	}
	if _, err := readerConn.ExecContext(ctx, "SELECT count(*) FROM lr"); err != nil {
		t.Fatal(err)
	}

	var written atomic.Int64
	var wg sync.WaitGroup
	deadline := time.Now().Add(4 * time.Second)
	wg.Add(1)
	go func() {
		defer wg.Done()
		seq := 2
		for time.Now().Before(deadline) {
			seq++
			if err := g.WithWrite(ctx, PriorityBackground, func(conn *sql.Conn) error {
				for i := 0; i < 200; i++ {
					if _, e := conn.ExecContext(ctx, "INSERT INTO lr(id,v) VALUES(?,?)", seq*1000+i, "row"); e != nil {
						return e
					}
				}
				return nil
			}); err != nil {
				t.Errorf("长读期间写入失败: %v", err)
				return
			}
			written.Add(200)
			if seq%100 == 0 {
				size, _ := walSize(path + "-wal")
				t.Logf("batch=%d rows=%d wal=%.1fMB", seq, written.Load(), float64(size)/1e6)
			}
		}
	}()
	wg.Wait()

	during, err := walSize(path + "-wal")
	if err != nil {
		t.Fatal(err)
	}
	if entries, derr := os.ReadDir(filepath.Dir(path)); derr == nil {
		for _, ent := range entries {
			if info, ierr := ent.Info(); ierr == nil {
				t.Logf("dir: %s size=%d", ent.Name(), info.Size())
			}
		}
	}
	if during <= 0 {
		t.Fatalf("长读持锁期间 WAL 未增长（%d 字节），检查点应被读事务阻止", during)
	}
	t.Logf("长读持锁 4 秒写入 %d 行，WAL 增至 %.1f MB（读事务阻止检查点推进）",
		written.Load(), float64(during)/1e6)

	if _, err := readerConn.ExecContext(context.Background(), "ROLLBACK"); err != nil {
		t.Fatal(err)
	}
	if _, err := g.TruncateWAL(context.Background(), path); err != nil {
		t.Fatalf("读事务释放后截断检查点失败: %v", err)
	}
	after, err := walSize(path + "-wal")
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("读事务释放并截断后 WAL %.1f MB", float64(after)/1e6)
	if after > 1<<20 {
		t.Fatalf("读事务释放后 WAL 未收敛：after=%d", after)
	}
}

// WAL 自修剪看门狗：读者钉住使 WAL 超阈值增长，读者释放后（无新提交、无自动检查点机会）
// 看门狗须在自己的周期内把 WAL 收敛回阈值内。
func TestWALTrimWatchdogTrimsAfterReaderRelease(t *testing.T) {
	if testing.Short() {
		t.Skip("压测在 -short 下跳过")
	}
	db, path := openTestDB(t)
	if _, err := db.Exec("CREATE TABLE wt(id INTEGER PRIMARY KEY, v TEXT)"); err != nil {
		t.Fatal(err)
	}
	g := newWriteGate(db, path, 4<<20, 300*time.Millisecond)
	t.Cleanup(g.Close)
	ctx := context.Background()

	payload := strings.Repeat("x", 300)
	batchSeq := 0
	writeBatches := func(batches int) {
		for i := 0; i < batches; i++ {
			seq := batchSeq
			batchSeq++
			if err := g.WithWrite(ctx, PriorityBackground, func(conn *sql.Conn) error {
				for j := 0; j < 200; j++ {
					if _, e := conn.ExecContext(ctx, "INSERT INTO wt(id,v) VALUES(?,?)", seq*1000+j, payload); e != nil {
						return e
					}
				}
				return nil
			}); err != nil {
				t.Fatalf("看门狗测试写入失败: %v", err)
			}
		}
	}

	// 阶段一：读者钉住 + 写满 20MB（自动检查点被读者阻止，WAL 只能涨）
	pinConn, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	writeBatches(10)
	if _, err := pinConn.ExecContext(ctx, "BEGIN"); err != nil {
		t.Fatal(err)
	}
	if _, err := pinConn.ExecContext(ctx, "SELECT count(*) FROM wt"); err != nil {
		t.Fatal(err)
	}
	writeBatches(340)
	pinned, err := walSize(path + "-wal")
	if err != nil {
		t.Fatal(err)
	}
	if pinned <= g.walTrimThreshold {
		t.Fatalf("读者钉住期间 WAL 未超阈值：%.1f MB", float64(pinned)/1e6)
	}
	t.Logf("读者钉住期间 WAL %.1f MB（阈值 %d MB）", float64(pinned)/1e6, g.walTrimThreshold>>20)

	// 阶段二：读者释放，不再有任何提交（自动检查点无机可乘），等看门狗收敛
	if _, err := pinConn.ExecContext(context.Background(), "ROLLBACK"); err != nil {
		t.Fatal(err)
	}
	pinConn.Close()
	deadline := time.Now().Add(3 * time.Second)
	var after int64
	for {
		after, err = walSize(path + "-wal")
		if err != nil {
			t.Fatal(err)
		}
		if after <= g.walTrimThreshold {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("看门狗未在期限内收敛 WAL：%.1f MB", float64(after)/1e6)
		}
		time.Sleep(200 * time.Millisecond)
	}
	t.Logf("看门狗收敛后 WAL %.1f MB", float64(after)/1e6)
}
