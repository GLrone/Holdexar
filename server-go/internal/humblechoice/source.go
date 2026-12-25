package humblechoice

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"holdexar/server-go/internal/netenv"
	"holdexar/server-go/internal/notifications"
)

const membershipURL = "https://www.humblebundle.com/membership"
const steamSearchURL = "https://store.steampowered.com/api/storesearch"
const steamSuggestURL = "https://api.steampowered.com/IStoreQueryService/SearchSuggestions/v1/"

// flightPush 提取页面内嵌的 RSC flight 文本流。
var flightPush = regexp.MustCompile(`self\.__next_f\.push\(\[1,"((?:[^"\\]|\\.)*)"\]\)`)
var monthDesc = regexp.MustCompile(`Get ([A-Za-z]+) (\d{4}) Humble Choice`)

// 页面正文里的当月文案（页头横幅与主按钮）；meta 描述常滞后一个月，不能作为期号依据。
var monthHero = regexp.MustCompile(`(?i)with\s+([A-Za-z]+)['’]s\s+Humble Choice`)
var monthCta = regexp.MustCompile(`(?i)get\s+([A-Za-z]+)['’]s\s+Games`)
var monthIdDate = regexp.MustCompile(`_(\d{4})_(\d{1,2})(?:[^0-9]|$)`)
var monthAlt = regexp.MustCompile(`([A-Za-z]+)\s+(\d{4})\s+(?:Humble Choice|NEW TITLES)`)
var monthKey = regexp.MustCompile(`^([a-z]+)_(\d{4})_choice$`)
var productMonth = regexp.MustCompile(`([A-Za-z]+)\s+(\d{4})`)
var searchWords = regexp.MustCompile(`[^\pL\pN_\s]+`)
var dlcBundleSuffix = regexp.MustCompile(`(?i)\s*\+\s*\d+\s+dlc packs?\s*$`)

type month struct {
	Machine string
	Product string
	End     string
	Steam   []platformGame
	Others  []platformGame
}

type platformGame struct {
	Title          string `json:"title"`
	Platform       string `json:"platform"`
	Thumbnail      string `json:"thumbnail,omitempty"`
	RetailFen      *int64 `json:"retailFen,omitempty"`
	RetailCurrency string `json:"retailCurrency,omitempty"`
	EndDate        string `json:"endDate,omitempty"`
}

type choiceProduct struct {
	ID           string   `json:"id"`
	Title        string   `json:"title"`
	Delivery     []string `json:"deliveryMethods"`
	EndDate      string   `json:"endDate"`
	Thumbnail    string   `json:"thumbnail"`
	DisplayPrice struct {
		CurrentPrice struct {
			CentAmount     float64 `json:"centAmount"`
			CurrencyCode   string  `json:"currencyCode"`
			FractionDigits *int    `json:"fractionDigits"`
		} `json:"currentPrice"`
	} `json:"displayPrice"`
}

// 零售金额始终按原币的百分之一保存，不能将外币当成人民币。
func (p choiceProduct) retailPrice() (*int64, string) {
	price := p.DisplayPrice.CurrentPrice
	digits := 2
	if price.FractionDigits != nil {
		digits = *price.FractionDigits
	}
	if price.CentAmount <= 0 || digits < 0 || digits > 4 {
		return nil, ""
	}
	cents := math.Round(price.CentAmount) * math.Pow10(2-digits)
	if cents <= 0 || cents >= math.MaxInt64 || cents != math.Trunc(cents) {
		return nil, ""
	}
	value := int64(cents)
	currency := strings.ToUpper(strings.TrimSpace(price.CurrencyCode))
	if !notifications.KnownCurrency(currency) {
		currency = ""
	}
	return &value, currency
}

// flightPayload 解码各段 RSC push 字符串并拼接，单段解码失败跳过。
func flightPayload(page string) string {
	var full strings.Builder
	for _, match := range flightPush.FindAllStringSubmatch(page, -1) {
		var decoded string
		if json.Unmarshal([]byte("\""+match[1]+"\""), &decoded) != nil {
			continue
		}
		full.WriteString(decoded)
	}
	return full.String()
}

