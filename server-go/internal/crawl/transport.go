package crawl

import (
	"context"
	"errors"
	"net/netip"
	"net/url"
	"strconv"
	"strings"

	"holdexar/server-go/internal/crawler"
	"holdexar/server-go/internal/netenv"
	"holdexar/server-go/internal/proxypool"
	"holdexar/server-go/internal/steamhttp"
	"holdexar/server-go/internal/storebrowse"
)

var errProxyNotReady = errors.New("代理抓取通道尚未就绪，已保留本阶段待后续更新")
var errNetworkBlocked = errors.New(networkBlockedReason)

const networkBlockedReason = netenv.TakeoverReason
const proxyRepairWorkers = 6
const directCrawlWorkers = 4

type crawlFetch func(context.Context, []int64, string, string, bool) (map[int64]storebrowse.Item, error)

type crawlTransport struct {
	direct      crawlFetch
	lanes       []*crawler.Lane
	proxyURL    string
	workerCount int
}

type Readiness struct {
	SchedulerReady   bool   `json:"schedulerReady"`
	CollectionReady  bool   `json:"collectionReady"`
	AutomaticEnabled bool   `json:"automaticEnabled"`
	TransportReady   bool   `json:"transportReady"`
	Strategy         string `json:"strategy"`
	Lanes            int    `json:"lanes"`
	Reason           string `json:"reason"`
	ActiveJobID      any    `json:"activeJobId"`
}

func (r *Runtime) strategy(ctx context.Context) (string, error) {
	value, err := r.setting(ctx, "proxy.strategy", "direct_only")
	strategy, ok := value.(string)
	if !ok {
		strategy = "proxy_first"
	}
	return strategy, err
}

func (r *Runtime) Readiness(ctx context.Context, readLanes func(context.Context) ([]proxypool.CrawlLane, error)) (Readiness, error) {
	r.mu.Lock()
	scheduler, activeJob := r.scheduler, nullableID(r.jobID)
	r.mu.Unlock()
	state := Readiness{SchedulerReady: scheduler != nil && scheduler.Running(), ActiveJobID: activeJob}
	var err error
	state.AutomaticEnabled, err = r.AutoEnabled(ctx)
	if err != nil {
		return state, err
	}
	state.Strategy, err = r.strategy(ctx)
	if err != nil {
		return state, err
	}
	regions, err := r.planner.Regions(ctx, nil)
	if err != nil && !errors.Is(err, errNoRegions) {
		return state, err
	}
	switch {
	case state.Strategy == "direct_only":
		state.TransportReady = true
	case r.opts.NetworkBlocked != nil && r.opts.NetworkBlocked(ctx):
		state.Reason = networkBlockedReason
	default:
		lanes, err := readLanes(ctx)
		state.TransportReady = err == nil && len(lanes) > 0
		if state.TransportReady {
			state.Lanes = len(lanes)
		} else {
			state.Reason = errProxyNotReady.Error()
		}
	}
	if len(regions) == 0 {
		state.Reason = "未启用采集地区"
	}
	state.CollectionReady = state.SchedulerReady && len(regions) > 0 && state.TransportReady
	return state, nil
}

func (r *Runtime) preflightCycleTransport(ctx context.Context) error {
	strategy, err := r.strategy(ctx)
	if err != nil {
		return err
	}
	if strategy == "direct_only" {
		return nil
	}
	if r.opts.NetworkBlocked != nil && r.opts.NetworkBlocked(ctx) {
		return errNetworkBlocked
	}
	_, _, err = r.readProxyLanes(ctx)
	return err
}

