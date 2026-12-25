package rates

import (
	"context"
	"net/http"
	"testing"
	"time"
)

func TestHistoryGapsMixed(t *testing.T) {
	db, mux := newMux(t)
	overrideToday(t, "2026-10-31")
	seedHistory(t, db, []historyRow{
		{Code: "USD", FetchedAt: "2026-10-01 01:00:00.000000", Source: "backfill"},
		{Code: "USD", RateDate: "2026-10-01", Kind: "observed", Source: "frankfurter"},
		{Code: "USD", RateDate: "2026-10-03", Kind: "observed", Source: "augmentedsteam"},
		{Code: "USD", RateDate: "2026-10-02", Kind: "carried", Source: "backfill"},
		{Code: "USD", FetchedAt: "2026-10-20 04:00:00.000000", Kind: "observed", Source: "augmentedsteam"},
		{Code: "XXX", RateDate: "2026-10-01", Kind: "observed", Source: "x"},
		{Code: "EUR", RateDate: "2026-10-05", Source: "bing.currencyapi"},
		{Code: "EUR", FetchedAt: "2026-10-06 02:00:00.000000", Kind: "observed", Source: "augmentedsteam"},
	})

	rec := do(t, mux, http.MethodGet, "/api/v1/rates/history/gaps?start=2026-10-01")
	if rec.Code != http.StatusOK {
		t.Fatalf("状态码 = %d, want 200", rec.Code)
	}
	result, err := scanHistoryGaps(context.Background(), db, mustDay("2026-10-31"), "2026-10-01")
	if err != nil {
		t.Fatalf("扫描失败：%v", err)
	}
	if result.HistoryStart != "2026-10-01" || result.Horizon != "2026-10-30" {
		t.Fatalf("边界 = %s..%s", result.HistoryStart, result.Horizon)
	}
	usd := result.Currencies["USD"]
	if usd.Missing != 26 || usd.Carried != 1 || usd.First != "2026-10-02" || usd.Last != "2026-10-30" {
		t.Fatalf("USD = %+v", usd)
	}
	eur := result.Currencies["EUR"]
	if eur.Missing != 28 || eur.Carried != 1 || eur.First != "2026-10-01" || eur.Last != "2026-10-30" {
		t.Fatalf("EUR = %+v", eur)
	}
	if _, hasInvalid := result.Currencies["XXX"]; hasInvalid {
		t.Fatalf("不应包含非白名单币种 XXX")
	}
	if result.TotalDays != 30 || len(result.Windows) != 1 || result.Windows[0].Start != "2026-10-01" || result.Windows[0].End != "2026-10-30" {
		t.Fatalf("窗口 = %+v, totalDays=%d", result.Windows, result.TotalDays)
	}
}

func mustDay(s string) time.Time {
	t, _ := time.Parse("2006-01-02", s)
	return t
}

func TestScanGapsBootstrapAndExistingRecentRows(t *testing.T) {
	cases := []struct {
		name       string
		seedRecent bool
		seedX      bool
	}{
		{"空库", false, false},
		{"仅白名单外行", false, true},
		{"已有近期行仍从默认2010回补", true, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			db, _ := newMux(t)
			if tc.seedX {
				seedHistory(t, db, []historyRow{
					{Code: "XXX", RateDate: "2026-10-01", Kind: "observed", Source: "x"},
				})
			}
			if tc.seedRecent {
				seedHistory(t, db, []historyRow{
					{Code: "USD", RateDate: "2026-10-30", Kind: "observed", Source: "augmentedsteam"},
				})
			}
			today, _ := time.Parse("2006-01-02", "2026-10-31")
			result, err := scanHistoryGaps(context.Background(), db, today, "")
			if err != nil {
				t.Fatalf("扫描失败：%v", err)
			}
			if result.HistoryStart != defaultHistoryStart || defaultHistoryStart != "2010-01-01" {
				t.Fatalf("默认起始日 = %s, want 2010-01-01", result.HistoryStart)
			}
			spanDays := diffDays(defaultHistoryStart, "2026-10-30") + 1
			if len(result.Currencies) != len(allowedCurrencies) {
				t.Fatalf("币种数 = %d, want %d", len(result.Currencies), len(allowedCurrencies))
			}
			if len(allowedCurrencies) != 39 {
				t.Fatalf("白名单应为 39 币, got %d", len(allowedCurrencies))
			}
			usd := result.Currencies["USD"]
			wantLast := "2026-10-30"
			wantMissing := spanDays
			if tc.seedRecent {
				wantLast = "2026-10-29"
				wantMissing = spanDays - 1
			}
			if usd.First != defaultHistoryStart || usd.Last != wantLast {
				t.Fatalf("USD 首末日 = %s..%s, want %s..%s", usd.First, usd.Last, defaultHistoryStart, wantLast)
			}
			if usd.Missing != wantMissing || usd.Carried != 0 {
				t.Fatalf("USD 缺行/延续 = %d/%d, want %d/0", usd.Missing, usd.Carried, wantMissing)
			}
			if result.TotalDays != spanDays {
				t.Fatalf("totalDays = %d, want %d", result.TotalDays, spanDays)
			}
			if result.Horizon != "2026-10-30" {
				t.Fatalf("horizon = %s", result.Horizon)
			}
			wantWindows := (spanDays + maxWindowDays - 1) / maxWindowDays
			if len(result.Windows) != wantWindows {
				t.Fatalf("窗口数 = %d, want %d", len(result.Windows), wantWindows)
			}
			if result.Windows[0].Start != defaultHistoryStart {
				t.Fatalf("首窗起点 = %s", result.Windows[0].Start)
			}
			last := result.Windows[len(result.Windows)-1]
			if last.End != "2026-10-30" {
				t.Fatalf("末窗终点 = %s", last.End)
			}
			covered := 0
			for i, win := range result.Windows {
				if win.Days > maxWindowDays {
					t.Fatalf("窗口 %d 超上限：%d 天", i, win.Days)
				}
				if win.Days != diffDays(win.Start, win.End)+1 {
					t.Fatalf("窗口 %d 天数与起止不符", i)
				}
				if i > 0 && result.Windows[i-1].End != addDays(win.Start, -1) {
					t.Fatalf("窗口 %d 与前窗不衔接", i)
				}
				covered += win.Days
			}
			if covered != spanDays {
				t.Fatalf("窗口覆盖 %d 天, want %d", covered, spanDays)
			}
		})
	}
}

