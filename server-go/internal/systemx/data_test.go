package systemx

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"holdexar/server-go/internal/access"
	"holdexar/server-go/internal/secretbox"
	"holdexar/server-go/internal/store"
)

func dataTestEnv(t *testing.T) (*access.Gate, http.Handler, string) {
	t.Helper()
	access.ResetUnlockState()
	access.SetLANEnabled(false)
	access.SetExtraHosts(nil)
	secretbox.ResetState()
	t.Cleanup(func() {
		access.ResetUnlockState()
		access.SetLANEnabled(false)
		access.SetExtraHosts(nil)
		secretbox.ResetState()
	})

	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "holdexar.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err := store.InitializeFreshDatabase(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	gate := access.New()
	writeGate := store.NewWriteGate(db, filepath.Join(dir, "gate.lock"))
	t.Cleanup(func() { writeGate.Close() })
	mux := http.NewServeMux()
	RegisterData(mux, db, writeGate, gate, dir, nil, func() {}, func() []int64 { return nil }, func() string { return "" }, dir)
	return gate, gate.Middleware(mux), dir
}

func TestSecurityLockRotatesAndIssuesFreshSession(t *testing.T) {
	gate, h, dir := dataTestEnv(t)
	master := make([]byte, 32)
	recFile, err := secretbox.WrapPassphrase(master, "pass-123456")
	if err != nil {
		t.Fatal(err)
	}
	if err := secretbox.WriteRecord(dir, recFile); err != nil {
		t.Fatal(err)
	}
	secretbox.LoadUnlockedKey(master)

	issue := func() *http.Cookie {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/api/v1/system/security", nil)
		req.RemoteAddr = "127.0.0.1:51234"
		gate.Issue(w, req)
		return w.Result().Cookies()[0]
	}
	c1 := issue()
	c2 := issue()

	lockRec := httptest.NewRecorder()
	lockReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:28765/api/v1/system/security/lock", nil)
	lockReq.RemoteAddr = "127.0.0.1:51234"
	lockReq.AddCookie(c1)
	h.ServeHTTP(lockRec, lockReq)
	if lockRec.Code != http.StatusOK {
		t.Fatalf("security/lock 状态码=%d body=%s", lockRec.Code, lockRec.Body.String())
	}
	cookies := lockRec.Result().Cookies()
	if len(cookies) != 1 || cookies[0].Name != access.SessionCookie {
		t.Fatalf("security/lock 应重签新会话 Cookie: %+v", cookies)
	}
	cNew := cookies[0]
	if cNew.Value == c1.Value || cNew.Value == c2.Value {
		t.Fatalf("security/lock 下发的 Cookie 未轮换")
	}

	for name, tc := range map[string]struct {
		cookie *http.Cookie
		want   int
	}{
		"old-1": {c1, http.StatusUnauthorized},
		"old-2": {c2, http.StatusUnauthorized},
		"fresh": {cNew, http.StatusOK},
	} {
		r := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:28765/api/v1/system/security", nil)
		req.RemoteAddr = "127.0.0.1:51234"
		req.AddCookie(tc.cookie)
		h.ServeHTTP(r, req)
		if r.Code != tc.want {
			t.Fatalf("%s 状态码=%d，应为 %d", name, r.Code, tc.want)
		}
	}

	if locked, err := secretbox.IsLocked(dir); err != nil || !locked {
		t.Fatalf("lock 后主密钥应处于锁定态: locked=%v err=%v", locked, err)
	}
}

