package boards

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

var SearchURL = "https://store.steampowered.com/search/results"
var FeaturedURL = "https://store.steampowered.com/api/featuredcategories/"
var StoreQueryURL = "https://api.steampowered.com/IStoreQueryService/Query/v1/"
var ChartsURL = "https://api.steampowered.com/ISteamChartsService/GetMostPlayedGames/v1/"

const HotTTL = time.Hour
const StaleTTL = 24 * time.Hour
const BatchSize = 100
const BatchInterval = 500 * time.Millisecond
const storeCooldown = 2 * time.Minute

type Options struct {
	Endpoint         string
	FeaturedEndpoint string
	QueryEndpoint    string
	ChartsEndpoint   string
	HTTPClient       *http.Client
	Proxy            func(context.Context) (string, error)
	Now              func() time.Time
	Sleep            func(context.Context, time.Duration) error
	Log              func(string, ...any)
}

type board struct {
	params                                  url.Values
	maxRecords, maxRequests, emptyTolerance int
}

var definitions = map[string]board{
	"topsellers": {url.Values{"filter": {"topsellers"}, "hidef2p": {"1"}, "category1": {"998"}}, 500, 5, 1},
	"popularnew": {url.Values{"filter": {"popularnew"}, "sort_by": {"Released_DESC"}, "hidef2p": {"1"}, "category1": {"998"}}, 500, 5, 1},
	"specials":   {url.Values{"specials": {"1"}, "sort_by": {"Global_Topsellers"}, "hidef2p": {"1"}, "category1": {"998"}, "l": {"english"}}, 5000, 50, 3},
	"comingsoon": {url.Values{"filter": {"popularcomingsoon"}, "os": {"win"}}, 500, 5, 1},
}

var logoAppID = regexp.MustCompile(`/apps/(\d+)/`)

type boardFlight struct {
	done           chan struct{}
	ids            []int64
	err            error
	leaderCanceled bool
}

type snapshot struct {
	mu     sync.Mutex
	ids    []int64
	at     time.Time
	flight *boardFlight
}

type Client struct {
	opts               Options
	states             map[string]*snapshot
	storeMu            sync.Mutex
	storeCooldownUntil time.Time
	proxyMu            sync.Mutex
	proxyURL           string
	proxyClient        *http.Client
	proxyTr            *http.Transport
}

