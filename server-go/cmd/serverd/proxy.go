package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"holdexar/server-go/internal/clashkernel"
	"holdexar/server-go/internal/events"
	"holdexar/server-go/internal/jobrun"
	"holdexar/server-go/internal/netenv"
	"holdexar/server-go/internal/occupancy"
	"holdexar/server-go/internal/proxypool"
	"holdexar/server-go/internal/sched"
	"holdexar/server-go/internal/settings"
	"holdexar/server-go/internal/store"
	"holdexar/server-go/internal/updater"
	"strconv"
	"strings"
)

const proxyCycleJob = "proxypool_cycle"

type proxyPreparation struct {
	done   chan struct{}
	paused bool
}

type proxySchedule struct {
	onRouteChange         func(bool)
	cycle                 proxypool.Cycle
	kernel                clashkernel.Runtime
	pid                   atomic.Uint32
	tickBusy              atomic.Bool
	bundleDir             string
	recorder              *jobrun.Recorder
	log                   func(string, ...any)
	blocked               func(context.Context) bool
	onTakeoverChange      func(context.Context, bool)
	onStrategyEnable      func(context.Context)
	firstAfter            time.Duration
	repairDelay           time.Duration
	takeoverCheckInterval time.Duration
	wake                  chan struct{}
	prepare               chan proxyPreparation
	tick                  chan struct{}
	strategyCh            chan struct{}
	done                  chan struct{}
	// started 区分 run 未启动即退场，避免 waitDone 永久阻塞。
	started  atomic.Bool
	stopOnce sync.Once
}

func newProxySchedule(db *sql.DB, gate *store.WriteGate, dataDir, bundleDir string, recorder *jobrun.Recorder, log func(string, ...any)) *proxySchedule {
	return &proxySchedule{
		cycle:     proxypool.Cycle{DB: db, Gate: gate, DataDir: dataDir, Log: log, ProbeBatch: proxypool.DeadProbeBatchSize},
		bundleDir: bundleDir, recorder: recorder, log: log, blocked: netenv.NetworkTakenOver,
		firstAfter:            5 * time.Second,
		repairDelay:           time.Second,
		takeoverCheckInterval: 5 * time.Second,
		prepare:               make(chan proxyPreparation),
		wake:                  make(chan struct{}, 1), tick: make(chan struct{}, 1), strategyCh: make(chan struct{}, 1), done: make(chan struct{}),
	}
}

func (p *proxySchedule) NotifyStrategyChanged() {
	if p != nil && p.strategyCh != nil {
		signalProxy(p.strategyCh)
	}
}

func (p *proxySchedule) isDirectOnly(ctx context.Context) bool {
	if p == nil || p.cycle.DB == nil {
		return false
	}
	var strategy string
	err := p.cycle.DB.QueryRowContext(ctx,
		`SELECT COALESCE((SELECT json_extract(value_json,'$') FROM app_settings WHERE key='proxy.strategy'),'direct_only')`).
		Scan(&strategy)
	return err == nil && strategy == "direct_only"
}

func eventHasKey(ev events.Event, target string) bool {
	for _, kv := range ev.Data {
		if kv.Key != "keys" {
			continue
		}
		if keys, ok := kv.Val.([]string); ok && slices.Contains(keys, target) {
			return true
		}
	}
	return false
}

func (p *proxySchedule) Register(clock *sched.Scheduler) error {
	return clock.RegisterInterval(proxyCycleJob, time.Now().Add(p.firstAfter), 5*time.Minute,
		func(*sched.RunCtx) {
			if p.tickBusy.CompareAndSwap(false, true) {
				signalProxy(p.tick)
			}
		})
}

func signalProxy(ch chan struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}

func (p *proxySchedule) Lanes(ctx context.Context) ([]proxypool.CrawlLane, error) {
	if p.blocked(ctx) {
		return nil, errors.New(netenv.TakeoverReason)
	}
	lanes, err := p.currentLanes(ctx)
	if err != nil && ctx.Err() == nil {
		proxypool.RequestRebuild()
	}
	return lanes, err
}

func (p *proxySchedule) currentLanes(ctx context.Context) ([]proxypool.CrawlLane, error) {
	if pid := p.pid.Load(); pid != 0 {
		return proxypool.ReadCrawlLanes(ctx, p.cycle.DB, p.cycle.DataDir, pid)
	}
	return nil, errors.New("代理采集通道尚未启动")
}

