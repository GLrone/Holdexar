package steamhttp

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"holdexar/server-go/internal/crawler"
	"holdexar/server-go/internal/netcheck"
)

type fakeClock struct {
	mu     sync.Mutex
	now    time.Time
	sleeps []time.Duration
}

func newFakeClock() *fakeClock { return &fakeClock{now: time.Unix(0, 0)} }

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Sleep(_ context.Context, d time.Duration) error {
	c.mu.Lock()
	c.sleeps = append(c.sleeps, d)
	c.now = c.now.Add(d)
	c.mu.Unlock()
	return nil
}

func (c *fakeClock) recorded() []time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]time.Duration(nil), c.sleeps...)
}

type recorder struct {
	mu      sync.Mutex
	records []RequestRecord
}

func (r *recorder) add(rec RequestRecord) {
	r.mu.Lock()
	r.records = append(r.records, rec)
	r.mu.Unlock()
}

func (r *recorder) outcomes() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]string, 0, len(r.records))
	for _, rec := range r.records {
		out = append(out, rec.Outcome)
	}
	return out
}

func newTestClient(t *testing.T, mutate func(*Config)) (*Client, *recorder) {
	t.Helper()
	rec := &recorder{}
	cfg := Config{
		Backoff429Base:   5 * time.Millisecond,
		BackoffOtherBase: 5 * time.Millisecond,
		JitterMax:        -1,
		RateLimits:       crawler.NewExitRateLimits([]string{"exit-a"}, 200, 300*time.Second, nil),
		Breakers:         crawler.NewExitBreakers([]string{"exit-a"}, nil),
		OnRequest:        rec.add,
	}
	if mutate != nil {
		mutate(&cfg)
	}
	c := New(cfg)
	c.clock = newFakeClock()
	return c, rec
}

func sameStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

type jsonServer struct {
	srv  *httptest.Server
	mu   sync.Mutex
	hits int
}

func newJSONServer(t *testing.T, body string) *jsonServer {
	t.Helper()
	js := &jsonServer{}
	js.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		js.mu.Lock()
		js.hits++
		js.mu.Unlock()
		fmt.Fprint(w, body)
	}))
	t.Cleanup(js.srv.Close)
	return js
}

func (js *jsonServer) count() int {
	js.mu.Lock()
	defer js.mu.Unlock()
	return js.hits
}

func TestGetJSONSuccessAndHeaderContract(t *testing.T) {
	var mu sync.Mutex
	var uas, conns, addrs []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		uas = append(uas, r.Header.Get("User-Agent"))
		conns = append(conns, r.Header.Get("Connection"))
		addrs = append(addrs, r.RemoteAddr)
		mu.Unlock()
		fmt.Fprint(w, `{"ok": true}`)
	}))
	defer srv.Close()

	c, rec := newTestClient(t, nil)
	for i := 0; i < len(userAgents); i++ {
		status, body, err := c.GetJSON(context.Background(), srv.URL, "exit-a")
		if err != nil || status != http.StatusOK {
			t.Fatalf("第 %d 次请求应成功，实际 status=%d err=%v", i, status, err)
		}
		if string(body) != `{"ok": true}` {
			t.Fatalf("响应体应原样返回，实际 %q", body)
		}
	}
	idx := func(ua string) int {
		for i, u := range userAgents {
			if u == ua {
				return i
			}
		}
		return -1
	}
	mu.Lock()
	defer mu.Unlock()
	if len(uas) != len(userAgents) {
		t.Fatalf("应发出 %d 发，实际 %d", len(userAgents), len(uas))
	}
	first := idx(uas[0])
	if first < 0 {
		t.Fatalf("UA 应来自池内: %q", uas[0])
	}
	for i, ua := range uas {
		if idx(ua) != (first+i)%len(userAgents) {
			t.Fatalf("UA 应按池顺序轮换，第 %d 个 %q 不符", i, ua)
		}
	}
	for i, conn := range conns {
		if strings.EqualFold(conn, "close") {
			t.Fatalf("第 %d 发不应强制 Connection: close，实际 %q", i, conn)
		}
	}
	for i := 1; i < len(addrs); i++ {
		if addrs[i] != addrs[0] {
			t.Fatalf("同目标长连接应被复用，第 %d 发地址 %s != %s", i, addrs[i], addrs[0])
		}
	}
	want := make([]string, len(userAgents))
	for i := range want {
		want[i] = OutcomeOK
	}
	if got := rec.outcomes(); !sameStrings(got, want) {
		t.Fatalf("每次真实请求都应记出口账本 ok，实际 %v", got)
	}
}

