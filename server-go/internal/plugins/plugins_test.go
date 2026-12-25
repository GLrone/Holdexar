package plugins

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"

	"holdexar/server-go/internal/settings"
	"holdexar/server-go/internal/store"
	_ "modernc.org/sqlite"
)

func testManager(t *testing.T) (*Manager, *sql.DB) {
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
	return New(db, store.NewWriteGate(db, path), dir, Options{}), db
}
func fixture(id string) Manifest {
	return Manifest{ID: id, Name: "Webhook", Version: "1.0.0", APIVersion: 1, Kind: "notification.webhook", Domains: []string{"example.com"}, Endpoint: "https://example.com/notify", Headers: map[string]string{"Authorization": "Bearer {{config.token}}"}, Body: map[string]any{"subject": "{{subject}}", "text": "{{body}}"}, ConfigSchema: Schema{Type: "object", Properties: map[string]Field{"token": {Type: "string", Format: "password"}}, Required: []string{"token"}}}
}
func archive(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for name, data := range files {
		w, e := z.Create(name)
		if e != nil {
			t.Fatal(e)
		}
		w.Write(data)
	}
	if e := z.Close(); e != nil {
		t.Fatal(e)
	}
	return b.Bytes()
}
func pack(t *testing.T, m Manifest) []byte {
	b, e := json.Marshal(m)
	if e != nil {
		t.Fatal(e)
	}
	return archive(t, map[string][]byte{"manifest.json": b})
}

func TestLocalInstallConfigAndRemovalRetainBusinessData(t *testing.T) {
	m, db := testManager(t)
	ctx := context.Background()
	if _, e := db.Exec(`CREATE TABLE business_history(value TEXT); INSERT INTO business_history VALUES('keep')`); e != nil {
		t.Fatal(e)
	}
	if _, e := m.InstallLocal(ctx, pack(t, fixture("example.webhook"))); e != nil {
		t.Fatal(e)
	}
	yes := true
	if _, e := m.Update(ctx, "example.webhook", &yes, nil); e == nil {
		t.Fatal("enabled without required credentials")
	}
	if _, e := m.Update(ctx, "example.webhook", &yes, map[string]any{"token": "test-secret"}); e != nil {
		t.Fatal(e)
	}
	active, e := m.Active(ctx)
	if e != nil || active == nil || active.Config["token"] != "test-secret" {
		t.Fatalf("active=%v err=%v", active, e)
	}
	recipient, e := Recipient(ctx, db)
	if e != nil || !strings.HasPrefix(recipient, "plugin:example.webhook:") {
		t.Fatalf("recipient=%q err=%v", recipient, e)
	}
	var raw string
	db.QueryRow(`SELECT value_json FROM app_settings WHERE key='plugins.registry'`).Scan(&raw)
	if strings.Contains(raw, "test-secret") {
		t.Fatal("plaintext credential persisted")
	}
	listed, e := m.List(ctx)
	if e != nil {
		t.Fatal(e)
	}
	b, _ := json.Marshal(listed)
	if bytes.Contains(b, []byte("test-secret")) {
		t.Fatal("credential exposed")
	}
	second := New(db, m.gate, m.dataDir, Options{})
	got, e := second.Active(ctx)
	if e != nil || got.Config["token"] != "test-secret" {
		t.Fatal("restart lost configuration", e)
	}
	if _, e := m.Update(ctx, "example.webhook", nil, map[string]any{"token": "changed"}); e != nil {
		t.Fatal(e)
	}
	next, _ := Recipient(ctx, db)
	if recipient == next {
		t.Fatal("recipient identity ignored config change")
	}
	if e := m.Remove(ctx, "example.webhook"); e != nil {
		t.Fatal(e)
	}
	var count int
	db.QueryRow(`SELECT count(*) FROM business_history`).Scan(&count)
	if count != 1 {
		t.Fatal("uninstall removed history")
	}
}

func TestPackageRejectsUnsafeOrExecutableMembers(t *testing.T) {
	m, _ := testManager(t)
	b, _ := json.Marshal(fixture("example.webhook"))
	for _, name := range []string{"../manifest.json", "/manifest.json", "a/manifest.json", "main.py", "C:\\manifest.json"} {
		files := map[string][]byte{"manifest.json": b, name: b}
		if _, e := m.InstallLocal(context.Background(), archive(t, files)); e == nil {
			t.Fatalf("accepted member %q", name)
		}
	}
	var out bytes.Buffer
	z := zip.NewWriter(&out)
	for i := 0; i < 2; i++ {
		w, _ := z.Create("manifest.json")
		w.Write(b)
	}
	z.Close()
	if _, e := m.InstallLocal(context.Background(), out.Bytes()); e == nil {
		t.Fatal("duplicate member accepted")
	}
}

func TestManifestAndTemplatesRejectUnknownOrUnsafeInputs(t *testing.T) {
	for _, edit := range []func(*Manifest){func(m *Manifest) { m.Endpoint = "http://example.com/a" }, func(m *Manifest) { m.Endpoint = "https://127.0.0.1/a" }, func(m *Manifest) { m.Headers["Cookie"] = "secret" }, func(m *Manifest) { m.Body = "{{config.missing}}" }, func(m *Manifest) { m.Kind = "python" }} {
		v := fixture("example.webhook")
		edit(&v)
		if e := v.Validate(); e == nil {
			t.Fatal("unsafe manifest accepted")
		}
	}
	v := fixture("example.webhook")
	if e := v.Validate(); e != nil {
		t.Fatal(e)
	}
	if e := ValidateConfig(v.ConfigSchema, map[string]any{"token": "ok", "unknown": true}, true); e == nil {
		t.Fatal("unknown config accepted")
	}
	subject := "quote\"\nline"
	b, headers, e := Render(v, map[string]any{"token": "abc"}, subject, "test")
	if e != nil {
		t.Fatal(e)
	}
	var parsed map[string]any
	if json.Unmarshal(b, &parsed) != nil || parsed["subject"] != subject || headers["Authorization"] != "Bearer abc" {
		t.Fatal("template corrupted JSON")
	}
}

func TestSafeClientBlocksLocalNetworkAndRedirects(t *testing.T) {
	for _, u := range []string{"https://127.0.0.1/a", "https://[::1]/", "https://169.254.169.254/", "https://100.64.0.1/", "https://localhost/", "http://example.com/", "https://user:pass@example.com/"} {
		if e := ValidateHTTPS(u, nil); e == nil {
			t.Fatalf("accepted %s", u)
		}
	}
	client := NewSafeClient()
	if e := client.CheckRedirect(&http.Request{}, nil); e == nil {
		t.Fatal("redirect accepted")
	}
	req, _ := http.NewRequest("GET", "https://127.0.0.1/", nil)
	if _, e := client.Do(req); e == nil {
		t.Fatal("client dialed loopback")
	}
}

func TestSafeTransportRejectsNonHTTPSBeforeDial(t *testing.T) {
	base := roundTripFunc(func(*http.Request) (*http.Response, error) {
		t.Fatal("unsafe URL reached the transport")
		return nil, nil
	})
	transport := safeTransport{base: base}
	for _, target := range []string{"http://example.com/", "https://user:password@example.com/", "https://127.0.0.1/"} {
		r, _ := http.NewRequest("GET", target, nil)
		if _, e := transport.RoundTrip(r); e == nil {
			t.Fatal("unsafe URL accepted")
		}
	}
}

