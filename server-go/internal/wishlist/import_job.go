package wishlist

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"holdexar/server-go/internal/store"
)

const importBatchSize = 50

var (
	errImportBusy    = &InputError{"账号正在刷新，请稍后再试"}
	errImportChanged = &InputError{"账号或追踪设置已变化，请重新对比"}
	errImportLogin   = &InputError{"请先登录所选的 Steam 账号"}
)

type importProgress struct {
	importResult
	JobID       string     `json:"jobId"`
	Source      string     `json:"source"`
	Status      string     `json:"status"`
	Total       int        `json:"total"`
	BatchSize   int        `json:"batchSize"`
	Message     string     `json:"message"`
	NextRetryAt *time.Time `json:"nextRetryAt,omitempty"`
}

type importJob struct {
	importProgress
	Identity [4]string `json:"identity"`
	InFlight []int64   `json:"inFlight,omitempty"`
	Failures int       `json:"failures,omitempty"`
}

type importRun struct {
	job    *importJob
	cancel context.CancelFunc
}

func importPair(target, source trackedRow) [4]string {
	return [4]string{target.Created.String, source.Created.String, source.ExternalID, source.AuthMode}
}

func validateImportPair(target, source trackedRow) error {
	if target.Platform != platformSteam || source.Platform != platformCommunity || !syncKinds(source.Kinds)["wishlist"] || !syncKinds(target.Kinds)["wishlist"] {
		return errImportChanged
	}
	if !target.WishlistSynced.Valid {
		return &InputError{"请先刷新 Steam 愿望单"}
	}
	return nil
}

