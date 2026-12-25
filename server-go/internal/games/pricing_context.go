package games

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"holdexar/server-go/internal/httpx"
)

type priceContextValue struct {
	CnyFen     int64  `json:"cnyFen"`
	Discount   int64  `json:"discount"`
	SnapshotAt string `json:"snapshotAt"`
}

type priceContextItem struct {
	AppID  int64              `json:"appid"`
	Region string             `json:"region"`
	Date   string             `json:"date"`
	At     *priceContextValue `json:"at"`
	Lowest *priceContextValue `json:"lowest"`
}

func (h *handler) handlePriceContext(w http.ResponseWriter, r *http.Request) {
	appid, err := parseAppID(r.PathValue("appid"))
	if err != nil {
		writeBadAppID(w)
		return
	}
	q := r.URL.Query()
	if !q.Has("date") {
		httpx.WriteValidationError(w, "参数 date 不能为空")
		return
	}
	if n := utf8.RuneCountInString(q.Get("date")); n < 10 {
		httpx.WriteValidationError(w, "参数 date 长度不能少于 10 个字符")
		return
	} else if n > 10 {
		httpx.WriteValidationError(w, "参数 date 长度不能超过 10 个字符")
		return
	}
	if q.Has("region") && utf8.RuneCountInString(q.Get("region")) > 5 {
		httpx.WriteValidationError(w, "参数 region 长度不能超过 5 个字符")
		return
	}
	region := strings.ToLower(q.Get("region"))
	if !q.Has("region") {
		region = "cn"
	}
	resp, err := h.priceContext(r.Context(), appid, q.Get("date"), region)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, detailNull())
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (h *handler) priceContext(ctx context.Context, appid int64, date, region string) (priceContextItem, error) {
	empty := priceContextItem{AppID: appid, Region: region, Date: date}
	if _, err := time.Parse("2006-01-02", date); err != nil {
		return empty, nil
	}
	regionUpper := strings.ToUpper(region)

	var saleSub sql.NullInt64
	e := h.db.QueryRowContext(ctx,
		`SELECT sub_id FROM game_current_prices
		 WHERE appid=? AND region_code=? AND price_status='ok' AND sub_id IS NOT NULL AND sub_id > 0
		 ORDER BY updated_at DESC LIMIT 1`, appid, regionUpper).Scan(&saleSub)
	if e != nil && !errors.Is(e, sql.ErrNoRows) {
		return empty, e
	}
	versionCond := standardProductCond
	if saleSub.Valid && saleSub.Int64 > 0 {
		chain := resolveSubChain(ctx, h.db, appid, saleSub.Int64)
		versionCond = "(sub_id IN (" + joinInt64s(chain) + ") AND (product_unknown IS NULL OR product_unknown = 0))"
	}

	rows, e := h.db.QueryContext(ctx,
		`SELECT id, snapshot_at, price, cny_fen, discount_percent, currency, sub_id, version_suffix, is_gold
		 FROM game_price_history
		 WHERE appid=? AND region_code=? AND price_status='ok' AND `+versionCond+
			` AND snapshot_at IS NOT NULL AND snapshot_at <= ?
		 ORDER BY snapshot_at ASC`,
		appid, regionUpper, date+" 23:59:59")
	if e != nil {
		return empty, e
	}
	defer rows.Close()
	var read []historyRowRead
	for rows.Next() {
		var it historyRowRead
		var gold sql.NullBool
		if e = rows.Scan(&it.id, &it.snapshotAt, &it.price, &it.cnyFen, &it.discount, &it.currency, &it.subID, &it.suffix, &gold); e != nil {
			return empty, e
		}
		it.isGold = gold.Bool
		read = append(read, it)
	}
	if e = rows.Err(); e != nil {
		return empty, e
	}

	filled, e := h.fillCnyFen(ctx, regionUpper, read)
	if e != nil {
		return empty, e
	}
	var points []priceContextValue
	for _, it := range read {
		var cnyFen int64
		hasCny := false
		if it.cnyFen != nil {
			cnyFen, hasCny = *it.cnyFen, true
		} else if v, ok := filled[it.id]; ok {
			cnyFen, hasCny = v, true
		}
		if !hasCny || cnyFen <= 0 {
			continue
		}
		discount := int64(0)
		if it.discount != nil {
			discount = *it.discount
		}
		points = append(points, priceContextValue{
			CnyFen: cnyFen, Discount: discount, SnapshotAt: isoNaive(it.snapshotAt),
		})
	}
	if len(points) == 0 {
		return empty, nil
	}
	lowest := points[0]
	for _, p := range points[1:] {
		if p.CnyFen < lowest.CnyFen {
			lowest = p
		}
	}
	return priceContextItem{AppID: appid, Region: region, Date: date,
		At: &points[len(points)-1], Lowest: &lowest}, nil
}