// extractJSONValue 提取 key 后第一个非空完整 JSON 数组（配平引号、转义与方括号）。
func extractJSONValue(payload, key string) (string, bool) {
	emptyFound := false
	for offset := 0; offset < len(payload); {
		rel := strings.Index(payload[offset:], key)
		if rel < 0 {
			break
		}
		start := offset + rel + len(key)
		offset = start
		for start < len(payload) && (payload[start] == ' ' || payload[start] == ':') {
			start++
		}
		if start >= len(payload) || payload[start] != '[' {
			continue
		}
		depth, inStr, esc := 0, false, false
		for j := start; j < len(payload); j++ {
			ch := payload[j]
			if inStr {
				switch {
				case esc:
					esc = false
				case ch == '\\':
					esc = true
				case ch == '"':
					inStr = false
				}
				continue
			}
			switch ch {
			case '"':
				inStr = true
			case '[':
				depth++
			case ']':
				depth--
				if depth == 0 {
					arr := payload[start : j+1]
					if strings.TrimSpace(arr[1:len(arr)-1]) != "" {
						return arr, true
					}
					emptyFound = true
					offset = j + 1
					j = len(payload)
				}
			}
		}
	}
	if emptyFound {
		return "[]", true
	}
	return "", false
}

// parseMembership 解析 subscriptionProducts 与期号：Steam 进 Titles、其余平台进 Others、仅 external_key 排除。
func parseMembership(raw []byte) (month, error) {
	payload := flightPayload(string(raw))
	if payload == "" {
		return month{}, errors.New("页面无内嵌数据（请求被识别为机器人，返回了空壳）")
	}
	source, ok := extractJSONValue(payload, `"subscriptionProducts"`)
	if !ok {
		return month{}, errors.New("页面无当月包产品清单")
	}
	var products []choiceProduct
	if json.Unmarshal([]byte(source), &products) != nil {
		return month{}, errors.New("当月包产品清单格式无效")
	}
	m := month{}
	seen := map[string]bool{}
	for _, p := range products {
		title := strings.TrimSpace(p.Title)
		if title == "" {
			continue
		}
		steam := false
		platform := ""
		for _, rawD := range p.Delivery {
			d := strings.ToLower(strings.TrimSpace(rawD))
			if d == "" {
				continue
			}
			if d == "steam" {
				steam = true
				break
			}
			if d != "external_key" && platform == "" {
				platform = d
			}
		}
		if m.End == "" && p.EndDate != "" {
			m.End = p.EndDate
		}
		if seen[title] {
			continue
		}
		if steam {
			platform = "steam"
		}
		if platform == "" {
			continue
		}
		retail, currency := p.retailPrice()
		item := platformGame{Title: title, Platform: platform, Thumbnail: p.Thumbnail, RetailFen: retail, RetailCurrency: currency, EndDate: p.EndDate}
		if steam {
			m.Steam = append(m.Steam, item)
		} else {
			m.Others = append(m.Others, item)
		}
		seen[title] = true
	}
	if mon, year, ok := pageMonth(payload); ok {
		name := mon.String()
		m.Machine = strings.ToLower(name) + "_" + strconv.Itoa(year) + "_choice"
		m.Product = name + " " + strconv.Itoa(year)
	} else {
		match := monthDesc.FindStringSubmatch(payload)
		if match == nil {
			for _, cand := range monthAlt.FindAllStringSubmatch(payload, -1) {
				if parseMonth(cand[1]) != 0 {
					match = cand
					break
				}
			}
		}
		if match == nil {
			return month{}, errors.New("页面无当月期号（meta 描述缺失）")
		}
		m.Machine = strings.ToLower(match[1]) + "_" + match[2] + "_choice"
		m.Product = match[1] + " " + match[2]
	}
	if len(m.Steam) == 0 && len(m.Others) == 0 {
		return month{}, errors.New("页面无当月包游戏数据")
	}
	return m, nil
}

