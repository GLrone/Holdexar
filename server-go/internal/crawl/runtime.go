package crawl

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"holdexar/server-go/internal/crawler"
	"holdexar/server-go/internal/crawler/dbwriter"
	"holdexar/server-go/internal/derived"
	"holdexar/server-go/internal/events"
	"holdexar/server-go/internal/jobrun"
	"holdexar/server-go/internal/netcheck"
	"holdexar/server-go/internal/occupancy"
	"holdexar/server-go/internal/priceevents"
	"holdexar/server-go/internal/proxypool"
	"holdexar/server-go/internal/sched"
	"holdexar/server-go/internal/store"
	"holdexar/server-go/internal/storebrowse"
	"holdexar/server-go/internal/timeutil"
)

var ErrBusy = errors.New("价格更新正在进行")
var errUserStopped = errors.New("用户已停止")
var errJobTimeout = errors.New("抓取任务执行超时")

const maxScheduledBackfillGames = 5000

type Options struct {
	Fetch          func(context.Context, []int64, string, string, bool) (map[int64]storebrowse.Item, error)
	Board          func(context.Context, string) ([]int64, error)
	Now            func() time.Time
	EventKey       func(time.Time) *string
	Log            func(string, ...any)
	AfterJob       func(context.Context, []int64) error
	AfterCycle     func(context.Context, int64) error
	AfterRepair    func(context.Context) error
	AfterIdle      func(bool)
	Recorder       *jobrun.Recorder
	ProxyLanes     func(context.Context) ([]proxypool.CrawlLane, error)
	WaitForProxy   func(context.Context)
	PrepareProxy   func(context.Context)
	NetworkBlocked func(context.Context) bool
	NetCheck       *netcheck.Checker
	StoreBrowseURL string
	JobTimeout     time.Duration
	GridInterval   time.Duration
	RepairInterval time.Duration
	RepairCooldown time.Duration
	RepairStartup  time.Duration
	DataDir        string
}

type Runtime struct {
	db               *sql.DB
	gate             *store.WriteGate
	bus              *events.Bus
	planner          *Planner
	opts             Options
	mu               sync.Mutex
	busy             bool
	closing          bool
	scheduled        int
	cancel           context.CancelFunc
	interrupt        context.CancelFunc
	jobCancel        context.CancelFunc
	workCancel       context.CancelFunc
	routeCancel      context.CancelCauseFunc
	routeDirect      bool
	owner            context.Context
	jobID, cycleID   int64
	jobKind, jobPlan string
	jobTotal         int
	jobDone          int
	jobOk            int
	jobFail          int
	jobQSize         int
	jobSpeed         float64
	jobCount         int
	scheduler        *sched.Scheduler

	// ImportAppids 注入目录导入处理（避免 crawl→games→wishlist 测试依赖成环；nil 返回 503）。
	ImportAppids func(ctx context.Context, appids []any) (map[string]any, error)
}

func New(db *sql.DB, gate *store.WriteGate, bus *events.Bus, opts Options) *Runtime {
	if opts.Now == nil {
		opts.Now = timeutil.Now
	}
	if opts.Log == nil {
		opts.Log = func(string, ...any) {}
	}
	if bus == nil {
		bus = events.NewBus()
	}
	return &Runtime{db: db, gate: gate, bus: bus, opts: opts, planner: &Planner{DB: db, Gate: gate, Now: opts.Now, Board: opts.Board, Log: opts.Log}}
}

func (r *Runtime) now() time.Time  { return r.opts.Now().In(beijing) }
func timestamp(t time.Time) string { return timeutil.FormatMicro(t) }

var beijing = timeutil.Beijing

func (r *Runtime) begin(parent context.Context) (context.Context, func(), error) {
	if err := parent.Err(); err != nil {
		return nil, nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closing {
		return nil, nil, context.Canceled
	}
	if r.busy {
		return nil, nil, ErrBusy
	}
	if err := occupancy.BeginCrawl(fmt.Sprintf("go-price:%p", r)); err != nil {
		return nil, nil, err
	}
	ctx, cancel := context.WithCancelCause(parent)
	r.busy = true
	r.owner = parent
	r.cancel = func() { cancel(errUserStopped) }
	r.interrupt = func() { cancel(context.Canceled) }
	return ctx, func() {
		cancel(nil)
		r.mu.Lock()
		r.busy = false
		r.cancel = nil
		r.interrupt = nil
		r.owner = nil
		r.jobID = 0
		r.cycleID = 0
		r.jobKind = ""
		r.jobPlan = ""
		r.jobTotal = 0
		r.jobDone = 0
		r.jobOk = 0
		r.jobFail = 0
		r.jobQSize = 0
		r.jobSpeed = 0
		r.jobCount = 0
		occupancy.EndCrawl()
		r.bus.Publish("crawl.idle")
		r.mu.Unlock()
		if r.opts.AfterIdle != nil {
			r.opts.AfterIdle(errors.Is(context.Cause(ctx), errUserStopped))
		}
	}, nil
}

func (r *Runtime) Stop(jobID int64) bool {
	return r.StopJob(jobID, true)
}

func (r *Runtime) StopJob(jobID int64, chain bool) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.busy || (jobID != 0 && jobID != r.jobID) {
		return false
	}
	if !chain {
		if r.jobCancel == nil {
			return false
		}
		r.jobCancel()
	} else {
		r.cancel()
	}
	return true
}

