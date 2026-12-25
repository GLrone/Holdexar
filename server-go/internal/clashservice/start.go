// 订阅启动候选链：仅下载失败且无缓存时淘汰候选。
package clashservice

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"

	"holdexar/server-go/internal/clashcfg"
	"holdexar/server-go/internal/clashkernel"
	"holdexar/server-go/internal/proxypool"
	"holdexar/server-go/internal/settings"
	"holdexar/server-go/internal/store"
)

const (
	portModeKey = "proxy.clash_port_mode"
	portKey     = "proxy.clash_port"
)

type ClashSubscription struct {
	ID               int64
	Kind             string
	URL              string
	Label            *string
	Deprecated       bool
	DeprecatedReason *string
}

func (sub *ClashSubscription) deprecatedReasonOr() string {
	if sub.DeprecatedReason != nil && *sub.DeprecatedReason != "" {
		return *sub.DeprecatedReason
	}
	return "不可用节点超过 95%"
}

func (s *Service) listClashSubscriptions(ctx context.Context) ([]ClashSubscription, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT id, kind, url, label, CAST(last_stats AS TEXT),
		COALESCE(deprecated,0), deprecated_reason FROM proxy_subscriptions WHERE kind='clash' ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ClashSubscription{}
	now := s.now()
	for rows.Next() {
		var sub ClashSubscription
		var storedURL string
		var stats sql.NullString
		var label sql.NullString
		var deprecated bool
		var reason sql.NullString
		if err := rows.Scan(&sub.ID, &sub.Kind, &storedURL, &label, &stats, &deprecated, &reason); err != nil {
			return nil, err
		}
		if label.Valid && label.String != "" {
			sub.Label = &label.String
		}
		sub.URL = proxypool.OpenURL(s.DataDir, storedURL)
		if block := proxypool.SubscriptionBlockReason(stats.String, now); block != "" || deprecated {
			sub.Deprecated = true
			if block != "" {
				sub.DeprecatedReason = &block
			} else if reason.Valid && reason.String != "" {
				sub.DeprecatedReason = &reason.String
			}
		}
		out = append(out, sub)
	}
	return out, rows.Err()
}

func findSub(subs []ClashSubscription, id int64) *ClashSubscription {
	for i := range subs {
		if subs[i].ID == id {
			return &subs[i]
		}
	}
	return nil
}

func (s *Service) writeKV(ctx context.Context, key string, value any) {
	err := s.Gate.WithWrite(ctx, store.PriorityInteractive, func(conn *sql.Conn) error {
		return settings.WriteValue(ctx, conn, key, value)
	})
	if err != nil {
		s.logf("设置写回失败（%s）：%v", key, err)
	}
}

func (s *Service) kernelPortConfig(ctx context.Context) (mode string, savedPort int, portOK bool, err error) {
	var modeRaw, portRaw sql.NullString
	err = s.DB.QueryRowContext(ctx, `SELECT
			(SELECT CAST(json_extract(value_json,'$') AS TEXT) FROM app_settings WHERE key=?),
			(SELECT CAST(json_extract(value_json,'$') AS TEXT) FROM app_settings WHERE key=?)`,
		portModeKey, portKey).Scan(&modeRaw, &portRaw)
	if err != nil {
		return "", 0, false, err
	}
	if modeRaw.Valid {
		mode = strings.TrimSpace(modeRaw.String)
	}
	if portRaw.Valid && portRaw.String != "" {
		if parsed, perr := strconv.Atoi(strings.TrimSpace(portRaw.String)); perr == nil {
			savedPort, portOK = parsed, true
		}
	}
	if mode != "auto" && mode != "fixed" {
		if portOK {
			mode = "fixed"
		} else {
			mode = "auto"
		}
		s.writeKV(ctx, portModeKey, mode)
	}
	if portOK && (savedPort < 1 || savedPort > 65535) {
		portOK, savedPort = false, 0
	}
	if mode == "fixed" && !portOK {
		mode = "auto"
		s.writeKV(ctx, portModeKey, mode)
	}
	return mode, savedPort, portOK, nil
}

func (s *Service) KernelPortOptions(ctx context.Context) (mixedPort int, allocate bool, err error) {
	mode, savedPort, portOK, err := s.kernelPortConfig(ctx)
	if err != nil {
		return 0, false, err
	}
	if mode == "fixed" && portOK {
		return savedPort, false, nil
	}
	status := s.Kernel.Status()
	if status.Running && status.Port > 0 {
		return status.Port, false, nil
	}
	return 0, true, nil
}

