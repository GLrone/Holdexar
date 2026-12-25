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
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"holdexar/hostkit"
	"holdexar/server-go/internal/secretbox"
	"holdexar/server-go/internal/settings"
	"holdexar/server-go/internal/store"
)

const registryKey = "plugins.registry"
const catalogKey = "plugins.catalog"
const maxPackage = 256 << 10

type Installed struct {
	Manifest          Manifest        `json:"manifest"`
	Enabled           bool            `json:"enabled"`
	Config            map[string]any  `json:"config"`
	ConfiguredSecrets []string        `json:"configuredSecrets,omitempty"`
	SHA256            string          `json:"sha256"`
	URL               string          `json:"url,omitempty"`
	Unsigned          bool            `json:"unsigned"`
	TargetDigest      string          `json:"targetDigest"`
	Compatible        bool            `json:"compatible"`
	Trust             string          `json:"trust"`
	Configured        bool            `json:"configured"`
	Error             string          `json:"error,omitempty"`
	Data              json.RawMessage `json:"data,omitempty"`
}
type Selection struct {
	ID      string `json:"id"`
	Version string `json:"version"`
	SHA256  string `json:"sha256"`
	URL     string `json:"url"`
}
type Listing struct {
	Manifest Manifest `json:"manifest"`
	SHA256   string   `json:"sha256"`
	URL      string   `json:"url"`
}
type CatalogResult struct {
	APIVersion int       `json:"apiVersion"`
	Plugins    []Listing `json:"catalog"`
	Source     string    `json:"source"`
	Cached     bool      `json:"cached"`
	Error      string    `json:"error,omitempty"`
}
type Options struct {
	Settings    settings.Options
	InstallRoot string
	LegacyDirs  []string
	BuiltinList func(context.Context) (any, error)
	BuiltinSet  func(context.Context, string, bool) error
	Test        func(context.Context, string) error
}
type cachedRegistryEntry struct {
	entry    Installed
	entryErr error
	dsData   *DataSourceData
	dsErr    error
}

type Manager struct {
	db      *sql.DB
	gate    *store.WriteGate
	dataDir string
	options Options
	client  *http.Client
	mu      sync.Mutex

	cacheValid bool
	cacheRaw   string
	cacheItems []cachedRegistryEntry

	localMu         sync.Mutex
	localInstallMu  sync.Mutex
	localPlugins    []LocalPlugin
	localScannedAt  time.Time
	remoteClient    *http.Client
	githubAPIBase   string
	githubSearchURL string
}

func New(db *sql.DB, gate *store.WriteGate, dataDir string, options Options) *Manager {
	return &Manager{db: db, gate: gate, dataDir: dataDir, options: options, client: NewSafeClient()}
}

type rowQuery interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func cloneConfig(src map[string]any) map[string]any {
	if src == nil {
		return nil
	}
	cp := make(map[string]any, len(src))
	for k, v := range src {
		cp[k] = v
	}
	return cp
}

func cloneInstalled(entry Installed) Installed {
	cp := entry
	cp.Config = cloneConfig(entry.Config)
	cp.ConfiguredSecrets = slices.Clone(entry.ConfiguredSecrets)
	cp.Manifest.Domains = slices.Clone(entry.Manifest.Domains)
	return cp
}

func (m *Manager) invalidateCacheLocked() {
	m.cacheValid = false
	m.cacheRaw = ""
	m.cacheItems = nil
}

func parseRegistryRaw(raw string) ([]Installed, error) {
	var entries []Installed
	if e := json.Unmarshal([]byte(raw), &entries); e != nil {
		return nil, errors.New("installed plugin state is invalid")
	}
	if entries == nil {
		entries = []Installed{}
	}
	active := 0
	activeDataSource := 0
	seen := map[string]bool{}
	for _, entry := range entries {
		if e := entry.Manifest.Validate(); e != nil {
			return nil, errors.New("installed plugin manifest is invalid")
		}
		if seen[entry.Manifest.ID] {
			return nil, errors.New("duplicate installed plugin state")
		}
		seen[entry.Manifest.ID] = true
		if entry.Enabled {
			if entry.Manifest.Kind == "datasource.community_history" {
				activeDataSource++
			} else {
				active++
			}
		}
	}
	if active > 1 {
		return nil, errors.New("multiple active notification plugins")
	}
	if activeDataSource > 1 {
		return nil, errors.New("multiple active data source plugins")
	}
	return entries, nil
}