func New(opts Options) *Client {
	defaultEndpoint := opts.Endpoint == ""
	if opts.Endpoint == "" {
		opts.Endpoint = SearchURL
	}
	if opts.FeaturedEndpoint == "" {
		opts.FeaturedEndpoint = FeaturedURL
	}
	if defaultEndpoint {
		if opts.QueryEndpoint == "" {
			opts.QueryEndpoint = StoreQueryURL
		}
		if opts.ChartsEndpoint == "" {
			opts.ChartsEndpoint = ChartsURL
		}
	}
	if opts.HTTPClient == nil {
		transport := http.DefaultTransport.(*http.Transport).Clone()
		transport.Proxy = nil
		transport.IdleConnTimeout = 30 * time.Second
		opts.HTTPClient = &http.Client{Transport: transport, Timeout: 15 * time.Second}
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Sleep == nil {
		opts.Sleep = func(ctx context.Context, d time.Duration) error {
			timer := time.NewTimer(d)
			defer timer.Stop()
			select {
			case <-timer.C:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		}
	}
	if opts.Log == nil {
		opts.Log = func(string, ...any) {}
	}
	c := &Client{opts: opts, states: map[string]*snapshot{}}
	for key := range definitions {
		c.states[key] = &snapshot{}
	}
	return c
}

func (c *Client) Get(ctx context.Context, key string) ([]int64, error) {
	return c.getWithMode(ctx, key, false, false)
}

// CachedTop100 只读现有畅销榜，不让离线导出等待网络。
func (c *Client) CachedTop100() []int64 {
	s := c.states["topsellers"]
	s.mu.Lock()
	defer s.mu.Unlock()
	if c.opts.Now().Sub(s.at) >= StaleTTL {
		return nil
	}
	return append([]int64(nil), s.ids[:min(len(s.ids), 100)]...)
}

func (c *Client) GetStrict(ctx context.Context, key string) ([]int64, error) {
	return c.getWithMode(ctx, key, false, true)
}

func (c *Client) Refresh(ctx context.Context, key string) ([]int64, error) {
	return c.getWithMode(ctx, key, true, false)
}

func (c *Client) FetchLive(ctx context.Context, key string) ([]int64, error) {
	return c.getWithMode(ctx, key, true, true)
}

func (c *Client) getWithMode(ctx context.Context, key string, refresh, strict bool) ([]int64, error) {
	state, ok := c.states[key]
	if !ok {
		return nil, fmt.Errorf("未知榜单源: %s", key)
	}
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		state.mu.Lock()
		if err := ctx.Err(); err != nil {
			state.mu.Unlock()
			return nil, err
		}
		if !refresh && state.ids != nil && c.opts.Now().Sub(state.at) < HotTTL {
			out := append([]int64{}, state.ids...)
			state.mu.Unlock()
			return out, nil
		}
		if flight := state.flight; flight != nil {
			state.mu.Unlock()
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-flight.done:
			}
			if flight.leaderCanceled {
				continue
			}
			state.mu.Lock()
			out, err := c.resolveBoardSnapshotLocked(state, refresh, strict, flight.ids, flight.err)
			state.mu.Unlock()
			return out, err
		}
		flight := &boardFlight{done: make(chan struct{})}
		state.flight = flight
		state.mu.Unlock()

		func() {
			defer func() {
				if r := recover(); r != nil {
					state.mu.Lock()
					if state.flight == flight {
						state.flight = nil
					}
					close(flight.done)
					state.mu.Unlock()
					panic(r)
				}
			}()
			ids, fetchErr := c.fetch(ctx, key)
			if fetchErr != nil && ctx.Err() != nil {
				flight.leaderCanceled = true
				flight.err = ctx.Err()
			} else {
				if fetchErr != nil {
					c.opts.Log("榜单 %s 获取失败：%v", key, fetchErr)
				}
				flight.ids = ids
				flight.err = fetchErr
			}
			state.mu.Lock()
			if !flight.leaderCanceled && len(ids) > 0 {
				state.ids = append([]int64{}, ids...)
				state.at = c.opts.Now()
			}
			if state.flight == flight {
				state.flight = nil
			}
			close(flight.done)
			state.mu.Unlock()
		}()

		if flight.leaderCanceled {
			return nil, flight.err
		}
		state.mu.Lock()
		out, err := c.resolveBoardSnapshotLocked(state, refresh, strict, flight.ids, flight.err)
		state.mu.Unlock()
		return out, err
	}
}

func (c *Client) resolveBoardSnapshotLocked(state *snapshot, refresh, strict bool, ids []int64, fetchErr error) ([]int64, error) {
	if len(ids) > 0 {
		return append([]int64{}, ids...), nil
	}
	if state.ids != nil && (refresh && !strict || !refresh && c.opts.Now().Sub(state.at) < StaleTTL) {
		return append([]int64{}, state.ids...), nil
	}
	if strict && fetchErr != nil {
		return nil, fetchErr
	}
	return []int64{}, nil
}

func (c *Client) httpClient(ctx context.Context) (*http.Client, func(), error) {
	client := c.opts.HTTPClient
	cleanup := func() {}
	if c.opts.Proxy == nil {
		return client, cleanup, nil
	}
	proxy, err := c.opts.Proxy(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return nil, cleanup, ctx.Err()
		}
		c.opts.Log("榜单代理解析失败，使用直连：%v", err)
		return client, cleanup, nil
	}
	if proxy == "" {
		c.proxyMu.Lock()
		oldTr := c.proxyTr
		c.proxyURL = ""
		c.proxyClient = nil
		c.proxyTr = nil
		c.proxyMu.Unlock()
		if oldTr != nil {
			oldTr.CloseIdleConnections()
		}
		return client, cleanup, nil
	}
	u, err := url.Parse(proxy)
	if err != nil {
		return nil, cleanup, err
	}
	c.proxyMu.Lock()
	if c.proxyClient != nil && c.proxyURL == proxy {
		cached := c.proxyClient
		c.proxyMu.Unlock()
		return cached, cleanup, nil
	}
	c.proxyMu.Unlock()

	base := client.Transport
	if base == nil {
		base = http.DefaultTransport
	}
	transport, ok := base.(*http.Transport)
	if !ok {
		return nil, cleanup, fmt.Errorf("榜单代理需要 HTTP transport")
	}
	tr := transport.Clone()
	tr.Proxy = http.ProxyURL(u)
	tr.IdleConnTimeout = 30 * time.Second
	clone := *client
	clone.Transport = tr

	c.proxyMu.Lock()
	if c.proxyClient != nil && c.proxyURL == proxy {
		cached := c.proxyClient
		c.proxyMu.Unlock()
		tr.CloseIdleConnections()
		return cached, cleanup, nil
	}
	oldTr := c.proxyTr
	c.proxyURL = proxy
	c.proxyClient = &clone
	c.proxyTr = tr
	c.proxyMu.Unlock()
	if oldTr != nil {
		oldTr.CloseIdleConnections()
	}
	return &clone, cleanup, nil
}

