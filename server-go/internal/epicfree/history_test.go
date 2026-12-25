package epicfree

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"

	"holdexar/server-go/internal/occupancy"
)

func TestSyncHistoryValidatesSteamFiltersNonPCAndHydratesIdempotently(t *testing.T) {
	ctx := context.Background()
	db, gate := epicServiceDB(t)
	var historyCalls, suggestCalls, hydrateCalls atomic.Int32
	var hydratedIDs []int64

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/history.json":
			historyCalls.Add(1)
			_, _ = w.Write([]byte(`[
				{"gameTitle":"Subnautica","freeDate":"2018-12-14","platform":"","steamUrl":"https://store.steampowered.com/app/264710/Subnautica/"},
				{"gameTitle":"Subnautica","freeDate":"2018-12-10","platform":"pc","steamUrl":""},
				{"gameTitle":"Sid Meier's Civilization VI","freeDate":"2020-05-21","platform":"","steamUrl":"https://store.steampowered.com/app/1295660/Sid_Meiers_Civilization_VII/"},
				{"gameTitle":"Control","freeDate":"2021-06-10","platform":"pc","steamUrl":""},
				{"gameTitle":"3 out of 10","freeDate":"2020-08-06","platform":"pc","steamUrl":""},
				{"gameTitle":"Knightica","freeDate":"2026-11-13","platform":"android","steamUrl":"https://store.steampowered.com/app/3093400/"},
				{"gameTitle":"Carcassonne","freeDate":"2020-02-06","platform":"pc","steamDBUrl":"https://steamdb.info/app/648730/"}
			]`))
		case "/browse":
			_, _ = w.Write([]byte(`{"response":{"store_items":[
				{"appid":264710,"success":1,"visible":true,"name":"Subnautica","type":0,"is_free":false},
				{"appid":1295660,"success":1,"visible":true,"name":"Sid Meier's Civilization VII","type":0,"is_free":false},
				{"appid":648730,"success":1,"visible":true,"name":"Carcassonne - The River","type":4,"is_free":false}
			]}}`))
		case "/suggest":
			suggestCalls.Add(1)
			var req struct {
				Term string `json:"search_term"`
			}
			_ = json.Unmarshal([]byte(r.URL.Query().Get("input_json")), &req)
			switch req.Term {
			case "Sid Meier's Civilization VI":
				_, _ = w.Write([]byte(`{"response":{"store_items":[{"appid":289070,"success":1,"visible":true,"name":"Sid Meier’s Civilization® VI","type":0,"is_free":false}]}}`))
			case "Control":
				_, _ = w.Write([]byte(`{"response":{"store_items":[
					{"appid":3669870,"success":1,"visible":true,"name":"CONTROL Resonant","type":0,"is_free":false},
					{"appid":870780,"success":1,"visible":true,"name":"Control Ultimate Edition","type":0,"is_free":false}
				]}}`))
			case "3 out of 10":
				_, _ = w.Write([]byte(`{"response":{"store_items":[{"appid":628060,"success":1,"visible":true,"name":"Romance of the Three Kingdoms X","type":0,"is_free":false}]}}`))
			default:
				_, _ = w.Write([]byte(`{"response":{"store_items":[]}}`))
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	s := New(ctx, db, gate, Options{
		Client:     server.Client(),
		HistoryURL: server.URL + "/history.json",
		BrowseURL:  server.URL + "/browse",
		SuggestURL: server.URL + "/suggest",
		Hydrate: func(_ context.Context, ids []int64) error {
			hydrateCalls.Add(1)
			hydratedIDs = slices.Clone(ids)
			slices.Sort(hydratedIDs)
			return nil
		},
	})
	defer s.Close(ctx)

	res, err := s.SyncHistory(ctx, false)
	if err != nil || res["ok"] != true || res["marked"] != 3 {
		t.Fatalf("SyncHistory = %+v, %v", res, err)
	}
	assertEpicCount(t, db, "SELECT count(*) FROM games WHERE is_epic=1", 3)
	assertEpicCount(t, db, "SELECT count(*) FROM games WHERE appid=264710 AND epic_date='2018-12-10'", 1)
	assertEpicCount(t, db, "SELECT count(*) FROM games WHERE appid=289070 AND epic_date='2020-5-21'", 1)
	assertEpicCount(t, db, "SELECT count(*) FROM games WHERE appid=870780 AND epic_date='2021-6-10'", 1)
	assertEpicCount(t, db, "SELECT count(*) FROM games WHERE appid IN (1295660,3093400,648730,628060)", 0)
	assertEpicCount(t, db, "SELECT count(*) FROM fact_notices", 0)
	if hydrateCalls.Load() != 1 || !slices.Equal(hydratedIDs, []int64{264710, 289070, 870780}) {
		t.Fatalf("hydratedIDs = %v (%d)", hydratedIDs, hydrateCalls.Load())
	}

	callsBefore := historyCalls.Load()
	second, err := s.SyncHistory(ctx, false)
	if err != nil || second["skipped"] != true || historyCalls.Load() != callsBefore {
		t.Fatalf("second SyncHistory = %+v, %v (calls=%d)", second, err, historyCalls.Load())
	}
}

func TestSyncHistoryRetriesAfterTransientFailure(t *testing.T) {
	ctx := context.Background()
	db, gate := epicServiceDB(t)
	var hydrateFail atomic.Bool
	hydrateFail.Store(true)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/history.json":
			_, _ = w.Write([]byte(`[{"gameTitle":"Watch Dogs","freeDate":"2020-03-19","platform":"pc","steamUrl":"https://store.steampowered.com/app/243470/"}]`))
		case "/browse":
			_, _ = w.Write([]byte(`{"response":{"store_items":[{"appid":243470,"success":1,"visible":true,"name":"Watch_Dogs™","type":0,"is_free":false}]}}`))
		default:
			_, _ = w.Write([]byte(`{"response":{"store_items":[]}}`))
		}
	}))
	defer server.Close()

	s := New(ctx, db, gate, Options{
		Client:     server.Client(),
		HistoryURL: server.URL + "/history.json",
		BrowseURL:  server.URL + "/browse",
		SuggestURL: server.URL + "/suggest",
		Hydrate: func(context.Context, []int64) error {
			if hydrateFail.Load() {
				return context.DeadlineExceeded
			}
			return nil
		},
	})
	defer s.Close(ctx)

	if _, err := s.SyncHistory(ctx, false); err == nil {
		t.Fatal("expected SyncHistory error when hydrate fails")
	}
	assertEpicCount(t, db, "SELECT count(*) FROM app_settings WHERE key='epic_free.history_version'", 0)

	s.opts.Hydrate = func(context.Context, []int64) error { return occupancy.ErrCrawlerBusy }
	if res, err := s.SyncHistory(ctx, false); err != nil || res["ok"] != true || res["deferred"] != true {
		t.Fatalf("busy SyncHistory = %+v, %v", res, err)
	}
	assertEpicCount(t, db, "SELECT count(*) FROM app_settings WHERE key='epic_free.history_version'", 0)

	s.opts.Hydrate = func(context.Context, []int64) error {
		if hydrateFail.Load() {
			return context.DeadlineExceeded
		}
		return nil
	}
	hydrateFail.Store(false)
	if res, err := s.SyncHistory(ctx, false); err != nil || res["ok"] != true {
		t.Fatalf("retry SyncHistory = %+v, %v", res, err)
	}
	assertEpicCount(t, db, "SELECT count(*) FROM app_settings WHERE key='epic_free.history_version'", 1)
	assertEpicCount(t, db, "SELECT count(*) FROM games WHERE appid=243470 AND is_epic=1", 1)
}
