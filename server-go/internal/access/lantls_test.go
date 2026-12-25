package access

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"holdexar/hostkit"
)

func writeTestKeyPair(t *testing.T, dir string, notBefore, notAfter time.Time) (string, string) {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(42),
		Subject:      pkix.Name{CommonName: "test-custom-lan"},
		NotBefore:    notBefore,
		NotAfter:     notAfter,
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
		DNSNames:     []string{"localhost"},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	certPath := filepath.Join(dir, "custom.crt")
	keyPath := filepath.Join(dir, "custom.key")
	if err := os.WriteFile(certPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}), 0o600); err != nil {
		t.Fatal(err)
	}
	return certPath, keyPath
}

func TestPrepareLANTLSAutoGeneratesReusesAndRegenerates(t *testing.T) {
	t.Setenv(EnvTLSCert, "")
	t.Setenv(EnvTLSKey, "")
	t.Setenv(EnvTrustedHosts, "")
	dir := t.TempDir()

	first, err := PrepareLANTLS(dir)
	if err != nil {
		t.Fatalf("首次初始化自签 TLS 失败：%v", err)
	}
	if first.Info().Mode != TLSModeSelfSigned || first.Fingerprint() == "" {
		t.Fatalf("自签状态异常：%+v", first.Info())
	}
	if _, err := os.Stat(filepath.Join(dir, tlsDirName, tlsCertFile)); err != nil {
		t.Fatalf("缺少证书文件：%v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, tlsDirName, tlsKeyFile)); err != nil {
		t.Fatalf("缺少私钥文件：%v", err)
	}

	second, err := PrepareLANTLS(dir)
	if err != nil {
		t.Fatalf("二次复用自签 TLS 失败：%v", err)
	}
	if second.Fingerprint() != first.Fingerprint() {
		t.Fatalf("未变化时应复用证书：first=%s second=%s", first.Fingerprint(), second.Fingerprint())
	}

	t.Setenv(EnvTrustedHosts, "nas.holdexar.local")
	third, err := PrepareLANTLS(dir)
	if err != nil {
		t.Fatalf("SAN 变更重签失败：%v", err)
	}
	if third.Fingerprint() == first.Fingerprint() {
		t.Fatal("新增 TrustedHosts 后应重新签发覆盖新 SAN 的证书")
	}

	if err := os.WriteFile(filepath.Join(dir, tlsDirName, tlsKeyFile), []byte("corrupt-key"), 0o600); err != nil {
		t.Fatal(err)
	}
	healed, err := PrepareLANTLS(dir)
	if err != nil {
		t.Fatalf("自签私钥损坏后应自动重建：%v", err)
	}
	if healed.Fingerprint() == third.Fingerprint() {
		t.Fatal("私钥损坏后应重建新证书")
	}
}

func TestPrepareLANTLSCustomCertFailClosed(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	validCert, validKey := writeTestKeyPair(t, dir, now.Add(-time.Hour), now.Add(24*time.Hour))
	expiredCert, expiredKey := writeTestKeyPair(t, t.TempDir(), now.Add(-48*time.Hour), now.Add(-time.Hour))

	t.Setenv(EnvTLSCert, validCert)
	t.Setenv(EnvTLSKey, "")
	if _, err := PrepareLANTLS(dir); err == nil {
		t.Fatal("只配 CERT 未配 KEY 必须失败关闭")
	}

	t.Setenv(EnvTLSCert, "")
	t.Setenv(EnvTLSKey, validKey)
	if _, err := PrepareLANTLS(dir); err == nil {
		t.Fatal("只配 KEY 未配 CERT 必须失败关闭")
	}

	t.Setenv(EnvTLSCert, expiredCert)
	t.Setenv(EnvTLSKey, expiredKey)
	if _, err := PrepareLANTLS(dir); err == nil {
		t.Fatal("过期自定义证书必须失败关闭")
	}

	t.Setenv(EnvTLSCert, validCert)
	t.Setenv(EnvTLSKey, validKey)
	custom, err := PrepareLANTLS(dir)
	if err != nil {
		t.Fatalf("合法自定义证书应加载成功：%v", err)
	}
	if custom.Info().Mode != TLSModeCustom || custom.Fingerprint() == "" {
		t.Fatalf("自定义证书状态异常：%+v", custom.Info())
	}
}

func TestPrepareLANTLSRejectsOccupiedOrSymlinkPath(t *testing.T) {
	t.Setenv(EnvTLSCert, "")
	t.Setenv(EnvTLSKey, "")

	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, tlsDirName, tlsKeyFile), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := PrepareLANTLS(dir); err == nil {
		t.Fatal("lan.key 被目录占用时必须失败关闭")
	}

	symRoot := t.TempDir()
	target := t.TempDir()
	if err := os.Symlink(target, filepath.Join(symRoot, tlsDirName)); err == nil {
		if _, err := PrepareLANTLS(symRoot); err == nil {
			t.Fatal("tls 目录为符号链接时必须失败关闭")
		}
	} else if runtime.GOOS != "windows" {
		t.Fatalf("创建符号链接失败：%v", err)
	}
}