func TestReal429BackoffThenSuccess(t *testing.T) {
	js := &jsonServer{}
	js.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		js.mu.Lock()
		js.hits++
		n := js.hits
		js.mu.Unlock()
		if n == 1 {
			w.WriteHeader(http.StatusTooManyRequests)
			fmt.Fprint(w, "<html>429</html>")
			return
		}
		fmt.Fprint(w, `{"ok": true}`)
	}))
	defer js.srv.Close()

	c, rec := newTestClient(t, nil)
	fc := c.clock.(*fakeClock)
	start := time.Now()
	status, body, err := c.GetJSON(context.Background(), js.srv.URL, "exit-a")
	if err != nil || status != http.StatusOK || string(body) != `{"ok": true}` {
		t.Fatalf("重试后应成功，实际 status=%d err=%v", status, err)
	}
	if sleeps := fc.recorded(); len(sleeps) != 1 || sleeps[0] != 5*time.Millisecond {
		t.Fatalf("真 429 应退避一次 5ms，实际 %v", fc.recorded())
	}
	if elapsed := time.Since(start); elapsed < 4*time.Second {
		t.Fatalf("第二次尝试应阻塞在熔断冷却等待，实际 %v", elapsed)
	}
	if got := rec.outcomes(); !sameStrings(got, []string{OutcomeRateLimited, OutcomeOK}) {
		t.Fatalf("出口账本应记 [e429, ok]，实际 %v", got)
	}
	if js.count() != 2 {
		t.Fatalf("应共发两发，实际 %d", js.count())
	}
	if c.cfg.Breakers.ForExit("exit-a").Tripped() {
		t.Fatalf("成功后熔断应复位")
	}
}