func readRegistry(ctx context.Context, q rowQuery) ([]Installed, error) {
	var raw string
	e := q.QueryRowContext(ctx, `SELECT value_json FROM app_settings WHERE key=?`, registryKey).Scan(&raw)
	if errors.Is(e, sql.ErrNoRows) {
		return []Installed{}, nil
	}
	if e != nil {
		return nil, e
	}
	return parseRegistryRaw(raw)
}

func (m *Manager) cachedEntriesLocked(ctx context.Context) ([]cachedRegistryEntry, error) {
	var raw string
	e := m.db.QueryRowContext(ctx, `SELECT value_json FROM app_settings WHERE key=?`, registryKey).Scan(&raw)
	if errors.Is(e, sql.ErrNoRows) {
		m.cacheValid = true
		m.cacheRaw = ""
		m.cacheItems = nil
		return nil, nil
	}
	if e != nil {
		return nil, e
	}
	if m.cacheValid && m.cacheRaw == raw {
		return m.cacheItems, nil
	}
	entries, e := parseRegistryRaw(raw)
	if e != nil {
		m.invalidateCacheLocked()
		return nil, e
	}
	items := make([]cachedRegistryEntry, len(entries))
	for i := range entries {
		entry := entries[i]
		entryErr := m.unseal(&entry)
		if entryErr == nil {
			entryErr = ValidateConfig(entry.Manifest.ConfigSchema, entry.Config, false)
		}
		var dsData *DataSourceData
		var dsErr error
		if entry.Manifest.Kind == "datasource.community_history" {
			dsData, dsErr = ValidateDataSourceData(entry.Data)
		}
		items[i] = cachedRegistryEntry{entry: entry, entryErr: entryErr, dsData: dsData, dsErr: dsErr}
	}
	m.cacheValid = true
	m.cacheRaw = raw
	m.cacheItems = items
	return items, nil
}

func RecipientFor(entry Installed) string {
	return "plugin:" + entry.Manifest.ID + ":" + entry.TargetDigest
}
func Recipient(ctx context.Context, q rowQuery) (string, error) {
	entries, e := readRegistry(ctx, q)
	if e != nil {
		return "", e
	}
	for _, entry := range entries {
		if entry.Enabled && entry.Manifest.Kind == "notification.webhook" {
			if len(entry.TargetDigest) != 64 {
				return "", errors.New("plugin notification target is invalid")
			}
			return RecipientFor(entry), nil
		}
	}
	return "", nil
}
func (m *Manager) Recipient(ctx context.Context) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	items, e := m.cachedEntriesLocked(ctx)
	if e != nil {
		return "", e
	}
	for _, item := range items {
		entry := item.entry
		if entry.Enabled && entry.Manifest.Kind == "notification.webhook" {
			if len(entry.TargetDigest) != 64 {
				return "", errors.New("plugin notification target is invalid")
			}
			return RecipientFor(entry), nil
		}
	}
	return "", nil
}

func (m *Manager) load(ctx context.Context) ([]Installed, error) {
	entries, e := readRegistry(ctx, m.db)
	if e != nil {
		return nil, e
	}
	for i := range entries {
		if e = m.unseal(&entries[i]); e != nil {
			return nil, e
		}
	}
	return entries, nil
}

