package plugins

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"holdexar/hostkit"
	"holdexar/server-go/internal/settings"
)

const (
	localSourcesKey       = "plugins.local_sources"
	githubPluginTopic     = "holdexar-plugin"
	defaultGitHubAPIBase  = "https://api.github.com"
	maxCatalogURLs        = 32
	maxDiscoverQueryRunes = 80
	maxCatalogBodyBytes   = 1 << 20   // 1 MB
	maxSHA256SumsBytes    = 64 << 10  // 64 KB
	maxRemoteZipBytes     = 64 << 20  // 64 MB
	maxRemoteZipFiles     = 1024
	maxRemoteZipUncomp    = 256 << 20 // 256 MB
	catalogFetchTimeout   = 10 * time.Second
	remoteZipFetchTimeout = 60 * time.Second
)

var (
	ErrLocalPluginNotRemovable = errors.New("only manifest-installed local plugins can be uninstalled")
	remoteInstallIDPattern     = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
	githubRepoPattern          = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)
	githubAtomTagPattern       = regexp.MustCompile(`/releases/tag/([^"<>\s]+)`)
	githubExpandedAssetPattern = regexp.MustCompile(`href="(/[^"/]+/[^"/]+/releases/download/[^"]+)"`)
)

type LocalSourcesConfig struct {
	CatalogURLs        []string `json:"catalog_urls"`
	GitHubTopicEnabled bool     `json:"github_topic_enabled"`
}

type LocalSourcesResponse struct {
	CatalogURLs        []string `json:"catalog_urls"`
	GitHubTopicEnabled bool     `json:"github_topic_enabled"`
	Topic              string   `json:"topic"`
}

type RemoteCatalogFile struct {
	APIVersion int                  `json:"apiVersion"`
	UpdatedAt  string               `json:"updatedAt,omitempty"`
	Plugins    []RemoteCatalogEntry `json:"plugins"`
}

type RemoteCatalogEntry struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Version      string   `json:"version"`
	Prerelease   bool     `json:"prerelease"`
	Description  string   `json:"description"`
	Capabilities []string `json:"capabilities"`
	Homepage     string   `json:"homepage,omitempty"`
	DownloadURL  string   `json:"downloadUrl"`
	SHA256       string   `json:"sha256"`
}

type DiscoveredCatalogPlugin struct {
	ID               string   `json:"id"`
	Name             string   `json:"name"`
	Version          string   `json:"version"`
	Prerelease       bool     `json:"prerelease"`
	Description      string   `json:"description"`
	Capabilities     []string `json:"capabilities"`
	Homepage         string   `json:"homepage,omitempty"`
	DownloadURL      string   `json:"downloadUrl"`
	SHA256           string   `json:"sha256"`
	SourceURL        string   `json:"source_url"`
	Installed        bool     `json:"installed"`
	InstalledVersion string   `json:"installed_version,omitempty"`
}

type DiscoveredTopicRepo struct {
	FullName        string `json:"full_name"`
	Name            string `json:"name"`
	Description     string `json:"description"`
	HTMLURL         string `json:"html_url"`
	StargazersCount int    `json:"stargazers_count"`
	UpdatedAt       string `json:"updated_at"`
	Installed       bool   `json:"installed"`
}

type DiscoveryError struct {
	Source  string `json:"source"`
	Message string `json:"message"`
}

type LocalDiscoverResult struct {
	CatalogPlugins []DiscoveredCatalogPlugin `json:"catalog_plugins"`
	TopicRepos     []DiscoveredTopicRepo     `json:"topic_repos"`
	Errors         []DiscoveryError          `json:"errors"`
}

type RemoteInstallRequest struct {
	ID          string `json:"id"`
	DownloadURL string `json:"download_url"`
	SHA256      string `json:"sha256"`
}

type GitHubInstallRequest struct {
	Repo string `json:"repo"`
}

func isLoopbackHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	return h == "127.0.0.1" || h == "::1" || h == "localhost"
}

