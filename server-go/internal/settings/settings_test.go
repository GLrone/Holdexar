package settings

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"holdexar/server-go/internal/secretbox"
	"holdexar/server-go/internal/store"
)

func newTestEnv(t *testing.T) (*sql.DB, http.Handler) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "holdexar.db")
	db, err := store.Open(path)
	if err != nil {
		t.Fatalf("打开临时库失败：%v", err)
	}
	t.Cleanup(func() { db.Close() })
	if _, err := db.Exec(`CREATE TABLE app_settings (
    key VARCHAR(64) NOT NULL PRIMARY KEY,
    value_json TEXT,
    updated_at DATETIME
)`); err != nil {
		t.Fatalf("建表失败：%v", err)
	}
	prev := resolveDataDir
	resolveDataDir = func() string { return dir }
	t.Cleanup(func() { resolveDataDir = prev })
	gate := store.NewWriteGate(db, path)
	mux := http.NewServeMux()
	Register(mux, db, gate)
	return db, mux
}

func do(t *testing.T, h http.Handler, method, target, body string) *httptest.ResponseRecorder {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, target, reader)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func seedKV(t *testing.T, db *sql.DB, key, jsonText string) {
	t.Helper()
	if _, err := db.Exec(
		"INSERT INTO app_settings (key, value_json, updated_at) VALUES (?, ?, NULL)",
		key, jsonText); err != nil {
		t.Fatalf("种子写入失败：%v", err)
	}
}

const defaultBody = `{"account":{"steam_id":"","steam_api_key":"","has_api_key":false},` +
	`"onboarding_done":false,"auto_price":true,"backup_auto":true,"update_notified":"",` +
	`"update_skipped":"","update_notify":true,"update_auto":false,"update_beta":false,"direct_notice_seen":false,"sidebar_expand_all":false,"show_new_badges":true,` +
	`"theme":"dark","accent":"blue",` +
	`"lan_access":{"enabled":false,"env_forced":false,"has_password":false,"password_source":"none","bind_scope":"loopback","env_host_forced":false}}`

func TestGetSettingsDefaults(t *testing.T) {
	_, h := newTestEnv(t)
	rec := do(t, h, http.MethodGet, "/api/v1/settings", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("状态码 = %d, want 200", rec.Code)
	}
	if got := rec.Body.String(); got != defaultBody {
		t.Fatalf("缺省形状不一致\n got: %s\nwant: %s", got, defaultBody)
	}
}

func TestGetSettingsSeeded(t *testing.T) {
	db, h := newTestEnv(t)
	seedKV(t, db, "account.steam_id", `"76561198000000000"`)
	seedKV(t, db, "account.steam_api_key", `"abcd1234efgh"`)
	seedKV(t, db, "ui.onboarding_done", `true`)
	seedKV(t, db, "crawl.auto_price", `"false"`)
	seedKV(t, db, "ui.update_notified", `"1.2.3"`)
	seedKV(t, db, "ui.theme", `"light"`)
	rec := do(t, h, http.MethodGet, "/api/v1/settings", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("状态码 = %d, want 200", rec.Code)
	}
	want := `{"account":{"steam_id":"76561198000000000","steam_api_key":"****efgh","has_api_key":true},` +
		`"onboarding_done":true,"auto_price":true,"backup_auto":true,"update_notified":"1.2.3",` +
		`"update_skipped":"","update_notify":true,"update_auto":false,"update_beta":false,"direct_notice_seen":false,"sidebar_expand_all":false,"show_new_badges":true,` +
		`"theme":"light","accent":"blue",` +
		`"lan_access":{"enabled":false,"env_forced":false,"has_password":false,"password_source":"none","bind_scope":"loopback","env_host_forced":false}}`
	if got := rec.Body.String(); got != want {
		t.Fatalf("种子形状不一致\n got: %s\nwant: %s", got, want)
	}
}

func TestGetSettingsUndecryptableKeyDegrades(t *testing.T) {
	db, h := newTestEnv(t)
	seedKV(t, db, "account.steam_api_key", `"enc1:QUJDREVGR0g"`)
	rec := do(t, h, http.MethodGet, "/api/v1/settings", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("状态码 = %d, want 200", rec.Code)
	}
	var resp settingsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("响应解析失败：%v", err)
	}
	if resp.Account.HasAPIKey || resp.Account.SteamAPIKey != "" {
		t.Fatalf("解密失败降级形状不符：%+v", resp.Account)
	}
}

