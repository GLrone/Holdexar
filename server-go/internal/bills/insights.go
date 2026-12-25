package bills

import (
	"context"
	"database/sql"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

const marketDocument = `CASE WHEN NOT json_valid(market_json) THEN NULL
 WHEN json_type(market_json,'$.byCurrency')='array' THEN market_json END`

const ingamePurchase = `tx_type IN ('游戏内购买','游戏内物品购买','遊戲內物品購買','In-Game Purchase','ingame')
 AND NOT is_refund AND NOT is_gift AND sign=1`

type billPeriod struct {
	billAmounts
	Orders    int64 `json:"orders"`
	FxMissing int64 `json:"fxMissing"`
	Ingame    struct {
		Orders   int64    `json:"orders"`
		Missing  int64    `json:"missing"`
		SpendFen *int64   `json:"spendFen"`
		SharePct *float64 `json:"sharePct"`
	} `json:"ingame"`
	ingameFen int64
}

func (p *billPeriod) finish() {
	p.NetFen = p.SpendFen - p.RefundFen
	if p.Ingame.Orders > 0 && p.Ingame.Missing == p.Ingame.Orders {
		return
	}
	p.Ingame.SpendFen = &p.ingameFen
	// 退款无法可靠拆回具体购买类型，占比统一用退款前已折算的购买总额。
	if p.SpendFen > 0 {
		share := math.Round(float64(p.ingameFen)*1000/float64(p.SpendFen)) / 10
		p.Ingame.SharePct = &share
	}
}

type marketSummary struct {
	Head         string           `json:"head"`
	ByCurrency   []marketCurrency `json:"byCurrency"`
	Unclassified int              `json:"unclassified"`
}

type marketCurrency struct {
	Currency string  `json:"currency"`
	Income   float64 `json:"income"`
	Expense  float64 `json:"expense"`
	Net      float64 `json:"net"`
}

var marketSign = strings.NewReplacer("−", "-", "－", "-", "＋", "+", "￥", "¥")

func (s *marketSummary) record(raw string) {
	change := marketSign.Replace(reportText(raw))
	if len(change) < 2 || !strings.ContainsAny(change[:1], "+-") || strings.ContainsAny(change[1:], "+-") {
		s.Unclassified++
		return
	}
	value, currency := parseReportMoney(change)
	if currency == "" {
		s.Unclassified++
		return
	}
	i, ok := slices.BinarySearchFunc(s.ByCurrency, currency, func(c marketCurrency, code string) int {
		return strings.Compare(c.Currency, code)
	})
	if !ok {
		s.ByCurrency = slices.Insert(s.ByCurrency, i, marketCurrency{Currency: currency})
	}
	row := &s.ByCurrency[i]
	// 汇总行只计一次钱包变动，按千分之一原币累加以保留三位小数币种。
	if value > 0 {
		row.Income += math.Round(value * 1000)
	} else {
		row.Expense -= math.Round(value * 1000)
	}
}

func (s *marketSummary) finish() {
	for i := range s.ByCurrency {
		row := &s.ByCurrency[i]
		row.Net = (row.Income - row.Expense) / 1000
		row.Income /= 1000
		row.Expense /= 1000
	}
}

type discountCounts struct {
	Full    int `json:"full"`
	Under25 int `json:"under25"`
	From25  int `json:"from25"`
	From50  int `json:"from50"`
	From75  int `json:"from75"`
	Unknown int `json:"unknown"`
}

var orderDiscount = regexp.MustCompile(`^[-−－]?\s*(100|[0-9]{1,2})\s*[%％]$`)

func purchaseDiscounts(ctx context.Context, tx *sql.Tx, id int64) (discountCounts, error) {
	var result discountCounts
	rows, err := tx.QueryContext(ctx, `SELECT discount_pct, COUNT(*) FROM bill_game_txs
WHERE import_id=? AND tx_type IN ('购买','Purchase','buy') AND sign=1 AND NOT is_refund AND NOT is_gift
AND COALESCE(gift_to_json,'') IN ('','[]','null') GROUP BY discount_pct`, id)
	if err != nil {
		return result, err
	}
	defer rows.Close()
	for rows.Next() {
		var raw string
		var n int
		if err := rows.Scan(&raw, &n); err != nil {
			return result, err
		}
		match := orderDiscount.FindStringSubmatch(reportText(raw))
		if match == nil {
			result.Unknown += n
			continue
		}
		pct, _ := strconv.Atoi(match[1])
		switch {
		case pct == 0:
			result.Full += n
		case pct < 25:
			result.Under25 += n
		case pct < 50:
			result.From25 += n
		case pct < 75:
			result.From50 += n
		default:
			result.From75 += n
		}
	}
	return result, rows.Err()
}
