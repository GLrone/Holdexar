package notifications

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"holdexar/server-go/internal/store"
)

func TestInboxAggregateAndReadWatermark(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "inbox.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })

	schema := `
CREATE TABLE games (appid INTEGER PRIMARY KEY, name TEXT, name_cn TEXT, header_image TEXT);
CREATE TABLE price_events (id INTEGER PRIMARY KEY AUTOINCREMENT, cycle_id INTEGER, appid INTEGER, region_code TEXT, event_type TEXT, previous_json TEXT, current_json TEXT, occurred_at DATETIME);
CREATE TABLE alert_events (id INTEGER PRIMARY KEY AUTOINCREMENT, alert_id INTEGER, appid INTEGER, region TEXT, price INTEGER, price_cny INTEGER, triggered_at DATETIME, notified INTEGER, details_json TEXT);
CREATE TABLE fact_notices (id INTEGER PRIMARY KEY AUTOINCREMENT, source TEXT, kind TEXT, fact_key TEXT, data JSON, occurred_at DATETIME);
CREATE TABLE crawl_jobs (id INTEGER PRIMARY KEY AUTOINCREMENT, kind TEXT, status TEXT, error TEXT, started_at DATETIME, finished_at DATETIME);
CREATE TABLE app_settings (key TEXT PRIMARY KEY, value_json TEXT, updated_at DATETIME);
INSERT INTO games (appid, name, name_cn) VALUES (730, 'CS2', '反恐精英2');
INSERT INTO price_events (cycle_id, appid, region_code, event_type, previous_json, current_json, occurred_at) VALUES
  (1, 730, 'CN', 'NEW_HISTORICAL_LOW', '{"low": 9800}', '{"price": 4900}', '2026-11-26 10:00:00');
INSERT INTO fact_notices (source, kind, fact_key, data, occurred_at) VALUES
  ('epic_free', 'free_rotation', 'epic:1', '{"title":"Control","appid":870780}', '2026-11-26 11:00:00');
INSERT INTO crawl_jobs (kind, status, error, started_at, finished_at) VALUES
  ('pool', 'failed', 'timeout', '2026-11-26 12:00:00', '2026-11-26 12:05:00');
`
	if _, err := db.Exec(schema); err != nil {
		t.Fatal(err)
	}

	mux := http.NewServeMux()
	gate := store.NewWriteGate(db, filepath.Join(dir, "gate.lock"))
	Register(mux, db, Options{Gate: gate})

	rec := doGet(t, mux, "/api/v1/inbox")
	if rec.Code != 200 {
		t.Fatalf("inbox status=%d body=%s", rec.Code, rec.Body.String())
	}
	body := decodeBody(t, rec)
	items := arr(t, body, "items")
	if len(items) != 3 {
		t.Fatalf("应聚合 3 条收件箱消息，实际 %d: %s", len(items), rec.Body.String())
	}
	wantNum(t, body, "unreadCount", "3")

	recErr := doGet(t, mux, "/api/v1/inbox?category=system_error")
	errBody := decodeBody(t, recErr)
	errItems := arr(t, errBody, "items")
	if len(errItems) != 1 {
		t.Fatalf("system_error 应为 1 条: %v", errItems)
	}
	wantNum(t, errBody, "unreadCount", "1")

	recLow := doGet(t, mux, "/api/v1/inbox?category=new_low")
	lowBody := decodeBody(t, recLow)
	if len(arr(t, lowBody, "items")) != 1 {
		t.Fatalf("new_low 应为 1 条: %v", lowBody["items"])
	}
	wantNum(t, lowBody, "unreadCount", "1")

	postReq := httptest.NewRequest(http.MethodPost, "/api/v1/inbox/read", nil)
	postRec := httptest.NewRecorder()
	mux.ServeHTTP(postRec, postReq)
	if postRec.Code != 200 {
		t.Fatalf("inbox/read status=%d", postRec.Code)
	}

	recAfter := doGet(t, mux, "/api/v1/inbox")
	afterBody := decodeBody(t, recAfter)
	wantNum(t, afterBody, "unreadCount", "0")
	if got := arr(t, afterBody, "items"); len(got) != 0 {
		t.Fatalf("已读后收件箱应为空，实际 %d: %v", len(got), got)
	}
	if afterBody["hasMore"] != false {
		t.Fatalf("已读清空后 hasMore 应为 false，实际 %v", afterBody["hasMore"])
	}

	recGroupedAfter := doGet(t, mux, "/api/v1/inbox?grouped=1")
	groupedAfterBody := decodeBody(t, recGroupedAfter)
	wantNum(t, groupedAfterBody, "unreadCount", "0")
	if got := arr(t, groupedAfterBody, "groups"); len(got) != 0 {
		t.Fatalf("已读后分组收件箱应为空，实际 %d: %v", len(got), got)
	}

	// 已读后产生的新消息应重新记录，旧已读消息不得再次出现
	if _, err := db.Exec(`INSERT INTO price_events (cycle_id, appid, region_code, event_type, previous_json, current_json, occurred_at) VALUES (2, 730, 'CN', 'PRICE_DROP', '{"price":9800,"originalPrice":9800}', '{"price":5900,"originalPrice":9800}', '2099-01-01 00:00:01')`); err != nil {
		t.Fatal(err)
	}
	recNew := doGet(t, mux, "/api/v1/inbox?grouped=1")
	newBody := decodeBody(t, recNew)
	wantNum(t, newBody, "unreadCount", "1")
	newGroups := arr(t, newBody, "groups")
	if len(newGroups) != 1 {
		t.Fatalf("已读后新增 1 条应只有 1 组，实际 %d: %v", len(newGroups), newGroups)
	}
	g0 := newGroups[0].(map[string]any)
	gItems := g0["items"].([]any)
	if len(gItems) != 1 {
		t.Fatalf("已读后新增应只展示 1 条新消息，实际 %d: %v", len(gItems), gItems)
	}
	it0 := gItems[0].(map[string]any)
	if it0["beforePriceText"] != "¥98.00" || it0["afterPriceText"] != "¥59.00" || it0["headerImage"] == "" {
		t.Fatalf("新消息应带封面与调整后价格，实际 %v", it0)
	}
}