func TestSecurityUnlockPerPeerRateLimit(t *testing.T) {
	gate, h, dir := dataTestEnv(t)
	access.SetLANEnabled(true)
	access.SetExtraHosts([]string{"192.168.1.5"})

	master := make([]byte, 32)
	recFile, err := secretbox.WrapPassphrase(master, "right-pass-123")
	if err != nil {
		t.Fatal(err)
	}
	if err := secretbox.WriteRecord(dir, recFile); err != nil {
		t.Fatal(err)
	}

	w := httptest.NewRecorder()
	remoteIssue := httptest.NewRequest(http.MethodGet, "/api/v1/x", nil)
	remoteIssue.RemoteAddr = "192.168.1.25:51234"
	gate.Issue(w, remoteIssue)
	remoteCookie := w.Result().Cookies()[0]

	w2 := httptest.NewRecorder()
	localIssue := httptest.NewRequest(http.MethodGet, "/api/v1/x", nil)
	localIssue.RemoteAddr = "127.0.0.1:51234"
	gate.Issue(w2, localIssue)
	localCookie := w2.Result().Cookies()[0]

	postUnlockSec := func(host, remoteAddr, pass string, cookie *http.Cookie) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "http://"+host+"/api/v1/system/security/unlock", strings.NewReader(`{"passphrase":"`+pass+`"}`))
		req.Host = host
		req.RemoteAddr = remoteAddr
		req.AddCookie(cookie)
		h.ServeHTTP(rec, req)
		return rec
	}

	for range 5 {
		if rec := postUnlockSec("192.168.1.5:28765", "192.168.1.25:51234", "wrong", remoteCookie); rec.Code != http.StatusBadRequest {
			t.Fatalf("错口令状态码=%d，应为 400", rec.Code)
		}
	}
	if rec := postUnlockSec("192.168.1.5:28765", "192.168.1.25:51234", "right-pass-123", remoteCookie); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("限速对端应 429，实际=%d body=%s", rec.Code, rec.Body.String())
	} else if !strings.Contains(rec.Body.String(), "尝试过于频繁，请稍后再试") || strings.Contains(rec.Body.String(), "秒后可重试") {
		t.Fatalf("429 响应不得回显精确剩余秒数: %s", rec.Body.String())
	}

	if rec := postUnlockSec("127.0.0.1:28765", "127.0.0.1:51234", "right-pass-123", localCookie); rec.Code != http.StatusOK {
		t.Fatalf("回环解锁应不受远端限速影响: %d %s", rec.Code, rec.Body.String())
	} else {
		var body map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &body)
		if body["ok"] != true {
			t.Fatalf("回环解锁返回体异常: %s", rec.Body.String())
		}
	}
	if access.UnlockLockedSeconds("192.168.1.25") <= 0 {
		t.Fatal("回环解锁成功不应清除远端攻击者的限速窗口")
	}
}

