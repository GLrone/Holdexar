package systemx

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"holdexar/server-go/internal/access"
)

// 凭据明文与换库通道仅限本机对端：局域网会话一律 403，回环对端照常；备份创建仍对局域网开放。
func TestExportAndRestoreLoopbackOnly(t *testing.T) {
	gate, h, dir := dataTestEnv(t)
	access.SetLANEnabled(true)
	access.SetExtraHosts([]string{"192.168.1.5"})
	_ = dir

	issue := func(remote string) *http.Cookie {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/api/v1/x", nil)
		req.RemoteAddr = remote
		gate.Issue(w, req)
		return w.Result().Cookies()[0]
	}
	lanCookie := issue("192.168.1.25:51234")
	localCookie := issue("127.0.0.1:51234")

	exportPass := "hxtest-pass-" + strconv.Itoa(20261122)
	request := func(method, target, remote string, cookie *http.Cookie, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, target, strings.NewReader(body))
		req.RemoteAddr = remote
		req.AddCookie(cookie)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	lanTargets := []struct {
		method, target, body string
	}{
		{http.MethodPost, "http://192.168.1.5:28765/api/v1/export", fmt.Sprintf(`{"password":%q}`, exportPass)},
		{http.MethodGet, "http://192.168.1.5:28765/api/v1/export/download/whatever.hxexport", ""},
		{http.MethodDelete, "http://192.168.1.5:28765/api/v1/export/whatever.hxexport", ""},
		{http.MethodPost, "http://192.168.1.5:28765/api/v1/system/security/mode", `{"mode":"passphrase","passphrase":"attacker-pass-123"}`},
		{http.MethodPost, "http://192.168.1.5:28765/api/v1/system/backup/20260101-000000-hxtest-manual.db.gz/restore", ""},
	}
	for _, tc := range lanTargets {
		rec := request(tc.method, tc.target, "192.168.1.25:51234", lanCookie, tc.body)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("%s %s 局域网会话状态码=%d，应为 403; body=%s", tc.method, tc.target, rec.Code, rec.Body.String())
		}
	}

	rec := request(http.MethodPost, "http://192.168.1.5:28765/api/v1/system/backup", "192.168.1.25:51234", lanCookie, `{"Label":"hxtest"}`)
	if rec.Code == http.StatusForbidden || rec.Code == http.StatusUnauthorized {
		t.Fatalf("备份创建属局域网合法管理操作，不应被拦: %d %s", rec.Code, rec.Body.String())
	}

	localRec := request(http.MethodPost, "http://127.0.0.1:28765/api/v1/export", "127.0.0.1:51234", localCookie, fmt.Sprintf(`{"password":%q}`, exportPass))
	if localRec.Code != http.StatusOK {
		t.Fatalf("回环对端导出应照常: %d %s", localRec.Code, localRec.Body.String())
	}
	var created struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(localRec.Body.Bytes(), &created); err != nil || created.Name == "" {
		t.Fatalf("导出响应缺少文件名: %s", localRec.Body.String())
	}
	dl := request(http.MethodGet, "http://127.0.0.1:28765/api/v1/export/download/"+created.Name, "127.0.0.1:51234", localCookie, "")
	if dl.Code != http.StatusOK {
		t.Fatalf("回环对端导出下载应照常: %d %s", dl.Code, dl.Body.String())
	}
}
