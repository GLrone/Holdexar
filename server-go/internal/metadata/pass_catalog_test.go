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

const pcRecord = `{"ProductId":"ABC123DEF456","ProductType":"Game",
 "LocalizedProperties":[{"ProductTitle":"Test Title (Game Preview)","Language":"en","Images":[{"ImagePurpose":"TitledHeroArt","Uri":"//store-images.s-microsoft.com/image/cover"}]}],
 "DisplaySkuAvailabilities":[{"Sku":{"SkuType":"full"},"Availabilities":[
 {"Actions":["License"],"Markets":["US"],"Conditions":{"ClientConditions":{"AllowedPlatforms":[{"PlatformName":"Windows.Desktop"}]},
 "StartDate":"2026-10-02T10:00:00Z","EndDate":"2027-01-01T10:00:00.0000000Z"},
 "LicensingData":{"SatisfyingEntitlementKeys":[{"EntitlementKeys":["big:CFQ7TTC0KGQ8:0001"]}]}}]}]}`

func TestPCPassLicenseOnly(t *testing.T) {
	now := time.Date(2026, 12, 28, 21, 3, 0, 0, time.UTC)
	for before, after := range map[string]string{"License": "Purchase", "full": "trial", "CFQ7TTC0KGQ8": "Other", "US": "DE", "Windows.Desktop": "Windows.Xbox", "2027-01-01": "9998-01-01", "2026-10-02": "2027-01-01", "2027-01-01T10": "2026-12-02T10", "ProductTitle": "Unknown"} {
		var product catalogProduct
		if err := json.Unmarshal([]byte(strings.ReplaceAll(pcRecord, before, after)), &product); err != nil {
			t.Fatal(err)
		}
		if _, err := product.leaving(now); err == nil {
			t.Fatalf("accepted %s", after)
		}
	}
}

func TestPCPassFeedRetainsIncompleteAndReconciles(t *testing.T) {
	db, gate, dir := metaFixture(t)
	t.Setenv("METADATA_DATA_DIR", dir)
	now := time.Date(2026, 12, 22, 19, 0, 0, 0, timeutil.Beijing)
	header := `{"siglId":"` + leavingList + `","title":"Leaving soon"}`
	feed := "[" + header + `,{"id":"ABC123DEF456"}]`
	products := `{"Products":[` + pcRecord + `]}`
	client := NewGamePassClient()
	client.Transport = wireTransport(func(r *http.Request) (*http.Response, error) {
		var body string
		status := 200
		switch r.URL.String() {
		case catalogIndex:
			body = feed
		case productIndex + "ABC123DEF456":
			body = products
		case wireIndex, recentIndex, upcomingIndex:
			status = 403
		default:
			t.Errorf("unexpected %s", r.URL)
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	g := &GamePass{DB: db, Gate: gate, Client: client, DataDir: dir, Now: func() time.Time { return now }}
	mux := http.NewServeMux()
	g.Register(mux, jobrun.New(db, gate, g.Now, t.Logf))
	list := func() []map[string]any {
		t.Helper()
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/metadata/xgp/departures", nil))
		var result struct{ Items []map[string]any }
		if json.Unmarshal(w.Body.Bytes(), &result) != nil || w.Code != 200 {
			t.Fatal(w.Code, w.Body.String())
		}
		return result.Items
	}
	refresh := func(changed int64, matched int) {
		t.Helper()
		r, err := g.Refresh(t.Context())
		if err != nil || r["changed"] != changed || r["matched"] != matched || r["sourceUrl"] != CatalogURL {
			t.Fatalf("%v %v", r, err)
		}
	}
	refresh(1, 0)
	rows := list()
	if len(rows) != 1 || rows[0]["appid"] != float64(0) || rows[0]["expiresAt"] != "2027-01-01T10:00:00Z" || rows[0]["leavesOn"] != "2026-12-31" || rows[0]["headerImage"] != "https://store-images.s-microsoft.com/image/cover" {
		t.Fatal(rows)
	}
	if _, err := db.Exec("UPDATE games SET name_cn='示例',name_en='Test Title' WHERE appid=220"); err != nil {
		t.Fatal(err)
	}
	refresh(1, 1)
	refresh(0, 1)
	products = `{"Products":[]}`
	if _, err := g.Refresh(t.Context()); err == nil {
		t.Fatal("accepted incomplete data")
	}
	rows = list()
	if len(rows) != 1 || rows[0]["name"] != "示例" || rows[0]["appid"] != float64(220) {
		t.Fatal(rows)
	}
	now = time.Date(2027, 1, 1, 9, 59, 59, 0, time.UTC)
	if len(list()) != 1 {
		t.Fatal("ended early")
	}
	now = now.Add(time.Second)
	if len(list()) != 0 {
		t.Fatal("retained expired row")
	}
	feed = "[" + header + "]"
	refresh(1, 0)
}
