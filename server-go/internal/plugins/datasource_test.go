package plugins

import (
	"archive/zip"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"holdexar/server-go/internal/store"
)

func datasourceTestManager(t *testing.T) (*Manager, *sql.DB, string) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "test.db")
	db, e := sql.Open("sqlite", path)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { db.Close() })
	if _, e = db.Exec(`CREATE TABLE app_settings(key TEXT PRIMARY KEY,value_json TEXT,updated_at TEXT)`); e != nil {
		t.Fatal(e)
	}
	return New(db, store.NewWriteGate(db, path), dir, Options{}), db, dir
}

func datasourcePackage(t *testing.T, id string, appid int64, points string) []byte {
	t.Helper()
	manifest := map[string]any{
		"id": id, "name": "Community price history", "version": "1.0.0", "author": "Example author",
		"apiVersion": 1, "kind": "datasource.community_history",
		"configSchema": map[string]any{"type": "object", "properties": map[string]any{}, "additionalProperties": false},
	}
	manifestBytes, e := json.Marshal(manifest)
	if e != nil {
		t.Fatal(e)
	}
	data := `{"appid":` + intToStr(appid) + `,"region":"cn","observations":[` + points + `]}`
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for _, member := range []struct {
		name    string
		payload []byte
	}{{"manifest.json", manifestBytes}, {"observations.json", []byte(data)}} {
		f, e := w.Create(member.name)
		if e != nil {
			t.Fatal(e)
		}
		if _, e = f.Write(member.payload); e != nil {
			t.Fatal(e)
		}
	}
	if e = w.Close(); e != nil {
		t.Fatal(e)
	}
	return buf.Bytes()
}

func intToStr(v int64) string {
	if v == 0 {
		return "0"
	}
	neg := v < 0
	if neg {
		v = -v
	}
	var digits []byte
	for v > 0 {
		digits = append([]byte{byte('0' + v%10)}, digits...)
		v /= 10
	}
	if neg {
		return "-" + string(digits)
	}
	return string(digits)
}

func datasourceWithEndpoint(t *testing.T) []byte {
	t.Helper()
	manifest := map[string]any{
		"id": "bad.history", "name": "Bad", "version": "1.0.0", "author": "x",
		"apiVersion": 1, "kind": "datasource.community_history",
		"domains": []string{"example.com"}, "endpoint": "https://example.com/notify",
		"configSchema": map[string]any{"type": "object", "properties": map[string]any{}, "additionalProperties": false},
	}
	manifestBytes, e := json.Marshal(manifest)
	if e != nil {
		t.Fatal(e)
	}
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for _, member := range []struct {
		name    string
		payload []byte
	}{{"manifest.json", manifestBytes}, {"observations.json", []byte(`{"appid":1,"region":"cn","observations":[{"date":"2026-06-01","priceMinor":100}]}`)}} {
		f, e := w.Create(member.name)
		if e != nil {
			t.Fatal(e)
		}
		if _, e = f.Write(member.payload); e != nil {
			t.Fatal(e)
		}
	}
	if e = w.Close(); e != nil {
		t.Fatal(e)
	}
	return buf.Bytes()
}

func TestDataSourceInstallRejectsBadPackages(t *testing.T) {
	ctx := context.Background()
	m, _, _ := datasourceTestManager(t)
	if _, e := m.InstallLocal(ctx, datasourceWithEndpoint(t)); e == nil || !strings.Contains(e.Error(), "网络投递面") {
		t.Fatalf("endpoint datasource err=%v", e)
	}
	if _, e := m.InstallLocal(ctx, datasourcePackage(t, "bad.history", 1,
		`{"date":"2026-06-01","priceMinor":100},{"date":"2026-06-01","priceMinor":200}`)); e == nil || !strings.Contains(e.Error(), "重复") {
		t.Fatalf("duplicate date err=%v", e)
	}
	if _, e := m.InstallLocal(ctx, datasourcePackage(t, "bad.history", 1,
		`{"date":"2030-01-01","priceMinor":100}`)); e == nil || !strings.Contains(e.Error(), "晚于当前时间") {
		t.Fatalf("future date err=%v", e)
	}
	if _, e := m.InstallLocal(ctx, datasourcePackage(t, "bad.history", 1,
		`{"date":"2026-06-01","priceMinor":0}`)); e == nil || !strings.Contains(e.Error(), "正数") {
		t.Fatalf("zero price err=%v", e)
	}
	if _, e := m.InstallLocal(ctx, notificationPackageOnly(t)); e != nil {
		t.Fatalf("notification package must still install: %v", e)
	}
	entries, e := m.List(ctx)
	if e != nil || len(entries) != 1 {
		t.Fatalf("after rejects entries=%d err=%v", len(entries), e)
	}
}

