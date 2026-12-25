package discovery

import (
	"context"
	"testing"
)

func TestNameSearchPreservesCandidateStage(t *testing.T) {
	db, gate, mon, _ := openTestEnv(t)
	s := New(db, gate, Options{Monitor: mon})
	ctx := context.Background()
	if _, err := db.Exec(`INSERT INTO games(appid,name,family_sharing,trading_cards,is_epic,is_hb,hl_flag,pp_flag,diff_fen,is_adult,is_visual_novel,removed_strikes,positive_reviews,review_count,view_count)
		VALUES(3200,'空洞骑士',0,0,0,0,0,0,0,0,0,0,0,0,0)`); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordHits(ctx, "board:topsellers", []int64{3200}); err != nil {
		t.Fatal(err)
	}
	items, count, err := s.ListCandidates(ctx, "", "kdqs", 10, 0)
	if err != nil || count != 1 || len(items) != 1 || items[0].AppID != 3200 {
		t.Fatalf("items=%v count=%d err=%v", items, count, err)
	}
	if _, count, err := s.ListCandidates(ctx, "other", "kdqs", 10, 0); err != nil || count != 0 {
		t.Fatalf("filter count=%d err=%v", count, err)
	}
}