func TestScanGapsNoPendingWhenCoveredByHistoryProvider(t *testing.T) {
	db, mux := newMux(t)
	overrideToday(t, "2026-10-31")
	rows := make([]historyRow, 0, 30)
	for d := 1; d <= 30; d++ {
		rows = append(rows, historyRow{
			Code: "USD", RateDate: day202610(d), Kind: "derived", Source: historySource,
		})
	}
	seedHistory(t, db, rows)
	rec := do(t, mux, http.MethodGet, "/api/v1/rates/history/gaps?start=2026-10-01")
	if rec.Code != http.StatusOK {
		t.Fatalf("状态码 = %d, want 200", rec.Code)
	}
	want := `{"currencies":{},"windows":[],"totalDays":0,"totalPairs":0,"horizon":"2026-10-30","historyStart":"2026-10-01"}`
	if got := rec.Body.String(); got != want {
		t.Fatalf("响应体 = %s", got)
	}
}

func day202610(d int) string {
	if d < 10 {
		return "2026-10-0" + string(rune('0'+d))
	}
	return "2026-10-" + string(rune('0'+d/10)) + string(rune('0'+d%10))
}

func TestHistoryGapsCustomStartValidation(t *testing.T) {
	db, mux := newMux(t)
	overrideToday(t, "2026-10-31")
	if _, err := db.Exec(`INSERT INTO app_settings(key, value_json) VALUES('fx.history_start', '"2012-01-01"')`); err != nil {
		t.Fatal(err)
	}
	rec := do(t, mux, http.MethodGet, "/api/v1/rates/history/gaps")
	if rec.Code != http.StatusOK {
		t.Fatalf("状态码 = %d, want 200", rec.Code)
	}
	if !contains(rec.Body.String(), `"historyStart":"2012-01-01"`) {
		t.Fatalf("未读取已持久化的起始日期：%s", rec.Body.String())
	}
	if bad := do(t, mux, http.MethodGet, "/api/v1/rates/history/gaps?start=1990-01-01"); bad.Code != http.StatusUnprocessableEntity {
		t.Fatalf("过早日期状态码 = %d, want 422", bad.Code)
	}
	if bad := do(t, mux, http.MethodGet, "/api/v1/rates/history/gaps?start=2026-10-31"); bad.Code != http.StatusUnprocessableEntity {
		t.Fatalf("晚于昨天状态码 = %d, want 422", bad.Code)
	}
	if bad := do(t, mux, http.MethodGet, "/api/v1/rates/history/gaps?start=not-a-date"); bad.Code != http.StatusUnprocessableEntity {
		t.Fatalf("非法格式状态码 = %d, want 422", bad.Code)
	}
	yearOnly := do(t, mux, http.MethodGet, "/api/v1/rates/history/gaps?start=2015")
	if yearOnly.Code != http.StatusOK || !contains(yearOnly.Body.String(), `"historyStart":"2015-01-01"`) {
		t.Fatalf("年份缩写解析失败：%d %s", yearOnly.Code, yearOnly.Body.String())
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

func TestHistoryGapsMethodFallback(t *testing.T) {
	_, mux := newMux(t)
	rec := do(t, mux, http.MethodPost, "/api/v1/rates/history/gaps")
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("状态码 = %d, want 405", rec.Code)
	}
}

func TestEnsureHistoryStartWidensWithoutShrinking(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.FixedZone("Beijing", 8*3600))
	s, db := serviceFixture(t, ServiceOptions{Now: func() time.Time { return now }})
	if _, err := db.Exec(`INSERT INTO app_settings(key, value_json) VALUES('fx.history_start', '"2020-01-01"')`); err != nil {
		t.Fatal(err)
	}
	got, err := s.EnsureHistoryStart(ctx, "2017-01-01")
	if err != nil || got != "2017-01-01" {
		t.Fatalf("expected widen to 2017-01-01, got (%q, %v)", got, err)
	}
	if _, err := db.Exec(`UPDATE app_settings SET value_json='"2010-01-01"' WHERE key='fx.history_start'`); err != nil {
		t.Fatal(err)
	}
	got, err = s.EnsureHistoryStart(ctx, "2017-01-01")
	if err != nil || got != "2010-01-01" {
		t.Fatalf("expected keep earlier 2010-01-01, got (%q, %v)", got, err)
	}
}
