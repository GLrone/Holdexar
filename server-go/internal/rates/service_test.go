package rates

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"holdexar/server-go/internal/crawler/dbwriter"
	"holdexar/server-go/internal/store"
)

func serviceFixture(t *testing.T, opts ServiceOptions) (*Service, *sql.DB) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "holdexar.db")
	db, e := store.Open(path)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { db.Close() })
	if e = store.InitializeFreshDatabase(context.Background(), db); e != nil {
		t.Fatal(e)
	}
	return NewService(db, store.NewWriteGate(db, path), opts), db
}

func TestRefreshAtomicRatesCurrentPricesAndSnapshots(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 11, 6, 9, 0, 0, 0, time.FixedZone("Beijing", 8*3600))
	s, db := serviceFixture(t, ServiceOptions{Now: func() time.Time { return now }, Fetch: func(context.Context, string, time.Duration) ([]byte, error) {
		return []byte(`{"USD":{"CNY":7},"EUR":8,"JPY":0.05,"CNY":9,"TRY":0.2,"XXX":42}`), nil
	}})
	name, kind, region, currency := "test", "GAME", "US", "USD"
	price, sub := int64(1000), int64(39)
	writer := dbwriter.NewWriter(db, s.Gate)
	if _, e := writer.UpsertTaskBatch(ctx, []dbwriter.BatchEntry{{Game: dbwriter.GameData{AppID: 220, Name: &name, Type: &kind}, Prices: []dbwriter.PriceRow{{AppID: 220, RegionCode: &region, Currency: &currency, Price: &price, OriginalPrice: &price, SubID: &sub}}}}); e != nil {
		t.Fatal(e)
	}
	if _, e := db.Exec(`UPDATE game_current_prices SET cny_fen=1; UPDATE game_price_history SET cny_fen=1234; INSERT INTO fx_rates(currency_code,rate_to_cny) VALUES('XXX',2);`); e != nil {
		t.Fatal(e)
	}
	result, e := s.Refresh(ctx)
	if e != nil {
		t.Fatal(e)
	}
	if result["count"] != 5 || result["source"] != "augmentedsteam" {
		t.Fatal(result)
	}
	var rate float64
	var current, history, minimum, extra int
	if e = db.QueryRow("SELECT rate_to_cny FROM fx_rates WHERE currency_code='USD'").Scan(&rate); e != nil {
		t.Fatal(e)
	}
	_ = db.QueryRow("SELECT cny_fen FROM game_current_prices WHERE appid=220").Scan(&current)
	_ = db.QueryRow("SELECT cny_fen FROM game_price_history WHERE appid=220").Scan(&history)
	_ = db.QueryRow("SELECT min_cny_fen FROM games WHERE appid=220").Scan(&minimum)
	_ = db.QueryRow("SELECT count(*) FROM fx_rates WHERE currency_code='XXX'").Scan(&extra)
	if rate != 7 || current != 7000 || minimum != 7000 || history != 1234 || extra != 0 {
		t.Fatalf("rate=%v current=%d min=%d history=%d extra=%d", rate, current, minimum, history, extra)
	}
	if _, e = s.Refresh(ctx); e != nil {
		t.Fatal(e)
	}
	var daily int
	_ = db.QueryRow("SELECT count(*) FROM fx_rate_history WHERE currency_code='USD' AND rate_date='2026-11-06'").Scan(&daily)
	if daily != 1 {
		t.Fatalf("daily=%d", daily)
	}
	if _, e = db.Exec(`CREATE TRIGGER reject_derived BEFORE UPDATE ON games BEGIN SELECT RAISE(ABORT,'controlled failure'); END`); e != nil {
		t.Fatal(e)
	}
	s.opts.Fetch = func(context.Context, string, time.Duration) ([]byte, error) {
		return []byte(`{"USD":9,"EUR":8,"JPY":0.05,"CNY":1,"TRY":0.2}`), nil
	}
	if _, e = s.Refresh(ctx); e == nil {
		t.Fatal("derivation failure accepted")
	}
	_ = db.QueryRow("SELECT rate_to_cny FROM fx_rates WHERE currency_code='USD'").Scan(&rate)
	if rate != 7 {
		t.Fatalf("half refreshed rate=%v", rate)
	}
}

