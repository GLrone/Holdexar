// Package netcheck 连续传输失败达阈值后绕开代理直连探测，区分本机断网与代理/目标故障。
package netcheck

import (
	"context"
	"net"
	"net/http"
	"sync"
	"time"
)

const (
	DefaultFailureThreshold = 3
	DefaultPingAttempts     = 3
	DefaultPingTimeout      = 5 * time.Second
	DefaultPingRetryGap     = 2 * time.Second
	DefaultPollInterval     = 30 * time.Second
)

var DefaultPingURLs = []string{"http://www.baidu.com", "https://www.qq.com"}

type Checker struct {
	PingURLs     []string
	Threshold    int
	PingAttempts int
	PingTimeout  time.Duration
	PingRetryGap time.Duration
	PollInterval time.Duration
	Logf         func(level, format string, args ...any)
	Context      context.Context

	mu          sync.Mutex
	count       int
	offline     bool
	onlineCh    chan struct{}
	confirmOnce sync.Once
	confirmSem  chan struct{} // 确认单飞信号量：核实期间并发上报可被 ctx 取消唤醒

	lifeOnce   sync.Once
	lifeCtx    context.Context
	lifeCancel context.CancelFunc

	clientOnce sync.Once
	client     *http.Client
}

func (c *Checker) lifetimeCtx() context.Context {
	c.lifeOnce.Do(func() {
		base := c.Context
		if base == nil {
			base = context.Background()
		}
		c.lifeCtx, c.lifeCancel = context.WithCancel(base)
	})
	return c.lifeCtx
}

func (c *Checker) Stop() {
	if c == nil {
		return
	}
	c.lifetimeCtx()
	c.lifeCancel()
}

func (c *Checker) bindContext(ctx context.Context) (context.Context, context.CancelFunc) {
	life := c.lifetimeCtx()
	if ctx == nil || ctx.Done() == nil {
		return life, func() {}
	}
	bound, cancel := context.WithCancel(life)
	stop := context.AfterFunc(ctx, cancel)
	return bound, func() {
		stop()
		cancel()
	}
}

