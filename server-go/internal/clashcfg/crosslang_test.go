package clashcfg

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func nodePayload(name string) map[string]any {
	return map[string]any{
		"name": name, "type": "ss", "server": name + ".example.com",
		"port": int64(8388), "cipher": "aes-256-gcm", "password": "pw-" + name,
	}
}

func TestCrossLangRenderSubscription(t *testing.T) {
	subscription := "mixed-port: 17890\n" +
		"external-controller: 0.0.0.0:9999\n" +
		"secret: untrusted\n" +
		"tun:\n" +
		"  enable: true\n" +
		"geodata-mode: true\n" +
		"rule-providers:\n" +
		"  region:\n" +
		"    type: http\n" +
		"    url: https://example.invalid/rules\n" +
		"rules:\n" +
		"- GEOIP,CN,DIRECT\n" +
		"- MATCH,DIRECT\n" +
		"dns:\n" +
		"  enable: true\n" +
		"  ipv6: false\n" +
		"  nameserver:\n" +
		"  - 223.5.5.5\n" +
		"  - 119.29.29.29\n" +
		"  nameserver-policy:\n" +
		"    geosite:cn: 223.5.5.5\n" +
		"proxies:\n" +
		"- name: 节点A\n" +
		"  type: ss\n" +
		"  server: a.example.com\n" +
		"  port: 8388\n" +
		"  cipher: aes-256-gcm\n" +
		"  password: pw-a\n" +
		"- name: 落地B\n" +
		"  type: ss\n" +
		"  server: b.example.com\n" +
		"  port: 8443\n" +
		"  cipher: aes-256-gcm\n" +
		"  password: pw-b\n" +
		"  dialer-proxy: 中转组\n" +
		"- name: 中转机\n" +
		"  type: vmess\n" +
		"  server: c.example.com\n" +
		"  port: 443\n" +
		"  uuid: 11111111-2222-3333-4444-555555555555\n" +
		"  alterId: 0\n" +
		"  cipher: auto\n" +
		"  ws-opts:\n" +
		"    path: /ws\n" +
		"    headers:\n" +
		"      Host: c.example.com\n" +
		"proxy-groups:\n" +
		"- name: 中转组\n" +
		"  type: url-test\n" +
		"  proxies: [中转机, 节点A]\n" +
		"  url: http://www.gstatic.com/generate_204\n" +
		"  interval: 300\n" +
		"- name: 未引用组\n" +
		"  type: select\n" +
		"  proxies: [节点A]\n"

	out, err := RenderSubscriptionConfig(subscription)
	if err != nil {
		t.Fatalf("渲染失败：%v", err)
	}
	if err := ValidateExecutionConfigText(out); err != nil {
		t.Fatalf("渲染产物未过安全校验：%v", err)
	}
	doc, err := LoadYAML(out)
	if err != nil {
		t.Fatalf("产物解析失败：%v", err)
	}
	if doc["mode"] != "global" || doc["allow-lan"] != false {
		t.Fatalf("顶层运行期约束不符：%#v", doc)
	}
	for _, banned := range []string{"tun", "geodata-mode", "rule-providers", "external-controller", "secret"} {
		if _, ok := doc[banned]; ok {
			t.Fatalf("应剥除键残留：%s", banned)
		}
	}
	groups, _ := doc["proxy-groups"].([]any)
	if len(groups) != 1 {
		t.Fatalf("仅被 dialer-proxy 引用的组应保留，实际 %d", len(groups))
	}
}

func TestCrossLangRenderErrors(t *testing.T) {
	cases := []struct {
		text string
		want string
	}{
		{"proxies: []\n", "没有节点"},
		{"proxies:\n- name: n\n  type: ss\n  server: s\n  port: 1\nproxy-providers:\n  p: {}\n", "未展开的节点来源"},
		{": : 不是 YAML [\n", ""},
	}
	for i, c := range cases {
		_, err := RenderSubscriptionConfig(c.text)
		if err == nil {
			t.Fatalf("case %d 应拒绝", i)
		}
		if c.want != "" && !strings.Contains(err.Error(), c.want) {
			t.Fatalf("case %d 错误消息不符：got %v want %s", i, err, c.want)
		}
	}
}