func TestRefreshBundleCacheUsesEnabledRegions(t *testing.T) {
	ctx := t.Context()
	s, db := serviceFixture(t, ServiceOptions{Fetch: func(context.Context, string, time.Duration) ([]byte, error) {
		return []byte(`{"USD":7,"EUR":8,"JPY":0.05,"CNY":1,"TRY":0.2}`), nil
	}})
	if _, err := db.Exec(`UPDATE crawl_regions SET enabled=(code IN ('cn','us'));
		INSERT INTO bundles(bundle_id,name,must_purchase_as_set,item_kind,is_lowest,view_count) VALUES(110,'Fixture',0,0,0,0);
		INSERT INTO bundle_region_prices(bundle_id,region_code,currency,price,discount_percent,bundle_base_discount,price_status,app_ids) VALUES
			(110,'CN','CNY',1000,0,0,'ok','[220]'),(110,'US','USD',100,0,0,'ok','[220]'),(110,'JP','JPY',20,0,0,'ok','[220]')`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	var minimum int
	if err := db.QueryRow("SELECT min_cny_fen FROM bundles WHERE bundle_id=110").Scan(&minimum); err != nil || minimum != 700 {
		t.Fatalf("bundle minimum=%d, err=%v", minimum, err)
	}
}

func TestRefreshResumesBundleCacheAfterCommittedRateChange(t *testing.T) {
	ctx := t.Context()
	fetches := 0
	s, db := serviceFixture(t, ServiceOptions{Fetch: func(context.Context, string, time.Duration) ([]byte, error) {
		fetches++
		return []byte(`{"USD":7,"EUR":8,"JPY":0.05,"CNY":1,"TRY":0.2}`), nil
	}})
	if _, err := db.Exec(`UPDATE crawl_regions SET enabled=(code IN ('cn','us'));
		WITH RECURSIVE ids(n) AS (VALUES(1) UNION ALL SELECT n+1 FROM ids WHERE n<129)
		INSERT INTO bundles(bundle_id,name,must_purchase_as_set,item_kind,is_lowest,view_count)
		SELECT n,'Fixture',0,0,0,0 FROM ids;
		INSERT INTO bundle_region_prices(bundle_id,region_code,currency,price,discount_percent,bundle_base_discount,price_status)
		SELECT bundle_id,'US','USD',100,0,0,'ok' FROM bundles;
		CREATE TRIGGER reject_last_cache BEFORE UPDATE ON bundles WHEN NEW.bundle_id=129
		BEGIN SELECT RAISE(ABORT,'fixture stopped second batch'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Refresh(ctx); err == nil {
		t.Fatal("partial cache refresh reported success")
	}
	var first, last, pending int
	query := `SELECT (SELECT COUNT(*) FROM bundles WHERE bundle_id<=128 AND min_cny_fen=700),
		(SELECT COUNT(*) FROM bundles WHERE bundle_id=129 AND min_cny_fen=700),
		(SELECT COUNT(*) FROM app_settings WHERE key=?)`
	if err := db.QueryRow(query, bundleCachePendingKey).Scan(&first, &last, &pending); err != nil || first != 128 || last != 0 || pending != 1 {
		t.Fatalf("interrupted refresh: first=%d last=%d pending=%d err=%v", first, last, pending, err)
	}
	if _, err := db.Exec("DROP TRIGGER reject_last_cache"); err != nil {
		t.Fatal(err)
	}
	restarted := NewService(db, s.Gate, s.opts)
	if changed, err := restarted.RefreshIfStale(ctx); err != nil || changed || fetches != 1 {
		t.Fatalf("resuming fresh rates should need no source: changed=%v fetches=%d err=%v", changed, fetches, err)
	}
	if err := db.QueryRow(query, bundleCachePendingKey).Scan(&first, &last, &pending); err != nil || first != 128 || last != 1 || pending != 0 {
		t.Fatalf("resumed refresh: first=%d last=%d pending=%d err=%v", first, last, pending, err)
	}
}

func TestCurrentFallbackStalenessAndDisabledAutomaticRefresh(t *testing.T) {
	calls := []string{}
	now := time.Date(2026, 11, 6, 9, 0, 0, 0, time.UTC)
	s, db := serviceFixture(t, ServiceOptions{Now: func() time.Time { return now }, Fetch: func(_ context.Context, url string, _ time.Duration) ([]byte, error) {
		calls = append(calls, url)
		if url == AugmentedURL {
			return nil, errors.New("unavailable")
		}
		return []byte(`{"rates":{"USD":0.125,"EUR":0.1,"CNY":1}}`), nil
	}})
	if changed, e := s.RefreshIfStale(context.Background()); e != nil || !changed {
		t.Fatalf("changed=%v err=%v", changed, e)
	}
	if len(calls) != 3 {
		t.Fatalf("expected two primary attempts then fallback: %v", calls)
	}
	if changed, e := s.RefreshIfStale(context.Background()); e != nil || changed {
		t.Fatalf("fresh=%v err=%v", changed, e)
	}
	if _, e := db.Exec(`UPDATE fx_rates SET fetched_at='2000-01-01';INSERT INTO app_settings(key,value_json) VALUES('crawl.auto_refresh_rates','false')`); e != nil {
		t.Fatal(e)
	}
	if changed, e := s.RefreshIfStale(context.Background()); e != nil || changed || len(calls) != 3 {
		t.Fatalf("disabled changed=%v calls=%v err=%v", changed, calls, e)
	}
	if _, e := s.Refresh(context.Background()); e != nil {
		t.Fatal("manual must work while automatic disabled", e)
	}
}

func TestHistoricalRepairProtectsObservedAndRevaluesOnlyTouchedDays(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 11, 6, 9, 0, 0, 0, time.UTC)
	var touched map[string][]string
	s, db := serviceFixture(t, ServiceOptions{Now: func() time.Time { return now }, Fetch: func(context.Context, string, time.Duration) ([]byte, error) {
		return []byte(`[{"date":"2026-11-03","quote":"CNY","rate":7},{"date":"2026-11-03","quote":"EUR","rate":0.875},{"date":"2026-11-04","quote":"CNY","rate":7.1},{"date":"2026-11-04","quote":"EUR","rate":0.8875}]`), nil
	}, Revalue: func(_ context.Context, _ *sql.Conn, t map[string][]string) (map[string]int, error) {
		touched = t
		return map[string]int{"bills": 1, "transactions": 2}, nil
	}})
	if _, e := db.Exec(`INSERT INTO fx_rate_history(currency_code,rate_date,rate_to_cny,source_kind,source) VALUES('USD','2026-11-03',9,'observed','augmentedsteam'),('USD','2026-11-04',9,'carried','carry'),('USD','2026-11-05',9,'observed','augmentedsteam'),('EUR','2026-11-03',9,'observed','bing.currencyapi'),('EUR','2026-11-05',8,'derived','frankfurter.v2')`); e != nil {
		t.Fatal(e)
	}
	maxWindows := 1
	result, e := s.Repair(ctx, false, &maxWindows, "2026-11-03")
	if e != nil {
		t.Fatal(e)
	}
	if result["status"] != "ok" || result["requests"] != 1 || result["historyStart"] != "2026-11-03" {
		t.Fatal(result)
	}
	var rate float64
	_ = db.QueryRow("SELECT rate_to_cny FROM fx_rate_history WHERE currency_code='USD' AND rate_date='2026-11-03'").Scan(&rate)
	if rate != 9 {
		t.Fatalf("observed was replaced=%v", rate)
	}
	_ = db.QueryRow("SELECT rate_to_cny FROM fx_rate_history WHERE currency_code='USD' AND rate_date='2026-11-04'").Scan(&rate)
	if rate != 7.1 || len(touched["USD"]) != 1 || touched["USD"][0] != "2026-11-04" {
		t.Fatalf("rate=%v touched=%v", rate, touched)
	}
	_ = db.QueryRow("SELECT rate_to_cny FROM fx_rate_history WHERE currency_code='EUR' AND rate_date='2026-11-03'").Scan(&rate)
	if rate != 8 {
		t.Fatalf("cross rate=%v", rate)
	}
}

func TestRepairBackfillsEarlierThanRecentRowsAndPersistsCustomStart(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 11, 6, 9, 0, 0, 0, time.UTC)
	var fetchedURLs []string
	s, db := serviceFixture(t, ServiceOptions{Now: func() time.Time { return now }, Fetch: func(_ context.Context, addr string, _ time.Duration) ([]byte, error) {
		fetchedURLs = append(fetchedURLs, addr)
		return []byte(`[{"date":"2026-11-01","quote":"CNY","rate":7.2},{"date":"2026-11-02","quote":"CNY","rate":7.21},{"date":"2026-11-03","quote":"CNY","rate":7.22},{"date":"2026-11-04","quote":"CNY","rate":7.23}]`), nil
	}})
	if _, e := db.Exec(`INSERT INTO fx_rate_history(currency_code,rate_date,rate_to_cny,source_kind,source) VALUES('USD','2026-11-05',7.1,'observed','augmentedsteam')`); e != nil {
		t.Fatal(e)
	}
	res, err := s.Repair(ctx, false, nil, "2026-11-01")
	if err != nil {
		t.Fatal(err)
	}
	if res["status"] != "ok" || res["historyStart"] != "2026-11-01" || res["requests"] != 1 || len(fetchedURLs) != 1 {
		t.Fatalf("unexpected repair result: %v urls=%v", res, fetchedURLs)
	}
	var savedStart string
	if err := db.QueryRow("SELECT value_json FROM app_settings WHERE key=?", historyStartKey).Scan(&savedStart); err != nil || savedStart != `"2026-11-01"` {
		t.Fatalf("persisted start=%q err=%v", savedStart, err)
	}
	var rate float64
	if err := db.QueryRow("SELECT rate_to_cny FROM fx_rate_history WHERE currency_code='USD' AND rate_date='2026-11-01'").Scan(&rate); err != nil || rate != 7.2 {
		t.Fatalf("backfilled earlier row=%v err=%v", rate, err)
	}
	// 第二次触发：历史源已覆写的日期不再重复拉取
	if _, e := db.Exec(`INSERT INTO fx_rate_history(currency_code,rate_date,rate_to_cny,source_kind,source) VALUES('CNY','2026-11-05',1,'derived','frankfurter.v2')`); e != nil {
		t.Fatal(e)
	}
	res2, err := s.Repair(ctx, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res2["status"] != "no_gaps" || res2["requests"] != 0 || res2["historyStart"] != "2026-11-01" {
		t.Fatalf("expected no_gaps on second run, got %v", res2)
	}
}
