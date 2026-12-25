package migration

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"holdexar/server-go/internal/edition"
	"holdexar/server-go/internal/proxypool"
	"holdexar/server-go/internal/timeutil"
)

var lateMigrationSteps = map[int]migrationStep{
	25: migrateProviderConfig,
	26: func(ctx context.Context, conn *sql.Conn) error {
		return migrationDropProjections(ctx, conn, map[string][]string{
			"bill_imports":     {"game_net_fen", "game_spend_fen", "game_refund_fen", "orders", "fx_missing"},
			"tracked_accounts": {"item_count"},
		})
	},
	27: migrateCycleTimingProjection,
	28: migrateMonitoringProjection,
	29: migrateAchievementProjections,
	30: migrateUnusedSessionState,
	31: migrateNodeCooldown,
	32: migrateCycleCoverageProjection,
	33: func(ctx context.Context, conn *sql.Conn) error {
		columns, err := migrationColumns(ctx, conn, "bill_imports")
		if err != nil {
			return err
		}
		if !columns["steam_id"] {
			if err := migrationExec(ctx, conn, "ALTER TABLE bill_imports ADD COLUMN steam_id VARCHAR(20)"); err != nil {
				return err
			}
		}
		return migrationExec(ctx, conn, "CREATE INDEX IF NOT EXISTS ix_bill_imports_steam_id ON bill_imports(steam_id)")
	},
	34: func(ctx context.Context, conn *sql.Conn) error {
		return migrationExec(ctx, conn, "DROP INDEX IF EXISTS ux_notification_candidate",
			"CREATE UNIQUE INDEX ux_notification_candidate ON notification_candidates(source_kind,event_id,recipient)")
	},
	35: func(ctx context.Context, conn *sql.Conn) error {
		if err := migrationExec(ctx, conn,
			`CREATE TABLE IF NOT EXISTS history_tasks (
				id INTEGER PRIMARY KEY AUTOINCREMENT,
				dedup_key VARCHAR(120) NOT NULL,
				source VARCHAR(40) NOT NULL,
				kind VARCHAR(20) NOT NULL,
				scope_json TEXT NOT NULL,
				state VARCHAR(16) NOT NULL DEFAULT 'pending',
				priority INTEGER NOT NULL DEFAULT 3,
				batches_done INTEGER NOT NULL DEFAULT 0,
				batches_total INTEGER NOT NULL DEFAULT 0,
				rows_stored INTEGER NOT NULL DEFAULT 0,
				checkpoint_json TEXT,
				retries INTEGER NOT NULL DEFAULT 0,
				last_error VARCHAR(500),
				created_at DATETIME NOT NULL,
				started_at DATETIME,
				updated_at DATETIME NOT NULL,
				finished_at DATETIME
			)`,
			"CREATE UNIQUE INDEX IF NOT EXISTS ux_history_tasks_active ON history_tasks(dedup_key) WHERE state IN ('pending','running','partial','retry_pending')",
			"CREATE INDEX IF NOT EXISTS ix_history_tasks_state ON history_tasks(state, priority, created_at)",
			`CREATE TABLE IF NOT EXISTS history_coverage (
				appid BIGINT NOT NULL,
				region_code VARCHAR(10) NOT NULL,
				product VARCHAR(20) NOT NULL DEFAULT 'standard',
				source VARCHAR(40) NOT NULL,
				earliest_at DATETIME,
				latest_at DATETIME,
				verified_json TEXT,
				gaps_json TEXT,
				state VARCHAR(12) NOT NULL DEFAULT 'unknown',
				evidence VARCHAR(400),
				last_collection_at DATETIME,
				last_result VARCHAR(300),
				updated_at DATETIME NOT NULL,
				PRIMARY KEY (appid, region_code, product, source)
			)`,
		); err != nil {
			return err
		}
		// games.name_cn 加列（老库 ALTER；新库由 bootstrap 建列，重复执行按列存在守卫跳过）。
		columns, err := migrationColumns(ctx, conn, "games")
		if err != nil {
			return err
		}
		adds := []string{}
		if !columns["name_cn"] {
			adds = append(adds, "ALTER TABLE games ADD COLUMN name_cn VARCHAR(512)")
		}
		if !columns["name_cn_source"] {
			adds = append(adds, "ALTER TABLE games ADD COLUMN name_cn_source VARCHAR(20)")
		}
		if len(adds) > 0 {
			if err := migrationExec(ctx, conn, adds...); err != nil {
				return err
			}
		}
		return refreshNameTriggers(ctx, conn)
	},
	36: func(ctx context.Context, conn *sql.Conn) error {
		columns, err := migrationColumns(ctx, conn, "games")
		if err != nil {
			return err
		}
		if columns["history_low_state"] {
			return nil
		}
		return migrationExec(ctx, conn, "ALTER TABLE games ADD COLUMN history_low_state VARCHAR(24)")
	},
	37: func(ctx context.Context, conn *sql.Conn) error {
		columns, err := migrationColumns(ctx, conn, "tracked_accounts")
		if err != nil {
			return err
		}
		for _, spec := range []struct{ name, def string }{
			{"platform", "VARCHAR(24) NOT NULL DEFAULT 'steam'"},
			{"external_id", "VARCHAR(64)"},
			{"auth_mode", "VARCHAR(24) NOT NULL DEFAULT ''"},
		} {
			if !columns[spec.name] {
				if err := migrationExec(ctx, conn, "ALTER TABLE tracked_accounts ADD COLUMN "+spec.name+" "+spec.def); err != nil {
					return err
				}
			}
		}
		return nil
	},
	38: migrateEditionIdentityCatalog,
	39: migrateQueryHotspotIndexes,
	40: func(ctx context.Context, conn *sql.Conn) error {
		return migrationExec(ctx, conn,
			"CREATE INDEX IF NOT EXISTS ix_games_series_cn ON games (series_bucket_v1(name,name_en,2))",
			"CREATE INDEX IF NOT EXISTS ix_games_series_en ON games (series_bucket_v1(name,name_en,0))",
			"CREATE INDEX IF NOT EXISTS ix_games_series_en2 ON games (series_bucket_v1(name,name_en,1))",
		)
	},
	41: refreshNameTriggers,
	42: func(context.Context, *sql.Conn) error { return nil },
	43: migrateFollowGroups,
	44: migrateFollowGroupPriceColumns,
	45: migrateGameRatingColumns,
	46: migrateGameNameLookup,
	47: func(ctx context.Context, conn *sql.Conn) error {
		return migrationExec(ctx, conn,
			"CREATE INDEX IF NOT EXISTS ix_price_events_type_time ON price_events (event_type, occurred_at DESC, id DESC)",
		)
	},
	48: func(context.Context, *sql.Conn) error { return nil },
	49: func(ctx context.Context, conn *sql.Conn) error {
		return migrationExec(ctx, conn,
			"CREATE INDEX IF NOT EXISTS ix_crawl_jobs_notification_scan ON crawl_jobs (id) WHERE cycle_id IS NULL AND json_extract(notification_scan_json,'$.state') IN('pending','scanning')",
			"CREATE INDEX IF NOT EXISTS ix_crawl_jobs_event_retry ON crawl_jobs (id) WHERE event_retry_json IS NOT NULL",
			"CREATE INDEX IF NOT EXISTS ix_price_cycles_event_retry ON price_cycles (id) WHERE event_retry_json IS NOT NULL",
		)
	},
	50: migrateNameSearchRowIDs,
	51: func(ctx context.Context, conn *sql.Conn) error {
		columns, err := migrationColumns(ctx, conn, "game_current_prices")
		if err != nil || columns["observed_sub_ids"] {
			return err
		}
		return migrationExec(ctx, conn, "ALTER TABLE game_current_prices ADD COLUMN observed_sub_ids TEXT")
	},
	52: func(ctx context.Context, conn *sql.Conn) error {
		columns, err := migrationColumns(ctx, conn, "bill_imports")
		if err != nil || columns["market_json"] {
			return err
		}
		return migrationExec(ctx, conn, "ALTER TABLE bill_imports ADD COLUMN market_json TEXT")
	},
	53: func(ctx context.Context, conn *sql.Conn) error {
		cols, err := migrationColumns(ctx, conn, "game_pass_departures")
		if err != nil || cols["source_title"] {
			return err
		}
		for _, ddl := range migrationSchemaStatements() {
			if strings.HasPrefix(ddl, "CREATE TABLE game_pass_departures (") {
				return migrationExec(ctx, conn,
					"ALTER TABLE game_pass_departures RENAME TO old_pass_departures", ddl,
					`INSERT INTO game_pass_departures(appid,region,platform,leaves_on,source_url,source_mode,observed_at)
					 SELECT appid,region,platform,leaves_on,source_url,source_mode,observed_at FROM old_pass_departures`,
					"DROP TABLE old_pass_departures")
			}
		}
		return fmt.Errorf("缺少离库公告表定义")
	},
	54: func(ctx context.Context, conn *sql.Conn) error {
		_, err := conn.ExecContext(ctx, "SELECT product_id,appid,kind,starts_at FROM game_pass_arrivals LIMIT 0")
		return err
	},
	55: func(ctx context.Context, conn *sql.Conn) error {
		return migrationExec(ctx, conn, `UPDATE tracked_accounts SET wishlist_synced_at=last_sync_at
			WHERE wishlist_synced_at IS NULL AND last_sync_at IS NOT NULL AND EXISTS(
				SELECT 1 FROM wishlist_items WHERE steamid=tracked_accounts.steamid AND wishlisted=1)`)
	},
	56: func(ctx context.Context, conn *sql.Conn) error {
		_, err := conn.ExecContext(ctx, "SELECT steamid,source,state_json FROM wishlist_imports LIMIT 0")
		return err
	},
	57: migrateGameAliasTriggers,
	58: migrateGameImportColumns,
	59: migrateImportedPriceDiscounts,
	60: migrateDiscoveryShadowOff,
}

