package games

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"holdexar/server-go/internal/storebrowse"
)

func TestBuyingInfo(t *testing.T) {
	app, db := newTestHandler(t)
	if _, err := db.Exec(`INSERT INTO game_current_prices(appid, region_code, currency, price, cny_fen)
		VALUES(701,'US','USD',499,3500),(702,'US','USD',2999,21000),(703,'CN','CNY',399,399)`); err != nil {
		t.Fatal(err)
	}
	var batches atomic.Int32
	store := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" {
			t.Error("expected anonymous GET")
		}
		q := r.URL.Query()
		if r.URL.Path == "/details" {
			if q.Get("cc") != "US" {
				t.Error("wrong store region")
			}
			if q.Get("appids") == "620" {
				fmt.Fprint(w, `{"620":{"success":true,"data":{"steam_appid":620,"type":"game","ext_user_account_notice":"Login & launcher","drm_notice":"Requires activation","dlc":[701,702,703,704,705,706,620,701,0,-1]}}}`)
			} else if q.Get("appids") == "624" {
				fmt.Fprint(w, `{"624":{"success":true,"data":{"steam_appid":624,"type":"game","categories":[{"id":22},{"id":51}]}}}`)
			} else {
				fmt.Fprint(w, `{"621":{"success":true,"data":{"steam_appid":620,"type":"game","dlc":[701],"drm_notice":"wrong game"}}}`)
			}
			return
		}
		input := q.Get("input_json")
		if !strings.Contains(input, `"country_code":"US"`) {
			t.Error("wrong offer region")
		}
		if strings.Contains(input, "include_supported_languages") {
			if !strings.Contains(input, `"include_categories":true`) {
				t.Error("missing categories")
			}
			if strings.Contains(input, `"appid":623`) {
				fmt.Fprint(w, `{"response":{"store_items":[{"appid":623,"success":1,"categories":{"feature_categoryids":[22,29]}}]}}`)
				return
			}
			if strings.Contains(input, `"appid":622`) {
				fmt.Fprint(w, `{"response":{}}`)
				return
			}
			if strings.Contains(input, `"appid":621`) {
				fmt.Fprint(w, `{"response":{"store_items":[{"appid":621,"success":1,"supported_languages":[{"elanguage":6,"full_audio":true}]}]}}`)
				return
			}
			fmt.Fprint(w, `{"response":{"store_items":[{"appid":620,"success":1,"categories":{"feature_categoryids":[22,30]},"supported_languages":[{"elanguage":6,"supported":true,"subtitles":false,"full_audio":true},{"elanguage":7,"supported":true,"full_audio":false}]}]}}`)
			return
		}
		batches.Add(1)
		if !strings.Contains(input, `"ids":[{"appid":701},{"appid":702},{"appid":703},{"appid":704},{"appid":705},{"appid":706}]`) {
			t.Error("unexpected items", input)
		}
		if strings.Contains(input, `"language":"english"`) {
			fmt.Fprint(w, `{"response":{"store_items":[
				{"appid":701,"success":1,"visible":true,"type":4,"name":"Extra A","related_items":{"parent_appid":620}},
				{"appid":702,"success":1,"visible":true,"type":4,"name":"Another game","related_items":{"parent_appid":42}}
			]}}`)
			return
		}
		if !strings.Contains(input, `"include_assets":true`) {
			t.Error("missing cover request")
		}
		fmt.Fprint(w, `{"response":{"store_items":[
			{"appid":701,"success":1,"visible":true,"type":4,"name":"A","assets":{"asset_url_format":"steam/apps/701/${FILENAME}","header":"header_zh.jpg"},"related_items":{"parent_appid":620},"best_purchase_option":{"packageid":91,"purchase_option_name":"A","included_game_count":0,"must_purchase_as_set":false,"final_price_in_cents":"499"}},
			{"appid":702,"success":1,"visible":true,"type":4,"name":"B","related_items":{"parent_appid":620}},
			{"appid":703,"success":1,"visible":true,"type":4,"name":"C","related_items":{"parent_appid":620},"best_purchase_option":{"packageid":93,"purchase_option_name":"C","included_game_count":0,"must_purchase_as_set":false,"final_price_in_cents":"399"}},
			{"appid":704,"success":1,"visible":true,"type":4,"name":"D","related_items":{"parent_appid":42},"best_purchase_option":{"packageid":94,"purchase_option_name":"D","included_game_count":0,"must_purchase_as_set":false,"final_price_in_cents":"399"}},
			{"appid":705,"success":1,"visible":true,"type":4,"name":"E","related_items":{"parent_appid":620},"best_purchase_option":{"bundleid":95,"purchase_option_name":"E","included_game_count":0,"must_purchase_as_set":true,"final_price_in_cents":"399"}},
			{"appid":706,"success":1,"visible":true,"type":0,"name":"Game","related_items":{"parent_appid":620},"best_purchase_option":{"packageid":96,"purchase_option_name":"Game","included_game_count":0,"must_purchase_as_set":false,"final_price_in_cents":"399"}}
		]}}`)
	}))
	defer store.Close()
	details, browse := buyingDetailsURL, storebrowse.BrowseURL
	buyingDetailsURL, storebrowse.BrowseURL = store.URL+"/details", store.URL+"/browse"
	defer func() { buyingDetailsURL, storebrowse.BrowseURL = details, browse }()

	get := func(id, region string, status int) buyingInfo {
		t.Helper()
		path := "/api/v1/games/" + id + "/buying-info?region=" + region
		req, err := http.NewRequest("GET", app.URL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Cookie", "fixture=local")
		req.Header.Set("Authorization", "private")
		resp, err := app.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		t.Logf("%s %d %s", path, resp.StatusCode, body)
		if err != nil || resp.StatusCode != status {
			t.Fatal(err, resp.StatusCode)
		}
		var data buyingInfo
		if err = json.Unmarshal(body, &data); err != nil {
			t.Fatal(err)
		}
		return data
	}
	out := get("620", "us", 200)
	if out.Workshop == nil || !*out.Workshop {
		t.Fatal("missing Workshop link")
	}
	if other := get("623", "US", 200); other.Workshop == nil || *other.Workshop {
		t.Fatal("store does not list Workshop", other)
	}
	if other := get("624", "US", 200); other.Workshop == nil || !*other.Workshop {
		t.Fatal("missing secondary store evidence", other)
	}
	if out.AppID != 620 || out.Region != "US" || out.Currency != "USD" || out.Account != "Login & launcher" || out.DRM != "Requires activation" ||
		!*out.Simplified.Interface || *out.Simplified.Subtitles || !*out.Simplified.Audio || out.Traditional.Subtitles != nil || *out.Traditional.Audio {
		t.Fatal("language or restriction evidence was lost", out)
	}
	if len(out.DLC) != 4 || *out.DLC[0].PriceMinor != 499 || *out.DLC[0].CnyFen != 3500 ||
		out.DLC[1].PriceMinor != nil || *out.DLC[2].PriceMinor != 399 || out.DLC[2].CnyFen != nil ||
		out.DLC[3].AppID != 705 || out.DLC[3].PriceMinor != nil || !out.Partial {
		t.Fatal("unverified offers or local data included", out)
	}
	if partial := get("621", "US", 200); !partial.Partial || partial.DLC != nil || partial.DRM != "" || partial.Simplified.Audio == nil || partial.Workshop != nil {
		t.Fatal("mismatched store item", partial)
	}
	get("622", "US", 502)
	get("620", "bad", 422)
	get("0", "US", 422)
	if out.DLC[0].NameEn != "Extra A" || !strings.HasSuffix(out.DLC[0].HeaderImage, "/701/header_zh.jpg") || out.DLC[1].NameEn != "" {
		t.Fatal("DLC identities mismatch", out.DLC)
	}
	if batches.Load() != 2 {
		t.Fatal("unexpected number of batches", batches.Load())
	}
}
