package access

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"math/big"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"holdexar/hostkit"
)

const (
	EnvTLSCert = "HOLDEXAR_TLS_CERT"
	EnvTLSKey  = "HOLDEXAR_TLS_KEY"

	TLSModeSelfSigned = "self_signed"
	TLSModeCustom     = "custom"

	tlsDirName         = "tls"
	tlsCertFile        = "lan.crt"
	tlsKeyFile         = "lan.key"
	tlsCertValidFor    = 365 * 24 * time.Hour
	tlsCertRenewBefore = 30 * 24 * time.Hour
	tlsRefreshCooldown = 30 * time.Second
)

// TLSInfo 运行期局域网 TLS 通道状态（供设置面展示证书模式与 SHA-256 指纹）。
type TLSInfo struct {
	Active      bool
	Mode        string
	Fingerprint string
}

var (
	tlsInfoMu sync.RWMutex
	tlsInfo   TLSInfo
)

func SetTLSInfo(info TLSInfo) {
	tlsInfoMu.Lock()
	tlsInfo = info
	tlsInfoMu.Unlock()
}

func CurrentTLSInfo() TLSInfo {
	tlsInfoMu.RLock()
	defer tlsInfoMu.RUnlock()
	return tlsInfo
}

func HasCustomTLSConfig() bool {
	return strings.TrimSpace(os.Getenv(EnvTLSCert)) != "" || strings.TrimSpace(os.Getenv(EnvTLSKey)) != ""
}

// LANTLS 管理局域网非回环连接的 TLS 1.3 证书与动态刷新。
type LANTLS struct {
	mu          sync.RWMutex
	dataDir     string
	mode        string
	cert        *tls.Certificate
	leaf        *x509.Certificate
	fingerprint string
	lastRefresh time.Time
	now         func() time.Time
	localIPs    func() []string
}

// PrepareLANTLS 初始化局域网 TLS 凭证：配置了外部 cert/key 时严格加载，否则在数据目录维护自签 ECDSA 证书。
func PrepareLANTLS(dataDir string) (*LANTLS, error) {
	certPath := strings.TrimSpace(os.Getenv(EnvTLSCert))
	keyPath := strings.TrimSpace(os.Getenv(EnvTLSKey))
	if (certPath == "") != (keyPath == "") {
		return nil, fmt.Errorf("必须同时指定 %s 与 %s", EnvTLSCert, EnvTLSKey)
	}
	l := &LANTLS{
		dataDir:  dataDir,
		now:      time.Now,
		localIPs: hostkit.LocalIPs,
	}
	if certPath != "" {
		l.mode = TLSModeCustom
		cert, leaf, err := loadAndValidateKeyPair(certPath, keyPath, l.nowTime())
		if err != nil {
			return nil, fmt.Errorf("加载自定义局域网 TLS 证书失败：%w", err)
		}
		l.cert = cert
		l.leaf = leaf
		l.fingerprint = certFingerprintSHA256(leaf)
		return l, nil
	}
	if strings.TrimSpace(dataDir) == "" {
		return nil, errors.New("缺少数据目录，无法初始化局域网 TLS 证书")
	}
	l.mode = TLSModeSelfSigned
	if err := l.loadOrGenerateSelfSigned(); err != nil {
		return nil, err
	}
	return l, nil
}

func (l *LANTLS) nowTime() time.Time {
	if l.now != nil {
		return l.now()
	}
	return time.Now()
}

func (l *LANTLS) Info() TLSInfo {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return TLSInfo{Active: l.cert != nil, Mode: l.mode, Fingerprint: l.fingerprint}
}

func (l *LANTLS) Fingerprint() string {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.fingerprint
}

func (l *LANTLS) ModeLabel() string {
	if l.mode == TLSModeCustom {
		return "自定义证书"
	}
	return "自签证书"
}