func (m *Manager) unseal(entry *Installed) error {
	for name, field := range entry.Manifest.ConfigSchema.Properties {
		if field.Format != "password" {
			continue
		}
		token, ok := entry.Config[name].(string)
		if !ok || token == "" {
			continue
		}
		if !secretbox.IsEncrypted(token) {
			return errors.New("plugin credential is not encrypted")
		}
		plain, e := secretbox.DecryptSecretIn(m.dataDir, token, "plugin:"+entry.Manifest.ID+":"+name)
		if e != nil {
			return errors.New("plugin credential is unavailable")
		}
		entry.Config[name] = plain
	}
	return nil
}
func (m *Manager) save(ctx context.Context, entries []Installed) error {
	raw, e := json.Marshal(entries)
	if e != nil {
		return e
	}
	var sealed []Installed
	if e = json.Unmarshal(raw, &sealed); e != nil {
		return e
	}
	for i := range sealed {
		for name, field := range sealed[i].Manifest.ConfigSchema.Properties {
			if field.Format != "password" {
				continue
			}
			plain, _ := sealed[i].Config[name].(string)
			if plain == "" {
				continue
			}
			token, e := secretbox.EncryptSecretIn(m.dataDir, plain, "plugin:"+sealed[i].Manifest.ID+":"+name)
			if e != nil {
				return errors.New("plugin credential could not be protected")
			}
			sealed[i].Config[name] = token
		}
		sealed[i].ConfiguredSecrets = nil
	}
	m.invalidateCacheLocked()
	return settings.SetValues(ctx, m.gate, m.options.Settings, map[string]any{registryKey: sealed})
}
func safeEntry(entry Installed) Installed {
	c := map[string]any{}
	entry.Compatible = entry.Manifest.Validate() == nil
	entry.Trust = "unsigned"
	entry.Configured = ValidateConfig(entry.Manifest.ConfigSchema, entry.Config, true) == nil
	if entry.Manifest.Kind == "datasource.community_history" {
		if _, err := ValidateDataSourceData(entry.Data); err != nil {
			entry.Configured = false
			entry.Error = "Plugin data is unavailable; reinstall it."
		}
	}
	entry.Data = nil
	entry.ConfiguredSecrets = nil
	for name, value := range entry.Config {
		if entry.Manifest.ConfigSchema.Properties[name].Format == "password" {
			if value != "" {
				entry.ConfiguredSecrets = append(entry.ConfiguredSecrets, name)
			}
			continue
		}
		if value, ok := value.(string); ok && secretbox.IsEncrypted(value) {
			continue
		}
		c[name] = value
	}
	slices.Sort(entry.ConfiguredSecrets)
	entry.Config = c
	return entry
}
func (m *Manager) List(ctx context.Context) ([]Installed, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	items, e := m.cachedEntriesLocked(ctx)
	if e != nil {
		return nil, e
	}
	out := make([]Installed, len(items))
	for i, item := range items {
		out[i] = safeEntry(cloneInstalled(item.entry))
		if item.entryErr != nil {
			out[i].Configured = false
			out[i].Error = "Plugin configuration is unavailable; disable it or enter its credentials again."
		}
	}
	return out, nil
}
func (m *Manager) Active(ctx context.Context) (*Installed, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	items, e := m.cachedEntriesLocked(ctx)
	if e != nil {
		return nil, e
	}
	for _, item := range items {
		entry := item.entry
		if entry.Enabled && entry.Manifest.Kind == "notification.webhook" {
			if item.entryErr != nil {
				return nil, item.entryErr
			}
			if e := ValidateConfig(entry.Manifest.ConfigSchema, entry.Config, true); e != nil {
				return nil, e
			}
			if targetDigest(entry) != entry.TargetDigest {
				return nil, errors.New("plugin notification target does not match its configuration")
			}
			cp := cloneInstalled(entry)
			return &cp, nil
		}
	}
	return nil, nil
}
func (m *Manager) Config(ctx context.Context, id string) (map[string]any, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	items, e := m.cachedEntriesLocked(ctx)
	if e != nil {
		return nil, e
	}
	for _, item := range items {
		if item.entry.Manifest.ID == id {
			if item.entryErr != nil {
				return nil, item.entryErr
			}
			return cloneConfig(item.entry.Config), nil
		}
	}
	return nil, errors.New("plugin is not installed")
}

