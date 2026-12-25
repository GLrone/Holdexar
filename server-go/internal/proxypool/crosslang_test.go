package proxypool

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func proxypoolWorktreeRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.work")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Skip("未定位到仓库根目录")
		}
		dir = parent
	}
}

func TestCrossLangIdentityHash(t *testing.T) {
	config := func(extra map[string]any) map[string]any {
		base := map[string]any{
			"name": "香港 01", "type": "ss", "server": "hk1.example.com",
			"port": json.Number("8443"), "cipher": "aes-256-gcm", "password": "p@ss",
		}
		for k, v := range extra {
			base[k] = v
		}
		return base
	}
	fingerprintCases := []map[string]any{
		{"tag": "abc12345.example.com", "config": config(nil)},
		{"tag": "abc12345.example.com", "config": config(map[string]any{"password": "rotated"})},
		{"tag": "ffff8888.other.org", "config": config(nil)},
		{"tag": "abc12345.example.com", "config": config(map[string]any{"port": json.Number("9999")})},
		{"tag": "abc12345.example.com", "config": config(map[string]any{
			"name": "改名 #7", "udp": true, "tfo": true, "smux": map[string]any{"enabled": true},
		})},
		{"tag": "abc12345.example.com", "config": map[string]any{
			"type": "http", "server": "127.0.0.1", "port": json.Number("7890"),
		}},
		{"tag": "abc12345.example.com", "config": map[string]any{
			"type": "http", "server": "127.0.0.1", "port": json.Number("7891"),
		}},
		{"tag": "abc12345.example.com", "config": map[string]any{
			"type": "http", "server": "127.0.0.1", "port": json.Number("7890"),
			"username": "u", "password": "p",
		}},
		{"tag": "abc12345.example.com", "config": map[string]any{
			"name": "嵌套", "type": "vmess", "server": "s.example.com", "port": json.Number("443"),
			"uuid": "u", "ws-opts": map[string]any{
				"path": "/path", "headers": map[string]any{"Host": "h.example.com", "X-B": "值2"},
			},
		}},
		{"tag": "abc12345.example.com", "config": map[string]any{
			"name": "浮点与空", "type": "ss", "server": "s2", "port": json.Number("1.5"),
			"ratio": json.Number("0.25"), "comment": nil, "flag": true,
			"big": json.Number("12345678901234567890"),
		}},
		{"tag": "abc12345.example.com", "config": map[string]any{
			"name": "列表明", "type": "ss", "server": "s3", "port": json.Number("2"),
			"alpn": []any{"h2", "http/1.1"}, "nums": []any{json.Number("1"), json.Number("2.5")},
		}},
		{"tag": "", "config": config(nil)},
		{"tag": "abc12345.example.com", "config": map[string]any{
			"password": "p@ss", "port": json.Number("8443"), "server": "hk1.example.com",
			"type": "ss", "name": "香港 01", "cipher": "aes-256-gcm",
		}},
		{"tag": "abc12345.example.com", "config": map[string]any{
			"name": "未知键", "type": "ss", "server": "hk1.example.com", "port": json.Number("8443"),
			"cipher": "aes-256-gcm", "password": "p@ss", "new-opt": "x",
		}},
		{"tag": "abc12345.example.com", "config": map[string]any{
			"name": "控制符😀中文", "type": "ss", "server": "s5", "port": json.Number("3"),
			"password": "a\"b\\c\nd\tx",
		}},
	}
	wantFingerprints := []string{
		"c9d11e029be0912dfeb727745e925ff7b65181b60cd45766ba94286e64694e0d",
		"f28691dec76243e7f40cb00b84d01742e81fed0c9face5c1913e2c574b71ba79",
		"08d2da389d4620f836cfd074f0e14b707aabe79817675e349063df3e4366b4ef",
		"c9d11e029be0912dfeb727745e925ff7b65181b60cd45766ba94286e64694e0d",
		"c9d11e029be0912dfeb727745e925ff7b65181b60cd45766ba94286e64694e0d",
		"90d9d5af6cc3e3c79b9fbd88c0bcd0878d27428861b10c8687822e005a8a248d",
		"52449a27168d4dae9c2a938fdd26cc99a7b3e120857a131f484cf7b57cc738a2",
		"22668580457fd00745192ad29bdb82ed062e192b53349781c930270ba79df89a",
		"c10a638b18d8e2c946b1ed1f1215da421c3ff461ceb1854706b703ec98e1f915",
		"13dab6ee2e50e58303b062259c24b5c9c29aed5371433f85fd9d1c0c5f2b7927",
		"0aeb3017f38f42948e745da812c9bb3f5c5cb05c427d5930b97ba4523218dd6b",
		"4905c00dc71833e99d9f0b9b2f710c8b2956612beb5b27c712f27bf1c9171e91",
		"c9d11e029be0912dfeb727745e925ff7b65181b60cd45766ba94286e64694e0d",
		"c17a4500910117835b52c8b8a832e281dee9e36ab78a8f369a7dc2361dcde78e",
		"c2651e0c53940efb919aab7781f015a983dc6cd6d4ae84b49129221a38cf881b",
	}
	tagURLs := []string{
		"https://sub.example.com/token?x=1",
		"https://a.b.c.example.com/token",
		"http://EXAMPLE.com/x",
		"https://user:pass@sub.example.com:8443/p",
		"https://localhost/x",
		"",
		"   ",
		"https://203.0.113.7:2053/sub",
		"https://[2001:db8::1]:443/sub",
		"vmess://eyJhZGQiOiJleGFtcGxlLmNvbSJ9",
	}
	wantTags := []string{
		"90129b45.example.com",
		"ef93310c.example.com",
		"00b046b1.example.com",
		"651c233d.example.com",
		"17c23596.localhost",
		"e3b0c442",
		"e3b0c442",
		"c3ff90e5.113.7",
		"c62d889f.2001:db8::1",
		"5a00e95e.eyjhzgqioijlegftcgxllmnvbsj9",
	}
	portIdentityCases := []struct {
		config map[string]any
		want   bool
	}{
		{map[string]any{"type": "ss", "server": "s", "port": json.Number("1")}, true},
		{map[string]any{"type": "ss", "server": "s", "port": json.Number("1"), "name": "x", "udp": true}, true},
		{map[string]any{"type": "ss", "server": "s", "port": json.Number("1"), "password": "p"}, false},
		{map[string]any{"server": "s", "port": json.Number("1")}, true},
		{map[string]any{}, true},
		{map[string]any{"type": "ss", "server": "s", "port": json.Number("1"), "ws-opts": map[string]any{}}, false},
	}

	for i, c := range fingerprintCases {
		got, err := NodeFingerprint(c["config"].(map[string]any), c["tag"].(string))
		if err != nil {
			t.Fatalf("case %d 失败：%v", i, err)
		}
		if got != wantFingerprints[i] {
			t.Fatalf("case %d 指纹不一致：\ngot  %s\nwant %s", i, got, wantFingerprints[i])
		}
	}
	for i, u := range tagURLs {
		if got := SubscriptionTag(u); got != wantTags[i] {
			t.Fatalf("tag %q：got %s want %s", u, got, wantTags[i])
		}
	}
	for i, c := range portIdentityCases {
		if got := PortIsIdentity(c.config); got != c.want {
			t.Fatalf("port_is_identity case %d：got %v want %v", i, got, c.want)
		}
	}
}

func TestCrossLangParseNodes(t *testing.T) {
	wantFingerprints := []string{
		"110c880ef2a31d7c708f47f9aac8caadcfb5d1f939512de5b94aecbc9489b713",
		"315bb1d83127b3db2600e0838202e418eaa221255b2f269a03936887e6b07399",
		"844bb87d45d0db8086492f1ec7deb4f0447c45c88dabf0ce8612519bf32613ab",
		"2167b92dc307c3b15a21ed08674c4311006742dc2a75328891a60d1ec4ef1471",
	}
	nodes, err := ParseNodes([]byte(sampleSubscription), FormatYAML)
	if err != nil {
		t.Fatalf("解析失败：%v", err)
	}
	if len(nodes) != len(wantFingerprints) {
		t.Fatalf("节点数不一致：got %d want %d", len(nodes), len(wantFingerprints))
	}
	for i, node := range nodes {
		fp, err := NodeFingerprint(node, "crosslang")
		if err != nil {
			t.Fatal(err)
		}
		if fp != wantFingerprints[i] {
			t.Fatalf("节点 %d 指纹不一致：got %s want %s", i, fp, wantFingerprints[i])
		}
	}
}
