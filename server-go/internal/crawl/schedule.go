package crawl

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"time"

	"holdexar/server-go/internal/derived"
	"holdexar/server-go/internal/occupancy"
	"holdexar/server-go/internal/priceevents"
	"holdexar/server-go/internal/sched"
	"holdexar/server-go/internal/store"
	"holdexar/server-go/internal/timeutil"
)

func (r *Runtime) maintainDerived(ctx context.Context) {
	overrides, order := derived.LoadSeriesOverrides(r.opts.DataDir)
	if err := derived.MaintainDerived(ctx, r.db, r.gate, r.now(), overrides, order); err != nil {
		r.opts.Log("派生列日切换维护未完成：%v", err)
	}
}

func nextPriceGrid(now time.Time, hours int) time.Time {
	if hours < 1 {
		hours = 1
	}
	if hours > 72 {
		hours = 72
	}
	pacific := timeutil.Pacific()
	hour := 2
	if now.In(pacific).IsDST() {
		hour = 1
	}
	local := now.In(beijing)
	next := time.Date(local.Year(), local.Month(), local.Day(), hour, 0, 0, 0, beijing)
	for !next.After(now) {
		next = next.Add(time.Duration(hours) * time.Hour)
	}
	return next
}

func (r *Runtime) interval(ctx context.Context) int {
	v, e := r.setting(ctx, "crawl.price_interval_hours", 6)
	if e != nil {
		return 6
	}
	var n int
	switch value := v.(type) {
	case float64:
		n = int(value)
	case int:
		n = value
	case string:
		var e error
		n, e = strconv.Atoi(value)
		if e != nil {
			return 6
		}
	default:
		return 6
	}
	return max(1, min(72, n))
}

func (r *Runtime) AutoEnabled(ctx context.Context) (bool, error) {
	v, e := r.setting(ctx, "crawl.auto_price", true)
	if e != nil {
		return false, e
	}
	switch x := v.(type) {
	case nil:
		return false, nil
	case bool:
		return x, nil
	case float64:
		return x != 0, nil
	case string:
		return x != "", nil
	default:
		return true, nil
	}
}

func (r *Runtime) nextRefreshAt(now time.Time, hours int) time.Time {
	if r.opts.GridInterval > 0 {
		step := r.opts.GridInterval
		return now.Truncate(step).Add(step)
	}
	return nextPriceGrid(now, hours)
}

func (r *Runtime) repairTiming() (startup, interval, cooldown, kickLead time.Duration) {
	startup = 10 * time.Second
	interval = 5 * time.Minute
	cooldown = 4 * time.Minute
	kickLead = 120 * time.Second
	if r.opts.RepairStartup > 0 {
		startup = r.opts.RepairStartup
	}
	if r.opts.RepairInterval > 0 {
		interval = r.opts.RepairInterval
		if interval < kickLead {
			kickLead = max(time.Second, interval/4)
		}
	}
	if r.opts.RepairCooldown > 0 {
		cooldown = r.opts.RepairCooldown
	}
	return startup, interval, cooldown, kickLead
}

func (r *Runtime) awaitingColdBootstrap(ctx context.Context) bool {
	var initialized int
	if err := r.db.QueryRowContext(ctx, `SELECT
		(SELECT COUNT(*) FROM games)
		+ (SELECT COUNT(*) FROM monitor_targets)
		+ (SELECT COUNT(*) FROM tracked_accounts)
		+ COALESCE((SELECT json_extract(value_json,'$.sampled')>0 FROM app_settings WHERE key='discovery.last_clean'),0)`).Scan(&initialized); err != nil {
		return false
	}
	return initialized == 0
}