func TestInboxEnrichesCoversPricesAndPrefersCNSameCycle(t *testing.T) {
	mux, db := newInboxMux(t)
	if _, err := db.Exec(`INSERT INTO games (appid, name, name_cn, header_image, family_sharing, trading_cards, is_epic, is_hb, hl_flag, pp_flag, diff_fen, is_adult, is_visual_novel, removed_strikes, positive_reviews, review_count, view_count)
		VALUES (730, 'CS2', '反恐精英2', 'https://cdn.example/730.jpg', 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO bundles (bundle_id, name, must_purchase_as_set, item_kind, header_image, is_lowest, min_cny_fen, diff_fen, smart_score, app_ids, view_count)
		VALUES (3062, 'HAVOC Bundle', 0, 'bundle', 'https://cdn.example/bundle3062.jpg', 0, 924, 0, 0, '[730]', 0)`); err != nil {
		t.Fatal(err)
	}
	// 同轮多地区变价：应优先代表 CN 价格，同时保留地区计数
	insertPriceEvents(t, db, []priceEventRow{
		{730, "CN", "PRICE_DROP", `{"price":10000,"originalPrice":10000}`, `{"price":5000,"originalPrice":10000}`, "2026-12-21 10:00:00.100000"},
		{730, "RU", "PRICE_DROP", `{"price":39900,"originalPrice":39900}`, `{"price":19900,"originalPrice":39900}`, "2026-12-21 10:00:00.200000"},
	})
	// Epic 喜加一（封面在 items[0].image）与捆绑包（封面在 bundles 表、价格在 cnPriceText）
	if _, err := db.Exec(`INSERT INTO fact_notices (source, kind, fact_key, data, occurred_at) VALUES
		('epic_free', 'free_rotation', 'epic:gk', '{"title":"Graveyard Keeper","items":[{"name":"Graveyard Keeper","image":"https://cdn.epic/gk.png","url":"https://store.epicgames.com/p/gk"}]}', '2026-12-21 11:00:00'),
		('bundles', 'discount_pick', 'bundle:3062', '{"bundleId":3062,"title":"HAVOC Bundle -51%","regionCode":"IN","cnPriceText":"¥9.24","condition":"包内 3 项"}', '2026-12-21 12:00:00')`); err != nil {
		t.Fatal(err)
	}

	disc := arr(t, decodeBody(t, doGet(t, mux, "/api/v1/inbox?category=discount")), "items")
	if len(disc) != 1 {
		t.Fatalf("discount 应合并为 1 条: %v", disc)
	}
	d0 := disc[0].(map[string]any)
	if d0["region"] != "CN" || d0["beforePriceText"] != "¥100.00" || d0["afterPriceText"] != "¥50.00" || d0["headerImage"] != "https://cdn.example/730.jpg" {
		t.Fatalf("同轮多地区应优先展示 CN 价格与封面: %v", d0)
	}

	free := arr(t, decodeBody(t, doGet(t, mux, "/api/v1/inbox?category=free")), "items")
	if len(free) != 1 {
		t.Fatalf("free 应为 1 条: %v", free)
	}
	f0 := free[0].(map[string]any)
	if f0["headerImage"] != "https://cdn.epic/gk.png" || f0["afterPriceText"] != "免费" {
		t.Fatalf("Epic 喜加一应提取 items[0].image 并带免费标记: %v", f0)
	}

	watch := arr(t, decodeBody(t, doGet(t, mux, "/api/v1/inbox?category=watch_update")), "items")
	if len(watch) != 1 {
		t.Fatalf("watch_update 应为 1 条: %v", watch)
	}
	w0 := watch[0].(map[string]any)
	if w0["headerImage"] != "https://cdn.example/bundle3062.jpg" || w0["afterPriceText"] != "¥9.24" || w0["region"] != "IN" || w0["detail"] != "包内 3 项" {
		t.Fatalf("捆绑包通知应带封面、价格、地区与条件: %v", w0)
	}
}

