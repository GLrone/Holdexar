package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type bootstrapMock struct {
	mu                 sync.Mutex
	noFirstResults     atomic.Bool
	singleSourceDown   atomic.Bool
	uaBroken           atomic.Bool
	bundlesBroken      atomic.Bool
	countsBroken       atomic.Bool
	blockNonCN         atomic.Bool
	slowPriceBatches   atomic.Bool
	augmentedCalls     atomic.Int32
	exchangeCalls      atomic.Int32
	emptySearchCalls   atomic.Int32
	schineseProbeCalls atomic.Int32
	cnCommittedSeen    func() bool
	hitRU              atomic.Bool
	unblockCh          chan struct{}
	unblockOnce        sync.Once
	names              map[int64]string
	seedIDs            []int64
	discountIDs        []int64
	bundleID           int64
	bundleMembers      []int64
	slowDuration       time.Duration
}

func newBootstrapMock() *bootstrapMock {
	return &bootstrapMock{
		unblockCh:     make(chan struct{}),
		names:         map[int64]string{101: "AlphaOne", 102: "BravoTwo", 103: "CharlieThree", 104: "DeltaFour", 201: "EchoAlpha", 202: "FoxtrotBeta", 203: "GolfGamma", 204: "HotelDelta"},
		seedIDs:       []int64{101, 102},
		discountIDs:   []int64{103},
		bundleID:      7001,
		bundleMembers: []int64{101, 104},
		slowDuration:  450 * time.Millisecond,
	}
}

func (m *bootstrapMock) unblock() {
	m.blockNonCN.Store(false)
	m.unblockOnce.Do(func() { close(m.unblockCh) })
}

