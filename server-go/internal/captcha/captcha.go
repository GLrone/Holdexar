// Package captcha 在独立回环端口提供人机验证页：验证码由第三方脚本绘制，与主程序不同源，只回传验证结果。
package captcha

import (
	"context"
	"errors"
	"fmt"
	"html/template"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// host 验证页的主机名：与主程序的 127.0.0.1 不同站，第三方脚本带不上主程序会话。
const host = "localhost"

const (
	pagePath   = "/verify"
	scriptPath = "/verify.js"
)

var (
	appIDPattern  = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)
	globalPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,63}$`)
)

var pageTmpl = template.Must(template.New("page").Parse(
	`<!doctype html><html><head><meta charset="utf-8">` +
		`<meta name="viewport" content="width=device-width,initial-scale=1">` +
		`</head><body><script src="{{.Script}}" data-parents="{{.Parents}}" data-script-url="{{.ScriptURL}}" data-app-id="{{.AppID}}" data-global="{{.Global}}" data-lang="{{.Lang}}"></script>` +
		`</body></html>`,
))

// script 加载外部验证脚本并把结果回传给每个允许的嵌入方源，其余源收不到。
const script = `(function () {
  var me = document.currentScript;
  var parents = (me.dataset.parents || '').split(' ').filter(Boolean);
  var scriptUrl = me.dataset.scriptUrl || '';
  var appId = me.dataset.appId || '';
  var globalName = me.dataset.global || '';
  var lang = me.dataset.lang || 'zh-cn';
  var tell = function (kind, extra) {
    var msg = { kind: kind };
    for (var k in extra || {}) msg[k] = extra[k];
    for (var i = 0; i < parents.length; i++) window.parent.postMessage(msg, parents[i]);
  };
  var fail = function () { tell('error'); };
  if (!scriptUrl || !appId) return fail();
  window.verificationBridge = { report: tell, appId: appId, lang: lang };
  var sdk = document.createElement('script');
  var timer = setTimeout(fail, 20000);
  sdk.onload = function () {
    clearTimeout(timer);
    if (!globalName) return;
    var Ctor = window[globalName];
    if (typeof Ctor !== 'function') return fail();
    try {
      var widget = new Ctor(appId, function (res) {
        if (res && res.ret === 0 && res.ticket && res.randstr) tell('passed', { ticket: String(res.ticket), randstr: String(res.randstr) });
        else tell('closed');
      }, { userLanguage: lang });
      if (widget && typeof widget.show === 'function') widget.show();
    } catch (e) { fail(); }
  };
  sdk.onerror = function () { clearTimeout(timer); fail(); };
  sdk.src = scriptUrl;
  document.head.appendChild(sdk);
})();`

// Page 人机验证页服务，地址只在进程存活期内有效。
type Page struct {
	origin, hostPort string
	parents          string
	srv              *http.Server
}

// Start 在回环随机端口提供验证页；ancestors 是允许嵌入它的主程序源（scheme://host[:port]）。
func Start(ancestors []string) (*Page, error) {
	parents, err := ancestorsPolicy(ancestors)
	if err != nil {
		return nil, err
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	hostPort := net.JoinHostPort(host, strconv.Itoa(ln.Addr().(*net.TCPAddr).Port))
	p := &Page{origin: "http://" + hostPort, hostPort: hostPort, parents: parents}
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+pagePath, p.servePage)
	mux.HandleFunc("GET "+scriptPath, p.serveScript)
	p.srv = &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = p.srv.Serve(ln) }()
	return p, nil
}

// Origin 验证页的源；URL 验证页地址；Close 停止服务。页面未启动时三者均安全可用。
func (p *Page) Origin() string {
	if p == nil {
		return ""
	}
	return p.origin
}

func (p *Page) URL() string { return p.Origin() + pagePath }

func (p *Page) Close(ctx context.Context) error {
	if p == nil {
		return nil
	}
	return p.srv.Shutdown(ctx)
}

func (p *Page) servePage(w http.ResponseWriter, r *http.Request) {
	if !p.trusted(w, r, "") {
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	q := r.URL.Query()
	appID := q.Get("appId")
	scriptURL, scriptOrigin, err := parseScriptURL(q.Get("scriptUrl"))
	global := q.Get("global")
	if err != nil || !appIDPattern.MatchString(appID) || (global != "" && !globalPattern.MatchString(global)) {
		http.Error(w, "invalid verification parameters", http.StatusBadRequest)
		return
	}
	p.setCSP(w, scriptOrigin)
	lang := "zh-cn"
	if q.Get("lang") == "en" {
		lang = "en"
	}
	_ = pageTmpl.Execute(w, map[string]string{
		"Script":    scriptPath,
		"Parents":   p.parents,
		"ScriptURL": scriptURL,
		"AppID":     appID,
		"Global":    global,
		"Lang":      lang,
	})
}

func (p *Page) serveScript(w http.ResponseWriter, r *http.Request) {
	if !p.trusted(w, r, "") {
		return
	}
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	_, _ = w.Write([]byte(script))
}

// trusted 只应答验证页自身主机名的请求，换名解析到本端口的页面拿不到内容。
func (p *Page) trusted(w http.ResponseWriter, r *http.Request, scriptOrigin string) bool {
	if !strings.EqualFold(r.Host, p.hostPort) {
		http.NotFound(w, r)
		return false
	}
	h := w.Header()
	p.setCSP(w, scriptOrigin)
	h.Set("Referrer-Policy", "origin")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", "no-store")
	return true
}

// setCSP 限制子资源只走 https 且回环不可达，外部脚本仅放行已校验的单个源。
func (p *Page) setCSP(w http.ResponseWriter, scriptOrigin string) {
	scriptSrc := "'self'"
	if scriptOrigin != "" {
		scriptSrc = scriptOrigin + " 'self'"
	}
	w.Header().Set("Content-Security-Policy", "default-src https: 'self' data: blob:; "+
		"script-src "+scriptSrc+"; style-src 'unsafe-inline'; object-src 'none'; "+
		"base-uri 'none'; form-action 'none'; frame-ancestors "+p.parents)
}

func parseScriptURL(raw string) (string, string, error) {
	if raw == "" {
		return "", "", errors.New("缺少验证脚本地址")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.Fragment != "" {
		return "", "", fmt.Errorf("无效的验证脚本地址：%q", raw)
	}
	if strings.ContainsAny(u.Host, " \t\r\n;'\"\\") || isBlockedHost(u.Hostname()) {
		return "", "", fmt.Errorf("不允许的验证脚本主机：%q", raw)
	}
	return u.String(), u.Scheme + "://" + u.Host, nil
}

func isBlockedHost(h string) bool {
	h = strings.ToLower(strings.TrimSuffix(h, "."))
	if h == "" || h == "localhost" || strings.HasSuffix(h, ".localhost") {
		return true
	}
	if ip := net.ParseIP(h); ip != nil {
		return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() ||
			ip.IsLinkLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast()
	}
	return false
}

// ancestorsPolicy 校验嵌入方源（scheme://host[:port]），返回空格分隔的源清单，兼作回传目标与 frame-ancestors 取值。
func ancestorsPolicy(origins []string) (string, error) {
	if len(origins) == 0 {
		return "", errors.New("缺少允许嵌入验证页的源")
	}
	var parts []string
	for _, o := range origins {
		u, err := url.Parse(o)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.Path != "" ||
			u.RawQuery != "" || u.Fragment != "" || u.User != nil {
			return "", fmt.Errorf("无效的嵌入方源：%q", o)
		}
		parts = append(parts, u.Scheme+"://"+u.Host)
	}
	return strings.Join(parts, " "), nil
}