func TestExportHTMLAndXlsxCustomFilenameDownload(t *testing.T) {
	gate, h, _ := dataTestEnv(t)

	w := httptest.NewRecorder()
	seedReq := httptest.NewRequest(http.MethodGet, "/api/v1/system/security", nil)
	seedReq.RemoteAddr = "127.0.0.1:51234"
	gate.Issue(w, seedReq)
	cookie := w.Result().Cookies()[0]

	doReq := func(method, target, body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		var r *http.Request
		if body != "" {
			r = httptest.NewRequest(method, "http://127.0.0.1:28765"+target, strings.NewReader(body))
			r.Header.Set("Content-Type", "application/json")
		} else {
			r = httptest.NewRequest(method, "http://127.0.0.1:28765"+target, nil)
		}
		r.RemoteAddr = "127.0.0.1:51234"
		r.AddCookie(cookie)
		h.ServeHTTP(rec, r)
		return rec
	}

	// HTML 自定义中文文件名创建 + 下载头 + 删除
	rec := doReq(http.MethodPost, "/api/v1/export/html", `{"fileName":"2026 夏促报告","title":"测试标题"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /export/html=%d body=%s", rec.Code, rec.Body.String())
	}
	var htmlRes struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &htmlRes); err != nil || htmlRes.Name != "2026 夏促报告.html" {
		t.Fatalf("unexpected html create response: %s", rec.Body.String())
	}

	dlHTML := doReq(http.MethodGet, "/api/v1/export/html/download/"+url.PathEscape(htmlRes.Name), "")
	if dlHTML.Code != http.StatusOK {
		t.Fatalf("GET html download=%d body=%s", dlHTML.Code, dlHTML.Body.String())
	}
	cdHTML := dlHTML.Header().Get("Content-Disposition")
	if !strings.Contains(cdHTML, `attachment; filename="`) || !strings.Contains(cdHTML, "filename*=UTF-8''"+encodeRFC5987(htmlRes.Name)) {
		t.Fatalf("unexpected html Content-Disposition: %s", cdHTML)
	}
	if del := doReq(http.MethodDelete, "/api/v1/export/html/"+url.PathEscape(htmlRes.Name), ""); del.Code != http.StatusOK {
		t.Fatalf("DELETE html=%d body=%s", del.Code, del.Body.String())
	}

	// Excel 自定义中文文件名创建 + 列表 + 下载头 + 删除
	recX := doReq(http.MethodPost, "/api/v1/export/xlsx", `{"fileName":"冬促低价表","author":"Holdexar","onlyGames":true}`)
	if recX.Code != http.StatusOK {
		t.Fatalf("POST /export/xlsx=%d body=%s", recX.Code, recX.Body.String())
	}
	var xlsxRes struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(recX.Body.Bytes(), &xlsxRes); err != nil || xlsxRes.Name != "冬促低价表.xlsx" {
		t.Fatalf("unexpected xlsx create response: %s", recX.Body.String())
	}

	listX := doReq(http.MethodGet, "/api/v1/export/xlsx/list", "")
	if listX.Code != http.StatusOK || !strings.Contains(listX.Body.String(), "冬促低价表.xlsx") {
		t.Fatalf("GET /export/xlsx/list=%d body=%s", listX.Code, listX.Body.String())
	}

	dlX := doReq(http.MethodGet, "/api/v1/export/xlsx/download/"+url.PathEscape(xlsxRes.Name), "")
	if dlX.Code != http.StatusOK {
		t.Fatalf("GET xlsx download=%d body=%s", dlX.Code, dlX.Body.String())
	}
	if ct := dlX.Header().Get("Content-Type"); !strings.Contains(ct, "spreadsheetml.sheet") {
		t.Fatalf("unexpected xlsx Content-Type: %s", ct)
	}
	cdX := dlX.Header().Get("Content-Disposition")
	if !strings.Contains(cdX, `attachment; filename="`) || !strings.Contains(cdX, "filename*=UTF-8''"+encodeRFC5987(xlsxRes.Name)) {
		t.Fatalf("unexpected xlsx Content-Disposition: %s", cdX)
	}
	if del := doReq(http.MethodDelete, "/api/v1/export/xlsx/"+url.PathEscape(xlsxRes.Name), ""); del.Code != http.StatusOK {
		t.Fatalf("DELETE xlsx=%d body=%s", del.Code, del.Body.String())
	}
}

