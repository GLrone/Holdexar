package discovery

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"holdexar/server-go/internal/boards"
	"holdexar/server-go/internal/crawler/dbwriter"
	"holdexar/server-go/internal/events"
	"holdexar/server-go/internal/monitoring"
	"holdexar/server-go/internal/occupancy"
	"holdexar/server-go/internal/sched"
	"holdexar/server-go/internal/store"
	"holdexar/server-go/internal/storebrowse"
	"holdexar/server-go/internal/timeutil"
	"holdexar/server-go/internal/wishlist"
)

func openTestEnv(t *testing.T) (*sql.DB, *store.WriteGate, *monitoring.Service, *wishlist.Pool) {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "test.db")
	db, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := store.InitializeFreshDatabase(context.Background(), db); err != nil {
		t.Fatalf("init db: %v", err)
	}
	gate := store.NewWriteGate(db, dbPath)
	mon := monitoring.New(db, gate)
	pool := wishlist.NewPool(db, gate, mon)
	return db, gate, mon, pool
}

func makeBrowseItem(appid int64, name string, typ int, reviewCount, pctPositive, priceCents int64, comingSoon bool, releaseTS int64, tags []int64) storebrowse.Item {
	tagObjs := make([]any, 0, len(tags))
	for _, id := range tags {
		tagObjs = append(tagObjs, map[string]any{"tagid": id, "weight": 100})
	}
	item := storebrowse.Item{
		"appid":   appid,
		"success": 1,
		"visible": true,
		"name":    name,
		"type":    typ,
		"tags":    tagObjs,
		"release": map[string]any{
			"steam_release_date": releaseTS,
			"is_coming_soon":     comingSoon,
		},
		"reviews": map[string]any{
			"summary_filtered": map[string]any{
				"review_count":     reviewCount,
				"percent_positive": pctPositive,
			},
		},
	}
	if priceCents == 0 && !comingSoon {
		item["is_free"] = true
	} else if priceCents > 0 {
		item["best_purchase_option"] = map[string]any{
			"packageid":               appid * 10,
			"final_price_in_cents":    priceCents,
			"original_price_in_cents": priceCents,
			"discount_pct":            0,
		}
	}
	return item
}

