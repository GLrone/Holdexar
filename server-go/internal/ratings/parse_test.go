package ratings

import "testing"

func TestParseAppDetails(t *testing.T) {
	cases := []struct {
		name     string
		appid    int64
		body     string
		wantErr  bool
		answered bool
		set      bool
		score    *int
		url      string
	}{
		{name: "score_and_url", appid: 641990, body: `{"641990":{"success":true,"data":{"metacritic":{"score":75,"url":"https://www.metacritic.com/game/pc/the-escapists-2?ftag=MCD-06-10aaa1f"}}}}`, answered: true, set: true, score: intPtr(75), url: "https://www.metacritic.com/game/pc/the-escapists-2?ftag=MCD-06-10aaa1f"},
		{name: "score_zero", appid: 440, body: `{"440":{"success":true,"data":{"metacritic":{"score":0,"url":"https://mc/zero"}}}}`, answered: true, set: true, score: intPtr(0), url: "https://mc/zero"},
		{name: "empty_array_data", appid: 730, body: `{"730":{"success":true,"data":[]}}`, answered: true, set: true},
		{name: "no_metacritic_key", appid: 440, body: `{"440":{"success":true,"data":{"type":"game"}}}`, answered: true, set: true},
		{name: "null_metacritic", appid: 440, body: `{"440":{"success":true,"data":{"metacritic":null}}}`, answered: true, set: true},
		{name: "score_out_of_range", appid: 440, body: `{"440":{"success":true,"data":{"metacritic":{"score":101,"url":"https://mc/bad"}}}}`, answered: true, set: true},
		{name: "success_false_keeps_existing", appid: 999, body: `{"999":{"success":false}}`, answered: true, set: false},
		{name: "missing_appid_entry", appid: 641990, body: `{"10":{"success":true,"data":{}}}`, wantErr: true},
		{name: "invalid_json", appid: 641990, body: `not json`, wantErr: true},
		{name: "wrong_shape", appid: 641990, body: `[]`, wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseAppDetails([]byte(tc.body), tc.appid)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error, got %+v", got)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got.Answered != tc.answered || got.Set != tc.set {
				t.Fatalf("answered/set = %v/%v, want %v/%v", got.Answered, got.Set, tc.answered, tc.set)
			}
			if (got.Score == nil) != (tc.score == nil) || (got.Score != nil && *got.Score != *tc.score) || got.URL != tc.url {
				t.Fatalf("score/url = %v/%q, want %v/%q", got.Score, got.URL, tc.score, tc.url)
			}
		})
	}
}

func TestParseAugmented(t *testing.T) {
	cases := []struct {
		name     string
		body     string
		wantErr  bool
		answered bool
		oc       *scoreItem
		metauser *scoreItem
	}{
		{name: "both_scores", body: `{"family_sharing":true,"reviews":{"metauser":{"score":72,"verdict":"Mixed or average","url":"https://metacritic.com/game/the-escapists-2/user-reviews/?platform=pc"},"opencritic":{"score":75,"verdict":"Strong","url":"https://opencritic.com/game/4619/the-escapists-2"}}}`, answered: true,
			oc:       &scoreItem{Score: 75, Verdict: "Strong", URL: "https://opencritic.com/game/4619/the-escapists-2"},
			metauser: &scoreItem{Score: 72, Verdict: "Mixed or average", URL: "https://metacritic.com/game/the-escapists-2/user-reviews/?platform=pc"}},
		{name: "oc_null", body: `{"family_sharing":true,"reviews":{"metauser":{"score":80,"verdict":"Generally favorable","url":"https://metacritic.com/game/counter-strike/user-reviews/?platform=pc"},"opencritic":null}}`, answered: true,
			metauser: &scoreItem{Score: 80, Verdict: "Generally favorable", URL: "https://metacritic.com/game/counter-strike/user-reviews/?platform=pc"}},
		{name: "both_null", body: `{"reviews":{"metauser":null,"opencritic":null}}`, answered: true},
		{name: "reviews_null", body: `{"reviews":null}`, answered: true},
		{name: "score_out_of_range", body: `{"reviews":{"metauser":{"score":120,"verdict":"x"},"opencritic":{"score":-1}}}`, answered: true},
		{name: "missing_reviews", body: `{"family_sharing":true}`, wantErr: true},
		{name: "invalid_json", body: `oops`, wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseAugmented([]byte(tc.body))
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error, got %+v", got)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got.Answered != tc.answered {
				t.Fatalf("answered=%v want %v", got.Answered, tc.answered)
			}
			if !sameItem(got.OpenCritic, tc.oc) || !sameItem(got.MetaUser, tc.metauser) {
				t.Fatalf("got oc=%+v metauser=%+v", got.OpenCritic, got.MetaUser)
			}
		})
	}
}

func sameItem(a, b *scoreItem) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

func intPtr(v int) *int { return &v }