func (m *bootstrapMock) server(t *testing.T) *httptest.Server {
	t.Helper()
	now := time.Now()
	relTS := now.AddDate(0, 0, -30).Unix()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/rates/augmented":
			m.augmentedCalls.Add(1)
			http.Error(w, "augmented down", http.StatusServiceUnavailable)
		case "/rates/exchange":
			m.exchangeCalls.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"rates": map[string]float64{"USD": 0.14, "EUR": 0.13, "INR": 11.8, "RUB": 13.5, "KZT": 68.0, "UAH": 5.7, "CNY": 1.0},
			})
		case "/rates/history":
			_ = json.NewEncoder(w).Encode(map[string]any{"rates": map[string]any{}})
		case "/api/featuredcategories/":
			if m.singleSourceDown.Load() || m.noFirstResults.Load() {
				http.Error(w, "featured unavailable", http.StatusServiceUnavailable)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{})
		case "/search/results":
			q := r.URL.Query()
			if m.noFirstResults.Load() {
				if q.Get("sort_by") == "Reviews_DESC" {
					m.emptySearchCalls.Add(1)
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"items": []any{}})
				return
			}
			if q.Get("filter") == "topsellers" && m.singleSourceDown.Load() {
				http.Error(w, "topsellers unavailable", http.StatusBadGateway)
				return
			}
			var items []map[string]any
			if q.Get("specials") == "1" {
				for _, id := range m.discountIDs {
					items = append(items, map[string]any{"logo": fmt.Sprintf("https://cdn/apps/%d/cap.jpg", id)})
				}
			} else if q.Get("sort_by") == "Reviews_DESC" || q.Get("filter") == "popularnew" || q.Get("filter") == "topsellers" {
				for _, id := range m.seedIDs {
					items = append(items, map[string]any{"logo": fmt.Sprintf("https://cdn/apps/%d/cap.jpg", id)})
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"items": items})
		case "/bartervg/bundles/json/":
			if m.countsBroken.Load() {
				http.Error(w, "bartervg unavailable", http.StatusServiceUnavailable)
				return
			}
			archive := make(map[string]map[string]int, 10005)
			for i := 500000; i < 510000; i++ {
				archive[fmt.Sprintf("%d", i)] = map[string]int{"bundles": 1}
			}
			for _, id := range m.seedIDs {
				archive[fmt.Sprintf("%d", id)] = map[string]int{"bundles": 3}
			}
			for _, id := range m.bundleMembers {
				archive[fmt.Sprintf("%d", id)] = map[string]int{"bundles": 2}
			}
			_ = json.NewEncoder(w).Encode(archive)
		case "/api/appdetails":
			appid := r.URL.Query().Get("appids")
			name := "ExtraGame"
			var id int64
			_, _ = fmt.Sscanf(appid, "%d", &id)
			if n := m.names[id]; n != "" {
				name = n
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				appid: map[string]any{
					"success": true,
					"data":    map[string]any{"type": "game", "name": name},
				},
			})
		case "/IStoreBrowseService/GetItems/v1/":
			var spec struct {
				IDs []struct {
					AppID    int64 `json:"appid"`
					BundleID int64 `json:"bundleid"`
				} `json:"ids"`
				Context struct {
					Country  string `json:"country_code"`
					Language string `json:"language"`
				} `json:"context"`
				DataRequest struct {
					IncludeReviews bool `json:"include_reviews"`
				} `json:"data_request"`
			}
			if err := json.Unmarshal([]byte(r.URL.Query().Get("input_json")), &spec); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			if spec.Context.Language == "schinese" && m.schineseProbeCalls.Add(1) == 1 && m.singleSourceDown.Load() {
				http.Error(w, "schinese temp error", http.StatusBadGateway)
				return
			}
			if !spec.DataRequest.IncludeReviews && m.slowPriceBatches.Load() {
				select {
				case <-time.After(m.slowDuration):
				case <-r.Context().Done():
					return
				}
			}
			hasBundle := false
			for _, ref := range spec.IDs {
				if ref.BundleID > 0 {
					hasBundle = true
					break
				}
			}
			if hasBundle {
				if m.bundlesBroken.Load() {
					http.Error(w, "bundle upstream down", http.StatusServiceUnavailable)
					return
				}
				items := make([]map[string]any, 0, len(spec.IDs))
				for _, ref := range spec.IDs {
					bid := ref.BundleID
					if bid == 0 {
						continue
					}
					members := make([]any, 0, len(m.bundleMembers))
					for _, appid := range m.bundleMembers {
						members = append(members, float64(appid))
					}
					items = append(items, map[string]any{
						"id":              float64(bid),
						"item_type":       float64(2),
						"name":            "Alpha Bundle",
						"store_url_slug":  "Alpha_Bundle",
						"success":         float64(1),
						"visible":         true,
						"included_appids": members,
						"best_purchase_option": map[string]any{
							"final_price_in_cents":    float64(2400),
							"original_price_in_cents": float64(4800),
							"discount_pct":            float64(50),
							"bundle_discount_pct":     float64(10),
							"package_group":           "default",
						},
					})
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"response": map[string]any{"store_items": items}})
				return
			}
			if !spec.DataRequest.IncludeReviews && m.blockNonCN.Load() && !strings.EqualFold(spec.Context.Country, "CN") {
				if strings.EqualFold(spec.Context.Country, "IN") {
					m.hitRU.Store(true)
				}
				select {
				case <-m.unblockCh:
				case <-r.Context().Done():
					return
				}
			}
			if strings.EqualFold(spec.Context.Country, "UA") && m.uaBroken.Load() && !spec.DataRequest.IncludeReviews {
				http.Error(w, "ua failure", http.StatusInternalServerError)
				return
			}
			items := make([]map[string]any, 0, len(spec.IDs))
			for _, ref := range spec.IDs {
				id := ref.AppID
				name := m.names[id]
				if name == "" {
					name = "GenericTitle"
				}
				opts := []any{
					map[string]any{
						"packageid":               id * 10,
						"package_group":           "default",
						"purchase_option_name":    name,
						"final_price_in_cents":    "2900",
						"original_price_in_cents": "5800",
						"discount_pct":            "50",
					},
				}
				if id == 101 && m.bundleID > 0 {
					opts = append(opts, map[string]any{
						"bundleid":                m.bundleID,
						"purchase_option_name":    "Alpha Bundle",
						"must_purchase_as_set":    true,
						"final_price_in_cents":    "2400",
						"original_price_in_cents": "4800",
						"discount_pct":            "50",
					})
				}
				items = append(items, map[string]any{
					"appid":   id,
					"success": 1,
					"visible": true,
					"type":    0,
					"name":    name,
					"tags":    []any{map[string]any{"tagid": 19, "weight": 100}},
					"release": map[string]any{
						"steam_release_date": relTS,
						"is_coming_soon":     false,
					},
					"reviews": map[string]any{
						"summary_filtered": map[string]any{
							"review_count":     2500,
							"percent_positive": 94,
						},
					},
					"best_purchase_option": opts[0],
					"purchase_options":     opts,
				})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"response": map[string]any{"store_items": items}})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func openTestRODB(t *testing.T, dbPath string) *sql.DB {
	t.Helper()
	dsn := "file:" + filepath.ToSlash(dbPath) + "?mode=ro&_pragma=busy_timeout(5000)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func dbSummary(db *sql.DB) string {
	var b strings.Builder
	for _, q := range []struct{ label, sql string }{
		{"agent_runs", `SELECT COALESCE(json_extract(meta,'$.job'),'')||':'||status||':'||COALESCE(error_code,'') FROM agent_runs ORDER BY created_at`},
		{"price_cycles", `SELECT id||':'||status||':'||COALESCE(error,'') FROM price_cycles ORDER BY id`},
		{"crawl_jobs", `SELECT id||':'||kind||':'||status||':'||COALESCE(error,'') FROM crawl_jobs ORDER BY id`},
		{"counts", `SELECT (SELECT COUNT(*) FROM games)||'/'||(SELECT COUNT(*) FROM monitor_targets)||'/'||(SELECT COUNT(*) FROM bundles)||'/'||(SELECT COUNT(*) FROM game_current_prices)||'/'||(SELECT COUNT(*) FROM game_price_history)`},
	} {
		rows, err := db.Query(q.sql)
		if err != nil {
			fmt.Fprintf(&b, "%s err=%v\n", q.label, err)
			continue
		}
		var vals []string
		for rows.Next() {
			var s string
			_ = rows.Scan(&s)
			vals = append(vals, s)
		}
		rows.Close()
		fmt.Fprintf(&b, "%s=[%s]\n", q.label, strings.Join(vals, "; "))
	}
	return b.String()
}

