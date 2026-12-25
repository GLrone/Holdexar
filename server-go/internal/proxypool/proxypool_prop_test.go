package proxypool

import (
	"context"
	"database/sql"
	"fmt"
	"math/rand/v2"
	"path/filepath"
	"strings"
	"testing"

	"holdexar/server-go/internal/store"
)

func TestPropertyParseProxyURLAndProjectRedaction(t *testing.T) {
	rng := rand.New(rand.NewPCG(11111, 1))
	schemes := []string{"http", "HTTP", "https", "HTTPS", "socks5"}
	for i := 0; i < 200; i++ {
		scheme := schemes[rng.IntN(len(schemes))]
		host := fmt.Sprintf("Proxy%d.Example.COM", i)
		port := rng.IntN(65535) + 1
		user := fmt.Sprintf("user_%d", i)
		pass := fmt.Sprintf("pass_%d", i*7)

		raw := fmt.Sprintf("%s://%s:%s@%s:%d", scheme, user, pass, host, port)
		parsed, err := parseProxyURL(raw)
		if err != nil {
			t.Fatalf("parseProxyURL(%q) failed: %v", raw, err)
		}
		wantScheme := strings.ToLower(scheme)
		if wantScheme == "https" {
			wantScheme = "http"
		}
		if parsed.scheme != wantScheme || parsed.host != strings.ToLower(host) || parsed.port != port {
			t.Fatalf("normalized mismatch: %+v vs (%s, %s, %d)", parsed, wantScheme, strings.ToLower(host), port)
		}
		if parsed.username == nil || *parsed.username != user || parsed.password == nil || *parsed.password != pass {
			t.Fatalf("userinfo mismatch: %+v", parsed)
		}

		// projectProxy must mask userinfo when username is present.
		view := projectProxy(&proxyRow{
			ID:       int64(i + 1),
			Scheme:   parsed.scheme,
			Host:     parsed.host,
			Port:     parsed.port,
			Username: sql.NullString{String: user, Valid: true},
			Password: sql.NullString{String: pass, Valid: true},
		})
		if !view.HasAuth || strings.Contains(view.URL, user) || strings.Contains(view.URL, pass) {
			t.Fatalf("projectProxy leaked credentials: %+v", view)
		}
	}

	// Out-of-range ports and missing hosts/ports must always fail.
	for _, bad := range []string{"http://example.com", "http://:8080", "http://example.com:65536", "http://example.com:-1", "://bad"} {
		if _, err := parseProxyURL(bad); err == nil {
			t.Fatalf("parseProxyURL must reject %q", bad)
		}
	}
}

func TestPropertyScoresBoundsAndDeadProbeDedupAndBatchFallback(t *testing.T) {
	rng := rand.New(rand.NewPCG(11111, 2))
	for i := 0; i < 200; i++ {
		lat := sql.NullInt64{Int64: rng.Int64N(30000), Valid: rng.IntN(3) != 0}
		sp := speedScore(lat)
		if sp < speedFloor || sp > 1.0 {
			t.Fatalf("speedScore(%+v) = %v out of [%v, 1.0]", lat, sp, speedFloor)
		}
		fails := rng.IntN(10)
		hs := healthScore(fails, "ok")
		if hs < 0 || hs > 1.0 {
			t.Fatalf("healthScore(%d) = %v out of [0, 1.0]", fails, hs)
		}
		if fails >= maxFails && hs != 0 {
			t.Fatalf("healthScore(%d >= %d) must be 0, got %v", fails, maxFails, hs)
		}
	}

	// deadProbeBundles must deduplicate overlapping target+dependency nodes by NodeID and reject incomplete configs.
	shared := RecoveredNode{
		NodeID:         "node-shared",
		RuntimeName:    "rt-shared",
		OriginalName:   "orig-shared",
		SubscriptionID: sql.NullInt64{Int64: 1, Valid: true},
		Config:         map[string]any{"name": "orig-shared", "type": "socks5", "server": "1.1.1.1", "port": 1080},
	}
	incomplete := RecoveredNode{
		NodeID:         "node-bad",
		RuntimeName:    "rt-bad",
		OriginalName:   "orig-bad",
		SubscriptionID: sql.NullInt64{Int64: 1, Valid: true},
		Config:         map[string]any{"name": "orig-bad", "type": "socks5"}, // missing server
	}
	ready, bundle, rejected := deadProbeBundles([]RecoveredNode{shared, incomplete}, []RecoveredNode{shared}, nil, nil)
	if len(ready) != 1 || ready[0].NodeID != "node-shared" {
		t.Fatalf("expected 1 ready node, got %+v", ready)
	}
	if len(bundle.proxies) != 1 {
		t.Fatalf("expected deduplicated 1 proxy in bundle, got %d", len(bundle.proxies))
	}
	if len(rejected) != 1 || rejected[0].NodeID != "node-bad" || rejected[0].Cause != CauseDependency {
		t.Fatalf("expected 1 rejected CauseDependency node, got %+v", rejected)
	}

	// loadRecoverableNodes with batch <= 0 must fall back to DeadProbeBatchSize (24) rather than returning 0 rows.
	dbPath := filepath.Join(t.TempDir(), "proxypool.db")
	db, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := EnsureSchema(ctx, conn); err != nil {
		t.Fatal(err)
	}
	if err := EnsureHealthSchema(ctx, conn); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < DeadProbeBatchSize+5; i++ {
		if _, err := conn.ExecContext(ctx,
			`INSERT INTO proxy_nodes(node_id, subscription_id, proxy_type, original_name, runtime_name, normalized_config, state, consecutive_failures) VALUES(?, NULL, 'ss', ?, ?, '{}', ?, 0)`,
			fmt.Sprintf("n%02d", i), fmt.Sprintf("orig%02d", i), fmt.Sprintf("rt%02d", i), NodeDead,
		); err != nil {
			t.Fatal(err)
		}
	}
	for _, zeroOrNeg := range []int{0, -1, -100} {
		nodes, err := loadRecoverableNodes(ctx, conn, zeroOrNeg)
		if err != nil {
			t.Fatalf("loadRecoverableNodes(%d) failed: %v", zeroOrNeg, err)
		}
		if len(nodes) != DeadProbeBatchSize {
			t.Fatalf("loadRecoverableNodes(%d) returned %d nodes, want DeadProbeBatchSize=%d", zeroOrNeg, len(nodes), DeadProbeBatchSize)
		}
	}
}