// pageMonth 取正文当月文案的年月；年份优先从同页产品编号（如 bootdev_december2026、ignplus_choice_2026_12）
// 读取，缺失时按当前月份就近取年（跨年 1 月仍显示 12 月包时归上一年）。
func pageMonth(payload string) (time.Month, int, bool) {
	for _, re := range []*regexp.Regexp{monthHero, monthCta} {
		for _, match := range re.FindAllStringSubmatch(payload, -1) {
			mon := parseMonth(match[1])
			if mon == 0 {
				continue
			}
			return mon, pageMonthYear(payload, mon), true
		}
	}
	return 0, 0, false
}

func pageMonthYear(payload string, mon time.Month) int {
	for _, match := range monthIdDate.FindAllStringSubmatch(payload, -1) {
		if m, _ := strconv.Atoi(match[2]); m == int(mon) {
			if y, _ := strconv.Atoi(match[1]); y >= 2015 && y <= 2100 {
				return y
			}
		}
	}
	yearRe := regexp.MustCompile(`(?i)` + strings.ToLower(mon.String())[:3] + `[a-z]*(\d{4})`)
	for _, match := range yearRe.FindAllStringSubmatch(payload, -1) {
		if y, _ := strconv.Atoi(match[1]); y >= 2015 && y <= 2100 {
			return y
		}
	}
	now := time.Now()
	year := now.Year()
	if mon > now.Month() {
		year--
	}
	return year
}

func parseMonth(raw string) time.Month {
	raw = strings.ToLower(raw)
	if len(raw) < 3 {
		return 0
	}
	for i := time.January; i <= time.December; i++ {
		if strings.ToLower(i.String()[:3]) == raw[:3] {
			return i
		}
	}
	return 0
}

func monthLabel(m month) string {
	for _, candidate := range []string{m.Product, m.Machine} {
		match := monthKey.FindStringSubmatch(strings.ToLower(candidate))
		if len(match) > 0 {
			if mon := parseMonth(match[1]); mon != 0 {
				return fmt.Sprintf("HB慈善包%s年%d月包", match[2][2:], mon)
			}
		}
	}
	if match := productMonth.FindStringSubmatch(m.Product); len(match) > 0 {
		if mon := parseMonth(match[1]); mon != 0 {
			return fmt.Sprintf("HB慈善包%s年%d月包", match[2][2:], mon)
		}
	}
	return "HB慈善包"
}

func monthURL(machine string) string {
	return membershipURL
}

func publicClient(proxy func(context.Context) (string, bool)) *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = func(r *http.Request) (*url.URL, error) {
		// 优先使用注入 proxy，不可用回落直连；proxy 为 nil 时读系统代理。
		if proxy != nil {
			if raw, ok := proxy(r.Context()); ok && raw != "" {
				return url.Parse(raw)
			}
			return nil, nil
		}
		raw, err := netenv.ResolveSystemProxy(r.Context())
		if err != nil || raw == "" {
			return nil, err
		}
		return url.Parse(raw)
	}
	return &http.Client{Timeout: 25 * time.Second, Transport: transport, CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if len(via) >= 5 || r.URL.Scheme != "https" || r.URL.Host != via[0].URL.Host || r.URL.User != nil {
			return http.ErrUseLastResponse
		}
		return nil
	}}
}