// migrateDiscoveryShadowOff 将旧配置中仍处于影子预演模式的自动发现开关切为正式模式。
func migrateDiscoveryShadowOff(ctx context.Context, conn *sql.Conn) error {
	has, err := migrationTableExists(ctx, conn, "app_settings")
	if err != nil || !has {
		return err
	}
	return migrationExec(ctx, conn, `UPDATE app_settings
SET value_json = json_set(value_json, '$.shadowMode', json('false'))
WHERE key = 'discovery.config'
  AND json_valid(value_json)
  AND COALESCE(json_extract(value_json, '$.shadowMode'), 0) = 1`)
}

// migrateImportedPriceDiscounts 把导入游戏的非国区价格行补齐与国区一致的折扣/原价/截止时间。
func migrateImportedPriceDiscounts(ctx context.Context, conn *sql.Conn) error {
	columns, err := migrationColumns(ctx, conn, "games")
	if err != nil {
		return err
	}
	if !columns["is_imported"] {
		return nil
	}
	hasPrices, err := migrationTableExists(ctx, conn, "game_current_prices")
	if err != nil || !hasPrices {
		return err
	}
	if err := migrationExec(ctx, conn, `
UPDATE game_current_prices
SET discount_percent = COALESCE((
      SELECT c.discount_percent FROM game_current_prices c
      WHERE c.appid = game_current_prices.appid AND c.region_code = 'CN'
    ), 0),
    discount_end_ts = CASE
      WHEN COALESCE((
        SELECT c.discount_percent FROM game_current_prices c
        WHERE c.appid = game_current_prices.appid AND c.region_code = 'CN'
      ), 0) > 0
      THEN (SELECT c.discount_end_ts FROM game_current_prices c WHERE c.appid = game_current_prices.appid AND c.region_code = 'CN')
      ELSE discount_end_ts END
WHERE region_code != 'CN'
  AND appid IN (SELECT appid FROM games WHERE COALESCE(is_imported, 0) = 1)`); err != nil {
		return err
	}
	return migrationExec(ctx, conn, `
UPDATE game_current_prices
SET original_price = CAST(ROUND(price * 100.0 / (100 - discount_percent)) AS INTEGER)
WHERE region_code != 'CN'
  AND appid IN (SELECT appid FROM games WHERE COALESCE(is_imported, 0) = 1)
  AND discount_percent > 0 AND discount_percent < 100 AND price > 0`)
}

func migrateGameImportColumns(ctx context.Context, conn *sql.Conn) error {
	columns, err := migrationColumns(ctx, conn, "games")
	if err != nil {
		return err
	}
	for _, spec := range []struct{ name, def string }{
		{"is_imported", "BOOLEAN NOT NULL DEFAULT 0"},
		{"imported_source", "VARCHAR(200) NOT NULL DEFAULT ''"},
		{"imported_at", "DATETIME"},
	} {
		if columns[spec.name] {
			continue
		}
		if err := migrationExec(ctx, conn, "ALTER TABLE games ADD COLUMN "+spec.name+" "+spec.def); err != nil {
			return err
		}
	}
	return nil
}

func migrateGameAliasTriggers(ctx context.Context, conn *sql.Conn) error {
	hasAliases, err := migrationTableExists(ctx, conn, "game_aliases")
	if err != nil || !hasAliases {
		return err
	}
	hasFTS, err := migrationTableExists(ctx, conn, "games_name_fts")
	if err != nil || !hasFTS {
		return err
	}
	if err := migrationExec(ctx, conn,
		"DROP TRIGGER IF EXISTS game_aliases_name_ai",
		"DROP TRIGGER IF EXISTS game_aliases_name_au",
		"DROP TRIGGER IF EXISTS game_aliases_name_ad",
	); err != nil {
		return err
	}
	for _, statement := range migrationSchemaStatements() {
		if strings.HasPrefix(statement, "CREATE TRIGGER game_aliases_name_") {
			if err := migrationExec(ctx, conn, statement); err != nil {
				return err
			}
		}
	}
	return nil
}