func (c *Checker) IsOffline() bool {
	if c == nil {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.offline
}

func (c *Checker) resetLocked() {
	c.count = 0
	c.offline = false
	if c.onlineCh != nil {
		close(c.onlineCh)
		c.onlineCh = nil
	}
}

func (c *Checker) Reset() {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.resetLocked()
	c.mu.Unlock()
}

func (c *Checker) ReportSuccess() {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.resetLocked()
	c.mu.Unlock()
}

// ReportFailure 仅计传输失败（HTTP 4xx/5xx 不计入），达阈值阻塞核实。
func (c *Checker) ReportFailure() {
	c.ReportFailureContext(context.Background())
}

// ReportFailureContext 仅计传输失败（HTTP 4xx/5xx 不计入），达阈值按 ctx 阻塞核实。
func (c *Checker) ReportFailureContext(ctx context.Context) {
	if c == nil {
		return
	}
	bound, cancel := c.bindContext(ctx)
	defer cancel()
	if bound.Err() != nil {
		return
	}
	shouldConfirm := false
	c.mu.Lock()
	if !c.offline {
		c.count++
		if c.count >= c.threshold() {
			shouldConfirm = true
		}
	}
	c.mu.Unlock()
	if shouldConfirm {
		c.confirmOffline(bound)
	}
}

func (c *Checker) acquireConfirm(ctx context.Context) (func(), bool) {
	if ctx.Err() != nil {
		return nil, false
	}
	c.confirmOnce.Do(func() {
		c.confirmSem = make(chan struct{}, 1)
	})
	select {
	case c.confirmSem <- struct{}{}:
		return func() { <-c.confirmSem }, true
	case <-ctx.Done():
		return nil, false
	}
}

func (c *Checker) confirmOffline(ctx context.Context) {
	release, ok := c.acquireConfirm(ctx)
	if !ok {
		return
	}
	defer release()

	c.mu.Lock()
	if c.offline || c.count < c.threshold() || ctx.Err() != nil {
		c.mu.Unlock()
		return
	}
	count := c.count
	c.mu.Unlock()
	if c.probeWithRetries(ctx) {
		c.mu.Lock()
		c.count = 0
		c.mu.Unlock()
		c.logf("info", "连续 %d 次传输失败，但本机可以直连外网，判定为代理或目标侧问题，转为换出口重试", count)
		return
	}
	if ctx.Err() != nil {
		return
	}
	c.mu.Lock()
	if c.offline || c.count < c.threshold() {
		c.mu.Unlock()
		return
	}
	c.offline = true
	if c.onlineCh == nil {
		c.onlineCh = make(chan struct{})
	}
	c.mu.Unlock()
	c.logf("error", "本机网络不可达（连续 %d 次传输失败，%d 轮直连探测全败），暂停抓取，等网络恢复后自动继续", count, c.attempts())
}

func (c *Checker) offlineWaitChan() <-chan struct{} {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.offline {
		return nil
	}
	if c.onlineCh == nil {
		c.onlineCh = make(chan struct{})
	}
	return c.onlineCh
}

func (c *Checker) WaitUntilOnline(ctx context.Context) bool {
	if c == nil {
		return ctx == nil || ctx.Err() == nil
	}
	waitCtx, cancel := c.bindContext(ctx)
	defer cancel()
	if waitCtx.Err() != nil {
		return false
	}
	c.logf("warning", "本机网络不可达，每 %d 秒探测一次，恢复后自动继续抓取", int(c.poll()/time.Second))
	for waitCtx.Err() == nil {
		ch := c.offlineWaitChan()
		if c.pingOnce(waitCtx) {
			c.Reset()
			c.logf("info", "本机网络已恢复，继续抓取")
			return true
		}
		if ch != nil && !c.IsOffline() {
			return true
		}
		if sleepWaitCtx(waitCtx, c.poll(), ch) {
			if waitCtx.Err() != nil {
				return false
			}
			if !c.IsOffline() {
				return true
			}
		}
	}
	return false
}

func (c *Checker) probeWithRetries(ctx context.Context) bool {
	for attempt := 0; attempt < c.attempts(); attempt++ {
		if ctx.Err() != nil {
			return false
		}
		if c.pingOnce(ctx) {
			return true
		}
		if attempt < c.attempts()-1 {
			if sleepCtx(ctx, c.gap()) {
				return false
			}
		}
	}
	return false
}

func (c *Checker) pingOnce(ctx context.Context) bool {
	for _, url := range c.urls() {
		if ctx.Err() != nil {
			return false
		}
		if c.pingTarget(ctx, url) {
			return true
		}
	}
	return false
}

func (c *Checker) pingTarget(ctx context.Context, url string) bool {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return false
	}
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return false
	}
	_ = resp.Body.Close()
	return true
}

// httpClient 显式不设 Proxy（既不走配置代理也不读代理环境变量）。
func (c *Checker) httpClient() *http.Client {
	c.clientOnce.Do(func() {
		timeout := c.pingTimeout()
		c.client = &http.Client{
			Transport: &http.Transport{
				DialContext:         (&net.Dialer{Timeout: timeout}).DialContext,
				TLSHandshakeTimeout: timeout,
				IdleConnTimeout:     90 * time.Second,
			},
			Timeout: timeout,
		}
	})
	return c.client
}

func sleepWaitCtx(ctx context.Context, d time.Duration, woke <-chan struct{}) bool {
	if d <= 0 {
		select {
		case <-ctx.Done():
			return true
		case <-woke:
			return true
		default:
			return false
		}
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return true
	case <-woke:
		return true
	case <-timer.C:
		return false
	}
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx.Err() != nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return true
	case <-timer.C:
		return false
	}
}

func (c *Checker) urls() []string {
	if len(c.PingURLs) > 0 {
		return c.PingURLs
	}
	return DefaultPingURLs
}

func (c *Checker) threshold() int {
	if c.Threshold > 0 {
		return c.Threshold
	}
	return DefaultFailureThreshold
}

func (c *Checker) attempts() int {
	if c.PingAttempts > 0 {
		return c.PingAttempts
	}
	return DefaultPingAttempts
}

func (c *Checker) pingTimeout() time.Duration {
	if c.PingTimeout > 0 {
		return c.PingTimeout
	}
	return DefaultPingTimeout
}

func (c *Checker) gap() time.Duration {
	if c.PingRetryGap > 0 {
		return c.PingRetryGap
	}
	return DefaultPingRetryGap
}

func (c *Checker) poll() time.Duration {
	if c.PollInterval > 0 {
		return c.PollInterval
	}
	return DefaultPollInterval
}

func (c *Checker) logf(level, format string, args ...any) {
	if c.Logf != nil {
		c.Logf(level, format, args...)
	}
}
