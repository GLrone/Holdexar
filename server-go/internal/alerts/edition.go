package alerts

import (
	"context"

	"holdexar/server-go/internal/edition"
	"holdexar/server-go/internal/notifications"
)

// 同价不重复写历史，只有本区本轮确实看到的购买项才能沿用最近一次 Steam 报价。
const editionQuotes = `WITH wanted AS (
 SELECT key AS idx, value->>'appid' AS appid, value->>'region' AS region,
        value->>'$.config.subId' AS sub, value->>'$.config.currency' AS currency,
        value->>'$.config.windowDays' AS days
 FROM json_each(?)
)
SELECT w.idx, g.appid, g.name AS gameName, g.header_image AS headerImage, p.region_code AS region,
       h.currency, h.sub_id AS subId, h.price, h.original_price AS originalPrice, h.discount_percent AS discount,
       h.price_status AS status, h.cny_fen AS cnyFen, CAST(p.updated_at AS TEXT) AS observedAt, h.id AS observationId,
       coalesce(nullif(sc.edition_label,''), nullif(h.version_suffix,''), '#'||h.sub_id) AS editionLabel,
       min(b.price) AS baselineLow, count(b.id) AS points, min(b.snapshot_at) AS firstAt, max(b.snapshot_at) AS lastAt
FROM wanted w
JOIN games g ON g.appid=w.appid
JOIN game_current_prices p ON p.appid=w.appid AND p.region_code=w.region AND p.currency=w.currency
JOIN game_sub_catalog sc ON sc.appid=w.appid AND sc.sub_id=w.sub
JOIN game_price_history h ON h.id=(
 SELECT id FROM game_price_history
 WHERE appid=w.appid AND region_code=w.region AND sub_id=w.sub AND source='steam' AND snapshot_at<=p.updated_at
 ORDER BY snapshot_at DESC, id DESC LIMIT 1
)
LEFT JOIN game_price_history b ON b.appid=w.appid AND b.region_code=w.region AND b.sub_id=w.sub
 AND b.currency=w.currency AND b.price_status='ok' AND b.price>0 AND b.source IN ('steam','community')
 AND b.product_unknown=0 AND b.is_bundle=0 AND b.snapshot_at<p.updated_at
 AND (w.days IS NULL OR b.snapshot_at>=datetime(p.updated_at, '-'||w.days||' days'))
WHERE p.price_status='ok' AND p.attempt_outcome='success' AND p.steam_answer='ok'
 AND p.price>0 AND p.sub_id>0 AND p.updated_at=p.last_success_at
 AND sc.is_upgrade=0 AND sc.is_bundle=0 AND sc.edition_key<>?
 AND h.currency=w.currency AND h.price_status='ok' AND h.price>0 AND h.is_bundle=0 AND h.product_unknown=0
 AND ((p.observed_sub_ids IS NULL AND h.snapshot_at=p.updated_at)
      OR w.sub IN (SELECT value FROM json_each(p.observed_sub_ids)))
GROUP BY w.idx`

func evaluateEditions(ctx context.Context, q query, rules []map[string]any) ([]map[string]any, error) {
	raw, err := jsonText(rules)
	if err != nil {
		return nil, err
	}
	rows, err := maps(ctx, q, editionQuotes, raw, edition.AddOnKey)
	if err != nil {
		return nil, err
	}
	quotes := make(map[int64]map[string]any, len(rows))
	for _, row := range rows {
		if edition.ClassifySuffix(text(row["editionLabel"]), false, false).IsUpgrade || row["currency"] != notifications.CurrencyForRegion(text(row["region"])) {
			continue
		}
		idx, ok := row["idx"].(int64)
		if !ok {
			continue
		}
		quotes[idx] = row
	}
	results := make([]map[string]any, len(rules))
	for i, r := range rules {
		current := quotes[int64(i)]
		history := map[string]any{}
		if current == nil {
			config := obj(r["config"])
			current = map[string]any{"appid": r["appid"], "region": r["region"], "editionLabel": config["editionLabel"], "currentKnown": false}
		} else {
			current["currentKnown"] = true
			current["observedAt"] = iso(current["observedAt"])
			for _, key := range []string{"baselineLow", "points", "firstAt", "lastAt"} {
				history[key] = current[key]
				delete(current, key)
			}
		}
		results[i] = EvaluateRule(r, current, history)
	}
	return results, nil
}
