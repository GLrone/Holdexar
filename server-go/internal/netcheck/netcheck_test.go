package netcheck

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

type eventLog struct {
	mu     sync.Mutex
	events []string
}

func (l *eventLog) record(level, format string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.events = append(l.events, level+": "+format)
}

func (l *eventLog) all() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.events...)
}

func fastChecker(log *eventLog) *Checker {
	return &Checker{
		Threshold:    2,
		PingAttempts: 1,
		PingRetryGap: time.Millisecond,
		PollInterval: time.Millisecond,
		Logf:         log.record,
	}
}

func deadURL(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("占位监听失败：%v", err)
	}
	url := "http://" + ln.Addr().String()
	_ = ln.Close()
	return url
}

func TestSuccessResetsConsecutiveFailures(t *testing.T) {
	c := fastChecker(&eventLog{})
	c.PingURLs = []string{deadURL(t)}

	c.ReportFailure()
	c.ReportSuccess()
	c.ReportFailure()
	if c.IsOffline() {
		t.Fatalf("成功清零后再失败一次不应到线确认断网")
	}
	c.ReportFailure()
	if !c.IsOffline() {
		t.Fatalf("连续两次传输失败且探测全败应确认断网")
	}
	c.ReportSuccess()
	if c.IsOffline() {
		t.Fatalf("成功收发应直接推翻断网判定")
	}
}

func TestLiveProbeVetoesOffline(t *testing.T) {
	log := &eventLog{}
	c := fastChecker(log)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	c.PingURLs = []string{deadURL(t), srv.URL}

	for range 3 {
		c.ReportFailure()
	}
	if c.IsOffline() {
		t.Fatalf("直连探测有响应应否决断网判定")
	}
	if len(log.all()) == 0 || !strings.Contains(strings.Join(log.all(), "\n"), "判定为代理或目标侧问题") {
		t.Fatalf("应记录「代理或目标侧问题」判定，实际事件：%v", log.all())
	}
}

func TestConfirmOfflineWhenProbeFails(t *testing.T) {
	c := fastChecker(&eventLog{})
	c.PingURLs = []string{deadURL(t), deadURL(t)}

	for range 2 {
		c.ReportFailure()
	}
	if !c.IsOffline() {
		t.Fatalf("到线且探测全败应确认断网")
	}
	for range 5 {
		c.ReportFailure()
	}
	if !c.IsOffline() {
		t.Fatalf("断网态应保持")
	}
}

func TestWaitUntilOnlineRecovers(t *testing.T) {
	c := fastChecker(&eventLog{})
	dead := deadURL(t)
	c.PingURLs = []string{dead}
	for range 2 {
		c.ReportFailure()
	}
	if !c.IsOffline() {
		t.Fatalf("前置：应先确认断网")
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {}))
	defer srv.Close()
	c.PingURLs = []string{dead, srv.URL}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if !c.WaitUntilOnline(ctx) {
		t.Fatalf("探测恢复后应返回 true")
	}
	if c.IsOffline() {
		t.Fatalf("恢复后状态应清零")
	}
}

func TestWaitUntilOnlineStopsOnContextCancel(t *testing.T) {
	c := fastChecker(&eventLog{})
	c.PingURLs = []string{deadURL(t)}
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(20 * time.Millisecond)
		cancel()
	}()
	if c.WaitUntilOnline(ctx) {
		t.Fatalf("停止信号应返回 false")
	}
}

func TestThresholdNotReachedNoProbe(t *testing.T) {
	log := &eventLog{}
	c := fastChecker(log)
	c.PingURLs = []string{deadURL(t)}
	c.ReportFailure()
	if c.IsOffline() || len(log.all()) != 0 {
		t.Fatalf("未到阈值不应核实也不应产生判定事件，实际：%v", log.all())
	}
}

