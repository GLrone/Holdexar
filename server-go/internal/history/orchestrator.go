package history

import (
	"cmp"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"holdexar/hostkit"
	"holdexar/server-go/internal/crawler/dbwriter"
	"holdexar/server-go/internal/derived"
	"holdexar/server-go/internal/notifications"
	"holdexar/server-go/internal/store"
	"holdexar/server-go/internal/timeutil"
)

// 价格历史采集编排器（文件握手 + 单活外部采集进程）：
// 任务账本产批次文件到 <dataDir>/history/pending/，有待处理批次时异步拉起外部采集程序；
// 拍点扫描 done/ 完成观测合流、覆盖刷新、派生重算与任务收尾。

const (
	providerCmdSettingKey = "history.provider_cmd"
	ingestChunkLimit      = 4000
	runnerStderrTailLimit = 4096
)

// DoneObservation 外部采集程序在 done/task-<id>.json 回传的单条价格观测。
type DoneObservation struct {
	AppID           int64  `json:"appid"`
	Region          string `json:"region"`
	Date            string `json:"date"`
	SnapshotAt      string `json:"snapshotAt,omitempty"`
	PriceFen        *int64 `json:"priceFen,omitempty"`
	PriceMinor      *int64 `json:"priceMinor,omitempty"`
	OriginalPrice   *int64 `json:"originalPrice,omitempty"`
	DiscountPercent *int64 `json:"discountPercent,omitempty"`
	SubID           *int64 `json:"subId,omitempty"`
	IsGold          bool   `json:"isGold,omitempty"`
	Currency        string `json:"currency,omitempty"`
	ProductUnknown  bool   `json:"productUnknown,omitempty"`
	CnyFen          *int64 `json:"cnyFen,omitempty"`
	Source          string `json:"source,omitempty"`
	Name            string `json:"name,omitempty"`
}

type ServiceOptions struct {
	DB      *sql.DB
	Gate    *store.WriteGate
	DataDir string
	// InstallRoot 安装根目录。
	InstallRoot string
	// ProviderPath 显式覆盖历史采集程序路径（优先于自动解析，测试注入用）。
	ProviderPath string
	// ResolvePlugin 本地插件宿主能力解析钩子（注入后优先走插件启用状态）。
	ResolvePlugin func(capability string) (string, bool)
	// Proxy 出站代理解析（空串=引擎直连），经批次文件下发。
	Proxy func(ctx context.Context) (string, error)
	// MergeObservations 合流社区历史观测回调（可选；缺省使用 dbwriter.Writer）。
	MergeObservations func(ctx context.Context, appid int64, region string, rows []DoneObservation) (int, error)
	// Recalc 派生重算钩子（批次完成后对范围内游戏重算史低/派生）。
	Recalc       func(ctx context.Context, appids []int64) error
	Recorder     taskRunner
	Log          func(format string, args ...any)
	Now          func() time.Time
	BatchSize    int
	StaleSeconds int // 引擎认领超时：超时未回写 → 重回 pending
}

type taskRunner interface {
	Run(ctx context.Context, kind string, body func() (map[string]any, error)) (map[string]any, error)
}

type Service struct {
	db                *sql.DB
	gate              *store.WriteGate
	dataDir           string
	installRoot       string
	providerPath      string
	resolvePlugin     func(capability string) (string, bool)
	proxy             func(ctx context.Context) (string, error)
	mergeObservations func(ctx context.Context, appid int64, region string, rows []DoneObservation) (int, error)
	recalc            func(ctx context.Context, appids []int64) error
	recorder          taskRunner
	log               func(format string, args ...any)
	now               func() time.Time
	batchSize         int
	staleSeconds      int

	// pending/running/done 三目录的绝对路径（文件握手交接面）。
	pendingDir string
	runningDir string
	doneDir    string

	life   context.Context
	cancel context.CancelFunc

	tickMu                sync.Mutex
	runnerMu              sync.Mutex
	closing               bool
	activeID              int64
	stopAutomatic         func()
	missingProviderLogged bool
	jobs                  sync.WaitGroup
}

func New(db *sql.DB, gate *store.WriteGate, opts ServiceOptions) *Service {
	if db == nil {
		db = opts.DB
	}
	if gate == nil {
		gate = opts.Gate
	}
	if opts.Now == nil {
		opts.Now = timeutil.Now
	}
	if opts.Log == nil {
		opts.Log = func(string, ...any) {}
	}
	if opts.BatchSize <= 0 {
		opts.BatchSize = 24
	}
	if opts.StaleSeconds <= 0 {
		opts.StaleSeconds = 1800
	}
	life, cancel := context.WithCancel(context.Background())
	s := &Service{
		db: db, gate: gate, dataDir: opts.DataDir,
		installRoot: opts.InstallRoot, providerPath: opts.ProviderPath,
		resolvePlugin: opts.ResolvePlugin,
		proxy:         opts.Proxy, mergeObservations: opts.MergeObservations, recalc: opts.Recalc,
		recorder: opts.Recorder, log: opts.Log, now: opts.Now,
		batchSize: opts.BatchSize, staleSeconds: opts.StaleSeconds,
		life: life, cancel: cancel,
	}
	base := s.historyDir()
	s.pendingDir = filepath.Join(base, "pending")
	s.runningDir = filepath.Join(base, "running")
	s.doneDir = filepath.Join(base, "done")
	return s
}

// Close 停止后台采集子进程并等待退出。
func (s *Service) Close(ctx context.Context) error {
	s.runnerMu.Lock()
	s.closing = true
	s.cancel()
	s.runnerMu.Unlock()
	done := make(chan struct{})
	go func() { s.jobs.Wait(); close(done) }()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *Service) historyDir() string { return filepath.Join(s.dataDir, "history") }