func TestOriginAllowedEnforcesSchemeMatch(t *testing.T) {
	SetExtraHosts([]string{"192.168.1.5"})
	t.Cleanup(func() { SetExtraHosts(nil) })

	httpsReq := httptest.NewRequest(http.MethodPost, "https://192.168.1.5:28765/api/v1/session/unlock", nil)
	httpsReq.Host = "192.168.1.5:28765"
	httpsReq.TLS = &tls.ConnectionState{}
	httpsReq.Header.Set("Origin", "http://192.168.1.5:28765")
	if OriginAllowed(httpsReq) {
		t.Fatal("HTTPS 请求携带 http:// Origin 必须被拒绝")
	}

	httpsReq.Header.Set("Origin", "https://192.168.1.5:28765")
	if !OriginAllowed(httpsReq) {
		t.Fatal("HTTPS 请求携带同协议同端口 Origin 应放行")
	}

	httpReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:28765/api/v1/x", nil)
	httpReq.Host = "127.0.0.1:28765"
	httpReq.Header.Set("Origin", "https://127.0.0.1:28765")
	if OriginAllowed(httpReq) {
		t.Fatal("HTTP 请求携带 https:// Origin 必须被拒绝")
	}
}

func TestGateRequireRemoteTLSAndSecureCookie(t *testing.T) {
	resetLAN(t)
	SetLANEnabled(true)
	SetExtraHosts([]string{"192.168.1.5"})
	t.Cleanup(func() { SetExtraHosts(nil) })

	g := New()
	g.RequireRemoteTLS = true
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/health", func(w http.ResponseWriter, r *http.Request) {
		g.Issue(w, r)
		w.WriteHeader(http.StatusOK)
	})
	h := g.Middleware(mux)

	plainRemote := httptest.NewRequest(http.MethodGet, "http://192.168.1.5:28765/api/v1/health", nil)
	plainRemote.Host = "192.168.1.5:28765"
	plainRemote.RemoteAddr = "192.168.1.25:51234"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, plainRemote)
	if rec.Code != http.StatusUpgradeRequired {
		t.Fatalf("非回环明文请求应返回 426，实际=%d", rec.Code)
	}

	tlsRemote := httptest.NewRequest(http.MethodGet, "https://192.168.1.5:28765/api/v1/health", nil)
	tlsRemote.Host = "192.168.1.5:28765"
	tlsRemote.RemoteAddr = "192.168.1.25:51234"
	tlsRemote.TLS = &tls.ConnectionState{}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, tlsRemote)
	if rec.Code != http.StatusOK {
		t.Fatalf("非回环 TLS 请求应放行，实际=%d", rec.Code)
	}
	if cookies := rec.Result().Cookies(); len(cookies) != 1 || !cookies[0].Secure || !cookies[0].HttpOnly {
		t.Fatalf("HTTPS 会话 Cookie 必须置 Secure+HttpOnly：%+v", cookies)
	}

	loopback := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:28765/api/v1/health", nil)
	loopback.Host = "127.0.0.1:28765"
	loopback.RemoteAddr = "127.0.0.1:51234"
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, loopback)
	if rec.Code != http.StatusOK {
		t.Fatalf("本机回环明文请求应继续放行，实际=%d", rec.Code)
	}
	if cookies := rec.Result().Cookies(); len(cookies) != 1 || cookies[0].Secure {
		t.Fatalf("回环 HTTP 会话 Cookie 不得置 Secure：%+v", cookies)
	}
}