func migrateGameNameLookup(ctx context.Context, conn *sql.Conn) error {
	return migrationExec(ctx, conn, `CREATE TABLE IF NOT EXISTS game_name_lookup (
		appid BIGINT NOT NULL,
		state VARCHAR(12) NOT NULL,
		checked_at DATETIME NOT NULL,
		PRIMARY KEY (appid)
	)`)
}

func migrateGameRatingColumns(ctx context.Context, conn *sql.Conn) error {
	columns, err := migrationColumns(ctx, conn, "games")
	if err != nil {
		return err
	}
	for _, spec := range []struct{ name, def string }{
		{"metacritic_score", "INTEGER"},
		{"metacritic_url", "VARCHAR(1024)"},
		{"metacritic_user_score", "INTEGER"},
		{"metacritic_user_verdict", "VARCHAR(64)"},
		{"metacritic_user_url", "VARCHAR(1024)"},
		{"opencritic_score", "INTEGER"},
		{"opencritic_verdict", "VARCHAR(64)"},
		{"opencritic_url", "VARCHAR(1024)"},
		{"ratings_updated_at", "DATETIME"},
	} {
		if columns[spec.name] {
			continue
		}
		if err := migrationExec(ctx, conn, "ALTER TABLE games ADD COLUMN "+spec.name+" "+spec.def); err != nil {
			return err
		}
	}
	return nil
}

func migrateFollowGroupPriceColumns(ctx context.Context, conn *sql.Conn) error {
	columns, err := migrationColumns(ctx, conn, "follow_group_items")
	if err != nil {
		return err
	}
	for _, spec := range []struct{ name, def string }{
		{"price_fen", "BIGINT"},
		{"discount", "INTEGER"},
		{"history_low_fen", "BIGINT"},
		{"history_low_discount", "INTEGER"},
		{"history_low_at", "VARCHAR(10)"},
		{"hl_flag", "INTEGER"},
		{"history_low_state", "VARCHAR(24)"},
	} {
		if columns[spec.name] {
			continue
		}
		if err := migrationExec(ctx, conn, "ALTER TABLE follow_group_items ADD COLUMN "+spec.name+" "+spec.def); err != nil {
			return err
		}
	}
	return nil
}

func migrateFollowGroups(ctx context.Context, conn *sql.Conn) error {
	return migrationExec(ctx, conn,
		`CREATE TABLE IF NOT EXISTS follow_groups (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			kind VARCHAR(16) NOT NULL DEFAULT 'shared',
			name VARCHAR(100) NOT NULL,
			sharer_id VARCHAR(40) NOT NULL DEFAULT '',
			sharer_name VARCHAR(100) NOT NULL DEFAULT '',
			sharer_key VARCHAR(80) NOT NULL DEFAULT '',
			share_updated_at VARCHAR(40),
			share_signature VARCHAR(160) NOT NULL DEFAULT '',
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS follow_group_items (
			group_id INTEGER NOT NULL,
			appid BIGINT NOT NULL,
			name_cn VARCHAR(200) NOT NULL DEFAULT '',
			added_at DATETIME NOT NULL,
			PRIMARY KEY (group_id, appid)
		)`,
		`CREATE TABLE IF NOT EXISTS share_identity (
			id INTEGER PRIMARY KEY CHECK (id = 1),
			sharer_id VARCHAR(40) NOT NULL,
			public_key VARCHAR(80) NOT NULL,
			private_key VARCHAR(120) NOT NULL,
			display_name VARCHAR(100) NOT NULL DEFAULT '',
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL
		)`,
		"CREATE INDEX IF NOT EXISTS ix_follow_group_items_appid ON follow_group_items (appid)",
	)
}

func migrateNameSearchRowIDs(ctx context.Context, conn *sql.Conn) error {
	hasFTS, err := migrationTableExists(ctx, conn, "games_name_fts")
	if err != nil || !hasFTS {
		return err
	}
	hasGames, err := migrationTableExists(ctx, conn, "games")
	if err != nil || !hasGames {
		return err
	}
	if err := migrationExec(ctx, conn,
		"DROP TRIGGER IF EXISTS games_name_bi_au",
		"DROP TRIGGER IF EXISTS games_name_bi_ai",
		"DROP TRIGGER IF EXISTS games_name_bi_ad",
		"DELETE FROM games_name_fts",
		`INSERT INTO games_name_fts(rowid,appid,name_bi) SELECT g.appid,g.appid,name_index(g.name,g.name_en,g.name_cn,a.aliases) FROM games g LEFT JOIN game_aliases a USING(appid)`,
	); err != nil {
		return err
	}
	for _, statement := range migrationSchemaStatements() {
		if strings.HasPrefix(statement, "CREATE TRIGGER games_name_bi_") {
			if err := migrationExec(ctx, conn, statement); err != nil {
				return err
			}
		}
	}
	return nil
}

var queryHotspotIndexSpecs = []struct{ table, ddl string }{
	{"wishlist_items", "CREATE INDEX IF NOT EXISTS ix_wishlist_items_appid_active ON wishlist_items(appid, active)"},
	{"crawl_jobs", "CREATE INDEX IF NOT EXISTS ix_crawl_jobs_started_at ON crawl_jobs(started_at)"},
	{"crawl_jobs", "CREATE INDEX IF NOT EXISTS ix_crawl_jobs_status ON crawl_jobs(status)"},
	{"game_current_prices", "CREATE INDEX IF NOT EXISTS ix_gcp_last_success_at ON game_current_prices(last_success_at)"},
	{"game_current_prices", "CREATE INDEX IF NOT EXISTS ix_gcp_region_status_app_price ON game_current_prices(region_code, price_status, appid, price, cny_fen, discount_percent)"},
	{"game_current_prices", "CREATE INDEX IF NOT EXISTS ix_gcp_status_updated ON game_current_prices(price_status, updated_at)"},
	{"game_tags", "CREATE INDEX IF NOT EXISTS ix_game_tags_tagid ON game_tags(tagid)"},
	{"games", "CREATE INDEX IF NOT EXISTS ix_games_series_id ON games(series_id)"},
	{"achievement_states", "CREATE INDEX IF NOT EXISTS ix_achievement_states_sid_achieved_unlock ON achievement_states(steamid, achieved, unlock_time)"},
	{"health_observations", "CREATE INDEX IF NOT EXISTS ix_health_observations_node_observed ON health_observations(node_id, observed_at)"},
}

func migrateQueryHotspotIndexes(ctx context.Context, conn *sql.Conn) error {
	for _, spec := range queryHotspotIndexSpecs {
		exists, err := migrationTableExists(ctx, conn, spec.table)
		if err != nil {
			return err
		}
		if !exists {
			continue
		}
		if err := migrationExec(ctx, conn, spec.ddl); err != nil {
			return err
		}
	}
	return nil
}

