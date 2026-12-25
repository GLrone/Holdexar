package humblechoice

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"holdexar/server-go/internal/crawl"
	"holdexar/server-go/internal/notifications"
	"holdexar/server-go/internal/sched"
	"holdexar/server-go/internal/store"
	"holdexar/server-go/internal/storebrowse"
)

func humbleDB(t *testing.T) (*sql.DB, *store.WriteGate) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "holdexar.db")
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err := store.InitializeFreshDatabase(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	return db, store.NewWriteGate(db, path)
}

func TestMonthlyRetryPreservesTagsThenBackfillsAndNotifiesOnce(t *testing.T) {
	db, gate := humbleDB(t)
	ctx := t.Context()
	now := time.Date(2026, 11, 8, 10, 0, 0, 0, time.UTC)
	if _, err := db.Exec(`UPDATE crawl_regions SET enabled=(code='cn');
		INSERT INTO app_settings(key,value_json) VALUES('notifications.prefs','{"enabled":true}'),
		('smtp.host','"capture"'),('smtp.user','"sender@example.test"'),('smtp.password','"capture-only"'),
		('smtp.to_addr','"capture@example.test"')`); err != nil {
		t.Fatal(err)
	}
	var complete atomic.Bool
	var searches atomic.Int32
	products := []map[string]any{
		{"id": "firstgame_choice", "title": "First Game", "deliveryMethods": []string{"steam"},
			"endDate": "2027-06-01T00:00:00+00:00", "displayPrice": map[string]any{"currentPrice": map[string]any{"centAmount": 1999}}},
		{"id": "secondgame_choice", "title": "Second Game Playtest", "deliveryMethods": []string{"steam"},
			"endDate": "2027-06-01T00:00:00+00:00", "displayPrice": map[string]any{"currentPrice": map[string]any{"centAmount": 999}}},
		{"id": "thirdgame_choice", "title": "Third Game", "deliveryMethods": []string{"blizzard"},
			"endDate": "2027-06-01T00:00:00+00:00", "thumbnail": "https://img.test/third.jpg",
			"displayPrice": map[string]any{"currentPrice": map[string]any{"centAmount": 5999}}},
		{"id": "coupon_choice", "title": "IGN Plus Subscription", "deliveryMethods": []string{"external_key"},
			"endDate": "2027-01-01T00:00:00+00:00", "displayPrice": map[string]any{"currentPrice": map[string]any{"centAmount": 100}}},
	}
	raw, err := json.Marshal(products)
	if err != nil {
		t.Fatal(err)
	}
	flight := `14:["$","meta","1",{"name":"description","content":"Get November 2026 Humble Choice and more when you subscribe for just $11.99 per month!"}],68:["$","$L6f","68",{"blockName":"Choice Carousel","subscriptionProducts":` + string(raw) + `}]`
	pushed, err := json.Marshal(flight)
	if err != nil {
		t.Fatal(err)
	}
	membership := "<script>self.__next_f.push([1," + string(pushed) + "])</script>"
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/membership" {
			_, _ = io.WriteString(w, membership+membership)
			return
		}
		searches.Add(1)
		switch r.URL.Query().Get("term") {
		case "First Game":
			_, _ = io.WriteString(w, `{"items":[{"name":"First Game Deluxe Edition","id":40},{"name":"First Game","id":"220"}]}`)
		case "Second Game Playtest":
			if complete.Load() {
				_, _ = io.WriteString(w, `{"items":[{"name":"Second Game","id":221}]}`)
				return
			}
			fallthrough
		default:
			_, _ = io.WriteString(w, `{"items":[]}`)
		}
	}))
	defer upstream.Close()
	price := crawl.New(db, gate, nil, crawl.Options{Now: func() time.Time { return now }, Fetch: func(_ context.Context, ids []int64, _, _ string, _ bool) (map[int64]storebrowse.Item, error) {
		items := make(map[int64]storebrowse.Item, len(ids))
		for _, id := range ids {
			name := fmt.Sprintf("Game %d", id)
			items[id] = storebrowse.Item{"appid": id, "success": 1, "visible": true, "type": 0, "name": name,
				"purchase_options": []any{map[string]any{"packageid": "39", "purchase_option_name": name,
					"final_price_in_cents": "999", "original_price_in_cents": "1999"}}}
		}
		return items, nil
	}})
	s := New(db, gate, Options{Client: upstream.Client(), MembershipURL: upstream.URL + "/membership", SearchURL: upstream.URL + "/search",
		Now: func() time.Time { return now }, Crawl: price.RunHumbleBackfill})
	mux := http.NewServeMux()
	s.Register(mux)
	call := func(method, route string) map[string]any {
		t.Helper()
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(method, "/api/v1/metadata/hb/"+route, nil))
		var data map[string]any
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &data) != nil {
			t.Fatalf("HTTP %d: %s", w.Code, w.Body)
		}
		return data
	}
	first, err := s.Run(ctx, false)
	if err != nil || first["recorded"] != false || len(first["marked"].([]mark)) != 1 {
		t.Fatalf("incomplete month: %+v %v", first, err)
	}
	hbCount(t, db, `SELECT count(*) FROM app_settings WHERE key='hb_choice_last_month' AND json_extract(value_json,'$.incomplete')=1`, 1)
	hbCount(t, db, `SELECT count(*) FROM fact_notices WHERE source='hb_choice'`, 0)
	hbCount(t, db, `SELECT count(*) FROM crawl_jobs WHERE kind='hb_backfill' AND json_extract(stats_json,'$.trigger')='automatic' AND status='done'`, 1)
	partialOffers := call("GET", "offers")
	if len(partialOffers["games"].([]any)) != 3 {
		t.Fatalf("incomplete offers missing games: %+v", partialOffers)
	}
	partialPG := partialOffers["games"].([]any)[1].(map[string]any)
	if partialPG["appid"] != float64(0) || partialPG["name"] != "Third Game" || partialPG["platform"] != "blizzard" {
		t.Fatalf("incomplete platform game shape: %+v", partialPG)
	}
	partialSteam := partialOffers["games"].([]any)[2].(map[string]any)
	if partialSteam["appid"] != float64(0) || partialSteam["name"] != "Second Game Playtest" || partialSteam["platform"] != "steam" {
		t.Fatalf("incomplete steam fallback shape: %+v", partialSteam)
	}
	retrySearches := searches.Load()
	retryIncomplete, err := s.Run(ctx, false)
	if err != nil || retryIncomplete["skipped"] != false || retryIncomplete["recorded"] != false || searches.Load() <= retrySearches {
		t.Fatalf("incomplete scheduled run should retry: %+v %v", retryIncomplete, err)
	}
	if _, err := db.Exec("UPDATE games SET hb_data='HB慈善包26年8月包' WHERE appid=220"); err != nil {
		t.Fatal(err)
	}
	complete.Store(true)
	finished := call("POST", "refresh")
	if finished["recorded"] != true || finished["backfill"].(map[string]any)["pending"] != float64(1) {
		t.Fatalf("completed refresh: %+v", finished)
	}
	hbCount(t, db, `SELECT count(*) FROM app_settings WHERE key='hb_choice_last_month' AND coalesce(json_extract(value_json,'$.incomplete'),0)=0`, 1)
	hbCount(t, db, `SELECT count(*) FROM games WHERE appid=220 AND hb_data='HB慈善包26年8月包, HB慈善包26年11月包'`, 1)
	hbCount(t, db, `SELECT count(*) FROM notification_candidates WHERE event_type='HB_CHOICE' AND status='pending'`, 1)
	before := searches.Load()
	skipped, err := s.Run(ctx, false)
	if err != nil || skipped["skipped"] != true || searches.Load() != before {
		t.Fatalf("repeat scheduled refresh: %+v %v", skipped, err)
	}
	_ = call("POST", "refresh")
	hbCount(t, db, `SELECT count(*) FROM fact_notices WHERE source='hb_choice'`, 1)
	hbCount(t, db, `SELECT count(*) FROM crawl_jobs WHERE kind='hb_backfill'`, 2)
	if err := gate.WithWrite(ctx, store.PriorityBackground, func(conn *sql.Conn) error {
		return writeHBMarksTx(ctx, conn, "HB慈善包26年11月包", []mark{{222, "Archive Game"}}, now, "2026-11-08 18:00:00.000000")
	}); err != nil {
		t.Fatal(err)
	}
	offers := call("GET", "offers")
	if offers["monthUrl"] != membershipURL || len(offers["games"].([]any)) != 3 ||
		offers["games"].([]any)[0].(map[string]any)["priceFen"] != float64(999) {
		t.Fatalf("price read: %+v", offers)
	}
	platformGame := offers["games"].([]any)[2].(map[string]any)
	if platformGame["appid"] != float64(0) || platformGame["name"] != "Third Game" ||
		platformGame["platform"] != "blizzard" || platformGame["originalPriceFen"] != float64(5999) ||
		platformGame["headerImage"] != "https://img.test/third.jpg" {
		t.Fatalf("platform game shape: %+v", platformGame)
	}
	var delivered int
	delivery := notifications.NewDelivery(db, gate, notifications.DeliveryOptions{Now: func() time.Time { return now.Add(time.Minute).In(sched.DefaultLoc) },
		Send: func(_ context.Context, _ notifications.SMTPConfig, subject, body string) (bool, string) {
			if !strings.Contains(subject, "Humble Choice") && !strings.Contains(body, "Humble Choice") {
				t.Errorf("wrong captured subject %q", subject)
			}
			delivered++
			return true, ""
		}})
	if _, err := delivery.Dispatch(ctx, nil); err != nil || delivered != 1 {
		t.Fatalf("captured %d messages, error %v", delivered, err)
	}
}