func (s *Service) loadImport(ctx context.Context, sid string) (*importJob, error) {
	var raw, source string
	err := s.pool.DB.QueryRowContext(ctx, "SELECT source,state_json FROM wishlist_imports WHERE steamid=?", sid).Scan(&source, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var job importJob
	if json.Unmarshal([]byte(raw), &job) != nil || job.Source != source || job.Total != len(job.Added)+len(job.Skipped)+len(job.Pending) {
		return nil, errors.New("愿望单同步进度读取失败")
	}
	return &job, nil
}

func (s *Service) saveImport(ctx context.Context, sid string, job *importJob, create bool) error {
	raw, err := json.Marshal(job)
	if err != nil {
		return err
	}
	return s.pool.Gate.WithWrite(ctx, store.PriorityInteractive, func(conn *sql.Conn) error {
		query := "UPDATE wishlist_imports SET state_json=? WHERE steamid=? AND source=?"
		if create {
			query = "INSERT INTO wishlist_imports(state_json,steamid,source) VALUES (?,?,?) ON CONFLICT(steamid) DO UPDATE SET state_json=excluded.state_json,source=excluded.source"
		}
		r, err := conn.ExecContext(ctx, query, string(raw), sid, job.Source)
		if err != nil {
			return err
		}
		n, err := r.RowsAffected()
		if err == nil && n != 1 {
			return ErrAccountMissing
		}
		return err
	})
}

func (s *Service) changeImport(parent context.Context, sid, action string, req importRequest) (importProgress, error) {
	var empty importProgress
	ctx, done, err := s.work(parent)
	if err != nil {
		return empty, err
	}
	defer done()
	if action == "start" {
		if _, err := s.opts.Steam.importToken(ctx, sid); err != nil {
			return empty, err
		}
	}
	s.importMu.Lock()
	defer s.importMu.Unlock()
	job, err := s.loadImport(ctx, sid)
	if err != nil {
		return empty, err
	}
	if action == "start" {
		if job != nil && (job.Status == "running" || job.Status == "waiting" || job.Status == "paused") {
			if job.Source == req.Source {
				return job.importProgress, nil
			}
			return empty, &InputError{"此 Steam 账号已有待处理的同步，请先停止原任务"}
		}
		target, err := s.tracked(ctx, s.pool.DB, sid)
		if err != nil {
			return empty, err
		}
		source, err := s.tracked(ctx, s.pool.DB, req.Source)
		if err != nil {
			return empty, err
		}
		if err = validateImportPair(target, source); err != nil {
			return empty, err
		}
		ids := make([]int64, 0, len(req.AppIDs))
		seen := map[int64]bool{}
		for _, id := range req.AppIDs {
			if id <= 0 || id > 1<<32-1 {
				return empty, &InputError{"游戏编号无效"}
			}
			if !seen[id] {
				seen[id] = true
				ids = append(ids, id)
			}
		}
		job = &importJob{Identity: importPair(target, source), importProgress: importProgress{
			JobID: rand.Text(), Source: req.Source, Total: len(ids), BatchSize: importBatchSize,
			importResult: importResult{Added: []int64{}, Skipped: []int64{}, Pending: ids},
		}}
	} else if job == nil {
		return empty, &InputError{"没有可继续的同步"}
	} else if req.jobID == "" || req.jobID != job.JobID {
		return empty, &InputError{"同步任务已更新，请刷新后重试"}
	} else if job.Status == "completed" || (action == "resume" && job.Status == "running" && s.imports[sid] != nil) {
		return job.importProgress, nil
	}
	job.NextRetryAt = nil
	job.Message = ""
	job.Failures = 0
	job.Status = "running"
	if action == "cancel" {
		job.Status = "cancelled"
	}
	if err = s.saveImport(ctx, sid, job, action == "start"); err != nil {
		return empty, err
	}
	if old := s.imports[sid]; old != nil {
		old.cancel()
		delete(s.imports, sid)
	}
	if job.Status == "running" {
		s.launchImport(sid)
	}
	return job.importProgress, nil
}

func (s *Service) restoreImports() {
	rows, err := s.pool.DB.QueryContext(s.life, "SELECT steamid FROM wishlist_imports WHERE json_valid(state_json) AND json_extract(state_json,'$.status') IN ('running','waiting')")
	if err != nil {
		s.opts.Log("愿望单同步进度读取失败")
		return
	}
	defer rows.Close()
	s.importMu.Lock()
	defer s.importMu.Unlock()
	for rows.Next() {
		var sid string
		if rows.Scan(&sid) == nil {
			s.launchImport(sid)
		}
	}
	if rows.Err() != nil {
		s.opts.Log("愿望单同步进度读取中断")
	}
}

func (s *Service) launchImport(sid string) {
	ctx, done, err := s.work(s.life)
	if err != nil {
		return
	}
	ctx, cancel := context.WithCancel(ctx)
	run := &importRun{cancel: cancel}
	s.imports[sid] = run
	go func() {
		defer done()
		defer cancel()
		defer func() {
			s.importMu.Lock()
			defer s.importMu.Unlock()
			if s.imports[sid] == run {
				delete(s.imports, sid)
			}
		}()
		for ctx.Err() == nil {
			err := s.driveImport(ctx, sid, run)
			if err == nil || ctx.Err() != nil || errors.Is(err, ErrAccountMissing) {
				return
			}
			s.opts.Log("愿望单进度暂时不可用，将自动重新核对")
			select {
			case <-ctx.Done():
				return
			case <-time.After(30 * time.Second):
			}
		}
	}()
}

func (s *Service) checkpointImport(ctx context.Context, sid string, run *importRun) error {
	s.importMu.Lock()
	defer s.importMu.Unlock()
	if s.imports[sid] != run {
		return context.Canceled
	}
	return s.saveImport(ctx, sid, run.job, false)
}

func (s *Service) driveImport(ctx context.Context, sid string, run *importRun) error {
	job, err := s.loadImport(ctx, sid)
	if err != nil || job == nil {
		return err
	}
	run.job = job
	for len(job.Pending) > 0 && (job.Status == "running" || job.Status == "waiting") {
		if job.NextRetryAt != nil {
			timer := time.NewTimer(time.Until(*job.NextRetryAt))
			select {
			case <-ctx.Done():
				timer.Stop()
				return ctx.Err()
			case <-timer.C:
			}
			timer.Stop()
			job.Status, job.Message, job.NextRetryAt = "running", "", nil
			if err := s.checkpointImport(ctx, sid, run); err != nil {
				return err
			}
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		n := min(len(job.Pending), importBatchSize)
		out, err := s.importWishlist(ctx, sid, importRequest{Source: job.Source, AppIDs: job.Pending[:n], run: run})
		if ctx.Err() != nil {
			return ctx.Err()
		}
		job.Verified, job.Saved = out.Verified, out.Saved
		if err == nil && out.Saved {
			job.Added = append(job.Added, out.Added...)
			job.Skipped = append(job.Skipped, out.Skipped...)
			job.Pending = append(job.Pending[n:], out.Pending...)
			job.InFlight = nil
		}
		var provider *ProviderError
		switch {
		case len(job.Pending) == 0:
			job.Status = "completed"
		case errors.As(err, &provider) && provider.Code == "auth_expired":
			job.Status, job.Message = "paused", "外部账号登录已失效，请重新登录后继续"
		case errors.Is(err, errImportLogin), errors.Is(err, errImportChanged):
			job.Status, job.Message = "paused", err.Error()
		case errors.Is(err, ErrAccountMissing):
			return err
		case err != nil || !out.Saved || len(out.Pending) > 0:
			job.Status, job.Message = "waiting", "本批还未全部确认，将自动重试"
			wait := 30 * time.Second << min(job.Failures, 5)
			if errors.Is(err, errImportBusy) {
				wait = 3 * time.Second
				job.Message = "正在等账号刷新完成"
			} else {
				job.Failures++
			}
			next := time.Now().Add(wait)
			job.NextRetryAt = &next
		default:
			job.Failures = 0
		}
		if err := s.checkpointImport(ctx, sid, run); err != nil {
			return err
		}
	}
	return nil
}