func TestCrossLangResolveNodeDependencies(t *testing.T) {
	payloads := []map[string]any{
		nodePayload("原始A"),
		nodePayload("原始B"),
	}
	payloads[1]["dialer-proxy"] = "原始A"
	payloads[1]["ws-opts"] = map[string]any{
		"path": "/ws", "headers": map[string]any{"Host": "h.example.com"},
	}
	names := map[string]string{"原始A": "sub-1|香港 01", "原始B": "sub-1|落地 02"}

	proxies, err := ResolveNodeDependencies(payloads, names)
	if err != nil {
		t.Fatalf("依赖解析失败：%v", err)
	}
	if len(proxies) != 2 {
		t.Fatalf("节点数不符：%d", len(proxies))
	}
	if proxies[0]["name"] != "sub-1|香港 01" || proxies[1]["name"] != "sub-1|落地 02" {
		t.Fatalf("节点重命名不符：%#v", proxies)
	}
	if proxies[1]["dialer-proxy"] != "sub-1|香港 01" {
		t.Fatalf("dialer-proxy 重映射不符：%#v", proxies[1]["dialer-proxy"])
	}
}

func TestCrossLangInjectProbeLanes(t *testing.T) {
	base := "mixed-port: 17890\n" +
		"external-controller: 127.0.0.1:19090\n" +
		"proxies:\n" +
		"- name: n1\n" +
		"  type: ss\n" +
		"  server: s.example.com\n" +
		"  port: 8388\n" +
		"proxy-groups:\n" +
		"- name: 旧" + ProbeLaneGroupPrefix + "-1\n" +
		"  type: select\n" +
		"  include-all: true\n" +
		"listeners:\n" +
		"- name: 旧" + ProbeLaneGroupPrefix + "-1-in\n" +
		"  type: mixed\n" +
		"  port: 9999\n" +
		"  proxy: 旧" + ProbeLaneGroupPrefix + "-1\n"
	pins := make([]int, ProbeLaneCount)
	for i := range pins {
		pins[i] = 21100 + i
	}
	text := InjectProbeLanes(base, ProbeLaneOptions{
		PortBase: 21100, PortSpan: 900, PinPorts: pins,
	})
	doc, err := LoadYAML(text)
	if err != nil {
		t.Fatalf("产物解析失败：%v", err)
	}
	listeners, _ := doc["listeners"].([]any)
	if len(listeners) != ProbeLaneCount+1 {
		t.Fatalf("listener 数不符：%d", len(listeners))
	}
}

func TestCrossLangPrepareRuntimeConfig(t *testing.T) {
	poolText := "proxies:\n" +
		"- name: 池节点A\n  type: ss\n  server: a.example.com\n  port: 8388\n  cipher: aes-256-gcm\n  password: pa\n" +
		"- name: 池节点B\n  type: ss\n  server: b.example.com\n  port: 8388\n  cipher: aes-256-gcm\n  password: pb\n" +
		"- name: 池节点C\n  type: ss\n  server: c.example.com\n  port: 8388\n  cipher: aes-256-gcm\n  password: pc\n"
	probePins := make([]string, 0, ProbeLaneCount)
	for i := 0; i < ProbeLaneCount; i++ {
		probePins = append(probePins,
			fmt.Sprintf("- name: %s-%d-in\n  type: mixed\n  port: %d\n  listen: 127.0.0.1\n  proxy: %s-%d\n",
				ProbeLaneGroupPrefix, i+1, 21100+i, ProbeLaneGroupPrefix, i+1))
	}
	pinnedRuntime := "external-controller: 127.0.0.1:21154\n" +
		"secret: pinned-secret\n" +
		"mixed-port: 21153\n" +
		"listeners:\n" +
		"- name: lane-0-in\n  type: mixed\n  port: 21150\n  listen: 127.0.0.1\n  proxy: lane-0\n" +
		"- name: lane-1-in\n  type: mixed\n  port: 21151\n  listen: 127.0.0.1\n  proxy: lane-1\n" +
		"- name: lane-2-in\n  type: mixed\n  port: 21152\n  listen: 127.0.0.1\n  proxy: lane-2\n" +
		strings.Join(probePins, "")

	dataDir := t.TempDir()
	poolPath := filepath.Join(dataDir, "proxypool", "crawl-pool.yaml")
	if err := os.MkdirAll(filepath.Dir(poolPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(poolPath, []byte(poolText), 0o644); err != nil {
		t.Fatal(err)
	}
	rtPath := filepath.Join(dataDir, "proxypool", "crawl-runtime.yaml")
	if err := os.WriteFile(rtPath, []byte(pinnedRuntime), 0o644); err != nil {
		t.Fatal(err)
	}

	_, goText, err := PrepareRuntimeConfig(dataDir, 3, true)
	if err != nil {
		t.Fatalf("PrepareRuntimeConfig 失败：%v", err)
	}
	goDoc, err := LoadYAML(goText)
	if err != nil {
		t.Fatalf("产物解析失败：%v", err)
	}
	if goDoc["secret"] != "pinned-secret" || goDoc["external-controller"] != "127.0.0.1:21154" || goDoc["mixed-port"] != int64(21153) {
		t.Fatalf("pinRunning 未保留现役端点：%#v", goDoc)
	}
}
