package games

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestGameReviews(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || len(r.URL.Query()) != 1 || r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" {
			t.Error("expected only an anonymous input_json request")
		}
		var input map[string]any
		if err := json.Unmarshal([]byte(r.URL.Query().Get("input_json")), &input); err != nil {
			t.Error(err)
			return
		}
		want := 20.0
		if input["appid"] == 10.0 {
			want = 100
		}
		if input["filter"] != 1.0 || input["num_per_page"] != want || input["purchase_type"] != 1.0 {
			t.Errorf("unexpected ordering or page size: %v", input)
		}
		switch input["appid"] {
		case 620.0:
			if fmt.Sprint(input["languages"]) != "[schinese]" || input["review_type"] != 2.0 || input["playtime_min_hours"] != 2.0 {
				t.Errorf("bad defaults: %v", input)
			}
			fmt.Fprint(w, `{"response":{"query_summary":{"num_reviews":1},"reviews":[{"recommendationid":"9007199254740993","language":"schinese","review":"<b>原文</b>","author":{"steamid":"private","playtime_at_review":121,"playtime_forever":900},"timestamp_created":1797607305,"voted_up":false}],"cursor":"+/=","total_matching":99}}`)
		case 10.0:
			if fmt.Sprint(input["languages"]) != "[all]" || input["review_type"] != 1.0 || input["playtime_min_hours"] != 0.0 || input["cursor"] != "+/=" {
				t.Errorf("bad filters or cursor: %v", input)
			}
			fmt.Fprint(w, `{"response":{"query_summary":{"num_reviews":0},"cursor":"+/=","total_matching":0}}`)
		case 11.0:
			fmt.Fprint(w, `{"response":{}}`)
		case 12.0:
			http.Error(w, "private", http.StatusForbidden)
		case 13.0:
			fmt.Fprint(w, `{"response":{"query_summary":{"num_reviews":1},"reviews":[{"review":"no id"}]}}`)
		default:
			t.Errorf("invalid request escaped validation: %v", input)
		}
	}))
	defer upstream.Close()
	old := gameReviewsURL
	gameReviewsURL = upstream.URL
	defer func() { gameReviewsURL = old }()
	mux := http.NewServeMux()
	Register(mux, nil, nil, Options{})
	get := func(path string, status int) string {
		t.Helper()
		r := httptest.NewRequest("GET", "/api/v1/games/"+path, nil)
		r.Header.Set("Cookie", "local=private")
		r.Header.Set("Authorization", "private")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code != status || strings.Contains(w.Body.String(), "private") {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body)
		}
		return w.Body.String()
	}

	var page struct {
		AppID      int
		NextCursor string
		Items      []struct {
			ID, Text, TextKey  string
			Minutes, CreatedAt int
		}
	}
	if err := json.Unmarshal([]byte(get("620/reviews", 200)), &page); err != nil || page.AppID != 620 || page.NextCursor != "+/=" || len(page.Items) != 1 {
		t.Fatalf("bad page: %+v %v", page, err)
	}
	if item := page.Items[0]; item.ID != "9007199254740993" || item.Text != "<b>原文</b>" || item.Minutes != 121 || item.CreatedAt != 1797607305 || item.TextKey == "" {
		t.Fatalf("wrong text, ID or playtime: %+v", item)
	}
	empty := get("10/reviews?language=all&sentiment=positive&min_hours=0&cursor=%2B%2F%3D&batch=100", 200)
	if !strings.Contains(empty, `"items":[]`) || !strings.Contains(empty, `"nextCursor":""`) {
		t.Fatalf("empty last page: %s", empty)
	}
	for _, path := range []string{"0/reviews", "4294967296/reviews", "13/reviews?min_hours=-1", "13/reviews?language=bogus", "13/reviews?sentiment=bad", "13/reviews?cursor=" + strings.Repeat("x", 1025)} {
		get(path, 422)
	}
	get("11/reviews", 502)
	get("12/reviews", 502)
	get("13/reviews", 502)
	get("620/reviews?batch=999", 422)
}

func TestReviewTopicsAndNoise(t *testing.T) {
	var first string
	for _, tt := range []struct {
		text, topics string
		noise        bool
	}{
		{"闪退! CRASHES 手柄", "[stability controls]", false},
		{"闪退，crashes  手柄。", "[stability controls]", false},
		{"掉幀與斷線", "[performance network]", false},
		{"Bad translation and broken save file. Overpriced.", "[bugs language value]", false},
		{"闪退", "[stability]", false},
		{"flags waved here", "[]", false},
		{"🎮🎮🎮...", "[]", true},
		{strings.Repeat("哈哈", 30), "[]", true},
		{"垃圾", "[]", true},
	} {
		item := reviewItem{Text: tt.text}
		item.classify()
		if item.LowInfo != tt.noise || fmt.Sprint(item.Topics) != tt.topics || item.Text != tt.text || item.TextKey == "" {
			t.Fatal(item)
		}
		if first == "" {
			first = item.TextKey
		}
		if (first == item.TextKey) != (tt.topics == "[stability controls]") {
			t.Fatal(item.Text)
		}
	}
}
