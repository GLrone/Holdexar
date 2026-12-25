package crawl

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"holdexar/server-go/internal/crawler"
	"holdexar/server-go/internal/httpx"
	"holdexar/server-go/internal/occupancy"
	"holdexar/server-go/internal/proxypool"
)

const freshnessMaxAppids = 200

func decodeImportBody(w http.ResponseWriter, req *http.Request) ([]any, bool) {
	fields, err := httpx.DecodeJSONObject(w, req, 1<<20)
	if err != nil {
		httpx.WriteValidationError(w, err.Error())
		return nil, false
	}
	rawItems, present := fields["appids"]
	if !present || rawItems == nil {
		httpx.WriteValidationError(w, "参数 appids 不能为空")
		return nil, false
	}
	items, ok := rawItems.([]any)
	if !ok {
		httpx.WriteValidationError(w, "参数 appids 必须为列表")
		return nil, false
	}
	if len(items) < 1 {
		httpx.WriteValidationError(w, "参数 appids 至少需要 1 项")
		return nil, false
	}
	if len(items) > 100 {
		httpx.WriteValidationError(w, "参数 appids 最多包含 100 项")
		return nil, false
	}
	out := make([]any, 0, len(items))
	for i, item := range items {
		n, ok := parseImportAppID(item)
		if !ok {
			httpx.WriteValidationError(w, fmt.Sprintf("参数 appids 第 %d 项必须为整数", i))
			return nil, false
		}
		out = append(out, n)
	}
	return out, true
}

// parseImportAppID 宽松强转整数：bool→0/1，整值浮点与整串收下，带小数或非整数拒绝。
func parseImportAppID(v any) (int64, bool) {
	switch x := v.(type) {
	case bool:
		if x {
			return 1, true
		}
		return 0, true
	case json.Number:
		if i, e := strconv.ParseInt(x.String(), 10, 64); e == nil {
			return i, true
		}
		if f, e := strconv.ParseFloat(x.String(), 64); e == nil && f == float64(int64(f)) {
			return int64(f), true
		}
		return 0, false
	case string:
		i, e := strconv.ParseInt(strings.TrimSpace(x), 10, 64)
		return i, e == nil
	case float64:
		if x == float64(int64(x)) {
			return int64(x), true
		}
		return 0, false
	case int64:
		return x, true
	case int:
		return int64(x), true
	}
	return 0, false
}

func response(w http.ResponseWriter, status int, v any) {
	httpx.WriteJSON(w, status, v)
}
func responseError(w http.ResponseWriter, err error) {
	status := http.StatusInternalServerError
	if errors.Is(err, ErrBusy) || errors.Is(err, occupancy.ErrCrawlerBusy) {
		status = http.StatusConflict
	}
	response(w, status, map[string]any{"detail": err.Error()})
}
func queryInt(req *http.Request, key string, fallback, minValue, maxValue int) (int, error) {
	s := req.URL.Query().Get(key)
	if s == "" {
		return fallback, nil
	}
	n, e := strconv.Atoi(s)
	if e != nil || n < minValue || n > maxValue {
		return 0, fmt.Errorf("参数 %s 超出允许范围", key)
	}
	return n, nil
}

