package history

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"holdexar/server-go/internal/derived"
	"holdexar/server-go/internal/settings"
	"holdexar/server-go/internal/store"
	"holdexar/server-go/internal/timeutil"
)

// 任务与覆盖两本账本（价格历史数据中心）。
// 任务 = 采集批次生命周期；覆盖 = 每条价格序列的证据与完整性状态。

const (
	StatePending      = "pending"
	StateRunning      = "running"
	StatePartial      = "partial"
	StateCompleted    = "completed"
	StateRetryPending = "retry_pending"
	StateFailed       = "failed"
)

const (
	KindFirstFetch   = "first_fetch"
	KindIncremental  = "incremental"
	KindGapBackfill  = "gap_backfill"
	KindNameBackfill = "name_backfill"
	SourceEngineName = "external-history"
)

// 失败退避：失败类重试统一等 5 分钟窗（引擎进度档已留存，窗口只防空转刷库）；
// 续传类（partial）立即续；失败达到上限进入终态。
const (
	retryDelay     = 5 * time.Minute
	maxTaskRetries = 3
)

type Task struct {
	ID           int64
	DedupKey     string
	Source       string
	Kind         string
	ScopeJSON    string
	State        string
	Priority     int
	BatchesDone  int
	BatchesTotal int
	RowsStored   int
	Checkpoint   string
	Retries      int
	LastError    string
	CreatedAt    string
	StartedAt    string
	UpdatedAt    string
	FinishedAt   string
}

func (t Task) automatic() bool {
	return t.Priority != 0 && t.Kind != KindNameBackfill
}

const automaticKey = "history.automatic"

func (s *Service) automaticEnabled(ctx context.Context) (bool, error) {
	return settings.ReadBool(ctx, s.db, automaticKey, true)
}

func (s *Service) setAutomatic(ctx context.Context, enabled bool) error {
	s.tickMu.Lock()
	defer s.tickMu.Unlock()
	if err := s.gate.WithWrite(ctx, store.PriorityInteractive, func(conn *sql.Conn) error {
		return settings.WriteValue(ctx, conn, automaticKey, enabled)
	}); err != nil {
		return err
	}
	if !enabled && s.stopAutomatic != nil {
		s.stopAutomatic()
	}
	if enabled {
		if _, err := s.CollectUncovered(s.life); err != nil {
			s.log("监控池历史缺口扫描未完成：%v", err)
		}
	}
	s.wakePending()
	return nil
}

type Coverage struct {
	AppID      int64
	Region     string
	Product    string
	Source     string
	Earliest   string
	Latest     string
	State      string
	Evidence   string
	LastRunAt  string
	LastResult string
}

const CoverageUnknown = "unknown"
const CoveragePartial = "partial"
const CoverageComplete = "complete"

func stamp(t time.Time) string { return timeutil.FormatSec(t) }

func (s *Service) stampNow() string { return stamp(s.now()) }

type rowScanner interface{ Scan(...any) error }

const taskCols = `id,dedup_key,source,kind,scope_json,state,priority,batches_done,batches_total,rows_stored,
	COALESCE(checkpoint_json,''),COALESCE(retries,0),COALESCE(last_error,''),
	COALESCE(CAST(created_at AS TEXT),''),COALESCE(CAST(started_at AS TEXT),''),
	COALESCE(CAST(updated_at AS TEXT),''),COALESCE(CAST(finished_at AS TEXT),'')`

func scanTask(row rowScanner) (Task, error) {
	var t Task
	e := row.Scan(&t.ID, &t.DedupKey, &t.Source, &t.Kind, &t.ScopeJSON, &t.State, &t.Priority,
		&t.BatchesDone, &t.BatchesTotal, &t.RowsStored, &t.Checkpoint, &t.Retries, &t.LastError,
		&t.CreatedAt, &t.StartedAt, &t.UpdatedAt, &t.FinishedAt)
	return t, e
}