func TestPhantom429Cleaned(t *testing.T) {
	phantomBody := `{"730":{"success":true,"data":{"price_overview":{"final":1999}}}}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
		fmt.Fprint(w, phantomBody)
	}))
	defer srv.Close()

	c, rec := newTestClient(t, nil)
	status, body, err := c.GetJSON(context.Background(), srv.URL, "exit-a", WithAppID("730"))
	if err != nil || status != http.StatusTooManyRequests {
		t.Fatalf("幻觉 429 应按成功清洗返回，实际 status=%d err=%v", status, err)
	}
	if string(body) != phantomBody {
		t.Fatalf("清洗成功应原样返回载荷，实际 %q", body)
	}
	if got := rec.outcomes(); !sameStrings(got, []string{OutcomeOK}) {
		t.Fatalf("清洗成功应记 ok，实际 %v", got)
	}
	if c.cfg.Breakers.ForExit("exit-a").Tripped() {
		t.Fatalf("幻觉 429 不应触发熔断")
	}
	if len(c.clock.(*fakeClock).recorded()) != 0 {
		t.Fatalf("清洗成功不应退避重试")
	}
}

func TestPhantom429BareShape(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
		fmt.Fprint(w, `{"success": true, "data": {"x": 1}}`)
	}))
	defer srv.Close()

	c, _ := newTestClient(t, nil)
	status, _, err := c.GetJSON(context.Background(), srv.URL, "exit-a")
	if err != nil || status != http.StatusTooManyRequests {
		t.Fatalf("裸形状幻觉 429 应清洗成功，实际 status=%d err=%v", status, err)
	}
}

func TestReal429Exhausted(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
		fmt.Fprint(w, `{"response": {}}`)
	}))
	defer srv.Close()

	c, rec := newTestClient(t, func(cfg *Config) { cfg.MaxRetries = 1 })
	status, _, err := c.GetJSON(context.Background(), srv.URL, "exit-a")
	var rle *RateLimitError
	if !errors.As(err, &rle) {
		t.Fatalf("重试耗尽应返回限流错误，实际 %v", err)
	}
	if status != http.StatusTooManyRequests {
		t.Fatalf("status 应为 429，实际 %d", status)
	}
	if got := rec.outcomes(); !sameStrings(got, []string{OutcomeRateLimited}) {
		t.Fatalf("出口账本应记 e429，实际 %v", got)
	}
	if !c.cfg.Breakers.ForExit("exit-a").Tripped() {
		t.Fatalf("真 429 应触发本出口熔断")
	}
}

func Test403404NoRetry(t *testing.T) {
	for _, status := range []int{http.StatusForbidden, http.StatusNotFound} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			js := &jsonServer{}
			js.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				js.mu.Lock()
				js.hits++
				js.mu.Unlock()
				w.WriteHeader(status)
				fmt.Fprint(w, "blocked")
			}))
			defer js.srv.Close()

			c, rec := newTestClient(t, func(cfg *Config) { cfg.MaxRetries = 3 })
			gotStatus, _, err := c.GetJSON(context.Background(), js.srv.URL, "exit-a")
			var se *StatusError
			if !errors.As(err, &se) || se.Status != status {
				t.Fatalf("应返回状态错误，实际 %v", err)
			}
			if gotStatus != status {
				t.Fatalf("status 应为 %d，实际 %d", status, gotStatus)
			}
			if js.count() != 1 {
				t.Fatalf("403/404 不重试，应只发一发，实际 %d", js.count())
			}
			if got := rec.outcomes(); !sameStrings(got, []string{OutcomeE4xx}) {
				t.Fatalf("出口账本应记 e4xx，实际 %v", got)
			}
			if len(c.clock.(*fakeClock).recorded()) != 0 {
				t.Fatalf("不重试路径不应有退避等待")
			}
		})
	}
}

func TestConnectFailSwitchExit(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()

	var mu sync.Mutex
	var exhausted []string
	c, rec := newTestClient(t, func(cfg *Config) {
		cfg.MaxRetries = 3
		cfg.OnExitExhausted = func(k string) {
			mu.Lock()
			exhausted = append(exhausted, k)
			mu.Unlock()
		}
	})
	deadURL := "http://" + addr + "/x"
	for i := 0; i < 3; i++ {
		status, body, reqErr := c.GetJSON(context.Background(), deadURL, "exit-a")
		if reqErr == nil || status != 0 || body != nil {
			t.Fatalf("第 %d 次应建连失败上抛，实际 status=%d err=%v", i, status, reqErr)
		}
	}
	if got := rec.outcomes(); !sameStrings(got, []string{OutcomeConnectErr, OutcomeConnectErr, OutcomeConnectErr}) {
		t.Fatalf("建连失败应记 connect_error，实际 %v", got)
	}
	if len(c.clock.(*fakeClock).recorded()) != 0 {
		t.Fatalf("建连失败不在同出口重试，不应有退避等待")
	}
	mu.Lock()
	if len(exhausted) != 1 || exhausted[0] != "exit-a" {
		t.Fatalf("跨过阈值应触发一次换出口回调，实际 %v", exhausted)
	}
	mu.Unlock()

	okSrv := newJSONServer(t, `{"ok": true}`)
	if _, _, err := c.GetJSON(context.Background(), okSrv.srv.URL, "exit-a"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := c.GetJSON(context.Background(), deadURL, "exit-a"); err == nil {
		t.Fatal("应失败")
	}
	mu.Lock()
	defer mu.Unlock()
	if len(exhausted) != 1 {
		t.Fatalf("成功复位后一次失败不应再触发回调，实际 %v", exhausted)
	}
}

func TestRateLimiterConsumed(t *testing.T) {
	okSrv := newJSONServer(t, `{"ok": true}`)
	c, _ := newTestClient(t, func(cfg *Config) {
		cfg.RateLimits = crawler.NewExitRateLimits([]string{"exit-a"}, 1, 150*time.Millisecond, nil)
	})
	c.clock = systemClock{}
	start := time.Now()
	for i := 0; i < 2; i++ {
		if _, _, err := c.GetJSON(context.Background(), okSrv.srv.URL, "exit-a"); err != nil {
			t.Fatal(err)
		}
	}
	if elapsed := time.Since(start); elapsed < 130*time.Millisecond {
		t.Fatalf("第二发应等待窗口出清（≥130ms），实际 %v", elapsed)
	}
}

func TestBreakerConsumedPerExit(t *testing.T) {
	okSrv := newJSONServer(t, `{"ok": true}`)
	fallbackLimiter := crawler.NewRateLimiter(200, 300*time.Second)
	fallbackBreaker := crawler.NewBreaker429()
	c, _ := newTestClient(t, func(cfg *Config) {
		cfg.RateLimits = crawler.NewExitRateLimits([]string{"exit-a", "exit-b"}, 200, 300*time.Second, fallbackLimiter)
		cfg.Breakers = crawler.NewExitBreakers([]string{"exit-a", "exit-b"}, fallbackBreaker)
	})
	c.cfg.Breakers.ForExit("exit-a").Trip()

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, _, err := c.GetJSON(ctx, okSrv.srv.URL, "exit-a")
		done <- err
	}()
	select {
	case err := <-done:
		t.Fatalf("冷却期内不应放行，实际 %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("熔断等待应可取消，实际 %v", err)
	}
	if okSrv.count() != 0 {
		t.Fatalf("熔断等待期不应发出请求，实际 %d", okSrv.count())
	}
	status, _, err := c.GetJSON(context.Background(), okSrv.srv.URL, "exit-b")
	if err != nil || status != http.StatusOK {
		t.Fatalf("exit-b 应不受影响正常发出，实际 status=%d err=%v", status, err)
	}
	if okSrv.count() != 1 {
		t.Fatalf("exit-b 应发出一发，实际 %d", okSrv.count())
	}
}

func TestTransportCache(t *testing.T) {
	c, _ := newTestClient(t, func(cfg *Config) { cfg.Timeout = time.Second })
	a1, err := c.transportFor(true)
	if err != nil {
		t.Fatal(err)
	}
	a2, _ := c.transportFor(true)
	if a1 != a2 {
		t.Fatalf("同参应命中缓存复用同实例")
	}
	if b, _ := c.transportFor(false); a1 == b {
		t.Fatalf("校验档不同应换实例")
	}
	c2, _ := newTestClient(t, func(cfg *Config) { cfg.Timeout = 2 * time.Second })
	if b2, _ := c2.transportFor(true); a1 == b2 {
		t.Fatalf("超时档不同应换实例")
	}
	c3, _ := newTestClient(t, func(cfg *Config) { cfg.ProxyURL = "socks5://127.0.0.1:1080" })
	p1, err := c3.transportFor(true)
	if err != nil {
		t.Fatal(err)
	}
	if p1 == a1 {
		t.Fatalf("代理不同应换实例")
	}
	if p1.Proxy == nil {
		t.Fatalf("代理应作用于传输层")
	}
}

func TestTransportCacheConcurrent(t *testing.T) {
	c, _ := newTestClient(t, func(cfg *Config) { cfg.Timeout = time.Second })
	const workers = 32
	start := make(chan struct{})
	got := make([]*http.Transport, workers)
	errs := make([]error, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Go(func() {
			<-start
			got[i], errs[i] = c.transportFor(true)
		})
	}
	close(start)
	wg.Wait()
	for i := 0; i < workers; i++ {
		if errs[i] != nil {
			t.Fatalf("worker[%d] err=%v", i, errs[i])
		}
		if got[i] == nil || got[i] != got[0] {
			t.Fatalf("worker[%d] got distinct transport %p vs %p", i, got[i], got[0])
		}
	}
}

func TestTLSVerifyTiering(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"ok": true}`)
	}))
	defer srv.Close()

	c, rec := newTestClient(t, nil)
	status, _, err := c.GetJSON(context.Background(), srv.URL, "exit-a")
	if err == nil || status != 0 {
		t.Fatalf("缺省档应拒绝自签证书，实际 status=%d err=%v", status, err)
	}
	if got := rec.outcomes(); !sameStrings(got, []string{OutcomeConnectErr}) {
		t.Fatalf("TLS 握手失败应记 connect_error，实际 %v", got)
	}
	if len(c.clock.(*fakeClock).recorded()) != 0 {
		t.Fatalf("TLS 握手失败不应重试")
	}
	status, body, err := c.GetJSON(context.Background(), srv.URL, "exit-a", WithInsecureTLS(true))
	if err != nil || status != http.StatusOK || string(body) != `{"ok": true}` {
		t.Fatalf("放宽档应成功，实际 status=%d err=%v", status, err)
	}
}

