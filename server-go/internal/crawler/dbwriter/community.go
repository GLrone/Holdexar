package dbwriter

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"holdexar/server-go/internal/derived"
	"holdexar/server-go/internal/store"
	"holdexar/server-go/internal/timeutil"
)

// 社区历史观测合流：核心统一校验落库，ON CONFLICT DO NOTHING 不覆盖官方观测。

type CommunityObservation struct {
	SnapshotAt      time.Time // 裸北京时间（与官方观测同一把钟）
	SubID           *int64    // 商品身份未知序列必须为 nil
	PriceMinor      *int64
	OriginalPrice   *int64
	DiscountPercent *int64
	IsGold          bool
	Currency        string
	ProductUnknown  bool   // 商品身份未知 → 独立序列，永不并入标准版
	CnyFen          *int64 // 来源侧可自带折算；缺失时读路径按历史汇率回填
	Source          string
}

const mergeBatchLimit = 5000

const mergeChunk = 400

var beijingFixedZone = timeutil.ZoneUTC8

// MergeCommunityHistory 在单次 BACKGROUND 写闸事务内校验、去重并合流观测，校验失败整批拒绝。
func (w *Writer) MergeCommunityHistory(ctx context.Context, appid int64, region string, obs []CommunityObservation) (int, error) {
	regionUpper := strings.ToUpper(strings.TrimSpace(region))
	if regionUpper == "" {
		return 0, errors.New("历史回填缺少地区")
	}
	if len(obs) > mergeBatchLimit {
		return 0, fmt.Errorf("单次回填观测 %d 条超过上限 %d", len(obs), mergeBatchLimit)
	}
	rows := make([]communityRow, 0, len(obs))
	for i := range obs {
		row, err := w.validateCommunityRow(obs[i])
		if err != nil {
			return 0, err
		}
		rows = append(rows, row)
	}

	var inserted int64
	err := w.Gate.WithWrite(ctx, store.PriorityBackground, func(conn *sql.Conn) error {
		var exists int
		if e := conn.QueryRowContext(ctx, `SELECT 1 FROM games WHERE appid=?`, appid).Scan(&exists); e != nil {
			if errors.Is(e, sql.ErrNoRows) {
				return fmt.Errorf("游戏 %d 不在目录内，历史观测被拒绝", appid)
			}
			return e
		}
		if len(rows) == 0 {
			return nil
		}
		if e := resolveCommunitySubMeta(ctx, conn, appid, rows); e != nil {
			return e
		}
		// 跳过与库内已识别行同日同 sub 同价的观测，避免重复落库与误跳过跨版本点。
		seen, e := identifiedDayPrices(ctx, conn, appid, regionUpper, rows)
		if e != nil {
			return e
		}
		insertable := make([]communityRow, 0, len(rows))
		for _, row := range rows {
			if row.price != nil {
				var sid int64
				if row.subID != nil {
					sid = *row.subID
				}
				_, exact := seen[dayPriceKey{dayOf(row.snapshotAt), sid, *row.price}]
				_, legacy := seen[dayPriceKey{dayOf(row.snapshotAt), 0, *row.price}]
				if exact || legacy {
					continue
				}
			}
			insertable = append(insertable, row)
		}
		if len(insertable) == 0 {
			return nil
		}
		inserted, e = w.insertCommunityRows(ctx, conn, appid, regionUpper, insertable)
		if e != nil {
			return e
		}
		if inserted > 0 && !w.SkipDerived {
			derived.SetClock(w.Now)
			if _, e = derived.UpdatePriceDerived(ctx, conn, []int64{appid}, derived.Options{
				Now: w.Now(), History: true, Overrides: w.SeriesOverrides,
			}); e != nil {
				return e
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return int(inserted), nil
}

type communityRow struct {
	snapshotAt      string
	subID           *int64
	price           *int64
	originalPrice   *int64
	discountPercent int64
	isGold          int
	suffix          *string
	isBundle        int
	currency        string
	productUnknown  int
	cnyFen          *int64
	source          string
}

func (w *Writer) validateCommunityRow(obs CommunityObservation) (communityRow, error) {
	var row communityRow
	if obs.SnapshotAt.IsZero() {
		return row, errors.New("观测缺少时间戳")
	}
	row.snapshotAt = obs.SnapshotAt.In(beijingFixedZone).Format("2006-01-02 15:04:05")
	if obs.SnapshotAt.After(w.Now().Add(24 * time.Hour)) {
		return row, fmt.Errorf("观测时间 %s 晚于当前时间，超出可接受范围", row.snapshotAt)
	}
	row.source = strings.TrimSpace(obs.Source)
	if row.source == "" {
		row.source = "community"
	}
	if len(row.source) > 128 {
		return row, errors.New("来源标注过长")
	}
	row.currency = strings.ToUpper(strings.TrimSpace(obs.Currency))
	if obs.ProductUnknown {
		if obs.SubID != nil {
			return row, errors.New("商品身份未知的观测不得携带购买包标识")
		}
		if obs.IsGold {
			return row, errors.New("商品身份未知的观测不得标记金色版本")
		}
		row.productUnknown = 1
	}
	if obs.SubID != nil {
		if *obs.SubID < 0 {
			return row, errors.New("购买包标识不合法")
		}
		sub := *obs.SubID
		row.subID = &sub
	}
	if obs.PriceMinor != nil {
		if *obs.PriceMinor <= 0 {
			return row, errors.New("观测价格必须为正数或缺失")
		}
		if row.currency == "" {
			return row, errors.New("有价观测缺少币种")
		}
		price := *obs.PriceMinor
		row.price = &price
	}
	if obs.OriginalPrice != nil {
		if *obs.OriginalPrice <= 0 {
			return row, errors.New("观测原价必须为正数或缺失")
		}
		orig := *obs.OriginalPrice
		row.originalPrice = &orig
	}
	if obs.DiscountPercent != nil {
		if *obs.DiscountPercent < 0 || *obs.DiscountPercent > 100 {
			return row, errors.New("观测折扣必须在 0 到 100 之间")
		}
		row.discountPercent = *obs.DiscountPercent
	}
	if obs.IsGold {
		row.isGold = 1
	}
	row.cnyFen = obs.CnyFen
	return row, nil
}

type subMetaInfo struct {
	suffix   *string
	isGold   int
	isBundle int
}

// resolveCommunitySubMeta locks non-Steam observations with sub_id>0 to Steam-confirmed
// suffix/isGold/isBundle metadata when cataloged, preserving Decision A2 (product_unknown=0)
// when Steam has not cataloged sub_id yet.
func resolveCommunitySubMeta(ctx context.Context, conn *sql.Conn, appid int64, rows []communityRow) error {
	want := map[int64]bool{}
	for _, r := range rows {
		if r.productUnknown == 0 && r.subID != nil && *r.subID > 0 {
			want[*r.subID] = true
		}
	}
	if len(want) == 0 {
		return nil
	}
	confirmed := map[int64]subMetaInfo{}
	hasCatalog, err := derived.HasSubCatalog(ctx, conn)
	if err != nil {
		return err
	}
	if hasCatalog {
		crows, e := conn.QueryContext(ctx,
			`SELECT sub_id, edition_label, is_gold, is_bundle FROM game_sub_catalog WHERE appid=?`, appid)
		if e != nil {
			return e
		}
		for crows.Next() {
			var sub int64
			var lbl sql.NullString
			var gold, bundle int
			if e := crows.Scan(&sub, &lbl, &gold, &bundle); e != nil {
				crows.Close()
				return e
			}
			var sp *string
			if lbl.Valid && lbl.String != "" {
				s := lbl.String
				sp = &s
			}
			confirmed[sub] = subMetaInfo{suffix: sp, isGold: gold, isBundle: bundle}
		}
		if e := crows.Err(); e != nil {
			crows.Close()
			return e
		}
		crows.Close()
	}
	// Fallback to Steam rows in game_price_history when catalog has no entry yet.
	hrows, e := conn.QueryContext(ctx,
		`SELECT sub_id, version_suffix, COALESCE(is_gold,0), COALESCE(is_bundle,0)
		 FROM game_price_history
		 WHERE appid=? AND source='steam' AND sub_id IS NOT NULL AND sub_id > 0
		 ORDER BY snapshot_at DESC, id DESC`, appid)
	if e != nil {
		return e
	}
	for hrows.Next() {
		var sub int64
		var lbl sql.NullString
		var gold, bundle int
		if e := hrows.Scan(&sub, &lbl, &gold, &bundle); e != nil {
			hrows.Close()
			return e
		}
		if _, ok := confirmed[sub]; ok {
			continue
		}
		var sp *string
		if lbl.Valid && lbl.String != "" {
			s := lbl.String
			sp = &s
		}
		confirmed[sub] = subMetaInfo{suffix: sp, isGold: gold, isBundle: bundle}
	}
	if e := hrows.Err(); e != nil {
		hrows.Close()
		return e
	}
	hrows.Close()

	for i := range rows {
		if rows[i].productUnknown != 0 || rows[i].subID == nil || *rows[i].subID <= 0 {
			continue
		}
		meta, ok := confirmed[*rows[i].subID]
		if !ok {
			continue
		}
		rows[i].suffix = meta.suffix
		rows[i].isGold = meta.isGold
		rows[i].isBundle = meta.isBundle
	}
	return nil
}

func identifiedDayPrices(ctx context.Context, conn *sql.Conn, appid int64, regionUpper string, rows []communityRow) (map[dayPriceKey]struct{}, error) {
	lo, hi := rows[0].snapshotAt, rows[0].snapshotAt
	for _, row := range rows {
		if row.snapshotAt < lo {
			lo = row.snapshotAt
		}
		if row.snapshotAt > hi {
			hi = row.snapshotAt
		}
	}
	cursor, e := conn.QueryContext(ctx,
		`SELECT snapshot_at, COALESCE(sub_id, 0), price FROM game_price_history
		 WHERE appid=? AND region_code=? AND price IS NOT NULL
		   AND (product_unknown IS NULL OR product_unknown = 0)
		   AND snapshot_at >= ? AND snapshot_at <= ?`,
		appid, regionUpper, dayFloor(lo), dayCeil(hi))
	if e != nil {
		return nil, e
	}
	defer cursor.Close()
	seen := map[dayPriceKey]struct{}{}
	for cursor.Next() {
		var snapshotAt string
		var subID, price int64
		if e := cursor.Scan(&snapshotAt, &subID, &price); e != nil {
			return nil, e
		}
		seen[dayPriceKey{dayOf(snapshotAt), subID, price}] = struct{}{}
	}
	return seen, cursor.Err()
}

// 与 historyUpsertSQL 共用六段唯一键，冲突 DO NOTHING 不覆盖官方观测。
const communityInsertSQL = `INSERT INTO game_price_history
(appid, region_code, currency, price, original_price, discount_percent, sub_id,
is_gold, version_suffix, is_bundle, price_status, cny_fen, discount_end_ts,
discount_desc, bundle_id, bundle_discount_pct, steam_event_key, source, snapshot_at, product_unknown)
VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
ON CONFLICT(appid, region_code, snapshot_at, COALESCE(sub_id, -1), COALESCE(price, 0), COALESCE(is_gold, 0)) DO NOTHING`

func (w *Writer) insertCommunityRows(ctx context.Context, conn *sql.Conn, appid int64, regionUpper string, rows []communityRow) (int64, error) {
	stmt, e := conn.PrepareContext(ctx, communityInsertSQL)
	if e != nil {
		return 0, e
	}
	defer stmt.Close()
	var total int64
	for start := 0; start < len(rows); start += mergeChunk {
		end := start + mergeChunk
		if end > len(rows) {
			end = len(rows)
		}
		for _, row := range rows[start:end] {
			result, e := stmt.ExecContext(ctx,
				appid, regionUpper, row.currency, row.price, row.originalPrice, row.discountPercent, row.subID,
				row.isGold, row.suffix, row.isBundle, priceStatusOf(row.price), row.cnyFen, nil,
				nil, nil, nil, nil, row.source, row.snapshotAt, row.productUnknown)
			if e != nil {
				return total, e
			}
			n, _ := result.RowsAffected()
			total += n
		}
	}
	return total, nil
}

func priceStatusOf(price *int64) string {
	if price != nil {
		return "ok"
	}
	return "unknown"
}

type dayPriceKey struct {
	day   string
	subID int64
	price int64
}

func dayOf(snapshotAt string) string {
	if len(snapshotAt) < 10 {
		return snapshotAt
	}
	return snapshotAt[:10]
}

func dayFloor(snapshotAt string) string {
	return dayOf(snapshotAt) + " 00:00:00"
}

func dayCeil(snapshotAt string) string {
	return dayOf(snapshotAt) + " 23:59:59.999999"
}
