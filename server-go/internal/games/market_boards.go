package games

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"holdexar/server-go/internal/httpx"
)

const marketBoardPageSize = 100

var marketBoardCICIURL = "https://steamcici.com/prod-api/user/system/shopGame"
var marketBoardPYTopURL = "https://steampy.com/xboot/steamCommon/getShowTopGame"

type boardSnapshot struct {
	at    time.Time
	items []marketQuote
	total int
}

type marketBoardSpec struct {
	source     string
	endpoint   string
	sortRule   string
	pyTop      bool
	recommend  bool
	rangePrice bool
	paged      bool
}

var marketBoards = map[string]marketBoardSpec{
	"py_hot":          {source: "steampy"},
	"py_top":          {source: "steampy", pyTop: true},
	"cici_recommend":  {source: "cici", endpoint: "/queryRecommendTypeList", recommend: true},
	"cici_hot":        {source: "cici", endpoint: "/list", sortRule: "11"},
	"cici_weekly":     {source: "cici", endpoint: "/list", sortRule: "1", paged: true},
	"cici_newest":     {source: "cici", endpoint: "/list", sortRule: "2", paged: true},
	"cici_price_asc":  {source: "cici", endpoint: "/list", sortRule: "4", paged: true},
	"cici_price_desc": {source: "cici", endpoint: "/list", sortRule: "5", paged: true},
	"cici_range":      {source: "cici", endpoint: "/list", sortRule: "12", rangePrice: true, paged: true},
}

func (h *handler) handleMarketBoards(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	board := q.Get("board")
	spec, ok := marketBoards[board]
	if !ok {
		httpx.WriteValidationError(w, "未知的榜单类别")
		return
	}
	n, _, err := httpx.QueryInt(q, "page", 1, new(int64(1)), new(int64(100000)))
	if err != nil {
		httpx.WriteValidationError(w, err.Error())
		return
	}
	page := int(n)
	minPrice, maxPrice := "", ""
	if spec.rangePrice {
		minPrice, maxPrice = q.Get("min"), q.Get("max")
		for _, raw := range []string{minPrice, maxPrice} {
			if raw == "" {
				continue
			}
			v, e := strconv.ParseFloat(raw, 64)
			if e != nil || v < 0 || v > 99999 {
				httpx.WriteValidationError(w, "价格区间必须为 0 到 99999 之间的数字")
				return
			}
		}
		if minPrice == "" && maxPrice == "" {
			httpx.WriteValidationError(w, "请填写价格下限或上限")
			return
		}
	}
	if board == "py_hot" {
		h.handleMarket(w, r)
		return
	}
	f := h.cdk
	key := board + ":" + minPrice + ":" + maxPrice
	if spec.paged {
		key += ":" + strconv.Itoa(page)
	}
	f.mu.Lock()
	snap, ok := f.boards[key]
	f.mu.Unlock()
	if q.Get("refresh") == "true" || !ok || time.Since(snap.at) >= cdkTTL {
		fresh, err := f.loadBoard(r.Context(), spec, minPrice, maxPrice, page)
		if err == nil {
			snap = fresh
			f.mu.Lock()
			f.boards[key] = snap
			f.mu.Unlock()
		} else if !ok {
			writeJSON(w, http.StatusBadGateway, map[string]any{"detail": err.Error()})
			return
		}
	}
	items := snap.items
	pages := boardPages(len(items))
	if spec.paged {
		pages = boardPages(snap.total)
	} else {
		items = boardPage(snap.items, page)
	}
	stale := time.Since(snap.at) >= cdkTTL
	writeJSON(w, http.StatusOK, map[string]any{
		"items": items, "page": page, "pages": pages,
		"updatedAt": snap.at.UTC().Format(time.RFC3339), "stale": stale,
	})
}

func boardPages(total int) int {
	return (total + marketBoardPageSize - 1) / marketBoardPageSize
}

func boardPage(items []marketQuote, page int) []marketQuote {
	start := (page - 1) * marketBoardPageSize
	if start >= len(items) {
		return []marketQuote{}
	}
	end := start + marketBoardPageSize
	if end > len(items) {
		end = len(items)
	}
	return items[start:end]
}

func (f *cdkFetcher) loadBoard(ctx context.Context, spec marketBoardSpec, minPrice, maxPrice string, page int) (boardSnapshot, error) {
	proxyURL := f.proxyURL(ctx)
	var raw []byte
	var err error
	if spec.pyTop {
		raw, err = f.httpGet(ctx, marketBoardPYTopURL, proxyURL, "https://steampy.com/")
	} else if spec.recommend {
		raw, err = f.httpGet(ctx, marketBoardCICIURL+spec.endpoint, proxyURL, cdkCiciHomeURL)
	} else {
		q := url.Values{}
		q.Set("pageNum", strconv.Itoa(page))
		q.Set("pageSize", strconv.Itoa(marketBoardPageSize))
		q.Set("sortRule", spec.sortRule)
		if minPrice != "" {
			q.Set("minPrice", minPrice)
		}
		if maxPrice != "" {
			q.Set("maxPrice", maxPrice)
		}
		raw, err = f.httpGet(ctx, marketBoardCICIURL+spec.endpoint+"?"+q.Encode(), proxyURL, cdkCiciHomeURL)
	}
	if err != nil {
		return boardSnapshot{}, errBoard
	}
	now := time.Now()
	items, total, err := parseBoardRows(spec, raw, now)
	if err != nil {
		return boardSnapshot{}, errBoard
	}
	if items == nil {
		items = []marketQuote{}
	}
	f.fillBoardSteam(ctx, items)
	return boardSnapshot{at: now, items: items, total: total}, nil
}

