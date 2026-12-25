package games

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"holdexar/server-go/internal/httpx"
)

var marketURL = "https://steampy.com/xboot/steamCommon/listHot"
var errMarket = errors.New("未取得公开行情")
var errMarketLimit = errors.New("此页不在公开浏览范围内")

type marketRow struct {
	AppID    int64    `json:"appid"`
	SubID    *int64   `json:"subId"`
	Title    string   `json:"title"`
	Original *float64 `json:"original"`
	Current  *float64 `json:"current"`
	Lowest   *float64 `json:"lowest"`
	Cover    string   `json:"cover,omitempty"`
}

type marketQuote struct {
	marketRow
	Price     *float64 `json:"price"`
	Stock     *int64   `json:"stock"`
	URL       string   `json:"url"`
	UpdatedAt string   `json:"updatedAt"`
	Stale     bool     `json:"stale"`
	Status    string   `json:"status"`
	SteamFen  *int64   `json:"steamFen"`
	LowFen    *int64   `json:"lowFen"`
}

type marketIndex struct {
	at    time.Time
	pages int
	rows  []marketRow
}

func marketNumber(raw any) *float64 {
	v, err := strconv.ParseFloat(cdkScalar(raw), 64)
	if err != nil || v <= 0 || math.IsInf(v, 0) || math.IsNaN(v) {
		return nil
	}
	return &v
}

func pyListing(appid int64, data map[string]any) cdkPlatformResult {
	result := cdkPlatformResult{URL: fmt.Sprintf(cdkSteampyGameURL, appid)}
	if id := data["id"]; id != nil && cdkScalar(id) != "" {
		result.URL = fmt.Sprintf(cdkSteampyDetailURL, url.QueryEscape(cdkScalar(id)))
	}
	if raw := data["keySales"]; raw != nil {
		count, err := strconv.ParseInt(cdkScalar(raw), 10, 64)
		if err != nil || count < 0 {
			result.Error = "在售数量无效"
			return result
		}
		result.Stock = &count
	}
	// 展示价优先取 daiPrice，其次 gamePrice*discount，最后回退 keyPrice。
	var formatted string
	if dai := marketNumber(data["daiPrice"]); dai != nil {
		formatted = "¥" + strconv.FormatFloat(*dai, 'f', -1, 64)
	} else if gp, rate := marketNumber(data["gamePrice"]), marketNumber(data["discount"]); gp != nil && rate != nil && *gp > 0 {
		// 与 SteamPY 页面 toFixed(2) 同口径，不做中间取整。
		formatted = "¥" + strconv.FormatFloat((*gp)*(*rate), 'f', 2, 64)
	} else if marketNumber(data["keyPrice"]) != nil {
		formatted = "¥" + cdkScalar(data["keyPrice"])
	}
	if formatted != "" {
		result.Price = &formatted
		result.Listed = true
	} else if result.Stock != nil && *result.Stock > 0 {
		result.Error = "缺少有效报价"
	}
	return result
}

func (row marketRow) key() cdkCacheKey {
	key := cdkCacheKey{appid: row.AppID}
	if row.SubID != nil {
		key.sub = *row.SubID
	}
	return key
}

func (q *marketQuote) apply(entry cdkEntry) {
	data := entry.data
	q.Status = "unknown"
	q.URL = fmt.Sprintf(cdkSteampyGameURL, q.AppID)
	if entry.at.IsZero() {
		return
	}
	q.URL = data.URL
	q.UpdatedAt = entry.at.UTC().Format(time.RFC3339)
	q.Stale = time.Since(entry.at) >= cdkTTL || data.Error != ""
	if time.Since(entry.stockAt) < cdkTTL || q.Stale {
		q.Stock = data.Stock
	}
	switch {
	case data.Price != nil && data.Listed:
		q.Price = marketNumber(strings.TrimPrefix(*data.Price, "¥"))
		q.Status = "listed"
	case data.Error != "":
		q.Status = "unavailable"
	default:
		q.Status = "empty"
	}
}

