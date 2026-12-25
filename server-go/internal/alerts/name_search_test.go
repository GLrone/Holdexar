package alerts

import (
	"context"
	"errors"
	"testing"
)

func TestPrivateNameSearchStaysLocal(t *testing.T) {
	s, db := fixture(t)
	s.opts.Proxy = func(context.Context) (string, error) {
		t.Error("local name lookup attempted to go online")
		return "", errors.New("unexpected proxy lookup")
	}
	if _, err := db.Exec(`INSERT INTO game_aliases(appid,aliases) VALUES(620,'["黑猴","778899"]')`); err != nil {
		t.Fatal(err)
	}
	observed(t, db)
	for _, q := range []string{"黑猴", "778899", "csm2", "chuansongmen2", "620", "送门"} {
		result, err := s.Search(context.Background(), q, "cn")
		if err != nil {
			t.Fatal(err)
		}
		got := result["items"].([]map[string]any)
		if len(got) != 1 || got[0]["name"] != "传送门2" || got[0]["isFree"] != false {
			t.Errorf("%q: %v", q, result)
		}
	}
}