func (h *handler) handlePriceContextBatch(w http.ResponseWriter, r *http.Request) {
	body, ok := decodeJSONBody(w, r)
	if !ok {
		return
	}
	rawItems, present := body["items"]
	if !present {
		httpx.WriteValidationError(w, "参数 items 不能为空")
		return
	}
	items, ok := rawItems.([]any)
	if !ok {
		httpx.WriteValidationError(w, "参数 items 必须为列表")
		return
	}
	type pair struct {
		appid int64
		date  string
	}
	pairs := make([]pair, 0, len(items))
	for i, raw := range items {
		item, ok := raw.(map[string]any)
		if !ok {
			httpx.WriteValidationError(w, fmt.Sprintf("参数 items 第 %d 项必须为对象", i))
			return
		}
		var appid int64
		if _, present := item["appid"]; !present {
			httpx.WriteValidationError(w, fmt.Sprintf("参数 items[%d].appid 不能为空", i))
			return
		} else if v, ok := pyIntFromBody(item["appid"]); !ok {
			httpx.WriteValidationError(w, fmt.Sprintf("参数 items[%d].appid 必须为整数", i))
			return
		} else {
			appid = v
		}
		var date string
		if _, present := item["date"]; !present {
			httpx.WriteValidationError(w, fmt.Sprintf("参数 items[%d].date 不能为空", i))
			return
		} else if s, ok := item["date"].(string); !ok {
			httpx.WriteValidationError(w, fmt.Sprintf("参数 items[%d].date 必须为字符串", i))
			return
		} else {
			date = s
		}
		pairs = append(pairs, pair{appid: appid, date: date})
	}

	// 超过 200 对截断；appid 非法或日期为空的项直接返回含 null 对的结果。
	if len(pairs) > 200 {
		pairs = pairs[:200]
	}
	results := make([]map[string]any, 0, len(pairs))
	for _, p := range pairs {
		if p.appid <= 0 || p.date == "" {
			results = append(results, map[string]any{
				"appid": p.appid, "date": p.date, "at": nil, "lowest": nil})
			continue
		}
		item, err := h.priceContext(r.Context(), p.appid, p.date, "cn")
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, detailNull())
			return
		}
		results = append(results, map[string]any{
			"appid": item.AppID, "region": item.Region, "date": item.Date,
			"at": item.At, "lowest": item.Lowest})
	}
	writeJSON(w, http.StatusOK, map[string]any{"results": results})
}

func decodeJSONBody(w http.ResponseWriter, r *http.Request) (map[string]any, bool) {
	body, err := httpx.DecodeJSONObject(w, r, 4<<20)
	if err != nil {
		httpx.WriteValidationError(w, err.Error())
		return nil, false
	}
	return body, true
}

// pyIntFromBody 允许 bool、整值浮点或整数字符串转为 int64。
func pyIntFromBody(v any) (int64, bool) {
	switch t := v.(type) {
	case bool:
		if t {
			return 1, true
		}
		return 0, true
	case float64:
		if t == float64(int64(t)) {
			return int64(t), true
		}
		return 0, false
	case json.Number:
		if i, err := t.Int64(); err == nil {
			return i, true
		}
		if f, err := t.Float64(); err == nil && f == float64(int64(f)) {
			return int64(f), true
		}
		return 0, false
	case string:
		if n, ok := pyInt(t); ok {
			return int64(n), true
		}
		return 0, false
	}
	return 0, false
}