// 由代理调度串行完成当前维护或待处理的重建，避免与采集抢占。
func (p *proxySchedule) waitForProxy(ctx context.Context) { p.prepareProxy(ctx, false) }

func (p *proxySchedule) prepareProxy(ctx context.Context, paused bool) {
	done := make(chan struct{})
	select {
	case p.prepare <- proxyPreparation{done, paused}:
		select {
		case <-done:
		case <-p.done:
		case <-ctx.Done():
		}
	case <-p.done:
	case <-ctx.Done():
	}
}

func (p *proxySchedule) syncTUN(ctx context.Context) {
	if p.cycle.DB == nil {
		return
	}
	health := proxypool.ManualHealth{DB: p.cycle.DB, Gate: p.cycle.Gate, Bus: p.cycle.Bus}
	route, err := health.SyncTUN(ctx, p.blocked)
	if err != nil && ctx.Err() == nil {
		p.log("自动切换网络未完成：%v", err)
	} else if route == "direct_only" {
		p.log("自动切换至直连，沿用电脑当前网络")
	} else if route == "proxy_first" {
		p.log("网络接管已解除，自动切换至代理优先")
	}
}

func (p *proxySchedule) run(ctx context.Context, clock *sched.Scheduler) {
	p.started.Store(true)
	defer p.closeDone()
	defer func() {
		if p.pid.Swap(0) != 0 {
			if err := proxypool.InvalidateCrawlLanes(p.cycle.DataDir); err != nil {
				p.log("代理通道记录清理失败：%v", err)
			}
		}
		p.kernel.Stop()
	}()
	if p.cycle.Bus != nil {
		sub := p.cycle.Bus.Subscribe()
		defer p.cycle.Bus.Unsubscribe(sub)
		go func() {
			for {
				ev, err := sub.Get(ctx)
				if err != nil {
					return
				}
				if ev.Type == "settings.changed" && eventHasKey(ev, "proxy.strategy") {
					p.NotifyStrategyChanged()
				}
			}
		}()
	}
	watchInterval := p.takeoverCheckInterval
	if watchInterval <= 0 {
		watchInterval = 5 * time.Second
	}
	wasDirect := p.isDirectOnly(ctx)
	wasBlocked := false
	if !wasDirect {
		wasBlocked = p.blocked(ctx)
	}
	syncStrategy := func(triggerCycle bool) {
		nowDirect := p.isDirectOnly(ctx)
		if nowDirect == wasDirect {
			return
		}
		wasDirect = nowDirect
		if p.onRouteChange != nil {
			p.onRouteChange(nowDirect)
		}
		if nowDirect {
			wasBlocked = false
			if p.pid.Swap(0) != 0 {
				if err := proxypool.InvalidateCrawlLanes(p.cycle.DataDir); err != nil {
					p.log("代理通道记录清理失败：%v", err)
				}
			}
			p.kernel.Stop()
			return
		}
		wasBlocked = p.blocked(ctx)
		if wasBlocked {
			p.log("%s", netenv.TakeoverReason)
			if p.onTakeoverChange != nil {
				p.onTakeoverChange(ctx, true)
			}
			return
		}
		if p.onStrategyEnable != nil {
			p.onStrategyEnable(ctx)
		}
		if triggerCycle {
			proxypool.RequestRebuild()
			if !occupancy.CrawlerBusy() && p.tickBusy.CompareAndSwap(false, true) {
				signalProxy(p.tick)
			}
		}
	}
	watchTicker := time.NewTicker(watchInterval)
	defer watchTicker.Stop()
	for ctx.Err() == nil {
		select {
		case <-ctx.Done():
			return
		case <-p.strategyCh:
			syncStrategy(true)
		case <-watchTicker.C:
			p.syncTUN(ctx)
			syncStrategy(true)
			if wasDirect {
				continue
			}
			nowBlocked := p.blocked(ctx)
			if nowBlocked == wasBlocked {
				continue
			}
			wasBlocked = nowBlocked
			if !nowBlocked {
				p.log("本机网络接管已解除，正在自动恢复节点管理与代理采集通道")
				proxypool.RequestRebuild()
				if p.onTakeoverChange != nil {
					p.onTakeoverChange(ctx, false)
				}
				if p.tickBusy.CompareAndSwap(false, true) {
					signalProxy(p.tick)
				}
			} else {
				p.log("%s", netenv.TakeoverReason)
				if p.onTakeoverChange != nil {
					p.onTakeoverChange(ctx, true)
				}
			}
		case req := <-p.prepare:
			syncStrategy(false)
			if !wasDirect && !p.blocked(ctx) {
				var err error
				if req.paused {
					// 价格任务保留独占权，旧线路全部退出后才交接内核。
					if p.pid.Load() == 0 || proxypool.RebuildPending() {
						proxypool.TakeRebuildPending()
						if err = p.rebuildKernel(ctx); err != nil {
							proxypool.RequestRebuild()
						}
					}
				} else if proxypool.RebuildPending() {
					_, err = p.rebuild(ctx)
				}
				if err != nil && ctx.Err() == nil {
					p.log("代理通道重建失败：%v", err)
				}
			}
			close(req.done)
		case <-p.wake:
			syncStrategy(false)
			if wasDirect {
				continue
			}
			if !p.blocked(ctx) {
				if ran, err := p.rebuild(ctx); err != nil && ctx.Err() == nil {
					p.log("代理通道重建失败：%v", err)
				} else if ran && err == nil {
					p.kickRepair(ctx, clock)
				}
			}
		case <-p.tick:
			syncStrategy(false)
			if wasDirect {
				p.tickBusy.Store(false)
				continue
			}
			_, err := p.recorder.Run(ctx, proxyCycleJob, func() (map[string]any, error) {
				if p.blocked(ctx) {
					wasBlocked = true
					p.log("%s", netenv.TakeoverReason)
					return map[string]any{"skipped": netenv.TakeoverReason}, nil
				}
				return p.runCycle(ctx, clock)
			})
			p.tickBusy.Store(false)
			if err != nil && ctx.Err() == nil {
				p.log("代理池周期未完成：%v", err)
			}
		}
	}
}

