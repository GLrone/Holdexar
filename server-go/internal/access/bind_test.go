package access

import "testing"

func TestValidBindScope(t *testing.T) {
	for scope, want := range map[string]bool{
		"":         true,
		"loopback": true,
		"lan":      true,
		"0.0.0.0":  false,
		"Loopback": false,
		"lan ":     false,
		"bogus":    false,
	} {
		if got := ValidBindScope(scope); got != want {
			t.Fatalf("ValidBindScope(%q)=%v want %v", scope, got, want)
		}
	}
}

func TestResolveBindHost(t *testing.T) {
	if got := ResolveBindHost(BindScopeLAN); got != "0.0.0.0" {
		t.Fatalf("lan 绑定 host=%q", got)
	}
	for _, scope := range []string{BindScopeLoopback, ""} {
		if got := ResolveBindHost(scope); got != "127.0.0.1" {
			t.Fatalf("scope %q 绑定 host=%q，应为回环", scope, got)
		}
	}
}

func TestEnvHostForcedAndSplit(t *testing.T) {
	t.Setenv(EnvHost, "192.168.5.7:28999")
	if !EnvHostForced() {
		t.Fatal("HOLDEXAR_HOST 已设置时 EnvHostForced 应为真")
	}
	host, port := SplitEnvHost("28765")
	if host != "192.168.5.7" || port != "28999" {
		t.Fatalf("带端口拆分=%q/%q", host, port)
	}

	t.Setenv(EnvHost, "192.168.5.7")
	host, port = SplitEnvHost("28765")
	if host != "192.168.5.7" || port != "28765" {
		t.Fatalf("缺端口拆分=%q/%q", host, port)
	}

	t.Setenv(EnvHost, "")
	if EnvHostForced() {
		t.Fatal("空环境变量不应视为显式指定")
	}
	host, port = SplitEnvHost("28765")
	if host != "" || port != "" {
		t.Fatalf("未设置时应返回空：%q/%q", host, port)
	}
}