func TestExportDirDefaultCustomAndLANIsolation(t *testing.T) {
	gate, h, dir := dataTestEnv(t)
	access.SetLANEnabled(true)
	access.SetExtraHosts([]string{"192.168.1.5"})

	issue := func(remote string) *http.Cookie {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodGet, "/api/v1/system/security", nil)
		r.RemoteAddr = remote
		gate.Issue(w, r)
		return w.Result().Cookies()[0]
	}
	localCookie := issue("127.0.0.1:51234")
	lanCookie := issue("192.168.1.42:51234")

	doLocal := func(method, target, body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		var r *http.Request
		if body != "" {
			r = httptest.NewRequest(method, "http://127.0.0.1:28765"+target, strings.NewReader(body))
			r.Header.Set("Content-Type", "application/json")
		} else {
			r = httptest.NewRequest(method, "http://127.0.0.1:28765"+target, nil)
		}
		r.RemoteAddr = "127.0.0.1:51234"
		r.AddCookie(localCookie)
		h.ServeHTTP(rec, r)
		return rec
	}

	// 默认路径 = <installRoot>/exports
	rec := doLocal(http.MethodGet, "/api/v1/export/dir", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /export/dir=%d body=%s", rec.Code, rec.Body.String())
	}
	var st exportDirState
	if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	wantDef := filepath.Join(dir, "exports")
	if st.Dir != wantDef || st.DefaultDir != wantDef || st.IsCustom {
		t.Fatalf("unexpected default export dir: %+v want %s", st, wantDef)
	}

	// 相对路径被拒
	if bad := doLocal(http.MethodPut, "/api/v1/export/dir", `{"dir":"relative/path"}`); bad.Code != http.StatusBadRequest {
		t.Fatalf("relative path should be 400, got %d", bad.Code)
	}

	// 局域网请求：GET 脱敏不回显宿主机路径，PUT 403
	lanGet := httptest.NewRecorder()
	lanReq := httptest.NewRequest(http.MethodGet, "http://192.168.1.5:28765/api/v1/export/dir", nil)
	lanReq.RemoteAddr = "192.168.1.42:51234"
	lanReq.AddCookie(lanCookie)
	h.ServeHTTP(lanGet, lanReq)
	var lanSt exportDirState
	_ = json.Unmarshal(lanGet.Body.Bytes(), &lanSt)
	if lanSt.Dir != "" || lanSt.DefaultDir != "" || lanSt.CanOpen || lanSt.CanPick {
		t.Fatalf("LAN GET leaked host export path: %+v", lanSt)
	}
	lanPut := httptest.NewRecorder()
	lanPutReq := httptest.NewRequest(http.MethodPut, "http://192.168.1.5:28765/api/v1/export/dir", strings.NewReader(`{"dir":""}`))
	lanPutReq.RemoteAddr = "192.168.1.42:51234"
	lanPutReq.AddCookie(lanCookie)
	h.ServeHTTP(lanPut, lanPutReq)
	if lanPut.Code != http.StatusForbidden {
		t.Fatalf("LAN PUT /export/dir expected 403, got %d", lanPut.Code)
	}

	// 自定义目录生效：HTML & Excel 均直接落盘到自定义目录
	customDir := filepath.Join(t.TempDir(), "自定义导出")
	bodyBytes, _ := json.Marshal(map[string]string{"dir": customDir})
	putRec := doLocal(http.MethodPut, "/api/v1/export/dir", string(bodyBytes))
	if putRec.Code != http.StatusOK {
		t.Fatalf("PUT custom dir=%d body=%s", putRec.Code, putRec.Body.String())
	}
	var customSt exportDirState
	_ = json.Unmarshal(putRec.Body.Bytes(), &customSt)
	if !customSt.IsCustom || customSt.Dir == "" {
		t.Fatalf("expected custom dir state: %+v", customSt)
	}
	if r := doLocal(http.MethodPost, "/api/v1/export/html", `{"fileName":"自定义目录报告"}`); r.Code != http.StatusOK {
		t.Fatalf("POST html in custom dir=%d body=%s", r.Code, r.Body.String())
	}
	if r := doLocal(http.MethodPost, "/api/v1/export/xlsx", `{"fileName":"自定义目录表格"}`); r.Code != http.StatusOK {
		t.Fatalf("POST xlsx in custom dir=%d body=%s", r.Code, r.Body.String())
	}
	if _, err := os.Stat(filepath.Join(customSt.Dir, "自定义目录报告.html")); err != nil {
		t.Fatalf("html not written to custom dir: %v", err)
	}
	if _, err := os.Stat(filepath.Join(customSt.Dir, "自定义目录表格.xlsx")); err != nil {
		t.Fatalf("xlsx not written to custom dir: %v", err)
	}

	// 恢复默认目录
	resetRec := doLocal(http.MethodPut, "/api/v1/export/dir", `{"dir":""}`)
	if resetRec.Code != http.StatusOK {
		t.Fatalf("reset dir=%d body=%s", resetRec.Code, resetRec.Body.String())
	}
	var resetSt exportDirState
	_ = json.Unmarshal(resetRec.Body.Bytes(), &resetSt)
	if resetSt.IsCustom || resetSt.Dir != wantDef {
		t.Fatalf("expected reset to default %s, got %+v", wantDef, resetSt)
	}
}