func TestPutSecretKeyRoundTrip(t *testing.T) {
	db, h := newTestEnv(t)
	rec := do(t, h, http.MethodPut, "/api/v1/settings", `{"account":{"steam_api_key":" sk-test-abcd1234 "}}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("状态码 = %d, body %s", rec.Code, rec.Body.String())
	}

	var stored string
	if err := db.QueryRow(
		"SELECT value_json FROM app_settings WHERE key = ?", keySteamAPIKey).Scan(&stored); err != nil {
		t.Fatalf("读回失败：%v", err)
	}
	if !strings.HasPrefix(stored, `"enc1:`) {
		t.Fatalf("库内应为 enc1: 密文，实际 %s", stored)
	}
	token := strings.Trim(stored, `"`)

	var resp settingsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("响应解析失败：%v", err)
	}
	if resp.Account.SteamAPIKey != "****1234" || !resp.Account.HasAPIKey {
		t.Fatalf("掩码回显不符：%+v", resp.Account)
	}

	plain, err := secretbox.DecryptSecretIn(resolveDataDir(), token, secretbox.SecretPurpose(keySteamAPIKey))
	if err != nil {
		t.Fatalf("密文解密失败：%v", err)
	}
	if plain != "sk-test-abcd1234" {
		t.Fatalf("还原明文不符：%q", plain)
	}

	before := stored
	if rec := do(t, h, http.MethodPut, "/api/v1/settings", `{"account":{"steam_api_key":"****1234"}}`); rec.Code != http.StatusOK {
		t.Fatalf("掩码回显请求状态码 = %d", rec.Code)
	}
	var after string
	if err := db.QueryRow(
		"SELECT value_json FROM app_settings WHERE key = ?", keySteamAPIKey).Scan(&after); err != nil {
		t.Fatalf("读回失败：%v", err)
	}
	if after != before {
		t.Fatalf("掩码回显不应落库：%s -> %s", before, after)
	}

	if rec := do(t, h, http.MethodPut, "/api/v1/settings", `{"account":{"steam_api_key":"  "}}`); rec.Code != http.StatusOK {
		t.Fatalf("空串请求状态码 = %d", rec.Code)
	}
	if err := db.QueryRow(
		"SELECT value_json FROM app_settings WHERE key = ?", keySteamAPIKey).Scan(&after); err != nil {
		t.Fatalf("读回失败：%v", err)
	}
	if after != before {
		t.Fatalf("空串不应落库：%s -> %s", before, after)
	}
}

func TestGetSeededRealTokenMask(t *testing.T) {
	db, h := newTestEnv(t)
	token, err := secretbox.EncryptSecretIn(resolveDataDir(), "seedkey9999", secretbox.SecretPurpose(keySteamAPIKey))
	if err != nil {
		t.Fatalf("种子密文生成失败：%v", err)
	}
	seedKV(t, db, keySteamAPIKey, fmt.Sprintf("%q", token))
	rec := do(t, h, http.MethodGet, "/api/v1/settings", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("状态码 = %d, want 200", rec.Code)
	}
	var resp settingsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("响应解析失败：%v", err)
	}
	if resp.Account.SteamAPIKey != "****9999" || !resp.Account.HasAPIKey {
		t.Fatalf("存量密文掩码不符：%+v", resp.Account)
	}
}