func (f *cdkFetcher) loadMarket(ctx context.Context, page int) (marketIndex, error) {
	raw, err := f.httpGet(ctx, fmt.Sprintf("%s?pageNumber=%d&pageSize=10", marketURL, page), f.proxyURL(ctx), "https://steampy.com/")
	if err != nil {
		return marketIndex{}, errMarket
	}
	var body struct {
		Success bool
		Code    int
		Result  struct {
			Number     int
			TotalPages int
			Content    []map[string]any
		}
	}
	if cdkDecodeJSON(raw, &body) != nil {
		return marketIndex{}, errMarket
	}
	if body.Code == 401 || body.Code == 403 {
		return marketIndex{}, errMarketLimit
	}
	res := body.Result
	if !body.Success || res.Number+1 != page || res.TotalPages < page || len(res.Content) == 0 || len(res.Content) > 10 {
		return marketIndex{}, errMarket
	}
	index := marketIndex{at: time.Now(), pages: res.TotalPages}
	listings := map[cdkCacheKey]cdkEntry{}
	for _, data := range res.Content {
		appid, err := parseAppID(cdkScalar(data["appId"]))
		title, _ := data["gameNameCn"].(string)
		if strings.TrimSpace(title) == "" {
			title, _ = data["gameName"].(string)
		}
		if err != nil || appid <= 0 || strings.TrimSpace(title) == "" {
			continue
		}
		row := marketRow{AppID: appid, Title: title, Original: marketNumber(data["oriPrice"]), Current: marketNumber(data["gamePrice"]), Lowest: marketNumber(data["hisPrice"])}
		row.Cover = httpImageURL(cdkScalar(data["gameAva"]))
		if row.Cover == "" {
			row.Cover = httpImageURL(cdkScalar(data["gameAvaLib"]))
		}
		if id, err := parseAppID(cdkScalar(data["gamePath"])); err == nil && id > 0 {
			row.SubID = &id
		}
		key := row.key()
		if _, ok := listings[key]; ok {
			continue
		}
		quote := pyListing(appid, data)
		if quote.Error != "" || quote.Stock == nil {
			return marketIndex{}, errMarket
		}
		listings[key] = cdkEntry{at: index.at, stockAt: index.at, data: quote}
		index.rows = append(index.rows, row)
	}
	if len(listings) == 0 {
		return marketIndex{}, errMarket
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for k, value := range listings {
		f.remember(k, value)
	}
	for p, old := range f.pages {
		if len(old.rows) == 0 {
			delete(f.pages, p)
			continue
		}
		if _, ok := f.cache[old.rows[0].key()]; !ok || time.Since(old.at) > time.Hour {
			delete(f.pages, p)
		}
	}
	f.pages[page] = index
	return index, nil
}

func (f *cdkFetcher) marketItems(index marketIndex, allowPartial bool) []marketQuote {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(index.rows) == 0 {
		return nil
	}
	items := make([]marketQuote, 0, len(index.rows))
	for _, row := range index.rows {
		entry, ok := f.cache[row.key()]
		if !ok && !allowPartial {
			return nil
		}
		item := marketQuote{marketRow: row}
		item.apply(entry)
		if !ok {
			item.Stale = true
		}
		items = append(items, item)
	}
	return items
}

func (h *handler) handleMarket(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	n, _, err := httpx.QueryInt(q, "page", 1, new(int64(1)), new(int64(100000)))
	if err != nil {
		httpx.WriteValidationError(w, err.Error())
		return
	}
	page := int(n)
	f := h.cdk
	f.mu.Lock()
	index := f.pages[page]
	f.mu.Unlock()
	items := f.marketItems(index, false)
	if q.Get("refresh") == "true" || len(items) == 0 || time.Since(index.at) >= cdkTTL {
		fresh, err := f.loadMarket(r.Context(), page)
		if err == nil {
			index = fresh
			items = f.marketItems(index, false)
		} else {
			if len(items) == 0 {
				items = f.marketItems(index, true)
			}
			if len(items) > 0 {
				f.mu.Lock()
				for i := range items {
					items[i].Stale = true
					key := items[i].key()
					if e, ok := f.cache[key]; ok && !e.at.After(index.at) {
						e.failedAt = time.Now()
						e.data.Error = err.Error()
						f.cache[key] = e
					}
				}
				f.mu.Unlock()
			} else {
				code := http.StatusBadGateway
				if errors.Is(err, errMarketLimit) {
					code = http.StatusUnprocessableEntity
				}
				writeJSON(w, code, map[string]any{"detail": err.Error()})
				return
			}
		}
	}
	stale := slices.ContainsFunc(items, func(q marketQuote) bool { return q.Stale })
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "page": page, "pages": index.pages, "updatedAt": index.at.UTC().Format(time.RFC3339), "stale": stale})
}

func httpImageURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if strings.HasPrefix(raw, "https://") || strings.HasPrefix(raw, "http://") {
		return raw
	}
	return ""
}