func (r *Runtime) RegisterSchedules(ctx context.Context, s *sched.Scheduler) error {
	now := r.now()
	repairStartup, repairInterval, repairCooldown, _ := r.repairTiming()
	gridPeriod := 6 * time.Hour
	if r.opts.GridInterval > 0 {
		gridPeriod = r.opts.GridInterval
	}
	if err := s.RegisterInterval("price_refresh", r.nextRefreshAt(now, r.interval(ctx)), gridPeriod, func(rc *sched.RunCtx) {
		rc.SetNext(r.nextRefreshAt(r.now(), r.interval(ctx)))
		on, e := r.AutoEnabled(ctx)
		if e != nil || !on {
			if e != nil {
				r.opts.Log("价格设置读取失败：%v", e)
			}
			return
		}
		if r.awaitingColdBootstrap(ctx) {
			return
		}
		specs, e := r.planner.DefaultSpecs(ctx, false)
		if e == nil {
			_, e = r.Run(ctx, "scheduled", specs)
		}
		if errors.Is(e, ErrBusy) || errors.Is(e, occupancy.ErrCrawlerBusy) {
			_, _, _, kickLead := r.repairTiming()
			retryIn := min(15*time.Second, max(time.Second, kickLead/2))
			_, _ = rc.SetJobNextSooner("price_refresh", r.now().Add(retryIn))
			return
		}
		if e != nil {
			r.opts.Log("自动价格更新未完成 │ 阶段=[%s]，原因=%v", cycleStagesPlannedText(specs), e)
		}
	}, sched.WithMisfireUnlimited()); err != nil {
		return err
	}
	err := s.RegisterInterval("price_repair", now.Add(repairStartup), repairInterval, func(rc *sched.RunCtx) {
		defer r.dispatchPending(ctx)
		if !occupancy.CrawlerBusy() {
			r.resumePriceEvents(ctx)
		}
		on, e := r.AutoEnabled(ctx)
		if e != nil {
			r.opts.Log("补抓设置读取失败：%v", e)
			return
		}
		if !on || occupancy.CrawlerBusy() {
			return
		}
		if _, e = rc.SetJobNextSooner("price_refresh", r.nextRefreshAt(r.now(), r.interval(ctx))); e != nil {
			r.opts.Log("价格排程校准失败：%v", e)
		}
		tasks, hasMissing, e := r.planner.missingWithAny(ctx, repairCooldown)
		if e != nil {
			r.opts.Log("价格时效检查失败：%v", e)
		} else {
			if e = r.kickStaleAfterMissing(ctx, hasMissing, rc.SetJobNextSooner); e != nil {
				r.opts.Log("价格时效检查失败：%v", e)
			}
			if len(tasks) > 0 {
				if e = r.runRepairWithLock(ctx, tasks); e != nil && !errors.Is(e, ErrBusy) {
					plan, label := resolvePlan("repair", "")
					r.opts.Log("自动补抓未完成 │ 计划=%s(%s)，原因=%v", label, plan, e)
				}
			}
		}
		r.maintainDerived(ctx)
	})
	if err == nil {
		err = r.registerRechecks(ctx, s)
	}
	if err == nil {
		r.mu.Lock()
		r.scheduler = s
		r.mu.Unlock()
	}
	return err
}

func (r *Runtime) SettingsChanged(ctx context.Context, keys, kicks []string) {
	r.mu.Lock()
	scheduler := r.scheduler
	r.mu.Unlock()
	if scheduler == nil {
		return
	}
	for _, key := range keys {
		if key == "crawl.price_interval_hours" {
			next := r.nextRefreshAt(r.now(), r.interval(ctx))
			if e := scheduler.SetNext("price_refresh", next); e != nil {
				r.opts.Log("价格更新排程尚未调整：%v", e)
			} else {
				r.opts.Log("价格更新间隔已生效 │ 下轮=%s", timeutil.FormatSec(next))
			}
		}
		if key == "crawl.auto_price" {
			enabled, e := r.AutoEnabled(ctx)
			if e != nil {
				r.opts.Log("自动更新设置读取失败：%v", e)
			} else if enabled {
				if e = r.kickStale(ctx, scheduler.SetNextSooner); e != nil {
					r.opts.Log("自动价格更新尚未提前安排：%v", e)
				}
			}
		}
	}
	for _, job := range kicks {
		if e := scheduler.SetNext(job, r.now().Add(time.Second)); e != nil {
			r.opts.Log("内容来源设置已保存，对应自动执行尚未接通 │ 来源=%s，原因=%v", job, e)
		}
	}
}

func (r *Runtime) kickStale(ctx context.Context, setNextSooner func(string, time.Time) (bool, error)) error {
	_, hasMissing, err := r.planner.missingWithAny(ctx, 0)
	if err != nil {
		return err
	}
	return r.kickStaleAfterMissing(ctx, hasMissing, setNextSooner)
}

func (r *Runtime) kickStaleAfterMissing(ctx context.Context, hasMissing bool, setNextSooner func(string, time.Time) (bool, error)) error {
	_, _, _, kickLead := r.repairTiming()
	earliest := r.now().Add(kickLead)
	if hasMissing {
		_, err := setNextSooner("price_repair", earliest)
		return err
	}
	ids, err := r.planner.ResolveScope(ctx, "pool", nil)
	if err != nil {
		return err
	}
	regions, err := r.planner.Regions(ctx, nil)
	if err != nil {
		return err
	}
	var last sql.NullString
	if err = r.db.QueryRowContext(ctx, "SELECT MAX(started_at) FROM price_cycles WHERE kind='scheduled'").Scan(&last); err != nil {
		return err
	}
	period := time.Duration(r.interval(ctx)) * time.Hour
	if r.opts.GridInterval > 0 {
		period = r.opts.GridInterval
	}
	previous := r.nextRefreshAt(r.now(), r.interval(ctx)).Add(-period)
	missed := last.Valid && last.String < timestamp(previous)
	fresh := 0
	if len(ids) > 0 {
		rows, e := r.db.QueryContext(ctx, `SELECT appid FROM game_current_prices WHERE appid IN (SELECT CAST(value AS INTEGER) FROM json_each(?)) AND region_code IN (SELECT upper(value) FROM json_each(?)) AND last_success_at>=? GROUP BY appid HAVING COUNT(DISTINCT region_code)=?`, jsonString(ids), jsonString(regionCodes(regions)), timestamp(r.now().Add(-24*time.Hour)), len(regions))
		if e != nil {
			return e
		}
		for rows.Next() {
			fresh++
		}
		e = rows.Err()
		rows.Close()
		if e != nil {
			return e
		}
	}
	// 首次发现已完成或已有失败周期但尚无成功/部分成功周期时，提前安排首轮采集。
	var goodCycles, failedCycles, hasDiscoveryClean int
	_ = r.db.QueryRowContext(ctx, `SELECT
		(SELECT COUNT(*) FROM price_cycles WHERE status IN ('completed','partial') AND COALESCE(units_expected, 0) > 0),
		(SELECT COUNT(*) FROM price_cycles WHERE status='failed'),
		COALESCE((SELECT json_extract(value_json,'$.sampled')>0 FROM app_settings WHERE key='discovery.last_clean'),0)`).Scan(&goodCycles, &failedCycles, &hasDiscoveryClean)
	bootstrapKick := goodCycles == 0 && (failedCycles > 0 || hasDiscoveryClean == 1)
	if missed || bootstrapKick || (len(ids) > 0 && float64(fresh)/float64(len(ids)) < .5) {
		changed, err := setNextSooner("price_refresh", earliest)
		if err == nil && changed {
			r.opts.Log("监控价格需要更新，已安排自动执行")
		}
		return err
	}
	return nil
}