// PendingDir 暴露交接目录（引擎侧配置用）。
func (s *Service) PendingDir() string { return s.pendingDir }
func (s *Service) RunningDir() string { return s.runningDir }
func (s *Service) DoneDir() string    { return s.doneDir }

// ─── 批次文件 ───

type batchFile struct {
	TaskID        int64    `json:"taskId"`
	Priority      int      `json:"priority"`
	AppIDs        []int64  `json:"appids"`
	Regions       []string `json:"regions,omitempty"`
	Database      string   `json:"database"`
	Proxy         string   `json:"proxy"`
	MaxRunSeconds int      `json:"maxRunSeconds"`
	NamesOnly     bool     `json:"namesOnly,omitempty"`
}

func (s *Service) enabledRegions(ctx context.Context) []string {
	if s.db == nil {
		return nil
	}
	rows, e := s.db.QueryContext(ctx, `SELECT code FROM crawl_regions WHERE enabled=1 ORDER BY sort, code`)
	if e != nil {
		return nil
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var code string
		if rows.Scan(&code) == nil {
			if norm := strings.ToUpper(strings.TrimSpace(code)); norm != "" {
				out = append(out, norm)
			}
		}
	}
	return out
}

// writeBatchFile 生成引擎批次文件；代理经策略链现解析（主轮同源）。
func (s *Service) writeBatchFile(ctx context.Context, task Task) (string, error) {
	var scope []int64
	if e := json.Unmarshal([]byte(task.ScopeJSON), &scope); e != nil {
		return "", fmt.Errorf("任务范围解析失败：%w", e)
	}
	if e := os.MkdirAll(s.pendingDir, 0o755); e != nil {
		return "", e
	}
	proxyURL := ""
	if s.proxy != nil {
		proxyURL, _ = s.proxy(ctx)
	}
	regions := s.enabledRegions(ctx)
	if region := taskRegionOverride(task.DedupKey); region != "" {
		regions = []string{strings.ToLower(region)}
	}
	payload := batchFile{
		TaskID: task.ID, Priority: task.Priority, AppIDs: scope,
		Regions:       regions,
		Database:      filepath.Join(s.dataDir, "holdexar.db"),
		Proxy:         proxyURL,
		MaxRunSeconds: s.staleSeconds,
		NamesOnly:     task.Kind == KindNameBackfill,
	}
	raw, e := json.MarshalIndent(payload, "", "  ")
	if e != nil {
		return "", e
	}
	path := filepath.Join(s.pendingDir, fmt.Sprintf("task-%d.json", task.ID))
	if e := hostkit.AtomicWriteFile(path, raw, 0o644); e != nil {
		return "", e
	}
	if e := s.gate.WithWrite(ctx, store.PriorityBackground, func(conn *sql.Conn) error {
		_, e := conn.ExecContext(ctx, `UPDATE history_tasks SET state='running',started_at=COALESCE(started_at,?),updated_at=? WHERE id=?`,
			s.stampNow(), s.stampNow(), task.ID)
		return e
	}); e != nil {
		_ = os.Remove(path)
		return "", e
	}
	return path, nil
}

func scopeAppCount(scopeJSON string) int {
	if strings.TrimSpace(scopeJSON) == "" {
		return 0
	}
	var ids []int64
	if e := json.Unmarshal([]byte(scopeJSON), &ids); e != nil {
		return 0
	}
	return len(ids)
}

func parseTaskFileID(name string) (int64, bool) {
	if !strings.HasPrefix(name, "task-") || !strings.HasSuffix(name, ".json") {
		return 0, false
	}
	raw := strings.TrimSuffix(strings.TrimPrefix(name, "task-"), ".json")
	if raw == "" {
		return 0, false
	}
	for i := 0; i < len(raw); i++ {
		if raw[i] < '0' || raw[i] > '9' {
			return 0, false
		}
	}
	id, e := strconv.ParseInt(raw, 10, 64)
	if e != nil || id <= 0 {
		return 0, false
	}
	return id, true
}

func (s *Service) hasBatchFile(taskID int64) bool {
	name := fmt.Sprintf("task-%d.json", taskID)
	for _, dir := range []string{s.pendingDir, s.runningDir, s.doneDir} {
		_, e := os.Stat(filepath.Join(dir, name))
		if e == nil {
			return true
		}
		if !errors.Is(e, os.ErrNotExist) {
			s.log("检查历史批次文件状态未完成 │ 目录=%s，任务=%d，原因=%v", dir, taskID, e)
			return true
		}
	}
	return false
}

// ─── 拍点：收批 + 超时回收 + 产批 + 监控池缺口建批 ───

// Tick 调度拍：① 收批（done/ → 覆盖+派生+收尾）② 超时回收 ③ 中文名缺口建批 ④ 活跃任务产批次文件并按需异步拉起采集 ⑤ 监控池缺口建批（P2）。
// 拍点只做文件交接、轻量 SQL（写入经写闸）与非阻塞拉起，不等待外部采集进程结束。
func (s *Service) Tick(ctx context.Context) (map[string]any, error) {
	s.tickMu.Lock()
	defer s.tickMu.Unlock()
	summary := map[string]any{}
	collected, e := s.collectDone(ctx)
	if e != nil {
		summary["collectError"] = e.Error()
	}
	summary["collected"] = collected
	stale, e := s.reclaimStale(ctx)
	if e != nil {
		summary["staleError"] = e.Error()
	}
	summary["stale"] = stale
	if queued, e := s.CollectNameBackfill(ctx); e != nil {
		summary["nameBackfillError"] = e.Error()
		s.log("中文名回填缺口扫描未完成：%v", e)
	} else {
		summary["namesQueued"] = queued
	}
	if e := s.dispatchPending(ctx); e != nil {
		summary["dispatchError"] = e.Error()
	}
	created, e := s.CollectUncovered(ctx)
	if e != nil {
		summary["sweepError"] = e.Error()
		s.log("监控池历史缺口扫描未完成：%v", e)
	} else {
		summary["swept"] = created
	}
	return summary, nil
}

