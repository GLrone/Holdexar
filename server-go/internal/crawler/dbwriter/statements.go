package dbwriter

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"

	"holdexar/server-go/internal/derived"
)

type missingKey struct {
	appid int64
	cc    string
}

// gameUpsertSQL 批量 UPSERT games（冲突保留 created_at）；hasFree 时额外携带免费态两列。
func gameUpsertSQL(hasFree bool) string {
	set := `name=excluded.name, name_en=excluded.name_en, type=excluded.type,
header_image=excluded.header_image, store_url=excluded.store_url,
chinese_support=excluded.chinese_support, family_sharing=excluded.family_sharing,
trading_cards=excluded.trading_cards, release_date=excluded.release_date,
is_adult=excluded.is_adult, is_visual_novel=excluded.is_visual_novel,
developers=excluded.developers, publishers=excluded.publishers,
positive_rate=excluded.positive_rate, positive_reviews=excluded.positive_reviews,
review_count=excluded.review_count, updated_at=excluded.updated_at`
	cols := `appid, name, name_en, type, header_image, store_url, chinese_support,
family_sharing, trading_cards, is_epic, is_hb, hl_flag, pp_flag, diff_fen,
is_adult, is_visual_novel, release_date, removed_strikes, developers, publishers,
positive_rate, positive_reviews, review_count, view_count, created_at, updated_at`
	extra := ""
	if hasFree {
		cols += ", free_kind, promo_end_at"
		extra = ",?,?"
		set += ", free_kind=excluded.free_kind, promo_end_at=excluded.promo_end_at"
	}
	return "INSERT INTO games (" + cols + ") VALUES (" +
		inPlaceholders(26) + extra +
		") ON CONFLICT(appid) DO UPDATE SET " + set
}

func upsertGames(ctx context.Context, conn *sql.Conn, rows []gameRowValues, hasFree bool) error {
	stmt, err := conn.PrepareContext(ctx, gameUpsertSQL(hasFree))
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, r := range rows {
		args := []any{
			r.appid, r.name, r.nameEn, r.typ, r.headerImage, r.storeURL,
			r.chineseSupp, r.familySharing, r.tradingCards, r.isEpic, r.isHb,
			r.hlFlag, r.ppFlag, r.diffFen, r.isAdult, r.isVisualNovel,
			r.releaseDate, r.removedStrik, r.developers, r.publishers,
			r.positiveRate, r.positiveRev, r.reviewCount, r.viewCount,
			r.createdAt, r.updatedAt,
		}
		if hasFree {
			args = append(args, r.freeKind, r.promoEnd)
		}
		if _, err := stmt.ExecContext(ctx, args...); err != nil {
			return err
		}
	}
	return nil
}

// currentUpsertSQL 冲突且 excluded.attempt_outcome='failed' 时保留旧价格字段与 last_success_at；
// fail_count 不进 SET 防误清（新行初值 0）。
const currentUpsertSQL = `INSERT INTO game_current_prices
(appid, region_code, currency, price, original_price, discount_percent, sub_id,
price_status, fail_count, cny_fen, discount_end_ts, updated_at, attempt_outcome, steam_answer, last_success_at, observed_sub_ids)
VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
ON CONFLICT(appid, region_code) DO UPDATE SET
observed_sub_ids=CASE WHEN excluded.attempt_outcome='failed' THEN game_current_prices.observed_sub_ids ELSE excluded.observed_sub_ids END,
currency=CASE WHEN excluded.attempt_outcome='failed' THEN game_current_prices.currency ELSE excluded.currency END,
price=CASE WHEN excluded.attempt_outcome='failed' THEN game_current_prices.price ELSE excluded.price END,
original_price=CASE WHEN excluded.attempt_outcome='failed' THEN game_current_prices.original_price ELSE excluded.original_price END,
discount_percent=CASE WHEN excluded.attempt_outcome='failed' THEN game_current_prices.discount_percent ELSE excluded.discount_percent END,
sub_id=CASE WHEN excluded.attempt_outcome='failed' THEN game_current_prices.sub_id ELSE excluded.sub_id END,
price_status=excluded.price_status,
cny_fen=CASE WHEN excluded.attempt_outcome='failed' THEN game_current_prices.cny_fen ELSE excluded.cny_fen END,
discount_end_ts=CASE WHEN excluded.attempt_outcome='failed' THEN game_current_prices.discount_end_ts ELSE excluded.discount_end_ts END,
updated_at=excluded.updated_at,
attempt_outcome=excluded.attempt_outcome,
steam_answer=excluded.steam_answer,
last_success_at=CASE WHEN excluded.attempt_outcome='failed' THEN game_current_prices.last_success_at ELSE excluded.last_success_at END`