type AttemptRecord struct {
	ID    int64  `json:"id"`
	Label string `json:"label"`
	Error string `json:"error"`
}

type StartableClash struct {
	Subscription ClashSubscription
	ConfigPath   string
	RawPath      string
	Title        string
	Userinfo     string
	Nodes        int
	Cached       bool
	Attempts     []AttemptRecord
}

// ResolveStartableClash 选可用订阅：请求或最近选中优先，在线优于缓存兜底。
func (s *Service) ResolveStartableClash(ctx context.Context, requestedID *int64, snapshotOnly bool) (*StartableClash, error) {
	subs, err := s.listClashSubscriptions(ctx)
	if err != nil {
		return nil, err
	}
	usable := make([]ClashSubscription, 0, len(subs))
	for _, sub := range subs {
		if !sub.Deprecated {
			usable = append(usable, sub)
		}
	}
	if len(usable) == 0 {
		return nil, statusErr(400, "没有可用的 Clash 订阅（全部已废弃或尚未添加），请在订阅区手动删除或更换订阅")
	}
	if requestedID == nil {
		requestedID = s.SelectedSubID(ctx)
	}
	ordered := make([]ClashSubscription, 0, len(usable))
	if requestedID != nil {
		for _, sub := range usable {
			if sub.ID == *requestedID {
				ordered = append(ordered, sub)
			}
		}
		for i := len(usable) - 1; i >= 0; i-- {
			if usable[i].ID != *requestedID {
				ordered = append(ordered, usable[i])
			}
		}
	} else {
		for i := len(usable) - 1; i >= 0; i-- {
			ordered = append(ordered, usable[i])
		}
	}
	deferCached := requestedID == nil
	attempts := []AttemptRecord{}
	var cachedFallback *StartableClash
	for _, sub := range ordered {
		entry, ferr := s.prepareCandidate(ctx, sub, snapshotOnly)
		if ferr != nil {
			attempt := AttemptRecord{ID: sub.ID, Error: briefError(ferr)}
			if sub.Label != nil {
				attempt.Label = *sub.Label
			}
			attempts = append(attempts, attempt)
			s.logf("启动候选订阅 %d 不可用，换下一个候选 │ 原因=%s", sub.ID, ferr)
			continue
		}
		entry.Attempts = attempts
		if deferCached && entry.Cached {
			if cachedFallback == nil {
				cachedFallback = entry
				s.logf("启动候选订阅 %d 只能读到本地缓存，留作兜底并继续找能在线取到的候选 │ 名称=%s", sub.ID, deref(sub.Label))
			}
			continue
		}
		return entry, nil
	}
	if cachedFallback != nil {
		return cachedFallback, nil
	}
	detail := make([]string, 0, len(attempts))
	for _, a := range attempts {
		label := a.Label
		if label == "" {
			label = fmt.Sprintf("id=%d", a.ID)
		}
		detail = append(detail, fmt.Sprintf("%s：%s", label, a.Error))
	}
	return nil, statusErr(400, "所有可用订阅都取不到配置（%s），请更换订阅链接后重试", strings.Join(detail, "；"))
}

func (s *Service) prepareCandidate(ctx context.Context, sub ClashSubscription, snapshotOnly bool) (*StartableClash, error) {
	cachePath := SubscriptionConfigPath(s.DataDir, sub.ID)
	var fetch *SubscriptionFetch
	cached := false
	if snapshotOnly {
		restored, rerr := s.FetchSubscriptionToCache(ctx, sub.ID, sub.URL)
		if rerr != nil {
			raw, ferr := os.ReadFile(cachePath)
			nodes, nerr := countSubscriptionNodes(raw)
			if ferr != nil || nerr != nil {
				return nil, fmt.Errorf("没有可恢复的成功快照或有效订阅缓存")
			}
			restored = &SubscriptionFetch{Raw: raw, Title: subscriptionAutoNameFromURL(sub.URL), Nodes: nodes}
		}
		fetch, cached = restored, true
	} else {
		var err error
		fetch, cached, err = s.fetchToCache(ctx, sub)
		if err != nil {
			return nil, err
		}
	}
	runtimePath, err := MaterializeSubscriptionConfig(cachePath)
	if err != nil {
		return nil, err
	}
	return &StartableClash{
		Subscription: sub, ConfigPath: runtimePath, RawPath: cachePath,
		Title: fetch.Title, Userinfo: fetch.Userinfo, Nodes: fetch.Nodes, Cached: cached,
	}, nil
}

