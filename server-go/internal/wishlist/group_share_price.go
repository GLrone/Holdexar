package wishlist

import (
	"context"
	"database/sql"
	"strings"
	"time"
)

const (
	shareLowDateLayout = "2006-01-02"
	sharePriceChunk    = 2000
)

// sharePrice 是一款游戏的价格摘要：国区现价、当前折扣与国区史低（标准版口径，与游戏详情史低一致）。
type sharePrice struct {
	PriceFen           *int64
	Discount           *int64
	HistoryLowFen      *int64
	HistoryLowDiscount *int64
	HistoryLowAt       string
	HlFlag             *int64
	HistoryLowState    string
}

func (s sharePrice) empty() bool {
	return s.PriceFen == nil && s.Discount == nil && s.HistoryLowFen == nil &&
		s.HistoryLowDiscount == nil && s.HistoryLowAt == "" && s.HlFlag == nil && s.HistoryLowState == ""
}

func sharePriceInt(v int64) *int64 {
	if v <= 0 {
		return nil
	}
	out := v
	return &out
}

func sharePriceDiscount(v int64) *int64 {
	if v <= 0 {
		return nil
	}
	if v > 100 {
		v = 100
	}
	out := v
	return &out
}

func sharePriceFlag(v int64) *int64 {
	if v < 1 || v > 3 {
		return nil
	}
	out := v
	return &out
}

func sharePriceState(raw string) string {
	state := strings.TrimSpace(raw)
	if state == "" || state == "unknown" {
		return ""
	}
	if r := []rune(state); len(r) > maxShareLowRune {
		state = string(r[:maxShareLowRune])
	}
	return state
}

func sharePriceDate(raw string) string {
	raw = strings.TrimSpace(raw)
	if len(raw) < 10 {
		return ""
	}
	day := raw[:10]
	if _, err := time.Parse(shareLowDateLayout, day); err != nil {
		return ""
	}
	return day
}

// sharePriceQuery 一次取出一批游戏的国区现价与国区史低（标准版、当前在售 sub 链）。列顺序固定，供 scanSharePriceRows 共用。
const sharePriceQuery = `WITH RECURSIVE
ids(appid) AS MATERIALIZED (SELECT value FROM json_each(?)),
sale_ranked AS (
  SELECT p.appid, p.sub_id, ROW_NUMBER() OVER (PARTITION BY p.appid ORDER BY p.updated_at DESC) AS rn
  FROM ids i JOIN game_current_prices p ON p.appid=i.appid
  WHERE p.region_code='CN' AND p.price_status='ok' AND p.sub_id IS NOT NULL
),
sale AS (SELECT appid, sub_id FROM sale_ranked WHERE rn=1 AND sub_id>0),
chain(appid, sub_id) AS (
  SELECT appid, sub_id FROM sale
  UNION
  SELECT c.appid, o.replaces_sub_id
  FROM chain c JOIN edition_overrides o ON o.appid=c.appid AND o.sub_id=c.sub_id
  WHERE o.replaces_sub_id IS NOT NULL AND o.replaces_sub_id>0
),
hist AS MATERIALIZED (
  SELECT h.appid, h.snapshot_at, h.id AS rid, h.discount_percent,
    COALESCE(h.cny_fen, CASE WHEN h.currency='CNY' THEN h.price END) AS fen
  FROM ids i JOIN game_price_history h ON h.appid=i.appid
  WHERE h.region_code='CN' AND h.price_status='ok'
    AND (h.is_gold IS NULL OR h.is_gold=0)
    AND (h.version_suffix IS NULL OR h.version_suffix='' OR LOWER(TRIM(h.version_suffix)) IN ('standard edition','standard digital edition'))
    AND (h.is_bundle IS NULL OR h.is_bundle=0)
    AND (h.product_unknown IS NULL OR h.product_unknown=0)
    AND (NOT EXISTS (SELECT 1 FROM sale s WHERE s.appid=h.appid)
      OR h.sub_id IN (SELECT c.sub_id FROM chain c WHERE c.appid=h.appid))
),
ranked AS (
  SELECT appid, fen, discount_percent, snapshot_at,
    ROW_NUMBER() OVER (PARTITION BY appid ORDER BY fen ASC, snapshot_at ASC, rid ASC) AS rn
  FROM hist WHERE fen>0
),
low AS (SELECT appid, fen, discount_percent, snapshot_at FROM ranked WHERE rn=1)
SELECT g.appid,
  COALESCE(cp.cny_fen, cp.price) AS price_fen,
  COALESCE(cp.discount_percent,0) AS discount,
  l.fen AS history_low_fen,
  COALESCE(l.discount_percent,0) AS history_low_discount,
  l.snapshot_at AS history_low_at,
  COALESCE(g.hl_flag,0) AS hl_flag,
  COALESCE(g.history_low_state,'') AS history_low_state
FROM ids i JOIN games g ON g.appid=i.appid
LEFT JOIN game_current_prices cp ON cp.appid=i.appid AND cp.region_code='CN' AND cp.price_status='ok'
LEFT JOIN low l ON l.appid=i.appid`