func upsertCurrentPrices(ctx context.Context, conn *sql.Conn, rows []currentRow) error {
	stmt, err := conn.PrepareContext(ctx, currentUpsertSQL)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for start := 0; start < len(rows); start += insertChunkRows {
		end := min(start+insertChunkRows, len(rows))
		for _, r := range rows[start:end] {
			var cnyFen, discountEnd any
			if r.cnyFen != nil {
				cnyFen = *r.cnyFen
			}
			if r.discountEnd != nil {
				discountEnd = *r.discountEnd
			}
			if _, err := stmt.ExecContext(ctx,
				r.appid, r.region, r.currency, r.price, r.original,
				r.discount, r.subID, r.status, int64(0), cnyFen, discountEnd,
				r.updatedAt, r.attemptOutcome, r.steamAnswer, r.lastSuccessAt, r.observedSubs,
			); err != nil {
				return err
			}
		}
	}
	return nil
}

// historyUpsertSQL 冲突键为 (appid,region_code,snapshot_at,sub_id,price,is_gold)；
// 冲突时 steam_event_key 优先保留旧值，促销详情优先新值并回退旧值。
const historyUpsertSQL = `INSERT INTO game_price_history
(appid, region_code, currency, price, original_price, discount_percent, sub_id,
is_gold, version_suffix, is_bundle, price_status, cny_fen, discount_end_ts,
discount_desc, bundle_id, bundle_discount_pct, steam_event_key, source, snapshot_at)
VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
ON CONFLICT(appid, region_code, snapshot_at, COALESCE(sub_id, -1), COALESCE(price, 0), COALESCE(is_gold, 0)) DO UPDATE SET
currency=excluded.currency,
original_price=excluded.original_price,
discount_percent=excluded.discount_percent,
version_suffix=excluded.version_suffix,
is_bundle=excluded.is_bundle,
price_status=excluded.price_status,
cny_fen=excluded.cny_fen,
discount_end_ts=excluded.discount_end_ts,
steam_event_key=COALESCE(game_price_history.steam_event_key, excluded.steam_event_key),
discount_desc=COALESCE(excluded.discount_desc, game_price_history.discount_desc),
bundle_id=COALESCE(excluded.bundle_id, game_price_history.bundle_id),
bundle_discount_pct=COALESCE(excluded.bundle_discount_pct, game_price_history.bundle_discount_pct)`

func upsertHistory(ctx context.Context, conn *sql.Conn, rows []historyRow) error {
	stmt, err := conn.PrepareContext(ctx, historyUpsertSQL)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for start := 0; start < len(rows); start += insertChunkRows {
		end := min(start+insertChunkRows, len(rows))
		for _, r := range rows[start:end] {
			var original, cnyFen, discountEnd, discountDesc, bundleID, bundlePct, eventKey any
			if r.original != nil {
				original = *r.original
			}
			if r.cnyFen != nil {
				cnyFen = *r.cnyFen
			}
			if r.discountEnd != nil {
				discountEnd = *r.discountEnd
			}
			if r.discountDesc != nil {
				discountDesc = *r.discountDesc
			}
			if r.bundleID != nil {
				bundleID = *r.bundleID
			}
			if r.bundleDiscPct != nil {
				bundlePct = *r.bundleDiscPct
			}
			if r.eventKey != nil {
				eventKey = *r.eventKey
			}
			if _, err := stmt.ExecContext(ctx,
				r.appid, r.region, r.currency, r.price, original, r.discount,
				r.subID, b2i(r.isGold), r.suffix, b2i(r.isBundle), r.status,
				cnyFen, discountEnd, discountDesc, bundleID, bundlePct,
				eventKey, r.source, r.snapshotAt,
			); err != nil {
				return err
			}
		}
	}
	return nil
}