func TestHTTPRejectsUnknownFieldsAndMasksSecrets(t *testing.T) {
	m, _ := testManager(t)
	mux := http.NewServeMux()
	m.Register(mux)
	r := httptest.NewRecorder()
	mux.ServeHTTP(r, httptest.NewRequest("POST", "/api/v1/plugins/install", strings.NewReader(`{"id":"a","unknown":true}`)))
	if r.Code < 400 {
		t.Fatal("unknown install field accepted")
	}
	r = httptest.NewRecorder()
	mux.ServeHTTP(r, httptest.NewRequest("POST", "/api/v1/plugins/install-local", bytes.NewReader(pack(t, fixture("example.webhook")))))
	if r.Code != 200 {
		t.Fatal(r.Code, r.Body.String())
	}
	r = httptest.NewRecorder()
	mux.ServeHTTP(r, httptest.NewRequest("PUT", "/api/v1/plugins/example.webhook", strings.NewReader(`{"enabled":true,"config":{"token":"never-echo"}}`)))
	if r.Code != 200 || strings.Contains(r.Body.String(), "never-echo") {
		t.Fatal(r.Code, r.Body.String())
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestCatalogInstallVerifiesHashAndFailureKeepsActiveVersion(t *testing.T) {
	m, db := testManager(t)
	ctx := context.Background()
	manifest := fixture("example.webhook")
	raw := pack(t, manifest)
	sum := sha256.Sum256(raw)
	listing := Listing{Manifest: manifest, SHA256: hex.EncodeToString(sum[:]), URL: "https://example.com/plugin.hlx"}
	catalog, _ := json.Marshal(map[string]any{"apiVersion": 1, "plugins": []Listing{listing}})
	offline := false
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if offline {
			w.WriteHeader(503)
			return
		}
		if r.URL.Path == "/index.json" {
			w.Write(catalog)
		} else {
			w.Write(raw)
		}
	}))
	defer server.Close()
	m.client = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		copy := r.Clone(r.Context())
		target, _ := http.NewRequest("GET", server.URL+r.URL.Path, nil)
		copy.URL = target.URL
		return server.Client().Transport.RoundTrip(copy)
	})}
	found, e := m.Discover(ctx, "https://example.com/index.json", "Webhook")
	if e != nil || found.Cached || len(found.Plugins) != 1 {
		t.Fatal(found, e)
	}
	selection := Selection{ID: manifest.ID, Version: manifest.Version, SHA256: listing.SHA256, URL: listing.URL}
	forged := selection
	forged.URL = "https://example.com/other"
	if _, e = m.Install(ctx, forged); e == nil {
		t.Fatal("forged selection accepted")
	}
	if _, e = m.Install(ctx, selection); e != nil {
		t.Fatal(e)
	}
	yes := true
	if _, e = m.Update(ctx, manifest.ID, &yes, map[string]any{"token": "original-secret"}); e != nil {
		t.Fatal(e)
	}
	original, _ := Recipient(ctx, db)
	raw = []byte("corrupt replacement")
	if _, e = m.Install(ctx, selection); e == nil {
		t.Fatal("bad package accepted")
	}
	after, _ := Recipient(ctx, db)
	active, e := m.Active(ctx)
	if e != nil || active == nil || active.Config["token"] != "original-secret" || original != after {
		t.Fatal("failed update changed active state", e)
	}
	offline = true
	cached, e := m.Discover(ctx, "https://example.com/index.json", "")
	if e != nil || !cached.Cached || cached.Error == "" || len(cached.Plugins) != 1 {
		t.Fatal(cached, e)
	}
	restarted := New(db, m.gate, m.dataDir, Options{})
	old, e := restarted.readCatalog(ctx)
	if e != nil || len(old.Plugins) != 1 || old.Error == "" || old.Source != "https://example.com/index.json" {
		t.Fatal("offline catalog lost", e)
	}
	manifest.Version = "2.0.0"
	delete(manifest.ConfigSchema.Properties, "token")
	manifest.ConfigSchema.Required = nil
	manifest.Headers = nil
	if _, e = m.InstallLocal(ctx, pack(t, manifest)); e == nil {
		t.Fatal("incompatible config upgrade accepted")
	}
}

func TestOneManagerSerializesConcurrentInstallsAndChannelSelection(t *testing.T) {
	m, _ := testManager(t)
	ctx := context.Background()
	var group sync.WaitGroup
	errs := make(chan error, 8)
	for i := 0; i < 8; i++ {
		manifest := fixture("example.channel" + string(rune('a'+i)))
		raw := pack(t, manifest)
		group.Add(1)
		go func() { defer group.Done(); _, e := m.InstallLocal(ctx, raw); errs <- e }()
	}
	group.Wait()
	close(errs)
	for e := range errs {
		if e != nil {
			t.Fatal(e)
		}
	}
	entries, e := m.List(ctx)
	if e != nil || len(entries) != 8 {
		t.Fatal("concurrent install lost state", len(entries), e)
	}
	yes := true
	for _, entry := range entries {
		if _, e = m.Update(ctx, entry.Manifest.ID, &yes, map[string]any{"token": "secret"}); e != nil {
			t.Fatal(e)
		}
	}
	entries, _ = m.List(ctx)
	count := 0
	for _, entry := range entries {
		if entry.Enabled {
			count++
		}
	}
	if count != 1 {
		t.Fatal("multiple active channels", count)
	}
}

func TestHTTPPluginMetadataAndDiscoverContract(t *testing.T) {
	m, _ := testManager(t)
	_, _ = m.SaveLocalSources(context.Background(), LocalSourcesConfig{GitHubTopicEnabled: false})
	m.InstallLocal(context.Background(), pack(t, fixture("example.webhook")))
	mux := http.NewServeMux()
	m.Register(mux)
	r := httptest.NewRecorder()
	mux.ServeHTTP(r, httptest.NewRequest("GET", "/api/v1/plugins", nil))
	var state struct {
		Installed []map[string]any `json:"installed"`
	}
	json.Unmarshal(r.Body.Bytes(), &state)
	entry := state.Installed[0]
	if entry["trust"] != "unsigned" || entry["compatible"] != true || entry["configured"] != false {
		t.Fatal("missing metadata", entry)
	}
	r = httptest.NewRecorder()
	mux.ServeHTTP(r, httptest.NewRequest("GET", "/api/v1/plugins/discover", nil))
	var discovered map[string]any
	json.Unmarshal(r.Body.Bytes(), &discovered)
	if _, ok := discovered["items"]; !ok {
		t.Fatal("discovery does not expose items")
	}
}