func (r *Runtime) Register(mux *http.ServeMux, lifetime context.Context) {
	mux.HandleFunc("GET /api/v1/crawl/jobs", func(w http.ResponseWriter, req *http.Request) {
		limit, e := queryInt(req, "limit", 20, 1, 100)
		if e != nil {
			httpx.WriteValidationError(w, e.Error())
			return
		}
		v, e := r.Jobs(req.Context(), limit)
		if e != nil {
			responseError(w, e)
			return
		}
		response(w, 200, v)
	})
	mux.HandleFunc("GET /api/v1/crawl/cycles", func(w http.ResponseWriter, req *http.Request) {
		limit, e := queryInt(req, "limit", 10, 1, 50)
		if e != nil {
			httpx.WriteValidationError(w, e.Error())
			return
		}
		v, e := r.Cycles(req.Context(), limit)
		if e != nil {
			responseError(w, e)
			return
		}
		response(w, 200, v)
	})
	mux.HandleFunc("GET /api/v1/crawl/cycles/{cycleID}/coverage", func(w http.ResponseWriter, req *http.Request) {
		id, e := strconv.ParseInt(req.PathValue("cycleID"), 10, 64)
		if e != nil {
			httpx.WriteValidationError(w, "周期编号无效")
			return
		}
		v, e := r.Coverage(req.Context(), id)
		if e != nil {
			responseError(w, e)
			return
		}
		if v == nil {
			response(w, 404, map[string]any{"detail": "周期不存在"})
			return
		}
		response(w, 200, v)
	})
	mux.HandleFunc("GET /api/v1/crawl/price-events", func(w http.ResponseWriter, req *http.Request) {
		limit, e := queryInt(req, "limit", 100, 1, 500)
		if e != nil {
			httpx.WriteValidationError(w, e.Error())
			return
		}
		cycle, e := queryInt(req, "cycle_id", 0, -int(^uint(0)>>1), int(^uint(0)>>1))
		if e != nil {
			httpx.WriteValidationError(w, e.Error())
			return
		}
		appid, e := queryInt(req, "appid", 0, 1, int(^uint(0)>>1))
		if e != nil {
			httpx.WriteValidationError(w, e.Error())
			return
		}
		v, e := r.PriceEventsFiltered(req.Context(), int64(cycle), int64(appid), req.URL.Query().Get("event_type"), limit)
		if e != nil {
			responseError(w, e)
			return
		}
		response(w, 200, v)
	})
	mux.HandleFunc("GET /api/v1/crawl/freshness/latest", func(w http.ResponseWriter, req *http.Request) {
		v, e := r.LatestFreshness(req.Context())
		if e != nil {
			responseError(w, e)
			return
		}
		response(w, 200, v)
	})
	mux.HandleFunc("GET /api/v1/crawl/freshness", func(w http.ResponseWriter, req *http.Request) {
		raws := req.URL.Query()["appid"]
		ids := []int64{}
		seen := map[int64]bool{}
		for _, raw := range raws {
			n, err := httpx.ParseIntParam(raw, "appid")
			if err != nil {
				httpx.WriteValidationError(w, err.Error())
				return
			}
			if !seen[n] {
				seen[n] = true
				ids = append(ids, n)
			}
		}
		if len(ids) == 0 {
			response(w, 400, map[string]any{"detail": "缺少 appid 参数"})
			return
		}
		if len(ids) > freshnessMaxAppids {
			response(w, 400, map[string]any{"detail": fmt.Sprintf("一次最多查询 %d 个 appid", freshnessMaxAppids)})
			return
		}
		items, e := r.AppIDFreshness(req.Context(), ids)
		if e != nil {
			responseError(w, e)
			return
		}
		response(w, 200, map[string]any{"items": items})
	})
	mux.HandleFunc("POST /api/v1/crawl/import", func(w http.ResponseWriter, req *http.Request) {
		body, ok := decodeImportBody(w, req)
		if !ok {
			return
		}
		if r.ImportAppids == nil {
			response(w, 503, map[string]any{"detail": "目录导入未装配"})
			return
		}
		result, e := r.ImportAppids(req.Context(), body)
		if e != nil {
			response(w, 400, map[string]any{"detail": e.Error()})
			return
		}
		response(w, 200, result)
	})
	mux.HandleFunc("GET /api/v1/crawl/active", func(w http.ResponseWriter, req *http.Request) {
		response(w, 200, r.ActiveSnapshot(req.Context()))
	})
	mux.HandleFunc("GET /api/v1/crawl/queue-specs", func(w http.ResponseWriter, req *http.Request) {
		specs, e := r.planner.DefaultSpecs(req.Context(), false)
		if e != nil {
			responseError(w, e)
			return
		}
		items := []map[string]any{}
		for _, s := range specs {
			name := s.Scope
			if name == "" {
				name = s.Kind
			}
			items = append(items, map[string]any{"name": name, "kind": nullable(s.Kind)})
		}
		response(w, 200, map[string]any{"specs": items})
	})
	mux.HandleFunc("POST /api/v1/crawl/stop", func(w http.ResponseWriter, req *http.Request) {
		id, e := queryInt(req, "jobId", 0, 1, int(^uint(0)>>1))
		if e != nil {
			httpx.WriteValidationError(w, e.Error())
			return
		}
		chain := true
		hasChainQuery := req.URL.Query().Get("chain") != ""
		if hasChainQuery {
			chain, e = strconv.ParseBool(req.URL.Query().Get("chain"))
			if e != nil {
				httpx.WriteValidationError(w, "停止范围无效")
				return
			}
		}
		if req.Body != nil {
			var body struct {
				JobID *int64 `json:"jobId"`
				Chain *bool  `json:"chain"`
			}
			decoder := json.NewDecoder(http.MaxBytesReader(w, req.Body, 1<<20))
			if e := decoder.Decode(&body); e != nil {
				if !errors.Is(e, io.EOF) {
					httpx.WriteValidationError(w, "停止参数无效")
					return
				}
			} else {
				var extra any
				if e := decoder.Decode(&extra); !errors.Is(e, io.EOF) {
					httpx.WriteValidationError(w, "停止参数无效")
					return
				}
				if id == 0 && body.JobID != nil {
					if *body.JobID < 1 {
						httpx.WriteValidationError(w, "任务编号无效")
						return
					}
					id = int(*body.JobID)
				}
				if !hasChainQuery && body.Chain != nil {
					chain = *body.Chain
				}
			}
		}
		response(w, 200, map[string]any{"stopped": r.StopJob(int64(id), chain)})
	})
	mux.HandleFunc("POST /api/v1/crawl/run", func(w http.ResponseWriter, req *http.Request) {
		var body struct {
			Scope    string   `json:"scope"`
			AppIDs   []int64  `json:"appids"`
			Regions  []string `json:"regions"`
			Kind     string   `json:"kind"`
			Cooldown *int     `json:"cooldown"`
		}
		body.Scope = "appids"
		body.Kind = "manual"
		decoder := json.NewDecoder(http.MaxBytesReader(w, req.Body, 1<<20))
		if e := decoder.Decode(&body); e != nil {
			httpx.WriteValidationError(w, "任务参数无效")
			return
		}
		var extra any
		if e := decoder.Decode(&extra); e != io.EOF {
			httpx.WriteValidationError(w, "任务参数无效")
			return
		}
		for _, id := range body.AppIDs {
			if id <= 0 {
				response(w, 400, map[string]any{"detail": "游戏编号无效"})
				return
			}
		}
		start := func() (map[string]any, error) {
			if body.Scope == "all" {
				return r.StartCycle(lifetime)
			}
			var cooldown *time.Duration
			if body.Cooldown != nil {
				d := time.Duration(*body.Cooldown) * time.Minute
				cooldown = &d
			}
			return r.StartJob(lifetime, body.Scope, body.AppIDs, body.Regions, body.Kind, cooldown)
		}
		v, e := start()
		if r.opts.WaitForProxy != nil && (errors.Is(e, errProxyNotReady) || errors.Is(e, occupancy.ErrCrawlerBusy) && occupancy.MaintenanceActive()) {
			wait, cancel := context.WithTimeout(req.Context(), 15*time.Second)
			r.opts.WaitForProxy(wait)
			if wait.Err() == nil {
				v, e = start()
			}
			cancel()
		}
		if e != nil {
			if errors.Is(e, ErrBusy) || errors.Is(e, occupancy.ErrCrawlerBusy) || errors.Is(e, errProxyNotReady) || errors.Is(e, errNetworkBlocked) {
				response(w, 409, map[string]any{"detail": e.Error()})
			} else {
				response(w, 400, map[string]any{"detail": e.Error()})
			}
			return
		}
		response(w, 200, v)
	})
}

