package games

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	coverMaxEntries = 300
	coverMaxBytes   = 4 << 20
	coverSourceMax  = 600
	coverDirectWait = 3500 * time.Millisecond
	coverProxyWait  = 4000 * time.Millisecond
	coverFailTTL    = 120 * time.Second
)

var coverFallbackFormats = []string{
	"https://shared.akamai.steamstatic.com/store_item_assets/steam/apps/%d/header.jpg",
	"https://shared.akamai.steamstatic.com/store_item_assets/steam/apps/%d/header_schinese.jpg",
}

type coverEntry struct {
	at    time.Time
	ctype string
	data  []byte
}

// allowedCoverSource 仅允许榜单来源站的图片地址作为代理首选来源。
func allowedCoverSource(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > coverSourceMax || !strings.HasPrefix(raw, "https://") {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	host := strings.ToLower(u.Hostname())
	for _, domain := range []string{"steamstatic.com", "eccdnx.com", "steamcici.com"} {
		if host == domain || strings.HasSuffix(host, "."+domain) {
			return raw
		}
	}
	return ""
}

func coverImageKind(body []byte) string {
	if len(body) < 4 {
		return ""
	}
	switch {
	case body[0] == 0xFF && body[1] == 0xD8:
		return "image/jpeg"
	case body[0] == 0x89 && body[1] == 'P' && body[2] == 'N' && body[3] == 'G':
		return "image/png"
	case body[0] == 'G' && body[1] == 'I' && body[2] == 'F':
		return "image/gif"
	case len(body) >= 12 && string(body[:4]) == "RIFF" && string(body[8:12]) == "WEBP":
		return "image/webp"
	}
	return ""
}

// handleCover 同源封面出口：优先取来源封面地址，失败或缺失时回退本站抓取的封面，由服务端下载并缓存。
func (h *handler) handleCover(w http.ResponseWriter, r *http.Request) {
	appid, err := parseAppID(r.URL.Query().Get("appid"))
	if err != nil || appid <= 0 {
		http.NotFound(w, r)
		return
	}
	entry, ok := h.cdk.cover(r.Context(), appid, r.URL.Query().Get("src"))
	if !ok {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", entry.ctype)
	w.Header().Set("Cache-Control", "public, max-age=86400")
	_, _ = w.Write(entry.data)
}

func (f *cdkFetcher) cover(ctx context.Context, appid int64, src string) (coverEntry, bool) {
	f.mu.Lock()
	if entry, ok := f.covers[appid]; ok {
		f.mu.Unlock()
		return entry, true
	}
	if at, ok := f.coverFails[appid]; ok && time.Since(at) < coverFailTTL {
		f.mu.Unlock()
		return coverEntry{}, false
	}
	if wait, ok := f.coverLoads[appid]; ok {
		f.mu.Unlock()
		select {
		case <-wait:
		case <-ctx.Done():
			return coverEntry{}, false
		}
		f.mu.Lock()
		entry, ok := f.covers[appid]
		f.mu.Unlock()
		return entry, ok
	}
	done := make(chan struct{})
	f.coverLoads[appid] = done
	f.mu.Unlock()

	entry, ok := f.fetchCover(ctx, appid, src)
	f.mu.Lock()
	delete(f.coverLoads, appid)
	if ok {
		if len(f.covers) >= coverMaxEntries {
			for k := range f.covers {
				delete(f.covers, k)
				break
			}
		}
		f.covers[appid] = entry
		delete(f.coverFails, appid)
	} else {
		f.coverFails[appid] = time.Now()
	}
	f.mu.Unlock()
	close(done)
	return entry, ok
}

func (f *cdkFetcher) fetchCover(ctx context.Context, appid int64, src string) (coverEntry, bool) {
	urls := make([]string, 0, len(coverFallbackFormats)+2)
	if source := allowedCoverSource(src); source != "" {
		urls = append(urls, source)
	}
	if f.db != nil {
		var header string
		if err := f.db.QueryRowContext(ctx, `SELECT COALESCE(header_image,'') FROM games WHERE appid=?`, appid).Scan(&header); err == nil {
			if u := httpImageURL(header); u != "" {
				urls = append(urls, u)
			}
		}
	}
	for _, format := range coverFallbackFormats {
		urls = append(urls, fmt.Sprintf(format, appid))
	}
	if len(urls) == 0 {
		return coverEntry{}, false
	}
	if entry, ok := f.fetchCoverCandidates(ctx, urls, "", coverDirectWait); ok {
		return entry, true
	}
	if proxyURL := f.proxyURL(ctx); proxyURL != "" {
		if entry, ok := f.fetchCoverCandidates(ctx, urls, proxyURL, coverProxyWait); ok {
			return entry, true
		}
	}
	return coverEntry{}, false
}

// fetchCoverCandidates 并行尝试所有候选地址，取最先返回的合法图片。
func (f *cdkFetcher) fetchCoverCandidates(ctx context.Context, urls []string, proxyURL string, wait time.Duration) (coverEntry, bool) {
	type result struct {
		entry coverEntry
	}
	ch := make(chan result, len(urls))
	var wg sync.WaitGroup
	cctx, cancel := context.WithCancel(ctx)
	defer cancel()
	for _, raw := range urls {
		wg.Add(1)
		go func(target string) {
			defer wg.Done()
			tctx, tcancel := context.WithTimeout(cctx, wait)
			defer tcancel()
			body, err := f.httpGet(tctx, target, proxyURL, "https://store.steampowered.com/")
			if err != nil || len(body) > coverMaxBytes {
				return
			}
			ctype := coverImageKind(body)
			if ctype == "" {
				return
			}
			select {
			case ch <- result{coverEntry{at: time.Now(), ctype: ctype, data: body}}:
			case <-cctx.Done():
			}
		}(raw)
	}
	go func() {
		wg.Wait()
		close(ch)
	}()
	first, ok := <-ch
	if !ok {
		return coverEntry{}, false
	}
	cancel()
	return first.entry, true
}