func TestGETDiscoverIsSideEffectFreeWhilePOSTRefreshesCatalog(t *testing.T) {
	m, db := testManager(t)
	_, _ = m.SaveLocalSources(context.Background(), LocalSourcesConfig{GitHubTopicEnabled: false})
	manifest := fixture("example.webhook")
	raw := pack(t, manifest)
	sum := sha256.Sum256(raw)
	listing := Listing{Manifest: manifest, SHA256: hex.EncodeToString(sum[:]), URL: "https://example.com/plugin.hlx"}
	catalogRaw, _ := json.Marshal(map[string]any{"apiVersion": 1, "plugins": []Listing{listing}})

	var netCalls int
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		netCalls++
		_, _ = w.Write(catalogRaw)
	}))
	defer server.Close()
	m.client = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		netCalls++
		cloned := r.Clone(r.Context())
		target, _ := http.NewRequest("GET", server.URL+r.URL.Path, nil)
		cloned.URL = target.URL
		return server.Client().Transport.RoundTrip(cloned)
	})}

	mux := http.NewServeMux()
	m.Register(mux)

	// GET with ?source=... must make ZERO network calls and ZERO DB writes.
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/plugins/discover?source=https://evil.example/index.json&q=Webhook", nil))
	if rec.Code != 200 {
		t.Fatalf("GET discover status=%d body=%s", rec.Code, rec.Body.String())
	}
	if netCalls != 0 {
		t.Fatalf("GET discover made %d outbound calls, want 0", netCalls)
	}
	var rowCount int
	if err := db.QueryRow(`SELECT COUNT(*) FROM app_settings WHERE key=?`, catalogKey).Scan(&rowCount); err != nil {
		t.Fatal(err)
	}
	if rowCount != 0 {
		t.Fatalf("GET discover wrote %d catalog rows, want 0", rowCount)
	}
	var getOut map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &getOut); err != nil {
		t.Fatal(err)
	}
	if getOut["cached"] != true || len(getOut["items"].([]any)) != 0 {
		t.Fatalf("unexpected GET discover payload: %v", getOut)
	}

	// POST /api/v1/plugins/discover refreshes and persists the catalog.
	postRec := httptest.NewRecorder()
	mux.ServeHTTP(postRec, httptest.NewRequest("POST", "/api/v1/plugins/discover", strings.NewReader(`{"source":"https://example.com/index.json","q":"Webhook"}`)))
	if postRec.Code != 200 {
		t.Fatalf("POST discover status=%d body=%s", postRec.Code, postRec.Body.String())
	}
	if netCalls == 0 {
		t.Fatal("POST discover did not fetch remote catalog")
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM app_settings WHERE key=?`, catalogKey).Scan(&rowCount); err != nil || rowCount != 1 {
		t.Fatalf("POST discover did not persist catalog: rowCount=%d err=%v", rowCount, err)
	}
	var postOut map[string]any
	if err := json.Unmarshal(postRec.Body.Bytes(), &postOut); err != nil {
		t.Fatal(err)
	}
	if postOut["cached"] != false || len(postOut["items"].([]any)) != 1 {
		t.Fatalf("unexpected POST discover payload: %v", postOut)
	}

	// Subsequent GET reads saved catalog with query filter and zero additional network calls.
	beforeCalls := netCalls
	rec2 := httptest.NewRecorder()
	mux.ServeHTTP(rec2, httptest.NewRequest("GET", "/api/v1/plugins/discover?source=https://evil.example/index.json&q=Webhook", nil))
	if rec2.Code != 200 || netCalls != beforeCalls {
		t.Fatalf("subsequent GET discover status=%d netCalls=%d (was %d)", rec2.Code, netCalls, beforeCalls)
	}
	var getOut2 map[string]any
	_ = json.Unmarshal(rec2.Body.Bytes(), &getOut2)
	if getOut2["cached"] != true || getOut2["source"] != "https://example.com/index.json" || len(getOut2["items"].([]any)) != 1 {
		t.Fatalf("subsequent GET discover payload mismatch: %v", getOut2)
	}
}

func TestUpgradeCannotDowngradeOrExposeExistingSecret(t *testing.T) {
	m, db := testManager(t)
	ctx := context.Background()
	manifest := fixture("example.webhook")
	if _, e := m.InstallLocal(ctx, pack(t, manifest)); e != nil {
		t.Fatal(e)
	}
	yes := true
	if _, e := m.Update(ctx, manifest.ID, &yes, map[string]any{"token": "keep-private"}); e != nil {
		t.Fatal(e)
	}
	var before string
	db.QueryRow(`SELECT value_json FROM app_settings WHERE key='plugins.registry'`).Scan(&before)
	manifest.Version = "2.0.0"
	field := manifest.ConfigSchema.Properties["token"]
	field.Format = ""
	manifest.ConfigSchema.Properties["token"] = field
	if _, e := m.InstallLocal(ctx, pack(t, manifest)); e == nil {
		t.Fatal("secret field privacy downgrade accepted")
	}
	var after string
	db.QueryRow(`SELECT value_json FROM app_settings WHERE key='plugins.registry'`).Scan(&after)
	if before != after || strings.Contains(after, "keep-private") {
		t.Fatal("failed privacy downgrade changed saved configuration")
	}
	active, e := m.Active(ctx)
	if e != nil || active.Manifest.Version != "1.0.0" || active.Config["token"] != "keep-private" {
		t.Fatal("failed upgrade lost active version", e)
	}
}

func TestCatalogHTTPPresentationIsInstallableWithoutChangingIndexContract(t *testing.T) {
	m, _ := testManager(t)
	_, _ = m.SaveLocalSources(context.Background(), LocalSourcesConfig{GitHubTopicEnabled: false})
	entry := Listing{Manifest: fixture("example.webhook"), SHA256: strings.Repeat("0", 64), URL: "https://example.com/plugin.hlx"}
	if e := settings.SetValues(context.Background(), m.gate, settings.Options{}, map[string]any{catalogKey: CatalogResult{APIVersion: 1, Plugins: []Listing{entry}}}); e != nil {
		t.Fatal(e)
	}
	mux := http.NewServeMux()
	m.Register(mux)
	for _, endpoint := range []string{"/api/v1/plugins", "/api/v1/plugins/discover"} {
		r := httptest.NewRecorder()
		mux.ServeHTTP(r, httptest.NewRequest("GET", endpoint, nil))
		var out map[string]any
		if e := json.Unmarshal(r.Body.Bytes(), &out); e != nil {
			t.Fatal(e)
		}
		key := "catalog"
		if strings.HasSuffix(endpoint, "discover") {
			key = "items"
		}
		card := out[key].([]any)[0].(map[string]any)
		if card["compatible"] != true || card["trust"] != "unsigned" || card["configured"] != false || card["enabled"] != false {
			t.Fatal("catalog cannot be installed in UI", card)
		}
	}
}

func TestUpgradeCannotExpandEndpointPermissions(t *testing.T) {
	for _, withSecret := range []bool{false, true} {
		for _, change := range []string{"endpoint", "domains"} {
			t.Run(fmt.Sprint(withSecret, "/", change), func(t *testing.T) {
				m, db := testManager(t)
				ctx := context.Background()
				manifest := fixture("example.webhook")
				if _, e := m.InstallLocal(ctx, pack(t, manifest)); e != nil {
					t.Fatal(e)
				}
				if withSecret {
					yes := true
					if _, e := m.Update(ctx, manifest.ID, &yes, map[string]any{"token": "do-not-forward"}); e != nil {
						t.Fatal(e)
					}
				}
				var before string
				db.QueryRow(`SELECT value_json FROM app_settings WHERE key='plugins.registry'`).Scan(&before)
				manifest.Version = "2.0.0"
				manifest.Domains = append(manifest.Domains, "other.example.com")
				if change == "endpoint" {
					manifest.Endpoint = "https://other.example.com/notify"
				}
				if _, e := m.InstallLocal(ctx, pack(t, manifest)); e == nil {
					t.Fatal("expanded endpoint permission accepted")
				}
				var after string
				db.QueryRow(`SELECT value_json FROM app_settings WHERE key='plugins.registry'`).Scan(&after)
				if before != after {
					t.Fatal("failed permission change altered installed state")
				}
			})
		}
	}
}

func TestBadCredentialDoesNotBlockListDisableOrUninstall(t *testing.T) {
	m, db := testManager(t)
	ctx := context.Background()
	for _, id := range []string{"example.broken", "example.healthy"} {
		if _, e := m.InstallLocal(ctx, pack(t, fixture(id))); e != nil {
			t.Fatal(e)
		}
	}
	yes := true
	if _, e := m.Update(ctx, "example.broken", &yes, map[string]any{"token": "do-not-expose"}); e != nil {
		t.Fatal(e)
	}
	entries, e := readRegistry(ctx, db)
	if e != nil {
		t.Fatal(e)
	}
	entries[0].Config["token"] = "enc1:broken:ciphertext"
	if e = settings.SetValues(ctx, m.gate, settings.Options{}, map[string]any{registryKey: entries}); e != nil {
		t.Fatal(e)
	}
	listed, e := m.List(ctx)
	if e != nil || len(listed) != 2 {
		t.Fatal("broken credential blocked list", e)
	}
	b, _ := json.Marshal(listed)
	var out []map[string]any
	json.Unmarshal(b, &out)
	if out[0]["configured"] != false || out[0]["error"] == nil || strings.Contains(string(b), "enc1:") || strings.Contains(string(b), "do-not-expose") {
		t.Fatal("bad credential not safely isolated", string(b))
	}
	mux := http.NewServeMux()
	m.Register(mux)
	r := httptest.NewRecorder()
	mux.ServeHTTP(r, httptest.NewRequest("GET", "/api/v1/plugins", nil))
	if r.Code != 200 {
		t.Fatal("management page unavailable", r.Body.String())
	}
	no := false
	if _, e = m.Update(ctx, "example.broken", &no, nil); e != nil {
		t.Fatal("bad credential blocked disabling", e)
	}
	if e = m.Remove(ctx, "example.broken"); e != nil {
		t.Fatal("bad credential blocked uninstall", e)
	}
	listed, e = m.List(ctx)
	if e != nil || len(listed) != 1 || listed[0].Manifest.ID != "example.healthy" {
		t.Fatal("healthy plugin lost", e)
	}
}

func TestBuiltinRouteDispatchesByIDAndRejectsUnknown(t *testing.T) {
	var flipped []string
	m := New(testManagerDB(t), nil, t.TempDir(), Options{
		BuiltinList: func(context.Context) (any, error) {
			return []map[string]any{
				{"id": "core.epic_free", "name": "Epic 免费游戏", "enabled": true, "running": true},
				{"id": "core.humble_choice", "name": "Humble Choice 每月合集", "enabled": true, "running": false},
			}, nil
		},
		BuiltinSet: func(_ context.Context, id string, enabled bool) error {
			if id == "core.unknown" {
				return errors.New("built-in feature is unknown")
			}
			flipped = append(flipped, id+"="+strconv.FormatBool(enabled))
			return nil
		},
	})
	m.gate = store.NewWriteGate(m.db, filepath.Join(t.TempDir(), "gate.db"))
	mux := http.NewServeMux()
	m.Register(mux)

	r := httptest.NewRecorder()
	mux.ServeHTTP(r, httptest.NewRequest("PUT", "/api/v1/plugins/builtin/core.humble_choice", strings.NewReader(`{"enabled":false}`)))
	if r.Code != 200 || len(flipped) != 1 || flipped[0] != "core.humble_choice=false" {
		t.Fatalf("humble flip=%d %v %s", r.Code, flipped, r.Body.String())
	}
	if !strings.Contains(r.Body.String(), "Humble Choice 每月合集") {
		t.Fatalf("builtin list lost name field: %s", r.Body.String())
	}
	r = httptest.NewRecorder()
	mux.ServeHTTP(r, httptest.NewRequest("PUT", "/api/v1/plugins/builtin/core.unknown", strings.NewReader(`{"enabled":false}`)))
	if r.Code != 400 {
		t.Fatalf("unknown builtin status=%d", r.Code)
	}
}

func testManagerDB(t *testing.T) *sql.DB {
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
	return db
}

func TestExamplePluginManifestsInstallable(t *testing.T) {
	m, _ := testManager(t)
	ctx := context.Background()

	webhookManifest, err := os.ReadFile(filepath.Join("..", "..", "..", "plugins", "examples", "webhook", "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.InstallLocal(ctx, archive(t, map[string][]byte{"manifest.json": webhookManifest})); err != nil {
		t.Fatalf("webhook example install failed: %v", err)
	}

	histManifest, err := os.ReadFile(filepath.Join("..", "..", "..", "plugins", "examples", "history-sample", "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	histObs, err := os.ReadFile(filepath.Join("..", "..", "..", "plugins", "examples", "history-sample", "observations.json"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.InstallLocal(ctx, archive(t, map[string][]byte{
		"manifest.json":     histManifest,
		"observations.json": histObs,
	})); err != nil {
		t.Fatalf("history-sample example install failed: %v", err)
	}
}

func writeTestFile(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestLocalPluginManifestDiscoveryAndPathTraversalRejection(t *testing.T) {
	m, _ := testManager(t)
	ctx := context.Background()
	pluginsDir := m.LocalPluginDir()

	// Valid manifest plugin with nested executable.
	writeTestFile(t, filepath.Join(pluginsDir, "sample-provider", "bin", "sample-provider.exe"), []byte("exe"))
	writeTestFile(t, filepath.Join(pluginsDir, "sample-provider", "plugin.json"), []byte(`{
		"id": "sample-provider",
		"name": "Sample Provider",
		"version": "0.1.0-beta.1",
		"description": "Local sample provider",
		"executable": "bin/sample-provider.exe",
		"capabilities": ["Wishlist", "history", "wishlist"],
		"author": "Tester",
		"homepage": "https://example.com/sample-provider"
	}`))

	// Valid manifest whose executable does not exist yet.
	writeTestFile(t, filepath.Join(pluginsDir, "missing-bin", "plugin.json"), []byte(`{
		"id": "missing-bin",
		"name": "Missing Bin",
		"version": "0.1.0",
		"executable": "not-here.exe",
		"capabilities": ["wishlist"]
	}`))

	// Path traversal attempts: must be rejected and never listed or resolved.
	writeTestFile(t, filepath.Join(pluginsDir, "escape.exe"), []byte("evil"))
	writeTestFile(t, filepath.Join(pluginsDir, "trav1", "plugin.json"), []byte(`{
		"id": "trav1",
		"name": "Escape Up",
		"version": "1.0.0",
		"executable": "../escape.exe",
		"capabilities": ["wishlist"]
	}`))
	writeTestFile(t, filepath.Join(pluginsDir, "trav2", "plugin.json"), []byte(`{
		"id": "trav2",
		"name": "Escape Nested",
		"version": "1.0.0",
		"executable": "sub/../../escape.exe",
		"capabilities": ["wishlist"]
	}`))
	absTarget := filepath.Join(pluginsDir, "escape.exe")
	absJSON, _ := json.Marshal(absTarget)
	writeTestFile(t, filepath.Join(pluginsDir, "abs", "plugin.json"), []byte(fmt.Sprintf(`{
		"id": "abs",
		"name": "Absolute Path",
		"version": "1.0.0",
		"executable": %s,
		"capabilities": ["wishlist"]
	}`, string(absJSON))))

	res, err := m.RescanLocal(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if res.PluginDir != pluginsDir {
		t.Fatalf("plugin_dir=%q want %q", res.PluginDir, pluginsDir)
	}
	if len(res.Plugins) != 2 {
		t.Fatalf("got %d plugins (%+v), want 2 (missing-bin + sample-provider)", len(res.Plugins), res.Plugins)
	}
	missing := res.Plugins[0]
	if missing.ID != "missing-bin" || missing.ExecutableExists {
		t.Fatalf("unexpected missing-bin plugin: %+v", missing)
	}
	sample := res.Plugins[1]
	if sample.ID != "sample-provider" || sample.Name != "Sample Provider" || sample.Version != "0.1.0-beta.1" || sample.Source != "manifest" || !sample.Enabled || !sample.ExecutableExists {
		t.Fatalf("unexpected sample-provider plugin: %+v", sample)
	}
	if len(sample.Capabilities) != 2 || sample.Capabilities[0] != "wishlist" || sample.Capabilities[1] != "history" {
		t.Fatalf("unexpected capabilities: %v", sample.Capabilities)
	}

	gotPath, ok := m.ResolveExecutable("wishlist")
	wantPath := filepath.Join(pluginsDir, "sample-provider", "bin", "sample-provider.exe")
	if !ok || gotPath != wantPath {
		t.Fatalf("ResolveExecutable(wishlist) = (%q, %v), want (%q, true)", gotPath, ok, wantPath)
	}
}

func TestLocalPluginMultiCapabilityExecutables(t *testing.T) {
	dir := t.TempDir()
	pluginsDir := filepath.Join(dir, "plugins")
	bundleDir := filepath.Join(pluginsDir, "sample-bundle")
	writeTestFile(t, filepath.Join(bundleDir, "ext-wishlist.exe"), []byte("wish"))
	writeTestFile(t, filepath.Join(bundleDir, "ext-history.exe"), []byte("hist"))
	writeTestFile(t, filepath.Join(bundleDir, "plugin.json"), []byte(`{
		"id": "sample-bundle",
		"name": "Sample Bundle",
		"version": "0.1.0-beta.1",
		"executable": "ext-wishlist.exe",
		"executables": {
			"wishlist": "ext-wishlist.exe",
			"history": "ext-history.exe"
		},
		"capabilities": ["wishlist", "history"]
	}`))
	m := New(nil, nil, dir, Options{})
	res, err := m.RescanLocal(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Plugins) != 1 || !res.Plugins[0].ExecutableExists {
		t.Fatalf("expected 1 healthy bundle plugin, got %+v", res.Plugins)
	}
	wPath, ok := m.ResolveExecutable("wishlist")
	if !ok || wPath != filepath.Join(bundleDir, "ext-wishlist.exe") {
		t.Fatalf("wishlist=%q ok=%v", wPath, ok)
	}
	hPath, ok := m.ResolveExecutable("history")
	if !ok || hPath != filepath.Join(bundleDir, "ext-history.exe") {
		t.Fatalf("history=%q ok=%v", hPath, ok)
	}
	// Traversal in executables must reject the manifest.
	writeTestFile(t, filepath.Join(pluginsDir, "bad-multi", "plugin.json"), []byte(`{
		"id": "bad-multi",
		"name": "Bad",
		"version": "0.1.0",
		"executables": { "history": "../escape.exe" },
		"capabilities": ["history"]
	}`))
	res2, err := m.RescanLocal(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(res2.Plugins) != 1 {
		t.Fatalf("expected traversal bundle rejected, got %+v", res2.Plugins)
	}
}

func TestLocalPluginLegacyDetectionTogglePersistenceAndHTTP(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "test.db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if _, err := db.Exec(`CREATE TABLE app_settings(key TEXT PRIMARY KEY,value_json TEXT,updated_at TEXT)`); err != nil {
		t.Fatal(err)
	}
	legacyDir := filepath.Join(dir, "unregistered")
	ext := ""
	if runtime.GOOS == "windows" {
		ext = ".exe"
	}
	// Bare binaries without plugin.json must never be discovered implicitly.
	writeTestFile(t, filepath.Join(legacyDir, "ext-wishlist"+ext), []byte("unregistered"))
	writeTestFile(t, filepath.Join(dir, "plugins", "ext-history-bin"+ext), []byte("unregistered"))

	wlBin := filepath.Join(dir, "plugins", "ext-wishlist", "ext-wishlist"+ext)
	writeTestFile(t, wlBin, []byte("wl"))
	writeTestFile(t, filepath.Join(dir, "plugins", "ext-wishlist", "plugin.json"), []byte(`{
		"id": "ext-wishlist",
		"name": "Ext Wishlist",
		"version": "1.0.0",
		"executable": "ext-wishlist`+ext+`",
		"capabilities": ["wishlist"]
	}`))
	histBin := filepath.Join(dir, "plugins", "ext-history", "ext-history"+ext)
	writeTestFile(t, histBin, []byte("hist"))
	writeTestFile(t, filepath.Join(dir, "plugins", "ext-history", "plugin.json"), []byte(`{
		"id": "ext-history",
		"name": "Ext History",
		"version": "1.0.0",
		"executable": "ext-history`+ext+`",
		"capabilities": ["history"]
	}`))

	var builtinCalled string
	var builtinState bool
	gate := store.NewWriteGate(db, dbPath)
	opts := Options{
		LegacyDirs: []string{legacyDir},
		BuiltinList: func(context.Context) (any, error) {
			return []map[string]any{{"id": "core.epic_free", "enabled": builtinState}}, nil
		},
		BuiltinSet: func(_ context.Context, id string, on bool) error {
			builtinCalled = id
			builtinState = on
			return nil
		},
	}
	m := New(db, gate, dir, opts)
	mux := http.NewServeMux()
	m.Register(mux)

	// GET /api/v1/plugins should return only manifest-registered plugins enabled by default.
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/plugins", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/plugins status=%d body=%s", rec.Code, rec.Body.String())
	}
	var listResp struct {
		PluginDir string        `json:"plugin_dir"`
		Plugins   []LocalPlugin `json:"plugins"`
		Installed []any         `json:"installed"`
		Builtin   []any         `json:"builtin"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &listResp); err != nil {
		t.Fatal(err)
	}
	if listResp.PluginDir != filepath.Join(dir, "plugins") || len(listResp.Plugins) != 2 {
		t.Fatalf("unexpected list response: %+v", listResp)
	}
	if got, ok := m.ResolveExecutable("wishlist"); !ok || got != wlBin {
		t.Fatalf("ResolveExecutable(wishlist) = (%q, %v), want %q", got, ok, wlBin)
	}
	if got, ok := m.ResolveExecutable("history"); !ok || got != histBin {
		t.Fatalf("ResolveExecutable(history) = (%q, %v), want %q", got, ok, histBin)
	}

	// Disable ext-wishlist via PUT /api/v1/plugins/ext-wishlist/enabled.
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/api/v1/plugins/ext-wishlist/enabled", strings.NewReader(`{"enabled":false}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT disable status=%d body=%s", rec.Code, rec.Body.String())
	}
	var toggled LocalPlugin
	if err := json.Unmarshal(rec.Body.Bytes(), &toggled); err != nil {
		t.Fatal(err)
	}
	if toggled.ID != "ext-wishlist" || toggled.Enabled {
		t.Fatalf("unexpected toggled plugin: %+v", toggled)
	}
	// Capability resolution must immediately stop returning disabled plugin.
	if got, ok := m.ResolveExecutable("wishlist"); ok {
		t.Fatalf("disabled plugin still resolved: %q", got)
	}

	// Persistence: a brand-new Manager against the same DB must keep it disabled.
	m2 := New(db, gate, dir, opts)
	if got, ok := m2.ResolveExecutable("wishlist"); ok {
		t.Fatalf("disabled state not persisted across reload: %q", got)
	}
	if got, ok := m2.ResolveExecutable("history"); !ok || got != histBin {
		t.Fatalf("history plugin should remain enabled after reload: (%q, %v)", got, ok)
	}

	// 404 for unknown plugin ID, 400 for missing enabled field.
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/api/v1/plugins/does-not-exist/enabled", strings.NewReader(`{"enabled":true}`)))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unknown plugin status=%d want 404", rec.Code)
	}
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/api/v1/plugins/ext-wishlist/enabled", strings.NewReader(`{}`)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("missing enabled status=%d want 400", rec.Code)
	}

	// POST /api/v1/plugins/rescan picks up newly added manifest plugin.
	writeTestFile(t, filepath.Join(dir, "plugins", "custom-wl", "wl.exe"), []byte("custom"))
	writeTestFile(t, filepath.Join(dir, "plugins", "custom-wl", "plugin.json"), []byte(`{
		"id": "custom-wl",
		"name": "Custom Wishlist",
		"version": "2.0.0",
		"executable": "wl.exe",
		"capabilities": ["wishlist"]
	}`))
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/plugins/rescan", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("POST rescan status=%d body=%s", rec.Code, rec.Body.String())
	}
	var rescanResp LocalListResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &rescanResp); err != nil {
		t.Fatal(err)
	}
	if len(rescanResp.Plugins) != 3 {
		t.Fatalf("rescan got %d plugins, want 3", len(rescanResp.Plugins))
	}
	if got, ok := m.ResolveExecutable("wishlist"); !ok || got != filepath.Join(dir, "plugins", "custom-wl", "wl.exe") {
		t.Fatalf("ResolveExecutable(wishlist) = (%q, %v), want custom-wl", got, ok)
	}

	// Existing PUT /api/v1/plugins/builtin/{id} route must continue working without conflict.
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/api/v1/plugins/builtin/core.epic_free", strings.NewReader(`{"enabled":true}`)))
	if rec.Code != http.StatusOK || builtinCalled != "core.epic_free" || !builtinState {
		t.Fatalf("builtin route failed: status=%d called=%q state=%v body=%s", rec.Code, builtinCalled, builtinState, rec.Body.String())
	}
}

