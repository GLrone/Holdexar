package dbwriter

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"holdexar/server-go/internal/derived"
	"holdexar/server-go/internal/store"
)

// MarkComingSoonBatch 写/更新 type=COMING_SOON 占位行并落 updated_at 防反哺空转，
// 冲突时保留原名并清 removed 标记，供后续复查转正。
func (w *Writer) MarkComingSoonBatch(ctx context.Context, appids []int64) error {
	if len(appids) == 0 {
		return nil
	}
	seen := map[int64]bool{}
	ids := make([]int64, 0, len(appids))
	for _, id := range appids {
		if id > 0 && !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	slices.Sort(ids)
	raw, err := json.Marshal(ids)
	if err != nil {
		return err
	}
	return w.Gate.WithWrite(ctx, store.PriorityBackground, func(conn *sql.Conn) error {
		before, err := derived.CatalogInputs(ctx, conn, ids)
		if err != nil {
			return err
		}
		now := w.Now()
		at := FormatNaive(now)
		if _, err := conn.ExecContext(ctx, `INSERT INTO games
 (appid,name,type,family_sharing,trading_cards,is_epic,is_hb,hl_flag,pp_flag,diff_fen,is_adult,is_visual_novel,removed_strikes,positive_reviews,review_count,view_count,created_at,updated_at)
 SELECT CAST(value AS INTEGER), 'AppID_'||CAST(value AS TEXT), 'COMING_SOON', 0,0,0,0,0,0,0,0,0,0,0,0,0,?,?
 FROM json_each(?) WHERE 1
 ON CONFLICT(appid) DO UPDATE SET type=excluded.type, updated_at=excluded.updated_at,
 removed_at=NULL, removed_strikes=0`, at, at, string(raw)); err != nil {
			return err
		}
		derived.SetClock(w.Now)
		_, err = derived.UpdatePriceDerived(ctx, conn, ids, derived.Options{
			Now: now, History: true, Overrides: w.SeriesOverrides, CatalogBefore: before,
		})
		return err
	})
}

func (w *Writer) MarkComingSoon(ctx context.Context, appid int64) error {
	return w.MarkComingSoonBatch(ctx, []int64{appid})
}

func prepareClearMissing(pairs []RegionPair) (string, []int64, []RegionPair, error) {
	unique := map[missingKey]bool{}
	clean := []RegionPair{}
	ids := []int64{}
	seenIDs := map[int64]bool{}
	values := [][2]any{}
	for _, pair := range pairs {
		pair.RegionCode = strings.ToUpper(pair.RegionCode)
		key := missingKey{pair.AppID, pair.RegionCode}
		if unique[key] {
			continue
		}
		unique[key] = true
		clean = append(clean, pair)
		values = append(values, [2]any{pair.AppID, pair.RegionCode})
		if !seenIDs[pair.AppID] {
			seenIDs[pair.AppID] = true
			ids = append(ids, pair.AppID)
		}
	}
	raw, err := json.Marshal(values)
	if err != nil {
		return "", nil, nil, err
	}
	return string(raw), ids, clean, nil
}

func (w *Writer) clearMissingRegionsConn(ctx context.Context, conn *sql.Conn, ids []int64, raw string, now time.Time) (int64, error) {
	result, err := conn.ExecContext(ctx, `DELETE FROM game_current_prices WHERE price_status='missing' AND (appid,region_code) IN
 (SELECT json_extract(value,'$[0]'),json_extract(value,'$[1]') FROM json_each(?))`, raw)
	if err != nil {
		return 0, err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return 0, err
	}
	derived.SetClock(w.Now)
	_, err = derived.UpdatePriceDerived(ctx, conn, ids, derived.Options{Now: now, History: true, Overrides: w.SeriesOverrides})
	return count, err
}

func (w *Writer) ClearMissingRegionsBatch(ctx context.Context, pairs []RegionPair) (int, error) {
	if len(pairs) == 0 {
		return 0, nil
	}
	raw, ids, clean, err := prepareClearMissing(pairs)
	if err != nil {
		return 0, err
	}
	count := int64(0)
	err = w.Gate.WithWrite(ctx, store.PriorityBackground, func(conn *sql.Conn) error {
		var cerr error
		count, cerr = w.clearMissingRegionsConn(ctx, conn, ids, raw, w.Now())
		return cerr
	})
	if err != nil {
		return 0, &RegionStatusWriteError{Pairs: sortRegionPairs(clean)}
	}
	return int(count), nil
}

type BundleDiscovery struct {
	BundleID int64
	Name     string
	MPS      int64
	ItemKind int64
	AppIDs   []int64
}

func recordBundleDiscoveriesConn(ctx context.Context, conn *sql.Conn, discoveries []BundleDiscovery) (int, error) {
	ids := make([]int64, 0, len(discoveries))
	for _, d := range discoveries {
		ids = append(ids, d.BundleID)
	}
	known := map[int64]bool{}
	rawIDs, err := json.Marshal(ids)
	if err != nil {
		return 0, err
	}
	rows, err := conn.QueryContext(ctx,
		"SELECT bundle_id FROM bundles WHERE bundle_id IN (SELECT CAST(value AS INTEGER) FROM json_each(?))",
		string(rawIDs))
	if err != nil {
		return 0, err
	}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return 0, err
		}
		known[id] = true
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, err
	}
	rows.Close()
	fresh := make([]BundleDiscovery, 0, len(discoveries))
	for _, d := range discoveries {
		if !known[d.BundleID] {
			fresh = append(fresh, d)
		}
	}
	if len(fresh) == 0 {
		return 0, nil
	}
	for _, d := range fresh {
		name := d.Name
		if name == "" {
			name = fmt.Sprintf("Bundle_%d", d.BundleID)
		}
		if runes := []rune(name); len(runes) > 512 {
			name = string(runes[:512])
		}
		appIDs, err := json.Marshal(d.AppIDs)
		if err != nil {
			return 0, err
		}
		if d.AppIDs == nil {
			appIDs = []byte("[]")
		}
		if _, err := conn.ExecContext(ctx, `INSERT INTO bundles
 (bundle_id, name, must_purchase_as_set, item_kind, is_lowest, app_ids, view_count)
 VALUES (?,?,?,?,?,?,?)
 ON CONFLICT(bundle_id) DO NOTHING`, d.BundleID, name, d.MPS, d.ItemKind, 0, string(appIDs), 0); err != nil {
			return 0, err
		}
	}
	return len(fresh), nil
}