func TestPingTargetAndConfirmOfflineRespectContextCancel(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		once.Do(func() { close(started) })
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()
	defer close(release)

	c := &Checker{
		PingURLs:     []string{srv.URL},
		Threshold:    1,
		PingAttempts: 2,
		PingTimeout:  5 * time.Second,
		PingRetryGap: 5 * time.Second,
		PollInterval: 5 * time.Second,
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		c.ReportFailureContext(ctx)
		close(done)
	}()
	<-started

	// 排队等待核实的并发调用方在自身 ctx 取消时应立即退出，不被阻塞。
	queuedCtx, cancelQueued := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancelQueued()
	queuedDone := make(chan struct{})
	startQueued := time.Now()
	go func() {
		c.ReportFailureContext(queuedCtx)
		close(queuedDone)
	}()
	select {
	case <-queuedDone:
		if elapsed := time.Since(startQueued); elapsed > 500*time.Millisecond {
			t.Fatalf("排队调用方取消应快速返回，实际耗时 %v", elapsed)
		}
	case <-time.After(time.Second):
		t.Fatal("排队调用方取消被核实锁阻塞超时")
	}

	startCancel := time.Now()
	cancel()
	select {
	case <-done:
		if elapsed := time.Since(startCancel); elapsed > 500*time.Millisecond {
			t.Fatalf("核实探测应在 ctx 取消后快速中止，实际耗时 %v", elapsed)
		}
	case <-time.After(time.Second):
		t.Fatal("confirmOffline 未响应 ctx 取消而挂起")
	}
	if c.IsOffline() {
		t.Fatal("探测因取消提前中止不应误判为断网")
	}
}

func TestCheckerLifecycleStopCancelsConfirmAndWait(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		once.Do(func() { close(started) })
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()
	defer close(release)

	c := &Checker{
		PingURLs:     []string{srv.URL},
		Threshold:    1,
		PingAttempts: 1,
		PingTimeout:  5 * time.Second,
		PollInterval: 5 * time.Second,
	}
	done := make(chan struct{})
	go func() {
		c.ReportFailure()
		close(done)
	}()
	<-started
	c.Stop()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Stop() 未中止正在进行的 confirmOffline")
	}
	if c.IsOffline() {
		t.Fatal("Stop() 中止探测后不应标记断网")
	}

	lifeCtx, stopLife := context.WithCancel(context.Background())
	c2 := &Checker{
		Context:      lifeCtx,
		PingURLs:     []string{deadURL(t)},
		Threshold:    1,
		PingAttempts: 1,
		PingTimeout:  50 * time.Millisecond,
		PollInterval: 5 * time.Second,
	}
	waitDone := make(chan bool, 1)
	go func() {
		waitDone <- c2.WaitUntilOnline(context.Background())
	}()
	time.Sleep(20 * time.Millisecond)
	stopLife()
	select {
	case ok := <-waitDone:
		if ok {
			t.Fatal("生命周期取消时 WaitUntilOnline 应返回 false")
		}
	case <-time.After(time.Second):
		t.Fatal("WaitUntilOnline 未响应 Checker.Context 取消")
	}
}

func TestWaitUntilOnlineWakesOnReportSuccessAndNilSafe(t *testing.T) {
	var nilChecker *Checker
	if nilChecker.IsOffline() {
		t.Fatal("nil Checker 不应离线")
	}
	nilChecker.Reset()
	nilChecker.ReportSuccess()
	nilChecker.ReportFailure()
	nilChecker.ReportFailureContext(context.Background())
	nilChecker.Stop()
	if !nilChecker.WaitUntilOnline(context.Background()) {
		t.Fatal("nil Checker 在有效 ctx 下 WaitUntilOnline 应返回 true")
	}

	c := &Checker{
		PingURLs:     []string{deadURL(t)},
		Threshold:    1,
		PingAttempts: 1,
		PingTimeout:  50 * time.Millisecond,
		PollInterval: 5 * time.Second,
	}
	c.ReportFailure()
	if !c.IsOffline() {
		t.Fatal("前置：应先进入断网态")
	}
	waitDone := make(chan bool, 1)
	go func() {
		waitDone <- c.WaitUntilOnline(context.Background())
	}()
	time.Sleep(20 * time.Millisecond)
	c.ReportSuccess()
	select {
	case ok := <-waitDone:
		if !ok {
			t.Fatal("ReportSuccess 唤醒后 WaitUntilOnline 应返回 true")
		}
	case <-time.After(time.Second):
		t.Fatal("ReportSuccess 未能立即唤醒 WaitUntilOnline")
	}
}
