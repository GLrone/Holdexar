package main

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"holdexar/server-go/internal/access"
	"holdexar/server-go/internal/secretbox"
	"holdexar/server-go/internal/settings"
	"holdexar/server-go/internal/store"
)

func lanTestDB(t *testing.T, fresh bool) (*sql.DB, *store.WriteGate, string, context.CancelFunc) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	dataDir := t.TempDir()
	db, err := store.Open(filepath.Join(dataDir, "holdexar.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if fresh {
		if err := store.InitializeFreshDatabase(ctx, db); err != nil {
			t.Fatal(err)
		}
	}
	return db, store.NewWriteGate(db, filepath.Join(dataDir, "gate.lock")), dataDir, cancel
}

func randTestSuffix(t *testing.T, n int) string {
	t.Helper()
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(b)
}

func TestResolveLANPasswordVerifierMigratesLegacy(t *testing.T) {
	db, gate, dataDir, cancel := lanTestDB(t, true)
	defer cancel()
	ctx := context.Background()

	legacy := "legacy-" + randTestSuffix(t, 6)
	sealed, err := secretbox.EncryptSecretIn(dataDir, legacy, secretbox.SecretPurpose(settings.KeyLANPassword))
	if err != nil {
		t.Fatal(err)
	}
	if err := gate.WithWrite(ctx, store.PriorityInteractive, func(conn *sql.Conn) error {
		return settings.WriteValue(ctx, conn, settings.KeyLANPassword, sealed)
	}); err != nil {
		t.Fatal(err)
	}

	verifier, err := resolveLANPasswordVerifier(ctx, db, gate, dataDir)
	if err != nil {
		t.Fatalf("验证器解析失败：%v", err)
	}
	if !strings.HasPrefix(verifier, "$scrypt$") || !access.VerifyPassword(legacy, verifier) {
		t.Fatalf("迁移后验证器应校验旧口令通过：%q", verifier)
	}
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM app_settings WHERE key = ?`, settings.KeyLANPassword).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("旧密文键应清账，实际 %d 行", n)
	}
	again, err := resolveLANPasswordVerifier(ctx, db, gate, dataDir)
	if err != nil || again != verifier {
		t.Fatalf("迁移后应幂等直读验证器 KV：%q vs %q, %v", again, verifier, err)
	}
}

func TestResolveLANPasswordVerifierUserSettingWinsOverEnv(t *testing.T) {
	db, gate, dataDir, cancel := lanTestDB(t, true)
	defer cancel()
	ctx := context.Background()
	stored := "stored-" + randTestSuffix(t, 6)
	if err := gate.WithWrite(ctx, store.PriorityInteractive, func(conn *sql.Conn) error {
		return settings.WriteValue(ctx, conn, settings.KeyLANPasswordHash, access.HashPassword(stored))
	}); err != nil {
		t.Fatal(err)
	}
	envPw := "env-" + randTestSuffix(t, 6)
	t.Setenv(access.EnvAccessPassword, envPw)
	verifier, err := resolveLANPasswordVerifier(ctx, db, gate, dataDir)
	if err != nil || !access.VerifyPassword(stored, verifier) {
		t.Fatalf("用户设置口令应优先：%q, %v", verifier, err)
	}
	if access.VerifyPassword(envPw, verifier) {
		t.Fatalf("环境口令不应被接受：%q", verifier)
	}
}

func TestResolveLANPasswordVerifierEnvFallback(t *testing.T) {
	db, gate, dataDir, cancel := lanTestDB(t, true)
	defer cancel()
	ctx := context.Background()
	envPw := "env-" + randTestSuffix(t, 6)
	t.Setenv(access.EnvAccessPassword, envPw)
	verifier, err := resolveLANPasswordVerifier(ctx, db, gate, dataDir)
	if err != nil || !access.VerifyPassword(envPw, verifier) {
		t.Fatalf("环境口令应生效：%q, %v", verifier, err)
	}
}

func TestResolveLANPasswordVerifierEmptyWhenUnset(t *testing.T) {
	db, gate, dataDir, cancel := lanTestDB(t, true)
	defer cancel()
	verifier, err := resolveLANPasswordVerifier(context.Background(), db, gate, dataDir)
	if err != nil || verifier != "" {
		t.Fatalf("未设密码应返回空串：%q, %v", verifier, err)
	}
}

func TestInitLANAccessEnables(t *testing.T) {
	db, gate, dataDir, cancel := lanTestDB(t, true)
	defer cancel()
	ctx := context.Background()
	t.Cleanup(func() {
		access.SetLANEnabled(false)
		access.SetExtraHosts(nil)
	})
	if _, err := db.Exec(
		`INSERT INTO app_settings(key,value_json) VALUES('access.lan_enabled','true')`); err != nil {
		t.Fatal(err)
	}
	initLANAccess(ctx, db, gate, dataDir, func(string, ...any) {}, func(string, ...any) {})
	if access.LANEnabled() {
		t.Fatal("旧开启设置没有密码时必须关闭")
	}
	if enabled, err := settings.ReadBool(ctx, db, settings.KeyLANEnabled, true); err != nil || enabled {
		t.Fatal("旧开启设置未纠正")
	}
	t.Setenv(access.EnvAccessPassword, "test-only-password")
	if _, err := db.Exec("UPDATE app_settings SET value_json='true' WHERE key='access.lan_enabled'"); err != nil {
		t.Fatal(err)
	}
	initLANAccess(ctx, db, gate, dataDir, func(string, ...any) {}, func(string, ...any) {})
	if !access.LANEnabled() {
		t.Fatal("有密码且主动开启时应保留开启状态")
	}
	if !access.HostAllowed("127.0.0.1:28765") {
		t.Fatal("回环放行不得受影响")
	}
}

func TestInitLANAccessFailClosed(t *testing.T) {
	db, gate, dataDir, cancel := lanTestDB(t, false)
	defer cancel()
	ctx := context.Background()
	access.SetLANEnabled(true)
	access.SetExtraHosts([]string{"192.168.1.5"})
	initLANAccess(ctx, db, gate, dataDir, func(string, ...any) {}, func(string, ...any) {})
	if access.LANEnabled() {
		t.Fatal("初始化失败应按关闭处理")
	}
	if access.HostAllowed("192.168.1.5") {
		t.Fatal("失败后白名单应回落回环-only")
	}
	if !access.HostAllowed("127.0.0.1") {
		t.Fatal("回环放行不得受影响")
	}
}

func TestResolveLANPasswordVerifierCachesEnvPHC(t *testing.T) {
	db, gate, dataDir, cancel := lanTestDB(t, true)
	defer cancel()
	ctx := context.Background()

	pw1 := "env-cache-" + randTestSuffix(t, 6)
	t.Setenv(access.EnvAccessPassword, pw1)
	v1, err := resolveLANPasswordVerifier(ctx, db, gate, dataDir)
	if err != nil {
		t.Fatal(err)
	}
	v2, err := resolveLANPasswordVerifier(ctx, db, gate, dataDir)
	if err != nil {
		t.Fatal(err)
	}
	if v1 != v2 || !access.VerifyPassword(pw1, v1) {
		t.Fatalf("同一环境口令应复用内存 PHC 缓存：%q vs %q", v1, v2)
	}

	pw2 := "env-cache-next-" + randTestSuffix(t, 6)
	t.Setenv(access.EnvAccessPassword, pw2)
	v3, err := resolveLANPasswordVerifier(ctx, db, gate, dataDir)
	if err != nil {
		t.Fatal(err)
	}
	if v3 == v1 || !access.VerifyPassword(pw2, v3) {
		t.Fatalf("环境口令变更后应重新派生 PHC：%q vs %q", v3, v1)
	}
}