// RecordBundleDiscoveries 仅插入尚不存在的捆绑包发现桩（冲突 DO NOTHING，updated_at=NULL，
// app_ids 存单游戏种子 id），返回新插行数。
func (w *Writer) RecordBundleDiscoveries(ctx context.Context, discoveries []BundleDiscovery) (int, error) {
	if len(discoveries) == 0 {
		return 0, nil
	}
	inserted := 0
	if err := w.Gate.WithWrite(ctx, store.PriorityBackground, func(conn *sql.Conn) error {
		var err error
		inserted, err = recordBundleDiscoveriesConn(ctx, conn, discoveries)
		return err
	}); err != nil {
		return 0, err
	}
	return inserted, nil
}

func prepareNonGameTypes(types map[int64]string) (string, []int64, error) {
	if len(types) == 0 {
		return "", nil, nil
	}
	ids := make([]int64, 0, len(types))
	for id := range types {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	values := make([][2]any, 0, len(ids))
	for _, id := range ids {
		var typ any
		upper := strings.ToUpper(types[id])
		if upper != "" {
			typ = upper
		}
		values = append(values, [2]any{id, typ})
	}
	raw, err := json.Marshal(values)
	if err != nil {
		return "", nil, err
	}
	return string(raw), ids, nil
}

func (w *Writer) markNonGameTypesConn(ctx context.Context, conn *sql.Conn, ids []int64, raw string, now time.Time) error {
	before, err := derived.CatalogInputs(ctx, conn, ids)
	if err != nil {
		return err
	}
	at := FormatNaive(now)
	_, err = conn.ExecContext(ctx, `INSERT INTO games
 (appid,name,type,family_sharing,trading_cards,is_epic,is_hb,hl_flag,pp_flag,diff_fen,is_adult,is_visual_novel,removed_strikes,positive_reviews,review_count,view_count,created_at,updated_at)
 SELECT CAST(json_extract(p.value,'$[0]') AS INTEGER),'AppID_'||json_extract(p.value,'$[0]'),json_extract(p.value,'$[1]'),
 0,0,0,0,0,0,0,0,0,0,0,0,0,?,? FROM json_each(?) p WHERE 1
 ON CONFLICT(appid) DO UPDATE SET type=excluded.type,updated_at=excluded.updated_at`, at, at, raw)
	if err != nil {
		return err
	}
	derived.SetClock(w.Now)
	_, err = derived.UpdatePriceDerived(ctx, conn, ids, derived.Options{Now: now, History: true, Overrides: w.SeriesOverrides, CatalogBefore: before})
	return err
}

func (w *Writer) MarkNonGameTypesBatch(ctx context.Context, types map[int64]string) error {
	raw, ids, err := prepareNonGameTypes(types)
	if err != nil || len(ids) == 0 {
		return err
	}
	return w.Gate.WithWrite(ctx, store.PriorityBackground, func(conn *sql.Conn) error {
		return w.markNonGameTypesConn(ctx, conn, ids, raw, w.Now())
	})
}

func prepareUpsertTags(entries map[int64][][2]int64) (string, string, bool, error) {
	if len(entries) == 0 {
		return "", "", false, nil
	}
	ids := make([]int64, 0, len(entries))
	for id := range entries {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	values := [][3]int64{}
	for _, id := range ids {
		for _, tag := range entries[id] {
			values = append(values, [3]int64{id, tag[0], tag[1]})
		}
	}
	rawIDs, err := json.Marshal(ids)
	if err != nil {
		return "", "", false, err
	}
	rawTags, err := json.Marshal(values)
	if err != nil {
		return "", "", false, err
	}
	return string(rawIDs), string(rawTags), len(values) > 0, nil
}

func upsertTagsConn(ctx context.Context, conn *sql.Conn, rawIDs, rawTags string, hasValues bool) error {
	if _, err := conn.ExecContext(ctx, `DELETE FROM game_tags WHERE appid IN (SELECT value FROM json_each(?))`, rawIDs); err != nil {
		return err
	}
	if !hasValues {
		return nil
	}
	_, err := conn.ExecContext(ctx, `INSERT INTO game_tags(appid,tagid,weight)
 SELECT json_extract(value,'$[0]'),json_extract(value,'$[1]'),json_extract(value,'$[2]') FROM json_each(?) WHERE 1
 ON CONFLICT(appid,tagid) DO NOTHING`, rawTags)
	return err
}

func (w *Writer) UpsertTagsBatch(ctx context.Context, entries map[int64][][2]int64) error {
	if len(entries) == 0 {
		return nil
	}
	rawIDs, rawTags, hasValues, err := prepareUpsertTags(entries)
	if err != nil {
		return err
	}
	return w.Gate.WithWrite(ctx, store.PriorityBackground, func(conn *sql.Conn) error {
		return upsertTagsConn(ctx, conn, rawIDs, rawTags, hasValues)
	})
}

// MarkRemovedStrikeBatch 累加全区不可见条目的下架计数，达阈值即写入 removed_at 并返回新确认下架的 AppID。
func (w *Writer) MarkRemovedStrikeBatch(ctx context.Context, appids []int64, threshold int) ([]int64, error) {
	if len(appids) == 0 {
		return nil, nil
	}
	if threshold <= 0 {
		threshold = 3
	}
	seen := map[int64]bool{}
	ids := make([]int64, 0, len(appids))
	for _, id := range appids {
		if id > 0 && !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return nil, nil
	}
	slices.Sort(ids)
	raw, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	var newlyRemoved []int64
	err = w.Gate.WithWrite(ctx, store.PriorityBackground, func(conn *sql.Conn) error {
		now := FormatNaive(w.Now())
		rows, err := conn.QueryContext(ctx, `UPDATE games
 SET removed_strikes=removed_strikes+1,
     removed_at=CASE WHEN removed_at IS NULL AND removed_strikes+1>=? THEN ? ELSE removed_at END,
     updated_at=?
 WHERE appid IN (SELECT CAST(value AS INTEGER) FROM json_each(?))
 RETURNING appid, removed_strikes, removed_at`, threshold, now, now, string(raw))
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id int64
			var strikes int
			var removedAt sql.NullString
			if err := rows.Scan(&id, &strikes, &removedAt); err != nil {
				return err
			}
			if removedAt.Valid && strikes == threshold {
				newlyRemoved = append(newlyRemoved, id)
			}
		}
		return rows.Err()
	})
	return newlyRemoved, err
}