func TestDiscoveryColdStartShadowAndActive(t *testing.T) {
	ctx := context.Background()
	db, gate, mon, _ := openTestEnv(t)
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, timeutil.Beijing)

	steamMock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/search":
			_, _ = w.Write([]byte(`{"items":[{"logo":"https://cdn/apps/1001/cap.jpg"},{"logo":"https://cdn/apps/1002/cap.jpg"},{"logo":"https://cdn/apps/1003/cap.jpg"},{"logo":"https://cdn/apps/1004/cap.jpg"},{"logo":"https://cdn/apps/1005/cap.jpg"}]}`))
		case "/featured":
			_, _ = w.Write([]byte(`{"specials":{"items":[{"id":1001,"type":0},{"id":1002,"type":0}]},"new_releases":{"items":[{"id":1002,"type":0}]}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer steamMock.Close()

	boardClient := boards.New(boards.Options{
		Endpoint:         steamMock.URL + "/search",
		FeaturedEndpoint: steamMock.URL + "/featured",
		HTTPClient:       steamMock.Client(),
	})

	probeItems := map[int64]storebrowse.Item{
		1001: makeBrowseItem(1001, "高分佳作", 0, 5000, 95, 6800, false, now.AddDate(-1, 0, 0).Unix(), []int64{19, 4182}),
		1002: makeBrowseItem(1002, "热门新作", 0, 10, 90, 5800, false, now.AddDate(0, 0, -5).Unix(), []int64{19}),
		1003: makeBrowseItem(1003, "扩展DLC", 4, 2000, 90, 3000, false, now.AddDate(-1, 0, 0).Unix(), nil),
		1004: makeBrowseItem(1004, "免费网游", 0, 3000, 80, 0, false, now.AddDate(-2, 0, 0).Unix(), nil),
		1005: makeBrowseItem(1005, "低分游戏", 0, 500, 40, 4800, false, now.AddDate(-1, 0, 0).Unix(), nil),
	}

	var admittedCallback []int64
	bus := events.NewBus()
	svc := New(db, gate, Options{
		Boards:  boardClient,
		Monitor: mon,
		Bus:     bus,
		Now:     func() time.Time { return now },
		ProbeFetch: func(_ context.Context, ids []int64, _, _ string, _ bool) (map[int64]storebrowse.Item, error) {
			out := map[int64]storebrowse.Item{}
			for _, id := range ids {
				if it, ok := probeItems[id]; ok {
					out[id] = it
				}
			}
			return out, nil
		},
		OnAdmitted: func(_ context.Context, ids []int64) {
			admittedCallback = append([]int64{}, ids...)
		},
	})

	// 1. 影子模式：采样 + 探针 + 评估，产出预览但不写 monitor_sources。
	shadowCfg, _ := svc.Config(ctx)
	shadowCfg.ShadowMode = true
	if _, err := svc.SaveConfig(ctx, shadowCfg); err != nil {
		t.Fatalf("save shadow config: %v", err)
	}
	shadowRep, err := svc.Clean(ctx, CleanOptions{Sample: true, Probe: true})
	if err != nil {
		t.Fatalf("shadow clean: %v", err)
	}
	if !shadowRep.ShadowMode {
		t.Fatalf("expected shadowMode=true after enabling")
	}
	if shadowRep.Sampled == 0 || shadowRep.Probed != 5 {
		t.Fatalf("unexpected sample/probe counts: %+v", shadowRep)
	}
	if shadowRep.Admitted != 1 || shadowRep.Observing != 1 {
		t.Fatalf("expected 1 admitted + 1 observing in preview, got %+v", shadowRep)
	}
	if len(admittedCallback) != 0 {
		t.Fatalf("shadow mode must not fire OnAdmitted")
	}
	states, err := mon.States(ctx, "game", []int64{1001, 1002})
	if err != nil {
		t.Fatalf("mon states: %v", err)
	}
	if states[1001] == "active" || states[1002] == "active" {
		t.Fatalf("shadow mode must not activate monitor_sources: %+v", states)
	}

	// 2. 关闭影子模式执行正式清洗：高分佳作与热门新作纳入监控，DLC/免费/低分被拦截。
	cfg, _ := svc.Config(ctx)
	cfg.ShadowMode = false
	if _, err := svc.SaveConfig(ctx, cfg); err != nil {
		t.Fatalf("save config: %v", err)
	}
	activeRep, err := svc.Clean(ctx, CleanOptions{Sample: false, Probe: false})
	if err != nil {
		t.Fatalf("active clean: %v", err)
	}
	if activeRep.ShadowMode || activeRep.Admitted != 1 || activeRep.Observing != 1 {
		t.Fatalf("unexpected active report: %+v", activeRep)
	}
	if len(admittedCallback) != 2 {
		t.Fatalf("expected OnAdmitted for 2 games, got %v", admittedCallback)
	}
	states, err = mon.States(ctx, "game", []int64{1001, 1002, 1003, 1004, 1005})
	if err != nil {
		t.Fatalf("mon states after active: %v", err)
	}
	if states[1001] != "active" || states[1002] != "active" {
		t.Fatalf("expected 1001 and 1002 active, got %+v", states)
	}
	if states[1003] == "active" || states[1004] == "active" || states[1005] == "active" {
		t.Fatalf("filtered games must not be active: %+v", states)
	}
}

func TestDiscoveryHysteresisOwnedAndProtection(t *testing.T) {
	ctx := context.Background()
	db, gate, mon, pool := openTestEnv(t)
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, timeutil.Beijing)
	ts := now.Format("2006-01-02 15:04:05.000000")

	// 插入三款已在自动池的游戏：2001(低分淘汰)、2002(已拥有无保护)、2003(已拥有且用户星标保护)。
	err := gate.WithWrite(ctx, store.PriorityInteractive, func(conn *sql.Conn) error {
		for _, g := range []struct {
			id   int64
			name string
			rate int64
			cnt  int64
		}{
			{2001, "评分滑坡游戏", 3500, 400},
			{2002, "已购普通游戏", 9200, 2000},
			{2003, "已购星标保护", 9200, 2000},
		} {
			_, err := conn.ExecContext(ctx, `
INSERT INTO games(appid,name,type,family_sharing,trading_cards,is_epic,is_hb,hl_flag,pp_flag,diff_fen,is_adult,is_visual_novel,removed_strikes,positive_rate,positive_reviews,review_count,view_count,release_date,created_at,updated_at)
VALUES(?, ?, 'GAME', 0,0,0,0,0,0,0,0,0,0, ?, 100, ?, 0, '2024-01-01', ?, ?)`,
				g.id, g.name, g.rate, g.cnt, ts, ts)
			if err != nil {
				return err
			}
		}
		_, err := conn.ExecContext(ctx, `INSERT INTO tracked_accounts(steamid,label,created_at) VALUES('76561198000000001','主号',?)`, ts)
		if err != nil {
			return err
		}
		for _, id := range []int64{2002, 2003} {
			_, err = conn.ExecContext(ctx, `INSERT INTO wishlist_items(steamid,appid,wishlisted,owned,manual,manual_pool,excluded,board_pool,active,added_at) VALUES('76561198000000001',?,0,1,0,0,0,0,1,?)`, id, ts)
			if err != nil {
				return err
			}
		}
		_, err = mon.ApplyTx(ctx, conn, "game", []int64{2001, 2002, 2003}, monitoring.Change{
			Sources: map[int64][]string{
				2001: {"discovery"},
				2002: {"discovery", "owned"},
				2003: {"discovery", "owned", "favorite"},
			},
			AddOnly: true,
		})
		return err
	})
	if err != nil {
		t.Fatalf("seed: %v", err)
	}

	svc := New(db, gate, Options{Monitor: mon, Now: func() time.Time { return now }})
	cfg := DefaultConfig()
	cfg.ShadowMode = false
	cfg.RetireStreak = 2
	cfg.RetireOwned = true
	cfg.NotifyOwned = false
	if _, err := svc.SaveConfig(ctx, cfg); err != nil {
		t.Fatalf("save config: %v", err)
	}

	// 第 1 轮清洗：2001 计 1 轮滞回留池；2002 已拥有直接淘汰；2003 星标保护免疫。
	rep1, err := svc.Clean(ctx, CleanOptions{})
	if err != nil {
		t.Fatalf("clean 1: %v", err)
	}
	if rep1.OwnedRetired != 1 || rep1.Retired != 1 {
		t.Fatalf("expected 1 owned retire in round 1, got %+v", rep1)
	}
	states1, _ := mon.States(ctx, "game", []int64{2001, 2002, 2003})
	if states1[2001] != "active" || states1[2002] != "released" || states1[2003] != "active" {
		t.Fatalf("unexpected states after round 1: %+v", states1)
	}

	// wishlist_items.owned=1 必须完整保留，不影响游戏库“已拥有”展示。
	var stillOwned int
	if err := db.QueryRowContext(ctx, `SELECT owned FROM wishlist_items WHERE appid=2002 AND active=1`).Scan(&stillOwned); err != nil || stillOwned != 1 {
		t.Fatalf("owned record must remain intact, err=%v owned=%d", err, stillOwned)
	}

	// NotificationAppIDs 默认过滤已购无保护条目，保留星标保护条目。
	notifyIDs, err := pool.NotificationAppIDs(ctx)
	if err != nil {
		t.Fatalf("NotificationAppIDs: %v", err)
	}
	has2002, has2003 := false, false
	for _, id := range notifyIDs {
		if id == 2002 {
			has2002 = true
		}
		if id == 2003 {
			has2003 = true
		}
	}
	if has2002 || !has2003 {
		t.Fatalf("NotificationAppIDs mismatch: ids=%v", notifyIDs)
	}

	// 第 2 轮清洗：2001 连续第 2 轮低分 -> 淘汰释放。
	rep2, err := svc.Clean(ctx, CleanOptions{})
	if err != nil {
		t.Fatalf("clean 2: %v", err)
	}
	if rep2.Retired != 1 {
		t.Fatalf("expected 2001 retired on round 2, got %+v", rep2)
	}
	states2, _ := mon.States(ctx, "game", []int64{2001, 2003})
	if states2[2001] != "released" || states2[2003] != "active" {
		t.Fatalf("unexpected states after round 2: %+v", states2)
	}

	// 核验账号同步在 RetireOwned=true 且非影子模式下不再把已购拉回监控池。
	err = gate.WithWrite(ctx, store.PriorityInteractive, func(conn *sql.Conn) error {
		_, syncErr := mon.SyncGameSourcesTx(ctx, conn, []int64{2002})
		return syncErr
	})
	if err != nil {
		t.Fatalf("SyncGameSourcesTx: %v", err)
	}
	states3, _ := mon.States(ctx, "game", []int64{2002})
	if states3[2002] != "released" {
		t.Fatalf("owned game must stay released after account sync, got %+v", states3)
	}
}

func TestDiscoveryHTTPAndDelistedStrikes(t *testing.T) {
	ctx := context.Background()
	db, gate, mon, _ := openTestEnv(t)
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, timeutil.Beijing)
	ts := now.Format("2006-01-02 15:04:05.000000")

	if err := gate.WithWrite(ctx, store.PriorityInteractive, func(conn *sql.Conn) error {
		_, err := conn.ExecContext(ctx, `INSERT INTO tags(tagid,name_zh,name_en) VALUES(19,'动作','Action'),(4182,'单人','Singleplayer') ON CONFLICT(tagid) DO NOTHING`)
		if err != nil {
			return err
		}
		_, err = conn.ExecContext(ctx, `INSERT INTO games(appid,name,type,family_sharing,trading_cards,is_epic,is_hb,hl_flag,pp_flag,diff_fen,is_adult,is_visual_novel,removed_strikes,positive_reviews,review_count,view_count,created_at,updated_at) VALUES(3001,'下架测试','GAME',0,0,0,0,0,0,0,0,0,0,0,0,0,?,?)`, ts, ts)
		return err
	}); err != nil {
		t.Fatalf("seed tags/games: %v", err)
	}

	// 下架计数连续 3 次写入 removed_at。
	writer := dbwriter.NewWriter(db, gate)
	writer.Now = func() time.Time { return now }
	for i := 1; i <= 2; i++ {
		marked, err := writer.MarkRemovedStrikeBatch(ctx, []int64{3001}, 3)
		if err != nil || len(marked) != 0 {
			t.Fatalf("strike %d should not mark removed yet: marked=%v err=%v", i, marked, err)
		}
	}
	marked, err := writer.MarkRemovedStrikeBatch(ctx, []int64{3001}, 3)
	if err != nil || len(marked) != 1 || marked[0] != 3001 {
		t.Fatalf("strike 3 should mark 3001 removed: marked=%v err=%v", marked, err)
	}

	svc := New(db, gate, Options{Monitor: mon, Now: func() time.Time { return now }})
	if err := svc.RecordHits(ctx, "board:topsellers", []int64{4001}); err != nil {
		t.Fatalf("RecordHits: %v", err)
	}

	mux := http.NewServeMux()
	svc.Register(mux)

	// GET tags
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/discovery/tags?q=动作", nil))
	if rec.Code != 200 {
		t.Fatalf("GET tags status=%d body=%s", rec.Code, rec.Body.String())
	}

	// PUT config
	body, _ := json.Marshal(map[string]any{"enabled": true, "shadowMode": false, "maxAutoPool": 500, "tagIds": []int64{19}, "keywords": []string{"roguelike"}})
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("PUT", "/api/v1/discovery/config", bytes.NewReader(body)))
	if rec.Code != 200 {
		t.Fatalf("PUT config status=%d body=%s", rec.Code, rec.Body.String())
	}

	for _, raw := range []string{`{"qualityWeight":-5,"signalWeight":80}`, `{"bundleFollowed":false,"bundleQuality":false}`, `{"keepScoreThreshold":0.98}`} {
		rec = httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest("PUT", "/api/v1/discovery/config", bytes.NewBufferString(raw)))
		if rec.Code != 422 {
			t.Fatalf("invalid config %s status=%d", raw, rec.Code)
		}
	}
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("PUT", "/api/v1/discovery/config", bytes.NewBufferString(`{"minMembers":0,"bundlePercent":91,"openBonus":0}`)))
	var updated Config
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &updated) != nil || updated.MinMembers != 0 || updated.OpenBonus != 0 || updated.BundlePercent != 91 || updated.MaxAutoPool != 500 || updated.ShadowMode || updated.MetaBonus != 10 {
		t.Fatalf("partial config %s", rec.Body.String())
	}

	// Pin -> Block -> Restore -> invalid appid 422
	for _, tc := range []struct {
		path   string
		status int
	}{
		{"/api/v1/discovery/candidates/4001/pin", 200},
		{"/api/v1/discovery/candidates/4001/block", 200},
		{"/api/v1/discovery/candidates/4001/restore", 200},
		{"/api/v1/discovery/candidates/notanumber/pin", 422},
	} {
		rec = httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest("POST", tc.path, nil))
		if rec.Code != tc.status {
			t.Fatalf("POST %s expected %d got %d body=%s", tc.path, tc.status, rec.Code, rec.Body.String())
		}
	}

	// GET stats & candidates
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/discovery/stats", nil))
	if rec.Code != 200 {
		t.Fatalf("GET stats status=%d", rec.Code)
	}
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/discovery/candidates?stage=discovered", nil))
	if rec.Code != 200 {
		t.Fatalf("GET candidates status=%d", rec.Code)
	}
}

func TestDiscoveryBlankBootstrapFallbackAndRecovery(t *testing.T) {
	ctx := context.Background()
	db, gate, mon, _ := openTestEnv(t)
	now := time.Date(2026, 11, 22, 12, 0, 0, 0, timeutil.Beijing)

	var outage, singleSourceDown atomic.Bool
	outage.Store(true)
	steamMock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if outage.Load() {
			http.Error(w, "temporary outage", http.StatusServiceUnavailable)
			return
		}
		switch r.URL.Path {
		case "/search":
			q := r.URL.Query()
			if q.Get("filter") == "topsellers" && singleSourceDown.Load() {
				http.Error(w, "topsellers down", http.StatusBadGateway)
				return
			}
			// 榜单全关或返回空时由兜底 sort_by=Reviews_DESC 返回候选。
			if q.Get("sort_by") == "Reviews_DESC" || q.Get("filter") == "popularnew" || q.Get("specials") == "1" {
				_, _ = w.Write([]byte(`{"items":[{"logo":"https://cdn/apps/5001/cap.jpg"},{"logo":"https://cdn/apps/5002/cap.jpg"}]}`))
				return
			}
			_, _ = w.Write([]byte(`{"items":[]}`))
		case "/featured":
			if singleSourceDown.Load() {
				http.Error(w, "featured down", http.StatusServiceUnavailable)
				return
			}
			_, _ = w.Write([]byte(`{}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer steamMock.Close()

	boardClient := boards.New(boards.Options{
		Endpoint:         steamMock.URL + "/search",
		FeaturedEndpoint: steamMock.URL + "/featured",
		HTTPClient:       steamMock.Client(),
		Sleep:            func(context.Context, time.Duration) error { return nil },
	})

	probeCalls := atomic.Int32{}
	bootReady := atomic.Int32{}
	svc := New(db, gate, Options{
		Boards:         boardClient,
		Monitor:        mon,
		Now:            func() time.Time { return now },
		ColdStartDelay: 5 * time.Second,
		RetryDelay:     10 * time.Second,
		LoopInterval:   60 * time.Second,
		OnBootstrapReady: func(context.Context) {
			bootReady.Add(1)
		},
		ProbeFetch: func(_ context.Context, ids []int64, _, lang string, _ bool) (map[int64]storebrowse.Item, error) {
			n := probeCalls.Add(1)
			if lang == "schinese" && n == 1 {
				return nil, errors.New("schinese transient failure")
			}
			out := map[int64]storebrowse.Item{}
			for _, id := range ids {
				rel := now.AddDate(0, 0, -20).Unix()
				item := makeBrowseItem(id, "自举佳作", 0, 2000, 92, 5800, false, rel, []int64{19})
				item["best_purchase_option"] = map[string]any{
					"packageid":               id * 10,
					"final_price_in_cents":    2900,
					"original_price_in_cents": 5800,
					"discount_pct":            50,
				}
				out[id] = item
			}
			return out, nil
		},
	})

	clock := sched.NewScheduler()
	if err := svc.RegisterSchedules(ctx, clock); err != nil {
		t.Fatalf("RegisterSchedules: %v", err)
	}
	clock.StartSim(now)
	// 第 1 次触发遇全源不可用：记录退避重试而不停摆。
	clock.RunSim(now.Add(6 * time.Second))
	if bootReady.Load() != 0 {
		t.Fatalf("outage should not fire OnBootstrapReady")
	}
	var targets int
	if err := db.QueryRow(`SELECT COUNT(*) FROM monitor_targets`).Scan(&targets); err != nil || targets != 0 {
		t.Fatalf("expected 0 targets after outage, got %d err=%v", targets, err)
	}
	// 恢复网络但故意保留单一来源故障（topsellers/featured 502/503）：
	// 其余来源及兜底检索应自主发现、Fallback english 探针并持久化首批队列。
	outage.Store(false)
	singleSourceDown.Store(true)
	clock.RunSim(now.Add(20 * time.Second))
	if bootReady.Load() != 1 {
		t.Fatalf("expected OnBootstrapReady=1 after recovery, got %d", bootReady.Load())
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM monitor_sources WHERE target_type='game' AND source='discovery' AND active=1`).Scan(&targets); err != nil || targets != 2 {
		t.Fatalf("expected 2 persisted discovery targets, got %d err=%v", targets, err)
	}
	// 验证每日/周期重复运行不重复写监控行且已有库保留配置。
	clock.RunSim(now.Add(85 * time.Second))
	if err := db.QueryRow(`SELECT COUNT(*) FROM monitor_sources WHERE target_type='game' AND source='discovery' AND active=1`).Scan(&targets); err != nil || targets != 2 {
		t.Fatalf("expected idempotent 2 targets after loop, got %d err=%v", targets, err)
	}
	clock.Stop()

	// 目录行（含随包种子导入）不构成池行为：仅 games 行仍应触发冷自举。
	db2, gate2, mon2, _ := openTestEnv(t)
	if _, err := db2.Exec(`INSERT INTO games(appid,name,family_sharing,trading_cards,is_epic,is_hb,hl_flag,pp_flag,diff_fen,is_adult,is_visual_novel,removed_strikes,positive_reviews,review_count,view_count) VALUES(10,'Existing',0,0,0,0,0,0,0,0,0,0,0,0,0)`); err != nil {
		t.Fatal(err)
	}
	svc2 := New(db2, gate2, Options{Monitor: mon2})
	if need, err := svc2.NeedsColdBootstrap(ctx); err != nil || !need {
		t.Fatalf("catalog-only db must trigger cold bootstrap: need=%v err=%v", need, err)
	}
	// 出现任一监控池行为（目标/关注/有效周期）即非空白，冷自举不再触发。
	if _, err := db2.Exec(`INSERT INTO monitor_targets(target_type,target_id,created_at,updated_at) VALUES('game',10,datetime('now'),datetime('now'))`); err != nil {
		t.Fatal(err)
	}
	if need, err := svc2.NeedsColdBootstrap(ctx); err != nil || need {
		t.Fatalf("db with pool state must not trigger cold bootstrap: need=%v err=%v", need, err)
	}
}

func TestDiscoveryBeijingTimezoneRegression(t *testing.T) {
	ctx := context.Background()
	db, gate, mon, _ := openTestEnv(t)

	currentNow := time.Date(2026, 11, 24, 4, 0, 0, 0, time.UTC) // 12:00:00 Beijing
	svc := New(db, gate, Options{Monitor: mon, Now: func() time.Time { return currentNow }})
	if err := svc.RecordHits(ctx, "board:topsellers", []int64{6001}); err != nil {
		t.Fatalf("RecordHits: %v", err)
	}
	var lastSeen string
	if err := db.QueryRow(`SELECT CAST(last_seen_at AS TEXT) FROM discovery_candidates WHERE appid=6001`).Scan(&lastSeen); err != nil {
		t.Fatal(err)
	}
	if lastSeen != "2026-11-24 12:00:00.000000" {
		t.Fatalf("last_seen_at=%q want Beijing naive time", lastSeen)
	}

	if _, err := db.Exec(`UPDATE discovery_candidates SET stage=?, cooldown_until='2026-11-24 12:00:00.000000' WHERE appid=6001`, StageRetired); err != nil {
		t.Fatal(err)
	}
	currentNow = time.Date(2026, 11, 24, 3, 0, 0, 0, time.UTC) // 11:00:00 Beijing
	inputsBefore, err := svc.loadEvaluationInputs(ctx)
	if err != nil || len(inputsBefore) != 1 || !inputsBefore[0].InCooldown {
		t.Fatalf("11:00 Beijing should be in cooldown until 12:00 Beijing, got %+v err=%v", inputsBefore, err)
	}
	currentNow = time.Date(2026, 11, 24, 5, 0, 0, 0, time.UTC) // 13:00:00 Beijing
	inputsAfter, err := svc.loadEvaluationInputs(ctx)
	if err != nil || len(inputsAfter) != 1 || inputsAfter[0].InCooldown {
		t.Fatalf("13:00 Beijing should have exited cooldown (no +8h UTC skew), got %+v err=%v", inputsAfter, err)
	}

	rel := "2026-11-24"
	ageDays, ok := releaseAgeDays(&rel, time.Date(2026, 11, 23, 18, 0, 0, 0, time.UTC)) // 02:00 Beijing on release day
	if !ok || ageDays <= 0 || ageDays >= 0.2 {
		t.Fatalf("releaseAgeDays=%v ok=%v want ~0.083 days in Beijing", ageDays, ok)
	}
}

func TestHydrateMissingPopulatesMetadataAndPricesWithoutPoolEntries(t *testing.T) {
	ctx := context.Background()
	db, gate, mon, _ := openTestEnv(t)
	if _, err := db.Exec(`INSERT INTO games(appid,name,is_epic,epic_date,family_sharing,trading_cards,is_hb,hl_flag,pp_flag,diff_fen,is_adult,is_visual_novel,removed_strikes,positive_reviews,review_count,view_count)
		VALUES(264710,'Subnautica',1,'2018-12-14',0,0,0,0,0,0,0,0,0,0,0,0)`); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	svc := New(db, gate, Options{
		Monitor: mon,
		ProbeFetch: func(_ context.Context, ids []int64, _ string, lang string, _ bool) (map[int64]storebrowse.Item, error) {
			calls.Add(1)
			out := make(map[int64]storebrowse.Item, len(ids))
			for _, id := range ids {
				name := "Subnautica"
				if lang == "schinese" {
					name = "深海迷航"
				}
				out[id] = storebrowse.Item{
					"appid": id, "success": 1, "visible": true, "type": 0, "name": name,
					"reviews":    map[string]any{"summary_filtered": map[string]any{"review_count": 500, "percent_positive": 88}},
					"basic_info": map[string]any{"developers": []any{map[string]any{"name": "Dev"}}, "publishers": []any{map[string]any{"name": "Pub"}}},
					"assets":     map[string]any{"asset_url_format": "steam/apps/264710/${FILENAME}", "header": "header.jpg"},
					"purchase_options": []any{map[string]any{
						"packageid": 100, "purchase_option_name": "Subnautica",
						"final_price_in_cents": 9900, "original_price_in_cents": 9900,
					}},
				}
			}
			return out, nil
		},
	})
	n, err := svc.HydrateMissing(ctx, []int64{264710})
	if err != nil || n != 1 {
		t.Fatalf("HydrateMissing = %d, %v", n, err)
	}
	var gotName, gotHeader string
	var gotEpic int
	var priceStatus string
	if err := db.QueryRow(`SELECT g.name,g.header_image,g.is_epic,p.price_status FROM games g JOIN game_current_prices p ON p.appid=g.appid AND p.region_code='CN' WHERE g.appid=264710`).
		Scan(&gotName, &gotHeader, &gotEpic, &priceStatus); err != nil {
		t.Fatal(err)
	}
	if gotName != "深海迷航" || gotHeader == "" || gotEpic != 1 || priceStatus != "ok" {
		t.Fatalf("unexpected hydrated row: name=%q header=%q epic=%d status=%q", gotName, gotHeader, gotEpic, priceStatus)
	}
	var reviews, positive int
	if e := db.QueryRow("SELECT review_count,positive_reviews FROM games WHERE appid=264710").Scan(&reviews, &positive); e != nil || reviews != 500 || positive != 440 {
		t.Fatalf("reviews %d %d %v", reviews, positive, e)
	}
	var poolCount, candCount int
	_ = db.QueryRow(`SELECT count(*) FROM monitor_targets`).Scan(&poolCount)
	_ = db.QueryRow(`SELECT count(*) FROM discovery_candidates`).Scan(&candCount)
	if poolCount != 0 || candCount != 0 {
		t.Fatalf("expected no monitor_targets (%d) or discovery_candidates (%d)", poolCount, candCount)
	}
	callsBefore := calls.Load()
	n2, err := svc.HydrateMissing(ctx, []int64{264710})
	if err != nil || n2 != 0 || calls.Load() != callsBefore {
		t.Fatalf("second HydrateMissing = %d, %v (calls=%d->%d)", n2, err, callsBefore, calls.Load())
	}
	if err := occupancy.BeginCrawl("test-hydrate-busy"); err != nil {
		t.Fatal(err)
	}
	defer occupancy.EndCrawl()
	if n3, err := svc.HydrateMissing(ctx, []int64{264711}); !errors.Is(err, occupancy.ErrCrawlerBusy) || n3 != 0 || calls.Load() != callsBefore {
		t.Fatalf("expected ErrCrawlerBusy when crawler busy: n=%d err=%v calls=%d->%d", n3, err, callsBefore, calls.Load())
	}
}

func TestLoadEvaluationInputsMarksF2PAsFreeGame(t *testing.T) {
	db, gate, mon, _ := openTestEnv(t)
	ctx := context.Background()
	if _, err := db.Exec(`
		INSERT INTO games(appid,name,type,free_kind,family_sharing,trading_cards,is_epic,is_hb,hl_flag,pp_flag,is_adult,is_visual_novel,diff_fen,removed_strikes,positive_rate,positive_reviews,review_count,view_count,updated_at) VALUES
			(570,'Dota 2','GAME','f2p',0,0,0,0,0,0,0,0,0,0,8500,850,1000,0,'2026-12-01 00:00:00'),
			(571,'Promo Game','GAME','promo',0,0,0,0,0,0,0,0,0,0,8500,850,1000,0,'2026-12-01 00:00:00');
		INSERT INTO discovery_candidates(appid,stage,score,sources_json,source_hits,first_seen_at,last_seen_at,updated_at) VALUES
			(570,'discovered',0,'["topsellers"]',1,'2026-12-01 00:00:00','2026-12-01 00:00:00','2026-12-01 00:00:00'),
			(571,'discovered',0,'["topsellers"]',1,'2026-12-01 00:00:00','2026-12-01 00:00:00','2026-12-01 00:00:00');
	`); err != nil {
		t.Fatal(err)
	}
	svc := New(db, gate, Options{Monitor: mon})
	inputs, err := svc.loadEvaluationInputs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	cfg := DefaultConfig()
	now := time.Now()
	byID := map[int64]CandidateInput{}
	for _, in := range inputs {
		byID[in.AppID] = in
	}
	if !byID[570].FreeGame {
		t.Fatalf("expected free_kind='f2p' to set FreeGame=true, got %+v", byID[570])
	}
	if byID[571].FreeGame {
		t.Fatalf("expected free_kind='promo' to set FreeGame=false, got %+v", byID[571])
	}
	if res := Evaluate(byID[570], cfg, now); res.Action != "skip" || !strings.Contains(res.Reason, "免费游玩") {
		t.Fatalf("expected f2p game 570 to be hard filtered, got %+v", res)
	}
}

func TestCatalogScoringBeforeCapacity(t *testing.T) {
	db, gate, mon, _ := openTestEnv(t)
	s := New(db, gate, Options{Monitor: mon})
	cfg := DefaultConfig()
	cfg.ShadowMode = false
	cfg.AdmitScoreThreshold = 0.1
	cfg.MaxAutoPool = 1000
	ctx := t.Context()
	if _, err := s.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`WITH RECURSIVE ids(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM ids WHERE i<1001)
 INSERT INTO games(appid,name,type,family_sharing,trading_cards,is_epic,is_hb,hl_flag,pp_flag,diff_fen,is_adult,is_visual_novel,removed_strikes,positive_rate,positive_reviews,review_count,view_count,release_date,created_at,updated_at)
 SELECT i,'game','GAME',0,0,0,0,0,0,0,0,0,0,9600,960,1000,0,'2021-01-01',datetime('now'),datetime('now') FROM ids`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Clean(ctx, CleanOptions{}); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := db.QueryRow("SELECT count(*) FROM monitor_sources WHERE active=1 AND source='discovery'").Scan(&n); err != nil || n != 1000 {
		t.Fatalf("active %d %v", n, err)
	}
	if ids, err := s.QualityIDs(ctx); err != nil || len(ids) != 1001 {
		t.Fatalf("eligible %d %v", len(ids), err)
	}
}

func TestUpcomingRemovalProtectionAndRestore(t *testing.T) {
	db, gate, mon, _ := openTestEnv(t)
	s := New(db, gate, Options{Monitor: mon})
	ctx := t.Context()
	writer := dbwriter.NewWriter(db, gate)
	if err := writer.MarkComingSoonBatch(ctx, []int64{1, 2, 3, 4, 5}); err != nil {
		t.Fatal(err)
	}
	if _, e := db.Exec(`INSERT INTO monitor_sources(target_type,target_id,source,priority,active) VALUES('game',1,'discovery',25,1),('game',2,'favorite',100,1);
 UPDATE games SET type='GAME' WHERE appid=3; INSERT INTO catalog_removals(appid,reason) VALUES(4,'manual')`); e != nil {
		t.Fatal(e)
	}
	if e := s.RecordHits(ctx, "board:popularnew", []int64{1, 2, 3, 4, 5}); e != nil {
		t.Fatal(e)
	}
	if _, e := s.applyUpcoming(ctx, []int64{1, 2, 3, 4, 5}, nil); e != nil {
		t.Fatal(e)
	}
	var n int
	if e := db.QueryRow("SELECT count(*) FROM catalog_removals WHERE reason=? AND appid IN (1,5)", upcomingReason).Scan(&n); e != nil || n != 2 {
		t.Fatalf("hidden %d %v", n, e)
	}
	if e := db.QueryRow("SELECT count(*) FROM monitor_sources WHERE active=1").Scan(&n); e != nil || n != 1 {
		t.Fatalf("active %d %v", n, e)
	}
	if _, total, e := s.ListCandidates(ctx, "all", "", 50, 0); e != nil || total != 2 {
		t.Fatalf("visible %d %v", total, e)
	}
	if n, e := s.applyUpcoming(ctx, nil, []int64{1, 4, 5}); e != nil || n != 2 {
		t.Fatalf("restore %d %v", n, e)
	}
	if e := db.QueryRow("SELECT count(*) FROM catalog_removals").Scan(&n); e != nil || n != 1 {
		t.Fatalf("manual %d %v", n, e)
	}
}

func TestCommunityIncompleteIsNotZero(t *testing.T) {
	if _, err := memberCount(strings.NewReader("<memberList/>")); err == nil {
		t.Fatal("missing community count")
	}
	n, err := memberCount(strings.NewReader("<memberList><groupID64>1</groupID64><groupDetails><memberCount>999</memberCount></groupDetails><memberCount>1000</memberCount></memberList>"))
	if err != nil || n != 1000 {
		t.Fatalf("%v %v", n, err)
	}
}

func TestCriticsAffectAdmissionAndBundleEligibility(t *testing.T) {
	ctx := t.Context()
	db, gate, mon, _ := openTestEnv(t)
	svc := New(db, gate, Options{Monitor: mon})
	cfg := DefaultConfig()
	cfg.ShadowMode = false
	if _, err := svc.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO games(appid,name,type,family_sharing,trading_cards,is_epic,is_hb,hl_flag,pp_flag,diff_fen,is_adult,is_visual_novel,removed_strikes,positive_rate,positive_reviews,review_count,view_count,release_date,updated_at)
 SELECT value,'game','GAME',0,0,0,0,0,0,0,0,0,0,9800,9800,10000,0,'2018-01-01',datetime('now') FROM json_each('[1,2,3]');
 UPDATE games SET metacritic_score=100,metacritic_user_score=80,opencritic_score=100 WHERE appid=1;
 UPDATE games SET metacritic_score=100 WHERE appid=2`); err != nil {
		t.Fatal(err)
	}
	ids, err := svc.QualityIDs(ctx)
	if err != nil || len(ids) != 1 || ids[0] != 1 {
		t.Fatalf("quality %v %v", ids, err)
	}
	if _, err = svc.Clean(ctx, CleanOptions{}); err != nil {
		t.Fatal(err)
	}
	var active int
	var delta float64
	if err = db.QueryRow(`SELECT (SELECT count(*) FROM monitor_sources WHERE active=1 AND source='discovery'),(SELECT score FROM discovery_candidates WHERE appid=1)-(SELECT score FROM discovery_candidates WHERE appid=3)`).Scan(&active, &delta); err != nil || active != 1 || delta < 0.1749 || delta > 0.1751 {
		t.Fatalf("active=%d delta=%f %v", active, delta, err)
	}
	cfg.MetaBonus, cfg.OpenBonus = 0, 0
	if _, err = svc.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	if ids, err = svc.QualityIDs(ctx); err != nil || len(ids) != 0 {
		t.Fatalf("disabled bonuses %v %v", ids, err)
	}
	cfg.QualityWeight, cfg.SignalWeight = 75, 0
	if _, err = svc.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	if ids, err = svc.QualityIDs(ctx); err != nil || len(ids) != 3 {
		t.Fatalf("custom quality weights %v %v", ids, err)
	}
	zero, high := 0, 100
	if platformBonus(60, 10, nil) != 0 || platformBonus(60, 10, &zero, &high) != 0 || platformBonus(60, 10, nil, &high) != 0.1 {
		t.Fatal("missing and zero scores must remain distinct")
	}
}