func notificationPackageOnly(t *testing.T) []byte {
	t.Helper()
	return pack(t, fixture("example.webhook"))
}

func TestDataSourceLifecycleCoexistsWithNotification(t *testing.T) {
	ctx := context.Background()
	m, _, dir := datasourceTestManager(t)

	if _, e := m.InstallLocal(ctx, datasourcePackage(t, "example.history", 10,
		`{"date":"2026-06-01","priceMinor":8800,"cnyFen":880}`)); e != nil {
		t.Fatal(e)
	}
	on := true
	if _, e := m.Update(ctx, "example.history", &on, nil); e != nil {
		t.Fatal(e)
	}
	entry, data, e := m.ActiveDataSource(ctx)
	if e != nil || entry == nil || data == nil || data.AppID != 10 || len(data.Observations) != 1 {
		t.Fatalf("active=%+v data=%+v err=%v", entry, data, e)
	}
	if _, e = os.Stat(filepath.Join(dir, "plugins")); !os.IsNotExist(e) {
		t.Fatalf("unexpected plugin data directory: %v", e)
	}
	if recipient, e := m.Recipient(ctx); e != nil || recipient != "" {
		t.Fatalf("recipient=%q err=%v", recipient, e)
	}
	if _, e = m.InstallLocal(ctx, notificationPackageOnly(t)); e != nil {
		t.Fatal(e)
	}
	if _, e = m.Update(ctx, "example.webhook", &on, map[string]any{"token": "tok"}); e != nil {
		t.Fatal(e)
	}
	if recipient, e := m.Recipient(ctx); e != nil || !strings.HasPrefix(recipient, "plugin:example.webhook:") {
		t.Fatalf("recipient=%q err=%v", recipient, e)
	}
	if _, e = m.InstallLocal(ctx, datasourcePackage(t, "second.history", 12,
		`{"date":"2026-06-01","priceMinor":100}`)); e != nil {
		t.Fatal(e)
	}
	if _, e = m.Update(ctx, "second.history", &on, nil); e != nil {
		t.Fatal(e)
	}
	entry, data, e = m.ActiveDataSource(ctx)
	if e != nil || entry == nil || entry.Manifest.ID != "second.history" || data.AppID != 12 {
		t.Fatalf("after switch=%+v data=%+v err=%v", entry, data, e)
	}
	if e = m.Remove(ctx, "second.history"); e != nil {
		t.Fatal(e)
	}
	if entry, data, e = m.ActiveDataSource(ctx); e != nil || entry != nil {
		t.Fatalf("after remove=%+v err=%v", entry, e)
	}
	if _, e = os.Stat(filepath.Join(dir, "plugins")); !os.IsNotExist(e) {
		t.Fatalf("uninstall created an independent data directory: %v", e)
	}
	if recipient, e := m.Recipient(ctx); e != nil || !strings.HasPrefix(recipient, "plugin:example.webhook:") {
		t.Fatalf("recipient after remove=%q err=%v", recipient, e)
	}
}