func TestLocalPluginSourcesValidationAndPersistence(t *testing.T) {
	m, db := testManager(t)
	mux := http.NewServeMux()
	m.Register(mux)

	// Default config: empty catalog_urls, github_topic_enabled=true, topic="holdexar-plugin".
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/plugins/sources", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET sources status=%d body=%s", rec.Code, rec.Body.String())
	}
	var got LocalSourcesResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.CatalogURLs) != 0 || !got.GitHubTopicEnabled || got.Topic != "holdexar-plugin" {
		t.Fatalf("unexpected default sources: %+v", got)
	}

	// Explicitly disabling github_topic_enabled persists as false across reload.
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/api/v1/plugins/sources", strings.NewReader(`{
		"catalog_urls": [],
		"github_topic_enabled": false
	}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT disable github_topic status=%d body=%s", rec.Code, rec.Body.String())
	}
	reloadedOff, err := New(db, m.gate, m.dataDir, Options{}).GetLocalSources(context.Background())
	if err != nil || reloadedOff.GitHubTopicEnabled {
		t.Fatalf("explicitly disabled github_topic_enabled did not persist: %+v err=%v", reloadedOff, err)
	}

	// Reject cleartext http:// for non-loopback external hosts.
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/api/v1/plugins/sources", strings.NewReader(`{
		"catalog_urls": ["http://example.com/catalog.json"],
		"github_topic_enabled": false
	}`)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("cleartext external URL status=%d want 400 body=%s", rec.Code, rec.Body.String())
	}

	// Accept https:// and loopback http://127.0.0.1, deduplicating duplicates.
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/api/v1/plugins/sources", strings.NewReader(`{
		"catalog_urls": [
			"https://raw.githubusercontent.com/example/plugins/main/catalog.json",
			"http://127.0.0.1:18080/catalog.json",
			"https://raw.githubusercontent.com/example/plugins/main/catalog.json"
		],
		"github_topic_enabled": true
	}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT sources status=%d body=%s", rec.Code, rec.Body.String())
	}
	var saved LocalSourcesResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &saved); err != nil {
		t.Fatal(err)
	}
	if len(saved.CatalogURLs) != 2 || !saved.GitHubTopicEnabled || saved.Topic != "holdexar-plugin" {
		t.Fatalf("unexpected saved sources: %+v", saved)
	}

	// Persistence across Manager reload.
	m2 := New(db, m.gate, m.dataDir, Options{})
	reloaded, err := m2.GetLocalSources(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(reloaded.CatalogURLs) != 2 || !reloaded.GitHubTopicEnabled {
		t.Fatalf("sources not persisted: %+v", reloaded)
	}
}