func targetDigest(entry Installed) string {
	raw, _ := json.Marshal(struct {
		Manifest Manifest
		Config   map[string]any
	}{entry.Manifest, entry.Config})
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func parsePackage(raw []byte) (Manifest, []byte, error) {
	if len(raw) > maxPackage {
		return Manifest{}, nil, errors.New("plugin package is too large")
	}
	z, e := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if e != nil {
		return Manifest{}, nil, errors.New("invalid plugin archive")
	}
	if len(z.File) != 1 && len(z.File) != 2 {
		return Manifest{}, nil, errors.New("plugin package must contain manifest.json and at most one data file")
	}
	var manifest Manifest
	var dataPayload []byte
	seenMembers := map[string]bool{}
	for _, file := range z.File {
		if !file.Mode().IsRegular() || file.Flags&1 != 0 || seenMembers[file.Name] {
			return Manifest{}, nil, errors.New("unsupported plugin archive member")
		}
		seenMembers[file.Name] = true
		switch file.Name {
		case "manifest.json":
			if file.UncompressedSize64 > maxManifest {
				return Manifest{}, nil, errors.New("unsupported plugin archive member")
			}
			reader, e := file.Open()
			if e != nil {
				return Manifest{}, nil, errors.New("plugin manifest cannot be read")
			}
			data, e := io.ReadAll(io.LimitReader(reader, maxManifest+1))
			reader.Close()
			if e != nil || len(data) > maxManifest {
				return Manifest{}, nil, errors.New("plugin manifest is damaged or too large")
			}
			if e = strictJSON(data, &manifest); e != nil {
				return Manifest{}, nil, e
			}
		case DataSourceMember:
			if file.UncompressedSize64 > maxDataSourceData {
				return Manifest{}, nil, errors.New("unsupported plugin archive member")
			}
			reader, e := file.Open()
			if e != nil {
				return Manifest{}, nil, errors.New("plugin data file cannot be read")
			}
			payload, e := io.ReadAll(io.LimitReader(reader, maxDataSourceData+1))
			reader.Close()
			if e != nil || len(payload) > maxDataSourceData {
				return Manifest{}, nil, errors.New("plugin data file is damaged or too large")
			}
			dataPayload = payload
		default:
			return Manifest{}, nil, errors.New("unsupported plugin archive member")
		}
	}
	if e = manifest.Validate(); e != nil {
		return Manifest{}, nil, e
	}
	if manifest.Kind == "datasource.community_history" {
		if len(z.File) != 2 || dataPayload == nil {
			return Manifest{}, nil, errors.New("data source plugin must carry its observations file")
		}
		if _, e = ValidateDataSourceData(dataPayload); e != nil {
			return Manifest{}, nil, e
		}
	} else if dataPayload != nil {
		return Manifest{}, nil, errors.New("unsupported plugin archive member")
	}
	return manifest, dataPayload, nil
}

func (m *Manager) install(ctx context.Context, raw []byte, source string, unsigned bool, expected *Listing) (Installed, error) {
	manifest, dataPayload, e := parsePackage(raw)
	if e != nil {
		return Installed{}, e
	}
	sum := sha256.Sum256(raw)
	hash := hex.EncodeToString(sum[:])
	if expected != nil {
		if hash != expected.SHA256 {
			return Installed{}, errors.New("plugin package checksum does not match its catalog")
		}
		a, _ := json.Marshal(manifest)
		b, _ := json.Marshal(expected.Manifest)
		if !bytes.Equal(a, b) {
			return Installed{}, errors.New("plugin manifest does not match its catalog")
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	entries, e := m.load(ctx)
	if e != nil {
		return Installed{}, e
	}
	entry := Installed{Manifest: manifest, Config: map[string]any{}, SHA256: hash, URL: source, Unsigned: unsigned, Data: dataPayload}
	index := -1
	for i, old := range entries {
		if old.Manifest.ID == manifest.ID {
			if old.Manifest.Kind != manifest.Kind {
				return Installed{}, errors.New("plugin update changes its capability; remove it and review a new installation")
			}
			if hostkit.VersionGT(old.Manifest.Version, manifest.Version) {
				return Installed{}, errors.New("plugin update version must not be lower than installed version")
			}
			if old.Manifest.Endpoint != manifest.Endpoint {
				return Installed{}, errors.New("plugin update changes its notification destination; remove it and review a new installation")
			}
			for _, domain := range manifest.Domains {
				if !slices.Contains(old.Manifest.Domains, domain) {
					return Installed{}, errors.New("plugin update expands its network permissions; remove it and review a new installation")
				}
			}
			for name, field := range old.Manifest.ConfigSchema.Properties {
				if field.Format == "password" && old.Config[name] != nil && old.Config[name] != "" && manifest.ConfigSchema.Properties[name].Format != "password" {
					return Installed{}, errors.New("clear the saved secret before changing its configuration privacy")
				}
			}
			index = i
			entry.Enabled = old.Enabled
			entry.Config = old.Config
			break
		}
	}
	for k, f := range manifest.ConfigSchema.Properties {
		if _, ok := entry.Config[k]; !ok && f.Default != nil {
			entry.Config[k] = f.Default
		}
	}
	if e = ValidateConfig(manifest.ConfigSchema, entry.Config, entry.Enabled); e != nil {
		return Installed{}, e
	}
	entry.TargetDigest = targetDigest(entry)
	// 数据源单活动不变量：启用中的数据源插件同时至多一个。
	if manifest.Kind == "datasource.community_history" && entry.Enabled {
		for _, other := range entries {
			if other.Manifest.ID != manifest.ID && other.Manifest.Kind == "datasource.community_history" && other.Enabled {
				return Installed{}, errors.New("another data source plugin is already enabled")
			}
		}
	}
	if index < 0 {
		entries = append(entries, entry)
	} else {
		entries[index] = entry
	}
	if e = m.save(ctx, entries); e != nil {
		return Installed{}, e
	}
	return safeEntry(entry), nil
}

func (m *Manager) ActiveDataSource(ctx context.Context) (*Installed, *DataSourceData, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	items, e := m.cachedEntriesLocked(ctx)
	if e != nil {
		return nil, nil, e
	}
	for _, item := range items {
		entry := item.entry
		if !entry.Enabled || entry.Manifest.Kind != "datasource.community_history" {
			continue
		}
		if item.dsErr != nil {
			return nil, nil, item.dsErr
		}
		cp := cloneInstalled(entry)
		return &cp, item.dsData, nil
	}
	return nil, nil, nil
}
func (m *Manager) InstallLocal(ctx context.Context, raw []byte) (Installed, error) {
	return m.install(ctx, raw, "", true, nil)
}
func (m *Manager) Install(ctx context.Context, selection Selection) (Installed, error) {
	catalog, e := m.readCatalog(ctx)
	if e != nil {
		return Installed{}, e
	}
	var selected *Listing
	for _, entry := range catalog.Plugins {
		if entry.Manifest.ID == selection.ID && entry.Manifest.Version == selection.Version && entry.SHA256 == selection.SHA256 && entry.URL == selection.URL {
			copy := entry
			selected = &copy
			break
		}
	}
	if selected == nil {
		return Installed{}, errors.New("plugin selection is not in the loaded catalog")
	}
	raw, e := m.download(ctx, selected.URL, maxPackage)
	if e != nil {
		return Installed{}, e
	}
	return m.install(ctx, raw, selected.URL, true, selected)
}
func (m *Manager) Update(ctx context.Context, id string, enabled *bool, config map[string]any) (Installed, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if enabled != nil && !*enabled && len(config) == 0 {
		entries, e := readRegistry(ctx, m.db)
		if e != nil {
			return Installed{}, e
		}
		for i := range entries {
			if entries[i].Manifest.ID == id {
				entries[i].Enabled = false
				m.invalidateCacheLocked()
				if e = settings.SetValues(ctx, m.gate, m.options.Settings, map[string]any{registryKey: entries}); e != nil {
					return Installed{}, e
				}
				return safeEntry(entries[i]), nil
			}
		}
		return Installed{}, errors.New("plugin is not installed")
	}
	entries, e := m.load(ctx)
	if e != nil {
		return Installed{}, e
	}
	for i := range entries {
		entry := &entries[i]
		if entry.Manifest.ID != id {
			continue
		}
		if enabled != nil {
			entry.Enabled = *enabled
		}
		if entry.Config == nil {
			entry.Config = map[string]any{}
		}
		for k, v := range config {
			entry.Config[k] = v
		}
		if e = ValidateConfig(entry.Manifest.ConfigSchema, entry.Config, entry.Enabled); e != nil {
			return Installed{}, e
		}
		if entry.Enabled {
			for j := range entries {
				if j != i && entries[j].Manifest.Kind == entry.Manifest.Kind {
					entries[j].Enabled = false
				}
			}
		}
		entry.TargetDigest = targetDigest(*entry)
		if e = m.save(ctx, entries); e != nil {
			return Installed{}, e
		}
		return safeEntry(*entry), nil
	}
	return Installed{}, errors.New("plugin is not installed")
}

type dataSourceTarget struct {
	appid  int64
	region string
}

func dataSourceTargets(data []byte) []dataSourceTarget {
	parsed, err := ValidateDataSourceData(data)
	if err != nil || parsed == nil {
		return nil
	}
	var out []dataSourceTarget
	seen := map[string]struct{}{}
	add := func(appid int64, region string) {
		r := strings.ToLower(strings.TrimSpace(region))
		if appid <= 0 || r == "" {
			return
		}
		k := fmt.Sprintf("%d:%s", appid, r)
		if _, dup := seen[k]; dup {
			return
		}
		seen[k] = struct{}{}
		out = append(out, dataSourceTarget{appid: appid, region: r})
	}
	if len(parsed.Items) > 0 {
		for _, item := range parsed.Items {
			add(item.AppID, item.Region)
		}
	} else {
		add(parsed.AppID, parsed.Region)
	}
	return out
}

func (m *Manager) cleanupRemovedDataSource(ctx context.Context, removed Installed, remaining []Installed) error {
	rawTargets := dataSourceTargets(removed.Data)
	if len(rawTargets) == 0 {
		return nil
	}
	covered := map[string]bool{}
	for _, other := range remaining {
		if other.Enabled && other.Manifest.Kind == "datasource.community_history" {
			for _, t := range dataSourceTargets(other.Data) {
				covered[fmt.Sprintf("%d:%s", t.appid, t.region)] = true
			}
		}
	}
	targets := make([]dataSourceTarget, 0, len(rawTargets))
	appidSeen := map[int64]bool{}
	var appids []int64
	for _, t := range rawTargets {
		if covered[fmt.Sprintf("%d:%s", t.appid, t.region)] {
			continue
		}
		targets = append(targets, t)
		if !appidSeen[t.appid] {
			appidSeen[t.appid] = true
			appids = append(appids, t.appid)
		}
	}
	if len(targets) == 0 {
		return nil
	}
	return m.gate.WithWrite(ctx, store.PriorityInteractive, func(conn *sql.Conn) error {
		var exists int
		if err := conn.QueryRowContext(ctx, `SELECT 1 FROM sqlite_master WHERE type='table' AND name='history_backfill_state'`).Scan(&exists); err != nil {
			if err == sql.ErrNoRows {
				return nil
			}
			return err
		}
		cols, err := conn.QueryContext(ctx, `PRAGMA table_info(history_backfill_state)`)
		if err != nil {
			return err
		}
		hasRegion := false
		for cols.Next() {
			var cid int
			var name, colType string
			var notNull int
			var dflt sql.NullString
			var pk int
			if scanErr := cols.Scan(&cid, &name, &colType, &notNull, &dflt, &pk); scanErr != nil {
				cols.Close()
				return scanErr
			}
			if strings.EqualFold(name, "region_code") {
				hasRegion = true
			}
		}
		if err := cols.Err(); err != nil {
			cols.Close()
			return err
		}
		cols.Close()
		if hasRegion {
			for _, t := range targets {
				if _, err := conn.ExecContext(ctx, `DELETE FROM history_backfill_state WHERE appid=? AND LOWER(region_code)=?`, t.appid, t.region); err != nil {
					return err
				}
			}
			return nil
		}
		for _, id := range appids {
			if _, err := conn.ExecContext(ctx, `DELETE FROM history_backfill_state WHERE appid=?`, id); err != nil {
				return err
			}
		}
		return nil
	})
}

func (m *Manager) Remove(ctx context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	entries, e := readRegistry(ctx, m.db)
	if e != nil {
		return e
	}
	for i, entry := range entries {
		if entry.Manifest.ID == id {
			remaining := append(append([]Installed{}, entries[:i]...), entries[i+1:]...)
			m.invalidateCacheLocked()
			if e := settings.SetValues(ctx, m.gate, m.options.Settings, map[string]any{registryKey: remaining}); e != nil {
				return e
			}
			if entry.Manifest.Kind == "datasource.community_history" && m.gate != nil {
				if e := m.cleanupRemovedDataSource(ctx, entry, remaining); e != nil {
					return e
				}
			}
			return nil
		}
	}
	return errors.New("plugin is not installed")
}

func (m *Manager) readCatalog(ctx context.Context) (CatalogResult, error) {
	var raw string
	e := m.db.QueryRowContext(ctx, `SELECT value_json FROM app_settings WHERE key=?`, catalogKey).Scan(&raw)
	if errors.Is(e, sql.ErrNoRows) {
		return CatalogResult{APIVersion: 1, Plugins: []Listing{}}, nil
	}
	if e != nil {
		return CatalogResult{}, e
	}
	var result CatalogResult
	if e = json.Unmarshal([]byte(raw), &result); e != nil {
		return CatalogResult{}, errors.New("saved plugin catalog is invalid")
	}
	return result, nil
}

func filterListings(items []Listing, query string) []Listing {
	if items == nil {
		return []Listing{}
	}
	needle := strings.ToLower(strings.TrimSpace(query))
	if needle == "" {
		return items
	}
	matches := []Listing{}
	for _, entry := range items {
		if strings.Contains(strings.ToLower(fmt.Sprint(entry.Manifest.ID, " ", entry.Manifest.Name, " ", entry.Manifest.Description, " ", entry.Manifest.Author)), needle) {
			matches = append(matches, entry)
		}
	}
	return matches
}

func (m *Manager) QueryCatalog(ctx context.Context, query string) (CatalogResult, error) {
	result, e := m.readCatalog(ctx)
	if e != nil {
		return CatalogResult{}, e
	}
	result.Cached = true
	result.Plugins = filterListings(result.Plugins, query)
	return result, nil
}

func (m *Manager) Discover(ctx context.Context, source, query string) (CatalogResult, error) {
	old, e := m.readCatalog(ctx)
	if e != nil {
		return CatalogResult{}, e
	}
	if source == "" {
		source = old.Source
	}
	result := old
	result.Cached = true
	if source != "" {
		raw, e := m.download(ctx, source, 1<<20)
		if e == nil {
			var index struct {
				APIVersion int       `json:"apiVersion"`
				Plugins    []Listing `json:"plugins"`
			}
			e = strictJSON(raw, &index)
			if e == nil && (index.APIVersion != 1 || len(index.Plugins) > 200) {
				e = errors.New("unsupported plugin catalog")
			}
			seen := map[string]bool{}
			if e == nil {
				for _, entry := range index.Plugins {
					if e = entry.Manifest.Validate(); e != nil {
						break
					}
					if e = ValidateHTTPS(entry.URL, nil); e != nil {
						break
					}
					hash, err := hex.DecodeString(entry.SHA256)
					if err != nil || len(hash) != 32 || strings.ToLower(entry.SHA256) != entry.SHA256 {
						e = errors.New("invalid plugin catalog checksum")
						break
					}
					key := entry.Manifest.ID + "@" + entry.Manifest.Version
					if seen[key] {
						e = errors.New("duplicate plugin catalog version")
						break
					}
					seen[key] = true
				}
			}
			if e == nil {
				result = CatalogResult{APIVersion: 1, Plugins: index.Plugins, Source: source}
				if result.Plugins == nil {
					result.Plugins = []Listing{}
				}
				m.mu.Lock()
				e = settings.SetValues(ctx, m.gate, m.options.Settings, map[string]any{catalogKey: result})
				m.mu.Unlock()
			}
		}
		if e != nil {
			m.mu.Lock()
			current, readErr := m.readCatalog(ctx)
			if readErr != nil {
				m.mu.Unlock()
				return CatalogResult{}, readErr
			}
			result = current
			result.Cached = true
			result.Error = "Plugin source could not be refreshed; showing the saved catalog."
			saveErr := settings.SetValues(ctx, m.gate, m.options.Settings, map[string]any{catalogKey: result})
			m.mu.Unlock()
			if saveErr != nil {
				return CatalogResult{}, saveErr
			}
		}
	}
	result.Plugins = filterListings(result.Plugins, query)
	return result, nil
}