func validateRemoteSourceURL(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || len(trimmed) > 4096 {
		return "", errors.New("plugin source URL is invalid")
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Fragment != "" || u.Opaque != "" {
		return "", errors.New("plugin source URL is invalid")
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		return trimmed, nil
	case "http":
		if isLoopbackHost(u.Hostname()) {
			return trimmed, nil
		}
		return "", errors.New("plugin source URL must use https://")
	default:
		return "", errors.New("plugin source URL must use https://")
	}
}

func loopbackGitHubAPIBaseFromEnv() string {
	envBase := strings.TrimSpace(os.Getenv("HOLDEXAR_GITHUB_API_BASE"))
	if envBase == "" {
		return ""
	}
	if u, err := url.Parse(envBase); err == nil && u.User == nil && u.Fragment == "" && u.Opaque == "" &&
		(strings.EqualFold(u.Scheme, "http") || strings.EqualFold(u.Scheme, "https")) &&
		isLoopbackHost(u.Hostname()) {
		return strings.TrimRight(envBase, "/")
	}
	return ""
}

func (m *Manager) getRemoteClient(timeout time.Duration) *http.Client {
	if m.remoteClient != nil {
		return m.remoteClient
	}
	allowLoopback := loopbackGitHubAPIBaseFromEnv() != ""
	transport := &http.Transport{
		Proxy:                 nil,
		TLSHandshakeTimeout:   8 * time.Second,
		ResponseHeaderTimeout: 10 * time.Second,
		DisableKeepAlives:     true,
		DialContext:           safeDialContext(allowLoopback),
	}
	return &http.Client{
		Timeout:   timeout,
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return errors.New("too many redirects")
			}
			if _, err := validateRemoteSourceURL(req.URL.String()); err != nil {
				return err
			}
			return nil
		},
	}
}

func (m *Manager) resolveGitHubAPIBase() string {
	if base := strings.TrimSpace(m.githubAPIBase); base != "" {
		return strings.TrimRight(base, "/")
	}
	if envBase := loopbackGitHubAPIBaseFromEnv(); envBase != "" {
		return envBase
	}
	return defaultGitHubAPIBase
}

func normalizeDiscoverQuery(raw string) string {
	q := strings.TrimSpace(raw)
	if runes := []rune(q); len(runes) > maxDiscoverQueryRunes {
		return string(runes[:maxDiscoverQueryRunes])
	}
	return q
}

func matchesCatalogQuery(p DiscoveredCatalogPlugin, qLower string) bool {
	if qLower == "" {
		return true
	}
	if strings.Contains(strings.ToLower(p.ID), qLower) ||
		strings.Contains(strings.ToLower(p.Name), qLower) ||
		strings.Contains(strings.ToLower(p.Description), qLower) {
		return true
	}
	for _, capName := range p.Capabilities {
		if strings.Contains(strings.ToLower(capName), qLower) {
			return true
		}
	}
	return false
}

func normalizeCompareURL(raw string) string {
	return strings.TrimRight(strings.ToLower(strings.TrimSpace(raw)), "/")
}

func (m *Manager) GetLocalSources(ctx context.Context) (LocalSourcesResponse, error) {
	cfg := LocalSourcesConfig{
		CatalogURLs:        []string{},
		GitHubTopicEnabled: true,
	}
	if m.db != nil {
		var raw string
		err := m.db.QueryRowContext(ctx, `SELECT value_json FROM app_settings WHERE key=?`, localSourcesKey).Scan(&raw)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return LocalSourcesResponse{}, err
		}
		if err == nil && strings.TrimSpace(raw) != "" {
			_ = json.Unmarshal([]byte(raw), &cfg)
		}
	} else {
		raw, err := os.ReadFile(filepath.Join(m.LocalPluginDir(), "sources.json"))
		if err != nil && !os.IsNotExist(err) {
			return LocalSourcesResponse{}, err
		}
		if err == nil {
			_ = json.Unmarshal(raw, &cfg)
		}
	}
	if cfg.CatalogURLs == nil {
		cfg.CatalogURLs = []string{}
	}
	return LocalSourcesResponse{
		CatalogURLs:        cfg.CatalogURLs,
		GitHubTopicEnabled: cfg.GitHubTopicEnabled,
		Topic:              githubPluginTopic,
	}, nil
}