func (r *Runtime) Run(parent context.Context, kind string, specs []Spec) (cycleID int64, err error) {
	ctx, release, err := r.begin(parent)
	if err != nil {
		return 0, err
	}
	shouldNotify := false
	func() {
		defer release()
		cycleID, err = r.runCycle(ctx, kind, specs, nil)
		shouldNotify = ctx.Err() == nil
	}()
	if err == nil && shouldNotify && r.opts.AfterCycle != nil {
		if notificationErr := r.opts.AfterCycle(parent, cycleID); notificationErr != nil {
			r.opts.Log("价格更新已完成，本轮提醒发送未完成：%v", notificationErr)
		}
	}
	return cycleID, err
}

func (r *Runtime) PoolAppIDs(ctx context.Context) ([]int64, error) {
	return r.planner.ResolveScope(ctx, "pool", nil)
}

func (r *Runtime) runCycle(ctx context.Context, kind string, specs []Spec, onStart func(int64)) (cycleID int64, err error) {
	if kind == "" {
		kind = "manual"
	}
	started := r.now()
	err = r.gate.WithWrite(ctx, store.PriorityBackground, func(conn *sql.Conn) error {
		result, e := conn.ExecContext(ctx, `INSERT INTO price_cycles(kind,status,scope,started_at,batches_done) VALUES(?,'planning','pool',?,0)`, kind, timestamp(started))
		if e != nil {
			return e
		}
		cycleID, e = result.LastInsertId()
		return e
	})
	if err != nil {
		return 0, err
	}
	r.mu.Lock()
	r.cycleID = cycleID
	r.mu.Unlock()
	r.opts.Log("价格更新周期 %d 已开始 │ 模式=%s，阶段=[%s]", cycleID, kind, cycleStagesPlannedText(specs))
	defer func() {
		if err != nil {
			if e := r.finishCycle(context.Background(), cycleID, "failed", err.Error(), cycleStagesDoneText(specs)); e != nil {
				r.opts.Log("价格更新收尾失败：%v", e)
			}
		}
	}()
	regions, err := r.planner.Regions(ctx, nil)
	if err != nil {
		return cycleID, err
	}
	allIDs := []int64{}
	full := map[int64]bool{}
	sparse := map[int64][]string{}
	codes := regionCodes(regions)
	batches := 0
	resolve := func(spec *Spec) {
		ids := spec.ResolvedAppIDs
		var err error
		if ids == nil && kind == "scheduled" && spec.Scope == "catalog" {
			ids, err = r.planner.weeklyCatalog(ctx, r.interval(ctx))
		} else if ids == nil {
			ids, err = r.planner.ResolveScope(ctx, spec.Scope, spec.AppIDs)
		}
		if err != nil {
			spec.Execution = map[string]any{"state": "deferred", "reason": err.Error()}
			return
		}
		spec.ResolvedAppIDs = []int64{}
		spec.ResolvedRegions = codes
		remainingBackfill := -1
		if spec.Scope == "discounts" || spec.Scope == "specials" {
			remainingBackfill = max(0, maxScheduledBackfillGames-len(full))
		}
		for _, id := range ids {
			if remainingBackfill == 0 {
				break
			}
			if !full[id] {
				full[id] = true
				if sparse[id] == nil {
					allIDs = append(allIDs, id)
				}
				spec.ResolvedAppIDs = append(spec.ResolvedAppIDs, id)
				if remainingBackfill > 0 {
					remainingBackfill--
				}
			}
		}
	}
	// 常规阶段预留整组地区。后取的榜单只需与已补抓的配对去重。
	reservePair := func(id int64, region string, missing bool) bool {
		prior := sparse[id]
		if prior == nil {
			if !missing {
				return true
			}
			if full[id] {
				prior = codes
			} else {
				allIDs = append(allIDs, id)
			}
		}
		if slices.Contains(prior, region) {
			return false
		}
		sparse[id] = append(prior, region)
		return true
	}
	for i := range specs {
		if specs[i].Scope != "" && specs[i].Scope != "specials" {
			resolve(&specs[i])
			batches += (len(specs[i].ResolvedAppIDs) + 299) / 300 * len(regions)
		}
	}
	saveTargets := func() error {
		expected := jsonString(priceevents.CycleScope{AppIDs: allIDs, Regions: codes, Sparse: sparse})
		planned := jsonString(specs)
		return r.gate.WithWrite(ctx, store.PriorityBackground, func(conn *sql.Conn) error {
			_, e := conn.ExecContext(ctx, `UPDATE price_cycles SET expected_json=?,specs_json=?,batches_expected=?,status='running',running_at=COALESCE(running_at,?) WHERE id=? AND status IN ('planning','running')`, expected, planned, batches, timestamp(r.now()), cycleID)
			return e
		})
	}
	if err = saveTargets(); err != nil {
		return cycleID, err
	}
	statuses := []string{}
	deferred := false
	hasPartialFailure := false
	networkBlocked := false
	for i := range specs {
		spec := &specs[i]
		stagePlan, stageLabel := resolveSpecPlan(*spec)
		if ctx.Err() != nil {
			state := "deferred"
			if errors.Is(context.Cause(ctx), errUserStopped) {
				state = "cancelled"
			}
			spec.Execution = map[string]any{"state": state}
			continue
		}
		cycleStrategy, routeErr := r.strategy(ctx)
		if routeErr != nil {
			return cycleID, routeErr
		}
		if cycleStrategy != "direct_only" && r.opts.NetworkBlocked != nil && r.opts.NetworkBlocked(ctx) {
			for j := i; j < len(specs); j++ {
				specs[j].Execution = map[string]any{"state": "deferred", "reason": networkBlockedReason}
			}
			deferred = true
			networkBlocked = true
			r.opts.Log("价格更新周期 %d 暂停：%s", cycleID, networkBlockedReason)
			if onStart != nil {
				return cycleID, errNetworkBlocked
			}
			break
		}
		if spec.Scope == "specials" {
			if len(full) >= maxScheduledBackfillGames {
				spec.ResolvedAppIDs = []int64{}
			}
			resolve(spec)
		}
		if spec.Execution != nil && spec.Execution["state"] == "deferred" {
			deferred = true
			r.opts.Log("价格更新周期 %d 的 %s（%s）阶段未完成：%v", cycleID, stageLabel, stagePlan, spec.Execution["reason"])
			continue
		}
		var tasks []TargetBatch
		jobScope := "appids"
		if spec.Scope == "" {
			tasks, err = r.planner.Missing(ctx, 24*time.Hour)
			jobScope = ""
		} else {
			tasks = makeBatches(spec.ResolvedAppIDs, regions)
		}
		if err != nil {
			spec.Execution = map[string]any{"state": "deferred", "reason": err.Error()}
			deferred = true
			r.opts.Log("价格更新周期 %d 的 %s（%s）阶段未完成：%v", cycleID, stageLabel, stagePlan, err)
			err = nil
			continue
		}
		if spec.Scope == "" || spec.Scope == "specials" {
			filtered := tasks[:0]
			for _, task := range tasks {
				ids := task.AppIDs[:0]
				for _, id := range task.AppIDs {
					if reservePair(id, task.Region, spec.Scope == "") {
						ids = append(ids, id)
					} else {
						jobScope = ""
					}
				}
				if len(ids) > 0 {
					filtered = append(filtered, TargetBatch{AppIDs: ids, Region: task.Region})
				}
			}
			tasks = filtered
			batches += len(tasks)
			if len(tasks) > 0 {
				if err = saveTargets(); err != nil {
					return cycleID, err
				}
			}
		}
		if len(tasks) == 0 {
			spec.Execution = map[string]any{"state": "empty"}
			r.opts.Log("价格更新周期 %d 跳过空阶段 │ 阶段=%s(%s)", cycleID, stageLabel, stagePlan)
			continue
		}
		r.opts.Log("价格更新周期 %d 进入阶段 │ 阶段=%s(%s)，待抓=%d 批", cycleID, stageLabel, stagePlan, len(tasks))
		jobKind := spec.Kind
		if jobKind == "" {
			jobKind = "scheduled"
		}
		var jobID int64
		var state string
		jobID, state, err = r.runJob(ctx, cycleID, jobKind, jobScope, stagePlan, kind, tasks, regions, onStart)
		if onStart != nil && jobID == 0 && err != nil {
			return cycleID, err
		}
		onStart = nil
		if jobID > 0 && ctx.Err() == nil && state != "stopped" {
			ids := []int64{}
			for _, task := range tasks {
				ids = append(ids, task.AppIDs...)
			}
			r.afterJob(ctx, ids)
		}
		spec.Execution = map[string]any{"state": "done"}
		if jobID > 0 {
			spec.Execution["jobId"] = jobID
			statuses = append(statuses, state)
		}
		var failed, success int
		if jobID > 0 {
			if e := r.db.QueryRowContext(context.Background(), `SELECT COALESCE(json_extract(stats_json,'$.failed'),0),COALESCE(json_extract(stats_json,'$.success'),0) FROM crawl_jobs WHERE id=?`, jobID).Scan(&failed, &success); e != nil {
				return cycleID, e
			}
			if failed > 0 {
				hasPartialFailure = true
			}
		}
		if errors.Is(context.Cause(ctx), errUserStopped) || state == "stopped" {
			spec.Execution["state"] = "cancelled"
		} else if err != nil || state == "failed" || (failed > 0 && success == 0) {
			spec.Execution["state"] = "deferred"
			if err != nil {
				spec.Execution["reason"] = err.Error()
			} else {
				spec.Execution["reason"] = "本阶段尚未取得可保存的价格结果"
			}
			deferred = true
			r.opts.Log("价格更新周期 %d 的 %s（%s）阶段未完成：%v", cycleID, stageLabel, stagePlan, spec.Execution["reason"])
		}
		err = nil
		if e := r.saveSpecs(context.Background(), cycleID, specs); e != nil {
			return cycleID, e
		}
	}
	if err = r.saveSpecs(context.Background(), cycleID, specs); err != nil {
		return cycleID, err
	}
	terminal := "completed"
	reason := ""
	enteredRepairing := false
	if ctx.Err() == nil {
		_, _, repairCooldown, _ := r.repairTiming()
		checkCooldown := repairCooldown + max(0, r.now().Sub(started))
		pending, e := r.planner.Missing(ctx, checkCooldown)
		if e != nil {
			return cycleID, e
		}
		if len(pending) > 0 {
			enteredRepairing = true
			if e = r.gate.WithWrite(ctx, store.PriorityBackground, func(conn *sql.Conn) error {
				_, e := conn.ExecContext(ctx, "UPDATE price_cycles SET status='repairing',repairing_at=? WHERE id=? AND status='running'", timestamp(r.now()), cycleID)
				return e
			}); e != nil {
				return cycleID, e
			}
		}
	}
	if ctx.Err() != nil {
		terminal = "failed"
		reason = "进程退出中断，未完成地区将自动补全"
		if errors.Is(context.Cause(ctx), errUserStopped) {
			terminal = "cancelled"
			reason = "用户已停止"
		}
	} else {
		hasDone, hasOther := false, false
		for _, s := range statuses {
			if s == "done" {
				hasDone = true
			} else {
				hasOther = true
			}
		}
		if len(statuses) == 0 && len(allIDs)*len(regions) > 0 || len(statuses) > 0 && !hasDone {
			terminal = "failed"
			reason = "本轮没有成功完成的抓取阶段"
		} else if deferred || hasOther || hasPartialFailure || enteredRepairing {
			terminal = "partial"
			reason = "本轮有未更新的游戏，已保留并将在后续更新中优先补跑"
		}
		if networkBlocked {
			reason = networkBlockedReason
		}
	}
	finishCtx := context.Background()
	if err = r.gate.WithWrite(finishCtx, store.PriorityBackground, func(conn *sql.Conn) error {
		_, e := conn.ExecContext(finishCtx, `UPDATE price_cycles SET status='finalizing',finalizing_at=?,event_retry_json=CASE WHEN ? THEN '{}' END WHERE id=? AND status IN ('running','repairing')`, timestamp(r.now()), ctx.Err() == nil, cycleID)
		return e
	}); err != nil {
		return cycleID, err
	}
	r.bus.Publish("price_cycle.finalizing", events.KV{Key: "cycleId", Val: cycleID})
	if ctx.Err() == nil {
		if _, e := priceevents.New(r.db, r.gate).Finalize(finishCtx, cycleID); e != nil {
			r.opts.Log("价格变化待恢复 │ 周期=%d，原因=%v", cycleID, e)
			if terminal == "completed" {
				terminal, reason = "partial", priceevents.PendingMessage
			}
		}
	}
	if err = r.freezeStats(finishCtx, cycleID, allIDs, regions, started, r.now()); err != nil {
		return cycleID, err
	}
	err = r.finishCycle(finishCtx, cycleID, terminal, reason, cycleStagesDoneText(specs))
	return cycleID, err
}