func migrateEditionIdentityCatalog(ctx context.Context, conn *sql.Conn) error {
	if err := migrationExec(ctx, conn,
		`CREATE TABLE IF NOT EXISTS game_sub_catalog (
			appid BIGINT NOT NULL,
			sub_id INTEGER NOT NULL,
			raw_name VARCHAR(255),
			edition_key VARCHAR(80) NOT NULL DEFAULT '',
			edition_label VARCHAR(100),
			region_variant VARCHAR(40),
			is_gold BOOLEAN NOT NULL DEFAULT '0',
			is_bundle BOOLEAN NOT NULL DEFAULT '0',
			is_upgrade BOOLEAN NOT NULL DEFAULT '0',
			source VARCHAR(20) NOT NULL DEFAULT 'steam',
			last_seen_at DATETIME,
			updated_at DATETIME,
			PRIMARY KEY (appid, sub_id)
		)`,
		`CREATE INDEX IF NOT EXISTS ix_gsc_appid_edition ON game_sub_catalog (appid, edition_key)`,
		`CREATE TABLE IF NOT EXISTS edition_overrides (
			appid BIGINT NOT NULL,
			sub_id INTEGER NOT NULL,
			edition_key VARCHAR(80) NOT NULL,
			edition_label VARCHAR(100),
			region_variant VARCHAR(40),
			replaces_sub_id INTEGER,
			note VARCHAR(200),
			updated_at DATETIME,
			PRIMARY KEY (appid, sub_id)
		)`,
	); err != nil {
		return err
	}
	hasHist, err := migrationTableExists(ctx, conn, "game_price_history")
	if err != nil || !hasHist {
		return err
	}

	if _, err := conn.ExecContext(ctx, `
		UPDATE game_price_history
		SET version_suffix = NULL
		WHERE version_suffix IS NOT NULL
		  AND LOWER(TRIM(version_suffix)) IN ('standard edition', 'standard digital edition')
		  AND (is_gold IS NULL OR is_gold = 0)
		  AND (is_bundle IS NULL OR is_bundle = 0)
	`); err != nil {
		return err
	}

	type subKey struct {
		appid int64
		subID int64
	}
	type subAgg struct {
		suffix     string
		isGold     bool
		isBundle   bool
		lastSeenAt string
	}
	rows, err := conn.QueryContext(ctx, `
		SELECT appid, sub_id, version_suffix, COALESCE(is_gold, 0), COALESCE(is_bundle, 0), COALESCE(CAST(snapshot_at AS TEXT), '')
		FROM game_price_history
		WHERE sub_id IS NOT NULL AND sub_id > 0 AND source = 'steam'
		ORDER BY snapshot_at DESC, id DESC
	`)
	if err != nil {
		return err
	}
	aggs := map[subKey]*subAgg{}
	var order []subKey
	type dirtySuffixKey struct {
		suffix   string
		isGold   int
		isBundle int
	}
	dirtyMap := map[dirtySuffixKey]string{}
	for rows.Next() {
		var appid, subID int64
		var suffix sql.NullString
		var gold, bundle int
		var snap string
		if err := rows.Scan(&appid, &subID, &suffix, &gold, &bundle, &snap); err != nil {
			rows.Close()
			return err
		}
		k := subKey{appid, subID}
		agg, ok := aggs[k]
		if !ok {
			agg = &subAgg{isBundle: bundle != 0, lastSeenAt: snap}
			aggs[k] = agg
			order = append(order, k)
		}
		if bundle == 0 {
			agg.isBundle = false
		}
		if gold != 0 {
			agg.isGold = true
		}
		if suffix.Valid && strings.TrimSpace(suffix.String) != "" && agg.suffix == "" {
			agg.suffix = strings.TrimSpace(suffix.String)
		}
		if snap > agg.lastSeenAt {
			agg.lastSeenAt = snap
		}
		if suffix.Valid && suffix.String != "" {
			dk := dirtySuffixKey{suffix: suffix.String, isGold: gold, isBundle: bundle}
			if _, seen := dirtyMap[dk]; !seen {
				info := edition.ClassifySuffix(suffix.String, gold != 0, bundle != 0)
				if info.EditionLabel != suffix.String {
					dirtyMap[dk] = info.EditionLabel
				}
			}
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()

	nowStr := timeutil.Now().Format("2006-01-02 15:04:05.000000")
	if len(order) > 0 {
		stmt, err := conn.PrepareContext(ctx, `
			INSERT INTO game_sub_catalog
			(appid, sub_id, raw_name, edition_key, edition_label, region_variant, is_gold, is_bundle, is_upgrade, source, last_seen_at, updated_at)
			VALUES (?, ?, NULL, ?, NULLIF(?, ''), NULLIF(?, ''), ?, ?, ?, 'steam', NULLIF(?, ''), ?)
			ON CONFLICT(appid, sub_id) DO UPDATE SET
				edition_key=excluded.edition_key,
				edition_label=excluded.edition_label,
				region_variant=COALESCE(NULLIF(excluded.region_variant, ''), game_sub_catalog.region_variant),
				is_gold=excluded.is_gold,
				is_bundle=excluded.is_bundle,
				is_upgrade=excluded.is_upgrade,
				last_seen_at=COALESCE(MAX(game_sub_catalog.last_seen_at, excluded.last_seen_at), excluded.last_seen_at, game_sub_catalog.last_seen_at),
				updated_at=excluded.updated_at
		`)
		if err != nil {
			return err
		}
		for _, k := range order {
			agg := aggs[k]
			info := edition.ClassifySuffix(agg.suffix, agg.isGold, agg.isBundle)
			if _, err := stmt.ExecContext(ctx,
				k.appid, k.subID, info.EditionKey, info.EditionLabel, info.RegionVariant,
				b2iMig(info.IsGold), b2iMig(agg.isBundle), b2iMig(info.IsUpgrade), agg.lastSeenAt, nowStr,
			); err != nil {
				stmt.Close()
				return err
			}
		}
		stmt.Close()
	}

	if len(dirtyMap) > 0 {
		ustmt, err := conn.PrepareContext(ctx, `
			UPDATE game_price_history
			SET version_suffix = NULLIF(?, '')
			WHERE source = 'steam' AND version_suffix = ?
			  AND COALESCE(is_gold, 0) = ? AND COALESCE(is_bundle, 0) = ?
		`)
		if err != nil {
			return err
		}
		for dk, normLabel := range dirtyMap {
			if _, err := ustmt.ExecContext(ctx, normLabel, dk.suffix, dk.isGold, dk.isBundle); err != nil {
				ustmt.Close()
				return err
			}
		}
		ustmt.Close()
	}

	if _, err := conn.ExecContext(ctx, `
		UPDATE game_price_history
		SET version_suffix = (SELECT c.edition_label FROM game_sub_catalog c WHERE c.appid = game_price_history.appid AND c.sub_id = game_price_history.sub_id),
		    is_bundle = (SELECT c.is_bundle FROM game_sub_catalog c WHERE c.appid = game_price_history.appid AND c.sub_id = game_price_history.sub_id),
		    product_unknown = 0
		WHERE source != 'steam' AND sub_id IS NOT NULL AND sub_id > 0
		  AND EXISTS (SELECT 1 FROM game_sub_catalog c WHERE c.appid = game_price_history.appid AND c.sub_id = game_price_history.sub_id)
	`); err != nil {
		return err
	}
	if _, err := conn.ExecContext(ctx, `
		UPDATE game_price_history
		SET product_unknown = 1
		WHERE source != 'steam' AND sub_id IS NOT NULL AND sub_id > 0
		  AND NOT EXISTS (SELECT 1 FROM game_sub_catalog c WHERE c.appid = game_price_history.appid AND c.sub_id = game_price_history.sub_id)
	`); err != nil {
		return err
	}
	return nil
}

func b2iMig(b bool) int {
	if b {
		return 1
	}
	return 0
}

// refreshNameTriggers 重建 games 名称 FTS 触发器：检索索引覆盖 name_cn 优先的显示名
// （name_cn 有值时索引其中文名，否则维持 name/name_en），使中文名合流写入后索引随动。
func refreshNameTriggers(ctx context.Context, conn *sql.Conn) error {
	return migrationExec(ctx, conn,
		"DROP TRIGGER IF EXISTS games_name_bi_au",
		"DROP TRIGGER IF EXISTS games_name_bi_ai",
		"DROP TRIGGER IF EXISTS games_name_bi_ad",
		`CREATE TRIGGER games_name_bi_ai AFTER INSERT ON games BEGIN
			INSERT INTO games_name_fts(appid,name_bi) VALUES(new.appid,name_bigram(COALESCE(new.name,'') || ' ' || COALESCE(new.name_en,''),new.name_cn)); END`,
		`CREATE TRIGGER games_name_bi_au AFTER UPDATE OF name,name_en,name_cn ON games WHEN old.name IS NOT new.name OR old.name_en IS NOT new.name_en OR old.name_cn IS NOT new.name_cn BEGIN
			DELETE FROM games_name_fts WHERE appid=old.appid;
			INSERT INTO games_name_fts(appid,name_bi) VALUES(new.appid,name_bigram(COALESCE(new.name,'') || ' ' || COALESCE(new.name_en,''),new.name_cn)); END`,
		"CREATE TRIGGER games_name_bi_ad AFTER DELETE ON games BEGIN DELETE FROM games_name_fts WHERE appid=old.appid; END",
	)
}

func migrationDropProjections(ctx context.Context, conn *sql.Conn, retired map[string][]string) error {
	extensions, err := conn.QueryContext(ctx, "SELECT sql FROM sqlite_schema WHERE type IN ('view','trigger') AND sql IS NOT NULL")
	if err != nil {
		return err
	}
	var definitions []string
	for extensions.Next() {
		var definition string
		if err := extensions.Scan(&definition); err != nil {
			extensions.Close()
			return err
		}
		definitions = append(definitions, definition)
	}
	err = extensions.Err()
	extensions.Close()
	if err != nil {
		return err
	}
	tables, err := migrationTableNames(ctx, conn)
	if err != nil {
		return err
	}
	var owners []string
	for table := range retired {
		owners = append(owners, table)
	}
	slices.Sort(owners)
	for _, table := range owners {
		columns, err := migrationColumns(ctx, conn, table)
		if err != nil {
			return err
		}
		var dropped []string
		for _, name := range retired[table] {
			if columns[name] {
				dropped = append(dropped, name)
			}
		}
		if len(dropped) == 0 {
			continue
		}
		mentions := regexp.MustCompile(`(?i)\b` + regexp.QuoteMeta(table) + `\b`)
		for _, definition := range definitions {
			if mentions.MatchString(definition) {
				return fmt.Errorf("%s仍被扩展视图或触发器引用，已停止汇总列退役", table)
			}
		}
		for _, owner := range tables {
			rows, err := conn.QueryContext(ctx, `SELECT "table","to" FROM pragma_foreign_key_list(?)`, owner)
			if err != nil {
				return err
			}
			for rows.Next() {
				var target string
				var column sql.NullString
				if err := rows.Scan(&target, &column); err != nil {
					rows.Close()
					return err
				}
				if strings.EqualFold(target, table) {
					for _, name := range retired[table] {
						if strings.EqualFold(column.String, name) {
							rows.Close()
							return fmt.Errorf("%s汇总列仍被外键引用，已停止升级", table)
						}
					}
				}
			}
			err = rows.Err()
			rows.Close()
			if err != nil {
				return err
			}
		}
		slices.Sort(dropped)
		for _, name := range dropped {
			if err := migrationExec(ctx, conn, "ALTER TABLE "+migrationQuoteIdent(table)+" DROP COLUMN "+migrationQuoteIdent(name)); err != nil {
				return err
			}
		}
	}
	return nil
}

func migrationCheckIndex(ctx context.Context, conn *sql.Conn, table, name string, expected []string) error {
	var owner string
	err := conn.QueryRowContext(ctx, "SELECT tbl_name FROM sqlite_schema WHERE type='index' AND name=? COLLATE NOCASE", name).Scan(&owner)
	if err == sql.ErrNoRows {
		return nil
	}
	if err != nil {
		return err
	}
	if !strings.EqualFold(owner, table) {
		return fmt.Errorf("旧索引%s结构未知，已停止升级", name)
	}
	var unique, partial int
	if err := conn.QueryRowContext(ctx, `SELECT "unique",partial FROM pragma_index_list(?) WHERE name=? COLLATE NOCASE`, table, name).Scan(&unique, &partial); err != nil {
		return err
	}
	if unique != 0 || partial != 0 {
		return fmt.Errorf("旧索引%s结构未知，已停止升级", name)
	}
	rows, err := conn.QueryContext(ctx, `SELECT name,"desc",coll FROM pragma_index_xinfo(?) WHERE key=1 ORDER BY seqno`, name)
	if err != nil {
		return err
	}
	defer rows.Close()
	i := 0
	for rows.Next() {
		var column sql.NullString
		var descending int
		var collation string
		if err := rows.Scan(&column, &descending, &collation); err != nil {
			return err
		}
		if i >= len(expected) || column.String != expected[i] || descending != 0 || collation != "BINARY" {
			return fmt.Errorf("旧索引%s结构未知，已停止升级", name)
		}
		i++
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if i != len(expected) {
		return fmt.Errorf("旧索引%s结构未知，已停止升级", name)
	}
	return nil
}

func migrateMonitoringProjection(ctx context.Context, conn *sql.Conn) error {
	columns, err := migrationColumns(ctx, conn, "monitor_targets")
	if err != nil {
		return err
	}
	if columns["state"] != columns["priority"] {
		return fmt.Errorf("监控资格旧列不完整，已保留原结构并停止升级")
	}
	if columns["state"] {
		var identity int64
		err := conn.QueryRowContext(ctx, `SELECT id FROM monitor_targets t WHERE
state IS NOT CASE WHEN EXISTS(SELECT 1 FROM monitor_exclusions e WHERE e.target_type=t.target_type AND e.target_id=t.target_id AND e.active IS 1) THEN 'excluded'
WHEN EXISTS(SELECT 1 FROM monitor_sources s WHERE s.target_type=t.target_type AND s.target_id=t.target_id AND s.active IS 1) THEN 'active' ELSE 'released' END
OR priority IS NOT COALESCE((SELECT MAX(s.priority) FROM monitor_sources s WHERE s.target_type=t.target_type AND s.target_id=t.target_id AND s.active IS 1),0) LIMIT 1`).Scan(&identity)
		if err == nil {
			return fmt.Errorf("监控对象%d资格与来源或排除不一致，已保留原值并停止升级", identity)
		}
		if err != sql.ErrNoRows {
			return err
		}
	}
	for _, index := range []struct {
		name    string
		columns []string
	}{
		{"ix_monitor_target_state", []string{"target_type", "state"}},
		{"ix_monitor_target_order", []string{"state", "priority", "target_id"}},
	} {
		if err := migrationCheckIndex(ctx, conn, "monitor_targets", index.name, index.columns); err != nil {
			return err
		}
		if err := migrationExec(ctx, conn, "DROP INDEX IF EXISTS "+migrationQuoteIdent(index.name)); err != nil {
			return err
		}
	}
	return migrationDropProjections(ctx, conn, map[string][]string{"monitor_targets": {"state", "priority"}})
}

func migrateAchievementProjections(ctx context.Context, conn *sql.Conn) error {
	columns, err := migrationColumns(ctx, conn, "achievement_games")
	if err != nil {
		return err
	}
	if columns["platinum"] {
		var steamID any
		var appID int64
		err := conn.QueryRowContext(ctx, "SELECT steamid,appid FROM achievement_games WHERE platinum IS NOT (COALESCE(total_achievements,0)>0 AND COALESCE(unlocked,0)>=total_achievements) LIMIT 1").Scan(&steamID, &appID)
		if err == nil {
			return fmt.Errorf("成就%v/%d的白金状态与计数不一致，已保留原值并停止升级", steamID, appID)
		}
		if err != sql.ErrNoRows {
			return err
		}
	}
	columns, err = migrationColumns(ctx, conn, "challenge_progress")
	if err != nil {
		return err
	}
	if columns["target"] {
		targets := map[string]int64{"first_trophy": 1, "hunter_twelve": 12, "hunter_fifty": 50, "hunter_hundred": 100, "streak_three": 3, "streak_seven": 7, "streak_thirty": 30, "platinum_first": 1, "platinum_five": 5, "platinum_twelve": 12, "breadth_twenty": 20, "full_clear_first": 1, "full_clear_triple": 3, "hours_hundred": 6000, "hours_thousand": 60000, "buckets_ten": 10, "note_first": 1, "note_gallery": 25, "social_duo": 2, "social_trio": 3}
		rows, err := conn.QueryContext(ctx, "SELECT challenge_id,target FROM challenge_progress")
		if err != nil {
			return err
		}
		for rows.Next() {
			var id string
			var target any
			if err := rows.Scan(&id, &target); err != nil {
				rows.Close()
				return err
			}
			want, exists := targets[id]
			actual, integer := target.(int64)
			if !exists || !integer || actual != want {
				rows.Close()
				return fmt.Errorf("挑战目标与现有目录不一致，已保留原值并停止升级")
			}
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return err
		}
	}
	return migrationDropProjections(ctx, conn, map[string][]string{"achievement_games": {"platinum"}, "challenge_progress": {"target"}})
}

func migrateUnusedSessionState(ctx context.Context, conn *sql.Conn) error {
	names := []string{"title", "context_snapshot", "context_version", "context_updated_at"}
	columns, err := migrationColumns(ctx, conn, "agent_sessions")
	if err != nil {
		return err
	}
	count := 0
	for _, name := range names {
		if columns[name] {
			count++
		}
	}
	if count != 0 && count != len(names) {
		return fmt.Errorf("执行会话旧扩展列不完整，已保留原结构并停止升级")
	}
	if count != 0 {
		var present int
		err := conn.QueryRowContext(ctx, "SELECT 1 FROM agent_sessions WHERE COALESCE(title,'')!='' OR (context_snapshot IS NOT NULL AND context_snapshot!='null') OR COALESCE(context_version,0)!=0 OR context_updated_at IS NOT NULL LIMIT 1").Scan(&present)
		if err == nil {
			return fmt.Errorf("执行会话含未知上下文或标题，已保留原值并停止升级")
		}
		if err != sql.ErrNoRows {
			return err
		}
	}
	if err := migrationDropProjections(ctx, conn, map[string][]string{"agent_sessions": names}); err != nil {
		return err
	}
	return migrationExec(ctx, conn, "DELETE FROM app_settings WHERE key='bills.probe_skipped'")
}

func migrationRound(value float64, digits int) float64 {
	result, _ := strconv.ParseFloat(strconv.FormatFloat(value, 'f', digits, 64), 64)
	return result
}

func migrateCycleCoverageProjection(ctx context.Context, conn *sql.Conn) error {
	columns, err := migrationColumns(ctx, conn, "price_cycles")
	if err != nil {
		return err
	}
	if columns["coverage"] != columns["coverage_confirmed"] {
		return fmt.Errorf("周期覆盖比率列不完整，已保留原结构并停止升级")
	}
	if columns["coverage"] {
		rows, err := conn.QueryContext(ctx, "SELECT id,units_expected,units_ok,units_locked,coverage,coverage_confirmed FROM price_cycles")
		if err != nil {
			return err
		}
		for rows.Next() {
			var id int64
			var expected, ok, locked any
			var coverage, confirmed sql.NullFloat64
			if err := rows.Scan(&id, &expected, &ok, &locked, &coverage, &confirmed); err != nil {
				rows.Close()
				return err
			}
			wantCoverage, wantConfirmed := sql.NullFloat64{}, sql.NullFloat64{}
			if expected != nil {
				e, valid := expected.(int64)
				if !valid || e < 0 {
					rows.Close()
					return fmt.Errorf("周期%d的冻结计数不完整，已保留原值并停止升级", id)
				}
				if e > 0 {
					o, validOK := ok.(int64)
					l, validLocked := locked.(int64)
					if !validOK || !validLocked || o < 0 || l < 0 {
						rows.Close()
						return fmt.Errorf("周期%d的冻结计数不完整，已保留原值并停止升级", id)
					}
					wantCoverage = sql.NullFloat64{Float64: migrationRound(float64(o)/float64(e), 4), Valid: true}
					wantConfirmed = sql.NullFloat64{Float64: migrationRound((float64(o)+float64(l))/float64(e), 4), Valid: true}
				}
			}
			if coverage != wantCoverage || confirmed != wantConfirmed {
				rows.Close()
				return fmt.Errorf("周期%d的历史覆盖比率与冻结计数不一致，已保留原值并停止升级", id)
			}
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return err
		}
	}
	return migrationDropProjections(ctx, conn, map[string][]string{"price_cycles": {"coverage", "coverage_confirmed"}})
}

func migrationParseTime(value sql.NullString) (*time.Time, error) {
	if !value.Valid {
		return nil, nil
	}
	for _, layout := range []string{"2006-01-02 15:04:05.999999999", "2006-01-02T15:04:05.999999999", "2006-01-02"} {
		if result, err := time.Parse(layout, value.String); err == nil {
			return &result, nil
		}
	}
	return nil, fmt.Errorf("历史时间无法解析，已保留原值")
}

func migrateCycleTimingProjection(ctx context.Context, conn *sql.Conn) error {
	columns, err := migrationColumns(ctx, conn, "price_cycles")
	if err != nil {
		return err
	}
	if columns["duration_seconds"] != columns["stage_ms_json"] {
		return fmt.Errorf("周期历史耗时列不完整，已保留原结构并停止升级")
	}
	if columns["duration_seconds"] {
		rows, err := conn.QueryContext(ctx, `SELECT id,CAST(started_at AS TEXT),CAST(running_at AS TEXT),CAST(repairing_at AS TEXT),CAST(finalizing_at AS TEXT),CAST(finished_at AS TEXT),duration_seconds,stage_ms_json FROM price_cycles WHERE units_expected IS NOT NULL`)
		if err != nil {
			return err
		}
		for rows.Next() {
			var id int64
			var raw [5]sql.NullString
			var duration sql.NullFloat64
			var stages sql.NullString
			if err := rows.Scan(&id, &raw[0], &raw[1], &raw[2], &raw[3], &raw[4], &duration, &stages); err != nil {
				rows.Close()
				return err
			}
			var times [5]*time.Time
			for i, value := range raw {
				times[i], err = migrationParseTime(value)
				if err != nil {
					rows.Close()
					return err
				}
			}
			want := sql.NullFloat64{}
			if times[0] != nil && times[4] != nil {
				want = sql.NullFloat64{Float64: migrationRound(float64(times[4].Sub(*times[0])/time.Microsecond)/1e6, 1), Valid: true}
			}
			elapsed := func(a, b *time.Time) float64 {
				if a == nil || b == nil {
					return 0
				}
				return math.Max(0, math.Trunc(float64(b.Sub(*a)/time.Microsecond)/1e6*1000))
			}
			runningEnd := times[2]
			if runningEnd == nil {
				runningEnd = times[3]
			}
			if runningEnd == nil {
				runningEnd = times[4]
			}
			expected := map[string]any{"planning": elapsed(times[0], times[1]), "running": elapsed(times[1], runningEnd), "repairing": elapsed(times[2], times[3]), "finalizing": elapsed(times[3], times[4])}
			var actual any
			if stages.Valid {
				if err := json.Unmarshal([]byte(stages.String), &actual); err != nil {
					rows.Close()
					return err
				}
			}
			if duration != want || !reflect.DeepEqual(actual, expected) {
				rows.Close()
				return fmt.Errorf("周期%d的历史耗时与时间边界不一致，已保留原值并停止升级", id)
			}
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return err
		}
	}
	return migrationDropProjections(ctx, conn, map[string][]string{"price_cycles": {"duration_seconds", "stage_ms_json"}})
}

func migrateProviderConfig(ctx context.Context, conn *sql.Conn) error {
	legacy := []string{"protocol", "base_url", "models", "models_disabled", "api_key", "context_window"}
	rows, err := conn.QueryContext(ctx, "SELECT key,CAST(value_json AS TEXT) FROM app_settings WHERE key IN ('pilot.llm.protocol','pilot.llm.base_url','pilot.llm.models','pilot.llm.models_disabled','pilot.llm.api_key','pilot.llm.context_window','pilot.llm.providers','pilot.llm.provider_key.legacy-v1')")
	if err != nil {
		return err
	}
	values := map[string]any{}
	rawValues := map[string]string{}
	for rows.Next() {
		var key string
		var stored sql.NullString
		if err := rows.Scan(&key, &stored); err != nil {
			rows.Close()
			return err
		}
		raw := "null"
		if stored.Valid {
			raw = stored.String
		}
		value, err := migrationDecodeJSON(raw)
		if err != nil {
			rows.Close()
			return err
		}
		values[strings.TrimPrefix(key, "pilot.llm.")] = value
		rawValues[strings.TrimPrefix(key, "pilot.llm.")] = raw
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	present := false
	for _, key := range legacy {
		if _, ok := values[key]; ok {
			present = true
			break
		}
	}
	if !present {
		return nil
	}
	if _, ok := values["providers"].([]any); !ok {
		if _, exists := values["provider_key.legacy-v1"]; exists {
			return fmt.Errorf("旧供应商迁移身份已被占用，已保留原配置并停止升级")
		}
		cleanString := func(value any, fallback string) string {
			if !migrationTruthy(value) {
				return fallback
			}
			return strings.TrimSpace(migrationString(value))
		}
		protocol := cleanString(values["protocol"], "openai")
		if protocol != "openai" && protocol != "openai-responses" && protocol != "anthropic" && protocol != "ollama" {
			protocol = "openai"
		}
		models := func(raw any) []string {
			out := []string{}
			if items, ok := raw.([]any); ok {
				for _, item := range items {
					s := migrationString(item)
					if strings.TrimSpace(s) != "" {
						out = append(out, s)
						if len(out) == 50 {
							break
						}
					}
				}
			}
			return out
		}
		var window any
		if raw := values["context_window"]; raw != nil {
			switch value := raw.(type) {
			case bool:
				if value {
					window = int64(1)
				}
			case json.Number:
				if f, err := strconv.ParseFloat(value.String(), 64); err == nil && f >= 1 && f < 2000001 {
					window = int64(f)
				}
			case string:
				if n, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64); err == nil && n > 0 && n <= 2000000 {
					window = n
				}
			}
		}
		provider := map[string]any{"id": "legacy-v1", "name": "默认接入", "protocol": protocol, "base_url": cleanString(values["base_url"], ""), "models": models(values["models"]), "models_disabled": models(values["models_disabled"]), "context_window": window}
		encoded, err := json.Marshal([]any{provider})
		if err != nil {
			return err
		}
		now := time.Now().In(timeutil.Beijing).Format("2006-01-02 15:04:05.000000")
		pairs := [][2]string{{"pilot.llm.providers", string(encoded)}, {"pilot.llm.active", `"legacy-v1"`}}
		if key, exists := values["api_key"]; exists && migrationTruthy(key) {
			pairs = append(pairs, [2]string{"pilot.llm.provider_key.legacy-v1", rawValues["api_key"]})
		}
		encodedPairs, err := json.Marshal(pairs)
		if err != nil {
			return err
		}
		if _, err := conn.ExecContext(ctx, `INSERT INTO app_settings(key,value_json,updated_at) SELECT json_extract(value,'$[0]'),json_extract(value,'$[1]'),? FROM json_each(?) WHERE 1 ON CONFLICT(key) DO UPDATE SET value_json=excluded.value_json,updated_at=excluded.updated_at`, now, string(encodedPairs)); err != nil {
			return err
		}
	}
	return migrationExec(ctx, conn, "DELETE FROM app_settings WHERE key IN ('pilot.llm.protocol','pilot.llm.base_url','pilot.llm.models','pilot.llm.models_disabled','pilot.llm.api_key','pilot.llm.context_window')")
}

type migrationCooldownNode struct {
	id, runtime  string
	original     sql.NullString
	subscription sql.NullInt64
	until        *time.Time
	ambiguous    bool
}

func migrateNodeCooldown(ctx context.Context, conn *sql.Conn) error {
	columns, err := migrationColumns(ctx, conn, "clash_nodes")
	if err != nil {
		return err
	}
	if len(columns) == 0 {
		return nil
	}
	if len(columns) != 4 || !columns["id"] || !columns["subscription_id"] || !columns["name"] || !columns["cooldown_until"] {
		return fmt.Errorf("旧节点冷却结构未知，已保留原数据并停止升级")
	}
	extensions, err := conn.QueryContext(ctx, "SELECT sql FROM sqlite_schema WHERE type IN ('view','trigger') AND sql IS NOT NULL")
	if err != nil {
		return err
	}
	mentions := regexp.MustCompile(`(?i)\bclash_nodes\b`)
	for extensions.Next() {
		var ddl string
		if err := extensions.Scan(&ddl); err != nil {
			extensions.Close()
			return err
		}
		if mentions.MatchString(ddl) {
			extensions.Close()
			return fmt.Errorf("旧节点冷却仍被扩展视图或触发器引用，已停止升级")
		}
	}
	err = extensions.Err()
	extensions.Close()
	if err != nil {
		return err
	}
	tables, err := migrationTableNames(ctx, conn)
	if err != nil {
		return err
	}
	for _, table := range tables {
		targets, err := migrationForeignTargets(ctx, conn, table)
		if err != nil {
			return err
		}
		for _, target := range targets {
			if strings.EqualFold(target, "clash_nodes") {
				return fmt.Errorf("旧节点冷却仍被外键引用，已停止升级")
			}
		}
	}
	indexes, err := conn.QueryContext(ctx, "SELECT name FROM pragma_index_list('clash_nodes')")
	if err != nil {
		return err
	}
	var names []string
	for indexes.Next() {
		var name string
		if err := indexes.Scan(&name); err != nil {
			indexes.Close()
			return err
		}
		names = append(names, name)
	}
	err = indexes.Err()
	indexes.Close()
	if err != nil {
		return err
	}
	for _, name := range names {
		if name != "ix_clash_nodes_sub_name" {
			return fmt.Errorf("旧节点冷却索引未知，已停止升级")
		}
		if err := migrationCheckIndex(ctx, conn, "clash_nodes", name, []string{"subscription_id", "name"}); err != nil {
			return err
		}
	}
	rows, err := conn.QueryContext(ctx, "SELECT node_id,runtime_name,subscription_id,original_name,CAST(cooldown_until AS TEXT) FROM proxy_nodes")
	if err != nil {
		return err
	}
	byRuntime := map[string]*migrationCooldownNode{}
	bySource := map[string]*migrationCooldownNode{}
	sourceKey := func(sub int64, name string) string { return strconv.FormatInt(sub, 10) + "\x00" + name }
	for rows.Next() {
		node := &migrationCooldownNode{}
		var raw sql.NullString
		if err := rows.Scan(&node.id, &node.runtime, &node.subscription, &node.original, &raw); err != nil {
			rows.Close()
			return err
		}
		node.until, err = migrationParseTime(raw)
		if err != nil {
			rows.Close()
			return err
		}
		byRuntime[node.runtime] = node
		if node.subscription.Valid && node.original.Valid {
			key := sourceKey(node.subscription.Int64, node.original.String)
			if _, exists := bySource[key]; exists {
				bySource[key] = &migrationCooldownNode{ambiguous: true}
			} else {
				bySource[key] = node
			}
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	match := func(sub int64, name string) *migrationCooldownNode {
		keys := proxypool.NameKeys(name)
		for _, key := range keys {
			if node := bySource[sourceKey(sub, key)]; node != nil {
				return node
			}
		}
		owned := func(node *migrationCooldownNode) bool {
			return node != nil && (node.subscription.Valid && node.subscription.Int64 == sub || !node.subscription.Valid && strings.HasPrefix(node.runtime, strconv.FormatInt(sub, 10)+"|"))
		}
		for _, key := range keys {
			if node := byRuntime[strconv.FormatInt(sub, 10)+"|"+key]; owned(node) {
				return node
			}
		}
		if node := byRuntime[name]; owned(node) {
			return node
		}
		prefix, rest, has := strings.Cut(name, "|")
		if has && prefix == strconv.FormatInt(sub, 10) {
			for _, key := range proxypool.NameKeys(rest) {
				if node := bySource[sourceKey(sub, key)]; node != nil {
					return node
				}
			}
		}
		return nil
	}
	rows, err = conn.QueryContext(ctx, "SELECT subscription_id,name,CAST(cooldown_until AS TEXT) FROM clash_nodes")
	if err != nil {
		return err
	}
	deadlines := map[string]time.Time{}
	nowLocal := time.Now().In(timeutil.Beijing)
	now := time.Date(nowLocal.Year(), nowLocal.Month(), nowLocal.Day(), nowLocal.Hour(), nowLocal.Minute(), nowLocal.Second(), nowLocal.Nanosecond(), time.UTC)
	for rows.Next() {
		var sub int64
		var name string
		var raw sql.NullString
		if err := rows.Scan(&sub, &name, &raw); err != nil {
			rows.Close()
			return err
		}
		until, err := migrationParseTime(raw)
		if err != nil {
			rows.Close()
			return err
		}
		if until == nil {
			continue
		}
		node := match(sub, name)
		if node == nil || node.ambiguous {
			if until.After(now) {
				rows.Close()
				return fmt.Errorf("旧节点存在未能唯一归属的有效冷却，已保留原值并停止升级")
			}
			continue
		}
		deadline := *until
		if node.until != nil && node.until.After(deadline) {
			deadline = *node.until
		}
		if previous, exists := deadlines[node.id]; exists && previous.After(deadline) {
			deadline = previous
		}
		deadlines[node.id] = deadline
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	if len(deadlines) > 0 {
		var values [][2]string
		for id, deadline := range deadlines {
			values = append(values, [2]string{id, deadline.Format("2006-01-02 15:04:05.000000")})
		}
		encoded, err := json.Marshal(values)
		if err != nil {
			return err
		}
		if _, err := conn.ExecContext(ctx, `UPDATE proxy_nodes SET cooldown_until=(SELECT json_extract(value,'$[1]') FROM json_each(?) WHERE json_extract(value,'$[0]')=node_id) WHERE node_id IN (SELECT json_extract(value,'$[0]') FROM json_each(?))`, string(encoded), string(encoded)); err != nil {
			return err
		}
	}
	return migrationExec(ctx, conn, "DROP TABLE clash_nodes")
}
