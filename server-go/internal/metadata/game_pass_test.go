package metadata

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"holdexar/server-go/internal/contentsched"
	"holdexar/server-go/internal/jobrun"
	"holdexar/server-go/internal/sched"
	"holdexar/server-go/internal/timeutil"
)

const sampleWire = "https://news.xbox.com/en-us/2026/12/01/xbox-game-pass-december-2026-wave-1/"

type wireTransport func(*http.Request) (*http.Response, error)

func (f wireTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestGamePassOverlappingRefreshes(t *testing.T) {
	t.Setenv("METADATA_DATA_DIR", t.TempDir())
	synctest.Test(t, func(t *testing.T) {
		block := make(chan struct{})
		requests := make(chan struct{}, 8)
		g := &GamePass{Now: time.Now, Client: &http.Client{Transport: wireTransport(func(*http.Request) (*http.Response, error) {
			requests <- struct{}{}
			<-block
			return &http.Response{StatusCode: 403, Body: http.NoBody}, nil
		})}}
		failures := make(chan error, 2)
		for range 2 {
			go func() { _, err := g.Refresh(t.Context()); failures <- err }()
		}
		synctest.Wait()
		close(block)
		if <-failures == nil || <-failures == nil || len(requests) != 4 {
			t.Fatalf("overlap: got %d upstream requests", len(requests))
		}
	})
}

func TestGamePassScheduledAndManual(t *testing.T) {
	db, gate, dir := metaFixture(t)
	t.Setenv("METADATA_DATA_DIR", dir)
	now := time.Date(2026, 12, 22, 20, 0, 0, 0, timeutil.Beijing)
	stamp := timeutil.FormatMicro(now)
	if _, err := db.Exec(`UPDATE games SET name=CASE appid WHEN 220 THEN 'Title A' ELSE 'Duplicate' END,
 type=CASE appid WHEN 400 THEN 'game' ELSE 'GAME' END,
 name_en=CASE appid WHEN 220 THEN 'Alternate' WHEN 300 THEN 'Game & More' ELSE 'Local' END`); err != nil {
		t.Fatal(err)
	}
	offline := false
	client := &http.Client{Transport: wireTransport(func(r *http.Request) (*http.Response, error) {
		status, body := 200, ""
		switch r.URL.String() {
		case catalogIndex, recentIndex, upcomingIndex:
			status = 503
		case wireIndex:
			body = `<a href="https://example.invalid/2026/12/10/game-pass-december-2026-wave-1/">false</a><a href="` + sampleWire + `">announcement</a>`
		case sampleWire:
			body = `<h2>Coming Soon</h2><ul><li>Local (PC)</li></ul>
<h2>Leaving December 15</h2><ul><li>Local (PC)</li></ul>
<h2>Leaving December 31</h2>
<ul><li><strong>Title A</strong> (Game Preview) (Cloud, Console, and PC)</li><li>Game &amp; More (PC)</li><li>Duplicate (PC)</li>
<li>Local (Cloud, Console)</li><li>Local (PCVR)</li><li>Local</li></ul>
<h2>Updates</h2><ul><li>Local (PC)</li></ul>`
		default:
			t.Errorf("unexpected target %s", r.URL)
		}
		if offline {
			status = 403
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	g := &GamePass{DB: db, Gate: gate, Client: client, DataDir: dir, Now: func() time.Time { return now }}
	rec := jobrun.New(db, gate, g.Now, t.Logf)
	a := contentsched.Automation{Job: GamePassJob, Label: "Game Pass", Interval: 6 * time.Hour, FirstAfter: 55 * time.Second, DB: db, Recorder: rec, Run: g.Refresh, Now: g.Now}
	clock := sched.NewScheduler()
	defer clock.Stop()
	if err := a.Register(t.Context(), clock); err != nil {
		t.Fatal(err)
	}
	clock.StartSim(now)
	clock.RunSim(now.Add(55 * time.Second))
	check := func() {
		t.Helper()
		var n int
		if err := db.QueryRow(`SELECT count(*) FROM game_pass_departures WHERE appid IN(220,300) AND source_mode='online'
 AND observed_at=? AND source_url=? AND leaves_on='2026-12-31' AND region='US' AND platform='PC'`, stamp, sampleWire).Scan(&n); err != nil || n != 2 {
			t.Fatalf("scheduled or retained rows=%d err=%v", n, err)
		}
	}
	check()
	mux := http.NewServeMux()
	g.Register(mux, rec)
	api := httptest.NewServer(mux)
	defer api.Close()
	checkState := func(want string) {
		t.Helper()
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/metadata/xgp/departures", nil))
		var body struct{ UpdateState string }
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &body) != nil || body.UpdateState != want {
			t.Fatal(want, w.Body.String())
		}
	}
	checkState("arrivalsError")
	refresh := func(status int) map[string]any {
		t.Helper()
		resp, err := api.Client().Post(api.URL+"/api/v1/metadata/xgp/departures/refresh", "application/json", nil)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var result map[string]any
		if err := json.NewDecoder(resp.Body).Decode(&result); err != nil || resp.StatusCode != status {
			t.Fatalf("%d %v %v", resp.StatusCode, result, err)
		}
		t.Logf("POST %d: %v", status, result)
		return result
	}
	now = now.Add(time.Hour)
	if r := refresh(200); r["mode"] != "online" || r["matched"] != float64(2) || r["listed"] != float64(3) || r["changed"] != float64(0) {
		t.Fatal(r)
	}
	check()
	offline = true
	refresh(502)
	checkState("failed")
	check()
	if err := os.WriteFile(filepath.Join(dir, "xgp_departures.json"), []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if r := refresh(502); r["mode"] != "local" || !strings.Contains(r["detail"].(string), "本地公告") {
		t.Fatal(r)
	}
	check()
	raw := `{"region":"US","platform":"PC","sourceUrl":"` + sampleWire + `","items":[{"name":"Local","leavesOn":"2026-12-31"},{"name":"Title A","leavesOn":"2026-12-30"}]}`
	if err := os.WriteFile(filepath.Join(dir, "xgp_departures.json"), []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	if r := refresh(200); r["mode"] != "local" || r["changed"] != float64(1) {
		t.Fatal(r)
	}
	check()
	var mode string
	if err := db.QueryRow("SELECT source_mode FROM game_pass_departures WHERE appid=400").Scan(&mode); err != nil || mode != "local" {
		t.Fatal(mode, err)
	}
}

func TestGamePassRejectsInvalidBulletins(t *testing.T) {
	today := time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC)
	valid := []departure{{"Title", "2026-12-31"}}
	for _, b := range []bulletin{
		{strings.Replace(sampleWire, ".com/", ".com.invalid/", 1), "US", "PC", valid},
		{strings.Replace(sampleWire, "https:", "http:", 1), "US", "PC", valid},
		{strings.Replace(sampleWire, "december", "january", 1), "US", "PC", valid},
		{strings.Replace(sampleWire, "12/01", "12/30", 1), "US", "PC", valid},
		{sampleWire, "AU", "PC", valid}, {sampleWire, "US", "Console", valid},
		{sampleWire, "US", "PC", nil},
		{sampleWire, "US", "PC", []departure{{"Title", "2026-12-15"}}},
		{sampleWire, "US", "PC", []departure{{"Title", "2026-12-32"}}},
		{sampleWire, "US", "PC", []departure{{"Title", "2027-04-01"}}},
	} {
		if _, err := b.upcoming(today); err == nil {
			t.Fatalf("accepted %+v", b)
		}
	}
}

func TestGamePassSkipsWhenNetworkBlocked(t *testing.T) {
	called := false
	client := &http.Client{Transport: wireTransport(func(*http.Request) (*http.Response, error) {
		called = true
		return nil, errors.New("unexpected network call")
	})}
	g := &GamePass{
		Client:         client,
		Now:            func() time.Time { return time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC) },
		NetworkBlocked: func(context.Context) bool { return true },
	}
	res, err := g.Refresh(t.Context())
	if err != nil || res["skipped"] == nil || called {
		t.Fatalf("expected skipped without network call: res=%v err=%v called=%v", res, err, called)
	}
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, wireIndex, nil)
	if _, err := g.read(req); err == nil || called {
		t.Fatalf("expected read error without network call: err=%v called=%v", err, called)
	}
}

func TestNewGamePassClientWithProxy(t *testing.T) {
	client := NewGamePassClientWithProxy(func(context.Context) (string, error) {
		return "http://127.0.0.1:7890", nil
	})
	tr, ok := client.Transport.(*http.Transport)
	if !ok || tr.Proxy == nil {
		t.Fatalf("expected transport with Proxy func")
	}
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, wireIndex, nil)
	u, err := tr.Proxy(req)
	if err != nil || u == nil || u.String() != "http://127.0.0.1:7890" {
		t.Fatalf("unexpected proxy url=%v err=%v", u, err)
	}
}

func TestGamePassRefreshHandlesNilSingleflightResult(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	g := &GamePass{
		Now: time.Now,
		Client: &http.Client{Transport: wireTransport(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 503, Body: http.NoBody}, nil
		})},
	}
	res, err := g.Refresh(ctx)
	if !errors.Is(err, context.Canceled) || res != nil {
		t.Fatalf("expected (nil, context.Canceled) without panic, got (%v, %v)", res, err)
	}
}