func (s *Service) fetchToCache(ctx context.Context, sub ClashSubscription) (*SubscriptionFetch, bool, error) {
	fetched, err := s.fetch(ctx, sub.ID, sub.URL)
	if err == nil && fetched != nil {
		if ferr := atomicWriteFile(SubscriptionConfigPath(s.DataDir, sub.ID), fetched.Raw); ferr != nil {
			return nil, false, ferr
		}
		if fetched.Title == "" {
			fetched.Title = subscriptionAutoNameFromURL(sub.URL)
		}
		return fetched, false, nil
	}
	restored, rerr := s.FetchSubscriptionToCache(ctx, sub.ID, sub.URL)
	if rerr != nil {
		if err != nil {
			return nil, false, err
		}
		return nil, false, rerr
	}
	return restored, true, nil
}

func (s *Service) fetch(ctx context.Context, subID int64, subURL string) (*SubscriptionFetch, error) {
	if s.FetchOnline != nil {
		return s.FetchOnline(ctx, subID, subURL)
	}
	return s.fetchOnlineDefault(ctx, subID, subURL)
}

func (s *Service) fetchOnlineDefault(ctx context.Context, subID int64, subURL string) (*SubscriptionFetch, error) {
	var stored string
	err := s.DB.QueryRowContext(ctx, `SELECT url FROM proxy_subscriptions WHERE id=?`, subID).Scan(&stored)
	if err != nil || proxypool.OpenURL(s.DataDir, stored) != subURL {
		return nil, statusErr(400, "订阅地址与缓存归属不一致")
	}
	syncer := proxypool.Syncer{DB: s.DB, Gate: s.Gate, DataDir: s.DataDir}
	if s.Channels != nil {
		syncer.Channels = s.Channels()
	}
	result, err := syncer.SyncOne(ctx, subID)
	if err != nil {
		return nil, err
	}
	if msg := result.Failures[subID]; msg != "" {
		return nil, fmt.Errorf("%s", msg)
	}
	snapshot := result.Snapshots[subID]
	if snapshot == nil {
		return nil, nil
	}
	return &SubscriptionFetch{
		Raw: snapshot.RawContent, Title: snapshot.ProfileTitle,
		Userinfo: snapshot.Userinfo, Nodes: snapshot.NodeCount,
	}, nil
}

func countSubscriptionNodes(raw []byte) (int, error) {
	format, err := proxypool.DetectFormat(raw)
	if err != nil {
		return 0, err
	}
	nodes, err := proxypool.ParseNodes(raw, format)
	if err != nil {
		return 0, err
	}
	return len(nodes), nil
}

// ensureSubKernelRunning 未运行走 Start(InjectLanes=true)，在跑走热重载；仅未运行时允许分配端口。
func (s *Service) ensureSubKernelRunning(ctx context.Context, exePath, configPath, subURL string, mixedPort int, allocate bool) (clashkernel.EnsureRunResult, error) {
	var (
		res clashkernel.EnsureRunResult
		err error
	)
	if !s.Kernel.Status().Running {
		status, startErr := s.Kernel.Start(exePath, configPath, clashkernel.StartOptions{
			SubscriptionURL: subURL, MixedPort: mixedPort, AllocateMixedPort: allocate,
			InjectLanes: true, BundledDir: s.BundledDir,
		})
		res, err = clashkernel.EnsureRunResult{Status: status, Started: startErr == nil}, startErr
	} else {
		res, err = s.Kernel.EnsureRunning(exePath, configPath, clashkernel.EnsureRunningOptions{
			SubscriptionURL: subURL, MixedPort: mixedPort, AllocateMixedPort: allocate, InjectLanes: true,
		})
	}
	if err == nil {
		s.EnsureSelectorRouted(ctx)
	}
	return res, err
}

var builtinProxyNames = map[string]bool{
	"": true, "DIRECT": true, "REJECT": true, "REJECT-DROP": true,
	"COMPATIBLE": true, "PASS": true, "GLOBAL": true,
}

func isSelectableRealNode(name string) bool {
	if builtinProxyNames[strings.ToUpper(strings.TrimSpace(name))] {
		return false
	}
	return !strings.HasPrefix(name, clashcfg.ProbeLaneGroupPrefix)
}

