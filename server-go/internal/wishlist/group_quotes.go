package wishlist

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"maps"
	"math"
	"slices"
	"strings"
)

type groupQuote struct {
	AppID     int64  `json:"appid"`
	Status    string `json:"status"`
	Family    bool   `json:"family,omitempty"`
	SubID     int64  `json:"subId,omitempty"`
	Price     int64  `json:"price,omitempty"`
	Original  int64  `json:"original,omitempty"`
	Duplicate bool   `json:"duplicate,omitempty"`
	EndTs     int64  `json:"endTs,omitempty"`
}

type groupTotal struct {
	Region     string `json:"region"`
	Currency   string `json:"currency"`
	Count      int    `json:"count"`
	Excluded   int    `json:"excluded"`
	Duplicates int    `json:"duplicates"`
	Family     int    `json:"family"`
	Amount     int64  `json:"amount"`
	Original   *int64 `json:"original"`
	Saved      *int64 `json:"saved"`
	CNYFen     *int64 `json:"cnyFen"`
	SavingFen  *int64 `json:"savingFen"`
	Reason     string `json:"reason"`
	Best       bool   `json:"best"`
}

type groupQuotes struct {
	Currency     string       `json:"currency"`
	PrimaryBound bool         `json:"primaryBound"`
	Items        []groupQuote `json:"items"`
	Totals       []groupTotal `json:"totals"`
	EndTs        int64        `json:"endTs,omitempty"`
}

type groupMarket struct {
	currency string
	rate     float64
	items    []groupQuote
}

