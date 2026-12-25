package metadata

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"holdexar/server-go/internal/jobrun"
	"holdexar/server-go/internal/timeutil"
)

func TestPassArrivalDatesAndScope(t *testing.T) {
	now := time.Date(2027, 1, 3, 0, 0, 0, 0, time.UTC)
	p := passProduct{ProductType: "Game", ProductTitle: "Test (Game Preview)", AllowedPlatforms: []string{"Windows.Desktop"}}
	p.ImageHero.URI = "https://store-images.s-microsoft.com.invalid/image/wrong"
	p.ImagePoster.URI = "https://store-images.s-microsoft.com/image/poster"
	for _, test := range []struct{ kind, date, want string }{
		{"recent", "2027-01-03T08:00:00+08:00", "2027-01-03T00:00:00Z"},
		{"upcoming", "9998-12-30T00:00:00Z", ""},
		{"upcoming", "", ""},
		{"upcoming", "2027-01-03T00:00:00Z", "skip"},
		{"recent", "2027-01-04T00:00:00Z", "skip"},
		{"recent", "2025-01-04T00:00:00Z", "skip"},
	} {
		p.PCComingSoonDate = test.date
		got, err := p.arrival("id", test.kind, "测试 (游戏预览版)", now)
		if err != nil {
			t.Fatal(err)
		}
		if test.want == "skip" && got.ProductID == "" {
			continue
		}
		if got.Name != "Test" || got.NameCN != "测试" || got.StartsAt != test.want || got.Cover != p.ImagePoster.URI+"?w=320" {
			t.Fatalf("%+v => %+v", test, got)
		}
	}
	p.PCComingSoonDate = "broken"
	if _, err := p.arrival("id", "recent", "", now); err == nil {
		t.Fatal("accepted malformed date")
	}
	p.ProductType = "Durable"
	if got, err := p.arrival("id", "recent", "", now); err != nil || got.ProductID != "" {
		t.Fatal(got, err)
	}
	p.ProductType = "Game"
	p.AllowedPlatforms = []string{"Windows.Xbox"}
	if got, err := p.arrival("id", "recent", "", now); err != nil || got.ProductID != "" {
		t.Fatal(got, err)
	}
}

func TestPassArrivalsRefreshAndTransition(t *testing.T) {
	db, gate, dir := metaFixture(t)
	t.Setenv("METADATA_DATA_DIR", dir)
	now := time.Date(2027, 1, 3, 0, 0, 0, 0, time.UTC)
	if _, err := db.Exec(`UPDATE games SET name_en='Example',name_cn='示例' WHERE appid=220`); err != nil {
		t.Fatal(err)
	}
	const entry = `,{"id":"ABCDEF123456"}`
	current, next := "", entry
	const valid = `{"Products":{"ABCDEF123456":{"ProductType":"Game","ProductTitle":"Example","PCComingSoonDate":"2027-01-04T17:00:00Z","OriginalReleaseDate":"2025-08-03T04:00:00Z","AllowedPlatforms":["Windows.Desktop"],"ImageHero":{"URI":"https://store-images.s-microsoft.com/image/hero"}}}}`
	products := valid
	client := NewGamePassClient()
	client.Transport = wireTransport(func(r *http.Request) (*http.Response, error) {
		status, body := 200, ""
		switch r.URL.String() {
		case recentIndex:
			body = `[{"siglId":"` + recentList + `","title":"Recently added"}` + current + "]"
		case upcomingIndex:
			body = `[{"siglId":"` + upcomingList + `","title":"Coming to Game Pass"}` + next + "]"
		case passProducts:
			var req struct{ Products []string }
			if r.Method != "POST" || json.NewDecoder(r.Body).Decode(&req) != nil || len(req.Products) != 1 || req.Products[0] != "ABCDEF123456" {
				t.Errorf("batch %v", req)
			}
			body = products
		case passProductsCN, wireIndex, catalogIndex:
			status = 503
		default:
			t.Errorf("unexpected %s", r.URL)
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	g := &GamePass{DB: db, Gate: gate, Client: client, Now: func() time.Time { return now }}
	mux := http.NewServeMux()
	rec := jobrun.New(db, gate, g.Now, t.Logf)
	g.Register(mux, rec)
	check := func(kind string, at time.Time) {
		t.Helper()
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/metadata/xgp/departures", nil))
		var response struct {
			Recent, Upcoming []map[string]any
			UpdateState      string
		}
		if json.Unmarshal(w.Body.Bytes(), &response) != nil || w.Code != 200 || response.Recent == nil || response.Upcoming == nil || response.UpdateState != "departureError" {
			t.Fatal(w.Body.String())
		}
		data := map[string][]map[string]any{"recent": response.Recent, "upcoming": response.Upcoming}
		if kind == "" {
			if len(data["upcoming"])+len(data["recent"]) != 0 {
				t.Fatal(data)
			}
			return
		}
		var observed string
		if err := db.QueryRow("SELECT observed_at FROM game_pass_arrivals WHERE appid=220").Scan(&observed); err != nil || observed != timeutil.FormatMicro(at) {
			t.Fatal(observed, err)
		}
		if len(data[kind]) != 1 || len(data["upcoming"])+len(data["recent"]) != 1 {
			t.Fatal(data)
		}
		row := data[kind][0]
		if row["appid"] != float64(220) || row["name"] != "示例" || row["nameEn"] != "Example" || row["hasLocal"] != true || row["startsAt"] != "2027-01-04T17:00:00Z" || row["sourceUrl"] != CatalogURL {
			t.Fatal(row)
		}
	}
	first := now
	current = entry
	if res, err := rec.Run(t.Context(), GamePassJob, func() (map[string]any, error) { return g.Refresh(t.Context()) }); err != nil || res["departureError"] == nil || res["upcoming"] != 1 {
		t.Fatal(res, err)
	}
	check("upcoming", first)
	now = now.Add(time.Hour)
	if _, err := g.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	check("upcoming", first)
	products = `{"Products":{}}`
	if _, err := g.Refresh(t.Context()); err == nil {
		t.Fatal("accepted incomplete response")
	}
	check("upcoming", first)
	products = valid
	now = now.Add(48 * time.Hour)
	check("", now)
	current = entry
	if _, err := g.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	check("recent", now)
	current, next = "", ""
	if _, err := g.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	check("", now)
}
