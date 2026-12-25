package clashservice

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"strings"
	"testing"

	"holdexar/server-go/internal/clashkernel"
	"holdexar/server-go/internal/netenv"
	"holdexar/server-go/internal/proxypool"
	"holdexar/server-go/internal/settings"
	"holdexar/server-go/internal/store"
)

func stubFetch(svc *Service, byID map[int64]func() (*SubscriptionFetch, error)) {
	svc.FetchOnline = func(ctx context.Context, id int64, url string) (*SubscriptionFetch, error) {
		if fn, ok := byID[id]; ok {
			return fn()
		}
		return nil, fmt.Errorf("下载订阅失败：所有通道均未成功")
	}
}

func fetchOK(raw string) (*SubscriptionFetch, error) {
	return &SubscriptionFetch{Raw: []byte(raw), Title: "机场名", Userinfo: "upload=1; download=2; total=100", Nodes: 2}, nil
}

func fetchFail() (*SubscriptionFetch, error) {
	return nil, fmt.Errorf("下载订阅失败：所有通道均未成功")
}

func TestKernelPortOptionsThreeStates(t *testing.T) {
	svc, kernel, _ := newFixture(t)
	ctx := context.Background()

	port, allocate, err := svc.KernelPortOptions(ctx)
	if err != nil || allocate != true || port != 0 {
		t.Fatalf("未运行缺省应动态分配：%d %v %v", port, allocate, err)
	}
	var mode string
	if err := svc.DB.QueryRowContext(ctx, `SELECT CAST(json_extract(value_json,'$') AS TEXT) FROM app_settings WHERE key=?`, portModeKey).Scan(&mode); err != nil || mode != "auto" {
		t.Fatalf("归一化模式未写回：%v %q", err, mode)
	}

	if err := svc.Gate.WithWrite(ctx, store.PriorityInteractive, func(conn *sql.Conn) error {
		if err := settingsWrite(conn, portModeKey, "fixed"); err != nil {
			return err
		}
		return settingsWrite(conn, portKey, 18347)
	}); err != nil {
		t.Fatal(err)
	}
	port, allocate, err = svc.KernelPortOptions(ctx)
	if err != nil || allocate || port != 18347 {
		t.Fatalf("fixed 模式应用存档口：%d %v %v", port, allocate, err)
	}

	if err := svc.Gate.WithWrite(ctx, store.PriorityInteractive, func(conn *sql.Conn) error {
		return settingsWrite(conn, portModeKey, "auto")
	}); err != nil {
		t.Fatal(err)
	}
	kernel.st = runningStatus("")
	port, allocate, err = svc.KernelPortOptions(ctx)
	if err != nil || allocate || port != 18347 {
		t.Fatalf("在跑应沿用现口：%d %v %v", port, allocate, err)
	}

	if err := svc.Gate.WithWrite(ctx, store.PriorityInteractive, func(conn *sql.Conn) error {
		if err := settingsWrite(conn, portModeKey, "fixed"); err != nil {
			return err
		}
		return settingsWrite(conn, portKey, 70000)
	}); err != nil {
		t.Fatal(err)
	}
	kernel.st = clashkernel.Status{}
	port, allocate, err = svc.KernelPortOptions(ctx)
	if err != nil || !allocate || port != 0 {
		t.Fatalf("无效存档口应回落动态分配：%d %v %v", port, allocate, err)
	}
	var modeAfter string
	if err := svc.DB.QueryRowContext(ctx, `SELECT CAST(json_extract(value_json,'$') AS TEXT) FROM app_settings WHERE key=?`, portModeKey).Scan(&modeAfter); err != nil || modeAfter != "auto" {
		t.Fatalf("无效存档口的模式归一化未写回：%v %q", err, modeAfter)
	}
}

func settingsWrite(conn *sql.Conn, key string, value any) error {
	return settings.WriteValue(context.Background(), conn, key, value)
}