func TestMultiSeriesDataSourceAndSemVerAndLANOptIn(t *testing.T) {
	raw := []byte(`{"items":[
		{"appid":10,"region":"cn","observations":[{"date":"2026-06-01","priceMinor":8800}]},
		{"appid":20,"region":"us","observations":[{"date":"2026-06-02","priceMinor":1999}]}
	]}`)
	parsed, err := ValidateDataSourceData(raw)
	if err != nil {
		t.Fatalf("多游戏观测集应通过校验: %v", err)
	}
	if reg, pts := parsed.ObservationsFor(20, "US"); reg != "us" || len(pts) != 1 || *pts[0].PriceMinor != 1999 {
		t.Fatalf("ObservationsFor(20, US) 不符: reg=%s pts=%+v", reg, pts)
	}

	m, _, _ := datasourceTestManager(t)
	ctx := context.Background()
	v2 := fixture("example.webhook")
	v2.Version = "2.0.0"
	if _, err := m.InstallLocal(ctx, pack(t, v2)); err != nil {
		t.Fatal(err)
	}
	v1 := fixture("example.webhook")
	v1.Version = "1.0.0"
	if _, err := m.InstallLocal(ctx, pack(t, v1)); err == nil || !strings.Contains(err.Error(), "lower than installed version") {
		t.Fatalf("降级安装应被拒绝: %v", err)
	}

	tooNew := fixture("future.webhook")
	tooNew.MinCoreVersion = "99.0.0"
	if _, err := m.InstallLocal(ctx, pack(t, tooNew)); err == nil || !strings.Contains(err.Error(), "newer Holdexar Core version") {
		t.Fatalf("高于当前核心版本的 minCoreVersion 应被拒绝: %v", err)
	}

	t.Setenv("HOLDEXAR_PLUGIN_ALLOW_LAN", "1")
	if err := ValidateHTTPS("https://192.168.1.50/notify", []string{"192.168.1.50"}); err != nil {
		t.Fatalf("开启 HOLDEXAR_PLUGIN_ALLOW_LAN 后局域网私网地址应被允许: %v", err)
	}
	if err := ValidateHTTPS("https://127.0.0.1/notify", nil); err == nil {
		t.Fatal("开启 HOLDEXAR_PLUGIN_ALLOW_LAN 后回环地址仍应被拒绝")
	}
}

func TestRemoveDataSourcePropagatesCleanupError(t *testing.T) {
	m, db, _ := datasourceTestManager(t)
	ctx := context.Background()
	if _, e := db.Exec(`CREATE TABLE history_backfill_state(appid INTEGER PRIMARY KEY); INSERT INTO history_backfill_state VALUES(10); CREATE TRIGGER fail_backfill_clear BEFORE DELETE ON history_backfill_state BEGIN SELECT RAISE(ABORT,'cleanup failure'); END`); e != nil {
		t.Fatal(e)
	}
	if _, e := m.InstallLocal(ctx, datasourcePackage(t, "bad.cleanup", 10, `{"date":"2026-06-01","priceMinor":100}`)); e != nil {
		t.Fatal(e)
	}
	if e := m.Remove(ctx, "bad.cleanup"); e == nil || !strings.Contains(e.Error(), "cleanup failure") {
		t.Fatalf("卸载清理失败应上浮报错：%v", e)
	}
}

func TestRemoveDataSourceScopesBackfillCleanupAndRefreshesCache(t *testing.T) {
	m, db, _ := datasourceTestManager(t)
	ctx := context.Background()
	if _, e := db.Exec(`CREATE TABLE history_backfill_state(
		appid BIGINT NOT NULL,
		region_code VARCHAR(10) NOT NULL,
		points_stored INTEGER NOT NULL DEFAULT 0,
		PRIMARY KEY (appid, region_code)
	)`); e != nil {
		t.Fatal(e)
	}
	if _, e := db.Exec(`INSERT INTO history_backfill_state(appid, region_code, points_stored) VALUES
		(10, 'CN', 5),
		(10, 'US', 7),
		(20, 'CN', 9)`); e != nil {
		t.Fatal(e)
	}
	if _, e := m.InstallLocal(ctx, datasourcePackage(t, "scoped.history", 10, `{"date":"2026-06-01","priceMinor":100}`)); e != nil {
		t.Fatal(e)
	}
	on := true
	if _, e := m.Update(ctx, "scoped.history", &on, nil); e != nil {
		t.Fatal(e)
	}
	if entry, _, e := m.ActiveDataSource(ctx); e != nil || entry == nil || entry.Manifest.ID != "scoped.history" {
		t.Fatalf("expected cached active datasource, got %+v err=%v", entry, e)
	}
	if e := m.Remove(ctx, "scoped.history"); e != nil {
		t.Fatal(e)
	}
	if entry, _, e := m.ActiveDataSource(ctx); e != nil || entry != nil {
		t.Fatalf("expected nil active datasource after remove, got %+v err=%v", entry, e)
	}
	var count int
	if e := db.QueryRow(`SELECT COUNT(*) FROM history_backfill_state`).Scan(&count); e != nil || count != 2 {
		t.Fatalf("expected only (10, CN) removed and 2 rows preserved, got count=%d err=%v", count, e)
	}
	var usCN int
	if e := db.QueryRow(`SELECT COUNT(*) FROM history_backfill_state WHERE (appid=10 AND region_code='US') OR (appid=20 AND region_code='CN')`).Scan(&usCN); e != nil || usCN != 2 {
		t.Fatalf("unrelated backfill rows were deleted: %d %v", usCN, e)
	}
}
