package plugins

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"holdexar/hostkit"
	"holdexar/server-go/internal/settings"
)

const (
	localDisabledKey = "plugins.local_disabled"
	localScanTTL     = 5 * time.Second
)

var (
	ErrLocalPluginNotFound = errors.New("plugin not found")
	localIDPattern         = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,79}$`)
	reservedLocalIDs       = map[string]bool{
		"builtin":        true,
		"discover":       true,
		"install":        true,
		"install-github": true,
		"install-local":  true,
		"install-remote": true,
		"rescan":         true,
		"sources":        true,
	}
)

type LocalManifest struct {
	ID           string            `json:"id"`
	Name         string            `json:"name"`
	Version      string            `json:"version"`
	Description  string            `json:"description,omitempty"`
	Executable   string            `json:"executable,omitempty"`
	Executables  map[string]string `json:"executables,omitempty"`
	Capabilities []string          `json:"capabilities"`
	Author       string            `json:"author,omitempty"`
	Homepage     string            `json:"homepage,omitempty"`
}

type LocalPlugin struct {
	ID               string   `json:"id"`
	Name             string   `json:"name"`
	Version          string   `json:"version"`
	Description      string   `json:"description"`
	Capabilities     []string `json:"capabilities"`
	Enabled          bool     `json:"enabled"`
	Source           string   `json:"source"`
	ExecutableExists bool     `json:"executable_exists"`
	Author           string   `json:"author,omitempty"`
	Homepage         string   `json:"homepage,omitempty"`

	executablePath        string
	capabilityExecutables map[string]string
}

type LocalListResponse struct {
	PluginDir string        `json:"plugin_dir"`
	Plugins   []LocalPlugin `json:"plugins"`
}

func (m *Manager) LocalPluginDir() string {
	return filepath.Join(m.dataDir, "plugins")
}

func isRegularFile(path string) bool {
	if path == "" {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

func resolveLocalExecutable(pluginDir, rel string) (string, bool) {
	rel = strings.TrimSpace(rel)
	if rel == "" {
		return "", false
	}
	if filepath.IsAbs(rel) || filepath.VolumeName(rel) != "" || strings.HasPrefix(rel, "/") || strings.HasPrefix(rel, `\`) {
		return "", false
	}
	slash := filepath.ToSlash(rel)
	for _, seg := range strings.Split(slash, "/") {
		if seg == ".." {
			return "", false
		}
	}
	cleaned := filepath.Clean(filepath.FromSlash(slash))
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, ".."+string(filepath.Separator)) || filepath.IsAbs(cleaned) {
		return "", false
	}
	joined := filepath.Join(pluginDir, cleaned)
	if !hostkit.IsUnderPath(joined, pluginDir) || hostkit.SamePath(joined, pluginDir) {
		return "", false
	}
	return joined, true
}

func normalizeCapabilities(raw []string) []string {
	out := make([]string, 0, len(raw))
	seen := map[string]bool{}
	for _, c := range raw {
		norm := strings.ToLower(strings.TrimSpace(c))
		if norm == "" || seen[norm] {
			continue
		}
		seen[norm] = true
		out = append(out, norm)
	}
	return out
}

func (m *Manager) loadLocalDisabled(ctx context.Context) (map[string]bool, error) {
	disabled := map[string]bool{}
	if m.db != nil {
		var raw string
		err := m.db.QueryRowContext(ctx, `SELECT value_json FROM app_settings WHERE key=?`, localDisabledKey).Scan(&raw)
		if errors.Is(err, sql.ErrNoRows) {
			return disabled, nil
		}
		if err != nil {
			return nil, err
		}
		var ids []string
		if err := json.Unmarshal([]byte(raw), &ids); err != nil {
			return disabled, nil
		}
		for _, id := range ids {
			if id != "" {
				disabled[id] = true
			}
		}
		return disabled, nil
	}
	raw, err := os.ReadFile(filepath.Join(m.LocalPluginDir(), "state.json"))
	if err != nil {
		if os.IsNotExist(err) {
			return disabled, nil
		}
		return nil, err
	}
	var state struct {
		Disabled []string `json:"disabled"`
	}
	if err := json.Unmarshal(raw, &state); err == nil {
		for _, id := range state.Disabled {
			if id != "" {
				disabled[id] = true
			}
		}
	}
	return disabled, nil
}

func (m *Manager) saveLocalDisabled(ctx context.Context, disabled map[string]bool) error {
	ids := make([]string, 0, len(disabled))
	for id, off := range disabled {
		if off && id != "" {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	if m.gate != nil {
		return settings.SetValues(ctx, m.gate, m.options.Settings, map[string]any{localDisabledKey: ids})
	}
	dir := m.LocalPluginDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(struct {
		Disabled []string `json:"disabled"`
	}{Disabled: ids}, "", "  ")
	if err != nil {
		return err
	}
	return hostkit.AtomicWriteFile(filepath.Join(dir, "state.json"), raw, 0o644)
}

func resolveManifestExecutables(pluginDir string, mf LocalManifest) (primary string, byCap map[string]string, allExist bool, ok bool) {
	if len(mf.Executables) > 0 {
		byCap = make(map[string]string, len(mf.Executables))
		keys := make([]string, 0, len(mf.Executables))
		for rawCap, rawRel := range mf.Executables {
			capNorm := strings.ToLower(strings.TrimSpace(rawCap))
			if capNorm == "" {
				continue
			}
			resolved, valid := resolveLocalExecutable(pluginDir, rawRel)
			if !valid {
				return "", nil, false, false
			}
			byCap[capNorm] = resolved
			keys = append(keys, capNorm)
		}
		slices.Sort(keys)
		if strings.TrimSpace(mf.Executable) == "" && len(keys) > 0 {
			primary = byCap[keys[0]]
		}
	}
	if strings.TrimSpace(mf.Executable) != "" {
		resolved, valid := resolveLocalExecutable(pluginDir, mf.Executable)
		if !valid {
			return "", nil, false, false
		}
		primary = resolved
	}
	if primary == "" {
		return "", nil, false, false
	}
	allExist = isRegularFile(primary)
	for _, p := range byCap {
		if !isRegularFile(p) {
			allExist = false
			break
		}
	}
	return primary, byCap, allExist, true
}

func (m *Manager) scanLocalPlugins(disabled map[string]bool) []LocalPlugin {
	pluginDir := m.LocalPluginDir()
	seen := map[string]bool{}
	found := []LocalPlugin{}

	if entries, err := os.ReadDir(pluginDir); err == nil {
		for _, entry := range entries {
			if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
				continue
			}
			subDir := filepath.Join(pluginDir, entry.Name())
			manifestPath := filepath.Join(subDir, "plugin.json")
			info, err := os.Stat(manifestPath)
			if err != nil || !info.Mode().IsRegular() || info.Size() > maxManifest {
				continue
			}
			raw, err := os.ReadFile(manifestPath)
			if err != nil {
				continue
			}
			var mf LocalManifest
			if err := json.Unmarshal(raw, &mf); err != nil {
				continue
			}
			id := strings.TrimSpace(mf.ID)
			if !localIDPattern.MatchString(id) || reservedLocalIDs[strings.ToLower(id)] || seen[id] {
				continue
			}
			execPath, byCap, allExist, ok := resolveManifestExecutables(subDir, mf)
			if !ok {
				continue
			}
			caps := normalizeCapabilities(mf.Capabilities)
			if len(caps) == 0 && len(byCap) > 0 {
				for c := range byCap {
					caps = append(caps, c)
				}
				slices.Sort(caps)
			}
			name := strings.TrimSpace(mf.Name)
			if name == "" {
				name = id
			}
			seen[id] = true
			found = append(found, LocalPlugin{
				ID:                    id,
				Name:                  name,
				Version:               strings.TrimSpace(mf.Version),
				Description:           strings.TrimSpace(mf.Description),
				Capabilities:          caps,
				Enabled:               !disabled[id],
				Source:                "manifest",
				ExecutableExists:      allExist,
				Author:                strings.TrimSpace(mf.Author),
				Homepage:              strings.TrimSpace(mf.Homepage),
				executablePath:        execPath,
				capabilityExecutables: byCap,
			})
		}
	}

	slices.SortFunc(found, func(a, b LocalPlugin) int {
		return strings.Compare(a.ID, b.ID)
	})
	return found
}

func cloneLocalPlugins(src []LocalPlugin) []LocalPlugin {
	out := make([]LocalPlugin, len(src))
	for i, p := range src {
		p.Capabilities = slices.Clone(p.Capabilities)
		if p.Capabilities == nil {
			p.Capabilities = []string{}
		}
		out[i] = p
	}
	return out
}

func (m *Manager) RescanLocal(ctx context.Context) (LocalListResponse, error) {
	disabled, err := m.loadLocalDisabled(ctx)
	if err != nil {
		return LocalListResponse{}, err
	}
	scanned := m.scanLocalPlugins(disabled)
	m.localMu.Lock()
	m.localPlugins = scanned
	m.localScannedAt = time.Now()
	m.localMu.Unlock()
	return LocalListResponse{
		PluginDir: m.LocalPluginDir(),
		Plugins:   cloneLocalPlugins(scanned),
	}, nil
}

func (m *Manager) SetLocalEnabled(ctx context.Context, id string, enabled bool) (LocalPlugin, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return LocalPlugin{}, ErrLocalPluginNotFound
	}
	disabled, err := m.loadLocalDisabled(ctx)
	if err != nil {
		return LocalPlugin{}, err
	}
	scanned := m.scanLocalPlugins(disabled)
	idx := -1
	for i := range scanned {
		if scanned[i].ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		return LocalPlugin{}, ErrLocalPluginNotFound
	}
	if enabled {
		delete(disabled, id)
	} else {
		disabled[id] = true
	}
	if err := m.saveLocalDisabled(ctx, disabled); err != nil {
		return LocalPlugin{}, err
	}
	scanned[idx].Enabled = enabled
	m.localMu.Lock()
	m.localPlugins = scanned
	m.localScannedAt = time.Now()
	m.localMu.Unlock()
	out := scanned[idx]
	out.Capabilities = slices.Clone(out.Capabilities)
	return out, nil
}

// ResolveExecutable returns the executable path of the first enabled local plugin providing capability.
func (m *Manager) ResolveExecutable(capability string) (string, bool) {
	capNorm := strings.ToLower(strings.TrimSpace(capability))
	if capNorm == "" {
		return "", false
	}
	m.localMu.Lock()
	stale := m.localScannedAt.IsZero() || time.Since(m.localScannedAt) >= localScanTTL
	list := m.localPlugins
	m.localMu.Unlock()
	if stale {
		if res, err := m.RescanLocal(context.Background()); err == nil {
			list = res.Plugins
		}
	}
	for _, p := range list {
		if p.Enabled && slices.Contains(p.Capabilities, capNorm) {
			if p.capabilityExecutables != nil {
				if capPath, ok := p.capabilityExecutables[capNorm]; ok && isRegularFile(capPath) {
					return capPath, true
				}
			}
			if p.ExecutableExists && p.executablePath != "" && isRegularFile(p.executablePath) {
				return p.executablePath, true
			}
		}
	}
	return "", false
}
