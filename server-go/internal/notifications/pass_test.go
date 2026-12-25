package notifications

import (
	"path/filepath"
	"testing"
	"time"

	"holdexar/server-go/internal/store"
)

func passInboxFixture(t *testing.T) (*handler, func(string)) {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "inbox.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err = store.InitializeFreshDatabase(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	exec := func(sql string) {
		t.Helper()
		if _, err := db.Exec(sql); err != nil {
			t.Fatal(err)
		}
	}
	seedSetting(t, db, prefsKey, `{"enabled":true}`)
	return &handler{db: db}, exec
}

func TestLeavingGameOnlyForActiveFollowAndEnabledType(t *testing.T) {
	h, exec := passInboxFixture(t)
	exec(`INSERT INTO games(appid,name,name_en,name_cn,family_sharing,trading_cards,is_epic,is_hb,hl_flag,pp_flag,diff_fen,is_adult,is_visual_novel,removed_strikes,positive_reviews,review_count,view_count)
 VALUES(42,'Example','Example','示例',0,0,0,0,0,0,0,0,0,0,0,0,0);
 INSERT INTO game_pass_departures(appid,region,platform,leaves_on,source_url,observed_at)
 VALUES(42,'US','PC','2099-01-01','https://news.xbox.com/en-us/example/',datetime());`)
	check := func(n int) {
		t.Helper()
		rows, err := h.passInbox(t.Context(), 5)
		if err != nil || len(rows) != n {
			t.Fatalf("want %d got %v, %v", n, rows, err)
		}
		if n > 0 && (rows[0].Title != "示例" || rows[0].NameEn != "Example" || rows[0].AppID == nil || *rows[0].AppID != 42 ||
			rows[0].HeaderImage != "https://shared.akamai.steamstatic.com/store_item_assets/steam/apps/42/header.jpg") {
			t.Fatal(rows[0])
		}
	}
	check(0)
	exec(`INSERT INTO monitor_sources(target_type,target_id,source,priority,active) VALUES('game',42,'favorite',1,1)`)
	check(1)
	exec(`INSERT INTO monitor_exclusions(target_type,target_id,active) VALUES('game',42,1)`)
	check(0)
	exec(`UPDATE monitor_exclusions SET active=0;
 UPDATE app_settings SET value_json='{"enabled":true,"types":{"GAMEPASS_LEAVING":{"enabled":false}}}' WHERE key='notifications.prefs'`)
	check(0)
	exec(`UPDATE app_settings SET value_json='{"enabled":true}' WHERE key='notifications.prefs'`)
	check(1)
	exec("UPDATE game_pass_departures SET leaves_on='2000-01-01'")
	check(0)
}

func TestGamePassArrivalFollowsWishlistPrefsAndReadTime(t *testing.T) {
	h, exec := passInboxFixture(t)
	h.options.Now = func() time.Time { return time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC) }
	exec(`INSERT INTO game_pass_arrivals(product_id,appid,region,platform,source_title,source_title_cn,cover_url,kind,starts_at,observed_at)
 VALUES('A',42,'US','PC','Example','示例','https://example.com/cover.jpg','upcoming','2030-01-01T17:30:00Z','2030-01-01 07:00:00.000001'),
 ('B',43,'US','PC','Next','','','recent','','2030-01-01 07:00:00.000000'),
 ('C',44,'US','PC','Old','','','upcoming','2029-12-31T23:59:59Z','2030-01-01 06:00:00.000000');
 INSERT INTO wishlist_items(steamid,appid,active,owned,manual,wishlisted,manual_pool,excluded,board_pool)
 VALUES('alice',42,1,0,0,1,0,0,0),('bob',42,1,0,0,1,0,0,0),('alice',44,1,0,0,1,0,0,0);
 INSERT INTO monitor_sources(target_type,target_id,source,priority,active) VALUES('game',43,'favorite',1,1);
 UPDATE app_settings SET value_json='{"enabled":true,"types":{"GAMEPASS_LEAVING":{"enabled":false}}}' WHERE key='notifications.prefs'`)
	check := func(read string, n int) []inboxItem {
		t.Helper()
		items, more, err := h.inboxCategory(t.Context(), "watch_update", read, 5)
		if err != nil || more || len(items) != n {
			t.Fatalf("expected %d, got %+v, more=%t, err=%v", n, items, more, err)
		}
		return items
	}
	items := check("", 2)
	a, b := items[0], items[1]
	if !a.Unread || a.EventType != "GAMEPASS_UPCOMING" || a.Title != "示例" || a.NameEn != "Example" || a.HeaderImage != "https://example.com/cover.jpg" ||
		a.AppID == nil || *a.AppID != 42 || a.Detail != "美国 PC Game Pass · 即将入库 · 北京时间 2030-01-02 01:30" ||
		b.EventType != "GAMEPASS_RECENT" || b.NameEn != "" || b.Detail != "美国 PC Game Pass · 新入库 · 暂无入库时间" {
		t.Fatalf("%+v", items)
	}
	check(a.OccurredAt, 0)
	exec(`UPDATE wishlist_items SET excluded=1`)
	check("", 1)
	exec(`UPDATE wishlist_items SET excluded=0;
 UPDATE monitor_sources SET active=0;
 UPDATE app_settings SET value_json='{"enabled":true,"types":{"GAMEPASS_UPCOMING":{"enabled":false}}}' WHERE key='notifications.prefs'`)
	check("", 0)
	h.options.Now = func() time.Time { return time.Date(2030, 1, 2, 0, 0, 0, 0, time.UTC) }
	exec(`UPDATE game_pass_arrivals SET kind='recent',observed_at='2030-01-02 02:00:00.000000' WHERE appid=42`)
	newItem := check(a.OccurredAt, 1)[0]
	if newItem.EventType != "GAMEPASS_RECENT" || newItem.ID == a.ID || newItem.Detail != "美国 PC Game Pass · 新入库 · 北京时间 2030-01-02 01:30" {
		t.Fatalf("%+v", newItem)
	}
	exec(`INSERT INTO monitor_exclusions(target_type,target_id,active) VALUES('game',42,1)`)
	check("", 0)
}