func (r *Runtime) saveSpecs(ctx context.Context, id int64, specs []Spec) error {
	return r.gate.WithWrite(ctx, store.PriorityBackground, func(conn *sql.Conn) error {
		_, e := conn.ExecContext(ctx, "UPDATE price_cycles SET specs_json=? WHERE id=?", jsonString(specs), id)
		return e
	})
}
func (r *Runtime) finishCycle(ctx context.Context, id int64, status, reason, stageSummary string) error {
	changed := false
	err := r.gate.WithWrite(ctx, store.PriorityBackground, func(conn *sql.Conn) error {
		result, e := conn.ExecContext(ctx, `UPDATE price_cycles SET status=?,finished_at=?,error=? WHERE id=? AND status IN ('planning','running','repairing','finalizing')`, status, timestamp(r.now()), nullable(reason), id)
		if e != nil {
			return e
		}
		n, e := result.RowsAffected()
		changed = n > 0
		return e
	})
	if err == nil && changed {
		r.opts.Log("价格更新周期 %d 已结束：%s │ 阶段=%s", id, status, stageSummary)
		r.bus.Publish("price_cycle.completed", events.KV{Key: "cycleId", Val: id}, events.KV{Key: "status", Val: status})
	}
	return err
}

func jsonString(v any) string { b, _ := json.Marshal(v); return string(b) }
func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}
func regionCodes(regions []Region) []string {
	codes := make([]string, 0, len(regions))
	for _, r := range regions {
		codes = append(codes, strings.ToLower(r.Code))
	}
	return codes
}
func makeBatches(ids []int64, regions []Region) []TargetBatch {
	tasks := []TargetBatch{}
	for _, region := range regions {
		for _, batch := range storebrowse.PlanBatches(ids, region.Code, "english", false, 300) {
			tasks = append(tasks, TargetBatch{AppIDs: batch, Region: strings.ToLower(region.Code)})
		}
	}
	return tasks
}