// dispatchPending 为可执行任务产批次文件：running/pending 无交接文件时补发；
// retry_pending 过退避窗（partial 续传不受窗限）重新入列。
func (s *Service) dispatchPending(ctx context.Context) error {
	return s.dispatch(ctx, true)
}

func (s *Service) wakePending() {
	if err := s.dispatchPending(s.life); err != nil {
		s.log("历史采集调度未完成：%v", err)
	}
}

func (s *Service) dispatch(ctx context.Context, includeRetries bool) error {
	enabled, e := s.automaticEnabled(ctx)
	if e != nil {
		return e
	}
	backoffBefore := stamp(s.now().Add(-retryDelay))
	q := `SELECT ` + taskCols + ` FROM history_tasks
		WHERE (? OR priority=0 OR kind=?)
		  AND (state IN ('running','pending','partial')
		   OR (? AND state='retry_pending' AND (last_error LIKE 'PARTIAL:%' OR updated_at < ?)))
		ORDER BY priority,created_at,id LIMIT 5`
	rows, e := s.db.QueryContext(ctx, q, enabled, KindNameBackfill, includeRetries, backoffBefore)
	if e != nil {
		return e
	}
	defer rows.Close()
	tasks := []Task{}
	for rows.Next() {
		t, e := scanTask(rows)
		if e != nil {
			return e
		}
		tasks = append(tasks, t)
	}
	e = rows.Err()
	rows.Close()
	if e != nil {
		return e
	}
	var first Task
	var batchPath string
	for _, t := range tasks {
		if t.ID == s.activeID {
			continue
		}
		name := fmt.Sprintf("task-%d.json", t.ID)
		path := filepath.Join(s.pendingDir, name)
		if !s.hasBatchFile(t.ID) {
			if _, e := s.writeBatchFile(ctx, t); e != nil {
				s.log("历史批次文件生成未完成 │ 任务=%d，原因=%v", t.ID, e)
				continue
			}
			s.log("历史采集批次已就绪 │ 任务=%d，范围=%d 款", t.ID, scopeAppCount(t.ScopeJSON))
		}
		if batchPath == "" && isRegularFile(path) && !isRegularFile(filepath.Join(s.doneDir, name)) && !isRegularFile(filepath.Join(s.runningDir, name)) {
			first, batchPath = t, path
		}
	}
	if batchPath != "" && s.activeID == 0 {
		s.startBatch(ctx, first, batchPath)
	}
	return nil
}