func TestResolveOrderAndOnlineFirst(t *testing.T) {
	svc, _, _ := newFixture(t)
	seedSubscription(t, svc, 1, "https://sub.example.com/a", "老订阅", "", false)
	seedSubscription(t, svc, 2, "https://sub.example.com/b", "新订阅", "", false)
	seedSubscription(t, svc, 3, "https://sub.example.com/c", "最新订阅", "", false)
	stubFetch(svc, map[int64]func() (*SubscriptionFetch, error){2: func() (*SubscriptionFetch, error) { return fetchOK(subYAML) }})

	picked, err := svc.ResolveStartableClash(context.Background(), nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if picked.Subscription.ID != 2 || picked.Cached {
		t.Fatalf("应选中在线成功的 2：%+v", picked.Subscription)
	}
	if len(picked.Attempts) != 1 || picked.Attempts[0].ID != 3 || picked.Attempts[0].Label != "最新订阅" || picked.Attempts[0].Error == "" {
		t.Fatalf("淘汰候选未进 attempts：%+v", picked.Attempts)
	}
	if picked.Title != "机场名" || picked.Nodes != 2 || picked.Userinfo == "" {
		t.Fatalf("候选元数据不符：%+v", picked)
	}
	if _, err := os.Stat(SubscriptionConfigPath(svc.DataDir, 2)); err != nil {
		t.Fatalf("在线取到的原文未写缓存：%v", err)
	}
	if _, err := os.Stat(picked.ConfigPath); err != nil {
		t.Fatalf("运行配置未生成：%v", err)
	}
}

func TestResolveRequestedFirstAndCacheFallback(t *testing.T) {
	svc, _, _ := newFixture(t)
	url := "https://sub.example.com/a"
	seedSubscription(t, svc, 1, url, "老订阅", "", false)
	seedSubscription(t, svc, 2, "https://sub.example.com/b", "新订阅", "", false)
	seedSnapshot(t, svc, 1, url, []byte(subYAML), "缓存面板", "")
	stubFetch(svc, nil)
	ctx := context.Background()

	requested := int64(2)
	picked, err := svc.ResolveStartableClash(ctx, &requested, false)
	if err != nil {
		t.Fatal(err)
	}
	if picked.Subscription.ID != 1 || !picked.Cached {
		t.Fatalf("显式请求 2 失败应落到有缓存的 1：%+v", picked.Subscription)
	}
	if len(picked.Attempts) != 1 || picked.Attempts[0].ID != 2 {
		t.Fatalf("attempts 应记录 2 的失败：%+v", picked.Attempts)
	}
	if picked.Title != "缓存面板" {
		t.Fatalf("缓存路径标题应取快照面板名：%q", picked.Title)
	}

	picked, err = svc.ResolveStartableClash(ctx, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if picked.Subscription.ID != 1 || !picked.Cached {
		t.Fatalf("缓存兜底应返回 1：%+v", picked.Subscription)
	}
}

func TestResolveAllDeadAggregates(t *testing.T) {
	svc, _, _ := newFixture(t)
	seedSubscription(t, svc, 1, "https://sub.example.com/a", "甲", "", false)
	seedSubscription(t, svc, 2, "", "乙", "", false)
	stubFetch(svc, nil)

	_, err := svc.ResolveStartableClash(context.Background(), nil, false)
	se, detail := statusErrOf(t, err)
	if se.Status != 400 {
		t.Fatalf("全灭应 400：%+v", se)
	}
	if !strings.HasPrefix(detail, "所有可用订阅都取不到配置（") || !strings.Contains(detail, "甲：") {
		t.Fatalf("聚合文案缺候选原因：%s", detail)
	}
}

func TestResolveNoUsableSubs(t *testing.T) {
	svc, _, _ := newFixture(t)
	seedSubscription(t, svc, 1, "https://sub.example.com/a", "甲", "", true)
	seedSubscription(t, svc, 2, "https://sub.example.com/b", "乙", `{"traffic":"upload=0; download=0; total=100; expire=1000000000"}`, false)

	_, err := svc.ResolveStartableClash(context.Background(), nil, false)
	se, detail := statusErrOf(t, err)
	if se.Status != 400 || detail != "没有可用的 Clash 订阅（全部已废弃或尚未添加），请在订阅区手动删除或更换订阅" {
		t.Fatalf("无可用订阅文案不符：%s", detail)
	}
}

func TestResolveKVSelectedUsedAsRequest(t *testing.T) {
	svc, _, _ := newFixture(t)
	seedSubscription(t, svc, 1, "https://sub.example.com/a", "老订阅", "", false)
	seedSubscription(t, svc, 2, "https://sub.example.com/b", "新订阅", "", false)
	stubFetch(svc, map[int64]func() (*SubscriptionFetch, error){2: func() (*SubscriptionFetch, error) { return fetchOK(subYAML) }})
	ctx := context.Background()
	if err := svc.RememberSelectedSub(ctx, 1); err != nil {
		t.Fatal(err)
	}

	picked, err := svc.ResolveStartableClash(ctx, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if picked.Subscription.ID != 2 || len(picked.Attempts) != 1 || picked.Attempts[0].ID != 1 {
		t.Fatalf("KV 选中应按请求对待：%+v", picked)
	}
}

func TestStartClashBranches(t *testing.T) {
	svc, _, _ := newFixture(t)
	ctx := context.Background()

	_, err := svc.StartClash(ctx, nil)
	if se, detail := statusErrOf(t, err); se.Status != 400 || detail != "未找到内核，请先安装" {
		t.Fatalf("未装内核文案不符：%s", detail)
	}
	writeExe(t, svc.DataDir)

	_, err = svc.StartClash(ctx, nil)
	if se, detail := statusErrOf(t, err); se.Status != 400 || detail != "尚未保存 Clash 订阅链接，请先添加" {
		t.Fatalf("无订阅文案不符：%s", detail)
	}

	seedSubscription(t, svc, 1, "https://sub.example.com/a", "甲", "", false)

	missing := int64(9)
	_, err = svc.StartClash(ctx, &missing)
	if se, detail := statusErrOf(t, err); se.Status != 404 || detail != "指定的订阅不存在" {
		t.Fatalf("订阅不存在应 404：%s", detail)
	}

	seedSubscription(t, svc, 2, "https://sub.example.com/b", "乙", "", false)
	if err := svc.Gate.WithWrite(ctx, store.PriorityInteractive, func(conn *sql.Conn) error {
		_, err := conn.ExecContext(ctx, `UPDATE proxy_subscriptions SET deprecated=1, deprecated_reason=? WHERE id=2`, "节点大量失效")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	deprecated := int64(2)
	_, err = svc.StartClash(ctx, &deprecated)
	if se, detail := statusErrOf(t, err); se.Status != 400 || !strings.Contains(detail, "该订阅已废弃（节点大量失效）") || !strings.Contains(detail, "手动删除该订阅") {
		t.Fatalf("废弃订阅文案不符：%s", detail)
	}
	if err := svc.Gate.WithWrite(ctx, store.PriorityInteractive, func(conn *sql.Conn) error {
		_, err := conn.ExecContext(ctx, `UPDATE proxy_subscriptions SET deprecated_reason=NULL WHERE id=2`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	_, err = svc.StartClash(ctx, &deprecated)
	if se, detail := statusErrOf(t, err); se.Status != 400 || !strings.Contains(detail, "不可用节点超过 95%") {
		t.Fatalf("废弃订阅缺省理由不符：%s", detail)
	}
}

func TestStartClashSuccessChain(t *testing.T) {
	svc, kernel, _ := newFixture(t)
	writeExe(t, svc.DataDir)
	svc.VersionProbe = func(string) string { return "mihomo v1.19.32" }
	seedSubscription(t, svc, 1, "https://sub.example.com/a", "", "", false)
	stubFetch(svc, map[int64]func() (*SubscriptionFetch, error){1: func() (*SubscriptionFetch, error) { return fetchOK(subYAML) }})
	ctx := context.Background()

	var firstChecks []int64
	svc.FirstCheck = func(subID int64, probeAll bool) {
		if !probeAll {
			t.Fatalf("启动首检应全量探测")
		}
		firstChecks = append(firstChecks, subID)
	}

	result, err := svc.StartClash(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !result.Running || !result.Started || result.Reloaded || result.UsedCache {
		t.Fatalf("启动结果标记不符：%+v", result)
	}
	if result.Subscription.ID != 1 || result.FallbackFrom != nil || result.Nodes == nil || *result.Nodes != 2 {
		t.Fatalf("启动响应元数据不符：%+v %+v", result.Subscription, result.FallbackFrom)
	}
	if len(kernel.startOpts) != 1 {
		t.Fatalf("未运行应走 Start：%+v", kernel.startOpts)
	}
	opts := kernel.startOpts[0]
	if !opts.InjectLanes || opts.SubscriptionURL != "https://sub.example.com/a" {
		t.Fatalf("Start 选项缺 lane 注入或订阅归属：%+v", opts)
	}

	if got := svc.SelectedSubID(ctx); got == nil || *got != 1 {
		t.Fatalf("启动成功应落 selected KV：%v", got)
	}
	var events int
	if err := svc.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM proxy_events WHERE kind='clash' AND target='subscription' AND proxy_label=?`, "clash:18347").Scan(&events); err != nil || events != 1 {
		t.Fatalf("走线日志未落账：%v %d", err, events)
	}
	var imported sql.NullString
	if err := svc.DB.QueryRowContext(ctx, `SELECT CAST(last_imported_at AS TEXT), CAST(last_stats AS TEXT) FROM proxy_subscriptions WHERE id=1`).Scan(&imported, &imported); err != nil || !imported.Valid {
		t.Fatalf("导入回填未落库：%v", err)
	}
	var label string
	if err := svc.DB.QueryRowContext(ctx, `SELECT label FROM proxy_subscriptions WHERE id=1`).Scan(&label); err != nil || label != "机场名" {
		t.Fatalf("名称链应取机场名：%v %q", err, label)
	}
	var stats string
	if err := svc.DB.QueryRowContext(ctx, `SELECT CAST(last_stats AS TEXT) FROM proxy_subscriptions WHERE id=1`).Scan(&stats); err != nil ||
		!strings.Contains(stats, `"traffic"`) || !strings.Contains(stats, `"cached"`) {
		t.Fatalf("导入回填未按整体替换落库：%v %s", err, stats)
	}
	if len(firstChecks) != 1 || firstChecks[0] != 1 {
		t.Fatalf("首检挂点未触发：%v", firstChecks)
	}
}

func TestStartClashKernelFailure502(t *testing.T) {
	svc, kernel, _ := newFixture(t)
	writeExe(t, svc.DataDir)
	seedSubscription(t, svc, 1, "https://sub.example.com/a", "甲", "", false)
	stubFetch(svc, map[int64]func() (*SubscriptionFetch, error){1: func() (*SubscriptionFetch, error) { return fetchOK(subYAML) }})
	kernel.startFn = func(clashkernel.StartOptions) (clashkernel.Status, error) {
		return clashkernel.Status{}, errors.New("代理入口未由内核进程监听：18347")
	}

	_, err := svc.StartClash(context.Background(), nil)
	if se, detail := statusErrOf(t, err); se.Status != 502 || !strings.HasPrefix(detail, "内核启动失败: ") {
		t.Fatalf("内核启动失败应 502：%+v", se)
	}
}

func TestStartClashFallbackFrom(t *testing.T) {
	svc, _, _ := newFixture(t)
	writeExe(t, svc.DataDir)
	seedSubscription(t, svc, 1, "https://sub.example.com/a", "老订阅", "", false)
	seedSubscription(t, svc, 2, "https://sub.example.com/b", "新订阅", "", false)
	stubFetch(svc, map[int64]func() (*SubscriptionFetch, error){2: func() (*SubscriptionFetch, error) { return fetchOK(subYAML) }})

	requested := int64(1)
	result, err := svc.StartClash(context.Background(), &requested)
	if err != nil {
		t.Fatal(err)
	}
	if result.FallbackFrom == nil || result.FallbackFrom.ID != 1 || result.FallbackFrom.Label == nil || *result.FallbackFrom.Label != "老订阅" {
		t.Fatalf("fallbackFrom 应指向被淘汰的请求候选：%+v", result.FallbackFrom)
	}
	if result.Subscription.ID != 2 {
		t.Fatalf("实际启动的订阅应为 2：%+v", result.Subscription)
	}
}

func TestSwitchClashNotRunning(t *testing.T) {
	svc, _, _ := newFixture(t)
	seedSubscription(t, svc, 1, "https://sub.example.com/a", "甲", "", false)

	_, err := svc.SwitchClash(context.Background(), 1)
	if se, detail := statusErrOf(t, err); se.Status != 400 || detail != "Clash 未运行：点「启动」拉起内核，启动时将使用选中的订阅" {
		t.Fatalf("未运行文案不符：%s", detail)
	}
}

func TestSwitchClashIdempotent(t *testing.T) {
	svc, kernel, _ := newFixture(t)
	seedSubscription(t, svc, 1, "https://sub.example.com/a", "甲", "", false)
	kernel.st = runningStatus("")
	kernel.runningSub = "https://sub.example.com/a"

	result, err := svc.SwitchClash(context.Background(), 1)
	if err != nil {
		t.Fatal(err)
	}
	if result.Switched || !result.Running || result.Port == nil || *result.Port != 18347 {
		t.Fatalf("同订阅应幂等 switched=false：%+v", result)
	}
	if len(kernel.ensureOpts) != 0 || len(kernel.startOpts) != 0 {
		t.Fatalf("幂等分支不应触碰内核：%+v %+v", kernel.startOpts, kernel.ensureOpts)
	}
}

func TestSwitchClashSuccessHotReload(t *testing.T) {
	svc, kernel, _ := newFixture(t)
	writeExe(t, svc.DataDir)
	seedSubscription(t, svc, 1, "https://sub.example.com/a", "甲", "", false)
	kernel.st = runningStatus("")
	kernel.runningSub = "https://sub.example.com/old"
	ctx := context.Background()

	var firstChecks []int64
	svc.FirstCheck = func(subID int64, probeAll bool) {
		if !probeAll {
			t.Fatalf("切换首检应全量探测")
		}
		firstChecks = append(firstChecks, subID)
	}

	stubFetch(svc, map[int64]func() (*SubscriptionFetch, error){1: func() (*SubscriptionFetch, error) { return fetchOK(subYAML) }})
	result, err := svc.SwitchClash(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	if !result.Switched || !result.Reloaded || result.Started {
		t.Fatalf("切换应热重载（进程不动）：%+v", result)
	}
	if len(kernel.ensureOpts) != 1 || kernel.ensureOpts[0].SubscriptionURL != "https://sub.example.com/a" {
		t.Fatalf("切换应走 EnsureRunning（在跑）：%+v", kernel.ensureOpts)
	}
	if _, err := os.Stat(SubscriptionConfigPath(svc.DataDir, 1)); err != nil {
		t.Fatalf("切换下载的原文未写缓存：%v", err)
	}
	if got := svc.SelectedSubID(ctx); got == nil || *got != 1 {
		t.Fatalf("切换成功应落 selected KV：%v", got)
	}
	if len(firstChecks) != 1 || firstChecks[0] != 1 {
		t.Fatalf("切换首检挂点未触发：%v", firstChecks)
	}
}

func TestSwitchClashReloadRejected400(t *testing.T) {
	svc, kernel, _ := newFixture(t)
	writeExe(t, svc.DataDir)
	seedSubscription(t, svc, 1, "https://sub.example.com/a", "甲", "", false)
	kernel.st = runningStatus("")
	kernel.runningSub = "https://sub.example.com/old"
	if err := os.WriteFile(SubscriptionConfigPath(svc.DataDir, 1), []byte(subYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	kernel.ensureFn = func(clashkernel.EnsureRunningOptions) (clashkernel.EnsureRunResult, error) {
		return clashkernel.EnsureRunResult{}, &clashkernel.ReloadRejectedError{Detail: "内核拒绝新配置（HTTP 400）"}
	}

	_, err := svc.SwitchClash(context.Background(), 1)
	if se, detail := statusErrOf(t, err); se.Status != 400 || !strings.Contains(detail, "内核拒绝新配置") {
		t.Fatalf("拒载应 400：%+v", se)
	}
	if !kernel.Status().Running {
		t.Fatalf("拒载不应停内核")
	}
}

func TestSwitchClashFailure502(t *testing.T) {
	svc, kernel, _ := newFixture(t)
	writeExe(t, svc.DataDir)
	seedSubscription(t, svc, 1, "https://sub.example.com/a", "甲", "", false)
	kernel.st = runningStatus("")
	kernel.runningSub = "https://sub.example.com/old"
	if err := os.WriteFile(SubscriptionConfigPath(svc.DataDir, 1), []byte(subYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	kernel.ensureFn = func(clashkernel.EnsureRunningOptions) (clashkernel.EnsureRunResult, error) {
		return clashkernel.EnsureRunResult{}, errors.New("控制器通路故障")
	}

	_, err := svc.SwitchClash(context.Background(), 1)
	if se, detail := statusErrOf(t, err); se.Status != 502 || !strings.HasPrefix(detail, "切换失败: ") {
		t.Fatalf("通路故障应 502：%+v", se)
	}
}

func TestSwitchClashDeprecatedAndMissing(t *testing.T) {
	svc, kernel, _ := newFixture(t)
	seedSubscription(t, svc, 1, "https://sub.example.com/a", "甲", "", true)
	kernel.st = runningStatus("")

	_, err := svc.SwitchClash(context.Background(), 1)
	if se, detail := statusErrOf(t, err); se.Status != 400 || !strings.Contains(detail, "后端不再使用") || strings.Contains(detail, "手动删除该订阅") {
		t.Fatalf("切换的废弃文案应短版（无恢复引导）：%s", detail)
	}
	missing := int64(9)
	_, err = svc.SwitchClash(context.Background(), missing)
	if se, _ := err.(*StatusError); se == nil || se.Status != 404 {
		t.Fatalf("切换订阅不存在应 404：%v", err)
	}
}

func TestSelectClashRoundtrip(t *testing.T) {
	svc, _, _ := newFixture(t)
	seedSubscription(t, svc, 1, "https://sub.example.com/a", "甲", "", false)
	ctx := context.Background()

	selected, err := svc.SelectClash(ctx, 1)
	if err != nil || selected != 1 {
		t.Fatalf("点选返回不符：%d %v", selected, err)
	}
	if got := svc.SelectedSubID(ctx); got == nil || *got != 1 {
		t.Fatalf("点选未落 KV：%v", got)
	}
	missing := int64(9)
	_, err = svc.SelectClash(ctx, missing)
	if se, _ := err.(*StatusError); se == nil || se.Status != 404 {
		t.Fatalf("点选不存在的订阅应 404：%v", err)
	}
}

func TestStopClashClearsRuntime(t *testing.T) {
	svc, kernel, _ := newFixture(t)
	kernel.st = runningStatus("x")
	kernel.runningSub = "https://sub.example.com/a"

	result := svc.StopClash()
	if kernel.stopCount != 1 {
		t.Fatalf("Stop 未触达内核实例")
	}
	if result.Running || result.Port != nil || result.SubscriptionURL != nil {
		t.Fatalf("停止后运行态应清账：%+v", result)
	}
	if result.ConfigPath == nil || *result.ConfigPath != "x" {
		t.Fatalf("停止后 configPath 应保留：%+v", result)
	}
}

func TestApplySubscriptionNameChain(t *testing.T) {
	svc, _, _ := newFixture(t)
	ctx := context.Background()

	seedSubscription(t, svc, 1, "https://sub.example.com/a", "", "", false)
	name, err := svc.ApplySubscriptionNameChain(ctx, 1, "机场名")
	if err != nil || name != "机场名" {
		t.Fatalf("无名行应取机场名：%q %v", name, err)
	}
	name, _ = svc.ApplySubscriptionNameChain(ctx, 1, "机场改名")
	if name != "机场改名" {
		t.Fatalf("panel 来源应跟随机场改名：%q", name)
	}

	if err := svc.Gate.WithWrite(ctx, store.PriorityInteractive, func(conn *sql.Conn) error {
		_, err := conn.ExecContext(ctx, `UPDATE proxy_subscriptions SET label=?, last_stats=? WHERE id=1`, "我起的名", `{"labelSource":"user"}`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	name, _ = svc.ApplySubscriptionNameChain(ctx, 1, "机场又改名")
	if name != "我起的名" {
		t.Fatalf("用户命名不应被机场名覆盖：%q", name)
	}

	if err := svc.Gate.WithWrite(ctx, store.PriorityInteractive, func(conn *sql.Conn) error {
		_, err := conn.ExecContext(ctx, `UPDATE proxy_subscriptions SET label=?, last_stats=NULL WHERE id=1`, "旧自动名")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	name, _ = svc.ApplySubscriptionNameChain(ctx, 1, "机场名")
	if name != "旧自动名" {
		t.Fatalf("老数据不等机场名应视为用户命名锁死：%q", name)
	}

	name, _ = svc.ApplySubscriptionNameChain(ctx, 1, "旧自动名")
	if name != "旧自动名" {
		t.Fatalf("同名应保持：%q", name)
	}
	var stats string
	if err := svc.DB.QueryRowContext(ctx, `SELECT CAST(last_stats AS TEXT) FROM proxy_subscriptions WHERE id=1`).Scan(&stats); err != nil || !strings.Contains(stats, `"labelSource":"panel"`) {
		t.Fatalf("同名历史行应补 panel 标记：%v %s", err, stats)
	}
}

func TestFetchOnlineDefaultGuardAndFlow(t *testing.T) {
	svc, _, _ := newFixture(t)
	url := "https://sub.example.com/a"
	seedSubscription(t, svc, 1, url, "甲", "", false)
	ctx := context.Background()

	if _, err := svc.fetchOnlineDefault(ctx, 1, "https://sub.example.com/other"); err == nil || !strings.Contains(err.Error(), "订阅地址与缓存归属不一致") {
		t.Fatalf("默认在线拉取缺归属守卫：%v", err)
	}

	if _, err := svc.fetchOnlineDefault(ctx, 1, url); err == nil {
		t.Fatalf("无通道时应失败")
	}
}

func TestRestartForPortValidatesAndSkipsStoppedWithoutWriteGate(t *testing.T) {
	svc, kernel, _ := newFixture(t)
	ctx := context.Background()

	for _, bad := range []int{0, -1, 65536} {
		err := svc.RestartForPort(ctx, bad)
		if se, _ := statusErrOf(t, err); se.Status != 400 {
			t.Fatalf("非法端口 %d 应 400：%+v", bad, se)
		}
	}

	if err := svc.Gate.PauseWrites(ctx); err != nil {
		t.Fatal(err)
	}
	defer svc.Gate.ResumeWrites()

	if err := svc.RestartForPort(ctx, 18888); err != nil {
		t.Fatalf("未运行内核应直接返回 nil：%v", err)
	}
	if len(kernel.startOpts) != 0 || len(kernel.ensureOpts) != 0 {
		t.Fatalf("未运行内核不应触碰启停：start=%+v ensure=%+v", kernel.startOpts, kernel.ensureOpts)
	}
}

func TestRestartForPortRestartsRunningAndRecoversOnFailure(t *testing.T) {
	svc, kernel, dir := newFixture(t)
	writeExe(t, dir)
	ctx := context.Background()

	cfgPath := SubscriptionConfigPath(dir, 1)
	runtimePath := strings.TrimSuffix(cfgPath, ".yaml") + runtimeSuffix
	kernel.st = runningStatus(runtimePath)
	kernel.st.SubscriptionURL = "https://sub.example.com/a"
	kernel.runningSub = kernel.st.SubscriptionURL

	if err := svc.Gate.PauseWrites(ctx); err != nil {
		t.Fatal(err)
	}
	if err := svc.RestartForPort(ctx, 18888); err != nil {
		t.Fatalf("在跑切端口失败：%v", err)
	}
	svc.Gate.ResumeWrites()

	if len(kernel.ensureOpts) != 1 {
		t.Fatalf("应调一次 EnsureRunning：%+v", kernel.ensureOpts)
	}
	got := kernel.ensureOpts[0]
	if got.MixedPort != 18888 || got.AllocateMixedPort || !got.ForceRestart || !got.InjectLanes || got.SubscriptionURL != "https://sub.example.com/a" {
		t.Fatalf("EnsureRunning 选项不符：%+v", got)
	}

	// 失败且内核已停时按原端口恢复，再回错误。
	kernel.ensureOpts = nil
	kernel.st = runningStatus(runtimePath)
	kernel.st.Port = 18347
	kernel.st.SubscriptionURL = "https://sub.example.com/a"
	calls := 0
	kernel.ensureFn = func(opts clashkernel.EnsureRunningOptions) (clashkernel.EnsureRunResult, error) {
		calls++
		if calls == 1 {
			kernel.st.Running = false
			return clashkernel.EnsureRunResult{}, errors.New("端口被占用")
		}
		kernel.st = runningStatus(runtimePath)
		return clashkernel.EnsureRunResult{Status: kernel.st, Started: true}, nil
	}
	err := svc.RestartForPort(ctx, 19999)
	if se, _ := statusErrOf(t, err); se.Status != 502 {
		t.Fatalf("重启失败应 502：%+v", se)
	}
	if len(kernel.ensureOpts) != 2 || kernel.ensureOpts[1].MixedPort != 18347 || kernel.ensureOpts[1].AllocateMixedPort {
		t.Fatalf("停机后未按原端口恢复：%+v", kernel.ensureOpts)
	}

	// ReloadRejectedError 映射 400。
	kernel.ensureOpts = nil
	kernel.st = runningStatus(runtimePath)
	kernel.ensureFn = func(clashkernel.EnsureRunningOptions) (clashkernel.EnsureRunResult, error) {
		return clashkernel.EnsureRunResult{}, &clashkernel.ReloadRejectedError{Detail: "配置被拒"}
	}
	err = svc.RestartForPort(ctx, 18888)
	if se, detail := statusErrOf(t, err); se.Status != 400 || detail != "配置被拒" {
		t.Fatalf("拒载应 400：%+v", se)
	}
}

func TestRestartForPortEmptyConfigPathFallbackAndCtxCancel(t *testing.T) {
	svc, kernel, dir := newFixture(t)
	writeExe(t, dir)
	ctx := context.Background()
	subURL := "https://sub.example.com/a"
	seedSubscription(t, svc, 1, subURL, "甲", "", false)
	if err := os.WriteFile(SubscriptionConfigPath(dir, 1), []byte(subYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	kernel.st = runningStatus("")
	kernel.st.SubscriptionURL = subURL

	if err := svc.RestartForPort(ctx, 18999); err != nil {
		t.Fatalf("空 ConfigPath 应能由缓存补全：%v", err)
	}
	if len(kernel.ensureOpts) != 1 || kernel.ensureOpts[0].MixedPort != 18999 {
		t.Fatalf("未触发 EnsureRunning：%+v", kernel.ensureOpts)
	}

	svc.TestLock.Lock()
	cctx, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() {
		done <- svc.RestartForPort(cctx, 18999)
	}()
	cancel()
	svc.TestLock.Unlock()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("等待 TestLock 期间取消 ctx 应返回 context.Canceled：%v", err)
	}
}

func TestMarkImportedPreservesLastStats(t *testing.T) {
	svc, _, _ := newFixture(t)
	ctx := context.Background()
	seedSubscription(t, svc, 1, "https://sub.example.com/a", "原名", "", false)
	if err := svc.Gate.WithWrite(ctx, store.PriorityInteractive, func(conn *sql.Conn) error {
		_, err := conn.ExecContext(ctx, `UPDATE proxy_subscriptions SET last_stats=? WHERE id=1`, `{"labelSource":"user","alive":3}`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	nodesCount := 5
	if err := svc.MarkImported(ctx, 1, "upload=1; download=2; total=100", &nodesCount, true); err != nil {
		t.Fatal(err)
	}
	var mergedStats string
	if err := svc.DB.QueryRowContext(ctx, `SELECT CAST(last_stats AS TEXT) FROM proxy_subscriptions WHERE id=1`).Scan(&mergedStats); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(mergedStats, `"labelSource":"user"`) || !strings.Contains(mergedStats, `"alive":3`) ||
		!strings.Contains(mergedStats, `"cached":true`) || !strings.Contains(mergedStats, `"nodes":5`) {
		t.Fatalf("MarkImported 不得覆盖既有 last_stats 字段：%s", mergedStats)
	}
}

func TestEnsureSelectorRoutedSwitchesOffDirectAndPicksFastestHealthy(t *testing.T) {
	svc, kernel, _ := newFixture(t)
	ctx := context.Background()
	kernel.st = clashkernel.Status{Running: true, Port: 18347, ControllerURL: "http://127.0.0.1:19090"}

	ctl := &stubTestController{
		proxies: map[string]map[string]any{
			"GLOBAL": {
				"type": "Selector",
				"now":  "DIRECT",
				"all":  []any{"DIRECT", "REJECT", "HlProbeLane-1", "NodeSlow", "NodeDead", "NodeFast"},
			},
		},
	}
	svc.ControllerFactory = func(string, string) clashTestController { return ctl }

	// Seed ledger: NodeDead (10ms, dead), NodeSlow (300ms, active), NodeFast (50ms, active)
	if err := svc.Gate.WithWrite(ctx, store.PriorityInteractive, func(conn *sql.Conn) error {
		_, err := conn.ExecContext(ctx, `INSERT INTO proxy_nodes
			(node_id, runtime_name, proxy_type, state, original_name, l0_delay_ms, consecutive_failures) VALUES
			('id-dead', 'rt-dead', 'ss', ?, 'NodeDead', 10, 3),
			('id-slow', 'rt-slow', 'ss', ?, 'NodeSlow', 300, 0),
			('id-fast', 'rt-fast', 'ss', ?, 'NodeFast', 50, 0)`,
			proxypool.NodeDead, proxypool.NodeActive, proxypool.NodeActive)
		return err
	}); err != nil {
		t.Fatal(err)
	}

	got, switched := svc.EnsureSelectorRouted(ctx)
	if !switched || got != "NodeFast" {
		t.Fatalf("want switched=true target=NodeFast, got switched=%v target=%q", switched, got)
	}
	// Already on healthy node: should be a no-op
	got, switched = svc.EnsureSelectorRouted(ctx)
	if switched || got != "NodeFast" {
		t.Fatalf("healthy selected node should stay unchanged, got switched=%v target=%q", switched, got)
	}
	// If selected node becomes dead, should switch to next healthy node
	if err := svc.Gate.WithWrite(ctx, store.PriorityInteractive, func(conn *sql.Conn) error {
		_, err := conn.ExecContext(ctx, `UPDATE proxy_nodes SET state=? WHERE original_name='NodeFast'`, proxypool.NodeDead)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	got, switched = svc.EnsureSelectorRouted(ctx)
	if !switched || got != "NodeSlow" {
		t.Fatalf("dead selected node should switch to NodeSlow, got switched=%v target=%q", switched, got)
	}
}

func TestEnsureSelectorRoutedFallsBackToFirstRealNodeWhenLedgerEmpty(t *testing.T) {
	svc, kernel, _ := newFixture(t)
	ctx := context.Background()
	kernel.st = clashkernel.Status{Running: true, Port: 18347, ControllerURL: "http://127.0.0.1:19090"}
	ctl := &stubTestController{
		proxies: map[string]map[string]any{
			"GLOBAL": {
				"type": "Selector",
				"now":  "DIRECT",
				"all":  []any{"DIRECT", "REJECT", "HlProbeLane-1", "NodeAlpha", "NodeBeta"},
			},
		},
	}
	svc.ControllerFactory = func(string, string) clashTestController { return ctl }
	got, switched := svc.EnsureSelectorRouted(ctx)
	if !switched || got != "NodeAlpha" {
		t.Fatalf("empty ledger should fall back to first real node NodeAlpha, got switched=%v target=%q", switched, got)
	}
}

func TestEnsureClashRunningSkipsWhenNetworkTakenOver(t *testing.T) {
	restore := netenv.ResetTakeoverForTest(func(context.Context, string, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("198.18.0.10")}, nil
	})
	defer restore()

	svc, kernel, _ := newFixture(t)
	writeExe(t, svc.DataDir)
	seedSubscription(t, svc, 1, "https://sub.example.com/a", "甲", "", false)
	seedSnapshot(t, svc, 1, "https://sub.example.com/a", []byte(subYAML), "甲", "")

	var logs []string
	svc.Logf = func(format string, args ...any) { logs = append(logs, fmt.Sprintf(format, args...)) }
	svc.EnsureClashRunning(context.Background(), true)
	if kernel.st.Running || len(kernel.startOpts) != 0 || len(kernel.ensureOpts) != 0 {
		t.Fatalf("should not start clash kernel while TUN active: running=%v starts=%d ensures=%d", kernel.st.Running, len(kernel.startOpts), len(kernel.ensureOpts))
	}
	if !strings.Contains(strings.Join(logs, "\n"), "TUN") {
		t.Fatalf("expected TUN skip log, got %v", logs)
	}
}