func (m *Manager) SaveLocalSources(ctx context.Context, input LocalSourcesConfig) (LocalSourcesResponse, error) {
	if len(input.CatalogURLs) > maxCatalogURLs {
		return LocalSourcesResponse{}, fmt.Errorf("at most %d catalog URLs are allowed", maxCatalogURLs)
	}
	cleaned := make([]string, 0, len(input.CatalogURLs))
	seen := map[string]bool{}
	for _, raw := range input.CatalogURLs {
		valid, err := validateRemoteSourceURL(raw)
		if err != nil {
			return LocalSourcesResponse{}, fmt.Errorf("invalid catalog URL %q: %w", raw, err)
		}
		if seen[valid] {
			continue
		}
		seen[valid] = true
		cleaned = append(cleaned, valid)
	}
	cfg := LocalSourcesConfig{
		CatalogURLs:        cleaned,
		GitHubTopicEnabled: input.GitHubTopicEnabled,
	}
	if m.gate != nil {
		if err := settings.SetValues(ctx, m.gate, m.options.Settings, map[string]any{localSourcesKey: cfg}); err != nil {
			return LocalSourcesResponse{}, err
		}
	} else {
		dir := m.LocalPluginDir()
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return LocalSourcesResponse{}, err
		}
		raw, err := json.MarshalIndent(cfg, "", "  ")
		if err != nil {
			return LocalSourcesResponse{}, err
		}
		if err := hostkit.AtomicWriteFile(filepath.Join(dir, "sources.json"), raw, 0o644); err != nil {
			return LocalSourcesResponse{}, err
		}
	}
	return LocalSourcesResponse{
		CatalogURLs:        cfg.CatalogURLs,
		GitHubTopicEnabled: cfg.GitHubTopicEnabled,
		Topic:              githubPluginTopic,
	}, nil
}

func (m *Manager) DiscoverLocal(ctx context.Context, query string, forceGitHub bool) (LocalDiscoverResult, error) {
	out := LocalDiscoverResult{
		CatalogPlugins: []DiscoveredCatalogPlugin{},
		TopicRepos:     []DiscoveredTopicRepo{},
		Errors:         []DiscoveryError{},
	}
	sources, err := m.GetLocalSources(ctx)
	if err != nil {
		return out, err
	}
	q := normalizeDiscoverQuery(query)
	qLower := strings.ToLower(q)
	runGitHub := sources.GitHubTopicEnabled || forceGitHub
	if len(sources.CatalogURLs) == 0 && !runGitHub {
		return out, nil
	}

	installedVersions := map[string]string{}
	installedIDsLower := map[string]bool{}
	installedHomepages := map[string]bool{}
	if local, err := m.RescanLocal(ctx); err == nil {
		for _, p := range local.Plugins {
			installedVersions[p.ID] = p.Version
			installedIDsLower[strings.ToLower(strings.TrimSpace(p.ID))] = true
			if hp := normalizeCompareURL(p.Homepage); hp != "" {
				installedHomepages[hp] = true
			}
		}
	}

	client := m.getRemoteClient(catalogFetchTimeout)

	for _, srcURL := range sources.CatalogURLs {
		validURL, err := validateRemoteSourceURL(srcURL)
		if err != nil {
			out.Errors = append(out.Errors, DiscoveryError{Source: srcURL, Message: err.Error()})
			continue
		}
		body, err := fetchBoundedJSON(ctx, client, validURL, maxCatalogBodyBytes, nil)
		if err != nil {
			out.Errors = append(out.Errors, DiscoveryError{Source: srcURL, Message: err.Error()})
			continue
		}
		var file RemoteCatalogFile
		if err := json.Unmarshal(body, &file); err != nil {
			out.Errors = append(out.Errors, DiscoveryError{Source: srcURL, Message: "invalid catalog JSON"})
			continue
		}
		for _, entry := range file.Plugins {
			id := strings.TrimSpace(entry.ID)
			if id == "" {
				continue
			}
			installedVer, installed := installedVersions[id]
			name := strings.TrimSpace(entry.Name)
			if name == "" {
				name = id
			}
			item := DiscoveredCatalogPlugin{
				ID:               id,
				Name:             name,
				Version:          strings.TrimSpace(entry.Version),
				Prerelease:       entry.Prerelease,
				Description:      strings.TrimSpace(entry.Description),
				Capabilities:     normalizeCapabilities(entry.Capabilities),
				Homepage:         strings.TrimSpace(entry.Homepage),
				DownloadURL:      strings.TrimSpace(entry.DownloadURL),
				SHA256:           strings.ToLower(strings.TrimSpace(entry.SHA256)),
				SourceURL:        srcURL,
				Installed:        installed,
				InstalledVersion: installedVer,
			}
			if !matchesCatalogQuery(item, qLower) {
				continue
			}
			out.CatalogPlugins = append(out.CatalogPlugins, item)
		}
	}

	if runGitHub {
		searchURL := m.githubSearchURL
		if searchURL == "" {
			searchQ := "topic:" + githubPluginTopic
			if q != "" {
				searchQ += " " + q
			}
			searchURL = m.resolveGitHubAPIBase() + "/search/repositories?q=" + url.QueryEscape(searchQ) + "&sort=updated&per_page=20"
		}
		headers := map[string]string{
			"Accept":     "application/vnd.github+json",
			"User-Agent": "Holdexar",
		}
		body, err := fetchBoundedJSON(ctx, client, searchURL, maxCatalogBodyBytes, headers)
		if err != nil {
			out.Errors = append(out.Errors, DiscoveryError{
				Source:  "github:topic:" + githubPluginTopic,
				Message: err.Error(),
			})
		} else {
			var ghResp struct {
				Items []struct {
					FullName        string `json:"full_name"`
					Name            string `json:"name"`
					Description     string `json:"description"`
					HTMLURL         string `json:"html_url"`
					StargazersCount int    `json:"stargazers_count"`
					UpdatedAt       string `json:"updated_at"`
				} `json:"items"`
			}
			if err := json.Unmarshal(body, &ghResp); err != nil {
				out.Errors = append(out.Errors, DiscoveryError{
					Source:  "github:topic:" + githubPluginTopic,
					Message: "invalid GitHub search response",
				})
			} else {
				for _, item := range ghResp.Items {
					repoInstalled := installedIDsLower[strings.ToLower(strings.TrimSpace(item.Name))]
					if !repoInstalled {
						if normHTML := normalizeCompareURL(item.HTMLURL); normHTML != "" && installedHomepages[normHTML] {
							repoInstalled = true
						}
					}
					out.TopicRepos = append(out.TopicRepos, DiscoveredTopicRepo{
						FullName:        item.FullName,
						Name:            item.Name,
						Description:     item.Description,
						HTMLURL:         item.HTMLURL,
						StargazersCount: item.StargazersCount,
						UpdatedAt:       item.UpdatedAt,
						Installed:       repoInstalled,
					})
				}
			}
		}
	}

	return out, nil
}