func isRegularFile(path string) bool {
	if path == "" {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

func (s *Service) settingCmd(ctx context.Context) string {
	if s.db == nil {
		return ""
	}
	var raw string
	if err := s.db.QueryRowContext(ctx, `SELECT value_json FROM app_settings WHERE "key"=?`, providerCmdSettingKey).Scan(&raw); err != nil {
		return ""
	}
	var decoded string
	if json.Unmarshal([]byte(raw), &decoded) == nil {
		return strings.TrimSpace(decoded)
	}
	return strings.TrimSpace(raw)
}

func (s *Service) resolveProvider(ctx context.Context) string {
	if explicit := strings.TrimSpace(s.providerPath); explicit != "" {
		if isRegularFile(explicit) {
			return explicit
		}
		return ""
	}
	if explicit := strings.TrimSpace(os.Getenv("HOLDEXAR_HISTORY_PROVIDER")); isRegularFile(explicit) {
		return explicit
	}
	if s.resolvePlugin != nil {
		if bin, ok := s.resolvePlugin("history"); ok && isRegularFile(bin) {
			return bin
		}
		return ""
	}
	if explicit := s.settingCmd(ctx); isRegularFile(explicit) {
		return explicit
	}
	return ""
}

// startBatch 与调度、切换开关及完成文件处理共用 tickMu，仅外部采集在锁外执行。
func (s *Service) startBatch(ctx context.Context, task Task, path string) {
	binPath := s.resolveProvider(ctx)
	if binPath == "" {
		if !s.missingProviderLogged {
			s.log("未找到社区历史采集程序，待处理批次将保持排队等待")
			s.missingProviderLogged = true
		}
		return
	}
	s.missingProviderLogged = false
	s.runnerMu.Lock()
	if s.closing || ctx.Err() != nil {
		s.runnerMu.Unlock()
		return
	}
	s.activeID = task.ID
	s.jobs.Add(1)
	s.runnerMu.Unlock()

	runCtx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(s.life, cancel)
	exited := make(chan struct{})
	if task.automatic() {
		s.stopAutomatic = func() {
			cancel()
			<-exited
		}
	}
	go func() {
		defer s.jobs.Done()
		defer stop()
		defer cancel()
		err := s.runBatchProcess(runCtx, binPath, path)
		close(exited)

		s.tickMu.Lock()
		defer s.tickMu.Unlock()
		s.stopAutomatic = nil
		s.runnerMu.Lock()
		s.activeID = 0
		s.runnerMu.Unlock()
		name := filepath.Base(path)
		if isRegularFile(filepath.Join(s.doneDir, name)) {
			if _, e := s.collectDone(ctx); e != nil {
				s.log("历史采集批次收尾未完成：%v", e)
			}
		} else {
			// 退出时仅归还批次文件，进度档由采集程序按任务号续用。
			running := filepath.Join(s.runningDir, name)
			if e := os.Rename(running, path); e != nil && !os.IsNotExist(e) {
				s.log("历史采集批次归还未完成 │ 任务=%d，原因=%v", task.ID, e)
			}
			if runCtx.Err() == nil {
				reason := "历史采集程序未返回结果"
				if err != nil {
					reason = "历史采集程序异常退出"
				}
				if e := s.Settle(ctx, task.ID, StateFailed, task.RowsStored, reason); e != nil {
					s.log("历史采集状态记录未完成 │ 任务=%d，原因=%v", task.ID, e)
					return
				}
			}
		}
		if ctx.Err() == nil && s.life.Err() == nil {
			if e := s.dispatch(ctx, false); e != nil {
				s.log("历史采集调度未完成：%v", e)
			}
		}
	}()
}

func (s *Service) runBatchProcess(ctx context.Context, binPath, batchPath string) error {
	if _, err := os.Stat(batchPath); err != nil {
		return nil
	}
	timeout := time.Duration(s.staleSeconds+60) * time.Second
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cmd := exec.CommandContext(runCtx, binPath, "--batch", batchPath, "--data-dir", s.historyDir())
	cmd.Env = directPluginEnv(os.Environ())
	cmd.WaitDelay = 3 * time.Second
	var stderr, stdout tailBuffer
	stderr.limit = runnerStderrTailLimit
	stdout.limit = runnerStderrTailLimit
	cmd.Stderr = &stderr
	cmd.Stdout = &stdout
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		tail := strings.TrimSpace(stderr.String())
		if tail == "" {
			if out := strings.TrimSpace(stdout.String()); out != "" {
				var summary struct {
					Error string `json:"error"`
				}
				if json.Unmarshal([]byte(out), &summary) == nil && strings.TrimSpace(summary.Error) != "" {
					tail = strings.TrimSpace(summary.Error)
				} else {
					tail = out
				}
			}
		}
		if tail != "" {
			s.log("社区历史采集执行失败 │ 批次=%s，原因=%v，输出=%s", filepath.Base(batchPath), err, tail)
		} else {
			s.log("社区历史采集执行失败 │ 批次=%s，原因=%v", filepath.Base(batchPath), err)
		}
		return err
	}
	return nil
}

func directPluginEnv(base []string) []string {
	out := make([]string, 0, len(base))
	for _, kv := range base {
		k, _, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		switch strings.ToUpper(strings.TrimSpace(k)) {
		case "HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY":
			continue
		}
		out = append(out, kv)
	}
	return out
}

type tailBuffer struct {
	limit int
	buf   []byte
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	if t.limit <= 0 {
		return len(p), nil
	}
	if len(p) >= t.limit {
		t.buf = append(t.buf[:0], p[len(p)-t.limit:]...)
		return len(p), nil
	}
	if excess := len(t.buf) + len(p) - t.limit; excess > 0 {
		t.buf = append(t.buf[:0], t.buf[excess:]...)
	}
	t.buf = append(t.buf, p...)
	return len(p), nil
}

func (t *tailBuffer) String() string { return string(t.buf) }

func (s *Service) quarantineOrRemoveDone(donePath, name string) {
	badPath := filepath.Join(s.doneDir, "bad-"+name)
	if e := os.Rename(donePath, badPath); e != nil {
		_ = os.Remove(donePath)
	}
}

// collectDone 扫 done/ 目录：入库统计 → 覆盖刷新 → 派生重算 → 任务收尾 → 文件归档。
func (s *Service) collectDone(ctx context.Context) (int, error) {
	entries, e := os.ReadDir(s.doneDir)
	if e != nil {
		if os.IsNotExist(e) {
			return 0, nil
		}
		return 0, e
	}
	collected := 0
	for _, entry := range entries {
		name := entry.Name()
		id, ok := parseTaskFileID(name)
		if entry.IsDir() || !ok || id == s.activeID {
			continue
		}
		donePath := filepath.Join(s.doneDir, name)
		const maxDoneFileBytes = 64 << 20
		info, e := os.Stat(donePath)
		if e != nil {
			if os.IsNotExist(e) {
				continue
			}
			s.log("历史批次完成文件状态检查失败，已清理 │ 文件=%s，原因=%v", name, e)
			s.quarantineOrRemoveDone(donePath, name)
			continue
		}
		if info.Size() > maxDoneFileBytes {
			s.log("历史批次完成文件过大，已隔离 │ 文件=%s，大小=%d", name, info.Size())
			s.quarantineOrRemoveDone(donePath, name)
			continue
		}
		var done engineDoneFile
		raw, e := os.ReadFile(donePath)
		if e != nil {
			if os.IsNotExist(e) {
				continue
			}
			s.log("历史批次完成文件读取失败，已清理 │ 文件=%s，原因=%v", name, e)
			s.quarantineOrRemoveDone(donePath, name)
			continue
		}
		if e := json.Unmarshal(raw, &done); e != nil || done.TaskID != id {
			if e != nil {
				s.log("历史批次完成文件解析失败，已隔离 │ 文件=%s，原因=%v", name, e)
			} else {
				s.log("历史批次完成文件任务号不匹配，已隔离 │ 文件=%s，taskId=%d", name, done.TaskID)
			}
			s.quarantineOrRemoveDone(donePath, name)
			continue
		}
		if e := s.settleDone(ctx, done); e != nil {
			s.log("历史批次收尾未完成 │ 任务=%d，原因=%v", done.TaskID, e)
			continue
		}
		_ = os.Remove(donePath)
		_ = os.Remove(filepath.Join(s.runningDir, name))
		_ = os.Remove(filepath.Join(s.pendingDir, name))
		collected++
	}
	return collected, nil
}

type engineDoneFile struct {
	TaskID       int64             `json:"taskId"`
	State        string            `json:"state"` // completed / partial / failed
	Rows         int64             `json:"rows"`
	Error        string            `json:"error"`
	Names        map[int64]string  `json:"names,omitempty"` // 社区中文名（应用侧合流入库）
	Observations []DoneObservation `json:"observations,omitempty"`
}

func collectDoneNames(done engineDoneFile, scopeAppIDs []int64) map[int64]string {
	out := make(map[int64]string, len(done.Names))
	for appid, name := range done.Names {
		if trimmed := strings.TrimSpace(name); appid > 0 && trimmed != "" {
			out[appid] = trimmed
		}
	}
	for _, obs := range done.Observations {
		appid := obs.AppID
		if appid <= 0 && len(scopeAppIDs) == 1 {
			appid = scopeAppIDs[0]
		}
		if appid <= 0 {
			continue
		}
		if trimmed := strings.TrimSpace(obs.Name); trimmed != "" && out[appid] == "" {
			out[appid] = trimmed
		}
	}
	return out
}

func normalizeRegionCode(raw, currency string) string {
	reg := strings.ToUpper(strings.TrimSpace(raw))
	switch reg {
	case "UK":
		return "GB"
	case "EU":
		return "PT"
	case "":
		if cur := strings.ToUpper(strings.TrimSpace(currency)); cur == "" || cur == "CNY" {
			return "CN"
		}
	}
	return reg
}

func parseObsTime(raw string) (time.Time, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return time.Time{}, false
	}
	for _, layout := range []string{"2006-01-02 15:04:05", "2006-01-02T15:04:05", "2006-01-02"} {
		if t, err := time.ParseInLocation(layout, s, timeutil.ZoneUTC8); err == nil {
			return t, true
		}
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.In(timeutil.ZoneUTC8), true
		}
	}
	if unixVal, err := strconv.ParseInt(s, 10, 64); err == nil && unixVal > 0 {
		if unixVal > 1_000_000_000_000 {
			unixVal /= 1000
		}
		return time.Unix(unixVal, 0).In(timeutil.ZoneUTC8), true
	}
	return time.Time{}, false
}

