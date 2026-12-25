package migration

import (
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"holdexar/server-go/internal/store"
)

func lateTestStep(t *testing.T, conn *sql.Conn, version int) error {
	t.Helper()
	ctx := context.Background()
	if err := migrationExec(ctx, conn, "BEGIN IMMEDIATE"); err != nil {
		t.Fatal(err)
	}
	if err := lateMigrationSteps[version](ctx, conn); err != nil {
		_ = migrationExec(ctx, conn, "ROLLBACK")
		return err
	}
	return migrationExec(ctx, conn, "COMMIT")
}

func TestLateProviderMigrationPreservesStoredKey(t *testing.T) {
	_, conn := middleTestConn(t,
		"CREATE TABLE app_settings(key TEXT PRIMARY KEY,value_json JSON,updated_at DATETIME)",
		`INSERT INTO app_settings VALUES ('pilot.llm.protocol','"anthropic"',NULL),('pilot.llm.base_url','" https://example.invalid "',NULL),('pilot.llm.models','[" a ","",3,true]',NULL),('pilot.llm.api_key','"test-encrypted-value"',NULL),('pilot.llm.context_window','"8192"',NULL)`)
	if err := lateTestStep(t, conn, 25); err != nil {
		t.Fatal(err)
	}
	var raw string
	if err := conn.QueryRowContext(context.Background(), "SELECT value_json FROM app_settings WHERE key='pilot.llm.providers'").Scan(&raw); err != nil {
		t.Fatal(err)
	}
	var providers []map[string]any
	if err := json.Unmarshal([]byte(raw), &providers); err != nil {
		t.Fatal(err)
	}
	p := providers[0]
	if p["protocol"] != "anthropic" || p["base_url"] != "https://example.invalid" || p["context_window"] != float64(8192) {
		t.Fatalf("provider = %#v", p)
	}
	models := p["models"].([]any)
	if len(models) != 3 || models[0] != " a " || models[1] != "3" || models[2] != "True" {
		t.Fatalf("models = %#v", models)
	}
	if err := conn.QueryRowContext(context.Background(), "SELECT value_json FROM app_settings WHERE key='pilot.llm.provider_key.legacy-v1'").Scan(&raw); err != nil || raw != `"test-encrypted-value"` {
		t.Fatalf("stored key = %s, %v", raw, err)
	}
	var old int
	if err := conn.QueryRowContext(context.Background(), "SELECT count(*) FROM app_settings WHERE key='pilot.llm.api_key'").Scan(&old); err != nil || old != 0 {
		t.Fatalf("old key count = %d, %v", old, err)
	}
}

func TestLateProjectionMigrationPreservesExtensions(t *testing.T) {
	_, conn := middleTestConn(t,
		"CREATE TABLE bill_imports(id INTEGER PRIMARY KEY,game_net_fen INTEGER)",
		"INSERT INTO bill_imports VALUES(1,500)",
		"CREATE VIEW kept_view AS SELECT game_net_fen FROM bill_imports",
		"CREATE TABLE tracked_accounts(id INTEGER PRIMARY KEY,item_count INTEGER)")
	if err := lateTestStep(t, conn, 26); err == nil {
		t.Fatal("retired column still referenced by extension")
	}
	var value int
	if err := conn.QueryRowContext(context.Background(), "SELECT game_net_fen FROM bill_imports").Scan(&value); err != nil || value != 500 {
		t.Fatalf("projection changed: %d, %v", value, err)
	}
}

func TestLateSessionUnknownContextIsNotDiscarded(t *testing.T) {
	_, conn := middleTestConn(t,
		"CREATE TABLE agent_sessions(id INTEGER PRIMARY KEY,title TEXT,context_snapshot JSON,context_version INTEGER,context_updated_at DATETIME)",
		`INSERT INTO agent_sessions VALUES(1,'kept',NULL,0,NULL)`,
		"CREATE TABLE app_settings(key TEXT PRIMARY KEY,value_json JSON)")
	if err := lateTestStep(t, conn, 30); err == nil {
		t.Fatal("unknown context discarded")
	}
	if err := migrationExec(context.Background(), conn, "UPDATE agent_sessions SET title=''"); err != nil {
		t.Fatal(err)
	}
	if err := lateTestStep(t, conn, 30); err != nil {
		t.Fatal(err)
	}
	columns, err := migrationColumns(context.Background(), conn, "agent_sessions")
	if err != nil || columns["title"] || columns["context_snapshot"] {
		t.Fatalf("old columns remain: %v, %v", columns, err)
	}
}