// EnsureSelectorRouted 确保主代理全局路由不在 DIRECT/失效节点上，优先切至账本中最快健康节点。
func (s *Service) EnsureSelectorRouted(ctx context.Context) (string, bool) {
	if s.Kernel == nil {
		return "", false
	}
	status := s.Kernel.Status()
	if !status.Running || status.ControllerURL == "" {
		return "", false
	}
	secret := controllerSecretOf(s.readKernelConfig(status.ConfigPath))
	ctl := s.clashTestCtl(status.ControllerURL, secret)
	allProxies, err := ctl.AllProxies()
	if err != nil {
		return "", false
	}
	selector := pickRouteSelector(allProxies)
	info, ok := allProxiesInfo(allProxies, selector)
	if !ok {
		return "", false
	}
	rawAll, _ := info["all"].([]any)
	candidates := make([]string, 0, len(rawAll))
	candSet := make(map[string]bool, len(rawAll))
	for _, item := range rawAll {
		name := anyStr(item)
		if isSelectableRealNode(name) && !candSet[name] {
			candidates = append(candidates, name)
			candSet[name] = true
		}
	}
	if len(candidates) == 0 {
		return "", false
	}
	current := anyStr(info["now"])
	if isSelectableRealNode(current) && candSet[current] {
		if s.DB == nil || s.isNodeRoutableInLedger(ctx, current) {
			return current, false
		}
	}
	target := s.pickBestRoutableNode(ctx, candidates, candSet)
	if target == "" {
		return "", false
	}
	if err := ctl.PutProxy(selector, target); err != nil {
		s.logf("主代理自动选路失败（%s -> %s）：%v", selector, target, err)
		return "", false
	}
	s.logf("主代理路由已自动切换至节点 %s │ 路由组=%s 原路由=%s", target, selector, current)
	return target, true
}

func (s *Service) isNodeRoutableInLedger(ctx context.Context, name string) bool {
	var state string
	var cooldown sql.NullString
	err := s.DB.QueryRowContext(ctx,
		`SELECT state, CAST(cooldown_until AS TEXT) FROM proxy_nodes WHERE original_name=? ORDER BY COALESCE(last_l2_at, last_l0_at, '') DESC LIMIT 1`,
		name).Scan(&state, &cooldown)
	if err != nil {
		return true
	}
	if state == proxypool.NodeDead || state == proxypool.NodeRetired {
		return false
	}
	if cooldown.Valid && cooldown.String != "" {
		if until, ok := parsePyTime(cooldown.String); ok && until.After(s.now()) {
			return false
		}
	}
	return true
}

func (s *Service) pickBestRoutableNode(ctx context.Context, candidates []string, candSet map[string]bool) string {
	if s.DB != nil {
		now := s.now()
		rows, err := s.DB.QueryContext(ctx,
			`SELECT original_name, state, CAST(cooldown_until AS TEXT)
			 FROM proxy_nodes
			 WHERE original_name IS NOT NULL AND original_name != ''
			   AND state IN (?, ?)
			 ORDER BY CASE WHEN state = ? THEN 0 ELSE 1 END,
			          COALESCE(l0_delay_ms, 999999) ASC, id ASC`,
			proxypool.NodeActive, proxypool.NodeStale, proxypool.NodeActive)
		if err == nil {
			defer rows.Close()
			for rows.Next() {
				var name, state string
				var cooldown sql.NullString
				if err := rows.Scan(&name, &state, &cooldown); err != nil {
					break
				}
				if !candSet[name] {
					continue
				}
				if cooldown.Valid && cooldown.String != "" {
					if until, ok := parsePyTime(cooldown.String); ok && until.After(now) {
						continue
					}
				}
				return name
			}
		}
	}
	return candidates[0]
}

type StartSubRef struct {
	ID    int64   `json:"id"`
	Label *string `json:"label"`
}

type AttemptRef struct {
	ID    int64   `json:"id"`
	Label *string `json:"label"`
}

type StartResult struct {
	BaseStatus
	Started      bool        `json:"started"`
	Reloaded     bool        `json:"reloaded"`
	Nodes        *int        `json:"nodes"`
	UsedCache    bool        `json:"usedCache"`
	Subscription StartSubRef `json:"subscription"`
	FallbackFrom *AttemptRef `json:"fallbackFrom"`
}