func (s *Service) request(ctx context.Context, address string, limit int64) ([]byte, error) {
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, errors.New("公开来源地址无效")
	}
	host := ""
	if parsed, err := url.Parse(address); err == nil {
		host = parsed.Hostname()
	}
	if host == "www.humblebundle.com" {
		// 会员页须携带 Sec-Fetch 与 sec-ch-ua 指纹头，否则服务端返回空壳页。
		r.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,image/avif,image/webp,*/*;q=0.8")
		r.Header.Set("Accept-Language", "zh-CN,zh;q=0.9,en;q=0.8")
		r.Header.Set("Upgrade-Insecure-Requests", "1")
		r.Header.Set("Sec-Fetch-Dest", "document")
		r.Header.Set("Sec-Fetch-Mode", "navigate")
		r.Header.Set("Sec-Fetch-Site", "none")
		r.Header.Set("Sec-Fetch-User", "?1")
		r.Header.Set("sec-ch-ua", `"Chromium";v="152", "Not?A_Brand";v="24"`)
		r.Header.Set("sec-ch-ua-mobile", "?0")
		r.Header.Set("sec-ch-ua-platform", `"Windows"`)
	} else {
		// Steam JSON API 须使用 JSON Accept 头，携带导航头会被对端断连。
		r.Header.Set("Accept", "application/json, text/html;q=0.9, */*;q=0.8")
	}
	r.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/152.0.0.0 Safari/537.36")
	raw, _, err := s.readPublic(r, limit)
	return raw, err
}

func (s *Service) readPublic(r *http.Request, limit int64) (data []byte, retryable bool, err error) {
	resp, err := s.opts.Client.Do(r)
	if err != nil {
		if r.Context().Err() != nil {
			return nil, false, r.Context().Err()
		}
		return nil, resp == nil, errors.New("公开来源连接失败")
	}
	defer resp.Body.Close()
	allowed := resp.Header.Get("Retry-After") == "" && resp.Header.Get("Cf-Mitigated") == ""
	if resp.StatusCode != http.StatusOK {
		switch resp.StatusCode {
		case http.StatusRequestTimeout, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
			retryable = allowed
		}
		return nil, retryable, &publicStatusError{
			code: resp.StatusCode, after: resp.Header.Get("Retry-After"), challenge: resp.Header.Get("Cf-Mitigated") != "",
		}
	}
	data, err = io.ReadAll(io.LimitReader(resp.Body, limit+1))
	oversize := int64(len(data)) > limit
	if err != nil || oversize {
		return nil, allowed && !oversize, errors.New("公开来源数据不完整")
	}
	return data, false, nil
}

type searchHit struct {
	ID       json.RawMessage `json:"id"`
	Name     string          `json:"name"`
	Type     json.RawMessage `json:"type"`
	ItemType int             `json:"item_type"`
	AppID    int64           `json:"appid"`
	Success  *int            `json:"success"`
}

var steamPlatform = regexp.MustCompile(`(?i)\s*(?:\((?:pc|windows|steam|steam key)\)|\[(?:pc|steam)\]|-\s*pc edition)\s*$`)
var steamRelease = regexp.MustCompile(`\s+\((?:19|20)\d{2}\)$`)
var steamGOTY = regexp.MustCompile(`\b(?:game of the year|goty)(?: edition)?\b`)
var steamSymbols = strings.NewReplacer("'", "", "+", " plus ", "＋", " plus ", "_", " ", "＆", " and ")
var steamSeries = map[string]string{"ii": "2", "iii": "3", "iv": "4", "vi": "6", "vii": "7", "viii": "8", "ix": "9", "xi": "11", "xii": "12", "xiii": "13", "xiv": "14", "xv": "15", "xvi": "16"}

// 保留版本、续作、附加内容和组合符号，单个字母可能是系列名。
func steamTitleKey(title string) string {
	name := preCuratorFoldRe.Replace(strings.ToLower(strings.TrimSpace(title)))
	name = steamSymbols.Replace(steamPlatform.ReplaceAllString(name, ""))
	words := strings.Fields(searchWords.ReplaceAllString(name, " "))
	for i, word := range words {
		if num := steamSeries[word]; i > 0 && num != "" {
			words[i] = num
		}
	}
	return steamGOTY.ReplaceAllString(strings.Join(words, " "), "goty")
}