func TestInboxDropOnlyHoldsPermanentOriginalPriceCuts(t *testing.T) {
	sale := decodeJSONMap(`{"price":15900,"originalPrice":15900}`)
	discounted := decodeJSONMap(`{"price":7900,"originalPrice":15900}`)
	for _, tc := range []struct {
		event        string
		prev, cur    map[string]any
		wantCategory string
	}{
		{"PRICE_DROP", sale, discounted, "discount"},
		{"PERMANENT_PRICE_CHANGE", sale, decodeJSONMap(`{"price":7900,"originalPrice":12000}`), "drop"},
		{"PERMANENT_PRICE_CHANGE", decodeJSONMap(`{"originalPrice":10000}`), decodeJSONMap(`{"originalPrice":15000}`), "watch_update"},
		{"PERMANENT_PRICE_CHANGE", decodeJSONMap(`{"originalPrice":10000}`), decodeJSONMap(`{"originalPrice":null}`), "watch_update"},
		{"PERMANENT_PRICE_CHANGE", decodeJSONMap(`{}`), decodeJSONMap(`{"originalPrice":15000}`), "watch_update"},
		{"NEW_HISTORICAL_LOW", decodeJSONMap(`{"low":9800}`), discounted, "new_low"},
		{"HISTORICAL_LOW_MATCH", decodeJSONMap(`{"low":7900}`), discounted, "low_match"},
		{"FREE_PROMO", sale, decodeJSONMap(`{"price":0}`), "free"},
		{"PRICE_INCREASE", discounted, sale, "watch_update"},
		{"REGION_LOCKED", sale, sale, "watch_update"},
	} {
		if got := classifyPriceEvent(tc.event, tc.prev, tc.cur); got != tc.wantCategory {
			t.Errorf("%s = %s, want %s", tc.event, got, tc.wantCategory)
		}
	}
}