func TestLANListenerSplitsLoopbackHTTPAndRemoteTLS13(t *testing.T) {
	t.Setenv(EnvTLSCert, "")
	t.Setenv(EnvTLSKey, "")
	resetLAN(t)
	SetLANEnabled(true)
	RefreshExtraHosts()
	t.Cleanup(func() { SetExtraHosts(nil) })

	lanIPs := hostkit.LocalIPs()
	if len(lanIPs) == 0 {
		t.Skip("当前环境无非回环局域网网卡 IP，跳过真实局域网回连验证")
	}
	lanIP := lanIPs[0]

	rawLn, err := net.Listen("tcp", "0.0.0.0:0")
	if err != nil {
		t.Fatalf("监听 0.0.0.0:0 失败：%v", err)
	}
	if !ListenerNeedsLANTLS(rawLn) {
		_ = rawLn.Close()
		t.Fatal("0.0.0.0 监听必须判定为需要局域网 TLS")
	}
	lanTLS, err := PrepareLANTLS(t.TempDir())
	if err != nil {
		_ = rawLn.Close()
		t.Fatalf("初始化 LAN TLS 失败：%v", err)
	}
	gate := New()
	gate.RequireRemoteTLS = true
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/health", func(w http.ResponseWriter, r *http.Request) {
		gate.Issue(w, r)
		_, _ = w.Write([]byte("ok"))
	})
	srv := &http.Server{Handler: gate.Middleware(mux), ReadHeaderTimeout: 5 * time.Second}
	wrapped := WrapLANListener(rawLn, lanTLS.TLSConfig())
	go func() { _ = srv.Serve(wrapped) }()
	t.Cleanup(func() { _ = srv.Close() })

	port := rawLn.Addr().(*net.TCPAddr).Port

	// 1. 回环连接继续走明文 HTTP（桌面 WebView2 路径）。
	loopClient := &http.Client{Timeout: 3 * time.Second}
	resp, err := loopClient.Get(fmt.Sprintf("http://127.0.0.1:%d/api/v1/health", port))
	if err != nil {
		t.Fatalf("回环 HTTP 请求失败：%v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || string(body) != "ok" {
		t.Fatalf("回环 HTTP 响应异常：%d %q", resp.StatusCode, string(body))
	}
	if cookies := resp.Cookies(); len(cookies) != 1 || cookies[0].Secure {
		t.Fatalf("回环 HTTP Cookie 不应置 Secure：%+v", cookies)
	}

	// 2. 非回环局域网地址明文 HTTP 必须被拒绝。
	lanHost := net.JoinHostPort(lanIP, fmt.Sprintf("%d", port))
	plainResp, plainErr := loopClient.Get("http://" + lanHost + "/api/v1/health")
	if plainErr == nil {
		b, _ := io.ReadAll(plainResp.Body)
		_ = plainResp.Body.Close()
		if plainResp.StatusCode == http.StatusOK || strings.Contains(string(b), "ok") {
			t.Fatalf("非回环明文 HTTP 绝不可返回 200：%d %q", plainResp.StatusCode, string(b))
		}
	}

	// 3. TLS 1.2 降级握手必须被拒绝。
	tls12Client := &http.Client{
		Timeout: 3 * time.Second,
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{InsecureSkipVerify: true, MaxVersion: tls.VersionTLS12},
		},
	}
	if r, err := tls12Client.Get("https://" + lanHost + "/api/v1/health"); err == nil {
		_ = r.Body.Close()
		t.Fatal("TLS 1.2 降级握手必须被拒绝")
	}

	// 4. TLS 1.3 正常握手、证书指纹一致且签发 Secure Cookie。
	var seenFP string
	tls13Client := &http.Client{
		Timeout: 3 * time.Second,
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{
				InsecureSkipVerify: true,
				MinVersion:         tls.VersionTLS13,
				VerifyPeerCertificate: func(rawCerts [][]byte, _ [][]*x509.Certificate) error {
					if len(rawCerts) == 0 {
						return fmt.Errorf("未返回证书")
					}
					leaf, err := x509.ParseCertificate(rawCerts[0])
					if err != nil {
						return err
					}
					seenFP = certFingerprintSHA256(leaf)
					return nil
				},
			},
		},
	}
	tlsResp, err := tls13Client.Get("https://" + lanHost + "/api/v1/health")
	if err != nil {
		t.Fatalf("局域网 TLS 1.3 请求失败：%v", err)
	}
	tlsBody, _ := io.ReadAll(tlsResp.Body)
	_ = tlsResp.Body.Close()
	if tlsResp.StatusCode != http.StatusOK || string(tlsBody) != "ok" {
		t.Fatalf("局域网 TLS 1.3 响应异常：%d %q", tlsResp.StatusCode, string(tlsBody))
	}
	if seenFP != lanTLS.Fingerprint() {
		t.Fatalf("握手证书指纹不一致：got=%s want=%s", seenFP, lanTLS.Fingerprint())
	}
	if cookies := tlsResp.Cookies(); len(cookies) != 1 || !cookies[0].Secure || !cookies[0].HttpOnly {
		t.Fatalf("局域网 HTTPS Cookie 必须带 Secure+HttpOnly：%+v", cookies)
	}
}

