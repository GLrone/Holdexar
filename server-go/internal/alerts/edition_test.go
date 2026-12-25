package alerts

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"holdexar/server-go/internal/crawler/dbwriter"
	"holdexar/server-go/internal/notifications"
)

func TestEditionRuleUsesOnlyCurrentLocalOffer(t *testing.T) {
	s, db := fixture(t)
	observed(t, db)
	ctx := context.Background()
	writer := dbwriter.NewWriter(db, s.gate)
	us, usd, label := "US", "USD", "Deluxe Edition"
	standardID, subID, standardPrice, price := int64(400), int64(444), int64(999), int64(1999)
	standard := dbwriter.PriceRow{AppID: 620, RegionCode: &us, Currency: &usd, SubID: &standardID, Price: &standardPrice}
	offer := dbwriter.PriceRow{AppID: 620, RegionCode: &us, Currency: &usd, SubID: &subID, Price: &price, VersionSuffix: &label}
	write := func(rows ...dbwriter.PriceRow) {
		t.Helper()
		ok, err := writer.UpsertTaskBatch(ctx, []dbwriter.BatchEntry{{Game: dbwriter.GameData{AppID: 620, Name: new("Portal 2")}, Prices: rows}})
		if err != nil || len(ok) != 1 || !ok[0] {
			t.Fatal(ok, err)
		}
	}
	config := map[string]any{"currency": "USD", "subId": 444, "editionLabel": label}
	rule := map[string]any{"appid": 620, "region": us, "targetType": "price", "targetValue": 2000, "config": config, "repeatMode": "always"}
	check := func(want bool) {
		t.Helper()
		result, err := s.Preview(ctx, rule)
		if err != nil || result["matched"] != want {
			t.Fatal(err, result)
		}
		if want && (obj(result["observed"])["price"] != price || obj(result["observed"])["subId"] != int64(444)) {
			t.Fatal(result)
		}
	}
	check(false)
	write(standard, offer)
	check(true)
	write(standard, offer)
	check(true)
	rule["targetType"] = "new_low"
	check(false)
	price = 1499
	write(standard, offer)
	check(true)
	rule["targetType"] = "price"
	if _, err := s.Add(ctx, rule); err != nil {
		t.Fatal(err)
	}
	if n, err := s.CheckAppIDs(ctx, []int64{620}); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM notification_candidates WHERE json_extract(payload_json,'$.subId')=444 AND json_extract(payload_json,'$.price')=1499 AND json_extract(payload_json,'$.editionLabel')!=''`).Scan(&count); err != nil || count != 1 {
		t.Fatal(err, count)
	}
	write(standard)
	check(false)
	missing := offer
	missing.Price = nil
	write(standard, missing)
	check(false)
	otherID := int64(445)
	other := offer
	other.SubID = &otherID
	write(standard, other)
	check(false)
	foreign := offer
	foreign.RegionCode, foreign.Currency = new("CN"), new("CNY")
	write(standard, foreign)
	check(false)
	foreign.RegionCode = &us
	write(standard, foreign)
	check(false)
	write(standard, offer)
	check(true)
	if _, err := db.Exec(`UPDATE game_current_prices SET attempt_outcome='failed'`); err != nil {
		t.Fatal(err)
	}
	check(false)
	upgrade := offer
	upgrade.IsUpgrade = new(true)
	write(standard, upgrade)
	check(false)
	if n, err := s.CheckAppIDs(ctx, []int64{620}); err != nil || n != 0 {
		t.Fatal(n, err)
	}
}

func TestEditionInboxWithoutMailHonorsMasterSwitch(t *testing.T) {
	s, db := fixture(t)
	ctx := context.Background()
	mux := http.NewServeMux()
	notifications.Register(mux, db, notifications.Options{Gate: s.gate})
	s.Register(mux)
	request := func(method, path, body string) map[string]any {
		t.Helper()
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(method, "/api/v1/"+path, strings.NewReader(body)))
		var v map[string]any
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &v) != nil {
			t.Fatal(w.Code, w.Body.String())
		}
		return v
	}
	if _, err := db.Exec(`
INSERT INTO games(appid,name,family_sharing,trading_cards,is_epic,is_hb,hl_flag,pp_flag,diff_fen,is_adult,is_visual_novel,removed_strikes,positive_reviews,review_count,view_count) VALUES(2358720,'Game',0,0,0,0,0,0,0,0,0,0,0,0,0);
INSERT INTO game_sub_catalog(appid,sub_id,edition_key,edition_label) VALUES (2358720,1053452,'deluxe','Deluxe');
INSERT INTO game_price_history(appid,region_code,currency,price,discount_percent,sub_id,is_gold,is_bundle,price_status,version_suffix,source,snapshot_at) VALUES
 (2358720,'CN','CNY',22960,30,1053452,0,0,'ok','Deluxe','steam','2026-11-06 10:00:00.000000');
INSERT INTO game_current_prices(appid,region_code,currency,price,discount_percent,sub_id,price_status,fail_count,attempt_outcome,steam_answer,last_success_at,updated_at,observed_sub_ids) VALUES
 (2358720,'CN','CNY',18760,30,847489,'ok',0,'success','ok','2026-11-06 10:01:00.000000','2026-11-06 10:01:00.000000','[847489,1053452]');`); err != nil {
		t.Fatal(err)
	}
	const draft = `{"appid":2358720,"region":"CN","targetType":"price","targetValue":24000,"config":{"subId":1053452,"editionLabel":"Deluxe","currency":"CNY"}}`
	if prefs := request("GET", "notifications/prefs", ""); prefs["enabled"] != false {
		t.Fatal(prefs)
	}
	if result := request("POST", "alerts/preview", draft); result["matched"] != true {
		t.Fatal(result)
	}
	if rule := request("POST", "alerts", draft); rule["active"] != true {
		t.Fatal(rule)
	}
	if n, err := s.CheckAppIDs(ctx, []int64{2358720}); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	if prefs := request("PUT", "notifications/prefs", `{"enabled":true}`); prefs["enabled"] != true {
		t.Fatal(prefs)
	}
	if n, err := s.CheckAppIDs(ctx, []int64{2358720}); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	inbox := request("GET", "inbox?category=watch_update", "")
	items := inbox["items"].([]any)
	if len(items) != 1 || !strings.Contains(text(obj(items[0])["title"]), "Deluxe") || obj(items[0])["afterPriceText"] != "¥229.60" {
		t.Fatal(inbox)
	}
	var pending int
	if err := db.QueryRow(`SELECT count(*) FROM notification_candidates WHERE status='pending' AND recipient=''`).Scan(&pending); err != nil || pending != 1 {
		t.Fatal(err, pending)
	}
}

func TestEditionRuleRequiresValidSubIDAndRegionCurrency(t *testing.T) {
	for _, id := range []any{0, -2, 2.5, "nan", 1 << 53} {
		if _, err := ValidateRule(map[string]any{"appid": 620, "region": "US", "targetValue": 99, "config": map[string]any{"subId": id}}); err == nil {
			t.Fatal(id)
		}
	}
	if _, err := ValidateRule(map[string]any{"appid": 620, "region": "US", "targetValue": 99, "config": map[string]any{"subId": 444, "currency": "CNY"}}); err == nil {
		t.Fatal("wrong currency")
	}
}

func TestEditionHTTPRetainsLargeIDsWhenEditingAndToggling(t *testing.T) {
	request := ruleEndpoint(t)
	const path = "/api/v1/alerts"
	const body = `{"appid":620,"region":"US","targetType":"price","targetValue":999,"config":{"subId":1234567,"editionLabel":"Deluxe"}}`
	if code, v := request("POST", path+"/preview", body); code != 200 || obj(v)["matched"] != false || obj(obj(v)["observed"])["price"] != nil {
		t.Fatal(code, v)
	}
	if code, v := request("POST", path, body); code != 200 || obj(v)["active"] != true {
		t.Fatal(code, v)
	}
	for _, patch := range []string{`{"active":false}`, `{"active":true}`, `{"targetValue":1500}`} {
		code, v := request("PUT", path+"/1", patch)
		if code != 200 || obj(obj(v)["config"])["subId"] != float64(1234567) {
			t.Fatal(code, v)
		}
	}
	if code, v := request("GET", path+"/events", ""); code != 200 || len(v.([]any)) != 0 {
		t.Fatal(code, v)
	}
	if code, v := request("PUT", path+"/1", `{"config":{"currency":"USD"}}`); code != 200 || obj(v)["active"] != false {
		t.Fatal(code, v)
	}
}

func TestEditionBatchKeepsSeveralProductsSeparate(t *testing.T) {
	s, db := fixture(t)
	observed(t, db)
	ctx := context.Background()
	if _, err := db.Exec(`
INSERT INTO game_sub_catalog(appid,sub_id,edition_key,edition_label) VALUES (620,1234567,'gold','Gold'),(620,891,'deluxe','Deluxe');
INSERT INTO game_price_history(appid,region_code,currency,price,discount_percent,sub_id,is_gold,is_bundle,price_status,version_suffix,source,snapshot_at) VALUES
 (620,'US','USD',1499,70,1234567,1,0,'ok','Gold','steam','2026-11-06 10:00:00.000000'),
 (620,'US','USD',99,99,1234567,1,0,'ok','Gold','community','2026-11-06 10:01:00.000000'),
 (620,'US','USD',2499,20,891,0,0,'ok','Deluxe','steam','2026-11-06 10:00:00.000000');`); err != nil {
		t.Fatal(err)
	}
	for _, sub := range []int{1234567, 891} {
		if _, err := s.Add(ctx, map[string]any{"appid": 620, "region": "US", "targetType": "pct", "targetValue": 50, "config": map[string]any{"subId": sub}, "repeatMode": "always"}); err != nil {
			t.Fatal(err)
		}
	}
	events, err := s.Events(ctx, 10)
	if err != nil || len(events) != 1 || events[0]["price"] != int64(1499) {
		t.Fatal(err, events)
	}
	if _, err := db.Exec(`UPDATE game_current_prices SET updated_at='2026-11-06 10:02:00.000000',last_success_at='2026-11-06 10:02:00.000000'`); err != nil {
		t.Fatal(err)
	}
	if n, err := s.CheckAppIDs(ctx, []int64{620}); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	if _, err := db.Exec(`UPDATE game_current_prices SET observed_sub_ids='[1234567,891]'`); err != nil {
		t.Fatal(err)
	}
	if n, err := s.CheckAppIDs(ctx, []int64{620}); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	events, err = s.Events(ctx, 10)
	if err != nil || len(events) != 2 || events[0]["price"] != int64(1499) {
		t.Fatal(err, events)
	}
}
