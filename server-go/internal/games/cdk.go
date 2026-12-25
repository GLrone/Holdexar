package games

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"holdexar/server-go/internal/httpx"
)

var (
	cdkSteampyURL       = "https://steampy.com/xboot/common/plugIn/getGame"
	cdkSteampyGameURL   = "https://steampy.com/game/%d"
	cdkSteampyDetailURL = "https://steampy.com/cdkDetail?name=cn&gameId=%s"
	cdkCiciURL          = "https://steamcici.com/prod-api/user/system/shopGame/list"
	cdkCiciHomeURL      = "https://www.steamcici.com/"
)

const (
	cdkTimeout      = 15 * time.Second
	cdkTTL          = 300 * time.Second
	cdkErrorTTL     = 60 * time.Second
	cdkCacheMax     = 512
	cdkMaxBodyBytes = 4 << 20
)

var cdkBodyLimit int64 = cdkMaxBodyBytes

type cdkPlatformResult struct {
	Listed bool    `json:"listed"`
	Price  *string `json:"price"`
	URL    string  `json:"url"`
	Error  string  `json:"error,omitempty"`
	Stock  *int64  `json:"stock,omitempty"`
}

type cdkResult struct {
	AppID     int64             `json:"appid"`
	SubID     *int64            `json:"subId"`
	Steampy   cdkPlatformResult `json:"steampy"`
	Steamcici cdkPlatformResult `json:"steamcici"`
}

type cdkCacheKey struct {
	appid int64
	sub   int64
	cici  bool
}

type cdkEntry struct {
	at, stockAt, failedAt time.Time
	data                  cdkPlatformResult
}

type cdkFetcher struct {
	db     *sql.DB
	proxy  func(context.Context) (string, error)
	client *http.Client

	mu         sync.Mutex
	cache      map[cdkCacheKey]cdkEntry
	order      []cdkCacheKey
	refreshing map[cdkCacheKey]chan struct{}
	pages      map[int]marketIndex
	boards     map[string]boardSnapshot
	covers     map[int64]coverEntry
	coverFails map[int64]time.Time
	coverLoads map[int64]chan struct{}
}

func newCDKFetcher(db *sql.DB, proxy func(context.Context) (string, error)) *cdkFetcher {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	return &cdkFetcher{
		db: db, proxy: proxy,
		client:     &http.Client{Transport: transport, Timeout: cdkTimeout},
		cache:      map[cdkCacheKey]cdkEntry{},
		refreshing: map[cdkCacheKey]chan struct{}{},
		pages:      map[int]marketIndex{},
		boards:     map[string]boardSnapshot{},
		covers:     map[int64]coverEntry{},
		coverFails: map[int64]time.Time{},
		coverLoads: map[int64]chan struct{}{},
	}
}

func (h *handler) handleCDK(w http.ResponseWriter, r *http.Request) {
	appid, err := parseAppID(r.PathValue("appid"))
	if err != nil {
		writeBadAppID(w)
		return
	}
	var subID *int64
	if raw := r.URL.Query().Get("sub_id"); raw != "" {
		v, e := parseAppID(raw)
		if e != nil {
			httpx.WriteValidationError(w, "参数 sub_id 必须为整数")
			return
		}
		subID = &v
	}
	result, err := h.cdk.fetch(r.Context(), appid, subID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, detailNull())
		return
	}
	writeJSON(w, http.StatusOK, result)
}

// resolveSubID 取 CN 优先、回退任意区最小 sub_id（missing 行同样有效）。
func (f *cdkFetcher) resolveSubID(ctx context.Context, appid int64) (*int64, error) {
	var sub sql.NullInt64
	err := f.db.QueryRowContext(ctx,
		`SELECT sub_id FROM game_current_prices
		 WHERE appid=? AND sub_id IS NOT NULL AND sub_id > 0
		 ORDER BY (region_code = 'CN') DESC, sub_id ASC LIMIT 1`, appid).Scan(&sub)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	v := sub.Int64
	return &v, nil
}