func (r *Runtime) runJob(ctx context.Context, cycleID int64, kind, scope, rawPlan, trigger string, tasks []TargetBatch, regions []Region, onStart func(int64)) (jobID int64, status string, err error) {
	plan, label := resolvePlan(kind, scope)
	if rawPlan != "" {
		plan, label = resolvePlan(rawPlan, scope)
	}
	if plan == "" {
		plan, label = resolvePlan("manual", "")
	}
	strategy, e := r.strategy(ctx)
	if e != nil {
		return 0, "", e
	}
	trace := &proxyRunTrace{exits: map[string]proxypool.ExitStatsRow{}, nodes: map[string]string{}, errors: map[string]int{}}
	var transport crawlTransport
	proxyMode := strategy != "direct_only"
	if proxyMode {
		transport, e = r.planProxyTransport(ctx, kind, trace)
	} else {
		transport, e = r.directTransport(ctx)
	}
	if e != nil {
		return 0, "", e
	}
	ids := []int64{}
	seen := map[int64]bool{}
	for _, task := range tasks {
		for _, id := range task.AppIDs {
			if !seen[id] {
				seen[id] = true
				ids = append(ids, id)
			}
		}
	}
	started := r.now()
	var timeoutCancel context.CancelFunc
	if r.opts.JobTimeout > 0 {
		ctx, timeoutCancel = context.WithTimeoutCause(ctx, r.opts.JobTimeout, errJobTimeout)
		defer timeoutCancel()
	}
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	stats := map[string]any{"plan": plan, "trigger": trigger, "total": len(tasks), "processed": 0, "success": 0, "failed": 0, "targetStartedAt": started.Format("2006-01-02T15:04:05.000000")}
	if scope == "" {
		frozen := []map[string]any{}
		for _, task := range tasks {
			frozen = append(frozen, map[string]any{"appids": task.AppIDs, "region": strings.ToUpper(task.Region)})
		}
		stats["targets"] = map[string]any{"tasks": frozen}
	} else {
		upper := []string{}
		for _, reg := range regions {
			upper = append(upper, strings.ToUpper(reg.Code))
		}
		stats["targets"] = map[string]any{"appids": ids, "regions": upper}
	}
	err = r.gate.WithWrite(ctx, store.PriorityBackground, func(conn *sql.Conn) error {
		result, e := conn.ExecContext(ctx, `INSERT INTO crawl_jobs(kind,status,mode,regions_json,stats_json,started_at,cycle_id) VALUES(?,'running','app',?,?,?,?)`, kind, jsonString(regionCodes(regions)), jsonString(stats), timestamp(started), nullableID(cycleID))
		if e != nil {
			return e
		}
		jobID, e = result.LastInsertId()
		return e
	})
	if err != nil {
		return 0, "", err
	}
	r.mu.Lock()
	r.jobID = jobID
	r.jobKind = kind
	r.jobPlan = plan
	r.jobTotal = len(tasks)
	r.jobDone = 0
	r.jobOk = 0
	r.jobFail = 0
	r.jobQSize = 0
	r.jobSpeed = 0
	r.jobCount = len(ids)
	if cycleID != 0 {
		r.cycleID = cycleID
	}
	r.jobCancel = func() { cancel(errUserStopped) }
	workCtx, cancelWork := context.WithCancel(r.owner)
	r.workCancel = cancelWork
	r.mu.Unlock()
	defer cancelWork()
	r.opts.Log("价格任务 %d 已开始，归属周期 %d │ 计划=%s(%s)，触发=%s，范围=%d 款/%d 区，共 %d 批", jobID, cycleID, label, plan, trigger, len(ids), len(regions), len(tasks))
	r.bus.Publish("job.started",
		events.KV{Key: "job_id", Val: jobID},
		events.KV{Key: "cycle_id", Val: nullableID(cycleID)},
		events.KV{Key: "kind", Val: kind},
		events.KV{Key: "plan", Val: plan},
		events.KV{Key: "trigger", Val: trigger},
		events.KV{Key: "scope", Val: scope},
		events.KV{Key: "count", Val: len(ids)},
		events.KV{Key: "total", Val: len(tasks)},
		events.KV{Key: "regions", Val: regionCodes(regions)},
	)
	if onStart != nil {
		onStart(jobID)
	}
	status = "failed"
	var proxyRunID int64
	defer func() {
		if ctx.Err() != nil {
			status = "failed"
			if errors.Is(context.Cause(ctx), errUserStopped) {
				status = "stopped"
			} else if err == nil {
				if cause := context.Cause(ctx); cause != nil {
					err = cause
				} else {
					err = ctx.Err()
				}
			}
		}
		finishCtx := context.Background()
		if e := r.finishJob(finishCtx, jobID, cycleID, kind, plan, label, status, stats, err); e != nil {
			err = errors.Join(err, e)
		}
		r.finishProxyRun(finishCtx, proxyRunID, trace, started, ctx.Err() != nil, stats, err)
		r.mu.Lock()
		r.jobID = 0
		r.jobKind = ""
		r.jobPlan = ""
		r.jobTotal = 0
		r.jobDone = 0
		r.jobOk = 0
		r.jobFail = 0
		r.jobQSize = 0
		r.jobSpeed = 0
		r.jobCount = 0
		if cycleID == 0 {
			r.cycleID = 0
		}
		r.jobCancel = nil
		r.workCancel = nil
		r.routeCancel = nil
		r.mu.Unlock()
		if cycleID == 0 && status != "stopped" && ctx.Err() == nil {
			r.afterJob(ctx, ids)
		}
	}()
	proxyRunID = r.startProxyRun(ctx, jobID, transport, regions, started)
	allMeta := ids
	if plan == "catalog" {
		extra, err := r.planner.metadataOnly(ctx, r.interval(ctx))
		if err != nil {
			return jobID, status, err
		}
		allMeta = append(append([]int64{}, ids...), extra...)
	}
	metadata, e := r.loadMetadata(ctx, allMeta)
	if e != nil {
		return jobID, status, e
	}
	metadataIDs := make([]int64, 0, len(ids))
	for _, id := range allMeta {
		old, known := metadata[id]
		if plan == "catalog" || needsMetadataPrefetch(old, known) || (plan == "pool" && old.UpdatedAt.Format(time.DateOnly) != r.now().Format(time.DateOnly)) {
			metadataIDs = append(metadataIDs, id)
		}
	}
	route := &jobRoute{transport: transport, kind: kind, trace: trace}
	localized, e := r.prefetchMetadata(ctx, workCtx, metadataIDs, route)
	if e != nil {
		return jobID, status, e
	}
	if ctx.Err() != nil {
		return jobID, status, nil
	}
	games := map[int64]dbwriter.GameData{}
	for _, id := range allMeta {
		old, has := metadata[id]
		var preserved *dbwriter.GameData
		if has {
			preserved = &old
		}
		game, ok := storebrowse.BuildGame(id, localized["schinese"][id], localized["english"][id], preserved, r.now())
		if ok && (has || game.Name != nil) {
			games[id] = game
		}
	}
	writer := dbwriter.NewWriter(r.db, r.gate)
	writer.Now = r.now
	writer.EventKey = r.opts.EventKey
	writer.Log = r.opts.Log
	writer.SeriesOverrides, _ = derived.LoadSeriesOverrides(r.opts.DataDir)
	if e := writer.LoadFxRates(ctx); e != nil {
		r.opts.Log("汇率读取失败：%v", e)
	}
	if err := saveFetchedMetadata(ctx, writer, games, localized); err != nil {
		return jobID, status, err
	}
	currencies := map[string]string{}
	for _, reg := range regions {
		currencies[strings.ToLower(reg.Code)] = reg.Currency
	}
	if e := r.loadTaskCurrencies(ctx, tasks, currencies); e != nil {
		return jobID, status, e
	}
	var resultMu sync.Mutex
	unpersisted, skipped := []string{}, []string{}
	comingSoon := []int64{}
	expectedRegions := map[int64]int{}
	for _, task := range tasks {
		for _, id := range task.AppIDs {
			expectedRegions[id]++
		}
	}
	invisibleRegions := map[int64]int{}
	router := crawler.NewRouter()
	err = router.Register("app", func(taskCtx *crawler.Context) error {
		task := taskCtx.Task.Body.(TargetBatch)
		fetch := taskCtx.Client.(crawlFetch)
		items, fetchErr := r.fetchWithNetCheck(ctx, route.request, fetch, task.AppIDs, task.Region, "english", false)
		if fetchErr != nil && context.Cause(route.request) == crawler.ErrReschedule {
			return crawler.ErrReschedule
		}
		// 本机断网或等待恢复期间被取消时直接中止，禁止把网络故障记成缺失账本。
		if fetchErr != nil && (ctx.Err() != nil || r.opts.NetCheck.IsOffline()) {
			return fetchErr
		}
		if fetchErr != nil && taskCtx.RetryLane() {
			return crawler.ErrRetryLane
		}
		var local map[int64]dbwriter.GameData
		var metadataErr error
		if fetchErr == nil {
			local, metadataErr = r.regionalGames(ctx, route.request, fetch, task, items, games)
			if metadataErr != nil && context.Cause(route.request) == crawler.ErrReschedule {
				return crawler.ErrReschedule
			}
		}
		entries := []dbwriter.BatchEntry{}
		missing := []dbwriter.RegionPair{}
		noPrice := []dbwriter.RegionPair{}
		clearMissing := []dbwriter.RegionPair{}
		types := map[int64]string{}
		tags := map[int64][][2]int64{}
		discoveries := map[int64]dbwriter.BundleDiscovery{}
		skip := func(id int64) {
			clearMissing = append(clearMissing, dbwriter.RegionPair{AppID: id, RegionCode: task.Region})
			resultMu.Lock()
			skipped = append(skipped, fmt.Sprintf("%d:%s", id, strings.ToUpper(task.Region)))
			resultMu.Unlock()
		}
		for _, id := range task.AppIDs {
			game, known := games[id]
			item, has := items[id]
			if !known {
				game, known = local[id]
			}
			if !known {
				if fetchErr == nil && !storebrowse.IsVisible(item) {
					skip(id)
				} else {
					resultMu.Lock()
					unpersisted = append(unpersisted, fmt.Sprintf("%d:%s", id, strings.ToUpper(task.Region)))
					resultMu.Unlock()
					if fetchErr == nil && metadataErr == nil {
						metadataErr = fmt.Errorf("目标地区未返回可用的游戏名称")
					}
				}
				continue
			}
			if (fetchErr != nil || !has) && game.Type != nil && *game.Type != "GAME" && *game.Type != "DLC" {
				skip(id)
				continue
			}
			if fetchErr != nil {
				missing = append(missing, dbwriter.RegionPair{AppID: id, RegionCode: task.Region})
				continue
			}
			if !has {
				noPrice = append(noPrice, dbwriter.RegionPair{AppID: id, RegionCode: task.Region})
				continue
			}
			if rows := storebrowse.Tags(item); len(rows) > 0 {
				tags[id] = rows
			}
			entry, state, _ := storebrowse.Classify(id, task.Region, currencies[task.Region], item, game)
			if state == "skip" {
				if game.Type != nil {
					types[id] = *game.Type
				}
				skip(id)
				continue
			}
			// 即将推出且无购买选项时标 COMING_SOON 暂缓并清 missing，待后续复查转正。
			if (state == "missing" || state == "locked") && storebrowse.ComingSoon(item) {
				clearMissing = append(clearMissing, dbwriter.RegionPair{AppID: id, RegionCode: task.Region})
				resultMu.Lock()
				comingSoon = append(comingSoon, id)
				skipped = append(skipped, fmt.Sprintf("%d:%s", id, strings.ToUpper(task.Region)))
				resultMu.Unlock()
				continue
			}
			if state == "missing" {
				// 库内已知未发售行仅清误标 missing 跳过落账，防覆写 import 分类或每拍空转。
				if releaseInFuture(game.ReleaseDate, r.now()) {
					skip(id)
					continue
				}
				noPrice = append(noPrice, dbwriter.RegionPair{AppID: id, RegionCode: task.Region})
				continue
			}
			if state == "locked" && item != nil && !storebrowse.IsVisible(item) && !storebrowse.IsCountryRestricted(item) {
				resultMu.Lock()
				invisibleRegions[id]++
				resultMu.Unlock()
			}
			entries = append(entries, entry)
		}
		for i := range entries {
			for _, d := range storebrowse.BundleDiscoveries(items[entries[i].Game.AppID]) {
				if _, dup := discoveries[d.BundleID]; !dup {
					discoveries[d.BundleID] = d
				}
			}
		}
		var discoveryList []dbwriter.BundleDiscovery
		if len(discoveries) > 0 {
			discoveryList = make([]dbwriter.BundleDiscovery, 0, len(discoveries))
			for _, d := range discoveries {
				discoveryList = append(discoveryList, d)
			}
		}
		results, auxRes, writeErr := writer.UpsertBatchWithAux(workCtx, entries, dbwriter.AuxBatch{
			Types:        types,
			ClearMissing: clearMissing,
			Tags:         tags,
			Discoveries:  discoveryList,
			Missing:      missing,
			NoPrice:      noPrice,
		})
		for i, ok := range results {
			if !ok {
				resultMu.Lock()
				unpersisted = append(unpersisted, fmt.Sprintf("%d:%s", entries[i].Game.AppID, strings.ToUpper(task.Region)))
				resultMu.Unlock()
			}
		}
		if auxRes.WriteErr != nil {
			writeErr = errors.Join(writeErr, auxRes.WriteErr)
		}
		if auxRes.TagsErr != nil {
			r.opts.Log("游戏标签保存失败：%v", auxRes.TagsErr)
		}
		if auxRes.BundleErr != nil {
			r.opts.Log("捆绑包发现桩落库失败：%v", auxRes.BundleErr)
		}
		if writeErr != nil {
			resultMu.Lock()
			for _, entry := range entries {
				unpersisted = append(unpersisted, fmt.Sprintf("%d:%s", entry.Game.AppID, strings.ToUpper(task.Region)))
			}
			resultMu.Unlock()
		}
		if auxRes.MissingErr != nil {
			resultMu.Lock()
			for _, pair := range missing {
				unpersisted = append(unpersisted, fmt.Sprintf("%d:%s", pair.AppID, strings.ToUpper(pair.RegionCode)))
			}
			for _, pair := range noPrice {
				unpersisted = append(unpersisted, fmt.Sprintf("%d:%s", pair.AppID, strings.ToUpper(pair.RegionCode)))
			}
			resultMu.Unlock()
			writeErr = errors.Join(writeErr, auxRes.MissingErr)
		}
		return errors.Join(fetchErr, metadataErr, writeErr)
	})
	if err != nil {
		return jobID, status, err
	}
	progress := func(p crawler.Progress) {
		r.mu.Lock()
		r.jobTotal = p.Total
		r.jobDone = p.Done
		r.jobOk = p.Ok
		r.jobFail = p.Fail
		r.jobQSize = p.Queued
		r.jobSpeed = p.Speed
		r.mu.Unlock()
		r.bus.Publish("crawl.progress",
			events.KV{Key: "job_id", Val: jobID},
			events.KV{Key: "cycle_id", Val: nullableID(cycleID)},
			events.KV{Key: "plan", Val: plan},
			events.KV{Key: "done", Val: p.Done},
			events.KV{Key: "ok", Val: p.Ok},
			events.KV{Key: "fail", Val: p.Fail},
			events.KV{Key: "total", Val: p.Total},
			events.KV{Key: "qsize", Val: p.Queued},
			events.KV{Key: "speed", Val: p.Speed},
		)
	}
	sink := crawler.WithErrorSink(func(task crawler.Task, e error) {
		trace.noteError(e)
		r.opts.Log("价格任务 %d [%s] 的 %s 批次未完成：%v", jobID, label, task.ID, e)
	})
	work := make([]crawler.Task, 0, len(tasks))
	for i, task := range tasks {
		work = append(work, crawler.Task{ID: fmt.Sprintf("%s:%d", task.Region, i), Type: "app", Body: task})
	}
	counts, routeErr := r.runBatches(ctx, workCtx, route, router, work, progress, sink)
	if len(comingSoon) > 0 {
		if e := writer.MarkComingSoonBatch(workCtx, comingSoon); e != nil {
			r.opts.Log("标记即将推出暂缓失败：%v", e)
		}
	}
	if ctx.Err() == nil && len(invisibleRegions) > 0 {
		delisted := []int64{}
		for id, count := range invisibleRegions {
			if exp := expectedRegions[id]; exp > 0 && count >= exp {
				delisted = append(delisted, id)
			}
		}
		if len(delisted) > 0 {
			if marked, e := writer.MarkRemovedStrikeBatch(workCtx, delisted, 3); e != nil {
				r.opts.Log("下架计数更新失败：%v", e)
			} else if len(marked) > 0 {
				r.opts.Log("检测到连续不可见游戏并标记下架 │ 数量=%d", len(marked))
			}
		}
	}
	stats["processed"] = counts.Done
	stats["success"] = counts.Ok
	stats["failed"] = counts.Fail
	if routeErr != nil {
		return jobID, status, routeErr
	}
	stats["unpersistedUnits"] = uniqueStrings(unpersisted)
	stats["skipUnits"] = uniqueStrings(skipped)
	stats["elapsed_seconds"] = r.now().Sub(started).Seconds()
	stats["skipped_no_discount"] = 0
	stats["discount_ended"] = 0
	status = "done"
	if len(unpersisted) > 0 {
		status = "failed"
		err = fmt.Errorf("部分地区数据未能保存，将自动补全")
	}
	return jobID, status, err
}