func (r *Runtime) readProxyLanes(ctx context.Context) ([]proxypool.CrawlLane, []string, error) {
	if r.opts.ProxyLanes == nil {
		return nil, nil, errProxyNotReady
	}
	plan, err := r.opts.ProxyLanes(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
		r.opts.Log("代理抓取通道未就绪：%v", err)
		return nil, nil, errProxyNotReady
	}
	if len(plan) == 0 {
		return nil, nil, errProxyNotReady
	}
	keys := make([]string, len(plan))
	for i, lane := range plan {
		ip, err := netip.ParseAddr(lane.ExitIP)
		if err != nil || ip.Zone() != "" || strings.TrimSpace(lane.Node) == "" || !validLaneProxy(lane.ProxyURL) {
			r.opts.Log("代理抓取通道未就绪：第 %d 条通道缺少有效的代理地址或出口身份", i+1)
			return nil, nil, errProxyNotReady
		}
		keys[i] = ip.Unmap().String()
	}
	return plan, keys, nil
}

func (r *Runtime) planProxyTransport(ctx context.Context, kind string, trace *proxyRunTrace) (crawlTransport, error) {
	plan, keys, err := r.readProxyLanes(ctx)
	if errors.Is(err, errProxyNotReady) && r.opts.PrepareProxy != nil {
		r.opts.PrepareProxy(ctx)
		plan, keys, err = r.readProxyLanes(ctx)
	}
	if err != nil {
		return crawlTransport{}, err
	}
	workers := min(len(plan), crawler.MaxWorkers)
	if kind == "missing" || kind == "repair" {
		workers = min(workers, proxyRepairWorkers)
	}
	configured, err := r.setting(ctx, "crawl.workers", nil)
	if err != nil {
		return crawlTransport{}, err
	}
	if n, ok := configured.(float64); ok && n >= 1 && n < float64(workers) {
		workers = int(n)
	}
	limits := crawler.NewExitRateLimits(keys, crawler.DefaultRateMaxRequests, crawler.DefaultRateWindow, nil)
	breakers := crawler.NewExitBreakers(keys, nil)
	transport := crawlTransport{lanes: make([]*crawler.Lane, len(plan)), proxyURL: plan[0].ProxyURL, workerCount: workers}
	for i, entry := range plan {
		lane := &crawler.Lane{}
		trace.nodes[keys[i]] = entry.Node
		cfg := steamhttp.Config{
			ProxyURL: entry.ProxyURL, RateLimits: limits, Breakers: breakers,
			NetCheck: r.opts.NetCheck,
			OnRequest: func(record steamhttp.RequestRecord) {
				if record.Outcome == steamhttp.OutcomeOK {
					lane.MarkHealthy()
				}
				trace.noteRequest(record)
			},
		}
		if len(plan) > 1 {
			cfg.ConnectFailThreshold = 1
			cfg.OnExitExhausted = func(string) { lane.MarkUnhealthy() }
		}
		lane.Client = r.bindFetch(steamhttp.New(cfg), keys[i])
		transport.lanes[i] = lane
	}
	return transport, nil
}

func validLaneProxy(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "http" || u.User != nil || u.Path != "" || u.ForceQuery || u.RawQuery != "" || u.Fragment != "" {
		return false
	}
	ip, err := netip.ParseAddr(u.Hostname())
	if err != nil || !ip.IsLoopback() {
		return false
	}
	port, err := strconv.Atoi(u.Port())
	return err == nil && port > 0 && port <= 65535
}

func (r *Runtime) directTransport(ctx context.Context) (crawlTransport, error) {
	workers := directCrawlWorkers
	configured, err := r.setting(ctx, "crawl.workers", nil)
	if err == nil {
		if n, ok := configured.(float64); ok && n >= 1 && n < float64(workers) {
			workers = int(n)
		}
	}
	if r.opts.Fetch != nil {
		return crawlTransport{direct: r.opts.Fetch, workerCount: workers}, nil
	}
	proxy, err := netenv.ResolveSystemProxy(ctx)
	if err != nil {
		return crawlTransport{}, err
	}
	client := steamhttp.New(steamhttp.Config{ProxyURL: proxy, NetCheck: r.opts.NetCheck})
	recordedProxy := ""
	if endpoint, err := url.Parse(proxy); err == nil && endpoint.Host != "" {
		recordedProxy = endpoint.Scheme + "://" + endpoint.Host
	}
	return crawlTransport{direct: r.bindFetch(client, ""), proxyURL: recordedProxy, workerCount: workers}, nil
}

