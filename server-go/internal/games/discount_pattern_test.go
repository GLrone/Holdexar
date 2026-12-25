package games

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"holdexar/server-go/internal/timeutil"
)

func TestDiscountAdviceEvidence(t *testing.T) {
	now := time.Date(2027, 1, 20, 12, 0, 0, 0, timeutil.Beijing)
	for _, tc := range []struct {
		name   string
		price  int64
		sale   bool
		rounds int
		median float64
		want   string
	}{
		{"matches", 10000, true, 3, 30, "buyLow"},
		{"new low", 9900, true, 2, 0, "buyLow"},
		{"one sale", 10000, true, 1, 0, "limited"},
		{"regular", 17000, false, 2, 0, "waitSale"},
		{"rare near low", 10500, true, 3, 60, "buyNear"},
		{"frequent near low", 10500, true, 4, 20, "waitFrequent"},
		{"rare overpriced", 10501, true, 3, 90, "waitLow"},
		{"unknown interval", 10200, true, 2, 0, "waitLow"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var discount int64
			if tc.sale {
				discount = 50
			}
			current := historyRowRead{price: &tc.price, discount: &discount, snapshotAt: timeutil.FormatMicro(now)}
			p := discountPattern{Currency: "CNY", OnSale: tc.sale, MedianDays: tc.median}
			if got := p.advice(current, 10000, tc.rounds, now); got != tc.want || (tc.price > 10000 && p.AboveLow != FormatMinorUnits(tc.price-10000, "CNY")) {
				t.Fatalf("%s %+v", got, p)
			}
			if p.advice(current, 10000, tc.rounds, now.Add(13*time.Hour)) != "refresh" {
				t.Fatal("stale recommendation")
			}
			current.failed = true
			if p.advice(current, 10000, tc.rounds, now) != "refresh" {
				t.Fatal("failed refresh")
			}
			current.failed = false
			end := now.Unix()
			p.EndsAt = &end
			if p.advice(current, 10000, tc.rounds, now) != "refresh" {
				t.Fatal("expired recommendation")
			}
		})
	}
}

func TestHistoryDiscountPattern(t *testing.T) {
	db := openHistoryFixture(t)
	_, err := db.Exec(`UPDATE game_current_prices SET price=9000,discount_percent=40,discount_end_ts=1800000000 WHERE appid=872410;
	INSERT INTO game_price_history
	(appid,region_code,currency,price,discount_percent,sub_id,is_gold,is_bundle,price_status,cny_fen,snapshot_at,source,product_unknown)
	VALUES
	(872410,'CN','CNY',8000,50,111,0,0,'ok',8000,'2025-03-01 00:00:00','steam',0),
	(872410,'CN','CNY',9000,40,111,0,0,'ok',9000,'2026-01-10 23:00:00','steam',0),
	(872410,'CN','CNY',9000,40,111,0,0,'ok',8600,'2026-01-11 00:00:00','community',0),
	(872410,'CN','CNY',8000,50,111,0,0,'ok',8000,'2026-02-10 00:00:00','steam',0),
	(872410,'CN','USD',500,50,111,0,0,'ok',3000,'2026-03-10 00:00:00','steam',0),
	(872410,'CN','CNY',3000,80,111,0,1,'ok',3000,'2026-03-12 00:00:00','steam',0),
	(872410,'CN','CNY',7000,60,111,0,0,'ok',7000,'2026-04-01 00:00:00','community',1),
	(872410,'CN','CNY',2000,90,111,0,0,'ok',2000,'2026-04-06 00:00:00','steam',0)`)
	if err != nil {
		t.Fatal(err)
	}
	_, resp := historyGet(t, db, nil, "region=cn")
	p := resp.DiscountPattern
	if p == nil || !slices.Equal(p.Dates, []string{"2026-01-10", "2026-02-10", "2026-04-03"}) ||
		p.MedianDays != 41.5 || p.Price != "¥90.00" || p.Lowest != "¥80.00" || !p.OnSale || p.AsOf != "2026-04-03" {
		t.Fatalf("pattern=%+v", p)
	}
	mux := http.NewServeMux()
	Register(mux, db, nil, Options{})
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("POST", "/api/v1/games/discount-patterns", strings.NewReader(`{"appids":[872410,872410,999]}`)))
	var batch map[int64]discountPattern
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &batch) != nil || len(batch) != 1 {
		t.Fatalf("batch: %d %s", rec.Code, rec.Body.String())
	}
	summary := batch[872410]
	if !slices.Equal(summary.Dates, p.Dates) || summary.MedianDays != p.MedianDays || summary.EndsAt == nil || *summary.EndsAt != 1800000000 || p.Advice == "" || summary.Advice != p.Advice {
		t.Fatalf("batch differs from history: %+v", summary)
	}
	_, unknown := historyGet(t, db, nil, "product=unknown")
	if unknown.DiscountPattern != nil {
		t.Fatal("unknown product should not be compared")
	}
	if _, err = db.Exec(`UPDATE game_price_history SET discount_percent=30 WHERE sub_id=222`); err != nil {
		t.Fatal(err)
	}
	_, other := historyGet(t, db, nil, "subId=222")
	if o := other.DiscountPattern; o == nil || o.Price != "¥259.00" || o.AsOf != "2026-03-02" || len(o.Dates) != 1 || o.MedianDays != 0 || o.Advice != "historical" {
		t.Fatalf("other edition=%+v", o)
	}
	if _, err = db.Exec(`UPDATE game_current_prices SET price=15000,discount_percent=0`); err != nil {
		t.Fatal(err)
	}
	_, regular := historyGet(t, db, nil, "")
	if r := regular.DiscountPattern; r == nil || r.OnSale || r.Price != "¥80.00" || !slices.Equal(r.Dates, []string{"2026-02-10"}) {
		t.Fatalf("regular price=%+v", r)
	}
	if _, err = db.Exec(`UPDATE game_current_prices SET price=0,discount_percent=100`); err != nil {
		t.Fatal(err)
	}
	if _, free := historyGet(t, db, nil, ""); free.DiscountPattern != nil {
		t.Fatal("free offer cannot be compared with paid sales")
	}
}