func clearFailCount(ctx context.Context, conn *sql.Conn, appids []int64, regions map[string]bool) error {
	sqlText := "UPDATE game_current_prices SET fail_count=0 WHERE appid IN (" +
		inPlaceholders(len(appids)) + ") AND region_code IN (" +
		inPlaceholders(len(regions)) + ")"
	args := make([]any, 0, len(appids)+len(regions))
	for _, a := range appids {
		args = append(args, a)
	}
	for r := range regions {
		args = append(args, r)
	}
	if _, err := conn.ExecContext(ctx, sqlText, args...); err != nil {
		return err
	}
	return nil
}

// bumpMissingLedger 递增 fail_count（达 missingMaxRetries 转 blocked），置 failed/清空 steam_answer；不改价格、last_success_at 与 observed_sub_ids。
func bumpMissingLedger(ctx context.Context, conn *sql.Conn, appids []int64, regions map[string]bool) error {
	return bumpLedger(ctx, conn, appids, regions, true)
}

// bumpNoOptionsLedger 对无单独购买选项的 missing 行递增 fail_count 至 blocked，清空 observed_sub_ids 并保留 success/no_options 章。
func bumpNoOptionsLedger(ctx context.Context, conn *sql.Conn, appids []int64, regions map[string]bool) error {
	return bumpLedger(ctx, conn, appids, regions, false)
}

func bumpLedger(ctx context.Context, conn *sql.Conn, appids []int64, regions map[string]bool, resetAnswer bool) error {
	extra := ""
	if resetAnswer {
		extra = ",\nattempt_outcome='failed',\nsteam_answer=NULL"
	} else {
		extra = ",\nobserved_sub_ids='[]'"
	}
	sqlText := `UPDATE game_current_prices SET
price_status=CASE WHEN game_current_prices.fail_count + 1 >= ? THEN 'blocked' ELSE 'missing' END,
fail_count=game_current_prices.fail_count + 1` + extra + `
WHERE appid IN (` + inPlaceholders(len(appids)) + `) AND region_code IN (` +
		inPlaceholders(len(regions)) + `)`
	args := make([]any, 0, len(appids)+len(regions)+1)
	args = append(args, int64(missingMaxRetries))
	for _, a := range appids {
		args = append(args, a)
	}
	for r := range regions {
		args = append(args, r)
	}
	if _, err := conn.ExecContext(ctx, sqlText, args...); err != nil {
		return err
	}
	return nil
}

// missingBatchUpsertSQL 首次插入置 missing/fail_count=1；冲突仅刷新尝试时间与失败章，不改 fail_count 与价格。
const missingBatchUpsertSQL = `INSERT INTO game_current_prices
(appid, region_code, currency, price, original_price, discount_percent, sub_id,
price_status, fail_count, cny_fen, attempt_outcome, last_success_at, updated_at)
VALUES (?,?,  '',  NULL,NULL,0,NULL,'missing',1,NULL,'failed',NULL,?)
ON CONFLICT(appid, region_code) DO UPDATE SET
attempt_outcome='failed', steam_answer=NULL, updated_at=excluded.updated_at`

func markMissingBatch(ctx context.Context, conn *sql.Conn, keys []missingKey, nowStr string) error {
	stmt, err := conn.PrepareContext(ctx, missingBatchUpsertSQL)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, k := range keys {
		if _, err := stmt.ExecContext(ctx, k.appid, k.cc, nowStr); err != nil {
			return err
		}
	}
	return nil
}