func (s *Service) StartClash(ctx context.Context, requestedID *int64) (*StartResult, error) {
	detect := s.DetectKernel()
	if !detect.Found {
		return nil, statusErr(400, "未找到内核，请先安装")
	}
	subs, err := s.listClashSubscriptions(ctx)
	if err != nil {
		return nil, err
	}
	if len(subs) == 0 {
		return nil, statusErr(400, "尚未保存 Clash 订阅链接，请先添加")
	}
	if requestedID != nil {
		sub := findSub(subs, *requestedID)
		if sub == nil {
			return nil, statusErr(404, "指定的订阅不存在")
		}
		if sub.Deprecated {
			return nil, statusErr(400, "该订阅已废弃（%s），后端不再使用；如需恢复请先检测节点确认恢复达标，或手动删除该订阅", sub.deprecatedReasonOr())
		}
	}
	picked, err := s.ResolveStartableClash(ctx, requestedID, false)
	if err != nil {
		return nil, err
	}
	mixedPort, allocate, err := s.KernelPortOptions(ctx)
	if err != nil {
		return nil, err
	}
	result, err := s.ensureSubKernelRunning(ctx, detectPath(detect), picked.ConfigPath, picked.Subscription.URL, mixedPort, allocate)
	if err != nil {
		return nil, statusErr(502, "内核启动失败: %v", err)
	}
	subID := picked.Subscription.ID
	if _, err := s.ApplySubscriptionNameChain(ctx, subID, picked.Title); err != nil {
		return nil, err
	}
	if picked.Userinfo != "" {
		if err := s.MarkImported(ctx, subID, picked.Userinfo, &picked.Nodes, picked.Cached); err != nil {
			return nil, err
		}
	}
	if err := s.RememberSelectedSub(ctx, subID); err != nil {
		return nil, err
	}
	s.recordEvent(ctx, "clash", "subscription", fmt.Sprintf("clash:%d", result.Status.Port))
	if s.FirstCheck != nil {
		s.FirstCheck(subID, true)
	}
	out := &StartResult{
		BaseStatus:   baseStatus(result.Status),
		Started:      result.Started,
		Reloaded:     result.Reloaded,
		Nodes:        &picked.Nodes,
		UsedCache:    picked.Cached,
		Subscription: StartSubRef{ID: subID, Label: picked.Subscription.Label},
	}
	if len(picked.Attempts) > 0 {
		first := picked.Attempts[0]
		ref := &AttemptRef{ID: first.ID}
		if first.Label != "" {
			ref.Label = &first.Label
		}
		out.FallbackFrom = ref
	}
	return out, nil
}

type SwitchResult struct {
	BaseStatus
	Switched bool `json:"switched"`
	Started  bool `json:"started"`
	Reloaded bool `json:"reloaded"`
}

// SwitchClash 切换订阅并持 TestLock 热重载，防止打断检测污染账本。
func (s *Service) SwitchClash(ctx context.Context, subscriptionID int64) (*SwitchResult, error) {
	status := s.Kernel.Status()
	if !status.Running {
		return nil, statusErr(400, "Clash 未运行：点「启动」拉起内核，启动时将使用选中的订阅")
	}
	subs, err := s.listClashSubscriptions(ctx)
	if err != nil {
		return nil, err
	}
	sub := findSub(subs, subscriptionID)
	if sub == nil {
		return nil, statusErr(404, "指定的订阅不存在")
	}
	if sub.Deprecated {
		return nil, statusErr(400, "该订阅已废弃（%s），后端不再使用", sub.deprecatedReasonOr())
	}
	if s.Kernel.RunningSubscriptionIs(sub.URL) {
		return &SwitchResult{BaseStatus: baseStatus(status)}, nil
	}
	detect := s.DetectKernel()
	if !detect.Found {
		return nil, statusErr(400, "未找到内核，请先安装")
	}
	cachePath := SubscriptionConfigPath(s.DataDir, sub.ID)
	if !fileExists(cachePath) {
		if _, _, err := s.fetchToCache(ctx, *sub); err != nil {
			return nil, err
		}
	}
	runtimePath, err := MaterializeSubscriptionConfig(cachePath)
	if err != nil {
		return nil, err
	}
	s.TestLock.Lock()
	defer s.TestLock.Unlock()
	mixedPort, allocate, err := s.KernelPortOptions(ctx)
	if err != nil {
		return nil, err
	}
	result, err := s.ensureSubKernelRunning(ctx, detectPath(detect), runtimePath, sub.URL, mixedPort, allocate)
	if err != nil {
		var rejected *clashkernel.ReloadRejectedError
		if errors.As(err, &rejected) {
			return nil, statusErr(400, "%s", err.Error())
		}
		return nil, statusErr(502, "切换失败: %v", err)
	}
	if s.FirstCheck != nil {
		s.FirstCheck(sub.ID, true)
	}
	if err := s.RememberSelectedSub(ctx, sub.ID); err != nil {
		return nil, err
	}
	return &SwitchResult{
		BaseStatus: baseStatus(result.Status), Switched: true,
		Started: result.Started, Reloaded: result.Reloaded,
	}, nil
}