func (f *cdkFetcher) fetch(ctx context.Context, appid int64, subID *int64) (cdkResult, error) {
	if subID == nil {
		resolved, err := f.resolveSubID(ctx, appid)
		if err != nil {
			return cdkResult{}, err
		}
		subID = resolved
		if subID == nil {
			batch := []marketQuote{{marketRow: marketRow{AppID: appid}}}
			f.useMarketRows(batch)
			subID = batch[0].SubID
		}
	}
	var sub int64
	if subID != nil {
		sub = *subID
	}
	out := cdkResult{AppID: appid, SubID: subID}
	var wg sync.WaitGroup
	wg.Go(func() { out.Steampy = f.quote(ctx, cdkCacheKey{appid, sub, false}, quoteSWR).data })
	wg.Go(func() { out.Steamcici = f.quote(ctx, cdkCacheKey{appid, sub, true}, quoteSWR).data })
	wg.Wait()
	return out, nil
}

type quoteMode int

const (
	quoteCurrent quoteMode = iota
	quoteLocal
	quoteRefresh
	quoteSWR
)

func (f *cdkFetcher) remember(key cdkCacheKey, entry cdkEntry) {
	if _, exists := f.cache[key]; !exists {
		if len(f.order) >= cdkCacheMax {
			delete(f.cache, f.order[0])
			f.order = f.order[1:]
		}
		f.order = append(f.order, key)
	}
	f.cache[key] = entry
}

func (f *cdkFetcher) proxyURL(ctx context.Context) string {
	if f.proxy != nil {
		if v, err := f.proxy(ctx); err == nil {
			return v
		}
	}
	return ""
}

func (f *cdkFetcher) quote(ctx context.Context, key cdkCacheKey, mode quoteMode) cdkEntry {
	f.mu.Lock()
	old, ok := f.cache[key]
	// 同款存在明确商品时，无版本编号的缓存不能作为兜底报价。
	if ok && key.sub == 0 {
		for other := range f.cache {
			if other.appid == key.appid && other.cici == key.cici && other.sub > 0 {
				old, ok = cdkEntry{}, false
				break
			}
		}
	}
	fresh := time.Since(old.at) < cdkTTL && old.data.Error == ""
	if mode == quoteLocal || mode != quoteRefresh && (fresh || time.Since(old.failedAt) < cdkErrorTTL) {
		f.mu.Unlock()
		return old
	}
	if done := f.refreshing[key]; done != nil {
		f.mu.Unlock()
		if ok && mode == quoteSWR {
			return old
		}
		select {
		case <-done:
			f.mu.Lock()
			defer f.mu.Unlock()
			return f.cache[key]
		case <-ctx.Done():
			return old
		}
	}
	if key.sub <= 0 {
		f.mu.Unlock()
		if key.cici {
			old.data.URL = cdkCiciHomeURL
		} else {
			old.data.URL = fmt.Sprintf(cdkSteampyGameURL, key.appid)
		}
		return old
	}
	done := make(chan struct{})
	f.refreshing[key] = done
	f.mu.Unlock()
	update := func(ctx context.Context) cdkEntry {
		fetch := f.fetchSteampy
		if key.cici {
			fetch = f.fetchSteamcici
		}
		started := time.Now()
		got := fetch(ctx, key.appid, &key.sub, f.proxyURL(ctx))
		f.mu.Lock()
		defer f.mu.Unlock()
		defer close(done)
		delete(f.refreshing, key)
		if current := f.cache[key]; current.at.After(started) {
			return current
		}
		if ctx.Err() != nil {
			return old
		}
		entry := cdkEntry{at: time.Now(), data: got}
		if got.Stock != nil {
			entry.stockAt = entry.at
		}
		if got.Error != "" {
			if ok {
				entry = old
				entry.data.Error = got.Error
			}
			entry.failedAt = time.Now()
		} else if old.data.Stock != nil && time.Since(old.stockAt) < cdkTTL && got.Stock == nil {
			// 单款查询不带在售数时沿用最近一次公开行情里的数量。
			entry.data.Stock = old.data.Stock
			entry.stockAt = old.stockAt
		}
		f.remember(key, entry)
		return entry
	}
	if ok && mode == quoteSWR {
		go update(context.Background())
		return old
	}
	return update(ctx)
}

func cdkDecodeJSON(body []byte, out any) error {
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	return dec.Decode(out)
}

func cdkScalar(v any) string {
	switch t := v.(type) {
	case json.Number:
		return t.String()
	case string:
		return t
	case bool:
		if t {
			return "True"
		}
		return "False"
	case nil:
		return "None"
	}
	return fmt.Sprint(v)
}

