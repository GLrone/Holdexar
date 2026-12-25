package access

import (
	"net"
	"os"
	"strings"
)

// 环境变量名：HOLDEXAR_HOST 显式覆盖监听地址（host 或 host:port）。
const EnvHost = "HOLDEXAR_HOST"

// 监听范围二态：仅本机回环（默认）或局域网开放（绑全部网卡，含回环）。
// 指定单个 IP 不支持：DHCP 换址后指定监听会启动失败，回环必须保持在监听面内。
const (
	BindScopeLoopback = "loopback"
	BindScopeLAN      = "lan"
)

// ValidBindScope 判定绑定面取值合法（空串视作默认 loopback）。
func ValidBindScope(scope string) bool {
	switch scope {
	case "", BindScopeLoopback, BindScopeLAN:
		return true
	}
	return false
}

// EnvHostForced 环境变量 HOLDEXAR_HOST 显式指定监听地址时绑定面由环境决定，设置页锁定。
func EnvHostForced() bool {
	return strings.TrimSpace(os.Getenv(EnvHost)) != ""
}

// ResolveBindHost 按监听范围返回绑定 host：lan 绑全部网卡（0.0.0.0，IPv6 由系统双栈决定），loopback 绑回环。
func ResolveBindHost(scope string) string {
	if scope == BindScopeLAN {
		return "0.0.0.0"
	}
	return "127.0.0.1"
}

// SplitEnvHost 拆分 HOLDEXAR_HOST 的 host 与端口（缺省端口回退 defaultPort）。
func SplitEnvHost(defaultPort string) (host, port string) {
	raw := strings.TrimSpace(os.Getenv(EnvHost))
	if raw == "" {
		return "", ""
	}
	if h, p, err := net.SplitHostPort(raw); err == nil {
		return h, p
	}
	return raw, defaultPort
}