func TestHumbleFactFailureRollsBackMonthAndLegacyFactPreventsDuplicate(t *testing.T) {
	db, gate := humbleDB(t)
	ctx := t.Context()
	s := New(db, gate, Options{})
	m := month{Machine: "november_2026_choice", Product: "November 2026 Humble Choice"}
	label := monthLabel(m)
	marked := []mark{{220, "Fixture title"}}
	if _, err := db.Exec(`INSERT INTO app_settings(key,value_json) VALUES('notifications.prefs','{"enabled":true}'),
		('smtp.to_addr','"capture@example.test"');
		CREATE TRIGGER reject_humble_notice BEFORE INSERT ON notification_candidates BEGIN SELECT RAISE(ABORT,'fixture rejected notice'); END`); err != nil {
		t.Fatal(err)
	}
	if err := s.persist(ctx, m, label, marked, nil, "", true); err == nil {
		t.Fatal("a failed notice was ignored")
	}
	hbCount(t, db, "SELECT count(*) FROM games WHERE appid=220", 0)
	hbCount(t, db, "SELECT count(*) FROM app_settings WHERE key='hb_choice_last_month'", 0)
	hbCount(t, db, "SELECT count(*) FROM fact_notices WHERE source='hb_choice'", 0)
	if _, err := db.Exec("DROP TRIGGER reject_humble_notice"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO fact_notices(source,kind,fact_key) VALUES('hb_choice','bundle_changed',?)", "hb_choice:"+label); err != nil {
		t.Fatal(err)
	}
	if err := s.persist(ctx, m, label, marked, nil, "", true); err != nil {
		t.Fatal(err)
	}
	hbCount(t, db, "SELECT count(*) FROM fact_notices WHERE source='hb_choice'", 1)
	hbCount(t, db, "SELECT count(*) FROM notification_candidates WHERE event_type='HB_CHOICE'", 0)
	hbCount(t, db, "SELECT count(*) FROM games WHERE appid=220 AND is_hb=1", 1)
}

