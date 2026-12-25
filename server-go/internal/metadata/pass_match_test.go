package metadata

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestPassMatchReusesAndDisambiguates(t *testing.T) {
	db, _, _ := metaFixture(t)
	if _, err := db.Exec(`UPDATE games SET name='本地名',name_en='Moon® Night',type='COMING_SOON' WHERE appid=220;
UPDATE games SET name='Echo',name_en='Echo' WHERE appid=300;
UPDATE games SET name='Next',name_en='Echo™' WHERE appid=400;
INSERT INTO game_pass_arrivals(product_id,appid,region,platform,source_title,source_title_cn,kind,observed_at)
 VALUES ('old',400,'US','PC','Subtitle','原中文','upcoming','2026-01-01')`); err != nil {
		t.Fatal(err)
	}
	client := NewGamePassClient()
	client.Transport = wireTransport(func(r *http.Request) (*http.Response, error) {
		t.Errorf("unexpected search %s", r.URL)
		return nil, fmt.Errorf("unexpected request")
	})
	g := GamePass{DB: db, Client: client}
	items := []arrivingGame{{Name: "MOON   Night (PC)"}, {Name: "Echo"}, {Name: "Next"}, {ProductID: "old", Name: "Changed"}, {Name: "Twin"}, {Name: "Twin™"}}
	if err := g.matchArrivals(t.Context(), items); err != nil {
		t.Fatal(err)
	}
	for i, id := range []int64{220, 0, 0, 400, 0, 0} {
		if items[i].AppID != id {
			t.Fatalf("item %d: %+v, want %d", i, items[i], id)
		}
	}
	if items[0].NameCN != "本地名" || items[3].NameCN != "原中文" {
		t.Fatal(items)
	}
}

func TestPassMatchStandardEditionOnly(t *testing.T) {
	db, _, _ := metaFixture(t)
	if _, err := db.Exec(`UPDATE games SET name='自由足球2',name_en='FreeStyle Football 2' WHERE appid=220`); err != nil {
		t.Fatal(err)
	}
	g := GamePass{DB: db}
	items := []arrivingGame{{Name: "FreeStyle Football 2 - Standard Edition"}, {Name: "FreeStyle Football 2 - Deluxe Edition"}}
	if err := g.matchArrivals(t.Context(), items); err != nil || items[0].AppID != 220 || items[1].AppID != 0 {
		t.Fatalf("editions %+v: %v", items, err)
	}
}

func TestPassMatchBatchSearch(t *testing.T) {
	db, gate, _ := metaFixture(t)
	client := NewGamePassClient()
	var details, searches atomic.Int32
	client.Transport = wireTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Scheme != "https" || r.Method != "GET" {
			t.Errorf("unexpected request: %v", r)
		}
		body := ""
		switch r.URL.Host + r.URL.Path {
		case "store.steampowered.com/api/storesearch/":
			searches.Add(1)
			switch term := r.URL.Query().Get("term"); term {
			case "alpha":
				body = `{"items":[{"id":15,"type":"sub","name":"Alpha"},{"id":"10","type":"app","name":"Alpha® "},{"id":10,"type":"app","name":"alpha"}]}`
			case "beta":
				body = `{"items":[{"id":11,"type":"app","name":"Beta"}]}`
			case "gamma":
				body = `{"items":[{"id":12,"type":"app","name":"gamma"}]}`
			case "ambiguous":
				body = `{"items":[{"id":13,"type":"app","name":"Ambiguous"},{"id":14,"type":"app","name":"Ambiguous"}]}`
			case "missing":
				body = `{"items":[{"id":17,"type":"app","name":"Missing Demo"}]}`
			case "offline":
				return &http.Response{StatusCode: 503, Body: http.NoBody}, nil
			default:
				t.Errorf("unexpected term %q", term)
			}
		case "api.steampowered.com/IStoreBrowseService/GetItems/v1/":
			details.Add(1)
			var args struct{ IDs []struct{ AppID int64 } }
			if err := json.Unmarshal([]byte(r.URL.Query().Get("input_json")), &args); err != nil || len(args.IDs) != 3 {
				t.Errorf("batch %v: %v", args, err)
			}
			var rows []string
			for _, id := range args.IDs {
				switch id.AppID {
				case 10:
					rows = append(rows, `{"appid":10,"type":0,"name":"示例","success":1,"visible":true}`)
				case 11:
					rows = append(rows, `{"appid":11,"type":4,"name":"Beta","success":1,"visible":true}`)
				case 12:
					rows = append(rows, `{"appid":12,"type":0,"name":"Gamma Demo","success":1,"visible":true}`)
				default:
					t.Errorf("unexpected appid %d", id.AppID)
				}
			}
			body = `{"response":{"store_items":[` + strings.Join(rows, ",") + `]}}`
		default:
			t.Errorf("unexpected request %v", r.URL)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	g := GamePass{DB: db, Gate: gate, Client: client}
	items := []arrivingGame{{ProductID: "alpha", Kind: "upcoming", Name: "Alpha™ - PC"}, {Name: "Beta", NameCN: "原名"}, {Name: "Gamma"}, {Name: "Ambiguous"}, {Name: "Missing"}, {Name: "Offline", NameCN: "保留"}}
	if err := g.matchArrivals(t.Context(), items); err != nil {
		t.Fatal(err)
	}
	if searches.Load() != 6 || details.Load() != 1 || items[0].AppID != 10 || items[0].NameCN != "示例" || items[1].NameCN != "原名" || items[5].NameCN != "保留" {
		t.Fatalf("search %d details %d: %+v", searches.Load(), details.Load(), items)
	}
	for _, item := range items[1:] {
		if item.AppID != 0 {
			t.Fatalf("mismatch: %+v", item)
		}
	}
	now := time.Now()
	if err := g.saveArrivals(t.Context(), items[:1], now); err != nil {
		t.Fatal(err)
	}
	rows, err := g.listArrivals(t.Context(), now)
	if err != nil || len(rows["upcoming"]) != 1 || rows["upcoming"][0]["name"] != "示例" || rows["upcoming"][0]["appid"] != int64(10) || rows["upcoming"][0]["hasLocal"] != false {
		t.Fatalf("%+v: %v", rows, err)
	}
	again := []arrivingGame{{ProductID: "alpha", Kind: "recent", Name: "Alpha"}}
	if err := g.matchArrivals(t.Context(), again); err != nil || again[0].AppID != 10 || again[0].NameCN != "示例" || searches.Load() != 6 || details.Load() != 1 {
		t.Fatalf("reuse: %+v, %v", again, err)
	}
}