func TestLateCooldownMovesOnlyUniquelyOwnedDeadline(t *testing.T) {
	_, conn := middleTestConn(t,
		"CREATE TABLE proxy_nodes(node_id TEXT PRIMARY KEY,runtime_name TEXT,subscription_id INTEGER,original_name TEXT,cooldown_until DATETIME)",
		"INSERT INTO proxy_nodes VALUES('node','1|节点',1,'节点','2998-01-01 00:00:00')",
		"CREATE TABLE clash_nodes(id INTEGER PRIMARY KEY,subscription_id INTEGER,name TEXT,cooldown_until DATETIME)",
		"CREATE INDEX ix_clash_nodes_sub_name ON clash_nodes(subscription_id,name)",
		"INSERT INTO clash_nodes VALUES(1,1,'节点 #2','2999-01-01 00:00:00')")
	if err := lateTestStep(t, conn, 31); err != nil {
		t.Fatal(err)
	}
	var deadline string
	if err := conn.QueryRowContext(context.Background(), "SELECT CAST(cooldown_until AS TEXT) FROM proxy_nodes").Scan(&deadline); err != nil || deadline != "2999-01-01 00:00:00.000000" {
		t.Fatalf("deadline = %q, %v", deadline, err)
	}
	if exists, err := migrationTableExists(context.Background(), conn, "clash_nodes"); err != nil || exists {
		t.Fatalf("old cooldown table remains: %v, %v", exists, err)
	}
}

func TestLateCoverageMismatchKeepsFrozenValue(t *testing.T) {
	_, conn := middleTestConn(t,
		"CREATE TABLE price_cycles(id INTEGER PRIMARY KEY,units_expected INTEGER,units_ok INTEGER,units_locked INTEGER,coverage FLOAT,coverage_confirmed FLOAT)",
		"INSERT INTO price_cycles VALUES(1,64,15,1,0.9,0.25)")
	if err := lateTestStep(t, conn, 32); err == nil {
		t.Fatal("inconsistent coverage was discarded")
	}
	if err := migrationExec(context.Background(), conn, "UPDATE price_cycles SET coverage=0.2344"); err != nil {
		t.Fatal(err)
	}
	if err := lateTestStep(t, conn, 32); err != nil {
		t.Fatal(err)
	}
}

func TestLateCooldownCanMatchRuntimeWithoutOriginalName(t *testing.T) {
	_, conn := middleTestConn(t,
		"CREATE TABLE proxy_nodes(node_id TEXT PRIMARY KEY,runtime_name TEXT,subscription_id INTEGER,original_name TEXT,cooldown_until DATETIME)",
		"INSERT INTO proxy_nodes VALUES('node','1|节点',1,NULL,NULL)",
		"CREATE TABLE clash_nodes(id INTEGER PRIMARY KEY,subscription_id INTEGER,name TEXT,cooldown_until DATETIME)",
		"INSERT INTO clash_nodes VALUES(1,1,'节点','2999-01-01 00:00:00')")
	if err := lateTestStep(t, conn, 31); err != nil {
		t.Fatal(err)
	}
	var deadline string
	if err := conn.QueryRowContext(context.Background(), "SELECT CAST(cooldown_until AS TEXT) FROM proxy_nodes").Scan(&deadline); err != nil || deadline != "2999-01-01 00:00:00.000000" {
		t.Fatalf("deadline=%q, %v", deadline, err)
	}
}

