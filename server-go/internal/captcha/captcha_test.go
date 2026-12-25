package captcha

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

const (
	testScriptURL = "https://captcha.example.com/sdk.js"
	testAppID     = "demo-app-01"
	testGlobal    = "ExampleCaptcha"
)

func startPage(t *testing.T) *Page {
	t.Helper()
	p, err := Start([]string{"http://127.0.0.1:28765", "http://localhost:5173"})
	if err != nil {
		t.Fatalf("启动验证页: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = p.Close(ctx)
	})
	return p
}

func verifyQuery(appID, scriptURL, global, lang string) string {
	q := url.Values{}
	if appID != "" {
		q.Set("appId", appID)
	}
	if scriptURL != "" {
		q.Set("scriptUrl", scriptURL)
	}
	if global != "" {
		q.Set("global", global)
	}
	if lang != "" {
		q.Set("lang", lang)
	}
	if len(q) == 0 {
		return ""
	}
	return "?" + q.Encode()
}

func TestPageAncestorsRejected(t *testing.T) {
	for _, origins := range [][]string{
		nil,
		{""},
		{"ftp://127.0.0.1:28765"},
		{"http://127.0.0.1:28765/index"},
		{"http://127.0.0.1:28765?x=1"},
		{"http://user@127.0.0.1:28765"},
		{"http://"},
		{"http://127.0.0.1:28765", "javascript:alert(1)"},
	} {
		if p, err := Start(origins); err == nil {
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			_ = p.Close(ctx)
			cancel()
			t.Fatalf("嵌入方源 %q 应被拒绝", origins)
		}
	}
}

func TestPageRejectsInvalidParams(t *testing.T) {
	p := startPage(t)
	cases := []struct {
		name  string
		query string
	}{
		{"missing all", ""},
		{"missing appId", verifyQuery("", testScriptURL, "", "")},
		{"missing scriptUrl", verifyQuery(testAppID, "", "", "")},
		{"bad appId", verifyQuery("bad id!", testScriptURL, "", "")},
		{"http scriptUrl", verifyQuery(testAppID, "http://captcha.example.com/sdk.js", "", "")},
		{"javascript scriptUrl", verifyQuery(testAppID, "javascript:alert(1)", "", "")},
		{"userinfo scriptUrl", verifyQuery(testAppID, "https://user@captcha.example.com/sdk.js", "", "")},
		{"fragment scriptUrl", verifyQuery(testAppID, "https://captcha.example.com/sdk.js#x", "", "")},
		{"localhost scriptUrl", verifyQuery(testAppID, "https://localhost/sdk.js", "", "")},
		{"sub localhost scriptUrl", verifyQuery(testAppID, "https://a.localhost/sdk.js", "", "")},
		{"loopback ipv4 scriptUrl", verifyQuery(testAppID, "https://127.0.0.1/sdk.js", "", "")},
		{"loopback ipv6 scriptUrl", verifyQuery(testAppID, "https://[::1]/sdk.js", "", "")},
		{"private ipv4 scriptUrl", verifyQuery(testAppID, "https://192.168.1.1/sdk.js", "", "")},
		{"csp injection host", verifyQuery(testAppID, "https://captcha.example.com;evil/sdk.js", "", "")},
		{"bad global", verifyQuery(testAppID, testScriptURL, "window.evil()", "")},
	}
	for _, tc := range cases {
		res, err := http.Get(p.URL() + tc.query)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		_ = res.Body.Close()
		if res.StatusCode != http.StatusBadRequest {
			t.Fatalf("%s: 应为 400，实际 %d", tc.name, res.StatusCode)
		}
		if csp := res.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "script-src 'self';") {
			t.Fatalf("%s: 错误响应 CSP 应仅允许 self: %q", tc.name, csp)
		}
	}
}