// normalizeObservationDecisionA2 强制执行商品身份边界：
// 仅当 subId > 0 时记为已知产品序列；缺失或非正数一律归入 product_unknown 独立序列。
func normalizeObservationDecisionA2(obs DoneObservation) DoneObservation {
	out := obs
	if obs.SubID != nil && *obs.SubID > 0 {
		sub := *obs.SubID
		out.SubID = &sub
		out.ProductUnknown = false
	} else {
		out.SubID = nil
		out.ProductUnknown = true
		out.IsGold = false
	}
	out.Region = normalizeRegionCode(obs.Region, obs.Currency)
	out.Currency = strings.ToUpper(strings.TrimSpace(obs.Currency))
	if out.Currency == "" && out.Region != "" {
		out.Currency = notifications.CurrencyForRegion(out.Region)
	}
	if out.Date == "" && obs.SnapshotAt != "" {
		out.Date = obs.SnapshotAt
	}
	price := obs.PriceMinor
	if price == nil {
		price = obs.PriceFen
	}
	if price == nil && obs.CnyFen != nil && out.Currency == "CNY" {
		price = obs.CnyFen
	}
	if price != nil {
		p := *price
		out.PriceMinor = &p
		out.PriceFen = &p
	}
	if out.CnyFen == nil && out.Currency == "CNY" && out.PriceMinor != nil {
		cny := *out.PriceMinor
		out.CnyFen = &cny
	} else if obs.CnyFen != nil {
		cny := *obs.CnyFen
		out.CnyFen = &cny
	}
	if strings.TrimSpace(obs.Source) == "" {
		out.Source = "community"
	} else {
		out.Source = strings.TrimSpace(obs.Source)
	}
	return out
}