func (c *Client) Search(ctx context.Context, params url.Values, maxRecords, maxRequests int) ([]int64, error) {
	if maxRecords <= 0 {
		maxRecords = BatchSize
	}
	if maxRequests <= 0 {
		maxRequests = 1
	}
	return c.fetchSearch(ctx, "search", params, maxRecords, maxRequests, 1)
}

func (c *Client) inStoreCooldown() bool {
	c.storeMu.Lock()
	until := c.storeCooldownUntil
	c.storeMu.Unlock()
	return !until.IsZero() && c.opts.Now().Before(until)
}

func (c *Client) markStoreBlocked() {
	c.storeMu.Lock()
	c.storeCooldownUntil = c.opts.Now().Add(storeCooldown)
	c.storeMu.Unlock()
}

func (c *Client) FeaturedCategories(ctx context.Context, cc string) (map[string][]int64, error) {
	if cc == "" {
		cc = "us"
	}
	if c.opts.QueryEndpoint != "" && c.inStoreCooldown() {
		return c.featuredFallback(ctx, cc)
	}
	out, err := c.fetchFeaturedCategoriesHTTP(ctx, cc)
	if err == nil {
		return out, nil
	}
	if ctx.Err() == nil && c.opts.QueryEndpoint != "" {
		c.markStoreBlocked()
		if fb, fbErr := c.featuredFallback(ctx, cc); fbErr == nil {
			return fb, nil
		}
	}
	return nil, err
}

func (c *Client) fetchFeaturedCategoriesHTTP(ctx context.Context, cc string) (map[string][]int64, error) {
	client, cleanup, err := c.httpClient(ctx)
	if err != nil {
		return nil, err
	}
	defer cleanup()
	endpoint, err := url.Parse(c.opts.FeaturedEndpoint)
	if err != nil {
		return nil, err
	}
	query := endpoint.Query()
	query.Set("cc", cc)
	query.Set("l", "english")
	endpoint.RawQuery = query.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36")
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("精选分类 HTTP %d", resp.StatusCode)
	}
	var raw map[string]json.RawMessage
	if err := json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(&raw); err != nil {
		return nil, err
	}
	out := map[string][]int64{}
	for _, section := range []string{"specials", "top_sellers", "new_releases", "coming_soon"} {
		blob, ok := raw[section]
		if !ok {
			continue
		}
		var group struct {
			Items []struct {
				ID   int64 `json:"id"`
				Type int   `json:"type"`
			} `json:"items"`
		}
		if json.Unmarshal(blob, &group) != nil {
			continue
		}
		seen := map[int64]bool{}
		ids := []int64{}
		for _, item := range group.Items {
			if item.ID > 0 && item.Type == 0 && !seen[item.ID] {
				seen[item.ID] = true
				ids = append(ids, item.ID)
			}
		}
		if len(ids) > 0 {
			out[section] = ids
		}
	}
	return out, nil
}

func (c *Client) fetch(ctx context.Context, key string) ([]int64, error) {
	def := definitions[key]
	return c.fetchSearch(ctx, key, def.params, def.maxRecords, def.maxRequests, def.emptyTolerance)
}