// noPriceBatchUpsertSQL 真实响应缺价：首次置 missing/fail_count=1，冲突递增 fail_count，达 missingMaxRetries 转 blocked；保留原价与 last_success_at。
const noPriceBatchUpsertSQL = `INSERT INTO game_current_prices
(appid, region_code, currency, price, original_price, discount_percent, sub_id,
price_status, fail_count, cny_fen, attempt_outcome, last_success_at, updated_at)
VALUES (?,?,  '',  NULL,NULL,0,NULL,'missing',1,NULL,'failed',NULL,?)
ON CONFLICT(appid, region_code) DO UPDATE SET
price_status=CASE WHEN game_current_prices.fail_count + 1 >= ? THEN 'blocked' ELSE 'missing' END,
fail_count=game_current_prices.fail_count + 1,
attempt_outcome='failed',
steam_answer=NULL,
updated_at=excluded.updated_at`

func markNoPriceBatch(ctx context.Context, conn *sql.Conn, keys []missingKey, nowStr string) error {
	stmt, err := conn.PrepareContext(ctx, noPriceBatchUpsertSQL)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, k := range keys {
		if _, err := stmt.ExecContext(ctx, k.appid, k.cc, nowStr, int64(missingMaxRetries)); err != nil {
			return err
		}
	}
	return nil
}

const baselineSQL = `WITH requested(appid,region_code,sub_id) AS (
 SELECT value->>0,value->>1,value->>2 FROM json_each(?)
)
SELECT r.appid,r.region_code,r.sub_id,h.price,h.original_price,h.discount_percent,
       h.version_suffix,coalesce(h.is_gold,0),coalesce(h.currency,'')
FROM requested r LEFT JOIN game_price_history h ON h.id=(
 SELECT id FROM game_price_history
 WHERE appid=r.appid AND region_code=r.region_code AND coalesce(sub_id,-1) IN (r.sub_id, CASE WHEN r.sub_id=0 THEN -1 ELSE r.sub_id END)
   AND source='steam' AND product_unknown=0 AND price_status='ok'
 ORDER BY snapshot_at DESC,id DESC LIMIT 1
)`

func queryBaselines(ctx context.Context, conn *sql.Conn, entries []BatchEntry) (
	map[int64]map[int64]string, map[int64]map[obsKey]snapTuple, error,
) {
	known := map[int64]map[int64]string{}
	latest := map[int64]map[obsKey]snapTuple{}
	var keys [][3]any
	for _, entry := range entries {
		if entry.Game.AppID == 0 {
			continue
		}
		for _, p := range entry.Prices {
			keys = append(keys, [3]any{entry.Game.AppID, strings.ToUpper(derefStr(p.RegionCode, "")), derefI64(p.SubID, 0)})
		}
	}
	if len(keys) == 0 {
		return known, latest, nil
	}
	raw, err := json.Marshal(keys)
	if err != nil {
		return nil, nil, err
	}
	hasCatalog, err := derived.HasSubCatalog(ctx, conn)
	if err != nil {
		return nil, nil, err
	}
	sqlText := baselineSQL
	if hasCatalog {
		sqlText += ` UNION ALL
 SELECT appid,'',sub_id,NULL,NULL,NULL,edition_label,0,''
 FROM game_sub_catalog WHERE appid IN (SELECT appid FROM requested) AND edition_label<>''`
	}
	rows, err := conn.QueryContext(ctx, sqlText, string(raw))
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var appid, sub, gold int64
		var region, currency string
		var price, discount sql.NullInt64
		var original *int64
		var suffix *string
		if err := rows.Scan(&appid, &region, &sub, &price, &original, &discount, &suffix, &gold, &currency); err != nil {
			return nil, nil, err
		}
		if suffix != nil && *suffix != "" {
			if known[appid] == nil {
				known[appid] = map[int64]string{}
			}
			known[appid][sub] = *suffix
		}
		if !price.Valid {
			continue
		}
		if latest[appid] == nil {
			latest[appid] = map[obsKey]snapTuple{}
		}
		latest[appid][obsKey{region, sub}] = snapTuple{
			currency: currency,
			price:    price.Int64,
			original: original,
			discount: discount.Int64,
			suffix:   suffix,
			isGold:   gold != 0,
		}
	}
	return known, latest, rows.Err()
}

