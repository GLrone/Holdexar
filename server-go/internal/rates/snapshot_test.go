package rates

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"holdexar/server-go/internal/store"
)

func TestRecomputeCNYPricesUsesTransactionAndRoundEven(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "rates.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, sql := range []string{
		`CREATE TABLE fx_rates(currency_code TEXT,rate_to_cny REAL)`,
		`INSERT INTO fx_rates VALUES('USD',0.5)`,
		`CREATE TABLE game_current_prices(id INTEGER,currency TEXT,price INTEGER,cny_fen INTEGER)`,
		`CREATE TABLE bundle_region_prices(id INTEGER,currency TEXT,price INTEGER,cny_fen INTEGER)`,
		`CREATE TABLE game_price_history(cny_fen INTEGER)`,
		`INSERT INTO game_price_history VALUES(12345)`,
		`INSERT INTO game_current_prices VALUES(1,'usd',1,9),(2,'USD',3,9),(3,'USD',0,9),(4,'UNKNOWN',3,9),(5,'USD',-2,9),(6,'USD',NULL,9)`,
		`INSERT INTO bundle_region_prices VALUES(1,'USD',5,9)`,
	} {
		if _, err := db.Exec(sql); err != nil {
			t.Fatal(err)
		}
	}
	conn, err := db.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.ExecContext(context.Background(), "BEGIN IMMEDIATE"); err != nil {
		t.Fatal(err)
	}
	if err := RecomputeCNYPrices(context.Background(), conn); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[int]int{1: 0, 2: 2, 3: 9, 4: 9, 5: 9, 6: 9} {
		var got int
		if err := conn.QueryRowContext(context.Background(), "SELECT cny_fen FROM game_current_prices WHERE id=?", id).Scan(&got); err != nil || got != want {
			t.Fatalf("id%d = %d want %d, %v", id, got, want, err)
		}
	}
	var got int
	if err := conn.QueryRowContext(context.Background(), "SELECT cny_fen FROM bundle_region_prices").Scan(&got); err != nil || got != 2 {
		t.Fatalf("bundle cents=%d, %v", got, err)
	}
	if err := conn.QueryRowContext(context.Background(), "SELECT cny_fen FROM game_price_history").Scan(&got); err != nil || got != 12345 {
		t.Fatalf("history changed=%d, %v", got, err)
	}
	if _, err := conn.ExecContext(context.Background(), "ROLLBACK"); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow("SELECT cny_fen FROM game_current_prices WHERE id=1").Scan(&got); err != nil || got != 9 {
		t.Fatalf("caller rollback ignored=%d, %v", got, err)
	}
}

func TestRecomputeCNYChunkedAcrossMultipleBatches(t *testing.T) {
	ctx := context.Background()
	s, db := serviceFixture(t, ServiceOptions{Fetch: func(context.Context, string, time.Duration) ([]byte, error) {
		return []byte(`{"USD":7.5,"EUR":8,"JPY":0.05,"CNY":1,"TRY":0.2}`), nil
	}})
	total := recomputeAppChunkSize + 5
	if _, err := db.Exec(`WITH RECURSIVE ids(n) AS (VALUES(1) UNION ALL SELECT n+1 FROM ids WHERE n<?)
		INSERT INTO games(appid,name,family_sharing,trading_cards,is_epic,is_hb,hl_flag,pp_flag,diff_fen,is_adult,is_visual_novel,removed_strikes,positive_reviews,review_count,view_count)
		SELECT n,'G'||n,0,0,0,0,0,0,0,0,0,0,0,0,0 FROM ids;
		WITH RECURSIVE ids(n) AS (VALUES(1) UNION ALL SELECT n+1 FROM ids WHERE n<?)
		INSERT INTO game_current_prices(appid,region_code,currency,price,discount_percent,price_status,fail_count,cny_fen)
		SELECT n,'US','USD',100,0,'ok',0,1 FROM ids`, total, total); err != nil {
		t.Fatal(err)
	}
	res, err := s.Refresh(ctx)
	if err != nil {
		t.Fatal(err)
	}
	recomputed := res["recomputed"].(map[string]int64)
	if recomputed["games"] != int64(total) {
		t.Fatalf("recomputed games=%d want %d", recomputed["games"], total)
	}
	var updated int
	if err := db.QueryRow("SELECT COUNT(*) FROM game_current_prices WHERE cny_fen=750").Scan(&updated); err != nil || updated != total {
		t.Fatalf("updated=%d want %d err=%v", updated, total, err)
	}
}