type fakeLocalAddrConn struct {
	net.Conn
	localAddr net.Addr
}

func (f fakeLocalAddrConn) LocalAddr() net.Addr { return f.localAddr }

func TestGetCertificateIgnoresLinkLocalAndRespectsExpiredCooldown(t *testing.T) {
	t.Setenv(EnvTLSCert, "")
	t.Setenv(EnvTLSKey, "")
	dir := t.TempDir()
	lanTLS, err := PrepareLANTLS(dir)
	if err != nil {
		t.Fatalf("PrepareLANTLS: %v", err)
	}
	origFP := lanTLS.Fingerprint()

	for _, addr := range []string{"[fe80::1%eth0]:28765", "169.254.10.20:28765"} {
		hello := &tls.ClientHelloInfo{
			Conn: fakeLocalAddrConn{localAddr: &net.UnixAddr{Name: addr, Net: "tcp"}},
		}
		if _, err := lanTLS.getCertificate(hello); err != nil {
			t.Fatalf("link-local %s getCertificate err: %v", addr, err)
		}
		if lanTLS.Fingerprint() != origFP {
			t.Fatalf("link-local %s 不得触发证书重签", addr)
		}
	}

	// 过期且不可写路径下必须走冷却，不反复重算。
	now := time.Now().Add(400 * 24 * time.Hour)
	lanTLS.now = func() time.Time { return now }
	lanTLS.dataDir = filepath.Join(dir, "missing-dir-file")
	if err := os.WriteFile(lanTLS.dataDir, []byte("block"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := lanTLS.getCertificate(&tls.ClientHelloInfo{}); err == nil {
		t.Fatal("过期且写入失败时必须返回错误")
	}
	if _, err := lanTLS.getCertificate(&tls.ClientHelloInfo{}); err == nil || !strings.Contains(err.Error(), "冷却") {
		t.Fatalf("过期失败后的立即重试必须命中冷却，实际=%v", err)
	}
}

func TestTrustProxyLocalRequestAndHeaderSpoofBoundaries(t *testing.T) {
	t.Setenv(EnvTrustProxy, "1")
	t.Setenv(EnvTrustedHosts, "holdexar.example.com")
	RefreshExtraHosts()
	t.Cleanup(func() {
		t.Setenv(EnvTrustProxy, "")
		t.Setenv(EnvTrustedHosts, "")
		RefreshExtraHosts()
	})

	// 1. 同机反代转发来的请求不得视作本机直连，且明文转发头被 426 拦下。
	proxiedHTTP := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:28765/api/v1/health", nil)
	proxiedHTTP.Host = "holdexar.example.com"
	proxiedHTTP.RemoteAddr = "127.0.0.1:50000"
	proxiedHTTP.Header.Set("X-Forwarded-For", "192.168.1.99")
	proxiedHTTP.Header.Set("X-Forwarded-Proto", "http")
	if IsLocalRequest(proxiedHTTP) {
		t.Fatal("带代理转发头的回环连接不得被视为本机直连")
	}
	g := New()
	g.RequireRemoteTLS = true
	h := g.Middleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, proxiedHTTP)
	if rec.Code != http.StatusUpgradeRequired {
		t.Fatalf("反代明文 HTTP 请求在 RequireRemoteTLS 下应返回 426，实际=%d", rec.Code)
	}

	// 2. 反代 HTTPS 转发头通过 TLS 闸，但仍不是本机直连（未鉴权 OPTIONS 与回环 Host 伪造均拒绝）。
	proxiedHTTPS := proxiedHTTP.Clone(proxiedHTTP.Context())
	proxiedHTTPS.Header.Set("X-Forwarded-Proto", "https")
	if IsLocalRequest(proxiedHTTPS) {
		t.Fatal("HTTPS 反代转发连接仍不得绕过本机直连限制")
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, proxiedHTTPS)
	if rec.Code != http.StatusOK {
		t.Fatalf("HTTPS 反代转发请求应通过 TLS 闸，实际=%d", rec.Code)
	}
	optReq := httptest.NewRequest(http.MethodOptions, "http://127.0.0.1:28765/api/v1/x", nil)
	optReq.Host = "holdexar.example.com"
	optReq.RemoteAddr = "127.0.0.1:50000"
	optReq.Header.Set("X-Forwarded-Proto", "https")
	optReq.Header.Set("X-Forwarded-Port", "443")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, optReq)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("反代未鉴权 OPTIONS 必须返回 403，实际=%d", rec.Code)
	}
	loopHostReq := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:28765/api/v1/health", nil)
	loopHostReq.Host = "127.0.0.1:28765"
	loopHostReq.RemoteAddr = "127.0.0.1:50000"
	loopHostReq.Header.Set("X-Forwarded-Host", "evil.local")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, loopHostReq)
	if rec.Code != http.StatusMisdirectedRequest {
		t.Fatalf("带代理转发头的回环 Host 必须返回 421，实际=%d", rec.Code)
	}

	// 3. 非内网公网对端不得伪造 X-Forwarded-Proto / X-Forwarded-Port。
	publicSpoof := httptest.NewRequest(http.MethodPost, "http://holdexar.example.com/api/v1/x", nil)
	publicSpoof.Host = "holdexar.example.com"
	publicSpoof.RemoteAddr = "203.0.113.9:51234"
	publicSpoof.Header.Set("Origin", "https://holdexar.example.com")
	publicSpoof.Header.Set("X-Forwarded-Proto", "https")
	if OriginAllowed(publicSpoof) {
		t.Fatal("非回环/非内网对端不得借 X-Forwarded-Proto 绕过同协议校验")
	}

	// 4. IPv6 字面量尾缀非法字符必须拒绝。
	if HostAllowed("[::1]evil") || hostnameOf("[::1]evil") != "" {
		t.Fatal("[::1]evil 必须被 HostAllowed/hostnameOf 拒绝")
	}
}

