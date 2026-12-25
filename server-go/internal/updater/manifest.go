package updater

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"

	"holdexar/hostkit"
)

// UpdateURLFromEnv 显式更新源仅认回环地址；仅选择运输通道，不免除验签。
func UpdateURLFromEnv() string {
	raw := strings.TrimRight(strings.TrimSpace(os.Getenv("HOLDEXAR_UPDATE_URL")), "/")
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	switch strings.ToLower(u.Hostname()) {
	case "127.0.0.1", "localhost", "::1":
		return raw
	}
	return ""
}

func manifestURL(mirror, asset string) string {
	if base := UpdateURLFromEnv(); base != "" {
		return base + "/" + asset
	}
	return mirror + "https://github.com/" + GitHubRepo + "/releases/download/" + ManifestTag + "/" + asset
}

// fetchManifest 并发请求镜像链并按镜像优先级取首个验签通过的清单；显式本地源仍须验签。
func fetchManifest(client *http.Client) map[string]any {
	return fetchManifestAssetCtx(context.Background(), client, ManifestAsset)
}

func fetchManifestCtx(ctx context.Context, client *http.Client) map[string]any {
	return fetchManifestAssetCtx(ctx, client, ManifestAsset)
}

func fetchManifestAssetCtx(ctx context.Context, client *http.Client, asset string) map[string]any {
	if base := UpdateURLFromEnv(); base != "" {
		data, err := getJSONCtx(ctx, client, base+"/"+asset)
		if err == nil && stringOf(data["version"]) != "" {
			if ok, _ := hostkit.CheckManifestTrusted(data); ok {
				return data
			}
		}
		return nil
	}
	list := MirrorList()
	results := make([]map[string]any, len(list))
	var wg sync.WaitGroup
	for i, mirror := range list {
		wg.Go(func() {
			data, err := getJSONCtx(ctx, client, manifestURL(mirror, asset))
			if err != nil {
				return
			}
			if stringOf(data["version"]) == "" {
				return
			}
			if ok, _ := hostkit.CheckManifestTrusted(data); !ok {
				return
			}
			results[i] = data
		})
	}
	wg.Wait()
	for _, data := range results {
		if data != nil {
			return data
		}
	}
	return nil
}

// resolveManifestCtx 按通道拉取并择优签名清单；开启测试版通道时并发拉取稳定与测试清单并取版本更高者（同版本优先稳定版）。
func resolveManifestCtx(ctx context.Context, client *http.Client, includeBeta bool) (map[string]any, string) {
	if !includeBeta {
		data := fetchManifestAssetCtx(ctx, client, ManifestAsset)
		if data == nil {
			return nil, ""
		}
		return data, "stable"
	}
	var stable, beta map[string]any
	var wg sync.WaitGroup
	wg.Go(func() { stable = fetchManifestAssetCtx(ctx, client, ManifestAsset) })
	wg.Go(func() { beta = fetchManifestAssetCtx(ctx, client, BetaManifestAsset) })
	wg.Wait()
	if stable == nil && beta == nil {
		return nil, ""
	}
	if beta == nil {
		ch := "stable"
		if isPrerelease(stringOf(stable["version"])) {
			ch = "beta"
		}
		return stable, ch
	}
	if stable == nil {
		return beta, "beta"
	}
	betaVer := hostkit.VersionFromTag(stringOf(beta["version"]))
	stableVer := hostkit.VersionFromTag(stringOf(stable["version"]))
	if versionGT(betaVer, stableVer) {
		return beta, "beta"
	}
	ch := "stable"
	if isPrerelease(stableVer) {
		ch = "beta"
	}
	return stable, ch
}

func getJSONCtx(ctx context.Context, client *http.Client, rawURL string) (map[string]any, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var data map[string]any
	if err := decoder.Decode(&data); err != nil || data == nil {
		return nil, fmt.Errorf("响应不是 JSON")
	}
	return data, nil
}

func checkViaAPI(client *http.Client, currentVersion string) map[string]any {
	resp, err := client.Get("https://api.github.com/repos/" + GitHubRepo + "/releases/latest")
	if err != nil {
		return map[string]any{"available": false, "reason": "network", "error": clip(err.Error(), 200)}
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return map[string]any{"available": false, "reason": "no_releases"}
	}
	if resp.StatusCode != http.StatusOK {
		return map[string]any{"available": false, "reason": "network", "error": fmt.Sprintf("HTTP %d", resp.StatusCode)}
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var release map[string]any
	if err := decoder.Decode(&release); err != nil || release == nil {
		return map[string]any{"available": false, "reason": "network", "error": "响应不是 JSON"}
	}
	tag := stringOf(release["tag_name"])
	latest := hostkit.VersionFromTag(tag)
	assets, _ := release["assets"].([]any)
	asset := pickAsset(assets, "")
	if tag == "" || latest == "" || asset == nil {
		return map[string]any{"available": false, "reason": "no_asset"}
	}
	// API 兜底必须要求资产含 sha256 digest，缺失即拒报可用更新（fail-closed）。
	digest := stringOf(asset["digest"])
	if !strings.HasPrefix(digest, "sha256:") {
		return map[string]any{"available": false, "reason": "bad_manifest", "error": "发布资产缺少校验值"}
	}
	body, _ := release["body"].(string)
	published, _ := release["published_at"].(string)
	size := 0
	if number, ok := asset["size"].(json.Number); ok {
		fmt.Sscanf(number.String(), "%d", &size)
	}
	return map[string]any{
		"available":     versionGT(latest, hostkit.VersionFromTag(currentVersion)),
		"current":       currentVersion,
		"latest":        latest,
		"tag":           tag,
		"notes":         plainNotes(body),
		"sizeBytes":     size,
		"sha256":        strings.SplitN(digest, ":", 2)[1],
		"asset":         stringOf(asset["name"]),
		"publishedAt":   published,
		"source":        "api",
		"is_prerelease": false,
		"channel":       "stable",
	}
}

func clip(text string, limit int) string {
	if limit <= 0 {
		return ""
	}
	runes := []rune(text)
	if len(runes) > limit {
		return string(runes[:limit])
	}
	return text
}