func fetchBoundedJSON(ctx context.Context, client *http.Client, targetURL string, limit int64, headers map[string]string) ([]byte, error) {
	reqCtx, cancel := context.WithTimeout(ctx, catalogFetchTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, errors.New("invalid request URL")
	}
	req.Header.Set("User-Agent", "Holdexar")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("request failed: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	if resp.ContentLength > limit {
		return nil, errors.New("response exceeds size limit")
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, errors.New("failed to read response")
	}
	if int64(len(data)) > limit {
		return nil, errors.New("response exceeds size limit")
	}
	return data, nil
}

func validateRemoteInstallID(id string) error {
	if !remoteInstallIDPattern.MatchString(id) || strings.Contains(id, "..") || strings.ContainsAny(id, `/\`) || reservedLocalIDs[strings.ToLower(id)] {
		return errors.New("invalid plugin id")
	}
	return nil
}

func (m *Manager) InstallRemoteLocal(ctx context.Context, input RemoteInstallRequest) (LocalPlugin, error) {
	id := strings.TrimSpace(input.ID)
	if err := validateRemoteInstallID(id); err != nil {
		return LocalPlugin{}, err
	}
	return m.installRemoteZip(ctx, id, "", input.DownloadURL, input.SHA256)
}

type ghReleaseAsset struct {
	Name               string `json:"name"`
	BrowserDownloadURL string `json:"browser_download_url"`
}

type ghRelease struct {
	TagName    string           `json:"tag_name"`
	Draft      bool             `json:"draft"`
	Prerelease bool             `json:"prerelease"`
	Assets     []ghReleaseAsset `json:"assets"`
}

func selectWindowsZipAsset(assets []ghReleaseAsset) (ghReleaseAsset, bool) {
	var best ghReleaseAsset
	bestScore := -1
	for _, a := range assets {
		name := strings.TrimSpace(a.Name)
		dl := strings.TrimSpace(a.BrowserDownloadURL)
		if dl == "" || !strings.HasSuffix(strings.ToLower(name), ".zip") {
			continue
		}
		lower := strings.ToLower(name)
		score := 0
		hasWin := strings.Contains(lower, "win")
		hasAMD64 := strings.Contains(lower, "amd64")
		if hasWin && hasAMD64 {
			score = 3
		} else if hasWin {
			score = 2
		} else if hasAMD64 {
			score = 1
		}
		if score > bestScore {
			best = a
			bestScore = score
		}
	}
	return best, bestScore >= 0
}

func parseSHA256Sums(content []byte, targetFilename string) string {
	target := strings.TrimSpace(targetFilename)
	if target == "" {
		return ""
	}
	var fallback string
	for _, rawLine := range strings.Split(string(content), "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		digest := strings.ToLower(fields[0])
		if len(digest) != 64 {
			continue
		}
		if _, err := hex.DecodeString(digest); err != nil {
			continue
		}
		name := strings.TrimPrefix(fields[1], "*")
		name = strings.TrimPrefix(name, "./")
		base := filepath.Base(strings.ReplaceAll(name, `\`, "/"))
		if base == target {
			return digest
		}
		if fallback == "" && strings.EqualFold(base, target) {
			fallback = digest
		}
	}
	return fallback
}

func (m *Manager) fetchGitHubReleaseAssetsFallback(ctx context.Context, client *http.Client, owner, name string) (*ghRelease, error) {
	atomURL := fmt.Sprintf("https://github.com/%s/%s/releases.atom", owner, name)
	atomBody, err := fetchBoundedJSON(ctx, client, atomURL, maxCatalogBodyBytes, map[string]string{"User-Agent": "Holdexar"})
	if err != nil {
		return nil, err
	}
	match := githubAtomTagPattern.FindSubmatch(atomBody)
	if len(match) < 2 {
		return nil, errors.New("no published release found for repository")
	}
	rawTag := string(match[1])
	tag, err := url.PathUnescape(rawTag)
	if err != nil || strings.TrimSpace(tag) == "" {
		return nil, errors.New("invalid release tag")
	}
	expandedURL := fmt.Sprintf("https://github.com/%s/%s/releases/expanded_assets/%s", owner, name, url.PathEscape(tag))
	expandedBody, err := fetchBoundedJSON(ctx, client, expandedURL, maxCatalogBodyBytes, map[string]string{"User-Agent": "Holdexar"})
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var assets []ghReleaseAsset
	for _, m := range githubExpandedAssetPattern.FindAllSubmatch(expandedBody, -1) {
		rel := string(m[1])
		if seen[rel] {
			continue
		}
		seen[rel] = true
		parts := strings.Split(rel, "/")
		fileName, _ := url.PathUnescape(parts[len(parts)-1])
		if fileName == "" {
			continue
		}
		assets = append(assets, ghReleaseAsset{
			Name:               fileName,
			BrowserDownloadURL: "https://github.com" + rel,
		})
	}
	return &ghRelease{TagName: tag, Assets: assets}, nil
}

func (m *Manager) InstallGitHubLocal(ctx context.Context, rawRepo string) (LocalPlugin, error) {
	repo := strings.TrimSpace(rawRepo)
	if !githubRepoPattern.MatchString(repo) {
		return LocalPlugin{}, errors.New("invalid GitHub repository format; expected owner/name")
	}
	parts := strings.SplitN(repo, "/", 2)
	owner, name := parts[0], parts[1]
	if owner == "." || owner == ".." || name == "." || name == ".." {
		return LocalPlugin{}, errors.New("invalid GitHub repository format; expected owner/name")
	}

	apiBase := m.resolveGitHubAPIBase()
	releasesURL := fmt.Sprintf("%s/repos/%s/%s/releases?per_page=5", apiBase, owner, name)
	client := m.getRemoteClient(catalogFetchTimeout)
	headers := map[string]string{
		"Accept":     "application/vnd.github+json",
		"User-Agent": "Holdexar",
	}
	var chosen *ghRelease
	body, err := fetchBoundedJSON(ctx, client, releasesURL, maxCatalogBodyBytes, headers)
	if err != nil {
		if apiBase == defaultGitHubAPIBase && (strings.Contains(err.Error(), "HTTP 403") || strings.Contains(err.Error(), "HTTP 429")) {
			fb, fbErr := m.fetchGitHubReleaseAssetsFallback(ctx, client, owner, name)
			if fbErr != nil {
				return LocalPlugin{}, fmt.Errorf("failed to fetch GitHub releases: %w", err)
			}
			chosen = fb
		} else {
			return LocalPlugin{}, fmt.Errorf("failed to fetch GitHub releases: %w", err)
		}
	} else {
		var releases []ghRelease
		if err := json.Unmarshal(body, &releases); err != nil {
			return LocalPlugin{}, errors.New("invalid GitHub releases response")
		}
		for i := range releases {
			if !releases[i].Draft {
				chosen = &releases[i]
				break
			}
		}
	}
	if chosen == nil {
		return LocalPlugin{}, errors.New("no published release found for repository")
	}

	zipAsset, ok := selectWindowsZipAsset(chosen.Assets)
	if !ok {
		return LocalPlugin{}, errors.New("latest release does not contain a .zip asset")
	}

	var expectedSHA string
	for _, a := range chosen.Assets {
		assetName := strings.TrimSpace(a.Name)
		if strings.EqualFold(assetName, "SHA256SUMS") || strings.EqualFold(assetName, "SHA256SUMS.txt") {
			sumsURL, err := validateRemoteSourceURL(a.BrowserDownloadURL)
			if err != nil {
				return LocalPlugin{}, fmt.Errorf("invalid SHA256SUMS asset URL: %w", err)
			}
			sumsBody, err := fetchBoundedJSON(ctx, client, sumsURL, maxSHA256SumsBytes, map[string]string{"User-Agent": "Holdexar"})
			if err != nil {
				return LocalPlugin{}, fmt.Errorf("failed to download SHA256SUMS: %w", err)
			}
			expectedSHA = parseSHA256Sums(sumsBody, zipAsset.Name)
			if expectedSHA == "" {
				return LocalPlugin{}, fmt.Errorf("SHA256SUMS does not contain a checksum for %s", zipAsset.Name)
			}
			break
		}
	}

	return m.installRemoteZip(ctx, "", strings.ToLower(name), zipAsset.BrowserDownloadURL, expectedSHA)
}

func (m *Manager) installRemoteZip(ctx context.Context, expectedID, fallbackID, rawDownloadURL, rawExpectedSHA string) (LocalPlugin, error) {
	downloadURL, err := validateRemoteSourceURL(rawDownloadURL)
	if err != nil {
		return LocalPlugin{}, err
	}
	expectedSHA := strings.ToLower(strings.TrimSpace(rawExpectedSHA))
	if expectedSHA != "" {
		if len(expectedSHA) != 64 {
			return LocalPlugin{}, errors.New("sha256 must be a 64-character hex digest")
		}
		if _, err := hex.DecodeString(expectedSHA); err != nil {
			return LocalPlugin{}, errors.New("sha256 must be a valid hex digest")
		}
	}

	pluginDir := m.LocalPluginDir()
	if err := os.MkdirAll(pluginDir, 0o755); err != nil {
		return LocalPlugin{}, err
	}

	tmpZip, err := os.CreateTemp(pluginDir, ".download-*.zip")
	if err != nil {
		return LocalPlugin{}, err
	}
	tmpZipPath := tmpZip.Name()
	defer os.Remove(tmpZipPath)

	actualSHA, err := m.downloadRemoteArchive(ctx, downloadURL, tmpZip)
	if closeErr := tmpZip.Close(); err == nil && closeErr != nil {
		err = closeErr
	}
	if err != nil {
		return LocalPlugin{}, err
	}
	if expectedSHA != "" && actualSHA != expectedSHA {
		return LocalPlugin{}, fmt.Errorf("sha256 mismatch: expected %s, got %s", expectedSHA, actualSHA)
	}

	extractDir, err := os.MkdirTemp(pluginDir, ".install-*")
	if err != nil {
		return LocalPlugin{}, err
	}
	moved := false
	defer func() {
		if !moved {
			_ = os.RemoveAll(extractDir)
		}
	}()

	if err := extractZipSafely(tmpZipPath, extractDir); err != nil {
		return LocalPlugin{}, err
	}

	id, err := resolveAndValidateExtractedPlugin(extractDir, expectedID, fallbackID)
	if err != nil {
		return LocalPlugin{}, err
	}

	targetDir := filepath.Join(pluginDir, id)
	if !hostkit.IsUnderPath(targetDir, pluginDir) || hostkit.SamePath(targetDir, pluginDir) {
		return LocalPlugin{}, errors.New("invalid plugin target directory")
	}

	m.localInstallMu.Lock()
	swapErr := atomicSwapDir(extractDir, targetDir, pluginDir)
	m.localInstallMu.Unlock()
	if swapErr != nil {
		return LocalPlugin{}, swapErr
	}
	moved = true

	res, err := m.RescanLocal(ctx)
	if err != nil {
		return LocalPlugin{}, err
	}
	for _, p := range res.Plugins {
		if p.ID == id {
			return p, nil
		}
	}
	return LocalPlugin{}, errors.New("installed plugin not found after rescan")
}

func (m *Manager) downloadRemoteArchive(ctx context.Context, downloadURL string, dst io.Writer) (string, error) {
	reqCtx, cancel := context.WithTimeout(ctx, remoteZipFetchTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, downloadURL, nil)
	if err != nil {
		return "", errors.New("invalid download URL")
	}
	req.Header.Set("User-Agent", "Holdexar")
	resp, err := m.getRemoteClient(remoteZipFetchTimeout).Do(req)
	if err != nil {
		return "", fmt.Errorf("download failed: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("download returned HTTP %d", resp.StatusCode)
	}
	if resp.ContentLength > maxRemoteZipBytes {
		return "", errors.New("plugin archive exceeds 64 MB limit")
	}
	hasher := sha256.New()
	written, err := io.Copy(io.MultiWriter(dst, hasher), io.LimitReader(resp.Body, maxRemoteZipBytes+1))
	if err != nil {
		return "", errors.New("download interrupted")
	}
	if written > maxRemoteZipBytes {
		return "", errors.New("plugin archive exceeds 64 MB limit")
	}
	return hex.EncodeToString(hasher.Sum(nil)), nil
}

func extractZipSafely(zipPath, extractDir string) error {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return errors.New("invalid zip archive")
	}
	defer zr.Close()
	if len(zr.File) == 0 {
		return errors.New("zip archive is empty")
	}
	if len(zr.File) > maxRemoteZipFiles {
		return errors.New("zip archive contains too many files")
	}
	var totalUncompressed int64
	for _, f := range zr.File {
		if f.Flags&1 != 0 {
			return errors.New("encrypted zip entries are not supported")
		}
		if f.Mode()&os.ModeSymlink != 0 {
			return errors.New("zip archive contains unsupported symlink")
		}
		rawName := f.Name
		if strings.HasPrefix(rawName, "/") || strings.HasPrefix(rawName, `\`) || filepath.VolumeName(rawName) != "" {
			return errors.New("zip entry escapes extraction directory")
		}
		slash := strings.ReplaceAll(rawName, `\`, "/")
		for _, seg := range strings.Split(slash, "/") {
			if seg == ".." {
				return errors.New("zip entry escapes extraction directory")
			}
		}
		cleaned := filepath.Clean(filepath.FromSlash(slash))
		if cleaned == "." {
			if f.FileInfo().IsDir() {
				continue
			}
			return errors.New("invalid zip entry path")
		}
		if filepath.IsAbs(cleaned) || cleaned == ".." || strings.HasPrefix(cleaned, ".."+string(filepath.Separator)) {
			return errors.New("zip entry escapes extraction directory")
		}
		dest := filepath.Join(extractDir, cleaned)
		if !hostkit.IsUnderPath(dest, extractDir) || hostkit.SamePath(dest, extractDir) {
			return errors.New("zip entry escapes extraction directory")
		}
		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(dest, 0o755); err != nil {
				return err
			}
			continue
		}
		if !f.Mode().IsRegular() {
			return errors.New("zip archive contains unsupported file type")
		}
		if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
			return err
		}
		rc, err := f.Open()
		if err != nil {
			return errors.New("failed to read zip entry")
		}
		mode := f.Mode().Perm()
		if mode == 0 {
			mode = 0o644
		}
		out, err := os.OpenFile(dest, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
		if err != nil {
			rc.Close()
			return err
		}
		remaining := maxRemoteZipUncomp - totalUncompressed
		n, copyErr := io.Copy(out, io.LimitReader(rc, remaining+1))
		closeOutErr := out.Close()
		rc.Close()
		if copyErr != nil {
			return copyErr
		}
		if closeOutErr != nil {
			return closeOutErr
		}
		totalUncompressed += n
		if totalUncompressed > maxRemoteZipUncomp {
			return errors.New("extracted plugin exceeds size limit")
		}
	}
	return nil
}

func resolveAndValidateExtractedPlugin(extractDir, expectedID, fallbackID string) (string, error) {
	manifestPath := filepath.Join(extractDir, "plugin.json")
	info, err := os.Stat(manifestPath)
	if err != nil || !info.Mode().IsRegular() {
		return "", errors.New("plugin archive must contain plugin.json at root")
	}
	if info.Size() > maxManifest {
		return "", errors.New("plugin.json is too large")
	}
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		return "", errors.New("failed to read plugin.json")
	}
	var mf LocalManifest
	if err := json.Unmarshal(raw, &mf); err != nil {
		return "", errors.New("invalid plugin.json")
	}
	mfID := strings.TrimSpace(mf.ID)
	resolvedID := mfID
	if expectedID != "" {
		if mfID != expectedID {
			return "", fmt.Errorf("plugin.json id %q does not match requested id %q", mfID, expectedID)
		}
	} else {
		if resolvedID == "" {
			resolvedID = strings.TrimSpace(fallbackID)
		}
		if err := validateRemoteInstallID(resolvedID); err != nil {
			return "", err
		}
		if mfID == "" {
			mf.ID = resolvedID
			updated, err := json.MarshalIndent(mf, "", "  ")
			if err != nil {
				return "", err
			}
			if err := hostkit.AtomicWriteFile(manifestPath, updated, 0o644); err != nil {
				return "", err
			}
		}
	}
	_, _, allExist, ok := resolveManifestExecutables(extractDir, mf)
	if !ok {
		return "", errors.New("plugin.json executable path is invalid")
	}
	if !allExist {
		return "", errors.New("plugin executable not found in archive")
	}
	return resolvedID, nil
}

func atomicSwapDir(srcDir, targetDir, parentDir string) error {
	var backupDir string
	if _, err := os.Stat(targetDir); err == nil {
		tmp, err := os.MkdirTemp(parentDir, ".backup-*")
		if err != nil {
			return err
		}
		_ = os.RemoveAll(tmp)
		backupDir = tmp
		if err := os.Rename(targetDir, backupDir); err != nil {
			return err
		}
	}
	if err := os.Rename(srcDir, targetDir); err != nil {
		if backupDir != "" {
			_ = os.Rename(backupDir, targetDir)
		}
		return err
	}
	if backupDir != "" {
		_ = os.RemoveAll(backupDir)
	}
	return nil
}

func (m *Manager) UninstallLocal(ctx context.Context, id string) error {
	id = strings.TrimSpace(id)
	if id == "" || !localIDPattern.MatchString(id) || strings.Contains(id, "..") || strings.ContainsAny(id, `/\`) || reservedLocalIDs[strings.ToLower(id)] {
		return errors.New("invalid plugin id")
	}
	pluginDir := m.LocalPluginDir()
	var targetDir string

	m.localInstallMu.Lock()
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
			if strings.TrimSpace(mf.ID) == id {
				targetDir = subDir
				break
			}
		}
	}
	if targetDir == "" {
		m.localInstallMu.Unlock()
		// Refuse uninstalling legacy binaries rather than silently falling through.
		if disabled, err := m.loadLocalDisabled(ctx); err == nil {
			for _, p := range m.scanLocalPlugins(disabled) {
				if p.ID == id && p.Source == "legacy" {
					return ErrLocalPluginNotRemovable
				}
			}
		}
		return ErrLocalPluginNotFound
	}
	if !hostkit.IsUnderPath(targetDir, pluginDir) || hostkit.SamePath(targetDir, pluginDir) {
		m.localInstallMu.Unlock()
		return errors.New("invalid plugin target directory")
	}
	rmErr := os.RemoveAll(targetDir)
	m.localInstallMu.Unlock()
	if rmErr != nil {
		return rmErr
	}

	if disabled, err := m.loadLocalDisabled(ctx); err == nil && disabled[id] {
		delete(disabled, id)
		if err := m.saveLocalDisabled(ctx, disabled); err != nil {
			return err
		}
	}
	_, err := m.RescanLocal(ctx)
	return err
}