func (r *Runtime) RunRepair(parent context.Context, cooldown time.Duration) error {
	ctx, release, err := r.begin(parent)
	if err != nil {
		return err
	}
	defer r.dispatchPending(parent)
	defer release()
	tasks, err := r.planner.Missing(ctx, cooldown)
	if err != nil || len(tasks) == 0 {
		return err
	}
	return r.runRepairTasks(ctx, tasks)
}

func (r *Runtime) runRepairWithLock(parent context.Context, tasks []TargetBatch) error {
	ctx, release, err := r.begin(parent)
	if err != nil {
		return err
	}
	defer release()
	return r.runRepairTasks(ctx, tasks)
}

func (r *Runtime) runRepairTasks(ctx context.Context, tasks []TargetBatch) error {
	regions, err := r.planner.Regions(ctx, nil)
	if err != nil {
		return err
	}
	_, _, err = r.runJob(ctx, 0, "repair", "", "", "scheduled", tasks, regions, nil)
	return err
}

func (r *Runtime) dispatchPending(ctx context.Context) {
	if ctx.Err() == nil && r.opts.AfterRepair != nil {
		if e := r.opts.AfterRepair(ctx); e != nil {
			r.opts.Log("本次待发提醒尚未处理完成：%v", e)
		}
	}
}

func (r *Runtime) resumePriceEvents(ctx context.Context) {
	ids, err := r.planner.planIDs(ctx, `SELECT id FROM price_cycles WHERE event_retry_json IS NOT NULL AND finished_at IS NOT NULL
		UNION ALL SELECT -id FROM crawl_jobs WHERE cycle_id IS NULL AND event_retry_json IS NOT NULL`)
	if err != nil {
		r.opts.Log("待恢复价格变化读取失败：%v", err)
		return
	}
	detector := priceevents.New(r.db, r.gate)
	recovered := false
	for _, id := range ids {
		if ctx.Err() != nil {
			break
		}
		if _, err = detector.Detect(ctx, id); err != nil {
			r.opts.Log("价格变化待恢复 │ 编号=%d，原因=%v", id, err)
		} else {
			recovered = true
		}
	}
	if recovered {
		r.bus.Publish("price_events.updated")
	}
}

func (r *Runtime) Recover(ctx context.Context) error {
	now := r.now()
	cutoff := timestamp(now)
	err := r.gate.WithWrite(ctx, store.PriorityBackground, func(conn *sql.Conn) error {
		for _, statement := range []string{
			`UPDATE crawl_jobs SET status='failed',finished_at=?,error='进程重启中断' WHERE status='running' AND (started_at IS NULL OR started_at<?)`,
			`UPDATE price_cycles SET status='failed',finished_at=?,error='进程重启中断' WHERE status IN ('planning','running','repairing','finalizing') AND (started_at IS NULL OR started_at<?)`,
		} {
			if _, e := conn.ExecContext(ctx, statement, cutoff, cutoff); e != nil {
				return e
			}
		}
		return r.recoverPendingStages(ctx, conn)
	})
	r.recoverProxyRuns(ctx, cutoff)
	if err == nil {
		r.resumePriceEvents(ctx)
	}
	return err
}

func (r *Runtime) Close(ctx context.Context) error {
	r.mu.Lock()
	r.closing = true
	if r.interrupt != nil {
		r.interrupt()
	}
	if r.workCancel != nil {
		r.workCancel()
	}
	r.mu.Unlock()
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for {
		r.mu.Lock()
		busy := r.busy || r.scheduled > 0
		r.mu.Unlock()
		if !busy {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("价格任务尚未退出：%w", ctx.Err())
		case <-ticker.C:
		}
	}
}