func (p *proxySchedule) afterCrawl() {
	if proxypool.RebuildPending() {
		signalProxy(p.wake)
	}
}

func (p *proxySchedule) closeDone() { p.stopOnce.Do(func() { close(p.done) }) }

// maybeRevertToDirect 无未废弃订阅与启用节点时回退 direct_only（显式选择、非代理策略不动，不看瞬时体检）。
func maybeRevertToDirect(ctx context.Context, db *sql.DB, gate *store.WriteGate, bus *events.Bus, log func(string, ...any)) bool {
	switched := false
	err := gate.WithWrite(ctx, store.PriorityBackground, func(conn *sql.Conn) error {
		var strategy string
		var explicit bool
		if err := conn.QueryRowContext(ctx, `SELECT
			COALESCE((SELECT json_extract(value_json,'$') FROM app_settings WHERE key='proxy.strategy'),'direct_only'),
			COALESCE((SELECT json_extract(value_json,'$')=1 FROM app_settings WHERE key='proxy.strategy_explicit'),0)`).
			Scan(&strategy, &explicit); err != nil {
			return err
		}
		if explicit || (strategy != "proxy_first" && strategy != "proxy_only") {
			return nil
		}
		var liveSubs, enabledPool int
		if err := conn.QueryRowContext(ctx,
			`SELECT (SELECT COUNT(*) FROM proxy_subscriptions WHERE deprecated=0),
			        (SELECT COUNT(*) FROM proxies WHERE enabled=1)`).
			Scan(&liveSubs, &enabledPool); err != nil {
			return err
		}
		if liveSubs > 0 || enabledPool > 0 {
			return nil
		}
		if err := settings.WriteValue(ctx, conn, "proxy.strategy", "direct_only"); err != nil {
			return err
		}
		switched = true
		return nil
	})
	if err != nil {
		if ctx.Err() == nil {
			log("默认代理策略回退未完成：%v", err)
		}
		return false
	}
	if switched {
		if bus != nil {
			bus.Publish("settings.changed", events.KV{Key: "keys", Val: []string{"proxy.strategy"}})
		}
		log("无可用代理出口，策略已回退直连")
	}
	return switched
}

func (p *proxySchedule) waitDone() {
	if p.started.CompareAndSwap(false, true) {
		p.closeDone()
		return
	}
	<-p.done
}