func (s *Service) ingestDoneObservations(ctx context.Context, done engineDoneFile, scopeAppIDs []int64) (int, error) {
	if len(done.Observations) == 0 {
		return 0, nil
	}
	type seriesKey struct {
		appid  int64
		region string
	}
	type seriesBatch struct {
		key      seriesKey
		doneRows []DoneObservation
		dbRows   []dbwriter.CommunityObservation
	}
	groups := map[seriesKey]*seriesBatch{}
	for _, rawObs := range done.Observations {
		if rawObs.AppID <= 0 && len(scopeAppIDs) == 1 {
			rawObs.AppID = scopeAppIDs[0]
		}
		if rawObs.AppID <= 0 {
			continue
		}
		norm := normalizeObservationDecisionA2(rawObs)
		if norm.Region == "" {
			continue
		}
		if norm.PriceMinor != nil && *norm.PriceMinor <= 0 {
			s.log("跳过非正价格社区观测 │ 任务=%d，游戏=%d，地区=%s", done.TaskID, norm.AppID, norm.Region)
			continue
		}
		snapAt, ok := parseObsTime(norm.Date)
		if !ok {
			s.log("跳过无效日期社区观测 │ 任务=%d，游戏=%d，日期=%q", done.TaskID, norm.AppID, norm.Date)
			continue
		}
		key := seriesKey{appid: norm.AppID, region: norm.Region}
		grp := groups[key]
		if grp == nil {
			grp = &seriesBatch{key: key}
			groups[key] = grp
		}
		grp.doneRows = append(grp.doneRows, norm)
		grp.dbRows = append(grp.dbRows, dbwriter.CommunityObservation{
			SnapshotAt:      snapAt,
			SubID:           norm.SubID,
			PriceMinor:      norm.PriceMinor,
			OriginalPrice:   norm.OriginalPrice,
			DiscountPercent: norm.DiscountPercent,
			IsGold:          norm.IsGold,
			Currency:        norm.Currency,
			ProductUnknown:  norm.ProductUnknown,
			CnyFen:          norm.CnyFen,
			Source:          norm.Source,
		})
	}
	if len(groups) == 0 {
		return 0, nil
	}
	keys := make([]seriesKey, 0, len(groups))
	for k := range groups {
		keys = append(keys, k)
	}
	slices.SortFunc(keys, func(a, b seriesKey) int {
		if c := cmp.Compare(a.appid, b.appid); c != 0 {
			return c
		}
		return cmp.Compare(a.region, b.region)
	})

	var writer *dbwriter.Writer
	if s.mergeObservations == nil {
		writer = dbwriter.NewWriter(s.db, s.gate)
		writer.Now = s.now
		writer.Log = s.log
		writer.SkipDerived = s.recalc != nil
		if s.dataDir != "" {
			overrides, _ := derived.LoadSeriesOverrides(s.dataDir)
			writer.SeriesOverrides = overrides
		}
	}

	total := 0
	for _, k := range keys {
		grp := groups[k]
		for start := 0; start < len(grp.doneRows); start += ingestChunkLimit {
			end := min(start+ingestChunkLimit, len(grp.doneRows))
			var n int
			var err error
			if s.mergeObservations != nil {
				n, err = s.mergeObservations(ctx, k.appid, k.region, grp.doneRows[start:end])
			} else {
				n, err = writer.MergeCommunityHistory(ctx, k.appid, k.region, grp.dbRows[start:end])
			}
			if err != nil {
				return total, err
			}
			total += n
		}
	}
	return total, nil
}

func (s *Service) settleDone(ctx context.Context, done engineDoneFile) error {
	var scopeJSON, kind, dedup string
	var appids []int64
	if e := s.db.QueryRowContext(ctx, `SELECT scope_json,kind,dedup_key FROM history_tasks WHERE id=?`, done.TaskID).Scan(&scopeJSON, &kind, &dedup); e != nil {
		if errors.Is(e, sql.ErrNoRows) {
			return nil
		}
		return e
	}
	if e := json.Unmarshal([]byte(scopeJSON), &appids); e != nil {
		return e
	}
	switch done.State {
	case StateCompleted, StatePartial:
	case StateFailed:
		if strings.TrimSpace(done.Error) == "" {
			done.Error = "历史采集程序未提供失败原因"
		}
	default:
		done.State = StateFailed
		done.Error = "历史采集程序返回了无效的任务状态"
	}
	if kind == KindNameBackfill {
		written, e := s.settleNameBackfill(ctx, done, appids)
		if e != nil {
			s.log("中文名回填收尾未完成 │ 任务=%d，原因=%v", done.TaskID, e)
			return e
		}
		if written > 0 {
			s.log("社区中文名已回填 │ 任务=%d，写入=%d", done.TaskID, written)
		}
		return s.Settle(ctx, done.TaskID, done.State, written, done.Error)
	}
	names := collectDoneNames(done, appids)
	if len(names) > 0 {
		written, e := s.ApplyNames(ctx, names)
		if e != nil {
			s.log("中文名合流未完成 │ 任务=%d，原因=%v", done.TaskID, e)
		} else if written > 0 {
			s.log("社区中文名已合流 │ 任务=%d，写入=%d", done.TaskID, written)
		}
	}
	merged, e := s.ingestDoneObservations(ctx, done, appids)
	if merged > 0 || e == nil {
		if err := s.gate.WithWrite(ctx, store.PriorityBackground, func(conn *sql.Conn) error {
			_, err := conn.ExecContext(ctx, `UPDATE history_tasks SET checkpoint_json=json_set(
				COALESCE(checkpoint_json,'{}'),'$.rowsAdded',COALESCE(json_extract(checkpoint_json,'$.rowsAdded'),0)+?) WHERE id=?`, merged, done.TaskID)
			return err
		}); err != nil {
			return err
		}
	}
	if e != nil {
		return e
	}
	rowsAfter := s.countHistoryRows(ctx, appids)
	if merged > rowsAfter {
		rowsAfter = merged
	}
	if done.State == StateCompleted {
		if e := s.refreshCoverage(ctx, appids, "引擎批次：completed", taskRegionOverride(dedup)); e != nil {
			return e
		}
	}
	if s.recalc != nil {
		if err := s.recalc(ctx, appids); err != nil {
			return err
		}
	}
	return s.Settle(ctx, done.TaskID, done.State, rowsAfter, done.Error)
}

