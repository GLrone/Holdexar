package games

import (
	"context"
	"net/http"
	"sync"
	"time"

	"holdexar/server-go/internal/httpx"
)

// 国区史低只对标准版及其替代链比较，首次记录不作历史依据。
const quotePrices = `WITH RECURSIVE ids(appid,pos) AS MATERIALIZED (
 SELECT value,key FROM json_each(?)
), current AS MATERIALIZED (
 SELECT i.appid,i.pos,coalesce(nullif(g.name_cn,''),g.name,'') title,g.history_low_state,
   CASE WHEN cp.price_status='ok' AND g.removed_at IS NULL
     AND (coalesce(cp.discount_percent,0)<=0 OR coalesce(cp.discount_end_ts,0)<=0 OR cp.discount_end_ts>unixepoch()) THEN COALESCE(cp.cny_fen,CASE WHEN cp.currency='CNY' THEN cp.price END) END steam,
   CASE WHEN cp.sub_id>0 THEN cp.sub_id END sub
 FROM ids i LEFT JOIN games g ON g.appid=i.appid
 LEFT JOIN game_current_prices cp ON cp.appid=i.appid AND cp.region_code='CN'
), chain(appid,sub) AS (
 SELECT appid,sub FROM current WHERE sub IS NOT NULL
 UNION
 SELECT o.appid,o.replaces_sub_id FROM edition_overrides o JOIN chain c ON o.appid=c.appid AND o.sub_id=c.sub
 WHERE o.replaces_sub_id>0
), hist AS (
 SELECT h.appid,h.snapshot_at,COALESCE(h.cny_fen,CASE WHEN h.currency='CNY' THEN h.price END) fen
 FROM current c CROSS JOIN game_price_history h ON c.appid=h.appid
 WHERE c.history_low_state IN ('not_low','recorded_low','confirmed_low')
 AND h.region_code='CN' AND h.price_status='ok' AND ` + standardProductCond + `
 AND (c.sub IS NULL OR h.sub_id IN (SELECT sub FROM chain x WHERE x.appid=c.appid))
), lowest AS (
 SELECT appid,min(fen) low FROM hist WHERE fen>0 AND snapshot_at IS NOT NULL GROUP BY appid HAVING COUNT(DISTINCT snapshot_at)>1
)
SELECT c.appid,c.title,c.sub,c.steam,l.low FROM current c LEFT JOIN lowest l ON c.appid=l.appid ORDER BY c.pos`

func (f *cdkFetcher) prices(ctx context.Context, ids []int64) ([]marketQuote, error) {
	rows, err := f.db.QueryContext(ctx, quotePrices, catalogJSON(ids))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]marketQuote, 0, len(ids))
	for rows.Next() {
		var q marketQuote
		if err := rows.Scan(&q.AppID, &q.Title, &q.SubID, &q.SteamFen, &q.LowFen); err != nil {
			return nil, err
		}
		items = append(items, q)
	}
	return items, rows.Err()
}

func (f *cdkFetcher) useMarketRows(items []marketQuote) {
	f.mu.Lock()
	defer f.mu.Unlock()
	type candidate struct {
		row marketRow
		at  time.Time
	}
	latest := map[cdkCacheKey]candidate{}
	unique := map[int64]cdkCacheKey{}
	for _, index := range f.pages {
		for _, row := range index.rows {
			key := row.key()
			if _, ok := f.cache[key]; !ok {
				continue
			}
			// 没有本地版本号时只允许沿用唯一商品的行情。
			if old, ok := unique[row.AppID]; ok && old != key {
				unique[row.AppID] = cdkCacheKey{}
			} else {
				unique[row.AppID] = key
			}
			if index.at.After(latest[key].at) {
				latest[key] = candidate{row, index.at}
			}
		}
	}
	for i, q := range items {
		key := q.key()
		if q.SubID == nil {
			key = unique[q.AppID]
		}
		match, ok := latest[key]
		if !ok {
			continue
		}
		items[i].marketRow = match.row
		if q.Title != "" {
			items[i].Title = q.Title
		}
	}
}

func (h *handler) handleMarketQuotes(w http.ResponseWriter, r *http.Request) {
	var in struct {
		AppIDs    []int64 `json:"appids"`
		Refresh   bool    `json:"refresh"`
		LocalOnly bool    `json:"localOnly"`
	}
	if err := httpx.DecodeJSON(w, r, 8192, &in); err != nil || len(in.AppIDs) == 0 || len(in.AppIDs) > 100 {
		httpx.WriteValidationError(w, "请提供 1 到 100 个游戏编号")
		return
	}
	for _, id := range in.AppIDs {
		if id <= 0 || id > 4294967295 {
			httpx.WriteValidationError(w, "游戏编号无效")
			return
		}
	}
	mode := quoteCurrent
	if in.LocalOnly {
		mode = quoteLocal
	} else if in.Refresh {
		mode = quoteRefresh
	}
	items, err := h.cdk.prices(r.Context(), cleanCatalogIDs(in.AppIDs))
	if err != nil {
		if h.writes != nil && h.writes.Log != nil {
			h.writes.Log("SteamPY 读取本地比价失败 │ %v", err)
		}
		writeJSON(w, http.StatusInternalServerError, detailNull())
		return
	}
	h.cdk.useMarketRows(items)
	ctx := r.Context()
	for i := range items {
		if items[i].SubID == nil && items[i].AppID > 0 {
			if sub, err := h.cdk.resolveSubID(ctx, items[i].AppID); err == nil && sub != nil {
				items[i].SubID = sub
			}
		}
	}
	sem := make(chan struct{}, 6)
	var wg sync.WaitGroup
	for i := range items {
		if !acquireSem(ctx, sem) {
			break
		}
		wg.Go(func() {
			defer func() { <-sem }()
			items[i].apply(h.cdk.quote(ctx, items[i].key(), mode))
		})
	}
	wg.Wait()
	if !in.LocalOnly && h.writes != nil && h.writes.Log != nil {
		listed, stale := 0, 0
		for _, q := range items {
			if q.Stale {
				stale++
			} else if q.Status == "listed" {
				listed++
			}
		}
		h.writes.Log("SteamPY 比价 │ 游戏=%d 有报价=%d 未更新=%d", len(items), listed, stale)
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}