func TestPutSettingsRoundTrip(t *testing.T) {
	db, h := newTestEnv(t)
	body := `{"account":{"steam_id":" 76561198 ","steam_api_key":"sk-real-9988"},` +
		`"onboarding_done":true,"auto_price":false,"backup_auto":false,` +
		`"update_notified":" 1.2.3 ","update_skipped":" 9.9.9 ",` +
		`"update_notify":false,"update_auto":true,"direct_notice_seen":true,"theme":"light"}`
	rec := do(t, h, http.MethodPut, "/api/v1/settings", body)
	if rec.Code != http.StatusOK {
		t.Fatalf("状态码 = %d, body %s", rec.Code, rec.Body.String())
	}
	var resp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("响应解析失败：%v", err)
	}
	acct := resp["account"].(map[string]any)
	if acct["steam_id"] != "76561198" {
		t.Fatalf("steam_id = %v, want 76561198（去空白）", acct["steam_id"])
	}
	if acct["steam_api_key"] != "****9988" || acct["has_api_key"] != true {
		t.Fatalf("凭据掩码回显不符：%+v", acct)
	}
	checks := []struct {
		key  string
		want any
	}{
		{"onboarding_done", true}, {"auto_price", false}, {"backup_auto", false},
		{"update_notified", "1.2.3"}, {"update_skipped", "9.9.9"},
		{"update_notify", false}, {"update_auto", true},
		{"direct_notice_seen", true}, {"theme", "light"},
	}
	for _, c := range checks {
		if got := resp[c.key]; got != c.want {
			t.Fatalf("%s = %v, want %v", c.key, got, c.want)
		}
	}

	var raw, updated string
	if err := db.QueryRow(
		"SELECT value_json, CAST(updated_at AS TEXT) FROM app_settings WHERE key = ?", keyTheme).
		Scan(&raw, &updated); err != nil {
		t.Fatalf("读回失败：%v", err)
	}
	if raw != `"light"` {
		t.Fatalf("value_json = %s, want \"light\"", raw)
	}
	if len(updated) != 26 || updated[10] != ' ' || updated[19] != '.' {
		t.Fatalf("updated_at = %q, want 北京裸时刻 YYYY-MM-DD HH:MM:SS.ffffff", updated)
	}

	rec2 := do(t, h, http.MethodGet, "/api/v1/settings", "")
	if rec2.Body.String() != rec.Body.String() {
		t.Fatalf("写后读与二次 GET 不一致\n after: %s\n again: %s", rec.Body.String(), rec2.Body.String())
	}
}

func TestPutSkipsGateWhenNothingToWrite(t *testing.T) {
	db, h := newTestEnv(t)
	for _, body := range []string{`{}`, `{"theme":null,"onboarding_done":null}`} {
		rec := do(t, h, http.MethodPut, "/api/v1/settings", body)
		if rec.Code != http.StatusOK {
			t.Fatalf("body %s: 状态码 = %d", body, rec.Code)
		}
	}
	var n int
	if err := db.QueryRow("SELECT COUNT(*) FROM app_settings").Scan(&n); err != nil {
		t.Fatalf("计数失败：%v", err)
	}
	if n != 0 {
		t.Fatalf("空写入不应落行，实际 %d 行", n)
	}
	if got := do(t, h, http.MethodGet, "/api/v1/settings", "").Body.String(); got != defaultBody {
		t.Fatalf("空写入后形状应仍为缺省：%s", got)
	}
}