func Test502TunnelFail(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer srv.Close()

	var mu sync.Mutex
	var exhausted []string
	c, rec := newTestClient(t, func(cfg *Config) {
		cfg.MaxRetries = 3
		cfg.OnExitExhausted = func(k string) {
			mu.Lock()
			exhausted = append(exhausted, k)
			mu.Unlock()
		}
	})
	for i := 0; i < 3; i++ {
		status, _, err := c.GetJSON(context.Background(), srv.URL, "exit-a")
		var se *StatusError
		if !errors.As(err, &se) || se.Status != http.StatusBadGateway {
			t.Fatalf("应返回 502 状态错误，实际 %v", err)
		}
		if status != http.StatusBadGateway {
			t.Fatalf("status 应为 502，实际 %d", status)
		}
	}
	want := make([]string, 3)
	for i := range want {
		want[i] = OutcomeConnectErr
	}
	if got := rec.outcomes(); !sameStrings(got, want) {
		t.Fatalf("隧道失败应记 connect_error×3，实际 %v", got)
	}
	if len(c.clock.(*fakeClock).recorded()) != 0 {
		t.Fatalf("隧道失败不应重试")
	}
	mu.Lock()
	defer mu.Unlock()
	if len(exhausted) != 1 || exhausted[0] != "exit-a" {
		t.Fatalf("跨过阈值应触发一次换出口回调，实际 %v", exhausted)
	}
}