func (f *cdkFetcher) httpGet(ctx context.Context, rawURL, proxyURL, referer string) ([]byte, error) {
	body, err := f.httpGetVia(ctx, rawURL, proxyURL, referer)
	if err != nil && proxyURL != "" && ctx.Err() == nil {
		// 代理出口不通时回退直连，避免境内行情站点整页失败。
		return f.httpGetVia(ctx, rawURL, "", referer)
	}
	return body, err
}

func (f *cdkFetcher) httpGetVia(ctx context.Context, rawURL, proxyURL, referer string) ([]byte, error) {
	client := f.client
	if proxyURL != "" {
		u, err := url.Parse(proxyURL)
		if err != nil {
			return nil, err
		}
		base := f.client.Transport
		if base == nil {
			base = http.DefaultTransport
		}
		transport, ok := base.(*http.Transport)
		if !ok {
			return nil, fmt.Errorf("CDK 代理需要 HTTP transport")
		}
		tr := transport.Clone()
		tr.Proxy = http.ProxyURL(u)
		tr.DisableKeepAlives = true
		defer tr.CloseIdleConnections()
		clone := *f.client
		clone.Transport = tr
		client = &clone
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0")
	req.Header.Set("Referer", referer)
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	limit := cdkBodyLimit
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(body)) > limit {
		return nil, fmt.Errorf("响应体超出上限（%d 字节）", limit)
	}
	return body, nil
}

func (f *cdkFetcher) fetchSteampy(ctx context.Context, appid int64, subID *int64, proxyURL string) cdkPlatformResult {
	empty := cdkPlatformResult{
		URL: fmt.Sprintf(cdkSteampyGameURL, appid),
	}
	if subID == nil || *subID == 0 {
		return empty
	}
	q := url.Values{}
	q.Set("subId", strconv.FormatInt(*subID, 10))
	q.Set("appId", strconv.FormatInt(appid, 10))
	q.Set("type", "subid")
	body, err := f.httpGet(ctx, cdkSteampyURL+"?"+q.Encode(), proxyURL, "https://steampy.com/")
	if err != nil {
		empty.Error = err.Error()
		return empty
	}
	var data map[string]any
	if err := cdkDecodeJSON(body, &data); err != nil {
		empty.Error = err.Error()
		return empty
	}
	result, _ := data["result"].(map[string]any)
	if data["success"] != true || result == nil {
		// SteamPY 未收录该游戏按无报价处理，不算查询失败。
		if message, _ := data["message"].(string); strings.Contains(message, "没有录入") {
			return empty
		}
		empty.Error = "SteamPY 查询未成功"
		return empty
	}
	return pyListing(appid, result)
}

func (f *cdkFetcher) fetchSteamcici(ctx context.Context, appid int64, subID *int64, proxyURL string) cdkPlatformResult {
	empty := cdkPlatformResult{URL: cdkCiciHomeURL}
	if subID == nil || *subID == 0 {
		return empty
	}
	q := url.Values{}
	q.Set("parentId", strconv.FormatInt(appid, 10))
	body, err := f.httpGet(ctx, cdkCiciURL+"?"+q.Encode(), proxyURL, "https://www.steamcici.com/")
	if err != nil {
		empty.Error = err.Error()
		return empty
	}
	var data struct {
		Code any              `json:"code"`
		Rows []map[string]any `json:"rows"`
	}
	if err := cdkDecodeJSON(body, &data); err != nil {
		empty.Error = err.Error()
		return empty
	}
	codeF, _ := toFloat(data.Code)
	if codeF != 200 || len(data.Rows) == 0 {
		return empty
	}
	want := strconv.FormatInt(*subID, 10)
	for _, row := range data.Rows {
		if cdkScalar(row["gameId"]) != want {
			continue
		}
		if price, ok := row["lastLowSellPrice"]; ok && price != nil {
			v := "¥" + cdkScalar(price)
			return cdkPlatformResult{Listed: true, Price: &v, URL: cdkCiciHomeURL}
		}
		return empty
	}
	return empty
}

func toFloat(v any) (float64, bool) {
	switch t := v.(type) {
	case float64:
		return t, true
	case json.Number:
		f, err := t.Float64()
		return f, err == nil
	}
	return 0, false
}