func (r *Runtime) fetchWithNetCheck(ctx, workCtx context.Context, fetch crawlFetch, ids []int64, cc, lang string, extras bool) (map[int64]storebrowse.Item, error) {
	for {
		if workCtx.Err() != nil {
			return nil, workCtx.Err()
		}
		if r.opts.NetCheck.IsOffline() {
			if !r.opts.NetCheck.WaitUntilOnline(ctx) {
				return nil, ctx.Err()
			}
		}
		items, err := fetch(workCtx, ids, cc, lang, extras)
		if err == nil && !extras {
			items, err = storebrowse.FollowParentOptions(workCtx, items, ids, func(fctx context.Context, parentIDs []int64) (map[int64]storebrowse.Item, error) {
				return fetch(fctx, parentIDs, cc, lang, true)
			})
		}
		if err != nil && r.opts.NetCheck.IsOffline() {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			continue
		}
		return items, err
	}
}

func uniqueStrings(s []string) []string {
	set := map[string]bool{}
	for _, v := range s {
		set[v] = true
	}
	out := []string{}
	for v := range set {
		out = append(out, v)
	}
	slices.Sort(out)
	return out
}

func releaseInFuture(releaseDate *string, now time.Time) bool {
	if releaseDate == nil || *releaseDate == "" {
		return false
	}
	raw := *releaseDate
	if len(raw) > 10 {
		raw = raw[:10]
	}
	day, err := time.ParseInLocation("2006-01-02", raw, time.UTC)
	if err != nil {
		return false
	}
	today := now.In(beijing)
	return day.After(time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, time.UTC))
}
func nullableID(id int64) any {
	if id == 0 {
		return nil
	}
	return id
}