func TestPageServesOnlyItsOwnHost(t *testing.T) {
	p := startPage(t)
	if p.Origin() != "http://"+p.hostPort || !strings.HasPrefix(p.Origin(), "http://localhost:") ||
		p.URL() != p.Origin()+pagePath {
		t.Fatalf("验证页地址不符: %q %q", p.Origin(), p.URL())
	}
	u, _ := url.Parse(p.URL())

	// 实际监听：只应答自身主机名，他名一律 404。
	res, err := http.Get(p.URL() + verifyQuery(testAppID, testScriptURL, testGlobal, ""))
	if err != nil {
		t.Fatalf("访问验证页: %v", err)
	}
	body, _ := io.ReadAll(res.Body)
	_ = res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("验证页状态 %d", res.StatusCode)
	}
	page := string(body)
	want := `<script src="/verify.js" data-parents="http://127.0.0.1:28765 http://localhost:5173" ` +
		`data-script-url="https://captcha.example.com/sdk.js" data-app-id="demo-app-01" ` +
		`data-global="ExampleCaptcha" data-lang="zh-cn"></script>`
	if !strings.Contains(page, want) {
		t.Fatalf("验证页缺少 %q: %s", want, page)
	}

	enPath := "/verify" + verifyQuery(testAppID, testScriptURL, "", "en")
	frPath := "/verify" + verifyQuery(testAppID, testScriptURL, "", "fr")
	for _, path := range []string{"/verify.js", enPath, frPath, "/", "/verify/x", "/legacy", "/legacy.js", "/index.html"} {
		req, _ := http.NewRequest(http.MethodGet, p.Origin()+path, nil)
		req.Host = u.Host
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("访问 %s: %v", path, err)
		}
		body, _ := io.ReadAll(res.Body)
		_ = res.Body.Close()
		got := string(body)
		switch path {
		case "/verify.js":
			if res.StatusCode != http.StatusOK || !strings.Contains(got, "window.parent.postMessage") ||
				!strings.Contains(got, "window.verificationBridge") ||
				!strings.HasPrefix(res.Header.Get("Content-Type"), "text/javascript") {
				t.Fatalf("验证脚本不符: %d %q", res.StatusCode, got)
			}
		case enPath:
			if res.StatusCode != http.StatusOK || !strings.Contains(got, `data-lang="en"`) {
				t.Fatalf("英文验证页不符: %d %s", res.StatusCode, got)
			}
		case frPath:
			if res.StatusCode != http.StatusOK || !strings.Contains(got, `data-lang="zh-cn"`) {
				t.Fatalf("未知语言应回落中文: %d %s", res.StatusCode, got)
			}
		default:
			if res.StatusCode != http.StatusNotFound {
				t.Fatalf("%s 应为 404，实际 %d", path, res.StatusCode)
			}
		}
	}

	req, _ := http.NewRequest(http.MethodGet, p.URL()+verifyQuery(testAppID, testScriptURL, "", ""), nil)
	req.Host = "evil.example:" + u.Port()
	res, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("换名访问: %v", err)
	}
	_ = res.Body.Close()
	if res.StatusCode != http.StatusNotFound {
		t.Fatalf("他名访问应为 404，实际 %d", res.StatusCode)
	}
}

func TestPageHeaders(t *testing.T) {
	p := startPage(t)
	req, _ := http.NewRequest(http.MethodGet, p.URL()+verifyQuery(testAppID, testScriptURL, "", ""), nil)
	req.Host = p.hostPort
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("访问验证页: %v", err)
	}
	_ = res.Body.Close()
	h := res.Header
	csp := h.Get("Content-Security-Policy")
	want := "default-src https: 'self' data: blob:; script-src https://captcha.example.com 'self'; " +
		"style-src 'unsafe-inline'; object-src 'none'; base-uri 'none'; form-action 'none'; " +
		"frame-ancestors http://127.0.0.1:28765 http://localhost:5173"
	if csp != want {
		t.Fatalf("内容安全策略不符: %q", csp)
	}
	if h.Get("X-Frame-Options") != "" || h.Get("Referrer-Policy") != "origin" ||
		h.Get("X-Content-Type-Options") != "nosniff" || h.Get("Cache-Control") != "no-store" ||
		!strings.HasPrefix(h.Get("Content-Type"), "text/html") {
		t.Fatalf("验证页响应头不符: %v", h)
	}
}

func TestPageCloses(t *testing.T) {
	p := startPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := p.Close(ctx); err != nil {
		t.Fatalf("关闭验证页: %v", err)
	}
	if _, err := http.Get(p.URL()); err == nil {
		t.Fatalf("关闭后不应再应答")
	}
}
