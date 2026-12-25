package games

import "testing"

func TestDetailIncludesRatings(t *testing.T) {
	srv, db := newTestHandler(t)
	if _, err := db.Exec(`UPDATE games SET metacritic_score=75,metacritic_url='https://www.metacritic.com/game/pc/the-escapists-2',
 metacritic_user_score=72,metacritic_user_verdict='Mixed or average',metacritic_user_url='https://metacritic.com/game/the-escapists-2/user-reviews/?platform=pc',
 opencritic_score=75,opencritic_verdict='Strong',opencritic_url='https://opencritic.com/game/4619/the-escapists-2' WHERE appid=900003`); err != nil {
		t.Fatal(err)
	}
	status, d := getJSON(t, srv, "/api/v1/games/900003")
	if status != 200 {
		t.Fatalf("状态码 %d: %v", status, d)
	}
	if d["metacriticScore"].(float64) != 75 || d["metacriticUrl"].(string) != "https://www.metacritic.com/game/pc/the-escapists-2" {
		t.Fatalf("metacritic 媒体分异常: %v", d)
	}
	if d["metacriticUserScore"].(float64) != 72 || d["metacriticUserVerdict"].(string) != "Mixed or average" || d["metacriticUserUrl"].(string) == "" {
		t.Fatalf("metacritic 用户分异常: %v", d)
	}
	if d["opencriticScore"].(float64) != 75 || d["opencriticVerdict"].(string) != "Strong" || d["opencriticUrl"].(string) != "https://opencritic.com/game/4619/the-escapists-2" {
		t.Fatalf("opencritic 异常: %v", d)
	}

	status, d = getJSON(t, srv, "/api/v1/games/900001")
	if status != 200 {
		t.Fatalf("状态码 %d: %v", status, d)
	}
	for _, key := range []string{"metacriticScore", "metacriticUrl", "metacriticUserScore", "metacriticUserVerdict", "metacriticUserUrl", "opencriticScore", "opencriticVerdict", "opencriticUrl"} {
		if v, ok := d[key]; !ok || v != nil {
			t.Fatalf("%s 应为 null: %v", key, d[key])
		}
	}
}