func (r *Runtime) afterJob(ctx context.Context, ids []int64) {
	if r.opts.AfterJob != nil && len(ids) > 0 {
		if e := r.opts.AfterJob(ctx, ids); e != nil {
			r.opts.Log("价格已保存，后续监控维护未完成：%v", e)
		}
	}
}
func (r *Runtime) finishJob(ctx context.Context, id, cycleID int64, kind, plan, label, status string, stats map[string]any, jobErr error) error {
	var reason any
	if jobErr != nil {
		reason = jobErr.Error()
	}
	changed := false
	err := r.gate.WithWrite(ctx, store.PriorityBackground, func(conn *sql.Conn) error {
		result, e := conn.ExecContext(ctx, `UPDATE crawl_jobs SET status=?,stats_json=?,finished_at=?,error=?,event_retry_json=CASE WHEN cycle_id IS NULL AND ?!='stopped' THEN '{}' END WHERE id=? AND status='running'`, status, jsonString(stats), timestamp(r.now()), reason, status, id)
		if e != nil {
			return e
		}
		n, e := result.RowsAffected()
		if e != nil {
			return e
		}
		changed = n > 0
		if cycleID != 0 {
			_, e = conn.ExecContext(ctx, `UPDATE price_cycles SET batches_done=(SELECT COALESCE(SUM(json_extract(stats_json,'$.processed')),0) FROM crawl_jobs WHERE cycle_id=?) WHERE id=?`, cycleID, cycleID)
		}
		return e
	})
	if err == nil && changed {
		if cycleID == 0 && status != "stopped" {
			if _, e := priceevents.New(r.db, r.gate).Finalize(ctx, -id); e != nil {
				r.opts.Log("价格变化待恢复 │ 任务=%d，原因=%v", id, e)
			}
		}
		r.opts.Log("价格任务 %d 已结束：%s，已处理 %v/%v 批 │ 计划=%s(%s)", id, status, stats["processed"], stats["total"], label, plan)
		r.bus.Publish("job.status",
			events.KV{Key: "job_id", Val: id},
			events.KV{Key: "cycle_id", Val: nullableID(cycleID)},
			events.KV{Key: "kind", Val: kind},
			events.KV{Key: "plan", Val: plan},
			events.KV{Key: "status", Val: status},
			events.KV{Key: "processed", Val: stats["processed"]},
			events.KV{Key: "total", Val: stats["total"]},
			events.KV{Key: "error", Val: reason},
		)
	}
	return err
}