// TLSConfig 返回仅允许 TLS 1.3 且按 HTTP/1.1 协商的服务端配置。
func (l *LANTLS) TLSConfig() *tls.Config {
	return &tls.Config{
		MinVersion:     tls.VersionTLS13,
		NextProtos:     []string{"http/1.1"},
		GetCertificate: l.getCertificate,
	}
}

func (l *LANTLS) getCertificate(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
	now := l.nowTime()
	l.mu.RLock()
	cert := l.cert
	leaf := l.leaf
	mode := l.mode
	l.mu.RUnlock()
	if mode != TLSModeSelfSigned || cert == nil || leaf == nil {
		return cert, nil
	}
	if !l.needsDynamicRefresh(leaf, now, hello) {
		return cert, nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.needsDynamicRefresh(l.leaf, now, hello) {
		return l.cert, nil
	}
	if !l.lastRefresh.IsZero() && now.Sub(l.lastRefresh) < tlsRefreshCooldown {
		if l.cert != nil && l.leaf != nil && !now.After(l.leaf.NotAfter) {
			return l.cert, nil
		}
		return nil, errors.New("局域网 TLS 证书已过期且刷新处于冷却期")
	}
	l.lastRefresh = now
	if l.leaf != nil && !now.Add(tlsCertRenewBefore).After(l.leaf.NotAfter) {
		ips, dns := l.expectedSANs()
		if certCoversSANs(l.leaf, ips, dns) {
			return l.cert, nil
		}
	}
	if err := l.generateAndStoreLocked(now); err != nil {
		if l.cert != nil && l.leaf != nil && !now.After(l.leaf.NotAfter) {
			return l.cert, nil
		}
		return nil, err
	}
	SetTLSInfo(TLSInfo{Active: true, Mode: l.mode, Fingerprint: l.fingerprint})
	return l.cert, nil
}

func (l *LANTLS) needsDynamicRefresh(leaf *x509.Certificate, now time.Time, hello *tls.ClientHelloInfo) bool {
	if leaf == nil || now.Add(tlsCertRenewBefore).After(leaf.NotAfter) {
		return true
	}
	if hello != nil && hello.Conn != nil {
		if ip, ok := parsePeerAddr(hello.Conn.LocalAddr().String()); ok {
			unmapped := ip.Unmap().WithZone("")
			if !unmapped.IsValid() || unmapped.IsLoopback() || unmapped.IsLinkLocalUnicast() ||
				unmapped.IsLinkLocalMulticast() || unmapped.IsMulticast() || unmapped.IsUnspecified() {
				return false
			}
			if !certContainsIP(leaf, unmapped) {
				return true
			}
		}
	}
	return false
}

func (l *LANTLS) loadOrGenerateSelfSigned() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	dir := filepath.Join(l.dataDir, tlsDirName)
	certPath := filepath.Join(dir, tlsCertFile)
	keyPath := filepath.Join(dir, tlsKeyFile)
	if err := rejectSymlink(dir, true); err != nil {
		return err
	}
	if err := rejectSymlink(certPath, false); err != nil {
		return err
	}
	if err := rejectSymlink(keyPath, false); err != nil {
		return err
	}
	now := l.nowTime()
	ips, dns := l.expectedSANs()
	if cert, leaf, err := loadAndValidateKeyPair(certPath, keyPath, now); err == nil {
		if !now.Add(tlsCertRenewBefore).After(leaf.NotAfter) && certCoversSANs(leaf, ips, dns) {
			if err := hardenDirACL(dir); err != nil {
				return fmt.Errorf("收紧局域网 TLS 目录权限失败：%w", err)
			}
			if err := hardenFileACL(keyPath); err != nil {
				return fmt.Errorf("收紧局域网 TLS 私钥权限失败：%w", err)
			}
			l.cert = cert
			l.leaf = leaf
			l.fingerprint = certFingerprintSHA256(leaf)
			return nil
		}
	}
	return l.generateAndStoreLocked(now)
}