func TestPutValidationShapes(t *testing.T) {
	_, h := newTestEnv(t)
	cases := []struct {
		name string
		body string
		want string
	}{
		{"非法JSON", `{bad`, "JSON"},
		{"顶层非对象", `[1]`, "JSON"},
		{"theme数字", `{"theme":123}`, "theme"},
		{"强调色类型", `{"accent":123}`, "accent"},
		{"未知强调色", `{"accent":"red","theme":"light"}`, "accent"},
		{"布尔字符串越界", `{"auto_price":"maybe"}`, "auto_price"},
		{"布尔整数越界", `{"auto_price":2}`, "auto_price"},
		{"布尔浮点越界", `{"auto_price":1.5}`, "auto_price"},
		{"多字段校验失败", `{"theme":123,"onboarding_done":"maybe"}`, "必须为"},
		{"account非对象", `{"account":"x"}`, "account"},
		{"account内层类型", `{"account":{"steam_id":123}}`, "steam_id"},
		{"空body", ``, "JSON"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := do(t, h, http.MethodPut, "/api/v1/settings", tc.body)
			if rec.Code != http.StatusUnprocessableEntity {
				t.Fatalf("状态码 = %d, want 422", rec.Code)
			}
			var resp struct {
				Detail string `json:"detail"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
				t.Fatalf("422 响应解析失败：%v (%s)", err, rec.Body.String())
			}
			if strings.TrimSpace(resp.Detail) == "" || !strings.Contains(resp.Detail, tc.want) {
				t.Fatalf("422 detail 不符：got %q, want contains %q", resp.Detail, tc.want)
			}
		})
	}
}

func TestPutLaxBoolAndNullSemantics(t *testing.T) {
	db, h := newTestEnv(t)
	cases := []struct {
		body string
		want string
	}{
		{`{"onboarding_done":"TRUE"}`, `true`},
		{`{"onboarding_done":0}`, `false`},
		{`{"onboarding_done":"Off"}`, `false`},
	}
	for i, tc := range cases {
		rec := do(t, h, http.MethodPut, "/api/v1/settings", tc.body)
		if rec.Code != http.StatusOK {
			t.Fatalf("case %d: 状态码 = %d, body %s", i, rec.Code, rec.Body.String())
		}
		var raw string
		if err := db.QueryRow(
			"SELECT value_json FROM app_settings WHERE key = ?", keyOnboardingDone).Scan(&raw); err != nil {
			t.Fatalf("case %d: 读回失败：%v", i, err)
		}
		if raw != tc.want {
			t.Fatalf("case %d: value_json = %s, want %s", i, raw, tc.want)
		}
	}
}

func TestPutExplicitNullWritesNothing(t *testing.T) {
	db, h := newTestEnv(t)
	rec := do(t, h, http.MethodPut, "/api/v1/settings", `{"onboarding_done":null,"theme":null}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("状态码 = %d, body %s", rec.Code, rec.Body.String())
	}
	var n int
	if err := db.QueryRow("SELECT COUNT(*) FROM app_settings").Scan(&n); err != nil {
		t.Fatalf("计数失败：%v", err)
	}
	if n != 0 {
		t.Fatalf("显式 null 不应落行，实际 %d 行", n)
	}
}

func TestAccentRoundTrip(t *testing.T) {
	db, h := newTestEnv(t)
	seedKV(t, db, "ui.accent", `"unknown"`)
	const path = "/api/v1/settings"
	check := func(rec *httptest.ResponseRecorder, want string) {
		t.Helper()
		var result map[string]any
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &result) != nil || result["accent"] != want || result["theme"] != "dark" {
			t.Fatalf("want %s in dark mode, got %d %s", want, rec.Code, rec.Body.String())
		}
	}
	check(do(t, h, http.MethodGet, path, ""), "blue")
	for _, accent := range []string{"jade", "rose", "violet", "blue"} {
		check(do(t, h, http.MethodPut, path, `{"accent":"`+accent+`"}`), accent)
		check(do(t, h, http.MethodGet, path, ""), accent)
	}
}

func TestPutInvalidThemeIgnored(t *testing.T) {
	_, h := newTestEnv(t)
	rec := do(t, h, http.MethodPut, "/api/v1/settings", `{"theme":"blue"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("状态码 = %d, want 200", rec.Code)
	}
	var resp settingsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("响应解析失败：%v", err)
	}
	if resp.Theme != "dark" {
		t.Fatalf("异常主题应被忽略，theme = %q", resp.Theme)
	}
}

func TestPutConcurrentNoDeadlock(t *testing.T) {
	_, h := newTestEnv(t)
	srv := httptest.NewServer(h)
	defer srv.Close()

	boolFields := []string{"onboarding_done", "auto_price", "backup_auto", "update_notify", "update_auto", "direct_notice_seen"}
	var wg sync.WaitGroup
	errCh := make(chan error, 64)
	for _, field := range boolFields {
		wg.Add(1)
		go func(field string) {
			defer wg.Done()
			resp, err := srv.Client().Do(mustRequest(field, srv.URL+"/api/v1/settings", `{"`+field+`":true}`))
			if err != nil {
				errCh <- fmt.Errorf("%s: %w", field, err)
				return
			}
			resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				errCh <- fmt.Errorf("%s: 状态码 %d", field, resp.StatusCode)
			}
		}(field)
	}
	for i := 0; i < 16; i++ {
		theme := "dark"
		if i%2 == 1 {
			theme = "light"
		}
		wg.Add(1)
		go func(theme string) {
			defer wg.Done()
			resp, err := srv.Client().Do(mustRequest("theme", srv.URL+"/api/v1/settings", `{"theme":"`+theme+`"}`))
			if err != nil {
				errCh <- fmt.Errorf("theme: %w", err)
				return
			}
			resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				errCh <- fmt.Errorf("theme: 状态码 %d", resp.StatusCode)
			}
		}(theme)
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		resp, err := srv.Client().Do(mustRequest("account", srv.URL+"/api/v1/settings", `{"account":{"steam_id":"76561198000000001"}}`))
		if err != nil {
			errCh <- fmt.Errorf("account: %w", err)
			return
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			errCh <- fmt.Errorf("account: 状态码 %d", resp.StatusCode)
		}
	}()
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatal(err)
	}

	rec := do(t, h, http.MethodGet, "/api/v1/settings", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("终态读取状态码 = %d", rec.Code)
	}
	var resp settingsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("响应解析失败：%v", err)
	}
	values := []bool{resp.OnboardingDone, resp.AutoPrice, resp.BackupAuto, resp.UpdateNotify, resp.UpdateAuto, resp.DirectNoticeSeen}
	if !values[0] || !values[1] || !values[2] || !values[3] || !values[4] || !values[5] {
		t.Fatalf("独立字段写入有丢失：%+v", resp)
	}
	if resp.Theme != "dark" && resp.Theme != "light" {
		t.Fatalf("theme 越界：%q", resp.Theme)
	}
	if resp.Account.SteamID != "76561198000000001" {
		t.Fatalf("steam_id 丢失：%q", resp.Account.SteamID)
	}
}

func mustRequest(name, url, body string) *http.Request {
	req, err := http.NewRequest(http.MethodPut, url, strings.NewReader(body))
	if err != nil {
		panic(fmt.Sprintf("%s: %v", name, err))
	}
	req.Header.Set("Content-Type", "application/json")
	return req
}

func TestPutSidebarExpandAllRoundTrip(t *testing.T) {
	_, h := newTestEnv(t)
	rec := do(t, h, http.MethodPut, "/api/v1/settings", `{"sidebar_expand_all":true}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT sidebar_expand_all=true 状态码=%d body=%s", rec.Code, rec.Body.String())
	}
	var got struct {
		SidebarExpandAll bool `json:"sidebar_expand_all"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || !got.SidebarExpandAll {
		t.Fatalf("PUT 响应未生效: %s", rec.Body.String())
	}
	getRec := do(t, h, http.MethodGet, "/api/v1/settings", "")
	if err := json.Unmarshal(getRec.Body.Bytes(), &got); err != nil || !got.SidebarExpandAll {
		t.Fatalf("GET 未持久化 sidebar_expand_all: %s", getRec.Body.String())
	}
	offRec := do(t, h, http.MethodPut, "/api/v1/settings", `{"sidebar_expand_all":false}`)
	if err := json.Unmarshal(offRec.Body.Bytes(), &got); err != nil || got.SidebarExpandAll {
		t.Fatalf("PUT sidebar_expand_all=false 未关闭: %s", offRec.Body.String())
	}
}

func TestPutUpdateBetaRoundTrip(t *testing.T) {
	db, h := newTestEnv(t)
	rec := do(t, h, http.MethodPut, "/api/v1/settings", `{"update_beta":true}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT update_beta=true 状态码=%d body=%s", rec.Code, rec.Body.String())
	}
	var got struct {
		UpdateBeta bool `json:"update_beta"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || !got.UpdateBeta {
		t.Fatalf("PUT 响应未生效: %s", rec.Body.String())
	}
	if v, err := ReadBool(t.Context(), db, KeyUpdateBeta, false); err != nil || !v {
		t.Fatalf("ReadBool(%s) = (%v, %v), want (true, nil)", KeyUpdateBeta, v, err)
	}
	offRec := do(t, h, http.MethodPut, "/api/v1/settings", `{"update_beta":false}`)
	if err := json.Unmarshal(offRec.Body.Bytes(), &got); err != nil || got.UpdateBeta {
		t.Fatalf("PUT update_beta=false 未关闭: %s", offRec.Body.String())
	}
}

func TestPutShowNewBadgesRoundTrip(t *testing.T) {
	db, h := newTestEnv(t)
	var got struct {
		ShowNewBadges bool `json:"show_new_badges"`
	}
	getRec := do(t, h, http.MethodGet, "/api/v1/settings", "")
	if err := json.Unmarshal(getRec.Body.Bytes(), &got); err != nil || !got.ShowNewBadges {
		t.Fatalf("默认 show_new_badges 应为 true: %s", getRec.Body.String())
	}
	offRec := do(t, h, http.MethodPut, "/api/v1/settings", `{"show_new_badges":false}`)
	if offRec.Code != http.StatusOK {
		t.Fatalf("PUT show_new_badges=false 状态码=%d body=%s", offRec.Code, offRec.Body.String())
	}
	if err := json.Unmarshal(offRec.Body.Bytes(), &got); err != nil || got.ShowNewBadges {
		t.Fatalf("PUT show_new_badges=false 未关闭: %s", offRec.Body.String())
	}
	if v, err := ReadBool(t.Context(), db, KeyShowNewBadges, true); err != nil || v {
		t.Fatalf("ReadBool(%s) = (%v, %v), want (false, nil)", KeyShowNewBadges, v, err)
	}
	onRec := do(t, h, http.MethodPut, "/api/v1/settings", `{"show_new_badges":true}`)
	if err := json.Unmarshal(onRec.Body.Bytes(), &got); err != nil || !got.ShowNewBadges {
		t.Fatalf("PUT show_new_badges=true 未开启: %s", onRec.Body.String())
	}
}
