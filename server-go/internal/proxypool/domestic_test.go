package proxypool

import (
	"context"
	"net/netip"
	"testing"

	"holdexar/server-go/internal/netenv"
)

func TestResolveDomesticDirect(t *testing.T) {
	db, _, _ := newTestDB(t)
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS app_settings (key VARCHAR(100) PRIMARY KEY, value_json TEXT, updated_at DATETIME)`); err != nil {
		t.Fatal(err)
	}
	setStrategy := func(v string) {
		t.Helper()
		if _, err := db.Exec(`INSERT INTO app_settings(key,value_json) VALUES('proxy.strategy',?) ON CONFLICT(key) DO UPDATE SET value_json=excluded.value_json`, `"`+v+`"`); err != nil {
			t.Fatal(err)
		}
	}
	setTun := func(on bool) {
		t.Helper()
		addr := netip.MustParseAddr("1.2.3.4")
		if on {
			addr = netip.MustParseAddr("198.18.0.10")
		}
		netenv.ResetTakeoverForTest(func(context.Context, string, string) ([]netip.Addr, error) {
			return []netip.Addr{addr}, nil
		})
	}
	fallback := func(context.Context) (string, error) { return "http://127.0.0.1:9999", nil }
	run := func() string {
		t.Helper()
		got, err := ResolveDomesticDirect(context.Background(), db, fallback)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	// 程序接管出口且本机无 TUN：境内站点直连。
	setStrategy("proxy_first")
	setTun(false)
	if got := run(); got != "" {
		t.Fatalf("proxy strategy without TUN should go direct, got %q", got)
	}
	// 本机 TUN 接管：沿用原解析。
	setTun(true)
	if got := run(); got != "http://127.0.0.1:9999" {
		t.Fatalf("TUN takeover should keep fallback, got %q", got)
	}
	// 直连策略（跟随本机网络）：沿用原解析。
	setStrategy("direct_only")
	setTun(false)
	if got := run(); got != "http://127.0.0.1:9999" {
		t.Fatalf("direct_only should follow host network, got %q", got)
	}
}