func TestLocalPluginDiscoverCatalogAndTopic(t *testing.T) {
	m, _ := testManager(t)

	// Pre-install one local plugin to verify installed=true tagging.
	writeTestFile(t, filepath.Join(m.LocalPluginDir(), "sample-bundle", "sample-bundle.exe"), []byte("bin"))
	writeTestFile(t, filepath.Join(m.LocalPluginDir(), "sample-bundle", "plugin.json"), []byte(`{
		"id": "sample-bundle",
		"name": "Sample Bundle",
		"version": "0.1.0-beta.1",
		"executable": "sample-bundle.exe",
		"capabilities": ["wishlist", "history"]
	}`))

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/catalog.json":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{
				"apiVersion": 1,
				"updatedAt": "2026-12-25T00:00:00Z",
				"plugins": [
					{
						"id": "sample-bundle",
						"name": "Sample Bundle",
						"version": "0.2.0-beta.1",
						"prerelease": true,
						"description": "Sample data provider",
						"capabilities": ["Wishlist", "history"],
						"homepage": "https://example.com/sample-bundle",
						"downloadUrl": "https://example.com/sample-bundle.zip",
						"sha256": "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
					},
					{
						"id": "extra-source",
						"name": "Extra Source",
						"version": "1.0.0",
						"prerelease": false,
						"description": "Another provider",
						"capabilities": ["history"],
						"downloadUrl": "https://example.com/extra.zip",
						"sha256": ""
					}
				]
			}`))
		case "/bad-catalog.json":
			w.WriteHeader(http.StatusInternalServerError)
		case "/gh-search":
			if r.Header.Get("Accept") != "application/vnd.github+json" || r.Header.Get("User-Agent") != "Holdexar" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{
				"items": [
					{
						"full_name": "tester/holdexar-extra",
						"name": "holdexar-extra",
						"description": "Community plugin",
						"html_url": "https://github.com/tester/holdexar-extra",
						"stargazers_count": 42,
						"updated_at": "2026-12-24T10:00:00Z"
					}
				]
			}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	m.remoteClient = srv.Client()
	m.githubSearchURL = srv.URL + "/gh-search"

	mux := http.NewServeMux()
	m.Register(mux)

	body := fmt.Sprintf(`{"catalog_urls":[%q,%q],"github_topic_enabled":true}`, srv.URL+"/catalog.json", srv.URL+"/bad-catalog.json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/api/v1/plugins/sources", strings.NewReader(body)))
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT sources failed: %d %s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/plugins/discover", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET discover failed: %d %s", rec.Code, rec.Body.String())
	}
	var resp struct {
		CatalogPlugins []DiscoveredCatalogPlugin `json:"catalog_plugins"`
		TopicRepos     []DiscoveredTopicRepo     `json:"topic_repos"`
		Errors         []DiscoveryError          `json:"errors"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.CatalogPlugins) != 2 {
		t.Fatalf("got %d catalog_plugins, want 2: %+v", len(resp.CatalogPlugins), resp.CatalogPlugins)
	}
	if resp.CatalogPlugins[0].ID != "sample-bundle" || !resp.CatalogPlugins[0].Installed || resp.CatalogPlugins[0].InstalledVersion != "0.1.0-beta.1" || !resp.CatalogPlugins[0].Prerelease || resp.CatalogPlugins[0].SourceURL != srv.URL+"/catalog.json" {
		t.Fatalf("unexpected first catalog plugin: %+v", resp.CatalogPlugins[0])
	}
	if resp.CatalogPlugins[1].ID != "extra-source" || resp.CatalogPlugins[1].Installed {
		t.Fatalf("unexpected second catalog plugin: %+v", resp.CatalogPlugins[1])
	}
	if len(resp.TopicRepos) != 1 || resp.TopicRepos[0].FullName != "tester/holdexar-extra" || resp.TopicRepos[0].StargazersCount != 42 {
		t.Fatalf("unexpected topic_repos: %+v", resp.TopicRepos)
	}
	if len(resp.Errors) != 1 || resp.Errors[0].Source != srv.URL+"/bad-catalog.json" {
		t.Fatalf("unexpected errors: %+v", resp.Errors)
	}
}