// ActiveSnapshot 返回当前抓取占用与运行态快照（供 crawl/active 与 nas-summary 共用）。
func (r *Runtime) ActiveSnapshot(ctx context.Context) map[string]any {
	r.mu.Lock()
	id := nullableID(r.jobID)
	cycleID := nullableID(r.cycleID)
	jobKind := nullable(r.jobKind)
	jobPlan := nullable(r.jobPlan)
	jobTotal := r.jobTotal
	jobDone := r.jobDone
	jobOk := r.jobOk
	jobFail := r.jobFail
	jobQSize := r.jobQSize
	jobSpeed := r.jobSpeed
	jobCount := r.jobCount
	r.mu.Unlock()
	kind := occupancy.MaintenanceKind()
	var maintenance any
	if kind != "" {
		info := map[string]any{"kind": kind, "reason": occupancy.MaintenanceReason()}
		if kind == occupancy.MaintenanceHealth {
			if run, err := proxypool.CurrentMaintenanceRun(ctx, r.db, r.opts.DataDir); err == nil && run != nil {
				info["startedAt"] = run.StartedAt
				info["probed"] = map[string]int64{"l1": run.ProbedL1, "l2": run.ProbedL2}
				info["totals"] = map[string]int{"l1": run.TotalL1, "l2": run.TotalL2}
			}
		}
		maintenance = info
	}
	return map[string]any{
		"activeJobId":     id,
		"activeCycleId":   cycleID,
		"activeJobKind":   jobKind,
		"activeJobPlan":   jobPlan,
		"total":           jobTotal,
		"done":            jobDone,
		"ok":              jobOk,
		"fail":            jobFail,
		"qsize":           jobQSize,
		"speed":           jobSpeed,
		"count":           jobCount,
		"busy":            id != nil || occupancy.CurrentHolder() != "",
		"maintenance":     kind == occupancy.MaintenanceHealth,
		"maintenanceInfo": maintenance,
		"throttled":       crawler.DefaultRateLimiter.Waiting(),
	}
}

type startResult struct {
	data map[string]any
	err  error
}