func TestAutomaticPriceOffDoesNotSuppressManualBackfill(t *testing.T) {
	db, gate := humbleDB(t)
	ctx := t.Context()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "outage", http.StatusServiceUnavailable)
	}))
	defer upstream.Close()
	var calls int
	s := New(db, gate, Options{Client: upstream.Client(), MembershipURL: upstream.URL,
		AutoPrice: func(context.Context) (bool, error) { return false, nil },
		Crawl: func(_ context.Context, ids []int64) (int64, error) {
			calls++
			if len(ids) != 1 || ids[0] != 220 {
				t.Fatalf("wrong backfill list %v", ids)
			}
			return 1, nil
		}})
	if err := s.persist(ctx, month{}, "HB慈善包26年8月包", []mark{{220, "First"}, {221, "Second"}, {222, "Third"}, {223, "Fourth"}}, nil, "", false); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE games SET free_kind='f2p' WHERE appid=221;
		UPDATE games SET removed_at='2026-11-01' WHERE appid=222;
		INSERT INTO game_current_prices(appid,region_code,discount_percent,price_status,fail_count) VALUES(223,'CN',0,'missing',1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Run(ctx, false); err != nil || calls != 0 {
		t.Fatalf("scheduled while disabled: calls=%d err=%v", calls, err)
	}
	if result, err := s.Run(ctx, true); err != nil || result["ok"] != false || calls != 1 {
		t.Fatalf("manual during outage: calls=%d result=%+v err=%v", calls, result, err)
	}
}

func hbCount(t *testing.T, db *sql.DB, query string, want int) {
	t.Helper()
	var n int
	if err := db.QueryRow(query).Scan(&n); err != nil || n != want {
		t.Fatalf("%s returned %d, want %d, err %v", query, n, want, err)
	}
}

