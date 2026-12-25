package games

import (
	"encoding/json"
	"net/http"
	"slices"
	"time"

	"holdexar/server-go/internal/timeutil"
)

type discountPattern struct {
	AsOf       string   `json:"asOf"`
	Currency   string   `json:"currency"`
	Price      string   `json:"price"`
	Lowest     string   `json:"lowest"`
	OnSale     bool     `json:"onSale"`
	Dates      []string `json:"dates"`
	MedianDays float64  `json:"medianDays,omitempty"`
	EndsAt     *int64   `json:"endsAt,omitempty"`
	Advice     string   `json:"advice"`
	AboveLow   string   `json:"aboveLow,omitempty"`
}

// 关注清单按页读取国区在售商品，与详情共用同一轮次判定。
func (h *handler) discountPatterns(w http.ResponseWriter, r *http.Request) {
	ids := decodeGameIDs(w, r, 120)
	if ids == nil {
		return
	}
	raw, _ := json.Marshal(ids)
	rows, err := h.db.QueryContext(r.Context(), `SELECT c.appid, c.sub_id, c.price, c.currency, c.discount_percent,
		COALESCE(c.last_success_at, c.updated_at, ''), c.discount_end_ts, COALESCE(c.attempt_outcome='failed',0), COALESCE(p.snapshot_at, ''), p.price, p.discount_percent
		FROM game_current_prices c LEFT JOIN game_price_history p
		ON p.appid=c.appid AND p.region_code=c.region_code AND p.sub_id=c.sub_id AND p.currency=c.currency
		AND p.price_status='ok' AND NOT COALESCE(p.product_unknown,0) AND NOT COALESCE(p.is_bundle,0)
		AND p.snapshot_at >= date(COALESCE(c.last_success_at,c.updated_at),'-366 days')
		WHERE c.region_code='CN' AND c.price_status='ok' AND c.sub_id>0 AND c.price>0
		AND c.appid IN (SELECT value FROM json_each(?)) ORDER BY c.appid,p.snapshot_at,p.id`, string(raw))
	if err != nil {
		writeJSON(w, 500, detailNull())
		return
	}
	defer rows.Close()
	out := make(map[int64]*discountPattern)
	var appid, sub int64
	var current historyRowRead
	var history []historyRowRead
	flush := func() {
		if pattern := observedDiscounts(history, sub, current); pattern != nil {
			out[appid] = pattern
		}
		history = history[:0]
	}
	for rows.Next() {
		var id, offer int64
		var now, past historyRowRead
		if err := rows.Scan(&id, &offer, &now.price, &now.currency, &now.discount, &now.snapshotAt,
			&now.endsAt, &now.failed, &past.snapshotAt, &past.price, &past.discount); err != nil {
			writeJSON(w, 500, detailNull())
			return
		}
		if id != appid {
			flush()
			appid, sub, current = id, offer, now
		}
		if past.snapshotAt != "" {
			past.subID, past.currency = &offer, now.currency
			history = append(history, past)
		}
	}
	if rows.Err() != nil {
		writeJSON(w, 500, detailNull())
		return
	}
	flush()
	writeJSON(w, 200, out)
}

// 只比较同一商品的原币报价，未打折时以最近一次折扣价为参照。
func observedDiscounts(rows []historyRowRead, sub int64, current historyRowRead) *discountPattern {
	if sub <= 0 {
		return nil
	}
	var quotes []historyRowRead
	for _, r := range rows {
		if !r.isBundle && r.subID != nil && *r.subID == sub && r.price != nil && *r.price > 0 && r.currency != nil && *r.currency != "" {
			quotes = append(quotes, r)
		}
	}
	if current.snapshotAt != "" {
		if current.price == nil || *current.price <= 0 || current.currency == nil || *current.currency == "" {
			return nil
		}
		for len(quotes) > 0 && quotes[len(quotes)-1].snapshotAt >= current.snapshotAt {
			quotes = quotes[:len(quotes)-1]
		}
		quotes = append(quotes, current)
	}
	if len(quotes) == 0 {
		return nil
	}
	last := quotes[len(quotes)-1]
	asOf, ok := timeutil.ParseStored(last.snapshotAt)
	if !ok {
		return nil
	}
	start := asOf.AddDate(-1, 0, 0).Format(time.DateOnly)
	currency := *last.currency
	sale := func(r historyRowRead) bool { return r.discount != nil && *r.discount > 0 }
	var target, lowest int64
	for _, r := range quotes {
		if *r.currency == currency && r.snapshotAt >= start && sale(r) {
			target = *r.price
			if lowest == 0 || target < lowest {
				lowest = target
			}
		}
	}
	if target == 0 {
		return nil
	}
	p := &discountPattern{
		AsOf: asOf.Format(time.DateOnly), Currency: currency, OnSale: sale(last),
		Price: FormatMinorUnits(target, currency), Lowest: FormatMinorUnits(lowest, currency),
	}
	var intervals []int
	var previous time.Time
	inRange := false
	lastOnSale, rounds := false, 0
	for _, r := range quotes {
		if *r.currency != currency || r.snapshotAt < start {
			continue
		}
		day, valid := timeutil.ParseStored(r.snapshotAt)
		if !valid {
			continue
		}
		if sale(r) && !lastOnSale {
			rounds++
		}
		lastOnSale = sale(r)
		qualifies := sale(r) && *r.price <= target
		if qualifies && !inRange {
			day = time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, day.Location())
			if !day.Equal(previous) {
				if !previous.IsZero() {
					intervals = append(intervals, int(day.Sub(previous)/(24*time.Hour)))
				}
				p.Dates = append(p.Dates, day.Format(time.DateOnly))
				previous = day
			}
		}
		inRange = qualifies
	}
	if len(p.Dates) == 0 {
		return nil
	}
	if len(intervals) >= 2 {
		slices.Sort(intervals)
		p.MedianDays = float64(intervals[(len(intervals)-1)/2]+intervals[len(intervals)/2]) / 2
	}
	if p.OnSale {
		p.EndsAt = current.endsAt
	}
	p.Advice = p.advice(current, lowest, rounds, timeutil.Now())
	return p
}

func (p *discountPattern) advice(current historyRowRead, low int64, rounds int, now time.Time) string {
	if current.price == nil || current.discount == nil || current.snapshotAt == "" {
		return "historical"
	}
	_, age, fresh := freshnessOf(&current.snapshotAt, now)
	if current.failed || age == nil || *age < 0 || fresh == "stale" ||
		p.EndsAt != nil && *p.EndsAt > 0 && *p.EndsAt <= now.Unix() {
		return "refresh"
	}
	gap := *current.price - low
	if gap > 0 {
		p.AboveLow = FormatMinorUnits(gap, p.Currency)
	}
	switch {
	case p.OnSale && rounds < 2:
		return "limited"
	case gap <= 0:
		return "buyLow"
	case !p.OnSale:
		return "waitSale"
	case p.MedianDays >= 60 && gap <= low/20:
		return "buyNear"
	case p.MedianDays > 0 && p.MedianDays < 60:
		return "waitFrequent"
	default:
		return "waitLow"
	}
}