func Test502WithBodyRetries(t *testing.T) {
	js := &jsonServer{}
	js.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		js.mu.Lock()
		js.hits++
		js.mu.Unlock()
		w.WriteHeader(http.StatusBadGateway)
		fmt.Fprint(w, "bad gateway")
	}))
	defer js.srv.Close()

	c, rec := newTestClient(t, nil)
	status, _, err := c.GetJSON(context.Background(), js.srv.URL, "exit-a")
	var se *StatusError
	if !errors.As(err, &se) || se.Status != http.StatusBadGateway {
		t.Fatalf("重试耗尽应返回 502 状态错误，实际 %v", err)
	}
	if status != http.StatusBadGateway {
		t.Fatalf("status 应为 502，实际 %d", status)
	}
	if js.count() != 3 {
		t.Fatalf("普通 5xx 应重试满 3 发，实际 %d", js.count())
	}
	want := []string{OutcomeE5xx, OutcomeE5xx, OutcomeE5xx}
	if got := rec.outcomes(); !sameStrings(got, want) {
		t.Fatalf("出口账本应记 e5xx×3，实际 %v", got)
	}
}

func TestTimeoutOutcome(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(200 * time.Millisecond)
		fmt.Fprint(w, `{"ok": true}`)
	}))
	defer srv.Close()

	c, rec := newTestClient(t, func(cfg *Config) {
		cfg.Timeout = 30 * time.Millisecond
		cfg.MaxRetries = 1
	})
	c.clock = systemClock{}
	status, _, err := c.GetJSON(context.Background(), srv.URL, "exit-a")
	if err == nil || status != 0 {
		t.Fatalf("读超时应上抛，实际 status=%d err=%v", status, err)
	}
	if got := rec.outcomes(); !sameStrings(got, []string{OutcomeTimeout}) {
		t.Fatalf("读超时应记 timeout，实际 %v", got)
	}
}