func TestRemoteInstallVerifySHA256ZipSlipAndUninstall(t *testing.T) {
	m, _ := testManager(t)

	validZip := archive(t, map[string][]byte{
		"plugin.json": []byte(`{
			"id": "sample-bundle",
			"name": "Sample Bundle",
			"version": "0.1.0-beta.1",
			"description": "Remote installed provider",
			"executable": "sample-bundle.exe",
			"capabilities": ["wishlist", "history"]
		}`),
		"sample-bundle.exe": []byte("fake-binary-v1"),
	})
	validSum := sha256.Sum256(validZip)
	validSHA := hex.EncodeToString(validSum[:])

	slipZip := archive(t, map[string][]byte{
		"plugin.json": []byte(`{
			"id": "slip-plugin",
			"name": "Slip",
			"version": "0.1.0",
			"executable": "slip.exe",
			"capabilities": ["wishlist"]
		}`),
		"../escaped.txt": []byte("evil"),
		"slip.exe":       []byte("bin"),
	})

	var symlinkBuf bytes.Buffer
	zw := zip.NewWriter(&symlinkBuf)
	hdr := &zip.FileHeader{Name: "link"}
	hdr.SetMode(os.ModeSymlink | 0o777)
	w, err := zw.CreateHeader(hdr)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = w.Write([]byte("/etc/passwd"))
	_ = zw.Close()
	symlinkZip := symlinkBuf.Bytes()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/valid.zip":
			_, _ = w.Write(validZip)
		case "/slip.zip":
			_, _ = w.Write(slipZip)
		case "/symlink.zip":
			_, _ = w.Write(symlinkZip)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	m.remoteClient = srv.Client()

	mux := http.NewServeMux()
	m.Register(mux)

	// 1. SHA-256 mismatch must hard-fail with 400.
	badSHABody := fmt.Sprintf(`{"id":"sample-bundle","download_url":%q,"sha256":%q}`, srv.URL+"/valid.zip", strings.Repeat("0", 64))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/plugins/install-remote", strings.NewReader(badSHABody)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("SHA mismatch status=%d want 400 body=%s", rec.Code, rec.Body.String())
	}

	// 2. Zip-slip archive must be rejected with 400 and leave no escaped file.
	slipBody := fmt.Sprintf(`{"id":"slip-plugin","download_url":%q,"sha256":""}`, srv.URL+"/slip.zip")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/plugins/install-remote", strings.NewReader(slipBody)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("zip-slip status=%d want 400 body=%s", rec.Code, rec.Body.String())
	}
	if _, err := os.Stat(filepath.Join(m.LocalPluginDir(), "escaped.txt")); !os.IsNotExist(err) {
		t.Fatal("zip-slip created escaped file")
	}

	// 3. Symlink archive must be rejected with 400.
	symBody := fmt.Sprintf(`{"id":"sym-plugin","download_url":%q,"sha256":""}`, srv.URL+"/symlink.zip")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/plugins/install-remote", strings.NewReader(symBody)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("symlink zip status=%d want 400 body=%s", rec.Code, rec.Body.String())
	}

	// 4. Valid zip with matching SHA-256 installs, rescans, and resolves executable.
	okBody := fmt.Sprintf(`{"id":"sample-bundle","download_url":%q,"sha256":%q}`, srv.URL+"/valid.zip", validSHA)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/plugins/install-remote", strings.NewReader(okBody)))
	if rec.Code != http.StatusOK {
		t.Fatalf("valid install-remote status=%d body=%s", rec.Code, rec.Body.String())
	}
	var installed LocalPlugin
	if err := json.Unmarshal(rec.Body.Bytes(), &installed); err != nil {
		t.Fatal(err)
	}
	if installed.ID != "sample-bundle" || installed.Version != "0.1.0-beta.1" || !installed.ExecutableExists || !installed.Enabled {
		t.Fatalf("unexpected installed plugin: %+v", installed)
	}
	if _, ok := m.ResolveExecutable("wishlist"); !ok {
		t.Fatal("installed remote plugin not resolved for wishlist capability")
	}

	// Disable it first to verify DELETE cleans disabled-set entry too.
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/api/v1/plugins/sample-bundle/enabled", strings.NewReader(`{"enabled":false}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("disable failed: %d %s", rec.Code, rec.Body.String())
	}

	// 5. DELETE /api/v1/plugins/{id} uninstalls manifest plugin, cleans disabled state, and rescans.
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodDelete, "/api/v1/plugins/sample-bundle", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("DELETE status=%d body=%s", rec.Code, rec.Body.String())
	}
	var delResp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &delResp); err != nil {
		t.Fatal(err)
	}
	if delResp["deleted"] != "sample-bundle" {
		t.Fatalf("unexpected DELETE response: %+v", delResp)
	}
	if _, err := os.Stat(filepath.Join(m.LocalPluginDir(), "sample-bundle")); !os.IsNotExist(err) {
		t.Fatal("plugin directory still exists after uninstall")
	}
	disabled, err := m.loadLocalDisabled(context.Background())
	if err != nil || disabled["sample-bundle"] {
		t.Fatalf("disabled entry not cleaned after uninstall: %v err=%v", disabled, err)
	}
	if _, ok := m.ResolveExecutable("wishlist"); ok {
		t.Fatal("uninstalled plugin still resolved")
	}

	// 6. DELETE on an unknown plugin fails cleanly.
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodDelete, "/api/v1/plugins/ext-wishlist", nil))
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "plugin is not installed") {
		t.Fatalf("DELETE unknown plugin status=%d want 400 body=%s", rec.Code, rec.Body.String())
	}
}