func pickAppID(title string, hits []searchHit, exactOnly bool) int64 {
	want := strings.TrimSpace(title)
	key := steamTitleKey(want)
	if key == "" {
		return 0
	}
	var candidate int64
	best := 0
	for _, hit := range hits {
		id, err := strconv.ParseInt(strings.Trim(string(hit.ID), `"`), 10, 64)
		if err != nil || id <= 0 || hit.ItemType != 0 || (hit.AppID != 0 && hit.AppID != id) || (hit.Success != nil && *hit.Success != 1) {
			continue
		}
		if kind := string(hit.Type); strings.HasPrefix(kind, `"`) && kind != `"app"` {
			continue
		}
		name := strings.TrimSpace(hit.Name)
		score := 0
		switch {
		case name == want:
			score = 4
		case strings.EqualFold(name, want):
			score = 3
		case exactOnly:
			continue
		case steamTitleKey(name) == key:
			score = 2
		case steamRelease.MatchString(name) && steamTitleKey(steamRelease.ReplaceAllString(name, "")) == key:
			score = 1
		default:
			continue
		}
		if score > best {
			best, candidate = score, id
		} else if score == best && candidate != id {
			candidate = 0
		}
	}
	return candidate
}

func (s *Service) fetchWithRetry(ctx context.Context, address string) ([]byte, error) {
	var raw []byte
	var err error
	for attempt := 0; attempt < 2; attempt++ {
		if attempt > 0 {
			select {
			case <-time.After(1500 * time.Millisecond):
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		fetch, cancel := context.WithTimeout(ctx, 10*time.Second)
		raw, err = s.request(fetch, address, 1<<20)
		cancel()
		if err == nil {
			return raw, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
	}
	return nil, err
}

func (s *Service) resolve(ctx context.Context, title string) int64 {
	base := strings.TrimSpace(dlcBundleSuffix.ReplaceAllString(title, ""))
	return s.findSteamApp(ctx, base, base != title, true)
}

func (s *Service) findSteamApp(ctx context.Context, title string, exactOnly, monthly bool) int64 {
	words := strings.Fields(searchWords.ReplaceAllString(title, " "))
	if len(words) == 0 || ctx.Err() != nil {
		return 0
	}
	terms := []string{strings.Join(words, " ")}
	fallback := ""
	if monthly && !exactOnly && strings.HasSuffix(strings.ToLower(title), " playtest") {
		fallback = title[:len(title)-len(" playtest")]
		terms = append(terms, strings.Join(words[:len(words)-1], " "))
	}
	match := func(hits []searchHit) int64 {
		if id := pickAppID(title, hits, exactOnly); id > 0 || fallback == "" {
			return id
		}
		return pickAppID(fallback, hits, false)
	}
	if key := steamTitleKey(title); key != "" && !strings.EqualFold(key, terms[0]) {
		terms = append(terms, key)
	}
	if len(words) > 2 && !strings.EqualFold(terms[len(terms)-1], strings.Join(words[:2], " ")) {
		terms = append(terms, strings.Join(words[:2], " "))
	}
	var hits []searchHit
	for _, term := range terms {
		address := s.opts.SearchURL + "?" + (url.Values{"term": {term}, "cc": {"us"}, "l": {"en"}}).Encode()
		raw, err := s.fetchWithRetry(ctx, address)
		if err != nil {
			break
		}
		var result struct{ Items []searchHit }
		if json.Unmarshal(raw, &result) != nil {
			continue
		}
		hits = append(hits, result.Items...)
		if id := match(hits); id > 0 {
			return id
		}
	}
	if s.opts.SuggestURL == "" || ctx.Err() != nil {
		return 0
	}
	body, _ := json.Marshal(map[string]any{
		"search_term":  title,
		"context":      map[string]any{"language": "english", "country_code": "US"},
		"max_results":  10,
		"data_request": map[string]any{"include_basic_info": true},
	})
	address := s.opts.SuggestURL + "?" + (url.Values{"input_json": {string(body)}}).Encode()
	raw, err := s.fetchWithRetry(ctx, address)
	var result struct {
		Response struct {
			StoreItems []searchHit `json:"store_items"`
		} `json:"response"`
	}
	if err != nil || json.Unmarshal(raw, &result) != nil {
		return 0
	}
	return match(append(hits, result.Response.StoreItems...))
}