func (p *proxySchedule) runCycle(ctx context.Context, clock *sched.Scheduler) (map[string]any, error) {
	rebuilt := false
	var rebuildErr error
	rebuild := func() {
		ran, err := p.rebuild(ctx)
		rebuilt = rebuilt || ran && err == nil && p.kernel.Status().Running
		rebuildErr = errors.Join(rebuildErr, err)
	}
	if !p.kernel.Status().Running {
		proxypool.RequestRebuild()
		rebuild()
	}
	l0, l0Err := p.cycle.RunL0(ctx, p.checker())
	if l0 == nil {
		l0 = map[string]any{}
	}
	if !occupancy.CrawlerBusy() && rebuildErr == nil {
		rebuild()
	}
	maintenance, maintenanceErr := p.cycle.RunMaintenance(ctx, p.checker())
	maps.Copy(l0, maintenance)
	if !occupancy.CrawlerBusy() && rebuildErr == nil && ctx.Err() == nil && proxypool.RebuildPending() {
		rebuild()
	}
	l0["rebuilt"] = rebuilt
	if rebuilt && rebuildErr == nil {
		p.kickRepair(ctx, clock)
	}
	return l0, errors.Join(l0Err, rebuildErr, maintenanceErr)
}

func (p *proxySchedule) checker() *proxypool.HealthChecker {
	if !p.kernel.Status().EntryReady {
		return nil
	}
	return &proxypool.HealthChecker{
		DB: p.cycle.DB, Gate: p.cycle.Gate, DataDir: p.cycle.DataDir,
		ControllerURL: p.kernel.ControllerURL, Secret: p.kernel.Secret, ConfigPath: p.kernel.ConfigPath,
	}
}

func (p *proxySchedule) rebuild(ctx context.Context) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	ran, err := proxypool.RunPendingRebuild(ctx, p.rebuildKernel)
	if err != nil {
		return ran, fmt.Errorf("代理通道重建未完成：%w", err)
	}
	return ran, nil
}

func (p *proxySchedule) rebuildKernel(ctx context.Context) error {
	if !p.kernel.Status().Running {
		result, err := clashkernel.EnsureKernel(p.bundleDir, p.cycle.DataDir)
		if err != nil {
			return err
		}
		if !result.KernelReady {
			return errors.New("代理组件尚未就位")
		}
	}
	p.pid.Store(0)
	exe := clashkernel.KernelExe(p.cycle.DataDir)
	if err := proxypool.KernelRebuildFunc(p.cycle.DB, p.cycle.Gate, p.cycle.DataDir, exe, &p.kernel)(ctx); err != nil {
		return err
	}
	p.pid.Store(uint32(p.kernel.ProcessPid()))
	return nil
}

func (p *proxySchedule) kickRepair(ctx context.Context, clock *sched.Scheduler) {
	if clock == nil || p.pid.Load() == 0 || ctx.Err() != nil {
		return
	}
	if err := clock.SetNext("price_repair", time.Now().Add(p.repairDelay)); err != nil && ctx.Err() == nil {
		p.log("代理通道更新后的价格补抓安排失败：%v", err)
	}
}

func updateChannels(schedule *proxySchedule) func() []updater.Channel {
	return func() []updater.Channel {
		channels := make([]updater.Channel, 0, 3)
		if schedule != nil {
			status := schedule.kernel.Status()
			if status.Running && status.Port > 0 && clashkernel.PortListening(status.Port) {
				channels = append(channels, updater.Channel{
					Proxy: fmt.Sprintf("http://127.0.0.1:%d", status.Port),
					Label: "经内核代理",
				})
			}
		}
		const localMixedPort = 7897
		used := false
		for _, channel := range channels {
			if strings.Contains(channel.Proxy, strconv.Itoa(localMixedPort)) {
				used = true
			}
		}
		if !used && clashkernel.PortListening(localMixedPort) {
			channels = append(channels, updater.Channel{
				Proxy: fmt.Sprintf("http://127.0.0.1:%d", localMixedPort),
				Label: "本地混合端口 7897",
			})
		}
		channels = append(channels, updater.Channel{Label: "直连"})
		return channels
	}
}

func subscriptionKernelProxy(kernel *clashkernel.Runtime) func(ctx context.Context) string {
	return func(ctx context.Context) string {
		status := kernel.Status()
		if status.Running && status.Port > 0 && clashkernel.PortListening(status.Port) {
			return fmt.Sprintf("http://127.0.0.1:%d", status.Port)
		}
		return ""
	}
}