func TestDiscoverQueryFiltersCatalogAndQueriesGitHubWithInstalledTagging(t *testing.T) {
	m, _ := testManager(t)

	// Pre-install two local plugins: one matched by repo name, one matched by homepage URL.
	writeTestFile(t, filepath.Join(m.LocalPluginDir(), "sample-bundle", "sample-bundle.exe"), []byte("bin"))
	writeTestFile(t, filepath.Join(m.LocalPluginDir(), "sample-bundle", "plugin.json"), []byte(`{
		"id": "sample-bundle",
		"name": "Sample Bundle",
		"version": "0.1.0",
		"executable": "sample-bundle.exe",
		"capabilities": ["wishlist"]
	}`))
	writeTestFile(t, filepath.Join(m.LocalPluginDir(), "custom-slug", "custom.exe"), []byte("bin"))
	writeTestFile(t, filepath.Join(m.LocalPluginDir(), "custom-slug", "plugin.json"), []byte(`{
		"id": "custom-slug",
		"name": "Custom Slug",
		"version": "0.1.0",
		"executable": "custom.exe",
		"capabilities": ["history"],
		"homepage": "https://github.com/org/holdexar-history-repo/"
	}`))

	var capturedQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/catalog.json":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{
				"apiVersion": 1,
				"plugins": [
					{
						"id": "sample-bundle",
						"name": "Sample Bundle",
						"version": "0.2.0",
						"description": "Community wishlist provider",
						"capabilities": ["wishlist"],
						"downloadUrl": "https://example.com/sample-bundle.zip"
					},
					{
						"id": "unrelated-plugin",
						"name": "Unrelated",
						"version": "1.0.0",
						"description": "Something else",
						"capabilities": ["notify"],
						"downloadUrl": "https://example.com/unrelated.zip"
					}
				]
			}`))
		case "/search/repositories":
			capturedQuery = r.URL.Query().Get("q")
			if r.Header.Get("Accept") != "application/vnd.github+json" || r.Header.Get("User-Agent") != "Holdexar" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{
				"items": [
					{
						"full_name": "org/sample-bundle",
						"name": "sample-bundle",
						"description": "Community provider",
						"html_url": "https://github.com/org/sample-bundle",
						"stargazers_count": 12,
						"updated_at": "2026-12-25T01:00:00Z"
					},
					{
						"full_name": "org/holdexar-history-repo",
						"name": "holdexar-history-repo",
						"description": "Community history plugin",
						"html_url": "https://github.com/org/holdexar-history-repo",
						"stargazers_count": 7,
						"updated_at": "2026-12-25T00:30:00Z"
					},
					{
						"full_name": "org/new-community-tool",
						"name": "new-community-tool",
						"description": "Not installed yet",
						"html_url": "https://github.com/org/new-community-tool",
						"stargazers_count": 3,
						"updated_at": "2026-12-24T00:00:00Z"
					}
				]
			}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	// Exercise HOLDEXAR_GITHUB_API_BASE loopback override as well.
	t.Setenv("HOLDEXAR_GITHUB_API_BASE", srv.URL)

	mux := http.NewServeMux()
	m.Register(mux)

	// Save catalog URL with github_topic_enabled=false, then verify ?github=1 forces GitHub query.
	body := fmt.Sprintf(`{"catalog_urls":[%q],"github_topic_enabled":false}`, srv.URL+"/catalog.json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/api/v1/plugins/sources", strings.NewReader(body)))
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT sources failed: %d %s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/plugins/discover?q=community&github=1", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET discover?q=community&github=1 failed: %d %s", rec.Code, rec.Body.String())
	}
	if capturedQuery != "topic:holdexar-plugin community" {
		t.Fatalf("GitHub search query=%q want %q", capturedQuery, "topic:holdexar-plugin community")
	}

	var resp struct {
		CatalogPlugins []DiscoveredCatalogPlugin `json:"catalog_plugins"`
		TopicRepos     []DiscoveredTopicRepo     `json:"topic_repos"`
		Errors         []DiscoveryError          `json:"errors"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Errors) != 0 {
		t.Fatalf("unexpected discovery errors: %+v", resp.Errors)
	}
	if len(resp.CatalogPlugins) != 1 || resp.CatalogPlugins[0].ID != "sample-bundle" {
		t.Fatalf("catalog filter mismatch: %+v", resp.CatalogPlugins)
	}
	if len(resp.TopicRepos) != 3 {
		t.Fatalf("got %d topic_repos, want 3: %+v", len(resp.TopicRepos), resp.TopicRepos)
	}
	if !resp.TopicRepos[0].Installed || !resp.TopicRepos[1].Installed || resp.TopicRepos[2].Installed {
		t.Fatalf("unexpected installed flags on topic_repos: %+v", resp.TopicRepos)
	}
}

