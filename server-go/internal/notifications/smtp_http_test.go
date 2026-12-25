package notifications

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSMTPHTTPEncryptsPasswordAndTestDoesNotWriteCandidates(t *testing.T) {
	var sent SMTPConfig
	s, db := deliveryFixture(t, func(_ context.Context, cfg SMTPConfig, _ string, _ string) (bool, string) {
		sent = cfg
		return true, ""
	})
	mux := http.NewServeMux()
	Register(mux, db, Options{Gate: s.gate, Delivery: s})
	request := func(method, path, body string) (int, map[string]any) {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		mux.ServeHTTP(w, r)
		var v map[string]any
		if e := json.Unmarshal(w.Body.Bytes(), &v); e != nil {
			t.Fatal(w.Body.String())
		}
		return w.Code, v
	}
	code, v := request("PUT", "/api/v1/alerts/smtp", `{"host":"capture","port":465,"user":"sender@example.test","password":"fresh-test-password","toAddr":"capture@example.test","useSsl":true}`)
	if code != 200 || v["hasPassword"] != true || v["password"] == "fresh-test-password" {
		t.Fatalf("%d %v", code, v)
	}
	var stored string
	db.QueryRow(`SELECT value_json FROM app_settings WHERE key='smtp.password'`).Scan(&stored)
	if strings.Contains(stored, "fresh-test-password") || !strings.Contains(stored, "enc1:") {
		t.Fatal("password not encrypted")
	}
	code, _ = request("POST", "/api/v1/alerts/smtp/test", `{"host":"capture","port":465,"user":"sender@example.test","password":"","toAddr":"capture@example.test","useSsl":true}`)
	if code != 200 || sent.Password != "fresh-test-password" {
		t.Fatal(code)
	}
	code, _ = request("POST", "/api/v1/notifications/test", ``)
	if code != 200 {
		t.Fatal(code)
	}
	var count int
	db.QueryRow(`SELECT COUNT(*) FROM notification_candidates`).Scan(&count)
	if count != 1 {
		t.Fatal("test polluted business candidates")
	}
	code, _ = request("POST", "/api/v1/alerts/smtp/test", `{}`)
	if code != 400 {
		t.Fatal(code)
	}
}

func TestTestMailSanitizesAuthAndConnectionErrors(t *testing.T) {
	cases := []struct {
		raw  string
		want string
	}{
		{
			raw:  "SMTPAuthenticationError: 535 Authentication failed for secret-user@example.test",
			want: "发件邮箱认证失败：请确认填写的是邮箱授权码而非登录密码（QQ/163/Gmail 等需先开启 SMTP 服务并生成授权码）",
		},
		{
			raw:  "SMTPAddressError: invalid header secret-user@example.test",
			want: "发件或收件邮箱地址格式不正确，请核对后重试",
		},
		{
			raw:  "SMTPConnectError: tls: first record does not look like a TLS handshake",
			want: "加密握手失败：请核对加密方式与端口是否匹配（SSL 通常为 465，STARTTLS 通常为 587）",
		},
		{
			raw:  "TimeoutError: dial tcp 10.0.0.99:587: i/o timeout",
			want: "连接邮件服务器超时：请检查服务器地址、端口及本机网络",
		},
		{
			raw:  "dial tcp 10.0.0.99:587: connect: connection refused",
			want: "无法连接到邮件服务器，请检查服务器地址、端口与加密方式",
		},
		{
			raw:  "SMTPDeliveryUnknown: read tcp: i/o timeout",
			want: "邮件发送结果无法确认，请先检查收件箱再决定是否重新测试",
		},
	}
	for _, tc := range cases {
		s, db := deliveryFixture(t, func(_ context.Context, _ SMTPConfig, _ string, _ string) (bool, string) {
			return false, tc.raw
		})
		mux := http.NewServeMux()
		Register(mux, db, Options{Gate: s.gate, Delivery: s})
		w := httptest.NewRecorder()
		r := httptest.NewRequest("POST", "/api/v1/alerts/smtp/test", strings.NewReader(`{"host":"10.0.0.99","port":587,"user":"sender@example.test","password":"top-secret-password","toAddr":"rcpt@example.test","useSsl":false}`))
		mux.ServeHTTP(w, r)
		var v map[string]any
		if e := json.Unmarshal(w.Body.Bytes(), &v); e != nil {
			t.Fatal(w.Body.String())
		}
		if w.Code != 400 || v["detail"] != tc.want {
			t.Fatalf("raw=%q code=%d got=%v want=%q", tc.raw, w.Code, v, tc.want)
		}
	}
}