func (s *Service) groupQuotes(ctx context.Context, region string, ids, selected []int64) (*groupQuotes, error) {
	if len(ids) == 0 || len(ids) > maxShareGames || len(selected) > maxShareGames || slices.ContainsFunc(ids, func(id int64) bool { return id < 1 || id > maxSteamAppID }) {
		return nil, &InputError{"游戏编号或数量无效"}
	}
	ids = cleanPoolIDs(ids)
	region = strings.ToLower(strings.TrimSpace(region))
	picked := make(map[int64]bool, len(selected))
	for _, id := range selected {
		picked[id] = true
	}
	selected = slices.DeleteFunc(slices.Clone(ids), func(id int64) bool { return !picked[id] })
	if len(selected) != len(picked) {
		return nil, &InputError{"请只勾选清单内的游戏"}
	}
	ownership, err := s.Ownership(ctx, ids, true)
	if err != nil {
		return nil, err
	}
	owners, ok := ownership["ownerships"].(map[int64]any)
	if !ok {
		return nil, errors.New("游戏归属信息格式无效")
	}
	result := &groupQuotes{PrimaryBound: ownership["primaryBound"] == true, Totals: []groupTotal{}}
	markets := map[string]*groupMarket{}
	rows, err := s.pool.DB.QueryContext(ctx, `
SELECT i.value,r.code,r.currency,CASE WHEN r.currency='CNY' THEN 1 ELSE coalesce(f.rate_to_cny,0) END,g.removed_at IS NOT NULL,
 COALESCE(p.price_status,''),COALESCE(p.attempt_outcome,''),COALESCE(p.steam_answer,''),
 COALESCE(p.currency,''),p.price,COALESCE(p.sub_id,0),coalesce(p.original_price,0),
 CASE WHEN p.discount_percent>0 THEN COALESCE(p.discount_end_ts,0) ELSE 0 END
FROM crawl_regions r CROSS JOIN json_each(CASE WHEN r.code=? THEN ? ELSE ? END) i
LEFT JOIN fx_rates f ON f.currency_code=r.currency
LEFT JOIN games g ON g.appid=i.value
LEFT JOIN game_current_prices p ON p.appid=i.value AND p.region_code=UPPER(r.code)
WHERE r.code=? OR p.appid IS NOT NULL ORDER BY r.code,i.key`, region, poolJSON(ids), poolJSON(selected), region)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	now := s.pool.now().Unix()
	for rows.Next() {
		var q groupQuote
		var removed bool
		var status, attempt, answer, currency, code, expected string
		var price sql.NullInt64
		var subID, end, original int64
		var rate float64
		if err := rows.Scan(&q.AppID, &code, &expected, &rate, &removed, &status, &attempt, &answer, &currency, &price, &subID, &original, &end); err != nil {
			return nil, err
		}
		owner, _ := owners[q.AppID].(map[string]any)
		q.Family = owner["type"] == "family"
		switch {
		case owner["type"] == "owned":
			q.Status = "owned"
			delete(picked, q.AppID)
		case removed || status == "locked" || status == "blocked" || answer == "no_options":
			q.Status = "unavailable"
		case status != "ok" || attempt == "failed" || !price.Valid || price.Int64 < 0 || !strings.EqualFold(currency, expected):
			q.Status = "missing"
		case end > 0 && end <= now:
			q.Status = "expired"
		case price.Int64 == 0:
			q.Status = "free"
		case subID <= 0:
			q.Status = "unknown"
		default:
			q.Status, q.Price, q.SubID, q.EndTs = "priced", price.Int64, subID, max(0, end)
			if original >= q.Price {
				q.Original = original
			}
			if end > 0 && (result.EndTs == 0 || end < result.EndTs) {
				result.EndTs = end
			}
		}
		if markets[code] == nil {
			markets[code] = &groupMarket{currency: expected, rate: rate}
		}
		markets[code].items = append(markets[code].items, q)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if markets[region] == nil {
		return nil, &InputError{"地区无效"}
	}
	result.Currency, result.Items = markets[region].currency, markets[region].items
	slices.SortStableFunc(result.Items, func(a, b groupQuote) int {
		if a.EndTs == 0 || b.EndTs == 0 {
			return cmp.Compare(b.EndTs, a.EndTs)
		}
		return cmp.Compare(a.EndTs, b.EndTs)
	})
	if len(picked) > 0 {
		result.Totals = compareMarkets(region, markets, picked)
	}
	return result, nil
}

// 只比较每款游戏都能对应同一商品的完整订单。
func compareMarkets(region string, markets map[string]*groupMarket, picked map[int64]bool) []groupTotal {
	base, products := markets[region].subtotal(region, picked)
	totals := []groupTotal{base}
	for code, market := range markets {
		if code == region {
			continue
		}
		total, ids := market.subtotal(code, picked)
		if total.Reason == "" {
			switch {
			case base.Reason != "":
				total.Reason = "baseline"
			case !maps.Equal(ids, products):
				total.Reason = "edition"
			default:
				difference := *base.CNYFen - *total.CNYFen
				total.SavingFen = &difference
			}
		}
		totals = append(totals, total)
	}
	slices.SortFunc(totals[1:], func(a, b groupTotal) int {
		if a.Reason == "" && b.Reason == "" {
			if d := cmp.Compare(*a.CNYFen, *b.CNYFen); d != 0 {
				return d
			}
		}
		if d := cmp.Compare(a.Excluded, b.Excluded); d != 0 {
			return d
		}
		if d := cmp.Compare(a.Reason, b.Reason); d != 0 {
			return d
		}
		return cmp.Compare(a.Region, b.Region)
	})
	if len(totals) > 1 && totals[1].Reason == "" {
		lowest := min(*base.CNYFen, *totals[1].CNYFen)
		for i, t := range totals {
			totals[i].Best = t.Reason == "" && *t.CNYFen == lowest
		}
	}
	return totals
}

func (m *groupMarket) subtotal(code string, picked map[int64]bool) (groupTotal, map[int64]int64) {
	t := groupTotal{Region: code, Currency: m.currency, Excluded: len(picked)}
	ids := map[int64]int64{}
	products := map[int64]groupQuote{}
	conflicts := map[int64]bool{}
	for _, q := range m.items {
		if !picked[q.AppID] || q.Status != "priced" {
			continue
		}
		if prev, ok := products[q.SubID]; ok && (prev.Price != q.Price || prev.Original != q.Original) {
			conflicts[q.SubID] = true
		}
		products[q.SubID] = q
	}
	clear(products)
	var original int64
	known := true
	for i, q := range m.items {
		if !picked[q.AppID] {
			continue
		}
		if q.Family {
			t.Family++
		}
		if q.Status != "priced" {
			continue
		}
		if conflicts[q.SubID] {
			m.items[i] = groupQuote{AppID: q.AppID, Family: q.Family, Status: "conflict"}
			continue
		}
		t.Excluded--
		ids[q.AppID] = q.SubID
		if _, ok := products[q.SubID]; ok {
			t.Duplicates++
			m.items[i].Duplicate = true
			continue
		}
		products[q.SubID] = q
		t.Count++
		t.Amount += q.Price
		original += q.Original
		known = known && q.Original > 0
	}
	if t.Count > 0 && known {
		saved := original - t.Amount
		t.Original = &original
		t.Saved = &saved
	}
	if t.Count > 0 && m.rate > 0 {
		fen := math.RoundToEven(float64(t.Amount) * m.rate)
		if fen < math.MaxInt64 {
			v := int64(fen)
			t.CNYFen = &v
		}
	}
	switch {
	case len(conflicts) > 0:
		t.Reason = "conflict"
	case t.Excluded > 0:
		t.Reason = "incomplete"
	case t.CNYFen == nil:
		t.Reason = "rate"
	}
	return t, ids
}
