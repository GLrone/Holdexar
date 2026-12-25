package migration

import (
	"context"
	"database/sql"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"holdexar/server-go/internal/store"
)

func TestPrepareDatabaseHistoricalVersionMatrix(t *testing.T) {
	t.Parallel()
	for version := 1; version <= store.CurrentSchemaVersion; version++ {
		version := version
		t.Run(strconv.Itoa(version), func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(t.TempDir(), "holdexar.db")
			db, err := store.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			if err := store.InitializeFreshDatabase(context.Background(), db); err != nil {
				db.Close()
				t.Fatal(err)
			}
			for _, sql := range []string{
				"CREATE TABLE kept_user_data(value TEXT)",
				"INSERT INTO kept_user_data VALUES('preserve')",
				"PRAGMA user_version=" + strconv.Itoa(version),
			} {
				if _, err := db.Exec(sql); err != nil {
					db.Close()
					t.Fatal(err)
				}
			}
			db.Close()
			db, wdb, err := PrepareDatabase(context.Background(), path)
			if err != nil {
				t.Fatal(err)
			}
			defer wdb.Close()
			defer db.Close()
			var actual int
			if err := db.QueryRow("PRAGMA user_version").Scan(&actual); err != nil || actual != store.CurrentSchemaVersion {
				t.Fatalf("version=%d, %v", actual, err)
			}
			var value string
			if err := db.QueryRow("SELECT value FROM kept_user_data").Scan(&value); err != nil || value != "preserve" {
				t.Fatalf("user value=%q, %v", value, err)
			}
			if result, err := store.QuickCheck(path); err != nil || result != "ok" {
				t.Fatalf("integrity=%q, %v", result, err)
			}
			if version < store.CurrentSchemaVersion {
				if actual, err := store.ReadSchemaVersion(path + ".pre-migration.bak"); err != nil || actual != version {
					t.Fatalf("snapshot version=%d, %v", actual, err)
				}
			}
		})
	}
}