func (c *Client) fetchSearch(ctx context.Context, key string, params url.Values, maxRecords, maxRequests, emptyTolerance int) ([]int64, error) {
	if c.opts.QueryEndpoint != "" && c.inStoreCooldown() {
		return c.fetchSearchFallback(ctx, key, params, maxRecords, maxRequests)
	}
	collected := []int64{}
	seen := map[int64]bool{}
	empty := 0
	client, cleanup, err := c.httpClient(ctx)
	if err != nil {
		return collected, err
	}
	defer cleanup()
	var reqErr error
	for page := 0; page < maxRequests && len(collected) < maxRecords && empty < emptyTolerance; page++ {
		endpoint, err := url.Parse(c.opts.Endpoint)
		if err != nil {
			reqErr = err
			break
		}
		query := endpoint.Query()
		query.Set("start", strconv.Itoa(page*BatchSize))
		query.Set("count", strconv.Itoa(BatchSize))
		query.Set("json", "1")
		for k, values := range params {
			query[k] = values
		}
		endpoint.RawQuery = query.Encode()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
		if err != nil {
			reqErr = err
			break
		}
		req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36")
		req.Header.Set("Accept", "application/json")
		req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9,en;q=0.8")
		req.Header.Set("Cookie", "birthtime=315532800; mature_content=1")
		resp, err := client.Do(req)
		if err != nil {
			reqErr = err
			break
		}
		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			reqErr = fmt.Errorf("榜单 %s HTTP %d", key, resp.StatusCode)
			break
		}
		var data struct {
			Items []struct {
				Logo string `json:"logo"`
			} `json:"items"`
		}
		err = json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(&data)
		resp.Body.Close()
		if err != nil {
			reqErr = err
			break
		}
		before := len(collected)
		for _, item := range data.Items {
			match := logoAppID.FindStringSubmatch(item.Logo)
			if len(match) < 2 {
				continue
			}
			id, err := strconv.ParseInt(match[1], 10, 64)
			if err != nil || seen[id] {
				continue
			}
			seen[id] = true
			collected = append(collected, id)
			if len(collected) >= maxRecords {
				break
			}
		}
		if len(collected) == before {
			empty++
		} else {
			empty = 0
		}
		if page+1 < maxRequests && len(collected) < maxRecords {
			if err = c.opts.Sleep(ctx, BatchInterval); err != nil {
				return collected, err
			}
		}
	}
	if reqErr != nil {
		if len(collected) == 0 && ctx.Err() == nil && (c.opts.QueryEndpoint != "" || (key == "topsellers" && c.opts.ChartsEndpoint != "")) {
			c.markStoreBlocked()
			if fb, fbErr := c.fetchSearchFallback(ctx, key, params, maxRecords, maxRequests); fbErr == nil && len(fb) > 0 {
				return fb, nil
			}
		}
		return collected, reqErr
	}
	return collected, nil
}

func (c *Client) featuredFallback(ctx context.Context, cc string) (map[string][]int64, error) {
	sections := map[string]url.Values{
		"specials":     {"specials": {"1"}, "cc": {cc}},
		"top_sellers":  {"filter": {"topsellers"}, "cc": {cc}},
		"new_releases": {"filter": {"popularnew"}, "cc": {cc}},
		"coming_soon":  {"filter": {"popularcomingsoon"}, "cc": {cc}},
	}
	out := map[string][]int64{}
	var lastErr error
	for name, params := range sections {
		key := "featured:" + name
		ids, err := c.fetchSearchFallback(ctx, key, params, 25, 1)
		if err != nil {
			lastErr = err
			continue
		}
		if len(ids) > 0 {
			out[name] = ids
		}
	}
	if len(out) == 0 && lastErr != nil {
		return nil, lastErr
	}
	return out, nil
}

func (c *Client) fetchSearchFallback(ctx context.Context, key string, params url.Values, maxRecords, maxRequests int) ([]int64, error) {
	var err error
	var ids []int64
	if c.opts.QueryEndpoint != "" {
		ids, err = c.fetchStoreQuery(ctx, key, params, maxRecords, maxRequests)
		if err == nil && len(ids) > 0 {
			return ids, nil
		}
	}
	if c.opts.ChartsEndpoint != "" && (key == "topsellers" || key == "featured:top_sellers" || params.Get("filter") == "topsellers") {
		if charts, cErr := c.fetchChartsMostPlayed(ctx, maxRecords); cErr == nil && len(charts) > 0 {
			return charts, nil
		} else if err == nil {
			err = cErr
		}
	}
	if err != nil {
		return nil, err
	}
	return ids, nil
}

