package main

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"net/http"
	"testing"
	"time"

	"holdexar/server-go/internal/access"
)

func freePort(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("取空闲端口失败：%v", err)
	}
	port := fmt.Sprintf("%d", ln.Addr().(*net.TCPAddr).Port)
	_ = ln.Close()
	return port
}

func newBindTestManager(t *testing.T) *listenerManager {
	t.Helper()
	return &listenerManager{
		port:       freePort(t),
		dataDir:    t.TempDir(),
		handler:    http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }),
		gate:       access.New(),
		baseCtx:    context.Background(),
		log:        func(string, ...any) {},
		serveFatal: make(chan error, 1),
	}
}

func requestOK(t *testing.T, url string, insecureTLS bool) bool {
	t.Helper()
	client := &http.Client{
		Timeout: 3 * time.Second,
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{InsecureSkipVerify: insecureTLS},
		},
	}
	resp, err := client.Get(url)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

func TestResolveListenHostAndPort(t *testing.T) {
	t.Setenv(access.EnvHost, "")
	if got := resolveListenHost("", access.BindScopeLoopback); got != "127.0.0.1" {
		t.Fatalf("缺省 host=%q", got)
	}
	if got := resolveListenHost("", access.BindScopeLAN); got != "0.0.0.0" {
		t.Fatalf("lan host=%q", got)
	}
	if got := resolveListenHost("192.168.5.7:28999", access.BindScopeLAN); got != "192.168.5.7" {
		t.Fatalf("显式地址应最高优先：%q", got)
	}
	if got := resolveListenPort("", 0); got != "28765" {
		t.Fatalf("缺省端口=%q", got)
	}
	if got := resolveListenPort("", 28999); got != "28999" {
		t.Fatalf("flag 端口=%q", got)
	}
	if got := resolveListenPort("127.0.0.1:29000", 28999); got != "29000" {
		t.Fatalf("显式地址端口应最高优先：%q", got)
	}
	t.Setenv(access.EnvHost, "192.168.5.7:28888")
	if got := resolveListenPort("", 0); got != "28888" {
		t.Fatalf("env 端口=%q", got)
	}
	if got := resolveListenPort("", 28999); got != "28999" {
		t.Fatalf("flag 端口应压过 env：%q", got)
	}
}

func TestListenerManagerBindAndRebind(t *testing.T) {
	mgr := newBindTestManager(t)
	url := "http://127.0.0.1:" + mgr.port + "/"

	if err := mgr.bindInitial("127.0.0.1"); err != nil {
		t.Fatalf("首次绑定失败：%v", err)
	}
	if !requestOK(t, url, false) {
		t.Fatal("回环绑定后明文请求失败")
	}

	// 局域网开放（0.0.0.0 含回环）：回环保持明文直连，TLS 状态与远端闸同步翻转。
	if err := mgr.rebind("0.0.0.0"); err != nil {
		t.Fatalf("切换局域网失败：%v", err)
	}
	if !requestOK(t, url, false) {
		t.Fatal("局域网开放后回环明文请求失败")
	}
	info := access.CurrentTLSInfo()
	if !info.Active || info.Fingerprint == "" {
		t.Fatalf("局域网开放后 TLS 未启用：%+v", info)
	}
	if mgr.gate.RequireRemoteTLS != true {
		t.Fatal("非回环绑定后 RequireRemoteTLS 未开启")
	}

	// 切回回环：恢复明文，TLS 状态与远端闸回落（信任代理未开启时）。
	if err := mgr.rebind("127.0.0.1"); err != nil {
		t.Fatalf("切回回环失败：%v", err)
	}
	if !requestOK(t, url, false) {
		t.Fatal("切回回环后明文请求失败")
	}
	if info := access.CurrentTLSInfo(); info.Active {
		t.Fatal("切回回环后 TLS 状态未清除")
	}
	if mgr.gate.RequireRemoteTLS != false {
		t.Fatal("切回回环后 RequireRemoteTLS 未回落")
	}
}

func TestListenerManagerRebindRollback(t *testing.T) {
	mgr := newBindTestManager(t)
	url := "http://127.0.0.1:" + mgr.port + "/"
	if err := mgr.bindInitial("127.0.0.1"); err != nil {
		t.Fatalf("首次绑定失败：%v", err)
	}

	// 不可绑定的目标 host：rebind 报错并回退原监听，服务不中断。
	if err := mgr.rebind("not-a-valid-host"); err == nil {
		t.Fatal("非法目标 host 时 rebind 应报错")
	}
	if mgr.host != "127.0.0.1" {
		t.Fatalf("失败后应回退原监听：%q", mgr.host)
	}
	if !requestOK(t, url, false) {
		t.Fatal("回退后原监听应继续服务")
	}
}
