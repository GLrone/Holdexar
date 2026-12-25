package clashcfg

import (
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"
)

func TestPropertyYAMLRejectsAliasBombsAndExcessiveNesting(t *testing.T) {
	rng := rand.New(rand.NewPCG(10101, 1))

	// Billion-Laughs style acyclic exponential alias expansion must fail deterministically within budget.
	for _, levels := range []int{18, 22, 26} {
		var b strings.Builder
		b.WriteString("a0: &a0 [\"x\", \"y\"]\n")
		for i := 1; i <= levels; i++ {
			b.WriteString(fmt.Sprintf("a%d: &a%d [*a%d, *a%d]\n", i, i, i-1, i-1))
		}
		b.WriteString(fmt.Sprintf("root: *a%d\n", levels))
		if _, err := LoadYAML(b.String()); err == nil {
			t.Fatalf("LoadYAML must reject exponential alias bomb at depth %d", levels)
		}
	}

	// Nesting strictly deeper than yamlMaxDepth (128) must be rejected.
	for _, depth := range []int{yamlMaxDepth + 5, yamlMaxDepth + 40} {
		var b strings.Builder
		for i := 0; i < depth; i++ {
			b.WriteString(strings.Repeat("  ", i))
			b.WriteString("k:\n")
		}
		b.WriteString(strings.Repeat("  ", depth))
		b.WriteString("1\n")
		if _, err := LoadYAML(b.String()); err == nil {
			t.Fatalf("LoadYAML must reject nesting depth=%d (> %d)", depth, yamlMaxDepth)
		}
	}

	// Valid YAML with bounded merge keys and aliases succeeds and overrides properly.
	for i := 0; i < 80; i++ {
		port := 1000 + rng.IntN(50000)
		overridePort := port + 1
		text := fmt.Sprintf(`
base: &base
  server: node.example.com
  port: %d
  tls: true
proxies:
  - name: p1
    <<: *base
    port: %d
`, port, overridePort)
		doc, err := LoadYAML(text)
		if err != nil {
			t.Fatalf("valid merge YAML failed: %v", err)
		}
		proxies, ok := doc["proxies"].([]any)
		if !ok || len(proxies) != 1 {
			t.Fatalf("unexpected proxies: %#v", doc["proxies"])
		}
		p1 := proxies[0].(map[string]any)
		if p1["port"] != int64(overridePort) || p1["server"] != "node.example.com" {
			t.Fatalf("merge key override mismatch: %#v", p1)
		}
	}
}

func TestPropertyStrOrAndRenderNodeBundleSafety(t *testing.T) {
	// strOr must fall back on empty string or nil, preserving non-empty scalars.
	for _, v := range []any{nil, ""} {
		if got := strOr(v, "fallback"); got != "fallback" {
			t.Fatalf("strOr(%#v, fallback) = %q, want fallback", v, got)
		}
	}
	if got := strOr("hello", "fallback"); got != "hello" {
		t.Fatalf("strOr(\"hello\") = %q", got)
	}

	// RenderNodeBundle must reject missing targets and cyclic dialer-proxy chains.
	if _, err := RenderNodeBundle(
		[]map[string]any{{"name": "n1", "type": "socks5", "server": "1.1.1.1", "dialer-proxy": "missing"}},
		map[string]string{"n1": "r1"},
		BundleOptions{Roots: []string{"n1"}, RootsSet: true},
	); err == nil {
		t.Fatal("RenderNodeBundle must reject missing dialer-proxy dependency")
	}

	if _, err := RenderNodeBundle(
		[]map[string]any{
			{"name": "n1", "type": "socks5", "server": "1.1.1.1", "dialer-proxy": "n2"},
			{"name": "n2", "type": "socks5", "server": "2.2.2.2", "dialer-proxy": "n1"},
		},
		map[string]string{"n1": "r1", "n2": "r2"},
		BundleOptions{Roots: []string{"n1"}, RootsSet: true},
	); err == nil {
		t.Fatal("RenderNodeBundle must reject cyclic dialer-proxy dependency")
	}
}
