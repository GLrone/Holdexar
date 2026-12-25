package bundles

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"holdexar/server-go/internal/derived"
	"holdexar/server-go/internal/store"
	"holdexar/server-go/internal/storebrowse"
)

var AppdetailsURL = "https://store.steampowered.com/api/appdetails"

const (
	precheckPerRun   = 30
	precheckInterval = 300 * time.Millisecond
	detailsTimeout   = 15 * time.Second
	enqueueCrawlKind = "bundle_apps"
)

// EnqueueNewBundleApps 预检未知 AppID 并经 Discovery 触发小批量爬取（nil 时跳过爬取）。
func (s *Service) EnqueueNewBundleApps(ctx context.Context) (int, int, error) {
	rows, err := s.DB.QueryContext(ctx, "SELECT app_ids FROM bundles WHERE updated_at IS NOT NULL")
	if err != nil {
		return 0, 0, err
	}
	all := map[int64]bool{}
	for rows.Next() {
		var raw sql.NullString
		if err := rows.Scan(&raw); err != nil {
			rows.Close()
			return 0, 0, err
		}
		for _, appid := range ParseAppIDs(raw) {
			all[appid] = true
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, 0, err
	}
	typedRows, err := s.DB.QueryContext(ctx, "SELECT appid FROM games WHERE type IS NOT NULL")
	if err != nil {
		return 0, 0, err
	}
	for typedRows.Next() {
		var appid int64
		if err := typedRows.Scan(&appid); err != nil {
			typedRows.Close()
			return 0, 0, err
		}
		delete(all, appid)
	}
	typedRows.Close()
	if err := typedRows.Err(); err != nil {
		return 0, 0, err
	}
	if len(all) == 0 {
		return 0, 0, nil
	}
	candidates := make([]int64, 0, len(all))
	for appid := range all {
		candidates = append(candidates, appid)
	}
	slices.Sort(candidates)
	if len(candidates) > precheckPerRun {
		s.Logf("候选 AppID 超过本轮预检上限，只处理前一批，余量顺延下轮 │ 候选数=%d，本轮上限=%d",
			len(candidates), precheckPerRun)
		candidates = candidates[:precheckPerRun]
	}

	crawlPairs := []int64{}
	skipped := 0
	probeFailed := 0
	for _, appid := range candidates {
		appType, name, err := s.fetchAppType(ctx, appid)
		if err != nil {
			probeFailed++
			continue
		}
		if appType == "game" || appType == "dlc" {
			crawlPairs = append(crawlPairs, appid)
			label := name
			if len([]rune(label)) > 30 {
				label = string([]rune(label)[:30])
			}
			s.Logf("捆绑包内游戏进入 App 爬取队列 │ AppID=%d，名称=%s，类型=%s", appid, label, appType)
		} else if appType != "" {
			skipped++
			label := name
			if len([]rune(label)) > 30 {
				label = string([]rune(label)[:30])
			}
			s.Logf("捆绑包内非游戏项跳过 │ AppID=%d，名称=%s，类型=%s", appid, label, appType)
		} else {
			probeFailed++
		}
		if err := sleepPrecheck(ctx); err != nil {
			return len(crawlPairs), skipped, nil
		}
	}
	if probeFailed > 0 {
		s.Logf("部分 AppID 类型预检失败（限速/无可用代理/下架），未打标，下轮刷新重试 │ 失败数=%d，候选数=%d",
			probeFailed, len(candidates))
	}
	if len(crawlPairs) > 0 && s.Discovery != nil {
		if _, err := s.Discovery(ctx, enqueueCrawlKind, crawlPairs); err != nil {
			s.Logf("新 AppID 爬取任务未执行 │ 原因=%v", err)
		} else {
			s.Logf("新 AppID 爬取完成 │ 总数=%d", len(crawlPairs))
		}
	}
	return len(crawlPairs), skipped, nil
}

// RefreshWithEnqueue 刷新关注捆绑包并补充已发现的捆绑包桩，再触发新 AppID 入队。
func (s *Service) RefreshWithEnqueue(ctx context.Context) (map[string]any, error) {
	followed, err := s.RefreshFollowed(ctx)
	if err != nil {
		return nil, err
	}
	supp, suppErr := s.SupplementDiscovered(ctx, defaultStubSupplementLimit)
	if suppErr != nil {
		s.Logf("捆绑包发现队列补充失败，不影响已关注刷新结果 │ 原因=%v", suppErr)
	}
	combined := followed
	if suppErr == nil && supp.Total > 0 {
		combined.OK = followed.OK && supp.OK
		combined.Updated += supp.Updated
		combined.Total += supp.Total
		combined.RegionPrices += supp.RegionPrices
		combined.Failed = append(append([]int64{}, followed.Failed...), supp.Failed...)
		if combined.DroppedSingletons == nil && supp.DroppedSingletons != nil {
			v := *supp.DroppedSingletons
			combined.DroppedSingletons = &v
		} else if combined.DroppedSingletons != nil && supp.DroppedSingletons != nil {
			v := *combined.DroppedSingletons + *supp.DroppedSingletons
			combined.DroppedSingletons = &v
		}
	}
	out := refreshResultMap(combined)
	if suppErr != nil {
		out["ok"] = false
		out["supplementError"] = suppErr.Error()
	} else if supp.Total > 0 {
		out["discovered"] = refreshResultMap(supp)
	}
	if combined.Total > 0 || s.hasPendingBundleApps(ctx) {
		enqueued, skipped, err := s.EnqueueNewBundleApps(ctx)
		if err == nil {
			out["appsEnqueued"] = enqueued
			out["appsSkippedNonGame"] = skipped
		}
	}
	if suppErr != nil {
		return out, suppErr
	}
	if !supp.OK && supp.Total > 0 && supp.Updated == 0 && followed.Total == 0 {
		return out, fmt.Errorf("捆绑包来源本轮全部失败（待补 %d 个）", supp.Total)
	}
	return out, nil
}

func (s *Service) hasPendingBundleApps(ctx context.Context) bool {
	var has bool
	err := s.DB.QueryRowContext(ctx, `
		SELECT EXISTS(
			SELECT 1 FROM bundles b, json_each(CASE WHEN json_valid(b.app_ids) AND json_type(b.app_ids)='array' THEN b.app_ids ELSE '[]' END) j
			WHERE b.updated_at IS NOT NULL
			  AND NOT EXISTS (SELECT 1 FROM games g WHERE g.appid = CAST(j.value AS INTEGER) AND g.type IS NOT NULL)
		)`).Scan(&has)
	return err == nil && has
}

func refreshResultMap(res RefreshResult) map[string]any {
	failed := res.Failed
	if failed == nil {
		failed = []int64{}
	}
	out := map[string]any{"ok": res.OK, "updated": res.Updated, "total": res.Total,
		"regionPrices": res.RegionPrices, "failed": failed}
	if res.DroppedSingletons != nil {
		out["droppedSingletons"] = *res.DroppedSingletons
	}
	return out
}

func (s *Service) detailsInCooldown() bool {
	s.detailsMu.Lock()
	until := s.detailsCooldownUntil
	s.detailsMu.Unlock()
	return !until.IsZero() && s.now().Before(until)
}

func (s *Service) markDetailsCooldown() {
	s.detailsMu.Lock()
	s.detailsCooldownUntil = s.now().Add(2 * time.Minute)
	s.detailsMu.Unlock()
}

// fetchAppType 优先轻量 appdetails 预检，直连受阻或失败时回退至 StoreBrowse 批量接口判定类型与名称。
func (s *Service) fetchAppType(ctx context.Context, appid int64) (string, string, error) {
	status := 0
	if !s.detailsInCooldown() {
		url := fmt.Sprintf("%s?appids=%d&cc=us&filters=basic", AppdetailsURL, appid)
		var body []byte
		var err error
		status, body, err = s.httpClientFor(ctx, s.detailsClient, detailsTimeout).GetJSON(ctx, url, "")
		if err == nil && status == 200 {
			var data map[string]any
			if json.Unmarshal(body, &data) != nil {
				return "", "", fmt.Errorf("响应解析失败")
			}
			entry, _ := data[strconv.FormatInt(appid, 10)].(map[string]any)
			if entry == nil || entry["success"] != true {
				return "", "", fmt.Errorf("预检未成功（下架或限速）")
			}
			info, _ := entry["data"].(map[string]any)
			if info == nil {
				return "", "", fmt.Errorf("响应缺 data 节")
			}
			appType, _ := info["type"].(string)
			name, _ := info["name"].(string)
			return lowerASCII(appType), name, nil
		}
		if ctx.Err() == nil {
			s.markDetailsCooldown()
		}
	}
	base := browseEndpoint
	if base == "" {
		base = storebrowse.BrowseURL
	}
	batch, err := storebrowse.FetchAt(ctx, s.httpClientFor(ctx, s.client, detailsTimeout), base, []int64{appid}, "us", "english", false, "")
	if err != nil {
		return "", "", fmt.Errorf("HTTP 状态 %d（备用通道：%v）", status, err)
	}
	item := batch.Items[appid]
	if !isRealItem(item) {
		return "", "", fmt.Errorf("预检未成功（备用通道无有效条目）")
	}
	return strings.ToLower(storebrowse.GameType(item)), pyStr(item["name"]), nil
}

// ensureGameExists 写入 games 占位行并在同事务重算派生列（须在插入前采目录快照）。
func (s *Service) ensureGameExists(ctx context.Context, appid int64, name string) error {
	overrides, order := s.seriesOverrides()
	return s.Gate.WithWrite(ctx, store.PriorityBackground, func(conn *sql.Conn) error {
		before, err := derived.CatalogInputs(ctx, conn, []int64{appid})
		if err != nil {
			return err
		}
		now := s.now().Format(timeLayout)
		if _, err := conn.ExecContext(ctx,
			`INSERT INTO games(appid,name,family_sharing,trading_cards,is_epic,is_hb,hl_flag,pp_flag,diff_fen,is_adult,is_visual_novel,removed_strikes,positive_reviews,review_count,view_count,created_at,updated_at)
			 VALUES(?,?,0,0,0,0,0,0,0,0,0,0,0,0,0,?,?) ON CONFLICT(appid) DO NOTHING`,
			appid, name, now, now); err != nil {
			return err
		}
		_, err = derived.UpdatePriceDerived(ctx, conn, []int64{appid}, derived.Options{
			Now: s.now(), CatalogBefore: before, Overrides: overrides, OverrideOrder: order,
		})
		return err
	})
}

func (s *Service) seriesOverrides() (map[string][]int64, []string) {
	if s.LoadOverrides != nil {
		return s.LoadOverrides()
	}
	if s.DataDir != "" {
		return derived.LoadSeriesOverrides(s.DataDir)
	}
	return nil, nil
}

func sleepPrecheck(ctx context.Context) error {
	timer := time.NewTimer(precheckInterval)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func lowerASCII(s string) string {
	out := []rune(s)
	for i, r := range out {
		if r >= 'A' && r <= 'Z' {
			out[i] = r + 32
		}
	}
	return string(out)
}