const boardOriginalsSQL = `SELECT appid, original_price FROM game_current_prices
 WHERE region_code='CN' AND price_status='ok' AND original_price > 0
 AND appid IN (SELECT value FROM json_each(?))`

// fillBoardSteam 按 appid 用本机已抓的 Steam 国区数据补齐榜单行的原价、现价与史低。
func (f *cdkFetcher) fillBoardSteam(ctx context.Context, items []marketQuote) {
	if len(items) == 0 || f.db == nil {
		return
	}
	ids := make([]int64, 0, len(items))
	seen := make(map[int64]bool, len(items))
	for _, it := range items {
		if it.AppID > 0 && !seen[it.AppID] {
			seen[it.AppID] = true
			ids = append(ids, it.AppID)
		}
	}
	if len(ids) == 0 {
		return
	}
	prices, err := f.prices(ctx, ids)
	if err != nil {
		return
	}
	byID := make(map[int64]marketQuote, len(prices))
	for _, p := range prices {
		byID[p.AppID] = p
	}
	originals := f.boardOriginals(ctx, ids)
	for i := range items {
		id := items[i].AppID
		if orig, ok := originals[id]; ok {
			v := orig
			items[i].Original = &v
		}
		p, ok := byID[id]
		if !ok {
			continue
		}
		if p.SteamFen != nil && *p.SteamFen > 0 {
			v := float64(*p.SteamFen) / 100
			items[i].Current = &v
		}
		if p.LowFen != nil && *p.LowFen > 0 {
			v := float64(*p.LowFen) / 100
			items[i].Lowest = &v
		}
		items[i].SteamFen = p.SteamFen
		items[i].LowFen = p.LowFen
	}
}

func (f *cdkFetcher) boardOriginals(ctx context.Context, ids []int64) map[int64]float64 {
	out := make(map[int64]float64, len(ids))
	rows, err := f.db.QueryContext(ctx, boardOriginalsSQL, catalogJSON(ids))
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var appid, fen int64
		if rows.Scan(&appid, &fen) == nil && fen > 0 {
			out[appid] = float64(fen) / 100
		}
	}
	return out
}

var errBoard = errors.New("未取得榜单数据")

func parseBoardRows(spec marketBoardSpec, raw []byte, now time.Time) ([]marketQuote, int, error) {
	updated := now.UTC().Format(time.RFC3339)
	var items []marketQuote
	if spec.pyTop {
		var body struct {
			Success bool `json:"success"`
			Result  []struct {
				GameName   string `json:"gameName"`
				AppID      any    `json:"appId"`
				OriPrice   any    `json:"oriPrice"`
				CnKeyPrice any    `json:"cnKeyPrice"`
				GameAvaLib string `json:"gameAvaLib"`
			} `json:"result"`
		}
		if err := cdkDecodeJSON(raw, &body); err != nil || !body.Success || len(body.Result) == 0 {
			return nil, 0, errBoard
		}
		for _, row := range body.Result {
			appid, err := parseAppID(cdkScalar(row.AppID))
			title := strings.TrimSpace(row.GameName)
			if err != nil || appid <= 0 || title == "" {
				continue
			}
			item := marketQuote{
				marketRow: marketRow{AppID: appid, Title: title, Original: marketNumber(row.OriPrice), Cover: httpImageURL(row.GameAvaLib)},
				URL:       fmt.Sprintf(cdkSteampyGameURL, appid),
				UpdatedAt: updated,
				Status:    "empty",
			}
			if price := marketNumber(row.CnKeyPrice); price != nil {
				item.Price = price
				item.Status = "listed"
			}
			items = append(items, item)
		}
		return items, len(items), nil
	}
	var body struct {
		Code  any              `json:"code"`
		Total any              `json:"total"`
		Data  []map[string]any `json:"data"`
		Rows  []map[string]any `json:"rows"`
	}
	if err := cdkDecodeJSON(raw, &body); err != nil {
		return nil, 0, errBoard
	}
	rows := body.Rows
	total := len(rows)
	if spec.recommend {
		code, ok := toFloat(body.Code)
		if !ok || code != 200 {
			return nil, 0, errBoard
		}
		rows = body.Data
		total = len(rows)
	} else if n, ok := toFloat(body.Total); ok {
		total = int(n)
	}
	for _, row := range rows {
		appid, err := parseAppID(cdkScalar(row["parentId"]))
		title, _ := row["gameNameChinese"].(string)
		title = strings.TrimSpace(title)
		if err != nil || appid <= 0 || title == "" {
			continue
		}
		item := marketQuote{
			marketRow: marketRow{AppID: appid, Title: title, Original: marketNumber(row["price"]), Cover: ciciCover(row)},
			URL:       cdkCiciHomeURL,
			UpdatedAt: updated,
			Status:    "empty",
		}
		if price := ciciBoardPrice(row); price != nil {
			item.Price = price
			item.Status = "listed"
			items = append(items, item)
		}
	}
	return items, total, nil
}

func ciciBoardPrice(row map[string]any) *float64 {
	price := marketNumber(row["lastLowSellPrice"])
	if price == nil {
		return nil
	}
	discount, _ := toFloat(row["zkRate"])
	if *price <= 0.5 && discount >= 0.99 {
		return nil
	}
	return price
}

// ciciCover 取 CICI 行的横版封面；相对路径按 CICI 站点域名补全。
func ciciCover(row map[string]any) string {
	for _, key := range []string{"photoHorizontal", "photoVertical"} {
		raw, _ := row[key].(string)
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		if url := httpImageURL(raw); url != "" {
			return url
		}
		if !strings.HasPrefix(raw, "//") {
			return "https://www.steamcici.com/" + strings.TrimLeft(raw, "/")
		}
	}
	return ""
}
