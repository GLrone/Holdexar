package wishlist

import (
	"context"
	"testing"
)

func TestOwnedLibraryMissingCNPrice(t *testing.T) {
	pool, db := poolFixture(t)
	ctx := context.Background()
	s := NewService(ctx, pool, ServiceOptions{})
	t.Cleanup(func() { s.Close(ctx) })
	_, err := db.Exec(`
INSERT INTO tracked_accounts(steamid,created_at) VALUES('a','2026-01-01'),('b','2026-01-01');
INSERT INTO wishlist_items(steamid,appid,active,owned,manual,wishlisted,manual_pool,excluded,board_pool)
 SELECT 'a',value,1,1,0,0,0,0,0 FROM json_each('[1,2,3,4,5,6,7,8,9,10,11,12,13]')
 UNION ALL SELECT 'b',value,value<>14,value<>15,0,0,0,0,0 FROM json_each('[1,14,15]');
INSERT INTO games(appid,name,type,free_kind,removed_at,family_sharing,trading_cards,is_epic,is_hb,hl_flag,pp_flag,diff_fen,is_adult,is_visual_novel,removed_strikes,positive_reviews,review_count,view_count)
 SELECT appid,'Game',CASE appid WHEN 3 THEN 'DLC' WHEN 4 THEN 'DEMO' WHEN 5 THEN 'COMING_SOON' ELSE 'GAME' END,
 CASE WHEN appid=6 THEN 'f2p' END, CASE WHEN appid=7 THEN '2026-01-01' END,0,0,0,0,0,0,0,0,0,0,0,0,0
 FROM wishlist_items WHERE steamid='a' AND appid>1;
INSERT INTO catalog_removals(appid) VALUES(8);
INSERT INTO game_current_prices(appid,region_code,price_status,discount_percent,fail_count,cny_fen,steam_answer) VALUES
 (2,'US','ok',0,0,20,'priced'),(3,'CN','missing',0,1,NULL,NULL),
 (9,'CN','locked',0,0,NULL,'locked'),(10,'CN','blocked',0,5,NULL,NULL),
 (11,'CN','missing',0,1,NULL,'no_options'),(12,'CN','ok',0,0,0,'priced'),(13,'CN','ok',0,0,500,'priced');`)
	if err != nil {
		t.Fatal(err)
	}
	payload, err := s.OwnedLibrary(ctx)
	if err != nil {
		t.Fatal(err)
	}
	games := payload["games"].([]map[string]any)
	if len(games) != 13 {
		t.Fatalf("owned games: %d", len(games))
	}
	for _, game := range games {
		id := game["appid"].(int64)
		if game["needsCnPrice"] != (id <= 3) {
			t.Errorf("appid %d: needsCnPrice=%v", id, game["needsCnPrice"])
		}
	}
}