func (l *LANTLS) generateAndStoreLocked(now time.Time) error {
	dir := filepath.Join(l.dataDir, tlsDirName)
	certPath := filepath.Join(dir, tlsCertFile)
	keyPath := filepath.Join(dir, tlsKeyFile)
	if err := rejectSymlink(dir, true); err != nil {
		return err
	}
	if err := rejectSymlink(certPath, false); err != nil {
		return err
	}
	if err := rejectSymlink(keyPath, false); err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("创建局域网 TLS 目录失败：%w", err)
	}
	if err := rejectSymlink(dir, true); err != nil {
		return err
	}
	if err := hardenDirACL(dir); err != nil {
		return fmt.Errorf("收紧局域网 TLS 目录权限失败：%w", err)
	}
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return fmt.Errorf("生成局域网 TLS 私钥失败：%w", err)
	}
	serialMax := new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 128), big.NewInt(1))
	serial, err := rand.Int(rand.Reader, serialMax)
	if err != nil {
		return fmt.Errorf("生成证书序列号失败：%w", err)
	}
	serial.Add(serial, big.NewInt(1))
	ips, dns := l.expectedSANs()
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject: pkix.Name{
			CommonName:   "Holdexar LAN",
			Organization: []string{"Holdexar Local"},
		},
		NotBefore:             now.Add(-5 * time.Minute),
		NotAfter:              now.Add(tlsCertValidFor),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IPAddresses:           ips,
		DNSNames:              dns,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		return fmt.Errorf("签发局域网 TLS 证书失败：%w", err)
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		return fmt.Errorf("解析自签证书失败：%w", err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		return fmt.Errorf("编码局域网 TLS 私钥失败：%w", err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})
	if err := writeAtomicTLSFile(keyPath, keyPEM, 0o600, true); err != nil {
		return fmt.Errorf("写入局域网 TLS 私钥失败：%w", err)
	}
	if err := writeAtomicTLSFile(certPath, certPEM, 0o644, false); err != nil {
		return fmt.Errorf("写入局域网 TLS 证书失败：%w", err)
	}
	tlsCert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return fmt.Errorf("装配局域网 TLS 密钥对失败：%w", err)
	}
	tlsCert.Leaf = leaf
	l.cert = &tlsCert
	l.leaf = leaf
	l.fingerprint = certFingerprintSHA256(leaf)
	return nil
}

func (l *LANTLS) expectedSANs() ([]net.IP, []string) {
	ipSet := map[netip.Addr]struct{}{
		netip.MustParseAddr("127.0.0.1"): {},
		netip.MustParseAddr("::1"):       {},
	}
	dnsSet := map[string]struct{}{
		"localhost": {},
	}
	if l.localIPs != nil {
		for _, raw := range l.localIPs() {
			if addr, ok := parsePeerAddr(raw); ok {
				ipSet[addr.Unmap()] = struct{}{}
			}
		}
	}
	for _, host := range TrustedHosts() {
		if addr, ok := parsePeerAddr(host); ok {
			ipSet[addr.Unmap()] = struct{}{}
		} else if host != "" {
			dnsSet[strings.ToLower(host)] = struct{}{}
		}
	}
	ipStrs := make([]string, 0, len(ipSet))
	for a := range ipSet {
		ipStrs = append(ipStrs, a.String())
	}
	slices.Sort(ipStrs)
	ips := make([]net.IP, 0, len(ipStrs))
	for _, s := range ipStrs {
		a := netip.MustParseAddr(s)
		ips = append(ips, net.IP(a.AsSlice()))
	}
	dns := make([]string, 0, len(dnsSet))
	for d := range dnsSet {
		dns = append(dns, d)
	}
	slices.Sort(dns)
	return ips, dns
}