func TestFollowRedirects(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/a", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/b", http.StatusFound)
	})
	mux.HandleFunc("/b", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"ok": true}`)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	c, _ := newTestClient(t, nil)
	status, body, err := c.GetJSON(context.Background(), srv.URL+"/a", "exit-a")
	if err != nil || status != http.StatusOK || string(body) != `{"ok": true}` {
		t.Fatalf("缺省应跟随重定向，实际 status=%d err=%v", status, err)
	}

	c2, _ := newTestClient(t, func(cfg *Config) { cfg.DisableRedirects = true; cfg.MaxRetries = 1 })
	gotStatus, _, err := c2.GetJSON(context.Background(), srv.URL+"/a", "exit-a")
	var se *StatusError
	if !errors.As(err, &se) || se.Status != http.StatusFound {
		t.Fatalf("禁用重定向应返回 302 状态错误，实际 %v", err)
	}
	if gotStatus != http.StatusFound {
		t.Fatalf("status 应为 302，实际 %d", gotStatus)
	}
}

func TestBodyLimit(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, strings.Repeat("a", 4096))
	}))
	defer srv.Close()

	c, rec := newTestClient(t, func(cfg *Config) { cfg.BodyLimit = 100; cfg.MaxRetries = 1 })
	status, _, err := c.GetJSON(context.Background(), srv.URL, "exit-a")
	if err == nil || !strings.Contains(err.Error(), "超出上限") {
		t.Fatalf("超限应报上限错误，实际 %v", err)
	}
	if status != http.StatusOK {
		t.Fatalf("status 应保留 200，实际 %d", status)
	}
	if got := rec.outcomes(); !sameStrings(got, []string{OutcomeOther}) {
		t.Fatalf("超限应记 other，实际 %v", got)
	}
}

func TestNewDefaults(t *testing.T) {
	c := New(Config{})
	if c.cfg.Timeout != DefaultTimeout || c.cfg.MaxRetries != DefaultMaxRetries ||
		c.cfg.BodyLimit != DefaultBodyLimit || c.cfg.ConnectFailThreshold != DefaultConnectFailThreshold {
		t.Fatalf("缺省配置不符合预期：timeout=%v retries=%d limit=%d threshold=%d",
			c.cfg.Timeout, c.cfg.MaxRetries, c.cfg.BodyLimit, c.cfg.ConnectFailThreshold)
	}
	if c.cfg.Backoff429Base != 3*time.Second || c.cfg.BackoffOtherBase != time.Second || c.cfg.JitterMax != time.Second {
		t.Fatalf("缺省退避配置不符合预期")
	}
	if c.limiterFor("x") != crawler.DefaultRateLimiter || c.breakerFor("x") != crawler.DefaultBreaker {
		t.Fatalf("未注入账本应回落进程级单例")
	}
	if _, ok := c.phantom([]byte(`{"success":true,"data":{}}`), ""); !ok {
		t.Fatalf("裸形状应判定为幻觉 429")
	}
	if _, ok := c.phantom([]byte(`{"response":{}}`), ""); ok {
		t.Fatalf("StoreBrowse 形状不应判定为幻觉 429")
	}
}

func deadHTTPURL(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	return "http://" + addr + "/x"
}

func TestNetCheckEmpty502DoesNotReportSuccessOrFailure(t *testing.T) {
	nc := &netcheck.Checker{
		PingURLs:     []string{deadHTTPURL(t)},
		Threshold:    2,
		PingAttempts: 1,
		PingTimeout:  50 * time.Millisecond,
		PingRetryGap: time.Millisecond,
	}
	c, _ := newTestClient(t, func(cfg *Config) {
		cfg.MaxRetries = 1
		cfg.NetCheck = nc
	})
	var nilClient *Client
	if nilClient.NetCheck() != nil {
		t.Fatal("nil Client 的 NetCheck 应返回 nil")
	}
	if c.NetCheck() != nc {
		t.Fatal("NetCheck() 应返回注入的 Checker")
	}

	// 先制造一次真实传输失败，使失败计数=1（尚未到阈值 2）。
	if _, _, err := c.GetJSON(context.Background(), deadHTTPURL(t), "exit-a"); err == nil {
		t.Fatal("死端口应返回传输错误")
	}
	if nc.IsOffline() {
		t.Fatal("单次失败不应提前离线")
	}

	// 连续空 502（代理隧道故障）：既不能复位计数（不能调用 ReportSuccess），也不应计入本地断网失败。
	empty502 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer empty502.Close()
	for range 3 {
		if _, _, err := c.GetJSON(context.Background(), empty502.URL, "exit-a"); err == nil {
			t.Fatal("空 502 应返回状态错误")
		}
		if nc.IsOffline() {
			t.Fatal("空 502 不应触发本地断网判定")
		}
	}

	// 再发生一次真实传输失败即到阈值 2（证明前面的空 502 未调用 ReportSuccess 清零计数）。
	if _, _, err := c.GetJSON(context.Background(), deadHTTPURL(t), "exit-a"); err == nil {
		t.Fatal("死端口应返回传输错误")
	}
	if !nc.IsOffline() {
		t.Fatal("空 502 未复位计数，第二次传输失败应确认断网")
	}

	// 已断网期间再收到空 502，仍不得误判网络已恢复。
	if _, _, err := c.GetJSON(context.Background(), empty502.URL, "exit-a"); err == nil {
		t.Fatal("空 502 应返回状态错误")
	}
	if !nc.IsOffline() {
		t.Fatal("空 502 不得推翻已确认的断网状态")
	}

	// 真实 HTTP 响应（哪怕是 404/带体 502）说明外网链路可达，应调用 ReportSuccess 恢复。
	notFound := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		fmt.Fprint(w, "missing")
	}))
	defer notFound.Close()
	if _, _, err := c.GetJSON(context.Background(), notFound.URL, "exit-a"); err == nil {
		t.Fatal("404 应返回状态错误")
	}
	if nc.IsOffline() {
		t.Fatal("真实 HTTP 404 响应应恢复在线态")
	}
}

func TestNetCheckIgnoresCanceledAndStatusErrorsAndStopsRetryWhenOffline(t *testing.T) {
	nc := &netcheck.Checker{
		PingURLs:     []string{deadHTTPURL(t)},
		Threshold:    1,
		PingAttempts: 1,
		PingTimeout:  50 * time.Millisecond,
		PingRetryGap: time.Millisecond,
	}
	c, _ := newTestClient(t, func(cfg *Config) {
		cfg.MaxRetries = 3
		cfg.Timeout = 30 * time.Millisecond
		cfg.NetCheck = nc
	})
	c.clock = systemClock{}

	// 1. 常规 HTTP 4xx/5xx 不计入传输失败。
	errSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		fmt.Fprint(w, "upstream gateway error")
	}))
	defer errSrv.Close()
	if _, _, err := c.GetJSON(context.Background(), errSrv.URL, "exit-a"); err == nil {
		t.Fatal("502 带正文应返回状态错误")
	}
	if nc.IsOffline() {
		t.Fatal("常规 HTTP 5xx 不应触发本地断网")
	}

	// 2. 调用方主动取消请求不计入传输失败。
	hangRelease := make(chan struct{})
	hangSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-hangRelease:
		case <-r.Context().Done():
		}
	}))
	defer hangSrv.Close()
	defer close(hangRelease)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	if _, _, err := c.GetJSON(ctx, hangSrv.URL, "exit-a"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("应返回上下文超时错误，实际 %v", err)
	}
	if nc.IsOffline() {
		t.Fatal("调用方 ctx 取消不应触发本地断网")
	}

	// 3. 非取消的客户端读超时触发断网后，不应再烧掉剩余重试次数。
	var hits int
	var mu sync.Mutex
	slowSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		hits++
		mu.Unlock()
		time.Sleep(100 * time.Millisecond)
	}))
	defer slowSrv.Close()
	if _, _, err := c.GetJSON(context.Background(), slowSrv.URL, "exit-a"); err == nil {
		t.Fatal("请求超时应返回错误")
	}
	if !nc.IsOffline() {
		t.Fatal("非取消的传输超时达到阈值应确认断网")
	}
	mu.Lock()
	gotHits := hits
	mu.Unlock()
	if gotHits != 1 {
		t.Fatalf("确认断网后应停止继续消耗重试次数，期望 1 发，实际 %d 发", gotHits)
	}
}
