package migration

import (
	"context"
	"testing"
)

func TestObservedSubIDsMigrationPreservesOldPrices(t *testing.T) {
	_, conn := middleTestConn(t, "CREATE TABLE game_current_prices(appid INTEGER, price INTEGER)", "INSERT INTO game_current_prices VALUES(620,999)")
	for range 2 {
		if err := lateTestStep(t, conn, 51); err != nil {
			t.Fatal(err)
		}
	}
	var price int
	if err := conn.QueryRowContext(context.Background(), "SELECT price FROM game_current_prices WHERE appid=620 AND observed_sub_ids IS NULL").Scan(&price); err != nil || price != 999 {
		t.Fatal(price, err)
	}
}