func loadAndValidateKeyPair(certPath, keyPath string, now time.Time) (*tls.Certificate, *x509.Certificate, error) {
	pair, err := tls.LoadX509KeyPair(certPath, keyPath)
	if err != nil {
		return nil, nil, err
	}
	if len(pair.Certificate) == 0 {
		return nil, nil, errors.New("证书链为空")
	}
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		return nil, nil, err
	}
	if now.After(leaf.NotAfter) {
		return nil, nil, fmt.Errorf("证书已过期（到期时刻 %s）", leaf.NotAfter.Format(time.RFC3339))
	}
	if now.Add(5 * time.Minute).Before(leaf.NotBefore) {
		return nil, nil, fmt.Errorf("证书尚未生效（生效时刻 %s）", leaf.NotBefore.Format(time.RFC3339))
	}
	pair.Leaf = leaf
	return &pair, leaf, nil
}

func rejectSymlink(path string, wantDir bool) error {
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
		return fmt.Errorf("拒绝使用符号链接或重解析点路径：%s", path)
	}
	if wantDir && !info.IsDir() {
		return fmt.Errorf("TLS 目录路径被非目录占用：%s", path)
	}
	if !wantDir && !info.Mode().IsRegular() {
		return fmt.Errorf("TLS 文件路径非常规文件：%s", path)
	}
	return nil
}

func writeAtomicTLSFile(dst string, data []byte, perm os.FileMode, private bool) error {
	var suffix [12]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		return err
	}
	tmp := dst + ".tmp." + hex.EncodeToString(suffix[:])
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return err
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmp)
		}
	}()
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if private {
		if err := hardenFileACL(tmp); err != nil {
			return err
		}
	}
	if err := os.Rename(tmp, dst); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func certCoversSANs(leaf *x509.Certificate, ips []net.IP, dns []string) bool {
	for _, raw := range ips {
		addr, ok := netip.AddrFromSlice(raw)
		if !ok {
			continue
		}
		if !certContainsIP(leaf, addr.Unmap()) {
			return false
		}
	}
	haveDNS := map[string]struct{}{}
	for _, d := range leaf.DNSNames {
		haveDNS[strings.ToLower(d)] = struct{}{}
	}
	for _, d := range dns {
		if _, ok := haveDNS[strings.ToLower(d)]; !ok {
			return false
		}
	}
	return true
}

func certContainsIP(leaf *x509.Certificate, target netip.Addr) bool {
	target = target.Unmap()
	for _, ip := range leaf.IPAddresses {
		if addr, ok := netip.AddrFromSlice(ip); ok && addr.Unmap() == target {
			return true
		}
	}
	return false
}

func certFingerprintSHA256(leaf *x509.Certificate) string {
	sum := sha256.Sum256(leaf.Raw)
	parts := make([]string, len(sum))
	for i, b := range sum {
		parts[i] = fmt.Sprintf("%02X", b)
	}
	return strings.Join(parts, ":")
}

// IsLoopbackAddr 判定监听或连接地址是否仅限回环（0.0.0.0 与 :: 均返回 false）。
func IsLoopbackAddr(addr net.Addr) bool {
	if addr == nil {
		return false
	}
	return PeerIsLoopback(addr.String())
}

// IsLoopbackConn 仅当本端与对端物理地址同为回环时放行本地明文通道。
func IsLoopbackConn(conn net.Conn) bool {
	if conn == nil {
		return false
	}
	return IsLoopbackAddr(conn.LocalAddr()) && IsLoopbackAddr(conn.RemoteAddr())
}

// ListenerNeedsLANTLS 非回环绑定或显式配置自定义 TLS 证书时必须启用局域网 TLS。
func ListenerNeedsLANTLS(ln net.Listener) bool {
	if ln == nil {
		return false
	}
	return !IsLoopbackAddr(ln.Addr()) || HasCustomTLSConfig()
}

type lanTLSListener struct {
	net.Listener
	tlsConfig *tls.Config
}

// WrapLANListener 为非回环连接包装强制 TLS 1.3，本机回环连接保持明文以兼容桌面窗口与本地工具。
func WrapLANListener(ln net.Listener, cfg *tls.Config) net.Listener {
	return &lanTLSListener{Listener: ln, tlsConfig: cfg}
}

func (l *lanTLSListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	if IsLoopbackConn(conn) {
		return conn, nil
	}
	return tls.Server(conn, l.tlsConfig), nil
}