func (r *Runtime) bindFetch(client *steamhttp.Client, exitKey string) crawlFetch {
	endpoint := r.opts.StoreBrowseURL
	if endpoint == "" {
		endpoint = storebrowse.BrowseURL
	}
	return func(ctx context.Context, ids []int64, cc, lang string, extras bool) (map[int64]storebrowse.Item, error) {
		batch, err := storebrowse.FetchAt(ctx, client, endpoint, ids, cc, lang, extras, exitKey)
		return batch.Items, err
	}
}

func (t crawlTransport) scheduler(router *crawler.Router, opts ...crawler.Option) *crawler.Scheduler {
	if len(t.lanes) == 0 {
		return crawler.NewScheduler(router, append(opts, crawler.WithWorkers(t.workers()), crawler.WithSharedClient(t.direct))...)
	}
	return crawler.NewScheduler(router, append(opts,
		crawler.WithWorkers(t.workers()),
		crawler.WithLaneCount(len(t.lanes)),
		crawler.WithLaneFactory(func(i int) *crawler.Lane { return t.lanes[i] }),
	)...)
}

func (t crawlTransport) workers() int {
	if len(t.lanes) == 0 {
		if t.workerCount > 0 {
			return min(t.workerCount, crawler.MaxWorkers)
		}
		return directCrawlWorkers
	}
	return t.workerCount
}

// SwitchRoute 只中止旧线路的网络请求，已经进入写入的批次继续提交。
func (r *Runtime) SwitchRoute(direct bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.routeCancel != nil && r.routeDirect != direct {
		r.routeCancel(crawler.ErrReschedule)
	}
}

type jobRoute struct {
	transport crawlTransport
	request   context.Context
	kind      string
	trace     *proxyRunTrace
}

func (r *Runtime) runBatches(ctx, workCtx context.Context, route *jobRoute, router *crawler.Router, work []crawler.Task, progress func(crawler.Progress), opts ...crawler.Option) (total crawler.Progress, err error) {
	total.Total = len(work)
	for len(work) > 0 && ctx.Err() == nil {
		request, cancel := context.WithCancelCause(workCtx)
		route.request = request
		r.mu.Lock()
		r.routeDirect = len(route.transport.lanes) == 0
		r.routeCancel = cancel
		r.mu.Unlock()
		strategy, err := r.strategy(ctx)
		if err != nil {
			cancel(nil)
			return total, err
		}
		if (strategy == "direct_only") != (len(route.transport.lanes) == 0) {
			cancel(crawler.ErrReschedule)
		}
		options := opts
		if progress != nil {
			options = append(options, crawler.WithProgress(func(p crawler.Progress) {
				p.Total = total.Total
				p.Done += total.Done
				p.Ok += total.Ok
				p.Fail += total.Fail
				progress(p)
			}))
		}
		pool := route.transport.scheduler(router, options...)
		if request.Err() == nil {
			stop := context.AfterFunc(request, pool.Stop)
			runBatches(ctx, pool, work)
			stop()
		}
		cancel(nil)
		done, ok, failed := pool.Counts()
		total.Done += done
		total.Ok += ok
		total.Fail += failed
		if ctx.Err() != nil || context.Cause(request) != crawler.ErrReschedule || total.Done == total.Total {
			break
		}
		work = pool.Remaining(work)
		strategy, err = r.strategy(ctx)
		if err != nil {
			return total, err
		}
		if strategy == "direct_only" {
			route.transport, err = r.directTransport(ctx)
		} else {
			route.transport, err = r.planProxyTransport(ctx, route.kind, route.trace)
		}
		if err != nil {
			return total, err
		}
		r.opts.Log("网络线路已切换，继续处理剩余 %d 批", len(work))
	}
	return total, nil
}

func runBatches(ctx context.Context, pool *crawler.Scheduler, work []crawler.Task) {
	if ctx.Err() != nil {
		pool.Stop()
	}
	stop := context.AfterFunc(ctx, pool.Stop)
	defer stop()
	pool.Run(work)
}