// CreateTask 活跃去重键冲突时返回既有任务（复用，不重复创建）。
// 活跃唯一索引（ux_history_tasks_active）兜底并发竞态。
func (s *Service) CreateTask(ctx context.Context, dedupKey, kind string, scopeJSON string, priority int) (Task, bool, error) {
	key := SourceEngineName + ":" + kind + ":" + dedupKey
	now := s.stampNow()
	var t Task
	created := false
	e := s.gate.WithWrite(ctx, store.PriorityBackground, func(conn *sql.Conn) error {
		active := `SELECT ` + taskCols + ` FROM history_tasks WHERE dedup_key=? AND state IN ('pending','running','partial','retry_pending') ORDER BY id DESC LIMIT 1`
		found, e := scanTask(conn.QueryRowContext(ctx, active, key))
		if e == nil {
			t = found
			return nil
		}
		if !errors.Is(e, sql.ErrNoRows) {
			return e
		}
		ins, e := conn.ExecContext(ctx, `INSERT INTO history_tasks(dedup_key,source,kind,scope_json,state,priority,batches_total,created_at,updated_at)
			VALUES(?,?,?,?,?,?,1,?,?)`,
			key, SourceEngineName, kind, scopeJSON, StatePending, priority, now, now)
		if e != nil {
			// 并发撞活跃唯一索引 → 读回既有任务视为复用
			if strings.Contains(e.Error(), "ux_history_tasks_active") || strings.Contains(e.Error(), "UNIQUE constraint failed") {
				found2, e2 := scanTask(conn.QueryRowContext(ctx, active, key))
				if e2 == nil {
					t = found2
					return nil
				}
			}
			return e
		}
		id, _ := ins.LastInsertId()
		created = true
		t, e = scanTask(conn.QueryRowContext(ctx, `SELECT `+taskCols+` FROM history_tasks WHERE id=?`, id))
		return e
	})
	if e != nil {
		return Task{}, false, e
	}
	return t, created, nil
}

// Settle 终态落账：completed（含零有效数据，由覆盖账本记证据，不无限重试）；
// partial → retry_pending 立即续传；failed → retry_pending 按退避窗重试，达上限后终态失败。
func (s *Service) Settle(ctx context.Context, id int64, state string, rowsStored int, lastErr string) error {
	return s.gate.WithWrite(ctx, store.PriorityBackground, func(conn *sql.Conn) error {
		now := s.stampNow()
		switch state {
		case StateCompleted:
			_, e := conn.ExecContext(ctx, `UPDATE history_tasks SET state=?,rows_stored=?,last_error=?,finished_at=?,updated_at=? WHERE id=?`,
				StateCompleted, rowsStored, nullIfEmpty(lastErr), now, now, id)
			return e
		case StatePartial:
			_, e := conn.ExecContext(ctx, `UPDATE history_tasks SET state=?,rows_stored=?,retries=retries+1,last_error=?,updated_at=? WHERE id=?`,
				StateRetryPending, rowsStored, "PARTIAL:"+lastErr, now, id)
			return e
		default:
			var retries int
			if e := conn.QueryRowContext(ctx, `SELECT COALESCE(retries,0) FROM history_tasks WHERE id=?`, id).Scan(&retries); e != nil {
				if errors.Is(e, sql.ErrNoRows) {
					return nil
				}
				return e
			}
			if retries+1 >= maxTaskRetries {
				_, e := conn.ExecContext(ctx, `UPDATE history_tasks SET state=?,rows_stored=?,retries=retries+1,last_error=?,finished_at=?,updated_at=? WHERE id=?`,
					StateFailed, rowsStored, nullIfEmpty(lastErr), now, now, id)
				return e
			}
			_, e := conn.ExecContext(ctx, `UPDATE history_tasks SET state=?,rows_stored=?,retries=retries+1,last_error=?,updated_at=? WHERE id=?`,
				StateRetryPending, rowsStored, "FAILED:"+lastErr, now, id)
			return e
		}
	})
}