func TestLateV39QueryHotspotIndexesAndQueryPlan(t *testing.T) {
	path := filepath.Join(t.TempDir(), "holdexar.db")
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.InitializeFreshDatabase(context.Background(), db); err != nil {
		db.Close()
		t.Fatal(err)
	}
	for _, ddl := range []string{
		"DROP INDEX IF EXISTS ix_wishlist_items_appid_active",
		"DROP INDEX IF EXISTS ix_crawl_jobs_status",
		"DROP INDEX IF EXISTS ix_gcp_last_success_at",
		"DROP INDEX IF EXISTS ix_gcp_status_updated",
		"DROP INDEX IF EXISTS ix_game_tags_tagid",
		"DROP INDEX IF EXISTS ix_games_series_id",
		"DROP INDEX IF EXISTS ix_achievement_states_sid_achieved_unlock",
		"DROP INDEX IF EXISTS ix_health_observations_node_observed",
		"DROP INDEX IF EXISTS ix_price_events_type_time",
		"PRAGMA user_version = 38",
	} {
		if _, err := db.Exec(ddl); err != nil {
			db.Close()
			t.Fatal(err)
		}
	}
	db.Close()

	rdb, wdb, err := PrepareDatabase(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer wdb.Close()
	defer rdb.Close()

	var version int
	if err := rdb.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != store.CurrentSchemaVersion {
		t.Fatalf("version=%d want=%d err=%v", version, store.CurrentSchemaVersion, err)
	}

	// Seed minimal rows so SQLite query planner evaluates real index paths.
	for _, stmt := range []string{
		`INSERT INTO games(appid,name,type,family_sharing,trading_cards,is_epic,is_hb,hl_flag,pp_flag,is_adult,is_visual_novel,diff_fen,removed_strikes,positive_reviews,review_count,view_count,series_id) VALUES
			(10,'G10','GAME',0,0,0,0,0,0,0,0,0,0,0,0,0,'s1'),
			(20,'G20','GAME',0,0,0,0,0,0,0,0,0,0,0,0,0,'s2')`,
		`INSERT INTO wishlist_items(steamid,appid,active,owned,manual,wishlisted,manual_pool,excluded,board_pool) VALUES ('u1',10,1,0,0,1,0,0,0)`,
		`INSERT INTO crawl_jobs(kind,status) VALUES ('pool','failed')`,
		`INSERT INTO game_current_prices(appid,region_code,discount_percent,price_status,fail_count,last_success_at,updated_at) VALUES (10,'cn',0,'missing',0,'2026-12-01 00:00:00','2026-12-01 00:00:00')`,
		`INSERT INTO game_tags(appid,tagid,weight) VALUES (10,492,100)`,
		`INSERT INTO achievement_states(steamid,appid,image_name,achieved,unlock_time,synced_at) VALUES ('u1',10,'a1',1,1700000000,'2026-12-01 00:00:00')`,
		`INSERT INTO health_observations(id,node_id,level,ok,observed_at) VALUES (1,'n1','L0',1,'2026-12-01 00:00:00')`,
	} {
		if _, err := wdb.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}

	checks := []struct {
		name      string
		query     string
		wantIndex string
	}{
		{
			name:      "wishlist_monitored_exists",
			query:     `SELECT g.appid FROM games g WHERE EXISTS (SELECT 1 FROM wishlist_items w WHERE w.appid = g.appid AND w.active = 1)`,
			wantIndex: "ix_wishlist_items_appid_active",
		},
		{
			name:      "crawl_jobs_status",
			query:     `SELECT id FROM crawl_jobs WHERE status IN ('failed','interrupted')`,
			wantIndex: "ix_crawl_jobs_status",
		},
		{
			name:      "gcp_last_success_max",
			query:     `SELECT MAX(last_success_at) FROM game_current_prices`,
			wantIndex: "ix_gcp_last_success_at",
		},
		{
			name:      "gcp_missing_order_updated",
			query:     `SELECT appid, region_code FROM game_current_prices WHERE price_status = 'missing' ORDER BY updated_at ASC LIMIT 10`,
			wantIndex: "ix_gcp_status_updated",
		},
		{
			name:      "game_tags_by_tagid",
			query:     `SELECT appid FROM game_tags WHERE tagid = 492`,
			wantIndex: "ix_game_tags_tagid",
		},
		{
			name:      "games_by_series_id",
			query:     `SELECT appid FROM games WHERE series_id = 's1'`,
			wantIndex: "ix_games_series_id",
		},
		{
			name:      "achievement_states_feed",
			query:     `SELECT appid, image_name FROM achievement_states WHERE steamid = 'u1' AND achieved = 1 AND unlock_time > 0 ORDER BY unlock_time DESC LIMIT 10`,
			wantIndex: "ix_achievement_states_sid_achieved_unlock",
		},
		{
			name:      "health_observations_node_latest",
			query:     `SELECT observed_at FROM health_observations WHERE node_id = 'n1' ORDER BY observed_at DESC LIMIT 1`,
			wantIndex: "ix_health_observations_node_observed",
		},
		{
			name:      "price_events_latest_by_type",
			query:     `SELECT p.id FROM price_events p WHERE p.event_type = 'PRICE_DROP' ORDER BY p.occurred_at DESC, p.id DESC LIMIT 20`,
			wantIndex: "ix_price_events_type_time",
		},
	}

	for _, tc := range checks {
		t.Run(tc.name, func(t *testing.T) {
			rows, err := rdb.Query("EXPLAIN QUERY PLAN " + tc.query)
			if err != nil {
				t.Fatal(err)
			}
			defer rows.Close()
			var details []string
			for rows.Next() {
				var id, parent, notused int
				var detail string
				if err := rows.Scan(&id, &parent, &notused, &detail); err != nil {
					t.Fatal(err)
				}
				details = append(details, detail)
			}
			if err := rows.Err(); err != nil {
				t.Fatal(err)
			}
			joined := strings.Join(details, " | ")
			if !strings.Contains(joined, tc.wantIndex) {
				t.Fatalf("expected index %q in query plan, got: %s (step=%s)", tc.wantIndex, joined, strconv.Quote(tc.query))
			}
		})
	}
}

func TestLateV41RepairsNameUpdateTriggerWithWhenGuard(t *testing.T) {
	path := filepath.Join(t.TempDir(), "holdexar.db")
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.InitializeFreshDatabase(context.Background(), db); err != nil {
		db.Close()
		t.Fatal(err)
	}
	for _, stmt := range []string{
		"DROP TRIGGER IF EXISTS games_name_bi_au",
		`CREATE TRIGGER games_name_bi_au AFTER UPDATE OF name,name_en,name_cn ON games BEGIN
			DELETE FROM games_name_fts WHERE appid=old.appid;
			INSERT INTO games_name_fts(appid,name_bi) VALUES(new.appid,name_bigram(new.name,COALESCE(NULLIF(new.name_cn,''),new.name_en))); END`,
		`INSERT INTO games(appid,name,name_en,name_cn,family_sharing,trading_cards,is_epic,is_hb,hl_flag,pp_flag,diff_fen,is_adult,is_visual_novel,removed_strikes,positive_reviews,review_count,view_count)
			VALUES(100,'Hades','Hades','黑帝斯',0,0,0,0,0,0,0,0,0,0,0,0,0)`,
		"PRAGMA user_version = 40",
	} {
		if _, err := db.Exec(stmt); err != nil {
			db.Close()
			t.Fatal(err)
		}
	}
	db.Close()

	rdb, wdb, err := PrepareDatabase(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer wdb.Close()
	defer rdb.Close()

	var version int
	if err := rdb.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != store.CurrentSchemaVersion {
		t.Fatalf("version=%d want=%d err=%v", version, store.CurrentSchemaVersion, err)
	}
	var triggerSQL string
	if err := rdb.QueryRow("SELECT sql FROM sqlite_schema WHERE type='trigger' AND name='games_name_bi_au'").Scan(&triggerSQL); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.ToUpper(triggerSQL), "WHEN ") {
		t.Fatalf("expected WHEN clause in repaired trigger, got: %s", triggerSQL)
	}

	var beforeRowID, afterRowID int64
	if err := rdb.QueryRow("SELECT rowid FROM games_name_fts WHERE appid=100").Scan(&beforeRowID); err != nil {
		t.Fatal(err)
	}
	if _, err := wdb.Exec("UPDATE games SET name=name, name_en=name_en, name_cn=name_cn WHERE appid=100"); err != nil {
		t.Fatal(err)
	}
	if err := rdb.QueryRow("SELECT rowid FROM games_name_fts WHERE appid=100").Scan(&afterRowID); err != nil {
		t.Fatal(err)
	}
	if beforeRowID != afterRowID {
		t.Fatalf("unchanged name update rewrote FTS row: before=%d after=%d", beforeRowID, afterRowID)
	}

	if _, err := wdb.Exec("UPDATE games SET name_cn='哈迪斯' WHERE appid=100"); err != nil {
		t.Fatal(err)
	}
	var hits int
	if err := rdb.QueryRow("SELECT COUNT(*) FROM games_name_fts WHERE games_name_fts MATCH '黑帝'").Scan(&hits); err != nil || hits != 0 {
		t.Fatalf("old name_cn still matched FTS: hits=%d err=%v", hits, err)
	}
	if err := rdb.QueryRow("SELECT COUNT(*) FROM games_name_fts WHERE games_name_fts MATCH '哈迪'").Scan(&hits); err != nil || hits != 1 {
		t.Fatalf("new name_cn missing from FTS: hits=%d err=%v", hits, err)
	}

	if _, err := wdb.Exec("UPDATE games SET name='Hades II', name_en='Hades II', name_cn=NULL WHERE appid=100"); err != nil {
		t.Fatal(err)
	}
	if err := rdb.QueryRow("SELECT COUNT(*) FROM games_name_fts WHERE games_name_fts MATCH '哈迪'").Scan(&hits); err != nil || hits != 0 {
		t.Fatalf("cleared name_cn still matched FTS: hits=%d err=%v", hits, err)
	}
	if err := rdb.QueryRow("SELECT COUNT(*) FROM games_name_fts WHERE games_name_fts MATCH 'Hades'").Scan(&hits); err != nil || hits != 1 {
		t.Fatalf("updated name_en missing from FTS: hits=%d err=%v", hits, err)
	}
}

func TestMigrateV42IndexesNameSearchByAppID(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "v41-name-search.db")
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.InitializeFreshDatabase(ctx, db); err != nil {
		db.Close()
		t.Fatal(err)
	}
	for _, game := range []struct {
		id   int64
		name string
	}{
		{730, "Counter Strike"},
		{620, "Portal 2"},
		{1000000, "Day of Defeat"},
	} {
		if _, err := db.Exec(`INSERT INTO games(appid,name,name_en,family_sharing,trading_cards,is_epic,is_hb,hl_flag,pp_flag,diff_fen,is_adult,is_visual_novel,removed_strikes,positive_reviews,review_count,view_count)
			VALUES(?,?,?,0,0,0,0,0,0,0,0,0,0,0,0,0)`, game.id, game.name, game.name); err != nil {
			db.Close()
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(`DELETE FROM games_name_fts;
		INSERT INTO games_name_fts(appid,name_bi) SELECT appid,name_bigram(name,name_en) FROM games`); err != nil {
		db.Close()
		t.Fatal(err)
	}
	var mismatches int
	if err := db.QueryRow(`SELECT count(*) FROM games_name_fts WHERE rowid!=appid`).Scan(&mismatches); err != nil || mismatches != 3 {
		db.Close()
		t.Fatalf("precondition mismatched rowids=%d err=%v", mismatches, err)
	}
	if _, err := db.Exec("PRAGMA user_version=41"); err != nil {
		db.Close()
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	rdb, wdb, err := PrepareDatabase(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer rdb.Close()
	defer wdb.Close()
	var version int
	if err := rdb.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != store.CurrentSchemaVersion {
		t.Fatalf("schema version=%d err=%v", version, err)
	}
	if err := rdb.QueryRow(`SELECT count(*) FROM games_name_fts WHERE rowid!=appid`).Scan(&mismatches); err != nil || mismatches != 0 {
		t.Fatalf("post-migration mismatched rowids=%d err=%v", mismatches, err)
	}
	plan, err := rdb.Query(`EXPLAIN QUERY PLAN DELETE FROM games_name_fts WHERE rowid=?`, 620)
	if err != nil {
		t.Fatal(err)
	}
	var detail string
	for plan.Next() {
		var id, parent, unused int
		if err := plan.Scan(&id, &parent, &unused, &detail); err != nil {
			plan.Close()
			t.Fatal(err)
		}
	}
	if err := plan.Err(); err != nil {
		plan.Close()
		t.Fatal(err)
	}
	plan.Close()
	if !strings.Contains(detail, "=") {
		t.Fatalf("delete by rowid is not an indexed lookup: %s", detail)
	}
	var before, after int64
	if err := rdb.QueryRow("SELECT rowid FROM games_name_fts WHERE appid=620").Scan(&before); err != nil {
		t.Fatal(err)
	}
	if _, err := wdb.Exec("UPDATE games SET name=name,name_en=name_en WHERE appid=620"); err != nil {
		t.Fatal(err)
	}
	if err := rdb.QueryRow("SELECT rowid FROM games_name_fts WHERE appid=620").Scan(&after); err != nil || before != after {
		t.Fatalf("unchanged title rewrote FTS row: before=%d after=%d err=%v", before, after, err)
	}
	if _, err := wdb.Exec("UPDATE games SET name='Aperture Three',name_en='Aperture Three' WHERE appid=620"); err != nil {
		t.Fatal(err)
	}
	for term, want := range map[string]int{"Portal": 0, "Three": 1} {
		var got int
		if err := rdb.QueryRow("SELECT count(*) FROM games_name_fts WHERE games_name_fts MATCH ?", term).Scan(&got); err != nil || got != want {
			t.Fatalf("search %q=%d want=%d err=%v", term, got, want, err)
		}
	}
	if _, err := wdb.Exec("DELETE FROM games WHERE appid=620"); err != nil {
		t.Fatal(err)
	}
	var remaining int
	if err := rdb.QueryRow("SELECT count(*) FROM games_name_fts WHERE appid=620").Scan(&remaining); err != nil || remaining != 0 {
		t.Fatalf("deleted game left FTS rows=%d err=%v", remaining, err)
	}
}

func TestLateV42SkipsWithoutNameFTSTable(t *testing.T) {
	_, conn := middleTestConn(t, "CREATE TABLE app_settings(key TEXT PRIMARY KEY, value_json JSON)")
	if err := lateTestStep(t, conn, 42); err != nil {
		t.Fatalf("step 42 should skip when games_name_fts/games are absent: %v", err)
	}
	_, connGamesOnly := middleTestConn(t, "CREATE TABLE games(appid BIGINT PRIMARY KEY, name TEXT, name_en TEXT, name_cn TEXT)")
	if err := lateTestStep(t, connGamesOnly, 42); err != nil {
		t.Fatalf("step 42 should skip when games_name_fts is absent: %v", err)
	}
}

func TestLateV59RepairsImportedRegionDiscounts(t *testing.T) {
	_, conn := middleTestConn(t,
		"CREATE TABLE games(appid INTEGER PRIMARY KEY,is_imported BOOLEAN NOT NULL DEFAULT 0)",
		"CREATE TABLE game_current_prices(appid INTEGER NOT NULL,region_code TEXT NOT NULL,price INTEGER,discount_percent INTEGER DEFAULT 0 NOT NULL,original_price INTEGER,discount_end_ts INTEGER)",
		"INSERT INTO games VALUES(1,1),(2,0)",
		"INSERT INTO game_current_prices VALUES(1,'CN',600,40,1000,1700000000),(1,'UA',240,0,NULL,NULL),(2,'CN',600,40,1000,1700000000),(2,'UA',240,0,NULL,NULL)")
	if err := lateTestStep(t, conn, 59); err != nil {
		t.Fatal(err)
	}
	var discount, original, end int
	if err := conn.QueryRowContext(context.Background(), "SELECT discount_percent,original_price,discount_end_ts FROM game_current_prices WHERE appid=1 AND region_code='UA'").Scan(&discount, &original, &end); err != nil {
		t.Fatal(err)
	}
	if discount != 40 || original != 400 || end != 1700000000 {
		t.Fatalf("imported UA row=%d/%d/%d, want 40/400/1700000000", discount, original, end)
	}
	if err := conn.QueryRowContext(context.Background(), "SELECT discount_percent,COALESCE(original_price,0) FROM game_current_prices WHERE appid=2 AND region_code='UA'").Scan(&discount, &original); err != nil {
		t.Fatal(err)
	}
	if discount != 0 || original != 0 {
		t.Fatalf("live UA row changed: %d/%d", discount, original)
	}
}

func TestLateV60EnablesDiscoveryFormalMode(t *testing.T) {
	_, conn := middleTestConn(t,
		"CREATE TABLE app_settings(key TEXT PRIMARY KEY,value_json JSON)",
		`INSERT INTO app_settings VALUES
		 ('discovery.config','{"enabled":true,"shadowMode":true,"maxAutoPool":1000}'),
		 ('discovery.other','{"shadowMode":true}'),
		 ('discovery.bad','not-json')`)
	if err := lateTestStep(t, conn, 60); err != nil {
		t.Fatal(err)
	}
	var raw string
	if err := conn.QueryRowContext(context.Background(), "SELECT value_json FROM app_settings WHERE key='discovery.config'").Scan(&raw); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(raw, `"shadowMode":false`) || !strings.Contains(raw, `"maxAutoPool":1000`) {
		t.Fatalf("discovery.config=%s", raw)
	}
	if err := conn.QueryRowContext(context.Background(), "SELECT value_json FROM app_settings WHERE key='discovery.other'").Scan(&raw); err != nil || !strings.Contains(raw, `"shadowMode":true`) {
		t.Fatalf("other key changed: %s %v", raw, err)
	}
}