func TestResolveBundledDLCRequiresExactBaseTitle(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("term") != "Mafia The Old Country" {
			t.Errorf("unexpected search query %q", r.URL.Query().Get("term"))
		}
		_, _ = io.WriteString(w, `{"items":[{"name":"Mafia: The Old Country - Padrino Pack","id":3269260},{"name":"Mafia: The Old Country","id":1941540}]}`)
	}))
	defer upstream.Close()
	s := New(nil, nil, Options{Client: upstream.Client(), SearchURL: upstream.URL})
	if id := s.resolve(t.Context(), "Mafia: The Old Country + 2 DLC Packs"); id != 1941540 {
		t.Fatalf("got app id %d", id)
	}
	if id := pickAppID("Mafia: The Old Country", []searchHit{{ID: json.RawMessage("3269260"), Name: "Mafia: The Old Country Deluxe Edition"}}, true); id != 0 {
		t.Fatalf("DLC-only result admitted: %d", id)
	}
}

func TestResolvePlaytestFallbackAndStoresearchRetryContinue(t *testing.T) {
	var mode atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/search":
			switch mode.Load() {
			case 1:
				http.Error(w, "bad gateway", http.StatusBadGateway)
				return
			case 2:
				// 首轮无关词返回非空结果，不应截断后续不含 playtest 词的检索尝试。
				switch r.URL.Query().Get("term") {
				case "Check In Please Playtest":
					_, _ = io.WriteString(w, `{"items":[{"id":999,"name":"Check in"}]}`)
				case "Check In Please":
					_, _ = io.WriteString(w, `{"items":[{"id":5281320,"name":"Check In, Please"}]}`)
				default:
					_, _ = io.WriteString(w, `{"items":[]}`)
				}
				return
			default:
				_, _ = io.WriteString(w, `{"items":[]}`)
				return
			}
		case "/suggest":
			_, _ = io.WriteString(w, `{"response":{"store_items":[{"id":5281320,"name":"Check In, Please"}]}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()
	s := New(nil, nil, Options{
		Client:     upstream.Client(),
		SearchURL:  upstream.URL + "/search",
		SuggestURL: upstream.URL + "/suggest",
	})
	if id := s.resolve(t.Context(), "Check In, Please Playtest"); id != 5281320 {
		t.Fatalf("empty storesearch fallback got %d, want 5281320", id)
	}
	mode.Store(1)
	if id := s.resolve(t.Context(), "Check In, Please Playtest"); id != 5281320 {
		t.Fatalf("502 storesearch fallback got %d, want 5281320", id)
	}
	mode.Store(2)
	sNoSuggest := New(nil, nil, Options{Client: upstream.Client(), SearchURL: upstream.URL + "/search"})
	if id := sNoSuggest.resolve(t.Context(), "Check In, Please Playtest"); id != 5281320 {
		t.Fatalf("unrelated storesearch hit aborted playtest term: got %d, want 5281320", id)
	}
}

func TestParseMembershipMultiPlatformAndMonthRolloverWhenIncomplete(t *testing.T) {
	db, gate := humbleDB(t)
	ctx := t.Context()
	if _, err := db.Exec(`INSERT INTO app_settings(key,value_json) VALUES('hb_choice_last_month',
		'{"machineName":"october_2026_choice","productName":"October 2026","marked":1,"platformGames":[{"title":"Old Epic","platform":"epic"}]}')`); err != nil {
		t.Fatal(err)
	}
	products := []map[string]any{
		{"id": "steam_ok", "title": "Steam Ready", "deliveryMethods": []string{"Steam"}},
		{"id": "steam_miss", "title": "Missing Steam Title", "deliveryMethods": []string{"steam"}},
		{"id": "bliz_ok", "title": "Outer Worlds 2", "deliveryMethods": []string{"Blizzard"},
			"displayPrice": map[string]any{"currentPrice": map[string]any{"centAmount": 6999}}},
		{"id": "epic_ok", "title": "Epic Extra", "deliveryMethods": []string{"external_key", "Epic"},
			"thumbnail": ""},
		{"id": "sub_only", "title": "IGN Plus Subscription", "deliveryMethods": []string{"EXTERNAL_KEY"}},
	}
	buildPage := func(meta string, items []map[string]any) string {
		r, err := json.Marshal(items)
		if err != nil {
			t.Fatal(err)
		}
		f := `10:{"subscriptionProducts":null,"empty":{"subscriptionProducts":[]}},14:` + meta + `,68:["$","$L6f","68",{"subscriptionProducts":` + string(r) + `}]`
		p, err := json.Marshal(f)
		if err != nil {
			t.Fatal(err)
		}
		return "<script>self.__next_f.push([1," + string(p) + "])</script>"
	}
	page0 := buildPage(`["$","img","1",{"alt":"November 2026 NEW TITLES"}]`, products)
	page1 := buildPage(`["$","meta","1",{"name":"description","content":"Get November 2026 Humble Choice and more!"}]`, append(append([]map[string]any(nil), products...),
		map[string]any{"id": "late_extra", "title": "Late Month Epic", "deliveryMethods": []string{"epic"},
			"displayPrice": map[string]any{"currentPrice": map[string]any{"centAmount": 3999}}},
	))
	page2 := buildPage(`["$","meta","1",{"name":"description","content":"Get November 2026 Humble Choice and more!"}]`, append(append([]map[string]any(nil), products...),
		map[string]any{"id": "late_extra", "title": "Late Month Epic", "deliveryMethods": []string{"epic"},
			"displayPrice": map[string]any{"currentPrice": map[string]any{"centAmount": 3999}}},
		map[string]any{"id": "end_bonus", "title": "End Month Bonus", "deliveryMethods": []string{"gog"},
			"displayPrice": map[string]any{"currentPrice": map[string]any{"centAmount": 1999}}},
	))
	var stage atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/membership" {
			switch stage.Load() {
			case 1:
				_, _ = io.WriteString(w, page1)
			case 2:
				_, _ = io.WriteString(w, page2)
			default:
				_, _ = io.WriteString(w, page0)
			}
			return
		}
		switch r.URL.Query().Get("term") {
		case "Steam Ready":
			_, _ = io.WriteString(w, `{"items":[{"id":777,"name":"Steam Ready"}]}`)
		case "Missing Steam Title":
			if stage.Load() >= 1 {
				_, _ = io.WriteString(w, `{"items":[{"id":778,"name":"Missing Steam Title"}]}`)
				return
			}
			_, _ = io.WriteString(w, `{"items":[]}`)
		default:
			_, _ = io.WriteString(w, `{"items":[]}`)
		}
	}))
	defer upstream.Close()
	s := New(db, gate, Options{
		Client:        upstream.Client(),
		MembershipURL: upstream.URL + "/membership",
		SearchURL:     upstream.URL + "/search",
		Now:           func() time.Time { return time.Date(2026, 11, 24, 0, 0, 0, 0, time.UTC) },
	})
	res, err := s.Run(ctx, false)
	if err != nil || res["recorded"] != false {
		t.Fatalf("unexpected run result: %+v %v", res, err)
	}
	offers, err := s.Offers(ctx)
	if err != nil || offers["ok"] != true || *offers["machineName"].(*string) != "november_2026_choice" {
		t.Fatalf("rollover offers failed: %+v %v", offers, err)
	}
	list := offers["games"].([]game)
	if len(list) != 4 {
		t.Fatalf("want 1 steam + 2 platform + 1 unresolved steam fallback, got %+v", list)
	}
	if list[1].Platform != "blizzard" || list[2].Platform != "epic" || list[2].HeaderImage != nil ||
		list[3].AppID != 0 || list[3].Name != "Missing Steam Title" || list[3].Platform != "steam" {
		t.Fatalf("unexpected rollover cards: %+v", list[1:])
	}
	// 模拟月末新增其他平台条目且原未匹配游戏恢复可查：定时轮次（force=false）应自动识别变更并完成升级。
	stage.Store(1)
	res2, err := s.Run(ctx, false)
	if err != nil || res2["skipped"] != false || res2["recorded"] != true {
		t.Fatalf("late month change run failed: %+v %v", res2, err)
	}
	offers2, err := s.Offers(ctx)
	if err != nil {
		t.Fatal(err)
	}
	list2 := offers2["games"].([]game)
	if len(list2) != 5 || list2[4].Name != "Late Month Epic" || list2[4].Platform != "epic" {
		t.Fatalf("late month extra missing: %+v", list2)
	}
	res3, err := s.Run(ctx, false)
	if err != nil || res3["skipped"] != true {
		t.Fatalf("unchanged complete month should skip: %+v %v", res3, err)
	}
	// 已完结的当月包若月末继续增补条目，定时轮次也应因内容指纹变化而自动同步。
	stage.Store(2)
	res4, err := s.Run(ctx, false)
	if err != nil || res4["skipped"] != false || res4["recorded"] != true {
		t.Fatalf("post-complete mid-month addition failed: %+v %v", res4, err)
	}
	offers4, err := s.Offers(ctx)
	if err != nil {
		t.Fatal(err)
	}
	list4 := offers4["games"].([]game)
	if len(list4) != 6 || list4[5].Name != "End Month Bonus" || list4[5].Platform != "gog" {
		t.Fatalf("post-complete bonus missing: %+v", list4)
	}
}