func scanSharePriceRows(rows *sql.Rows) (map[int64]sharePrice, error) {
	out := map[int64]sharePrice{}
	for rows.Next() {
		var (
			appid                       int64
			priceFen, discount          sql.NullInt64
			lowFen, lowDiscount, hlFlag sql.NullInt64
			lowAt, lowState             sql.NullString
		)
		if err := rows.Scan(&appid, &priceFen, &discount, &lowFen, &lowDiscount, &lowAt, &hlFlag, &lowState); err != nil {
			return nil, err
		}
		out[appid] = sharePrice{
			PriceFen:           sharePriceInt(priceFen.Int64),
			Discount:           sharePriceDiscount(discount.Int64),
			HistoryLowFen:      sharePriceInt(lowFen.Int64),
			HistoryLowDiscount: sharePriceDiscount(lowDiscount.Int64),
			HistoryLowAt:       sharePriceDate(lowAt.String),
			HlFlag:             sharePriceFlag(hlFlag.Int64),
			HistoryLowState:    sharePriceState(lowState.String),
		}
	}
	return out, rows.Err()
}

// sharePrices 读取一组游戏的实时价格摘要；ids 分块查询，避免单条 SQL 参数过大。
func (p *Pool) sharePrices(ctx context.Context, ids []int64) (map[int64]sharePrice, error) {
	out := map[int64]sharePrice{}
	for start := 0; start < len(ids); start += sharePriceChunk {
		end := start + sharePriceChunk
		if end > len(ids) {
			end = len(ids)
		}
		rows, err := p.DB.QueryContext(ctx, sharePriceQuery, poolJSON(ids[start:end]))
		if err != nil {
			return nil, err
		}
		chunk, err := scanSharePriceRows(rows)
		rows.Close()
		if err != nil {
			return nil, err
		}
		for appid, info := range chunk {
			out[appid] = info
		}
	}
	return out, nil
}

// itemSharePrices 读取导入分享时写入 follow_group_items 的价格快照（列顺序与 sharePriceQuery 一致）。
func (p *Pool) itemSharePrices(ctx context.Context, groupID int64, ids []int64) (map[int64]sharePrice, error) {
	out := map[int64]sharePrice{}
	for start := 0; start < len(ids); start += sharePriceChunk {
		end := start + sharePriceChunk
		if end > len(ids) {
			end = len(ids)
		}
		rows, err := p.DB.QueryContext(ctx,
			`SELECT appid,price_fen,discount,history_low_fen,history_low_discount,history_low_at,hl_flag,history_low_state
			 FROM follow_group_items WHERE group_id=? AND appid IN (SELECT value FROM json_each(?))`,
			groupID, poolJSON(ids[start:end]))
		if err != nil {
			return nil, err
		}
		chunk, err := scanSharePriceRows(rows)
		rows.Close()
		if err != nil {
			return nil, err
		}
		for appid, info := range chunk {
			out[appid] = info
		}
	}
	return out, nil
}

func optionalShareInt(v *int64) any {
	if v == nil {
		return nil
	}
	return *v
}

func applySharePriceToMap(m map[string]any, info sharePrice) {
	if info.PriceFen != nil {
		m["priceFen"] = *info.PriceFen
	}
	if info.Discount != nil {
		m["discount"] = *info.Discount
	}
	if info.HistoryLowFen != nil {
		m["historyLowFen"] = *info.HistoryLowFen
	}
	if info.HistoryLowDiscount != nil {
		m["historyLowDiscount"] = *info.HistoryLowDiscount
	}
	if info.HistoryLowAt != "" {
		m["historyLowAt"] = info.HistoryLowAt
	}
	if info.HlFlag != nil {
		m["hlFlag"] = *info.HlFlag
	}
	if info.HistoryLowState != "" {
		m["historyLowState"] = info.HistoryLowState
	}
}

func groupGameIDs(games []map[string]any) []int64 {
	ids := make([]int64, 0, len(games))
	for _, g := range games {
		if appid, ok := g["appid"].(int64); ok && appid > 0 {
			ids = append(ids, appid)
		}
	}
	return ids
}

// attachLiveGroupPrices 为本地分组（自动嗅探/捆绑包补充/自建）的游戏清单附加实时价格摘要。
func (p *Pool) attachLiveGroupPrices(ctx context.Context, games []map[string]any) error {
	if len(games) == 0 {
		return nil
	}
	prices, err := p.sharePrices(ctx, groupGameIDs(games))
	if err != nil {
		return err
	}
	for _, g := range games {
		if appid, ok := g["appid"].(int64); ok {
			if info, found := prices[appid]; found {
				applySharePriceToMap(g, info)
			}
		}
	}
	return nil
}

// applySharedSnapshots 为导入的分享分组清单附加分享时写入的价格快照（不查本地价格表）。
func (p *Pool) applySharedSnapshots(ctx context.Context, groupID int64, games []map[string]any) error {
	if len(games) == 0 {
		return nil
	}
	snapshots, err := p.itemSharePrices(ctx, groupID, groupGameIDs(games))
	if err != nil {
		return err
	}
	for _, g := range games {
		if appid, ok := g["appid"].(int64); ok {
			if info, found := snapshots[appid]; found {
				applySharePriceToMap(g, info)
			}
		}
	}
	return nil
}

func (g *GroupShareGame) applySharePrice(info sharePrice) {
	g.PriceFen, g.Discount = info.PriceFen, info.Discount
	g.HistoryLowFen, g.HistoryLowDiscount = info.HistoryLowFen, info.HistoryLowDiscount
	g.HistoryLowAt, g.HistoryLowState = info.HistoryLowAt, info.HistoryLowState
	g.HlFlag = info.HlFlag
}

// shareGameIsNewLow：折扣中、标记新史低且史低态有证据时为真（与游戏卡降级规则一致）。
func shareGameIsNewLow(g GroupShareGame) bool {
	if g.Discount == nil || *g.Discount <= 0 || g.HlFlag == nil || *g.HlFlag != 1 {
		return false
	}
	return g.HistoryLowState != "" && g.HistoryLowState != "unknown"
}
