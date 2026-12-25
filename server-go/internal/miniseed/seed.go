package miniseed

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"holdexar/server-go/internal/derived"
	"holdexar/server-go/internal/settings"
	"holdexar/server-go/internal/store"
)

const Job = "mini_seed"
const Filename = "holdexar_mini_seed.db"
const markerKey = "miniseed.imported_version"
const chunk = 500

type Result struct {
	Version string `json:"version,omitempty"`
	AsOf    string `json:"asOf,omitempty"`
	Skipped string `json:"skipped,omitempty"`
	Games   int    `json:"games"`
	Curated int64  `json:"curated"`
	Bundles int64  `json:"bundles"`
}

func Find(installRoot string) (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	for _, dir := range []string{filepath.Join(filepath.Dir(exe), "seed"), filepath.Join(installRoot, "assets", "seed")} {
		path := filepath.Join(dir, Filename)
		info, err := os.Stat(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		if info.Mode().IsRegular() {
			return path, nil
		}
	}
	return "", nil
}

type rowQuery interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func imported(ctx context.Context, q rowQuery, version string) (bool, error) {
	var raw string
	err := q.QueryRowContext(ctx, `SELECT value_json FROM app_settings WHERE key=?`, markerKey).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	var saved string
	return err == nil && json.Unmarshal([]byte(raw), &saved) == nil && saved == version, err
}

func Import(ctx context.Context, db *sql.DB, gate *store.WriteGate, path, dataDir string) (Result, error) {
	if path == "" {
		return Result{Skipped: "未随包提供基础资料"}, nil
	}
	source, err := store.OpenReadOnly(path)
	if err != nil {
		return Result{}, err
	}
	defer source.Close()
	tx, err := source.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return Result{}, err
	}
	defer tx.Rollback()
	meta, err := readMeta(ctx, tx)
	if err != nil {
		return Result{}, err
	}
	version := meta["exported_at_utc"]
	stamp, err := parseStamp(version)
	if err != nil {
		return Result{}, err
	}
	result := Result{Version: version, AsOf: meta["source_data_as_of"]}
	already, err := imported(ctx, db, version)
	if err != nil || already {
		if already {
			result.Skipped = "基础资料已是当前版本"
		}
		return result, err
	}
	var input [3][]json.RawMessage
	for i, statement := range merges {
		input[i], err = readRows(ctx, tx, statement.read)
		if err != nil {
			return Result{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return Result{}, err
	}
	overrides, order := derived.LoadSeriesOverrides(dataDir)
	already, err = imported(ctx, db, version)
	if err != nil || already {
		if already {
			result.Skipped = "基础资料已是当前版本"
		}
		return result, err
	}

	var insertedGames []int64
	var savedCurated []curatedSnapshot
	var insertedBundles []int64
	rollback := func() {
		rollbackImport(context.WithoutCancel(ctx), gate, insertedGames, savedCurated, insertedBundles)
	}

	for rows := range slices.Chunk(input[0], chunk) {
		raw, err := json.Marshal(rows)
		if err != nil {
			rollback()
			return Result{}, err
		}
		var inserted []int64
		if err := gate.WithWrite(ctx, store.PriorityBackground, func(conn *sql.Conn) error {
			var cerr error
			inserted, cerr = insertCatalog(ctx, conn, string(raw), stamp)
			if cerr != nil || len(inserted) == 0 {
				return cerr
			}
			if _, cerr = derived.UpdatePriceDerived(ctx, conn, inserted, derived.Options{Now: time.Now(), History: true,
				Overrides: overrides, OverrideOrder: order, CatalogBefore: map[int64]derived.CatalogRow{}}); cerr != nil {
				return cerr
			}
			return derived.UpdateMemberBundles(ctx, conn, inserted)
		}); err != nil {
			rollback()
			return Result{}, err
		}
		insertedGames = append(insertedGames, inserted...)
		result.Games += len(inserted)
	}
	for batch := range slices.Chunk(input[1], chunk) {
		var n int64
		var snap []curatedSnapshot
		if err := gate.WithWrite(ctx, store.PriorityBackground, func(conn *sql.Conn) error {
			var cerr error
			snap, cerr = snapshotCuratedGames(ctx, conn, batch)
			if cerr != nil {
				return cerr
			}
			n, cerr = applyBatches(ctx, conn, merges[1].write, batch)
			return cerr
		}); err != nil {
			rollback()
			return Result{}, err
		}
		savedCurated = append(savedCurated, snap...)
		result.Curated += n
	}
	for batch := range slices.Chunk(input[2], chunk) {
		var inserted []int64
		if err := gate.WithWrite(ctx, store.PriorityBackground, func(conn *sql.Conn) error {
			var cerr error
			inserted, cerr = insertBundlesChunk(ctx, conn, batch)
			return cerr
		}); err != nil {
			rollback()
			return Result{}, err
		}
		insertedBundles = append(insertedBundles, inserted...)
		result.Bundles += int64(len(inserted))
	}
	if err := gate.WithWrite(ctx, store.PriorityBackground, func(conn *sql.Conn) error {
		return settings.WriteValue(ctx, conn, markerKey, version)
	}); err != nil {
		rollback()
		return Result{}, err
	}
	return result, nil
}

type curatedSnapshot struct {
	appid   int64
	xgpTier sql.NullString
	epicDt  sql.NullString
	isEpic  int64
	isHb    int64
	hbData  sql.NullString
	series  sql.NullString
}

func snapshotCuratedGames(ctx context.Context, conn *sql.Conn, batch []json.RawMessage) ([]curatedSnapshot, error) {
	raw, err := json.Marshal(batch)
	if err != nil {
		return nil, err
	}
	rows, err := conn.QueryContext(ctx,
		`SELECT g.appid, g.xgp_tier, g.epic_date, g.is_epic, g.is_hb, g.hb_data, g.series_id
		 FROM games g WHERE g.appid IN (SELECT value->>0 FROM json_each(?))`, string(raw))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []curatedSnapshot
	for rows.Next() {
		var s curatedSnapshot
		if err := rows.Scan(&s.appid, &s.xgpTier, &s.epicDt, &s.isEpic, &s.isHb, &s.hbData, &s.series); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

func insertBundlesChunk(ctx context.Context, conn *sql.Conn, batch []json.RawMessage) ([]int64, error) {
	raw, err := json.Marshal(batch)
	if err != nil {
		return nil, err
	}
	rows, err := conn.QueryContext(ctx, merges[2].write+" RETURNING bundle_id", string(raw))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func rollbackImport(ctx context.Context, gate *store.WriteGate, games []int64, curated []curatedSnapshot, bundles []int64) {
	if len(games) == 0 && len(curated) == 0 && len(bundles) == 0 {
		return
	}
	for ids := range slices.Chunk(bundles, chunk) {
		raw, err := json.Marshal(ids)
		if err != nil {
			continue
		}
		_ = gate.WithWrite(ctx, store.PriorityBackground, func(conn *sql.Conn) error {
			_, err := conn.ExecContext(ctx, "DELETE FROM bundles WHERE bundle_id IN (SELECT value FROM json_each(?))", string(raw))
			return err
		})
	}
	for rows := range slices.Chunk(curated, chunk) {
		_ = gate.WithWrite(ctx, store.PriorityBackground, func(conn *sql.Conn) error {
			stmt, err := conn.PrepareContext(ctx, "UPDATE games SET xgp_tier=?,epic_date=?,is_epic=?,is_hb=?,hb_data=?,series_id=? WHERE appid=?")
			if err != nil {
				return err
			}
			defer stmt.Close()
			for _, s := range rows {
				if _, err := stmt.ExecContext(ctx, s.xgpTier, s.epicDt, s.isEpic, s.isHb, s.hbData, s.series, s.appid); err != nil {
					return err
				}
			}
			return nil
		})
	}
	for ids := range slices.Chunk(games, chunk) {
		raw, err := json.Marshal(ids)
		if err != nil {
			continue
		}
		_ = gate.WithWrite(ctx, store.PriorityBackground, func(conn *sql.Conn) error {
			_, err := conn.ExecContext(ctx, "DELETE FROM games WHERE appid IN (SELECT value FROM json_each(?))", string(raw))
			return err
		})
	}
}

func parseStamp(value string) (string, error) {
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04:05.999999999", "2006-01-02 15:04:05.999999999"} {
		if stamp, err := time.Parse(layout, value); err == nil {
			return stamp.UTC().Format("2006-01-02 15:04:05.000000"), nil
		}
	}
	return "", errors.New("基础资料版本时间无效")
}

func readMeta(ctx context.Context, tx *sql.Tx) (map[string]string, error) {
	rows, err := tx.QueryContext(ctx, `SELECT type||':'||name FROM sqlite_schema WHERE type IN('table','view','trigger') ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var tables []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		tables = append(tables, name)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if !slices.Equal(tables, []string{"table:bundle_index", "table:catalog", "table:curated", "table:seed_meta"}) {
		return nil, errors.New("基础资料包含未知结构")
	}
	var check string
	if err := tx.QueryRowContext(ctx, `PRAGMA quick_check`).Scan(&check); err != nil || check != "ok" {
		return nil, errors.Join(errors.New("基础资料完整性检查未通过"), err)
	}
	rows, err = tx.QueryContext(ctx, `SELECT key,value FROM seed_meta`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	meta := map[string]string{}
	for rows.Next() {
		var key, value string
		if err := rows.Scan(&key, &value); err != nil {
			return nil, err
		}
		if _, exists := meta[key]; exists {
			return nil, fmt.Errorf("基础资料重复声明 %s", key)
		}
		meta[key] = value
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if meta["schema_version"] != "1" || meta["price_history_included"] != "false" || meta["current_prices_included"] != "false" {
		return nil, errors.New("基础资料版本未知或声明包含价格")
	}
	return meta, nil
}