func TestInstallGitHubReleasePrereleaseSHA256AndErrors(t *testing.T) {
	m, _ := testManager(t)

	winZip := archive(t, map[string][]byte{
		"plugin.json": []byte(`{
			"id": "gh-community",
			"name": "GH Community",
			"version": "0.1.0-beta.1",
			"description": "Installed from GitHub release",
			"executable": "gh-community.exe",
			"capabilities": ["wishlist"]
		}`),
		"gh-community.exe": []byte("win-binary"),
	})
	winSum := sha256.Sum256(winZip)
	winSHA := hex.EncodeToString(winSum[:])

	noIDZip := archive(t, map[string][]byte{
		"plugin.json": []byte(`{
			"name": "Fallback ID Plugin",
			"version": "0.1.0",
			"executable": "tool.exe",
			"capabilities": ["history"]
		}`),
		"tool.exe": []byte("tool-binary"),
	})

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/org/gh-community/releases":
			if r.Header.Get("Accept") != "application/vnd.github+json" || r.Header.Get("User-Agent") != "Holdexar" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(w, `[
				{
					"tag_name": "v0.2.0-draft",
					"draft": true,
					"prerelease": true,
					"assets": []
				},
				{
					"tag_name": "v0.1.0-beta.1",
					"draft": false,
					"prerelease": true,
					"assets": [
						{"name": "gh-community-linux-amd64.zip", "browser_download_url": "%s/dl/linux.zip"},
						{"name": "gh-community-windows-amd64.zip", "browser_download_url": "%s/dl/win.zip"},
						{"name": "SHA256SUMS", "browser_download_url": "%s/dl/SHA256SUMS"}
					]
				}
			]`, srv.URL, srv.URL, srv.URL)
		case "/dl/win.zip":
			_, _ = w.Write(winZip)
		case "/dl/SHA256SUMS":
			_, _ = fmt.Fprintf(w, "%s  gh-community-windows-amd64.zip\n", winSHA)
		case "/repos/org/no-zip-repo/releases":
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(w, `[
				{
					"tag_name": "v1.0.0",
					"draft": false,
					"prerelease": false,
					"assets": [
						{"name": "plugin-linux.tar.gz", "browser_download_url": "%s/dl/plugin.tar.gz"}
					]
				}
			]`, srv.URL)
		case "/repos/org/bad-sha-repo/releases":
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(w, `[
				{
					"tag_name": "v1.0.0",
					"draft": false,
					"prerelease": false,
					"assets": [
						{"name": "gh-community-windows-amd64.zip", "browser_download_url": "%s/dl/win.zip"},
						{"name": "sha256sums", "browser_download_url": "%s/dl/bad-sums"}
					]
				}
			]`, srv.URL, srv.URL)
		case "/dl/bad-sums":
			_, _ = fmt.Fprintf(w, "%s  gh-community-windows-amd64.zip\n", strings.Repeat("f", 64))
		case "/repos/org/Fallback-Repo/releases":
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(w, `[
				{
					"tag_name": "v0.1.0",
					"draft": false,
					"prerelease": false,
					"assets": [
						{"name": "fallback.zip", "browser_download_url": "%s/dl/noid.zip"}
					]
				}
			]`, srv.URL)
		case "/dl/noid.zip":
			_, _ = w.Write(noIDZip)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	m.remoteClient = srv.Client()
	m.githubAPIBase = srv.URL

	mux := http.NewServeMux()
	m.Register(mux)

	// 1. Invalid repo format -> 400.
	for _, bad := range []string{"", "just-owner", "a/b/c", "../evil", "owner/..", "owner/bad name"} {
		rec := httptest.NewRecorder()
		body := fmt.Sprintf(`{"repo":%q}`, bad)
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/plugins/install-github", strings.NewReader(body)))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("invalid repo %q status=%d want 400 body=%s", bad, rec.Code, rec.Body.String())
		}
	}

	// 2. No .zip asset in release -> 400.
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/plugins/install-github", strings.NewReader(`{"repo":"org/no-zip-repo"}`)))
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), ".zip") {
		t.Fatalf("no-zip repo status=%d body=%s", rec.Code, rec.Body.String())
	}

	// 3. SHA256SUMS mismatch -> 400.
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/plugins/install-github", strings.NewReader(`{"repo":"org/bad-sha-repo"}`)))
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "sha256 mismatch") {
		t.Fatalf("bad-sha repo status=%d body=%s", rec.Code, rec.Body.String())
	}

	// 4. Valid prerelease with Windows zip + SHA256SUMS -> 200 & installed.
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/plugins/install-github", strings.NewReader(`{"repo":"org/gh-community"}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("valid install-github status=%d body=%s", rec.Code, rec.Body.String())
	}
	var installed LocalPlugin
	if err := json.Unmarshal(rec.Body.Bytes(), &installed); err != nil {
		t.Fatal(err)
	}
	if installed.ID != "gh-community" || installed.Version != "0.1.0-beta.1" || !installed.ExecutableExists || !installed.Enabled {
		t.Fatalf("unexpected installed plugin: %+v", installed)
	}
	if _, ok := m.ResolveExecutable("wishlist"); !ok {
		t.Fatal("installed GitHub plugin not resolved for wishlist capability")
	}

	// 5. Fallback ID to lowercased repo name when plugin.json omits id.
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/plugins/install-github", strings.NewReader(`{"repo":"org/Fallback-Repo"}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("fallback-id install-github status=%d body=%s", rec.Code, rec.Body.String())
	}
	var fallbackInstalled LocalPlugin
	if err := json.Unmarshal(rec.Body.Bytes(), &fallbackInstalled); err != nil {
		t.Fatal(err)
	}
	if fallbackInstalled.ID != "fallback-repo" || !fallbackInstalled.ExecutableExists {
		t.Fatalf("unexpected fallback installed plugin: %+v", fallbackInstalled)
	}
}

func TestRemoteClientBlocksLoopbackByDefaultAndSHA256SUMSFailsClosed(t *testing.T) {
	m, _ := testManager(t)

	winZip := archive(t, map[string][]byte{
		"plugin.json": []byte(`{
			"id": "gh-missing-sum",
			"name": "GH Missing Sum",
			"version": "0.1.0",
			"executable": "tool.exe",
			"capabilities": ["wishlist"]
		}`),
		"tool.exe": []byte("bin"),
	})
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/org/missing-sum/releases":
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(w, `[{
				"tag_name": "v0.1.0",
				"draft": false,
				"assets": [
					{"name": "tool-windows-amd64.zip", "browser_download_url": "%s/dl/win.zip"},
					{"name": "SHA256SUMS", "browser_download_url": "%s/dl/SHA256SUMS"}
				]
			}]`, srv.URL, srv.URL)
		case "/dl/win.zip":
			_, _ = w.Write(winZip)
		case "/dl/SHA256SUMS":
			_, _ = fmt.Fprintf(w, "%s  unrelated-asset.zip\n", strings.Repeat("a", 64))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	// Default remote client must reject loopback addresses unless remoteClient or HOLDEXAR_GITHUB_API_BASE is set.
	if _, err := m.InstallRemoteLocal(context.Background(), RemoteInstallRequest{
		ID:          "loopback-blocked",
		DownloadURL: srv.URL + "/dl/win.zip",
	}); err == nil || !strings.Contains(err.Error(), "private address") {
		t.Fatalf("expected default remote client to block loopback, got err=%v", err)
	}

	// With test client enabled, SHA256SUMS missing the selected zip must fail closed.
	m.remoteClient = srv.Client()
	m.githubAPIBase = srv.URL
	if _, err := m.InstallGitHubLocal(context.Background(), "org/missing-sum"); err == nil || !strings.Contains(err.Error(), "does not contain a checksum") {
		t.Fatalf("expected missing SHA256SUMS entry to fail closed, got err=%v", err)
	}
}

func TestLocalPluginSkipsDotPrefixedDirectories(t *testing.T) {
	m, _ := testManager(t)
	pluginDir := m.LocalPluginDir()
	writeTestFile(t, filepath.Join(pluginDir, ".backup-123", "plugin.json"), []byte(`{
		"id": "shadow-plugin",
		"name": "Shadow",
		"version": "0.1.0",
		"executable": "shadow.exe",
		"capabilities": ["wishlist"]
	}`))
	writeTestFile(t, filepath.Join(pluginDir, ".backup-123", "shadow.exe"), []byte("bin"))

	res, err := m.RescanLocal(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Plugins) != 0 {
		t.Fatalf("dot-prefixed directory must not be scanned as a plugin: %+v", res.Plugins)
	}
	if err := m.UninstallLocal(context.Background(), "shadow-plugin"); !errors.Is(err, ErrLocalPluginNotFound) {
		t.Fatalf("dot-prefixed directory must not be targeted by uninstall: got err=%v", err)
	}
}