func clearRemovedMarks(ctx context.Context, conn *sql.Conn, appids []int64) (int, error) {
	seen := map[int64]bool{}
	ids := make([]int64, 0, len(appids))
	for _, a := range appids {
		if a != 0 && !seen[a] {
			seen[a] = true
			ids = append(ids, a)
		}
	}
	if len(ids) == 0 {
		return 0, nil
	}
	query := "SELECT appid FROM games WHERE appid IN (" + inPlaceholders(len(ids)) +
		") AND (removed_at IS NOT NULL OR removed_strikes != 0)"
	args := make([]any, 0, len(ids))
	for _, a := range ids {
		args = append(args, a)
	}
	rows, err := conn.QueryContext(ctx, query, args...)
	if err != nil {
		return 0, err
	}
	var marked []int64
	for rows.Next() {
		var a int64
		if err := rows.Scan(&a); err != nil {
			rows.Close()
			return 0, err
		}
		marked = append(marked, a)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, err
	}
	rows.Close()
	if len(marked) == 0 {
		return 0, nil
	}
	update := "UPDATE games SET removed_at=NULL, removed_strikes=0 WHERE appid IN (" +
		inPlaceholders(len(marked)) + ")"
	uargs := make([]any, 0, len(marked))
	for _, a := range marked {
		uargs = append(uargs, a)
	}
	if _, err := conn.ExecContext(ctx, update, uargs...); err != nil {
		return 0, err
	}
	return len(marked), nil
}

const subCatalogUpsertSQL = `INSERT INTO game_sub_catalog
(appid, sub_id, raw_name, edition_key, edition_label, region_variant, is_gold, is_bundle, is_upgrade, source, last_seen_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 'steam', ?, ?)
ON CONFLICT(appid, sub_id) DO UPDATE SET
raw_name=COALESCE(NULLIF(excluded.raw_name, ''), game_sub_catalog.raw_name),
edition_key=excluded.edition_key,
edition_label=excluded.edition_label,
region_variant=COALESCE(NULLIF(excluded.region_variant, ''), game_sub_catalog.region_variant),
is_gold=excluded.is_gold,
is_bundle=excluded.is_bundle,
is_upgrade=excluded.is_upgrade,
last_seen_at=excluded.last_seen_at,
updated_at=excluded.updated_at`

func upsertSubCatalog(ctx context.Context, conn *sql.Conn, rows []subCatalogRow) error {
	if len(rows) == 0 {
		return nil
	}
	hasCatalog, err := derived.HasSubCatalog(ctx, conn)
	if err != nil || !hasCatalog {
		return err
	}
	stmt, err := conn.PrepareContext(ctx, subCatalogUpsertSQL)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, r := range rows {
		var rawName, edLabel, regVar any
		if r.rawName != nil && *r.rawName != "" {
			rawName = *r.rawName
		}
		if r.editionLbl != nil && *r.editionLbl != "" {
			edLabel = *r.editionLbl
		}
		if r.regionVar != nil && *r.regionVar != "" {
			regVar = *r.regionVar
		}
		if _, err := stmt.ExecContext(ctx,
			r.appid, r.subID, rawName, r.editionKey, edLabel, regVar,
			b2i(r.isGold), b2i(r.isBundle), b2i(r.isUpgrade), r.lastSeenAt, r.updatedAt,
		); err != nil {
			return err
		}
	}
	return nil
}
