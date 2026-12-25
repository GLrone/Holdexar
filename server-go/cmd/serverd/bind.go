package main

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"sync"
	"time"

	"holdexar/server-go/internal/access"
	"holdexar/server-go/internal/captcha"
)

// devOrigins 本地开发页面的源，跨域与人机验证页嵌入白名单共用。
var devOrigins = []string{
	"http://localhost:5173", "http://127.0.0.1:5173",
	"http://localhost:8080", "http://127.0.0.1:8080",
}

// startCaptchaPage 在回环端口起人机验证页，只许主程序自身与本地开发页面嵌入；起不来只是不提供验证页。
func startCaptchaPage(listenPort string, log func(string, ...any)) *captcha.Page {
	p, err := captcha.Start(append([]string{"http://" + net.JoinHostPort("127.0.0.1", listenPort)}, devOrigins...))
	if err != nil {
		log("人机验证页未启动：%v", err)
		return nil
	}
	return p
}

// 监听面管理：启动绑定与设置面监听范围热切换共用一套 TLS 判定与包装逻辑。
type listenerManager struct {
	mu         sync.Mutex
	host       string
	port       string
	dataDir    string
	handler    http.Handler
	gate       *access.Gate
	baseCtx    context.Context
	log        func(string, ...any)
	srv        *http.Server
	listener   net.Listener
	generation uint64
	serveFatal chan error
}

// closeCurrent 关闭当前监听（引导票据发布失败等启动期收尾用）。
func (m *listenerManager) closeCurrent() {
	m.mu.Lock()
	srv := m.srv
	ln := m.listener
	m.srv = nil
	m.listener = nil
	m.mu.Unlock()
	if srv != nil {
		_ = srv.Close()
	}
	if ln != nil {
		_ = ln.Close()
	}
}

// shutdown 优雅关闭当前 Server（排空在途请求）；无实例时为空操作。
func (m *listenerManager) shutdown(ctx context.Context) error {
	m.mu.Lock()
	srv := m.srv
	m.mu.Unlock()
	if srv == nil {
		return nil
	}
	return srv.Shutdown(ctx)
}

// hardClose 无条件立刻关闭当前 Server（优雅关闭超时兜底）。
func (m *listenerManager) hardClose() {
	m.mu.Lock()
	srv := m.srv
	m.mu.Unlock()
	if srv != nil {
		_ = srv.Close()
	}
}

// resolveListenHost 依序取监听 host：显式 -addr 的 host 部分 > HOLDEXAR_HOST > 设置面监听范围（默认回环）。
func resolveListenHost(explicitAddr, kvScope string) string {
	if explicitAddr != "" {
		if h, _, err := net.SplitHostPort(explicitAddr); err == nil && h != "" {
			return h
		}
		return explicitAddr
	}
	if envHost, _ := access.SplitEnvHost(""); envHost != "" {
		if h, _, err := net.SplitHostPort(envHost); err == nil && h != "" {
			return h
		}
		return envHost
	}
	return access.ResolveBindHost(kvScope)
}

// resolveListenPort 依序取监听端口：显式 -addr 携带端口 > -port 指定 > HOLDEXAR_HOST 携带端口 > 默认 28765。
func resolveListenPort(explicitAddr string, portFlag int) string {
	if _, p, err := net.SplitHostPort(explicitAddr); err == nil && p != "" {
		return p
	}
	if portFlag > 0 {
		return strconv.Itoa(portFlag)
	}
	if _, p := access.SplitEnvHost("28765"); p != "" {
		return p
	}
	return "28765"
}

// bindInitial 首次绑定（失败由调用方决定退出）；rebind 热切换（先关旧再开新，失败回退原地址）。
func (m *listenerManager) bindInitial(host string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.openLocked(host)
}

// rebind 先关旧监听再在新范围绑定：同地址新旧无法并存（否则必撞 EADDRINUSE）；
// 新绑定失败时立即回退原监听，极端情况下两者皆败则如实报告需要重启。
func (m *listenerManager) rebind(host string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	previous := m.host
	m.generation++
	oldSrv := m.srv
	oldLn := m.listener
	m.srv = nil
	m.listener = nil
	if oldLn != nil {
		_ = oldLn.Close()
	}
	if oldSrv != nil {
		go closeSupersededServer(oldSrv, m.baseCtx)
	}
	if err := m.openLocked(host); err != nil {
		if previous != "" && previous != host {
			if rbErr := m.openLocked(previous); rbErr == nil {
				return fmt.Errorf("切换失败，已保持原监听：%w", err)
			}
		}
		return fmt.Errorf("切换失败，服务可能已中断，请重启应用：%w", err)
	}
	return nil
}

// closeSupersededServer 优雅排空被热切换替换的旧 Server，超时后强制关闭剩余连接。
func closeSupersededServer(srv *http.Server, parent context.Context) {
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithTimeout(parent, 5*time.Second)
	defer cancel()
	if err := srv.Shutdown(ctx); err != nil {
		_ = srv.Close()
	}
}

func (m *listenerManager) openLocked(host string) error {
	addr := net.JoinHostPort(host, m.port)
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("绑定 %s 失败：%w", addr, err)
	}
	remoteTLS := false
	if access.ListenerNeedsLANTLS(ln) {
		lanTLS, tlsErr := access.PrepareLANTLS(m.dataDir)
		if tlsErr != nil {
			_ = ln.Close()
			return fmt.Errorf("局域网加密通道初始化失败：%w", tlsErr)
		}
		if !access.IsLoopbackAddr(ln.Addr()) {
			access.SetTLSInfo(lanTLS.Info())
			remoteTLS = true
			ln = access.WrapLANListener(ln, lanTLS.TLSConfig())
			m.log("局域网加密通道已启用（%s），证书指纹：%s", lanTLS.ModeLabel(), lanTLS.Fingerprint())
		} else {
			access.SetTLSInfo(access.TLSInfo{})
		}
	} else {
		access.SetTLSInfo(access.TLSInfo{})
	}
	required := access.TrustProxyEnabled() || remoteTLS
	if m.gate != nil {
		m.gate.SetRequireRemoteTLS(required)
		m.gate.RequireRemoteTLS = required
	}
	srv := &http.Server{
		Handler:           m.handler,
		ReadHeaderTimeout: 15 * time.Second,
		BaseContext:       func(net.Listener) context.Context { return m.baseCtx },
	}
	m.generation++
	gen := m.generation
	m.srv = srv
	m.listener = ln
	m.host = host
	go func() {
		if serveErr := srv.Serve(ln); serveErr != nil && serveErr != http.ErrServerClosed {
			// 被热切换主动关闭的旧代际监听（accept: use of closed）不是致命错误；
			// 只有当前代际的监听意外退出才上报启动失败通道。
			m.mu.Lock()
			isCurrent := m.generation == gen
			m.mu.Unlock()
			if !isCurrent {
				return
			}
			m.log("监听循环异常退出：%v", serveErr)
			if m.serveFatal != nil {
				select {
				case m.serveFatal <- serveErr:
				default:
				}
			}
		}
	}()
	return nil
}