func waitUntil(t *testing.T, timeout time.Duration, desc string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("timeout waiting for: %s", desc)
}

func waitUntilDiag(t *testing.T, timeout time.Duration, desc string, diag func() string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("timeout waiting for: %s\n%s", desc, diag())
}

func testDevClient(t *testing.T, addr string) (*http.Client, string) {
	t.Helper()
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar, Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true}, Timeout: 2 * time.Second}
	base := "http://" + addr + "/api/v1"
	waitUntil(t, 12*time.Second, "health 200", func() bool {
		res, err := client.Get(base + "/health")
		if err != nil {
			return false
		}
		res.Body.Close()
		return res.StatusCode == http.StatusOK
	})
	res, err := client.Get(base + "/session/dev")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("dev-session status=%d", res.StatusCode)
	}
	return client, base
}

func TestServerdBlankBootstrapFaultRecoveryAndDailyLoop(t *testing.T) {
	t.Run("EmptyDiscovery_SourceFailover_RegionFail_BundleFail_AndLoopDedup", func(t *testing.T) {
		t.Parallel()
		mock := newBootstrapMock()
		mock.noFirstResults.Store(true)
		mock.singleSourceDown.Store(true)
		mock.uaBroken.Store(true)
		mock.bundlesBroken.Store(true)
		mock.countsBroken.Store(true)
		srv := mock.server(t)

		root := t.TempDir()
		dataDir := filepath.Join(root, "data")
		dbPath := filepath.Join(dataDir, "holdexar.db")

		_, addr, _, _, _, output := startServerCmd(t, root, dataDir,
			"HOLDEXAR_TEST_UPSTREAM="+srv.URL,
			"HOLDEXAR_TEST_SCHED_FAST=1",
			"HOLDEXAR_TEST_LOOP_INTERVAL=500ms",
		)
		client, base := testDevClient(t, addr)

		waitUntilDiag(t, 12*time.Second, "db file created", output.String, func() bool {
			_, err := os.Stat(dbPath)
			return err == nil
		})
		ro := openTestRODB(t, dbPath)
		diag := func() string { return dbSummary(ro) + "\nlogs:\n" + output.String() }

		// 确认纯空白且未导入任何种子库，直连策略与四地区就绪。
		waitUntilDiag(t, 12*time.Second, "blank DB & missing seed job summary", diag, func() bool {
			var summary string
			_ = ro.QueryRow(`SELECT COALESCE(e.payload,'') FROM agent_runs r JOIN agent_events e ON e.run_id=r.id WHERE json_extract(r.meta,'$.job')='mini_seed' AND e.event_type='step.completed' ORDER BY r.created_at DESC LIMIT 1`).Scan(&summary)
			return strings.Contains(summary, "未随包提供基础资料")
		})

		var accounts int
		if err := ro.QueryRow(`SELECT COUNT(*) FROM tracked_accounts`).Scan(&accounts); err != nil || accounts != 0 {
			t.Fatalf("expected 0 accounts, got %d err=%v", accounts, err)
		}

		// 验证首次发现无结果与 FX 备用源回退：FX 通过 Exchange 成功，discovery 退避不假完成。
		waitUntilDiag(t, 15*time.Second, "initial empty discovery attempt + FX exchange failover", diag, func() bool {
			var fxDone int
			_ = ro.QueryRow(`SELECT COUNT(*) FROM agent_runs WHERE json_extract(meta,'$.job')='fx_refresh' AND status='done'`).Scan(&fxDone)
			return mock.emptySearchCalls.Load() >= 1 && fxDone >= 1 && mock.exchangeCalls.Load() >= 1
		})
		var cleanStamp int
		if err := ro.QueryRow(`SELECT COUNT(*) FROM app_settings WHERE key='discovery.last_clean'`).Scan(&cleanStamp); err != nil || cleanStamp != 0 {
			t.Fatalf("empty discovery must not stamp discovery.last_clean, got %d err=%v", cleanStamp, err)
		}

		// 验证系统就绪接口在 direct_only 下不报阻断。
		res, err := client.Get(base + "/system/readiness")
		if err != nil {
			t.Fatal(err)
		}
		var ready struct {
			SchedulerReady   bool   `json:"schedulerReady"`
			CollectionReady  bool   `json:"collectionReady"`
			AutomaticEnabled bool   `json:"automaticEnabled"`
			TransportReady   bool   `json:"transportReady"`
			Strategy         string `json:"strategy"`
		}
		_ = json.NewDecoder(res.Body).Decode(&ready)
		res.Body.Close()
		if !ready.SchedulerReady || !ready.CollectionReady || !ready.AutomaticEnabled || !ready.TransportReady || ready.Strategy != "direct_only" {
			t.Fatalf("unexpected readiness: %+v", ready)
		}

		// 恢复搜索回退路线（保持 topsellers/featured 故障 + UA 故障 + Bundle 故障），验证首轮部分完成且保桩。
		mock.noFirstResults.Store(false)
		waitUntilDiag(t, 25*time.Second, "cycle 1 partial with UA failure and bundle stub preserved", diag, func() bool {
			var partial, okRegions, uaMissing, stubPresent int
			_ = ro.QueryRow(`SELECT COUNT(*) FROM price_cycles WHERE status='partial'`).Scan(&partial)
			_ = ro.QueryRow(`SELECT COUNT(*) FROM game_current_prices WHERE appid=101 AND price_status='ok'`).Scan(&okRegions)
			_ = ro.QueryRow(`SELECT COUNT(*) FROM game_current_prices WHERE appid=101 AND region_code='UA' AND price_status='missing'`).Scan(&uaMissing)
			_ = ro.QueryRow(`SELECT COUNT(*) FROM bundles WHERE bundle_id=7001 AND updated_at IS NULL`).Scan(&stubPresent)
			return partial >= 1 && okRegions == 3 && uaMissing == 1 && stubPresent == 1
		})

		// 解除 UA、Bundle 与 Barter.vg 故障，验证自动补抓、捆绑包补全+协同游戏入列、循环2无重复写入。
		mock.uaBroken.Store(false)
		mock.bundlesBroken.Store(false)
		mock.countsBroken.Store(false)

		waitUntilDiag(t, 45*time.Second, "self-heal 4 regions, bundle enrichment, co-bundled app 104, and >=2 cycles", diag, func() bool {
			var completedCycles, allOK, bundlePrices, bundleUpdated, app104OK, barter101, barter102 int
			_ = ro.QueryRow(`SELECT COUNT(*) FROM price_cycles WHERE status='completed'`).Scan(&completedCycles)
			_ = ro.QueryRow(`SELECT COUNT(*) FROM game_current_prices WHERE appid IN (101,102,103) AND price_status='ok'`).Scan(&allOK)
			_ = ro.QueryRow(`SELECT COUNT(*) FROM bundle_region_prices WHERE bundle_id=7001`).Scan(&bundlePrices)
			_ = ro.QueryRow(`SELECT COUNT(*) FROM bundles WHERE bundle_id=7001 AND updated_at IS NOT NULL`).Scan(&bundleUpdated)
			_ = ro.QueryRow(`SELECT COUNT(*) FROM game_current_prices WHERE appid=104 AND price_status='ok'`).Scan(&app104OK)
			_ = ro.QueryRow(`SELECT COALESCE(bundle_count,0) FROM games WHERE appid=101`).Scan(&barter101)
			_ = ro.QueryRow(`SELECT COALESCE(bundle_count,0) FROM games WHERE appid=102`).Scan(&barter102)
			// 4 个默认区（cn/in/pk/ua）中 pk 南亚在捆绑包抓取时展开 pk+bd，共 5 行区域价。
			return completedCycles >= 2 && allOK == 12 && bundlePrices == 5 && bundleUpdated == 1 && app104OK == 4 && barter101 == 2 && barter102 == 3
		})

		// 验证重复循环没有产生重复历史快照。
		var histCount int
		if err := ro.QueryRow(`SELECT COUNT(*) FROM game_price_history WHERE appid IN (101,102,103,104)`).Scan(&histCount); err != nil || histCount != 16 {
			t.Fatalf("expected deduplicated 16 history rows across 4 apps x 4 regions, got %d err=%v\nlogs:\n%s", histCount, err, output.String())
		}
	})

	t.Run("MidRunCrashRestartRecovery", func(t *testing.T) {
		t.Parallel()
		mock := newBootstrapMock()
		mock.seedIDs = []int64{201, 202, 203, 204}
		mock.discountIDs = nil
		mock.bundleID = 0
		mock.blockNonCN.Store(true)
		srv := mock.server(t)

		root := t.TempDir()
		dataDir := filepath.Join(root, "data")
		dbPath := filepath.Join(dataDir, "holdexar.db")

		cmd1, addr1, _, done1, _, out1 := startServerCmd(t, root, dataDir,
			"HOLDEXAR_TEST_UPSTREAM="+srv.URL,
			"HOLDEXAR_TEST_SCHED_FAST=1",
			"HOLDEXAR_TEST_LOOP_INTERVAL=400ms",
		)
		_, _ = testDevClient(t, addr1)

		waitUntil(t, 12*time.Second, "db ready", func() bool {
			_, err := os.Stat(dbPath)
			return err == nil
		})
		ro := openTestRODB(t, dbPath)
		diag1 := func() string { return dbSummary(ro) + "\nlogs:\n" + out1.String() }

		// 等到 cn 批次已经真实入库且 ru 批次正在抓取，然后强制 Kill 进程模拟意外崩溃。
		waitUntilDiag(t, 25*time.Second, "cn committed mid-cycle while ru blocked", diag1, func() bool {
			var cnHist, runningJobs int
			_ = ro.QueryRow(`SELECT COUNT(*) FROM game_price_history WHERE region_code='CN'`).Scan(&cnHist)
			_ = ro.QueryRow(`SELECT COUNT(*) FROM crawl_jobs WHERE status='running'`).Scan(&runningJobs)
			return cnHist == 4 && runningJobs >= 1 && mock.hitRU.Load()
		})
		if err := cmd1.Process.Kill(); err != nil {
			t.Fatal(err)
		}
		<-done1
		_ = ro.Close()

		// 恢复上游连通并重启进程（指向同一数据目录）。
		mock.unblock()
		_, addr2, _, _, _, out2 := startServerCmd(t, root, dataDir,
			"HOLDEXAR_TEST_UPSTREAM="+srv.URL,
			"HOLDEXAR_TEST_SCHED_FAST=1",
			"HOLDEXAR_TEST_LOOP_INTERVAL=400ms",
		)
		_, _ = testDevClient(t, addr2)
		ro2 := openTestRODB(t, dbPath)

		waitUntil(t, 35*time.Second, "crash recovery finishes all 4 regions without duplicates", func() bool {
			var abortedJobs, okAll, completed int
			_ = ro2.QueryRow(`SELECT COUNT(*) FROM crawl_jobs WHERE error LIKE '%进程重启中断%'`).Scan(&abortedJobs)
			_ = ro2.QueryRow(`SELECT COUNT(*) FROM game_current_prices WHERE appid IN (201,202,203,204) AND price_status='ok'`).Scan(&okAll)
			_ = ro2.QueryRow(`SELECT COUNT(*) FROM price_cycles WHERE status='completed'`).Scan(&completed)
			return abortedJobs >= 1 && okAll == 16 && completed >= 1
		})

		var histCount int
		if err := ro2.QueryRow(`SELECT COUNT(*) FROM game_price_history WHERE appid IN (201,202,203,204)`).Scan(&histCount); err != nil || histCount != 16 {
			t.Fatalf("expected 16 deduplicated history rows after crash recovery, got %d err=%v\nout1:\n%s\nout2:\n%s", histCount, err, out1.String(), out2.String())
		}
	})

	t.Run("JobTimeoutAndRecovery", func(t *testing.T) {
		t.Parallel()
		mock := newBootstrapMock()
		mock.seedIDs = []int64{301}
		mock.discountIDs = nil
		mock.bundleID = 0
		mock.slowPriceBatches.Store(true)
		srv := mock.server(t)

		root := t.TempDir()
		dataDir := filepath.Join(root, "data")
		dbPath := filepath.Join(dataDir, "holdexar.db")

		_, addr, _, _, _, out := startServerCmd(t, root, dataDir,
			"HOLDEXAR_TEST_UPSTREAM="+srv.URL,
			"HOLDEXAR_TEST_SCHED_FAST=1",
			"HOLDEXAR_TEST_LOOP_INTERVAL=400ms",
			"HOLDEXAR_TEST_JOB_TIMEOUT=250ms",
		)
		_, _ = testDevClient(t, addr)
		waitUntil(t, 12*time.Second, "db ready", func() bool {
			_, err := os.Stat(dbPath)
			return err == nil
		})
		ro := openTestRODB(t, dbPath)
		diag := func() string { return dbSummary(ro) + "\nlogs:\n" + out.String() }

		waitUntilDiag(t, 25*time.Second, "job timeout recorded", diag, func() bool {
			var timedOut int
			_ = ro.QueryRow(`SELECT COUNT(*) FROM crawl_jobs WHERE status='failed' AND error LIKE '%超时%'`).Scan(&timedOut)
			return timedOut >= 1
		})

		mock.slowPriceBatches.Store(false)
		waitUntil(t, 30*time.Second, "self-heal after timeout clears", func() bool {
			var okRegions int
			_ = ro.QueryRow(`SELECT COUNT(*) FROM game_current_prices WHERE appid=301 AND price_status='ok'`).Scan(&okRegions)
			return okRegions == 4
		})
		_ = out
	})
}