func TestInboxGroupsKeepEachCategoryWindow(t *testing.T) {
	path := filepath.Join(t.TempDir(), "inbox.db")
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err := store.InitializeFreshDatabase(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	events := []struct {
		appid                                int
		region, event, prev, cur, occurredAt string
	}{
		{20, "CN", "PERMANENT_PRICE_CHANGE", `{"originalPrice":15000}`, `{"originalPrice":10000}`, "2026-12-20 08:00:00"},
		// 同一次变价附带的现价下降已随原价下调、新史低各归其类，不再进打折
		{20, "CN", "PRICE_DROP", `{"price":15000,"originalPrice":15000}`, `{"price":10000,"originalPrice":10000}`, "2026-12-20 08:00:00"},
		{30, "CN", "PERMANENT_PRICE_CHANGE", `{"originalPrice":10000}`, `{"originalPrice":15000}`, "2026-12-20 09:00:00"},
		{40, "CN", "NEW_HISTORICAL_LOW", `{"low":9800}`, `{"price":4900,"originalPrice":15900}`, "2026-12-20 10:00:00"},
		{40, "CN", "PRICE_DROP", `{"price":15900,"originalPrice":15900}`, `{"price":4900,"originalPrice":15900}`, "2026-12-20 10:00:00"},
		{50, "CN", "HISTORICAL_LOW_MATCH", `{"low":7900,"price":9900}`, `{"price":7900,"originalPrice":15900}`, "2026-12-20 10:30:00"},
		{50, "CN", "PRICE_DROP", `{"price":9900,"originalPrice":15900}`, `{"price":7900,"originalPrice":15900}`, "2026-12-20 10:30:00"},
		{10, "CN", "PRICE_DROP", `{"price":15900,"originalPrice":15900}`, `{"price":7900,"originalPrice":15900}`, "2026-12-20 11:00:00"},
		{10, "US", "PRICE_DROP", `{"price":1500,"originalPrice":1500}`, `{"price":750,"originalPrice":1500}`, "2026-12-20 11:30:00"},
	}
	for _, e := range events {
		if _, err := db.Exec("INSERT INTO price_events (cycle_id, appid, region_code, event_type, previous_json, current_json, occurred_at) VALUES (1, ?, ?, ?, ?, ?, ?)",
			e.appid, e.region, e.event, e.prev, e.cur, e.occurredAt); err != nil {
			t.Fatal(err)
		}
	}
	notices := []struct {
		source, kind, key, data, occurredAt string
	}{
		{"bundles", "bundle_seen", "b:1", `{"title":"Bundle"}`, "2026-12-20 11:40:00"},
		{"bundles", "bundle_seen", "b:2", `{"title":"Bundle 2"}`, "2026-12-20 11:50:00"},
		{"epic_free", "free_rotation", "epic:1", `{"title":"Control","url":"https://store.epicgames.com/zh-CN/p/control"}`, "2026-12-20 07:00:00"},
	}
	for _, n := range notices {
		if _, err := db.Exec("INSERT INTO fact_notices (source, kind, fact_key, data, occurred_at) VALUES (?, ?, ?, ?, ?)",
			n.source, n.kind, n.key, n.data, n.occurredAt); err != nil {
			t.Fatal(err)
		}
	}

	mux := http.NewServeMux()
	gate := store.NewWriteGate(db, path)
	Register(mux, db, Options{Gate: gate})

	type item struct {
		Title, Detail, EventType, ActionURL string
	}
	type group struct {
		Category    string
		Items       []item
		UnreadCount int
		HasMore     bool
	}
	var grouped struct {
		Groups      []group
		UnreadCount int
	}
	rec := doGet(t, mux, "/api/v1/inbox?grouped=1&limit=1")
	if rec.Code != 200 {
		t.Fatalf("grouped inbox status=%d body=%s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &grouped); err != nil {
		t.Fatal(err)
	}
	var order []string
	titles := map[string]item{}
	for _, g := range grouped.Groups {
		order = append(order, fmt.Sprintf("%s:%d", g.Category, len(g.Items)))
		// 关注动态还剩第二条捆绑包通知，其余各类已取尽
		if len(g.Items) != 1 || g.UnreadCount != 1 || g.HasMore != (g.Category == "watch_update") {
			t.Fatalf("%s 应各取最近 1 条、未读 1 条且仅关注动态还有更多，实际 %+v", g.Category, g)
		}
		titles[g.Category] = g.Items[0]
	}
	// 更新的折扣与捆绑包事件不得挤掉更早的原价永降与喜加一。
	if want := "new_low:1 low_match:1 drop:1 discount:1 free:1 watch_update:1"; strings.Join(order, " ") != want {
		t.Fatalf("分组 = %v, want %v", order, want)
	}
	if got := titles["drop"]; got.Title != "AppID 20" || got.EventType != "PERMANENT_PRICE_CHANGE" || got.Detail != "原价下调" {
		t.Errorf("降价组 = %+v", got)
	}
	if got := titles["discount"]; got.Title != "AppID 10" || got.Detail != "价格下降 · 2 个地区" {
		t.Errorf("打折组 = %+v", got)
	}
	if got := titles["free"]; got.Title != "Control" || got.ActionURL != "https://store.epicgames.com/zh-CN/p/control" {
		t.Errorf("喜加一组应带领取页 = %+v", got)
	}
	// 创新低与追平史低各成一类
	if got := titles["new_low"]; got.Title != "AppID 40" {
		t.Errorf("新史低组 = %+v", got)
	}
	if got := titles["low_match"]; got.Title != "AppID 50" {
		t.Errorf("史低组 = %+v", got)
	}
	if got := titles["watch_update"]; got.Title != "Bundle 2" {
		t.Errorf("关注动态组 = %+v", got)
	}
	if grouped.UnreadCount != 6 {
		t.Errorf("未读合计 = %d, want 6", grouped.UnreadCount)
	}

	// 同类多条未读在分组视图只算 1 类，不再按条累加
	var groupedFull struct {
		Groups      []group
		UnreadCount int
	}
	recFull := doGet(t, mux, "/api/v1/inbox?grouped=1&limit=40")
	if recFull.Code != 200 {
		t.Fatalf("grouped full inbox status=%d body=%s", recFull.Code, recFull.Body.String())
	}
	if err := json.Unmarshal(recFull.Body.Bytes(), &groupedFull); err != nil {
		t.Fatal(err)
	}
	if groupedFull.UnreadCount != 6 {
		t.Errorf("同类多条未读应每类算 1，实际 %d, want 6", groupedFull.UnreadCount)
	}

	recDrop := doGet(t, mux, "/api/v1/inbox?category=drop")
	dropBody := decodeBody(t, recDrop)
	dropItems := arr(t, dropBody, "items")
	if len(dropItems) != 1 || dropItems[0].(map[string]any)["title"] != "AppID 20" {
		t.Fatalf("降价分类应只有原价永降: %v", dropItems)
	}
	wantNum(t, dropBody, "unreadCount", "1")

	recSale := doGet(t, mux, "/api/v1/inbox?category=discount")
	saleBody := decodeBody(t, recSale)
	// 同一款游戏在两个地区的折扣下降合并为一条
	if got := arr(t, saleBody, "items"); len(got) != 1 || got[0].(map[string]any)["detail"] != "价格下降 · 2 个地区" {
		t.Fatalf("打折分类应合并为 1 条: %v", got)
	}

	recAll := doGet(t, mux, "/api/v1/inbox")
	allBody := decodeBody(t, recAll)
	if len(arr(t, allBody, "items")) != 8 {
		t.Fatalf("全部应聚合 8 条: %s", recAll.Body.String())
	}
	wantNum(t, allBody, "unreadCount", "8")
}

func TestInboxLegacyEpicNoticeLinksToItemURL(t *testing.T) {
	mux, db := newInboxMux(t)
	// 旧版写入的提醒没有顶层领取页，地址只在首个条目里
	if _, err := db.Exec("INSERT INTO fact_notices (source, kind, fact_key, data, occurred_at) VALUES (?, ?, ?, ?, ?)",
		"epic_free", "free_rotation", "epic_free:appid:0",
		`{"title":"Mark of the Deep","items":[{"url":"https://store.epicgames.com/en-US/p/mark-of-the-deep-f7dc08"}]}`,
		"2026-11-22 23:05:00"); err != nil {
		t.Fatal(err)
	}
	items := arr(t, decodeBody(t, doGet(t, mux, "/api/v1/inbox?category=free")), "items")
	if len(items) != 1 || items[0].(map[string]any)["actionUrl"] != "https://store.epicgames.com/en-US/p/mark-of-the-deep-f7dc08" {
		t.Fatalf("旧格式 Epic 提醒应从条目里取领取页: %v", items)
	}
}

func TestInboxClaimURLAcceptsOnlyEpicStoreHTTPS(t *testing.T) {
	for _, tc := range []struct{ raw, want string }{
		{"https://store.epicgames.com/en-US/p/1000xresist-fd0537", "https://store.epicgames.com/en-US/p/1000xresist-fd0537"},
		{"http://store.epicgames.com/p/a", ""},
		{"https://store.epicgames.com.evil.example/p/a", ""},
		{"https://store.epicgames.com:8443/p/a", ""},
		{"https://user@store.epicgames.com/p/a", ""},
		{"https://store.steampowered.com/app/1", ""},
		{"", ""},
		{"://bad", ""},
	} {
		if got := epicClaimURL(tc.raw); got != tc.want {
			t.Errorf("epicClaimURL(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
}

func TestInboxMergeRegionsKeepsNewestAndMarksRegions(t *testing.T) {
	ten, twenty := int64(10), int64(20)
	merged := mergeRegions([]inboxItem{
		{ID: "pe:1", Source: "price_monitor", AppID: &ten, EventType: "PRICE_DROP", Region: "CN", Detail: "价格下降", OccurredAt: "2026-12-20T11:00:00+08:00"},
		{ID: "pe:2", Source: "price_monitor", AppID: &ten, EventType: "PRICE_DROP", Region: "US", Detail: "价格下降", OccurredAt: "2026-12-20T11:30:00+08:00", Unread: true},
		{ID: "pe:3", Source: "price_monitor", AppID: &ten, EventType: "NEW_HISTORICAL_LOW", Region: "CN", Detail: "历史新低", OccurredAt: "2026-12-20T11:30:00+08:00"},
		{ID: "pe:4", Source: "price_monitor", AppID: &twenty, EventType: "PRICE_DROP", Region: "CN", Detail: "价格下降", OccurredAt: "2026-12-20T10:00:00+08:00"},
		{ID: "fn:5", Source: "bundles", AppID: &ten, EventType: "BUNDLE_SEEN", OccurredAt: "2026-12-20T12:00:00+08:00"},
		{ID: "fn:6", Source: "bundles", AppID: &ten, EventType: "BUNDLE_SEEN", OccurredAt: "2026-12-20T12:30:00+08:00"},
	})
	byID := map[string]inboxItem{}
	for _, item := range merged {
		byID[item.ID] = item
	}
	if len(merged) != 5 {
		t.Fatalf("合并后 = %d 条, want 5: %+v", len(merged), merged)
	}
	// 只合并同一游戏同一事件类型：保留最新一条、未读随合并保留、标注地区数
	if got := byID["pe:2"]; !got.Unread || got.Region != "US" || got.Detail != "价格下降 · 2 个地区" {
		t.Errorf("跨地区合并 = %+v", got)
	}
	if got := byID["pe:3"]; got.Detail != "历史新低" {
		t.Errorf("同类不同事件不得合并 = %+v", got)
	}
	if got := byID["pe:4"]; got.Detail != "价格下降" {
		t.Errorf("单地区不得加后缀 = %+v", got)
	}
	if _, ok := byID["fn:5"]; !ok {
		t.Errorf("内容事实不参与合并: %+v", merged)
	}
}

func TestInboxPriceCutsSurvivePriceIncreaseRuns(t *testing.T) {
	path := filepath.Join(t.TempDir(), "inbox.db")
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err := store.InitializeFreshDatabase(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	type change struct {
		appid                        int
		event, prev, cur, occurredAt string
	}
	changes := []change{
		{20, "PERMANENT_PRICE_CHANGE", `{"originalPrice":15000}`, `{"originalPrice":10000}`, "2026-12-20 08:00:00"},
	}
	// 连续 80 条原价上调比下调更新，不得把下调挤出降价分类
	for i := 0; i < 80; i++ {
		changes = append(changes, change{1000 + i, "PERMANENT_PRICE_CHANGE", `{"originalPrice":10000}`, `{"originalPrice":15000}`, "2026-12-20 09:00:00"})
	}
	for _, c := range changes {
		if _, err := db.Exec("INSERT INTO price_events (cycle_id, appid, region_code, event_type, previous_json, current_json, occurred_at) VALUES (1, ?, 'CN', ?, ?, ?, ?)",
			c.appid, c.event, c.prev, c.cur, c.occurredAt); err != nil {
			t.Fatal(err)
		}
	}

	mux := http.NewServeMux()
	Register(mux, db, Options{Gate: store.NewWriteGate(db, path)})

	rec := doGet(t, mux, "/api/v1/inbox?category=drop&limit=1")
	body := decodeBody(t, rec)
	items := arr(t, body, "items")
	if len(items) != 1 || items[0].(map[string]any)["title"] != "AppID 20" {
		t.Fatalf("降价分类应保留原价下调: %s", rec.Body.String())
	}
}

// newInboxMux 建真实 schema 的临时库并挂好收件箱接口。
func newInboxMux(t *testing.T) (*http.ServeMux, *sql.DB) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "inbox.db")
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err := store.InitializeFreshDatabase(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	Register(mux, db, Options{Gate: store.NewWriteGate(db, path)})
	return mux, db
}

type priceEventRow struct {
	appid                                int
	region, event, prev, cur, occurredAt string
}

func insertPriceEvents(t *testing.T, db *sql.DB, rows []priceEventRow) {
	t.Helper()
	for _, r := range rows {
		if _, err := db.Exec("INSERT INTO price_events (cycle_id, appid, region_code, event_type, previous_json, current_json, occurred_at) VALUES (1, ?, ?, ?, ?, ?, ?)",
			r.appid, r.region, r.event, r.prev, r.cur, r.occurredAt); err != nil {
			t.Fatal(err)
		}
	}
}

func TestInboxPriceRaisesSurvivePriceCutRuns(t *testing.T) {
	mux, db := newInboxMux(t)
	rows := []priceEventRow{{30, "CN", "PERMANENT_PRICE_CHANGE", `{"originalPrice":10000}`, `{"originalPrice":15000}`, "2026-12-20 08:00:00"}}
	// 连续 80 条原价下调比上调更新，不得把上调挤出关注动态
	for i := 0; i < 80; i++ {
		rows = append(rows, priceEventRow{2000 + i, "CN", "PERMANENT_PRICE_CHANGE", `{"originalPrice":15000}`, `{"originalPrice":10000}`, "2026-12-20 09:00:00"})
	}
	insertPriceEvents(t, db, rows)

	items := arr(t, decodeBody(t, doGet(t, mux, "/api/v1/inbox?category=watch_update&limit=1")), "items")
	if len(items) != 1 || items[0].(map[string]any)["title"] != "AppID 30" {
		t.Fatalf("关注动态应保留原价上调: %v", items)
	}
}

func TestInboxWidensFetchUntilGamesFit(t *testing.T) {
	mux, db := newInboxMux(t)
	full := `{"price":15900,"originalPrice":15900}`
	sale := `{"price":7900,"originalPrice":15900}`
	// 游戏甲在 65 个地区各有一条更新的折扣，首批取数被它占满，合并后仍要凑够 2 款游戏
	var rows []priceEventRow
	for i := 0; i < 65; i++ {
		rows = append(rows, priceEventRow{10, fmt.Sprintf("R%02d", i), "PRICE_DROP", full, sale, "2026-12-20 09:00:00"})
	}
	rows = append(rows,
		priceEventRow{20, "CN", "PRICE_DROP", full, sale, "2026-12-20 08:00:00"},
		priceEventRow{30, "CN", "PRICE_DROP", full, sale, "2026-12-20 07:00:00"},
	)
	insertPriceEvents(t, db, rows)

	body := decodeBody(t, doGet(t, mux, "/api/v1/inbox?category=discount&limit=2"))
	items := arr(t, body, "items")
	if len(items) != 2 || items[0].(map[string]any)["title"] != "AppID 10" || items[1].(map[string]any)["title"] != "AppID 20" {
		t.Fatalf("打折分类应凑够 2 款游戏: %v", items)
	}
	if items[0].(map[string]any)["detail"] != "价格下降 · 65 个地区" || body["hasMore"] != true {
		t.Fatalf("地区数或还有更多不符: %v %v", items[0], body["hasMore"])
	}
}