func (s *Service) SelectClash(ctx context.Context, subscriptionID int64) (int64, error) {
	subs, err := s.listClashSubscriptions(ctx)
	if err != nil {
		return 0, err
	}
	if findSub(subs, subscriptionID) == nil {
		return 0, statusErr(404, "指定的订阅不存在")
	}
	if err := s.RememberSelectedSub(ctx, subscriptionID); err != nil {
		return 0, err
	}
	return subscriptionID, nil
}

func (s *Service) StopClash() BaseStatus {
	return baseStatus(s.Kernel.Stop())
}

// RestartForPort 在内核运行期间按指定固定端口重启，不触碰数据库写闸。
func (s *Service) RestartForPort(ctx context.Context, port int) error {
	if port < 1 || port > 65535 {
		return statusErr(400, "固定端口必须在 1 到 65535 之间")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	s.TestLock.Lock()
	defer s.TestLock.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.Kernel == nil {
		return nil
	}
	status := s.Kernel.Status()
	if !status.Running {
		return nil
	}
	detect := s.DetectKernel()
	if !detect.Found {
		return statusErr(400, "未找到内核，请先安装")
	}
	configPath, err := s.activePortRestartConfig(ctx, status)
	if err != nil {
		return err
	}
	exePath := detectPath(detect)
	_, err = s.Kernel.EnsureRunning(exePath, configPath, clashkernel.EnsureRunningOptions{
		SubscriptionURL:   status.SubscriptionURL,
		MixedPort:         port,
		AllocateMixedPort: false,
		ForceRestart:      true,
		InjectLanes:       true,
	})
	if err != nil {
		if !s.Kernel.Status().Running && status.Port > 0 && status.Port != port {
			_, _ = s.Kernel.EnsureRunning(exePath, configPath, clashkernel.EnsureRunningOptions{
				SubscriptionURL:   status.SubscriptionURL,
				MixedPort:         status.Port,
				AllocateMixedPort: false,
				ForceRestart:      true,
				InjectLanes:       true,
			})
		}
		var rejected *clashkernel.ReloadRejectedError
		if errors.As(err, &rejected) {
			return statusErr(400, "%s", err.Error())
		}
		return statusErr(502, "内核重启失败: %v", err)
	}
	s.EnsureSelectorRouted(ctx)
	return nil
}

func (s *Service) activePortRestartConfig(ctx context.Context, status clashkernel.Status) (string, error) {
	if status.ConfigPath != "" {
		if !fileExists(status.ConfigPath) && strings.HasSuffix(status.ConfigPath, runtimeSuffix) {
			rawPath := strings.TrimSuffix(status.ConfigPath, runtimeSuffix) + ".yaml"
			if fileExists(rawPath) {
				return MaterializeSubscriptionConfig(rawPath)
			}
		}
		return status.ConfigPath, nil
	}
	var subID *int64
	if s.DB != nil && status.SubscriptionURL != "" {
		if subs, err := s.listClashSubscriptions(ctx); err == nil {
			for _, sub := range subs {
				if sub.URL == status.SubscriptionURL {
					id := sub.ID
					subID = &id
					break
				}
			}
		}
	}
	if subID == nil && s.DB != nil {
		subID = s.SelectedSubID(ctx)
	}
	if subID != nil {
		cachePath := SubscriptionConfigPath(s.DataDir, *subID)
		if fileExists(cachePath) {
			return MaterializeSubscriptionConfig(cachePath)
		}
	}
	return "", statusErr(400, "内核运行配置不可确认，请重新启动订阅")
}

func detectPath(detect KernelInfo) string {
	if detect.Path != nil {
		return *detect.Path
	}
	return ""
}
