package humblechoice

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestArchiveWindowSyncAndDurableRead(t *testing.T) {
	db, gate := humbleDB(t)
	var details atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/lists":
			w.Write([]byte(`{"total_count":2,"list_details":[{"listid":12,"title":"Humble Choice December 2025"},{"listid":11,"title":"Humble Choice November 2025"}]}`))
		case "/list/12":
			details.Add(1)
			w.Write([]byte(`<div data-curatorlistdata='[{"multi_detail_lists":[{"apps":[{"recommended_app":{"appid":40}}]}]}]'></div>`))
		default:
			t.Errorf("out of range %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer up.Close()
	opts := Options{Now: func() time.Time { return time.Date(2026, 1, 31, 10, 0, 0, 0, time.UTC) }, CuratorListsURL: up.URL + "/lists", CuratorListURL: up.URL + "/list/%s"}
	opts.Hydrate = func(_ context.Context, ids []int64) error {
		if len(ids) != 1 || ids[0] != 40 {
			t.Errorf("unexpected ids %v", ids)
		}
		return nil
	}
	s := New(db, gate, opts)
	defer s.Close(t.Context())
	if err := s.persist(t.Context(), month{}, "HB慈善包24年10月包", []mark{{41, "Outside window"}}, nil, "", false); err != nil {
		t.Fatal(err)
	}
	if err := s.persist(t.Context(), month{Machine: "january_2026_choice", Others: []platformGame{{Title: "Other", Platform: "epic", RetailCurrency: "USD"}}}, "HB慈善包26年1月包", []mark{{40, "Shared"}}, nil, "", false); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("UPDATE games SET hb_data=hb_data||', HB慈善包24年10月包, HB慈善包26年1月包, bad' WHERE appid=40"); err != nil {
		t.Fatal(err)
	}
	request := func(s *Service, method, path string, want int) []monthEdition {
		t.Helper()
		mux := http.NewServeMux()
		s.Register(mux)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(method, "/api/v1/metadata/hb/history"+path, nil))
		if rec.Code != want {
			t.Fatalf("%s %d %s", path, rec.Code, rec.Body.String())
		}
		var data struct {
			Months []monthEdition `json:"months"`
		}
		if want == 200 {
			if err := json.Unmarshal(rec.Body.Bytes(), &data); err != nil {
				t.Fatal(err)
			}
		}
		return data.Months
	}
	request(s, "GET", "?months=25", 422)
	request(s, "GET", "?months=-1", 422)
	for range 2 {
		items := request(s, "POST", "/refresh?months=2", 200)
		if len(items) != 2 || items[0].Period != "2026-01" || items[1].Period != "2025-12" || len(items[0].Games) != 2 || items[0].Games[1].Platform != "epic" || items[0].Games[1].RetailCurrency != "USD" || items[1].Games[0].Name != "Shared" {
			t.Fatalf("months %+v", items)
		}
	}
	again := New(db, gate, opts)
	defer again.Close(t.Context())
	if got := request(again, "GET", "?months=0", 200); len(got) != 3 || got[2].Period != "2024-10" || details.Load() != 1 {
		t.Fatalf("%+v calls %d", got, details.Load())
	}
	st, err := again.readHistoryState(t.Context())
	if err != nil || st.Complete || len(st.Lists) != 1 {
		t.Fatalf("partial %+v %v", st, err)
	}
}