// reclaimStale running 批次超时未回写 → 任务重回 pending，批次文件移回 pending/。
func (s *Service) reclaimStale(ctx context.Context) (int, error) {
	entries, e := os.ReadDir(s.runningDir)
	if e != nil {
		if os.IsNotExist(e) {
			return 0, nil
		}
		return 0, e
	}
	if len(entries) == 0 {
		return 0, nil
	}
	enabled, e := s.automaticEnabled(ctx)
	if e != nil {
		return 0, e
	}
	paused := map[int64]bool{}
	if !enabled {
		rows, err := s.db.QueryContext(ctx, `SELECT id FROM history_tasks WHERE priority<>0 AND kind<>?
			AND state IN ('pending','running','retry_pending','partial')`, KindNameBackfill)
		if err != nil {
			return 0, err
		}
		defer rows.Close()
		for rows.Next() {
			var id int64
			if e := rows.Scan(&id); e != nil {
				return 0, e
			}
			paused[id] = true
		}
		if e := rows.Err(); e != nil {
			return 0, e
		}
	}
	reclaimed := 0
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		taskID, ok := parseTaskFileID(entry.Name())
		if !ok || taskID == s.activeID || isRegularFile(filepath.Join(s.doneDir, entry.Name())) {
			continue
		}
		info, e := entry.Info()
		if e != nil {
			continue
		}
		if !paused[taskID] && s.now().Sub(info.ModTime()) < time.Duration(s.staleSeconds)*time.Second {
			continue
		}
		if e := os.MkdirAll(s.pendingDir, 0o755); e != nil {
			return reclaimed, e
		}
		runningPath := filepath.Join(s.runningDir, entry.Name())
		pendingPath := filepath.Join(s.pendingDir, entry.Name())
		if e := os.Rename(runningPath, pendingPath); e != nil {
			if !os.IsNotExist(e) {
				s.log("历史采集超时批次移回失败 │ 任务=%d，原因=%v", taskID, e)
			}
			continue
		}
		if paused[taskID] {
			continue
		}
		if e := s.gate.WithWrite(ctx, store.PriorityBackground, func(conn *sql.Conn) error {
			_, e := conn.ExecContext(ctx, `UPDATE history_tasks SET state=?,retries=retries+1,updated_at=? WHERE id=?`,
				StatePending, s.stampNow(), taskID)
			return e
		}); e != nil {
			_ = os.Rename(pendingPath, runningPath)
			s.log("历史采集超时状态回退失败 │ 任务=%d，原因=%v", taskID, e)
			return reclaimed, e
		}
		reclaimed++
	}
	return reclaimed, nil
}