// ResumeStale 启动恢复：将进程中断遗留的 running/partial 重置为 retry_pending，依赖外部程序按进度续跑。
func (s *Service) ResumeStale(ctx context.Context) (int64, error) {
	enabled, err := s.automaticEnabled(ctx)
	if err != nil {
		return 0, err
	}
	var n int64
	e := s.gate.WithWrite(ctx, store.PriorityBackground, func(conn *sql.Conn) error {
		res, e := conn.ExecContext(ctx, `UPDATE history_tasks SET state=?,updated_at=? WHERE state IN ('running','partial')
			AND (? OR priority=0 OR kind=?)`, StateRetryPending, s.stampNow(), enabled, KindNameBackfill)
		if e != nil {
			return e
		}
		n, _ = res.RowsAffected()
		return nil
	})
	return n, e
}

// ListTasks 任务页/前端读取（updated_at 倒序）。
func (s *Service) ListTasks(ctx context.Context, limit int) ([]Task, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	q := `SELECT ` + taskCols + ` FROM history_tasks WHERE COALESCE(kind,'') != ? ORDER BY updated_at DESC, id DESC LIMIT ?`
	rows, e := s.db.QueryContext(ctx, q, KindNameBackfill, limit)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []Task{}
	for rows.Next() {
		t, e := scanTask(rows)
		if e != nil {
			return nil, e
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// ApplyNames 社区中文名合流：写入 name_cn（Steam 爬取的 gameUpsertSQL 不触该列），
// 并在 games.name 为空或为占位符（App / AppID_）时一并回填。
// 走应用写连接——FTS 触发器依赖应用侧注册的 name_index UDF，外部连接无法写入。
func (s *Service) ApplyNames(ctx context.Context, names map[int64]string) (int, error) {
	if len(names) == 0 {
		return 0, nil
	}
	written := 0
	e := s.gate.WithWrite(ctx, store.PriorityBackground, func(conn *sql.Conn) error {
		stmt, e := conn.PrepareContext(ctx, `UPDATE games
			SET name_cn=?,
			    name_cn_source='community',
			    name=CASE
			        WHEN TRIM(COALESCE(name,''))='' OR name=('App '||CAST(appid AS TEXT)) OR name=('AppID_'||CAST(appid AS TEXT)) THEN ?
			        ELSE name
			    END
			WHERE appid=?`)
		if e != nil {
			return e
		}
		defer stmt.Close()
		named := make([]int64, 0, len(names))
		for appid, name := range names {
			trimmed := strings.TrimSpace(name)
			if appid <= 0 || trimmed == "" {
				continue
			}
			res, e := stmt.ExecContext(ctx, trimmed, trimmed, appid)
			if e != nil {
				return e
			}
			if n, _ := res.RowsAffected(); n > 0 {
				written++
				named = append(named, appid)
			}
		}
		if len(named) > 0 {
			if _, e := derived.UpdatePriceDerived(ctx, conn, named, derived.Options{Now: timeutil.Now(), History: false}); e != nil {
				return e
			}
		}
		return nil
	})
	return written, e
}

// applyMissingNamesConn 仅补空 name_cn：仅接受含汉字名称，已有中文名不覆盖，同事务重算派生列。
func applyMissingNamesConn(ctx context.Context, conn *sql.Conn, names map[int64]string, now time.Time) ([]int64, error) {
	if len(names) == 0 {
		return nil, nil
	}
	ids := make([]int64, 0, len(names))
	for id := range names {
		if id > 0 {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	stmt, e := conn.PrepareContext(ctx, `UPDATE games
		SET name_cn=?,
		    name_cn_source='community',
		    name=CASE
		        WHEN TRIM(COALESCE(name,''))='' OR name=('App '||CAST(appid AS TEXT)) OR name=('AppID_'||CAST(appid AS TEXT)) THEN ?
		        ELSE name
		    END
		WHERE appid=? AND TRIM(COALESCE(name_cn,''))=''`)
	if e != nil {
		return nil, e
	}
	defer stmt.Close()
	named := make([]int64, 0, len(ids))
	for _, appid := range ids {
		trimmed := strings.TrimSpace(names[appid])
		if trimmed == "" || !derived.HasChineseName(trimmed, "") {
			continue
		}
		res, e := stmt.ExecContext(ctx, trimmed, trimmed, appid)
		if e != nil {
			return nil, e
		}
		if n, _ := res.RowsAffected(); n > 0 {
			named = append(named, appid)
		}
	}
	if len(named) > 0 {
		if _, e := derived.UpdatePriceDerived(ctx, conn, named, derived.Options{Now: now, History: false}); e != nil {
			return nil, e
		}
	}
	return named, e
}

// ─── 覆盖账本 ───

// RefreshCoverage 仅对成功采集的范围记录覆盖，空结果记为 unknown。
func (s *Service) RefreshCoverage(ctx context.Context, appids []int64, result string) error {
	return s.refreshCoverage(ctx, appids, result, "")
}

func (s *Service) refreshCoverage(ctx context.Context, appids []int64, result, region string) error {
	if len(appids) == 0 {
		return nil
	}
	rawIDs, e := json.Marshal(appids)
	if e != nil {
		return e
	}
	idsJSON := string(rawIDs)
	return s.gate.WithWrite(ctx, store.PriorityBackground, func(conn *sql.Conn) error {
		now := s.stampNow()
		_, e := conn.ExecContext(ctx, `INSERT INTO history_coverage(appid,region_code,product,source,earliest_at,latest_at,state,evidence,last_collection_at,last_result,updated_at)
			SELECT a.appid,r.code,'standard',?,MIN(h.snapshot_at),MAX(h.snapshot_at),
				CASE WHEN COUNT(h.appid)>0 THEN 'partial' ELSE 'unknown' END,
				CASE WHEN COUNT(h.appid)>0 THEN '引擎批次回填' ELSE '引擎批次该区无历史数据' END,
				CASE WHEN COUNT(h.appid)>0 THEN ? END,?,?
			FROM (SELECT DISTINCT CAST(value AS INTEGER) AS appid FROM json_each(?)) a
			CROSS JOIN (SELECT code FROM crawl_regions WHERE enabled=1 AND ?='' UNION ALL SELECT ? WHERE ?<>'') r
			LEFT JOIN game_price_history h ON h.appid=a.appid AND h.region_code=r.code
			GROUP BY a.appid,r.code
			ON CONFLICT(appid,region_code,product,source) DO UPDATE SET
				earliest_at=excluded.earliest_at, latest_at=excluded.latest_at, state=excluded.state, evidence=excluded.evidence,
				last_collection_at=excluded.last_collection_at, last_result=excluded.last_result, updated_at=excluded.updated_at`,
			SourceEngineName, now, result, now, idsJSON, region, region, region)
		return e
	})
}

// CoverageFor 序列覆盖摘要（详情页/史低引擎消费）。
func (s *Service) CoverageFor(ctx context.Context, appid int64) ([]Coverage, error) {
	q := `SELECT appid,region_code,product,source,COALESCE(CAST(earliest_at AS TEXT),''),COALESCE(CAST(latest_at AS TEXT),''),
		state,COALESCE(evidence,''),COALESCE(CAST(last_collection_at AS TEXT),''),COALESCE(last_result,'')
		FROM history_coverage WHERE appid=? ORDER BY region_code`
	rows, e := s.db.QueryContext(ctx, q, appid)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []Coverage{}
	for rows.Next() {
		var c Coverage
		if e := rows.Scan(&c.AppID, &c.Region, &c.Product, &c.Source, &c.Earliest, &c.Latest,
			&c.State, &c.Evidence, &c.LastRunAt, &c.LastResult); e != nil {
			return nil, e
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func nullIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}