func (c *Client) fetchStoreQuery(ctx context.Context, key string, params url.Values, maxRecords, maxRequests int) ([]int64, error) {
	client, cleanup, err := c.httpClient(ctx)
	if err != nil {
		return nil, err
	}
	defer cleanup()
	cc := strings.TrimSpace(params.Get("cc"))
	if cc == "" {
		cc = "US"
	}
	sortCode := 10
	filters := map[string]any{"type_filters": map[string]any{"include_games": true}}
	switch {
	case params.Get("specials") == "1":
		sortCode = 10
		filters["price_filters"] = map[string]any{"min_discount_percent": 1}
	case params.Get("filter") == "popularnew":
		sortCode = 20
	case params.Get("filter") == "popularcomingsoon":
		sortCode = 30
		filters["coming_soon_only"] = true
	case params.Get("sort_by") == "Reviews_DESC":
		sortCode = 40
	}
	if term := strings.TrimSpace(params.Get("term")); term != "" {
		filters["search_term"] = term
		sortCode = 0
	}
	if rawTags := strings.TrimSpace(params.Get("tags")); rawTags != "" {
		var tagIDs []int64
		for _, part := range strings.Split(rawTags, ",") {
			if id, err := strconv.ParseInt(strings.TrimSpace(part), 10, 64); err == nil && id > 0 {
				tagIDs = append(tagIDs, id)
			}
		}
		if len(tagIDs) > 0 {
			filters["tagids_must_match"] = tagIDs
		}
	}
	if params.Get("hidef2p") == "1" {
		pf, _ := filters["price_filters"].(map[string]any)
		if pf == nil {
			pf = map[string]any{}
		}
		pf["exclude_free_items"] = true
		filters["price_filters"] = pf
	}
	collected := []int64{}
	seen := map[int64]bool{}
	for page := 0; page < maxRequests && len(collected) < maxRecords; page++ {
		endpoint, err := url.Parse(c.opts.QueryEndpoint)
		if err != nil {
			return collected, err
		}
		payload, err := json.Marshal(map[string]any{
			"context":      map[string]any{"language": "english", "country_code": strings.ToUpper(cc)},
			"data_request": map[string]any{},
			"query": map[string]any{
				"start":   page * BatchSize,
				"count":   min(BatchSize, maxRecords-len(collected)),
				"sort":    sortCode,
				"filters": filters,
			},
		})
		if err != nil {
			return collected, err
		}
		q := endpoint.Query()
		q.Set("input_json", string(payload))
		endpoint.RawQuery = q.Encode()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
		if err != nil {
			return collected, err
		}
		req.Header.Set("Accept", "application/json")
		resp, err := client.Do(req)
		if err != nil {
			return collected, err
		}
		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			return collected, fmt.Errorf("StoreQuery %s HTTP %d", key, resp.StatusCode)
		}
		var out struct {
			Response struct {
				IDs []struct {
					AppID int64 `json:"appid"`
				} `json:"ids"`
			} `json:"response"`
		}
		err = json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(&out)
		resp.Body.Close()
		if err != nil {
			return collected, err
		}
		if len(out.Response.IDs) == 0 {
			break
		}
		for _, item := range out.Response.IDs {
			if item.AppID > 0 && !seen[item.AppID] {
				seen[item.AppID] = true
				collected = append(collected, item.AppID)
				if len(collected) >= maxRecords {
					break
				}
			}
		}
		if len(out.Response.IDs) < BatchSize || len(collected) >= maxRecords || page+1 >= maxRequests {
			break
		}
		if err = c.opts.Sleep(ctx, 150*time.Millisecond); err != nil {
			return collected, err
		}
	}
	return collected, nil
}

func (c *Client) fetchChartsMostPlayed(ctx context.Context, maxRecords int) ([]int64, error) {
	client, cleanup, err := c.httpClient(ctx)
	if err != nil {
		return nil, err
	}
	defer cleanup()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.opts.ChartsEndpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("Charts HTTP %d", resp.StatusCode)
	}
	var out struct {
		Response struct {
			Ranks []struct {
				AppID int64 `json:"appid"`
			} `json:"ranks"`
		} `json:"response"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(&out); err != nil {
		return nil, err
	}
	ids := make([]int64, 0, len(out.Response.Ranks))
	seen := map[int64]bool{}
	for _, r := range out.Response.Ranks {
		if r.AppID > 0 && !seen[r.AppID] {
			seen[r.AppID] = true
			ids = append(ids, r.AppID)
			if maxRecords > 0 && len(ids) >= maxRecords {
				break
			}
		}
	}
	return ids, nil
}