func (s *Service) countHistoryRows(ctx context.Context, appids []int64) int {
	if len(appids) == 0 {
		return 0
	}
	raw, e := json.Marshal(appids)
	if e != nil {
		return 0
	}
	var n int
	if e := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM game_price_history WHERE appid IN (SELECT value FROM json_each(?))`, string(raw)).Scan(&n); e != nil {
		return 0
	}
	return n
}

// ─── 自动补全（P2 监控池缺口扫描）───

// EnqueueApp 用户主动请求（P0）：单游戏首取任务，跳过队头。
func (s *Service) EnqueueApp(ctx context.Context, appid int64) (Task, bool, error) {
	return s.EnqueueAppRegion(ctx, appid, "")
}

// EnqueueAppRegion 支持可选单区覆盖；region 为空时按全部启用区采集。
func (s *Service) EnqueueAppRegion(ctx context.Context, appid int64, region string) (Task, bool, error) {
	scope, e := json.Marshal([]int64{appid})
	if e != nil {
		return Task{}, false, e
	}
	dedup := fmt.Sprintf("app:%d", appid)
	if upper := strings.ToUpper(strings.TrimSpace(region)); upper != "" {
		dedup = fmt.Sprintf("app:%d:%s", appid, upper)
	}
	return s.CreateTask(ctx, dedup, KindFirstFetch, string(scope), 0)
}

func taskRegionOverride(dedupKey string) string {
	const prefix = SourceEngineName + ":" + KindFirstFetch + ":app:"
	if !strings.HasPrefix(dedupKey, prefix) {
		return ""
	}
	rest := strings.TrimPrefix(dedupKey, prefix)
	_, region, ok := strings.Cut(rest, ":")
	if !ok {
		return ""
	}
	return strings.TrimSpace(region)
}

// CollectUncovered 全量成功和自动重试耗尽不再建批，单区成功仅覆盖对应地区，无任务记录时沿用历史数据去重。
func (s *Service) CollectUncovered(ctx context.Context) (int, error) {
	enabled, err := s.automaticEnabled(ctx)
	if err != nil || !enabled {
		return 0, err
	}
	q := `WITH attempts AS (
			SELECT j.value AS appid,h.state,h.priority,
				CASE WHEN h.dedup_key GLOB ? THEN substr(h.dedup_key,-2) END AS region
			FROM history_tasks h, json_each(CASE WHEN json_valid(h.scope_json) THEN h.scope_json ELSE '[]' END) j
			WHERE h.source=? AND h.kind=? AND h.state IN ('completed','failed','partial','retry_pending')
		), collected AS (
			SELECT appid,MAX((state='completed' AND region IS NULL) OR (state='failed' AND priority<>0)) AS settled,
				COUNT(DISTINCT CASE WHEN state='completed' AND region IN (SELECT code FROM crawl_regions WHERE enabled=1) THEN region END) AS regions
			FROM attempts GROUP BY appid
		)
		SELECT DISTINCT s.target_id FROM monitor_sources s
		JOIN monitor_targets t ON t.target_type='game' AND t.target_id=s.target_id
		LEFT JOIN collected c ON c.appid=s.target_id
		WHERE s.target_type='game' AND s.active=1
		  AND CASE WHEN c.appid IS NOT NULL THEN c.settled=0 AND c.regions < (SELECT COUNT(*) FROM crawl_regions WHERE enabled=1)
			ELSE NOT EXISTS(SELECT 1 FROM game_price_history h WHERE h.appid=s.target_id AND COALESCE(h.source,'steam')!='steam')
			 AND NOT EXISTS(SELECT 1 FROM history_coverage h WHERE h.source=? AND h.appid=s.target_id) END
		ORDER BY s.target_id LIMIT ?`
	rows, e := s.db.QueryContext(ctx, q, SourceEngineName+":"+KindFirstFetch+":app:*:??", SourceEngineName, KindFirstFetch, SourceEngineName, s.batchSize)
	if e != nil {
		return 0, e
	}
	defer rows.Close()
	ids := []int64{}
	for rows.Next() {
		var id int64
		if e := rows.Scan(&id); e != nil {
			return 0, e
		}
		ids = append(ids, id)
	}
	if e := rows.Err(); e != nil || len(ids) == 0 {
		return 0, e
	}
	scope, e := json.Marshal(ids)
	if e != nil {
		return 0, e
	}
	dedup := fmt.Sprintf("pool:%s", strings.Join(intsToStrings(ids), "-"))
	_, created, e := s.CreateTask(ctx, dedup, KindFirstFetch, string(scope), 2)
	if e != nil {
		return 0, e
	}
	if !created {
		return 0, nil
	}
	return len(ids), nil
}

func intsToStrings(ids []int64) []string {
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		out = append(out, fmt.Sprintf("%d", id))
	}
	return out
}

// ─── 中文名自动回填（全库缺口 → 批量取名 → 仅补空 name_cn）───

const (
	nameBackfillTaskLimit = 50000
	nameLookupAbsentTTL   = 14 * 24 * time.Hour
	nameLookupFailedTTL   = time.Hour
	nameLookupNamed       = "named"
	nameLookupAbsent      = "absent"
	nameLookupFailed      = "failed"
)

// CollectNameBackfill 扫描缺中文名的游戏并建回填任务；已确认无中文名/失败的在冷却期内跳过。
func (s *Service) CollectNameBackfill(ctx context.Context) (int, error) {
	q := `SELECT g.appid, COALESCE(g.name,''), COALESCE(n.state,''), COALESCE(CAST(n.checked_at AS TEXT),'')
		FROM games g LEFT JOIN game_name_lookup n ON n.appid=g.appid
		WHERE TRIM(COALESCE(g.name_cn,''))='' AND TRIM(COALESCE(g.name,''))!=''
		ORDER BY g.appid`
	rows, e := s.db.QueryContext(ctx, q)
	if e != nil {
		return 0, e
	}
	defer rows.Close()
	now := s.now()
	absentCutoff := stamp(now.Add(-nameLookupAbsentTTL))
	failedCutoff := stamp(now.Add(-nameLookupFailedTTL))
	var ids []int64
	for rows.Next() {
		var appid int64
		var name, state, checkedAt string
		if e := rows.Scan(&appid, &name, &state, &checkedAt); e != nil {
			return 0, e
		}
		if derived.HasChineseName(name, "") {
			continue
		}
		switch state {
		case nameLookupNamed, nameLookupAbsent:
			if checkedAt >= absentCutoff {
				continue
			}
		case nameLookupFailed:
			if checkedAt >= failedCutoff {
				continue
			}
		}
		ids = append(ids, appid)
	}
	if e := rows.Err(); e != nil {
		return 0, e
	}
	rows.Close()
	queued := 0
	for start := 0; start < len(ids); start += nameBackfillTaskLimit {
		end := min(start+nameBackfillTaskLimit, len(ids))
		scope, e := json.Marshal(ids[start:end])
		if e != nil {
			return queued, e
		}
		sum := sha256.Sum256(scope)
		dedup := fmt.Sprintf("names:%x", sum[:16])
		_, created, e := s.CreateTask(ctx, dedup, KindNameBackfill, string(scope), 5)
		if e != nil {
			return queued, e
		}
		if created {
			queued += end - start
		}
	}
	return queued, nil
}

func (s *Service) settleNameBackfill(ctx context.Context, done engineDoneFile, appids []int64) (int, error) {
	inScope := make(map[int64]struct{}, len(appids))
	for _, id := range appids {
		if id > 0 {
			inScope[id] = struct{}{}
		}
	}
	names := make(map[int64]string, len(done.Names))
	for id, name := range done.Names {
		if _, ok := inScope[id]; !ok {
			continue
		}
		if trimmed := strings.TrimSpace(name); trimmed != "" {
			names[id] = trimmed
		}
	}
	written := 0
	e := s.gate.WithWrite(ctx, store.PriorityBackground, func(conn *sql.Conn) error {
		named, e := applyMissingNamesConn(ctx, conn, names, s.now())
		if e != nil {
			return e
		}
		written = len(named)
		now := s.stampNow()
		stmt, e := conn.PrepareContext(ctx, `INSERT INTO game_name_lookup(appid,state,checked_at) VALUES(?,?,?)
			ON CONFLICT(appid) DO UPDATE SET state=excluded.state, checked_at=excluded.checked_at`)
		if e != nil {
			return e
		}
		defer stmt.Close()
		completed := done.State == "completed"
		for id := range inScope {
			raw, ok := names[id]
			state := nameLookupFailed
			switch {
			case ok && derived.HasChineseName(raw, ""):
				state = nameLookupNamed
			case ok || completed:
				state = nameLookupAbsent
			}
			if _, e := stmt.ExecContext(ctx, id, state, now); e != nil {
				return e
			}
		}
		return nil
	})
	return written, e
}