func TestV48UpgradeKeepsHistoricalStandaloneJobsDormant(t *testing.T) {
	path := filepath.Join(t.TempDir(), "holdexar.db")
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = store.InitializeFreshDatabase(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		"DROP INDEX ix_crawl_jobs_notification_scan",
		"DROP INDEX ix_crawl_jobs_event_retry",
		"DROP INDEX ix_price_cycles_event_retry",
		"ALTER TABLE crawl_jobs DROP COLUMN notification_scan_json",
		"ALTER TABLE crawl_jobs DROP COLUMN event_retry_json",
		"ALTER TABLE price_cycles DROP COLUMN event_retry_json",
		"INSERT INTO crawl_jobs(id,kind,status) VALUES(7,'repair','done')",
		"PRAGMA user_version=48",
	} {
		if _, err = db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()
	db, wdb, err := PrepareDatabase(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	defer wdb.Close()
	var n int
	if err = db.QueryRow("SELECT count(*) FROM crawl_jobs WHERE id=7 AND event_retry_json IS NULL AND notification_scan_json IS NULL").Scan(&n); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if ok, err := warmDatabaseReady(t.Context(), db); err != nil || !ok {
		t.Fatal(ok, err)
	}
}

func TestPrepareDatabaseSeedsAndMigratesLegacyRegionChoice(t *testing.T) {
	path := filepath.Join(t.TempDir(), "holdexar.db")
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE app_settings(key TEXT PRIMARY KEY,value_json JSON,updated_at DATETIME);
INSERT INTO app_settings VALUES('crawl.enabled_regions','["cn","us"]',NULL);
PRAGMA user_version=32;`); err != nil {
		db.Close()
		t.Fatal(err)
	}
	db.Close()
	db, wdb, err := PrepareDatabase(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer wdb.Close()
	defer db.Close()
	var count int
	if err := db.QueryRow("SELECT count(*) FROM crawl_regions WHERE enabled=1").Scan(&count); err != nil || count != 2 {
		t.Fatalf("enabled=%d, %v", count, err)
	}
	if err := db.QueryRow("SELECT count(*) FROM tags").Scan(&count); err != nil || count != 429 {
		t.Fatalf("tags=%d, %v", count, err)
	}
	if err := db.QueryRow("SELECT count(*) FROM app_settings WHERE key='crawl.enabled_regions'").Scan(&count); err != nil || count != 0 {
		t.Fatalf("legacy setting=%d, %v", count, err)
	}
}

func TestPrepareDatabaseMigratesRealPreV35LegacySchema(t *testing.T) {
	path := filepath.Join(t.TempDir(), "holdexar.db")
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	legacyDDL := []string{
		`CREATE TABLE app_settings("key" VARCHAR(64) NOT NULL PRIMARY KEY, value_json JSON, updated_at DATETIME)`,
		`INSERT INTO app_settings VALUES
			('ui.theme', '"dark"', '2026-01-01 00:00:00'),
			('crawl.enabled_regions', '["cn","us"]', '2026-01-01 00:00:00'),
			('bills.probe_skipped', 'true', '2026-01-01 00:00:00'),
			('pilot.llm.protocol', '"openai"', '2026-01-01 00:00:00'),
			('pilot.llm.base_url', '"https://api.example.invalid/v1"', '2026-01-01 00:00:00'),
			('pilot.llm.models', '["gpt-4o-mini"]', '2026-01-01 00:00:00')`,
		`CREATE TABLE games (
			appid BIGINT NOT NULL PRIMARY KEY,
			name VARCHAR(512) NOT NULL,
			name_en VARCHAR(512),
			family_sharing BOOLEAN NOT NULL DEFAULT 0,
			trading_cards BOOLEAN NOT NULL DEFAULT 0,
			is_epic BOOLEAN NOT NULL DEFAULT 0,
			is_hb BOOLEAN NOT NULL DEFAULT 0,
			hl_flag INTEGER NOT NULL DEFAULT 0,
			pp_flag INTEGER NOT NULL DEFAULT 0,
			is_adult BOOLEAN NOT NULL DEFAULT 0,
			is_visual_novel BOOLEAN NOT NULL DEFAULT 0,
			removed_strikes INTEGER NOT NULL DEFAULT 0,
			positive_reviews INTEGER NOT NULL DEFAULT 0,
			review_count INTEGER NOT NULL DEFAULT 0,
			view_count INTEGER NOT NULL DEFAULT 0
		)`,
		`CREATE VIRTUAL TABLE games_name_fts USING fts5(appid UNINDEXED, name_bi)`,
		`CREATE TRIGGER games_name_bi_ai AFTER INSERT ON games BEGIN INSERT INTO games_name_fts(appid, name_bi) VALUES (new.appid, name_bigram(new.name, new.name_en)); END`,
		`CREATE TRIGGER games_name_bi_au AFTER UPDATE OF name, name_en ON games WHEN old.name IS NOT new.name OR old.name_en IS NOT new.name_en BEGIN DELETE FROM games_name_fts WHERE appid = old.appid; INSERT INTO games_name_fts(appid, name_bi) VALUES (new.appid, name_bigram(new.name, new.name_en)); END`,
		`CREATE TRIGGER games_name_bi_ad AFTER DELETE ON games BEGIN DELETE FROM games_name_fts WHERE appid = old.appid; END`,
		`INSERT INTO games(appid, name, name_en) VALUES (620, 'Portal 2', 'Portal 2'), (1091500, 'Cyberpunk 2077', 'Cyberpunk 2077')`,
		`CREATE TABLE tracked_accounts (
			steamid VARCHAR(20) NOT NULL PRIMARY KEY,
			label VARCHAR(100),
			persona_name VARCHAR(100),
			avatar_url VARCHAR(500),
			kinds_json JSON,
			last_sync_at DATETIME,
			created_at DATETIME,
			item_count INTEGER DEFAULT 0
		)`,
		`INSERT INTO tracked_accounts(steamid, label, persona_name, item_count) VALUES ('76561198000000001', 'main', 'Tester', 12)`,
		`CREATE TABLE bill_imports (
			id INTEGER NOT NULL PRIMARY KEY,
			nickname VARCHAR(120) NOT NULL,
			avatar_base64 TEXT NOT NULL,
			source_file VARCHAR(300) NOT NULL,
			imported_at DATETIME,
			warnings_json TEXT NOT NULL,
			game_net_fen BIGINT,
			game_spend_fen BIGINT,
			game_refund_fen BIGINT,
			orders INTEGER,
			fx_missing INTEGER
		)`,
		`INSERT INTO bill_imports VALUES (1, 'Tester', '', '2025.csv', '2026-01-01 00:00:00', '[]', 1000, 1200, 200, 3, 0)`,
		`CREATE TABLE price_cycles (
			id INTEGER NOT NULL PRIMARY KEY AUTOINCREMENT,
			kind VARCHAR(20) NOT NULL,
			status VARCHAR(20) NOT NULL,
			scope VARCHAR(20) NOT NULL,
			started_at DATETIME,
			running_at DATETIME,
			repairing_at DATETIME,
			finalizing_at DATETIME,
			finished_at DATETIME,
			units_expected INTEGER,
			units_ok INTEGER,
			units_locked INTEGER,
			coverage FLOAT,
			coverage_confirmed FLOAT,
			duration_seconds FLOAT,
			stage_ms_json JSON
		)`,
		`INSERT INTO price_cycles VALUES (1, 'full', 'done', 'all', '2026-01-01 00:00:00', '2026-01-01 00:00:00', NULL, NULL, '2026-01-01 00:00:00.100000', 10, 8, 1, 0.8, 0.9, 0.1, '{"planning":0,"running":100,"repairing":0,"finalizing":0}')`,
		`CREATE TABLE monitor_targets (
			id INTEGER NOT NULL PRIMARY KEY,
			target_type VARCHAR(16) NOT NULL,
			target_id BIGINT NOT NULL,
			state VARCHAR(16) NOT NULL DEFAULT 'released',
			priority INTEGER NOT NULL DEFAULT 0,
			created_at DATETIME,
			updated_at DATETIME,
			activated_at DATETIME,
			released_at DATETIME,
			excluded_at DATETIME
		)`,
		`CREATE INDEX ix_monitor_target_state ON monitor_targets(target_type, state)`,
		`CREATE INDEX ix_monitor_target_order ON monitor_targets(state, priority, target_id)`,
		`CREATE TABLE monitor_sources (
			id INTEGER NOT NULL PRIMARY KEY,
			target_type VARCHAR(16) NOT NULL,
			target_id BIGINT NOT NULL,
			source VARCHAR(32) NOT NULL,
			priority INTEGER NOT NULL,
			active BOOLEAN NOT NULL,
			created_at DATETIME,
			updated_at DATETIME
		)`,
		`CREATE TABLE monitor_exclusions (
			id INTEGER NOT NULL PRIMARY KEY,
			target_type VARCHAR(16) NOT NULL,
			target_id BIGINT NOT NULL,
			reason VARCHAR(200),
			active BOOLEAN NOT NULL,
			created_at DATETIME,
			cleared_at DATETIME
		)`,
		`INSERT INTO monitor_targets(id, target_type, target_id, state, priority) VALUES (1, 'game', 620, 'active', 100)`,
		`INSERT INTO monitor_sources(id, target_type, target_id, source, priority, active) VALUES (1, 'game', 620, 'favorite', 100, 1)`,
		`CREATE TABLE achievement_games (
			steamid VARCHAR(20) NOT NULL,
			appid BIGINT NOT NULL,
			name VARCHAR(400),
			playtime_min INTEGER NOT NULL,
			last_played BIGINT NOT NULL,
			total_achievements INTEGER NOT NULL,
			unlocked INTEGER NOT NULL,
			source VARCHAR(12) NOT NULL,
			platinum BOOLEAN NOT NULL DEFAULT 0,
			updated_at DATETIME NOT NULL,
			PRIMARY KEY (steamid, appid)
		)`,
		`INSERT INTO achievement_games VALUES ('76561198000000001', 620, 'Portal 2', 120, 1700000000, 10, 10, 'owned', 1, '2026-01-01 00:00:00')`,
		`CREATE TABLE challenge_progress (
			steamid VARCHAR(20) NOT NULL,
			challenge_id VARCHAR(40) NOT NULL,
			progress INTEGER NOT NULL,
			target INTEGER NOT NULL,
			status VARCHAR(12) NOT NULL,
			completed_at DATETIME,
			claimed_at DATETIME,
			updated_at DATETIME NOT NULL,
			PRIMARY KEY (steamid, challenge_id)
		)`,
		`INSERT INTO challenge_progress VALUES ('76561198000000001', 'first_trophy', 1, 1, 'claimed', '2026-01-01 00:00:00', NULL, '2026-01-01 00:00:00')`,
		`CREATE TABLE agent_sessions (
			id VARCHAR(32) NOT NULL PRIMARY KEY,
			title TEXT,
			context_snapshot JSON,
			context_version INTEGER DEFAULT 0,
			context_updated_at DATETIME,
			created_at DATETIME,
			updated_at DATETIME
		)`,
		`INSERT INTO agent_sessions VALUES ('sess-1', '', NULL, 0, NULL, '2026-01-01 00:00:00', '2026-01-01 00:00:00')`,
		`CREATE TABLE proxy_nodes (
			id INTEGER NOT NULL PRIMARY KEY,
			node_id VARCHAR(64) NOT NULL UNIQUE,
			runtime_name VARCHAR(400) NOT NULL UNIQUE,
			proxy_type VARCHAR(32) NOT NULL,
			server VARCHAR(255),
			normalized_config JSON,
			state VARCHAR(16) NOT NULL,
			subscription_id INTEGER,
			original_name VARCHAR(255),
			consecutive_failures INTEGER NOT NULL DEFAULT 0,
			cooldown_until DATETIME
		)`,
		`INSERT INTO proxy_nodes VALUES (1, 'n1', '1|HK-01', 'ss', 'hk.example', '{}', 'ACTIVE', 1, 'HK-01', 0, NULL)`,
		`CREATE TABLE clash_nodes (
			id INTEGER NOT NULL PRIMARY KEY,
			subscription_id INTEGER,
			name TEXT,
			cooldown_until DATETIME
		)`,
		`CREATE INDEX ix_clash_nodes_sub_name ON clash_nodes(subscription_id, name)`,
		`INSERT INTO clash_nodes VALUES (1, 1, 'HK-01', '2099-01-01 00:00:00')`,
		`CREATE TABLE notification_candidates (
			id INTEGER NOT NULL PRIMARY KEY,
			source_kind VARCHAR(16) NOT NULL DEFAULT 'price_event',
			event_id INTEGER NOT NULL,
			cycle_id INTEGER NOT NULL DEFAULT 1,
			appid INTEGER NOT NULL DEFAULT 620,
			region_code VARCHAR(8),
			event_type VARCHAR(32) NOT NULL DEFAULT 'price_drop',
			category VARCHAR(16) NOT NULL DEFAULT 'price',
			recipient VARCHAR(200) NOT NULL,
			status VARCHAR(12) NOT NULL DEFAULT 'pending',
			attempts INTEGER NOT NULL DEFAULT 0
		)`,
		`CREATE UNIQUE INDEX ux_notification_candidate ON notification_candidates(event_id, recipient)`,
		`INSERT INTO notification_candidates(id, source_kind, event_id, recipient) VALUES (1, 'price_event', 99, 'user@example.invalid')`,
		`PRAGMA user_version = 24`,
	}
	for _, stmt := range legacyDDL {
		if _, err := db.Exec(stmt); err != nil {
			db.Close()
			t.Fatalf("legacy fixture failed (%s): %v", stmt, err)
		}
	}
	db.Close()

	readDB, writeDB, err := PrepareDatabase(context.Background(), path)
	if err != nil {
		t.Fatalf("PrepareDatabase(v24): %v", err)
	}
	defer writeDB.Close()
	defer readDB.Close()

	var version int
	if err := readDB.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != store.CurrentSchemaVersion {
		t.Fatalf("version=%d want %d (err=%v)", version, store.CurrentSchemaVersion, err)
	}
	if res, err := store.QuickCheck(path); err != nil || res != "ok" {
		t.Fatalf("QuickCheck=%q err=%v", res, err)
	}

	// Verify v35 tables and v35/v36/v37 added columns exist.
	for _, query := range []string{
		"SELECT COUNT(*) FROM history_tasks",
		"SELECT COUNT(*) FROM history_coverage",
		"SELECT name_cn, name_cn_source, history_low_state FROM games WHERE appid=620",
		"SELECT steam_id FROM bill_imports WHERE id=1",
		"SELECT platform, external_id, auth_mode FROM tracked_accounts WHERE steamid='76561198000000001'",
	} {
		if rows, qerr := readDB.Query(query); qerr != nil {
			t.Fatalf("post-migration query %q failed: %v", query, qerr)
		} else {
			rows.Close()
		}
	}

	// Verify retired legacy table and dropped projection columns are gone.
	var clashExists int
	if err := readDB.QueryRow("SELECT COUNT(*) FROM sqlite_schema WHERE type='table' AND name='clash_nodes'").Scan(&clashExists); err != nil || clashExists != 0 {
		t.Fatalf("clash_nodes still present: %d err=%v", clashExists, err)
	}
	conn, err := readDB.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	for table, dropped := range map[string][]string{
		"bill_imports":       {"game_net_fen", "orders"},
		"tracked_accounts":   {"item_count"},
		"price_cycles":       {"coverage", "coverage_confirmed", "duration_seconds", "stage_ms_json"},
		"monitor_targets":    {"state", "priority"},
		"achievement_games":  {"platinum"},
		"challenge_progress": {"target"},
		"agent_sessions":     {"title", "context_snapshot"},
	} {
		cols, cerr := migrationColumns(context.Background(), conn, table)
		if cerr != nil {
			t.Fatal(cerr)
		}
		for _, col := range dropped {
			if cols[col] {
				t.Fatalf("retired column %s.%s still exists", table, col)
			}
		}
	}

	// Verify preserved and transformed data across steps 25..37.
	var gameName, accountPlatform, billFile, theme, cooldown, providers string
	if err := readDB.QueryRow("SELECT name FROM games WHERE appid=620").Scan(&gameName); err != nil || gameName != "Portal 2" {
		t.Fatalf("preserved game=%q err=%v", gameName, err)
	}
	if err := readDB.QueryRow("SELECT platform FROM tracked_accounts WHERE steamid='76561198000000001'").Scan(&accountPlatform); err != nil || accountPlatform != "steam" {
		t.Fatalf("tracked_account platform=%q err=%v", accountPlatform, err)
	}
	if err := readDB.QueryRow("SELECT source_file FROM bill_imports WHERE id=1").Scan(&billFile); err != nil || billFile != "2025.csv" {
		t.Fatalf("bill source_file=%q err=%v", billFile, err)
	}
	if err := readDB.QueryRow("SELECT value_json FROM app_settings WHERE key='ui.theme'").Scan(&theme); err != nil || theme != `"dark"` {
		t.Fatalf("preserved setting=%q err=%v", theme, err)
	}
	if err := readDB.QueryRow("SELECT CAST(cooldown_until AS TEXT) FROM proxy_nodes WHERE node_id='n1'").Scan(&cooldown); err != nil || cooldown != "2099-01-01 00:00:00.000000" {
		t.Fatalf("migrated cooldown=%q err=%v", cooldown, err)
	}
	if err := readDB.QueryRow("SELECT value_json FROM app_settings WHERE key='pilot.llm.providers'").Scan(&providers); err != nil || !strings.Contains(providers, "legacy-v1") {
		t.Fatalf("migrated providers=%q err=%v", providers, err)
	}

	// Verify v35 trigger updates games_name_fts when name_cn changes, and v34 index allows distinct source_kind.
	if _, err := writeDB.Exec("UPDATE games SET name_cn='赛博朋克' WHERE appid=1091500"); err != nil {
		t.Fatal(err)
	}
	var ftsHits int
	if err := readDB.QueryRow("SELECT COUNT(*) FROM games_name_fts WHERE games_name_fts MATCH '赛博'").Scan(&ftsHits); err != nil || ftsHits != 1 {
		t.Fatalf("v35 name_cn FTS trigger hits=%d err=%v", ftsHits, err)
	}
	if _, err := writeDB.Exec("INSERT INTO notification_candidates(id, source_kind, event_id, recipient) VALUES (2, 'alert_event', 99, 'user@example.invalid')"); err != nil {
		t.Fatalf("v34 source_kind index failed: %v", err)
	}

	snapVersion, err := store.ReadSchemaVersion(path + ".pre-migration.bak")
	if err != nil || snapVersion != 24 {
		t.Fatalf("pre-migration backup version=%d err=%v", snapVersion, err)
	}
}

func TestMigrateV39AddsMaintainedSeriesBucketIndexes(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "v39-series.db")
	db, err := store.OpenWrite(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.InitializeFreshDatabase(ctx, db); err != nil {
		db.Close()
		t.Fatal(err)
	}
	_, err = db.ExecContext(ctx, `
		DROP INDEX IF EXISTS ix_games_series_en;
		DROP INDEX IF EXISTS ix_games_series_en2;
		DROP INDEX IF EXISTS ix_games_series_cn;
		PRAGMA user_version = 39;
		INSERT INTO games (appid, name, name_en, type, family_sharing, trading_cards, is_epic, is_hb,
			hl_flag, pp_flag, diff_fen, is_adult, is_visual_novel, removed_strikes,
			positive_reviews, review_count, view_count)
		VALUES (1, '核心危机', 'Crisis Core Final Fantasy VII', 'GAME', 0, 0, 0, 0,
			0, 0, 0, 0, 0, 0, 0, 0, 0)`)
	db.Close()
	if err != nil {
		t.Fatal(err)
	}
	rdb, wdb, err := PrepareDatabase(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer rdb.Close()
	defer wdb.Close()
	var count int
	if err := rdb.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_schema WHERE type='index'
		AND name IN ('ix_games_series_en', 'ix_games_series_en2', 'ix_games_series_cn')`).Scan(&count); err != nil || count != 3 {
		t.Fatalf("series bucket indexes=%d err=%v", count, err)
	}
	for _, check := range []struct{ expression, key string }{
		{"0", "final"}, {"1", "fantasy"}, {"2", "核心"},
	} {
		if err := rdb.QueryRowContext(ctx, "SELECT count(*) FROM games WHERE series_bucket_v1(name,name_en,"+check.expression+")=?", check.key).Scan(&count); err != nil || count != 1 {
			t.Fatalf("bucket %s=%d err=%v", check.key, count, err)
		}
	}
	if _, err := wdb.ExecContext(ctx, "UPDATE games SET name_en='Portal 2' WHERE appid=1"); err != nil {
		t.Fatal(err)
	}
	if err := rdb.QueryRowContext(ctx, "SELECT count(*) FROM games WHERE series_bucket_v1(name,name_en,0)='final'").Scan(&count); err != nil || count != 0 {
		t.Fatalf("stale bucket rows=%d err=%v", count, err)
	}
	if err := rdb.QueryRowContext(ctx, "SELECT count(*) FROM games WHERE series_bucket_v1(name,name_en,0)='portal'").Scan(&count); err != nil || count != 1 {
		t.Fatalf("updated bucket rows=%d err=%v", count, err)
	}
}

func TestMigrateV37ToV38EditionIdentityAndSanitization(t *testing.T) {
	path := filepath.Join(t.TempDir(), "v37.db")
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.InitializeFreshDatabase(context.Background(), db); err != nil {
		db.Close()
		t.Fatal(err)
	}
	seedSQL := []string{
		`DROP TABLE IF EXISTS game_sub_catalog`,
		`DROP TABLE IF EXISTS edition_overrides`,
		`DROP INDEX IF EXISTS ix_gsc_appid_edition`,
		`INSERT INTO games (appid, name, name_en, type, family_sharing, trading_cards, is_epic, is_hb, hl_flag, pp_flag, diff_fen, is_adult, is_visual_novel, removed_strikes, positive_reviews, review_count, view_count)
		 VALUES (1941540, 'Test', 'Test Game', 'GAME', 0,0,0,0,0,0,0,0,0,0,0,0,0),
		        (5006320, 'A-Train', 'A-Train', 'GAME', 0,0,0,0,0,0,0,0,0,0,0,0,0)`,
		`INSERT INTO game_price_history (appid, region_code, currency, price, original_price, discount_percent, sub_id, is_gold, version_suffix, is_bundle, price_status, cny_fen, source, product_unknown, snapshot_at) VALUES
		 (1941540, 'CN', 'CNY', 5000, 5000, 0, 1001, 0, 'Standard Edition', 0, 'ok', 5000, 'steam', 0, '2026-01-01 10:00:00'),
		 (1941540, 'CN', 'CNY', 9900, 9900, 0, 1687573, 0, 'DIGITAL DELUXE EDITION', 0, 'ok', 9900, 'steam', 0, '2026-01-02 10:00:00'),
		 (1941540, 'CN', 'CNY', 8900, 8900, 0, 1687573, 0, NULL, 0, 'ok', 8900, 'plugin:itad', 0, '2025-12-01 10:00:00'),
		 (1941540, 'CN', 'CNY', 7700, 7700, 0, 9999999, 0, NULL, 0, 'ok', 7700, 'community', 0, '2025-11-01 10:00:00'),
		 (5006320, 'CN', 'CNY', 24800, 24800, 0, 1887927, 0, '[non-JAPAN]', 0, 'ok', 24800, 'steam', 0, '2026-01-03 10:00:00'),
		 (5006320, 'CN', 'CNY', 6800, 6800, 0, 1887928, 0, 'Deluxe Edition Upgrade', 0, 'ok', 6800, 'steam', 0, '2026-01-04 10:00:00')`,
		`PRAGMA user_version = 37`,
	}
	for _, s := range seedSQL {
		if _, err := db.Exec(s); err != nil {
			db.Close()
			t.Fatalf("%s: %v", s, err)
		}
	}
	db.Close()

	rdb, wdb, err := PrepareDatabase(context.Background(), path)
	if err != nil {
		t.Fatalf("PrepareDatabase(v37): %v", err)
	}
	defer wdb.Close()
	defer rdb.Close()

	// 1. Standard Edition cleaned to NULL, DIGITAL DELUXE EDITION normalized.
	var stdSuffix, dlxComSuffix string
	var stdNull, dlxNull bool
	var s1 sql.NullString
	if err := rdb.QueryRow(`SELECT version_suffix FROM game_price_history WHERE appid=1941540 AND sub_id=1001`).Scan(&s1); err != nil || s1.Valid {
		t.Fatalf("Standard Edition should be NULL, got %+v err=%v", s1, err)
	}
	_ = stdSuffix
	_ = stdNull
	_ = dlxNull
	if err := rdb.QueryRow(`SELECT version_suffix FROM game_price_history WHERE appid=1941540 AND sub_id=1687573 AND source='plugin:itad'`).Scan(&dlxComSuffix); err != nil || dlxComSuffix != "Digital Deluxe Edition" {
		t.Fatalf("plugin:itad sub should inherit Digital Deluxe Edition, got %q err=%v", dlxComSuffix, err)
	}
	var unk int
	if err := rdb.QueryRow(`SELECT product_unknown FROM game_price_history WHERE appid=1941540 AND sub_id=9999999`).Scan(&unk); err != nil || unk != 1 {
		t.Fatalf("unconfirmed community sub should flip product_unknown=1, got %d err=%v", unk, err)
	}
	var edKey, regVar string
	var isUp int
	if err := rdb.QueryRow(`SELECT edition_key, COALESCE(region_variant,''), is_upgrade FROM game_sub_catalog WHERE appid=5006320 AND sub_id=1887927`).Scan(&edKey, &regVar, &isUp); err != nil || edKey != "standard" || regVar != "non-JAPAN" || isUp != 0 {
		t.Fatalf("non-JAPAN catalog mismatch: key=%q var=%q up=%d err=%v", edKey, regVar, isUp, err)
	}
	if err := rdb.QueryRow(`SELECT is_upgrade FROM game_sub_catalog WHERE appid=5006320 AND sub_id=1887928`).Scan(&isUp); err != nil || isUp != 1 {
		t.Fatalf("upgrade catalog mismatch: up=%d err=%v", isUp, err)
	}
}
