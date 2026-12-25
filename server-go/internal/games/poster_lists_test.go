package games

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"holdexar/server-go/internal/store"
)

func TestPosterLists(t *testing.T) {
	_, db := newTestHandler(t)
	if _, err := db.Exec("CREATE TABLE app_settings(key TEXT PRIMARY KEY,value_json TEXT,updated_at DATETIME)"); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	Register(mux, db, nil, Options{Writes: &WriteDeps{Gate: store.NewWriteGate(db, filepath.Join(t.TempDir(), "gate.db"))}})
	call := func(method, query, body string, status int) map[string]any {
		t.Helper()
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(method, "/api/v1/export/poster/lists"+query, strings.NewReader(body)))
		if rec.Code != status {
			t.Fatalf("%s %s: %d %s", method, query, rec.Code, rec.Body.String())
		}
		var result map[string]any
		if status == 200 {
			if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
		}
		return result
	}
	a := "?name=" + url.QueryEscape("系列 A / 1")
	body := `{"title":"A","appids":[900003,900001,900003,999999],"region":"us","theme":"light","layout":"compact","perPage":3}`
	call("PUT", a, body, 204)
	call("PUT", a, body, 409)
	call("PUT", "?name=B", body, 204)
	call("PUT", "?name=X", strings.Replace(body, "900003", "-1", 1), 422)
	call("PUT", "?name=X", strings.Replace(body, `"title"`, `"priceMatrix"`, 1), 422)
	if len(call("GET", "", "", 200)["lists"].([]any)) != 2 {
		t.Fatal("榜单未独立保存")
	}
	before := call("GET", a, "", 200)
	ids := before["appids"].([]any)
	if len(ids) != 3 || ids[0] != float64(900003) || ids[2] != float64(999999) || before["layout"] != "compact" {
		t.Fatal(before)
	}
	if _, err := db.Exec("UPDATE game_current_prices SET price=1250,cny_fen=1250 WHERE appid=900003 AND region_code='CN'"); err != nil {
		t.Fatal(err)
	}
	rows := call("GET", a, "", 200)["items"].([]any)
	if len(rows) != 2 || rows[0].(map[string]any)["basePriceFen"] != float64(1250) {
		t.Fatal(rows)
	}
	version := "&version=" + url.QueryEscape(before["version"].(string))
	call("PUT", a+version, strings.Replace(body, "compact", "full", 1), 204)
	call("DELETE", a+version, "", 409)
	saved := call("GET", a, "", 200)
	if saved["layout"] != "full" {
		t.Fatal(saved)
	}
	call("DELETE", a+"&version="+url.QueryEscape(saved["version"].(string)), "", 204)
	call("GET", a, "", 404)
	if call("GET", "?name=B", "", 200)["layout"] != "compact" {
		t.Fatal("其他榜单被改动")
	}

	// 批量按序回查目录游戏（供关注分组载入榜单编辑器）。
	postItems := func(payload string, status int) map[string]any {
		t.Helper()
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest("POST", "/api/v1/export/poster/items", strings.NewReader(payload)))
		if rec.Code != status {
			t.Fatalf("POST items => %d %s", rec.Code, rec.Body.String())
		}
		var out map[string]any
		if status == 200 {
			if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
				t.Fatal(err)
			}
		}
		return out
	}
	batch := postItems(`{"appids":[900003,900001,900003]}`, 200)["items"].([]any)
	if len(batch) != 2 || batch[0].(map[string]any)["appid"] != float64(900003) || batch[1].(map[string]any)["appid"] != float64(900001) {
		t.Fatalf("unexpected batch items=%v", batch)
	}
	postItems(`{"appids":[]}`, 422)
	postItems(`{"appids":[-1]}`, 422)
}
