package wishlist

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestGroupRegionalQuotesHTTP(t *testing.T) {
	p, db := poolFixture(t)
	ctx := t.Context()
	p.Now = func() time.Time { return time.Unix(1900000000, 0) }
	s := NewService(ctx, p, ServiceOptions{})
	defer s.Close(ctx)
	mux := http.NewServeMux()
	s.Register(mux)
	server := httptest.NewServer(mux)
	defer server.Close()
	_, err := db.Exec(`
INSERT INTO tracked_accounts(steamid,created_at) VALUES ('main','2026-01-01'),('other','2026-01-02');
INSERT INTO wishlist_items(steamid,appid,active,owned,manual,wishlisted,manual_pool,excluded,board_pool) VALUES
 ('main',1,1,1,0,0,0,0,0),('other',3,1,1,0,0,0,0,0);
INSERT INTO family_groups(steamid,family_groupid,fetch_ok,member_count,updated_at) VALUES ('main','here',1,2,'2026-01-01');
INSERT INTO family_library_snapshots(appid,family_groupid,owners_json,time_acquired,presence,excluded,updated_at) VALUES
 (2,'here','["relative"]',0,0,0,'2026-01-01'),(3,'here','["relative"]',0,0,1,'2026-01-01');
INSERT INTO game_current_prices(appid,region_code,price,discount_percent,currency,price_status,fail_count,sub_id,discount_end_ts,attempt_outcome) VALUES
 (1,'CN',7400,0,'CNY','ok',0,14,NULL,'success'),
 (2,'CN',1200,20,'CNY','ok',0,15,1900000050,'success'),
 (3,'CN',1200,20,'CNY','ok',0,15,1900000050,'success'),
 (4,'CN',100,10,'CNY','ok',0,16,1900000001,'success'),
 (5,'CN',990,20,'CNY','ok',0,17,1900000000,'success'),
 (6,'CN',850,0,'USD','ok',0,18,NULL,'success'),
 (7,'CN',175,0,'CNY','locked',0,19,NULL,'success'),
 (8,'CN',9900,0,'CNY','ok',0,NULL,NULL,'success'),
 (9,'CN',500,0,'CNY','ok',1,23,NULL,'failed'),
 (10,'CN',0,0,'CNY','ok',0,24,NULL,'success'),
 (2,'US',699,0,'USD','ok',0,15,NULL,'success'),
 (3,'US',899,0,'USD','ok',0,155,NULL,'success');`)
	if err != nil {
		t.Fatal(err)
	}
	read := func(body string, want int) groupQuotes {
		t.Helper()
		resp, err := server.Client().Post(server.URL+"/api/v1/pool/group-quotes", "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != want {
			t.Fatalf("status=%d, want %d", resp.StatusCode, want)
		}
		var result groupQuotes
		if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	const req = `{"region":"cn","appids":[1,2,3,3,4,5,6,7,8,9,10,11]}`
	if got := read(req, 200); got.PrimaryBound || len(got.Items) != 11 || got.Items[3].Status != "priced" {
		t.Fatalf("unbound: %+v", got)
	}
	if _, err = db.Exec(`INSERT INTO steam_accounts(steam_id,cookies,persona_name,avatar_url,is_active,is_online,in_game,bound_at,wallet_error,wallet_backoff_level,wallet_fail_streak,wallet_frozen)
 VALUES('main','','','',0,0,'','2026-01-01','',0,0,0),('other','','','',1,0,'','2026-01-02','',0,0,0)`); err != nil {
		t.Fatal(err)
	}
	cn := read(req, 200)
	if !cn.PrimaryBound || cn.Currency != "CNY" || len(cn.Items) != 11 || cn.Items[0].AppID != 4 || cn.Items[1].AppID != 2 || cn.Items[2].AppID != 3 {
		t.Fatalf("deadline order or scope: %+v", cn)
	}
	status := map[int64]string{1: "owned", 2: "priced", 3: "priced", 4: "priced", 5: "expired", 6: "missing", 7: "unavailable", 8: "unknown", 9: "missing", 10: "free", 11: "missing"}
	for _, item := range cn.Items {
		if item.Status != status[item.AppID] || item.Family != (item.AppID == 2) || (item.Status != "priced" && (item.Price != 0 || item.SubID != 0)) {
			t.Fatalf("quote: %+v", item)
		}
	}
	if cn.Items[1].SubID != 15 || cn.Items[2].SubID != 15 || cn.Items[1].Price != 1200 || cn.Items[1].EndTs != 1900000050 {
		t.Fatal(cn)
	}
	us := read(`{"region":"US","appids":[2,3,4]}`, 200)
	if us.Currency != "USD" || len(us.Items) != 3 || us.Items[0].Price != 699 || us.Items[1].SubID != 155 || us.Items[2].Status != "missing" {
		t.Fatal(us)
	}
	t.Logf("CN=%+v US=%+v", cn, us)
	read(`{"region":"bad","appids":[1]}`, 400)
	read(`{"region":"cn","appids":[-1]}`, 400)
	read(`{"region":"cn","appids":"1"}`, 422)
	read(`{"region":"cn","appids":[1],"selected":[2]}`, 400)
	if got := read(`{"region":"US","appids":[1,2,3,4,5],"selected":[1,2,3,4,5]}`, 200).Totals[0]; got.Amount != 1598 || got.Excluded != 2 || got.Count != 2 || got.Family != 1 || got.Best || got.Original != nil || got.Saved != nil {
		t.Fatal(got)
	}
	if _, err = db.Exec(`
INSERT INTO fx_rates(currency_code,rate_to_cny) VALUES('USD',6.25),('JPY',0.05),('HKD',0.9);
UPDATE game_current_prices SET original_price=CASE sub_id WHEN 15 THEN 1500 WHEN 16 THEN 130 END WHERE region_code='CN';
UPDATE game_current_prices SET sub_id=15,price=180,original_price=225 WHERE region_code='US';
INSERT INTO game_current_prices(appid,region_code,price,original_price,discount_percent,currency,price_status,fail_count,sub_id,discount_end_ts,attempt_outcome) VALUES
 (4,'US',20,40,50,'USD','ok',0,16,1900000040,'success'),
 (2,'JP',100,120,0,'JPY','ok',0,15,NULL,'success'),
 (3,'JP',100,120,0,'JPY','ok',0,15,NULL,'success'),
 (4,'JP',200,220,0,'JPY','ok',0,17,NULL,'success'),
 (2,'HK',100,120,0,'HKD','ok',0,15,NULL,'success'),
 (2,'BR',3,3,0,'BRL','ok',0,15,NULL,'success'),
 (3,'BR',3,3,0,'BRL','ok',0,15,NULL,'success'),
 (4,'BR',5,5,0,'BRL','ok',0,16,NULL,'success')`); err != nil {
		t.Fatal(err)
	}
	const basket = `{"region":"CN","appids":[1,2,3,4,5,6,7],"selected":[1,2,3,3,4]}`
	got := read(basket, 200)
	if len(got.Totals) != 5 || got.Totals[0].Region != "cn" || got.Totals[1].Region != "us" || !got.Items[2].Duplicate || got.EndTs != 1900000001 {
		t.Fatal(got)
	}
	base, best := got.Totals[0], got.Totals[1]
	if base.Count != 2 || base.Amount != 1300 || base.Original == nil || *base.Original != 1630 || base.Saved == nil || *base.Saved != 330 || base.CNYFen == nil || *base.CNYFen != 1300 || base.Best || base.Family != 1 || base.Excluded != 0 || base.Duplicates != 1 {
		t.Fatal(base)
	}
	if !best.Best || best.Amount != 200 || best.CNYFen == nil || *best.CNYFen != 1250 || best.SavingFen == nil || *best.SavingFen != 50 || best.Saved == nil || *best.Saved != 65 {
		t.Fatal(best)
	}
	for _, row := range got.Totals[2:] {
		if row.Reason != map[string]string{"hk": "incomplete", "jp": "edition", "br": "rate"}[row.Region] || row.Best || row.SavingFen != nil || row.Region == "br" && row.CNYFen != nil {
			t.Fatal(row)
		}
	}
	switchRegion := read(`{"region":"us","appids":[2,3,4],"selected":[3,4]}`, 200)
	if switchRegion.Totals[0].Family != 0 || switchRegion.Totals[1].Amount != 1300 || *switchRegion.Totals[1].SavingFen != -50 {
		t.Fatal(switchRegion)
	}
	if _, err = db.Exec("UPDATE game_current_prices SET price=1100 WHERE appid=2 AND region_code='CN'"); err != nil {
		t.Fatal(err)
	}
	got = read(basket, 200)
	if got.Totals[0].Reason != "conflict" || got.Totals[0].Amount != 100 || got.Totals[0].Excluded != 2 || got.Items[1].Status != "conflict" {
		t.Fatal(got)
	}
	for _, row := range got.Totals {
		if row.Best || row.SavingFen != nil {
			t.Fatal(row)
		}
	}
}