func (r *Runtime) StartCycle(parent context.Context) (map[string]any, error) {
	ctx, release, e := r.begin(parent)
	if e != nil {
		return nil, e
	}
	if e := r.preflightCycleTransport(ctx); e != nil {
		release()
		return nil, e
	}
	specs, e := r.planner.DefaultSpecs(ctx, true)
	if e != nil {
		release()
		return nil, e
	}
	ready := make(chan startResult, 1)
	go func() {
		var cycleID int64
		var runErr error
		started := false
		shouldNotify := false
		func() {
			defer release()
			cycleID, runErr = r.runCycle(ctx, "manual", specs, func(id int64) {
				started = true
				segments := []map[string]any{}
				total := 0
				for _, spec := range specs {
					if spec.Scope != "" {
						n := len(spec.ResolvedAppIDs)
						total += n
						segments = append(segments, map[string]any{"name": spec.Scope, "count": n})
					}
				}
				ready <- startResult{data: map[string]any{"queued": true, "scope": "all", "id": id, "total": total, "segments": segments}}
			})
			shouldNotify = ctx.Err() == nil
		}()
		if !started {
			if runErr == nil {
				runErr = errors.New("任务列表为空")
			}
			ready <- startResult{err: runErr}
			return
		}
		if runErr != nil {
			r.opts.Log("手动价格更新未完成 │ 阶段=[%s]，原因=%v", cycleStagesPlannedText(specs), runErr)
			return
		}
		if shouldNotify && r.opts.AfterCycle != nil {
			if notificationErr := r.opts.AfterCycle(parent, cycleID); notificationErr != nil {
				r.opts.Log("价格更新已完成，本轮提醒发送未完成：%v", notificationErr)
			}
		}
	}()
	result := <-ready
	return result.data, result.err
}

func (r *Runtime) StartJob(parent context.Context, scope string, ids []int64, requested []string, kind string, cooldown *time.Duration) (map[string]any, error) {
	return r.startJob(parent, scope, ids, requested, kind, "manual", cooldown)
}

func (r *Runtime) StartFamilyWishlist(parent context.Context, ids []int64) error {
	_, err := r.startJob(parent, "appids", ids, nil, "family_wishlist", "automatic", nil)
	return err
}

func (r *Runtime) startJob(parent context.Context, scope string, ids []int64, requested []string, kind, trigger string, cooldown *time.Duration) (map[string]any, error) {
	ctx, release, e := r.begin(parent)
	if e != nil {
		return nil, e
	}
	if scope == "owned" && requested == nil {
		v, e := r.setting(ctx, "crawl.owned_regions", nil)
		if e != nil {
			release()
			return nil, e
		}
		if list, ok := v.([]any); ok {
			for _, v := range list {
				if code, ok := v.(string); ok {
					requested = append(requested, code)
				}
			}
		}
	}
	regions, e := r.planner.Regions(ctx, requested)
	if e != nil {
		release()
		return nil, e
	}
	var tasks []TargetBatch
	if kind == "repair" || kind == "missing" {
		delay := 24 * time.Hour
		if kind == "repair" {
			delay = 4 * time.Minute
		}
		if cooldown != nil {
			delay = *cooldown
		}
		tasks, _, e = r.planner.planMissing(ctx, delay, kind == "repair" && trigger == "manual" && delay == 0)
	} else {
		ids, e = r.planner.ResolveScope(ctx, scope, ids)
		if e == nil {
			tasks = makeBatches(ids, regions)
		}
	}
	if e != nil || len(tasks) == 0 {
		release()
		if e == nil && kind == "repair" {
			return map[string]any{"id": nil, "scope": scope, "count": 0, "regions": regionCodes(regions)}, nil
		}
		if e == nil {
			e = fmt.Errorf("任务列表为空")
		}
		return nil, e
	}
	ready := make(chan startResult, 1)
	go func() {
		jobScope := scope
		count := len(ids)
		switch kind {
		case "missing":
			jobScope, count = "", 0
			for _, task := range tasks {
				count += len(task.AppIDs)
			}
		case "repair":
			jobScope, count = "", len(tasks)
		}
		id, _, err := r.runJob(ctx, 0, kind, jobScope, "", trigger, tasks, regions, func(id int64) {
			ready <- startResult{data: map[string]any{"id": id, "scope": scope, "count": count, "regions": regionCodes(regions)}}
		})
		if id == 0 {
			release()
			ready <- startResult{err: err}
			return
		}
		defer r.dispatchPending(parent)
		defer release()
		if err != nil {
			plan, label := resolvePlan(kind, scope)
			r.opts.Log("手动抓取未完成 │ 计划=%s(%s)，触发=%s，原因=%v", label, plan, trigger, err)
		}
	}()
	result := <-ready
	return result.data, result.err
}
