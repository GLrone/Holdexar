package games

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"unicode"

	"holdexar/server-go/internal/httpx"
	"holdexar/server-go/internal/steamhttp"
)

var gameReviewsURL = "https://api.steampowered.com/IUserReviewsService/GetAppReviews/v1/"

type reviewSource struct {
	proxy   func(context.Context) (string, error)
	mu      sync.Mutex
	clients map[string]*steamhttp.Client
}

func (s *reviewSource) clientFor(ctx context.Context) *steamhttp.Client {
	var proxy string
	if s.proxy != nil {
		proxy, _ = s.proxy(ctx)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.clients == nil {
		s.clients = map[string]*steamhttp.Client{}
	}
	if c := s.clients[proxy]; c != nil {
		return c
	}
	if len(s.clients) >= 8 {
		clear(s.clients)
	}
	c := steamhttp.New(steamhttp.Config{ProxyURL: proxy, BodyLimit: 2 << 20, DisableRedirects: true})
	s.clients[proxy] = c
	return c
}

type reviewItem struct {
	ID        string   `json:"id"`
	Text      string   `json:"text"`
	Language  string   `json:"language"`
	Positive  bool     `json:"positive"`
	Minutes   uint32   `json:"minutes"`
	CreatedAt uint32   `json:"createdAt"`
	TextKey   string   `json:"textKey"`
	LowInfo   bool     `json:"lowInfo"`
	Topics    []string `json:"topics,omitempty"`
}

var reviewTopics = []struct {
	key     string
	pattern *regexp.Regexp
}{
	{"stability", regexp.MustCompile(`闪退|閃退|崩溃|崩潰|死机|當機|黑屏|打不开|打不開|无法启动|無法啟動|玩不了|\b(crash(es|ed|ing)?|freez(es|ing)|black screen|won't launch)\b`)},
	{"performance", regexp.MustCompile(`卡顿|卡頓|掉帧|掉幀|帧率|幀率|优化|優化|卡死|\b(fps|optimization|optimisation|performance|stutter(s|ing)?|frame drops?)\b`)},
	{"network", regexp.MustCompile(`联机|聯機|服务器|伺服器|掉线|斷線|断线|延迟|延遲|连不上|連不上|\b(servers?|lag(gy|ging)?|latency|disconnect(ed|s|ing)?|multiplayer)\b`)},
	{"bugs", regexp.MustCompile(`存档|存檔|坏档|壞檔|丢档|丟檔|卡关|卡關|漏洞|\b(bugs?|buggy|glitch(es|y)?|save files?|softlock(ed)?)\b`)},
	{"controls", regexp.MustCompile(`手柄|手把|键鼠|鍵鼠|按键|按鍵|操控|\b(controls?|controllers?|gamepads?|keyboard|mouse)\b`)},
	{"language", regexp.MustCompile(`中文|汉化|漢化|翻译|翻譯|字幕|\b(translation|subtitles?|locali[sz]ation|language)\b`)},
	{"value", regexp.MustCompile(`太贵|太貴|价格|價格|定价|定價|内购|內購|氪金|課金|微交易|\b(dlc|overpriced|price|microtransactions?|pay to win|p2w)\b`)},
}

func (r *reviewItem) classify() {
	lower := strings.ToLower(r.Text)
	for _, topic := range reviewTopics {
		if topic.pattern.MatchString(lower) {
			r.Topics = append(r.Topics, topic.key)
		}
	}
	var normalized strings.Builder
	seen := map[rune]bool{}
	length := 0
	for _, ch := range lower {
		if unicode.IsLetter(ch) || unicode.IsNumber(ch) {
			normalized.WriteRune(ch)
			seen[ch] = true
			length++
		}
	}
	key := normalized.String()
	if key == "" {
		key = strings.TrimSpace(lower)
	}
	sum := sha256.Sum256([]byte(key))
	r.TextKey = hex.EncodeToString(sum[:])
	// 简短的具体问题仍有参考价值。
	r.LowInfo = len(r.Topics) == 0 && (length < 6 || len(seen) < 4 || (length >= 20 && len(seen) <= 5))
}

func (h *handler) handleReviews(w http.ResponseWriter, r *http.Request) {
	appid, err := strconv.ParseUint(r.PathValue("appid"), 10, 32)
	if err != nil || appid == 0 {
		writeBadAppID(w)
		return
	}
	q := r.URL.Query()
	language := q.Get("language")
	switch language {
	case "":
		language = "schinese"
	case "schinese", "tchinese", "english", "all":
	default:
		httpx.WriteValidationError(w, "Invalid language")
		return
	}
	sentiment, ok := map[string]int{"": 2, "negative": 2, "positive": 1, "all": 0}[q.Get("sentiment")]
	hours := uint64(2)
	if raw := q.Get("min_hours"); raw != "" {
		hours, err = strconv.ParseUint(raw, 10, 16)
	}
	cursor := q.Get("cursor")
	batch := q.Get("batch")
	if !ok || err != nil || len(cursor) > 1024 || (batch != "" && batch != "100") {
		httpx.WriteValidationError(w, "Invalid review filters")
		return
	}
	if cursor == "" {
		cursor = "*"
	}
	limit := 20
	if batch == "100" {
		limit = 100
	}
	input, _ := json.Marshal(map[string]any{
		"appid": appid, "languages": []string{language}, "review_type": sentiment, "playtime_min_hours": hours,
		"filter": 1, "purchase_type": 1, "num_per_page": limit, "cursor": cursor,
	})
	ctx := r.Context()
	_, body, err := h.reviews.clientFor(ctx).GetJSON(ctx, gameReviewsURL+"?input_json="+url.QueryEscape(string(input)), "")
	var result struct {
		Response struct {
			Summary *struct {
				Count int `json:"num_reviews"`
			} `json:"query_summary"`
			Reviews []struct {
				ID        string `json:"recommendationid"`
				Text      string `json:"review"`
				Language  string `json:"language"`
				Positive  bool   `json:"voted_up"`
				CreatedAt uint32 `json:"timestamp_created"`
				Author    struct {
					Minutes uint32 `json:"playtime_at_review"`
				} `json:"author"`
			} `json:"reviews"`
			Cursor string `json:"cursor"`
		} `json:"response"`
	}
	if err != nil || json.Unmarshal(body, &result) != nil || result.Response.Summary == nil || result.Response.Summary.Count != len(result.Response.Reviews) || len(result.Response.Cursor) > 1024 {
		writeJSON(w, http.StatusBadGateway, map[string]string{"detail": "FETCH_FAILED"})
		return
	}
	rows := result.Response.Reviews
	items := make([]reviewItem, len(rows))
	for i, row := range rows {
		if row.ID == "" {
			writeJSON(w, http.StatusBadGateway, map[string]string{"detail": "FETCH_FAILED"})
			return
		}
		items[i] = reviewItem{ID: row.ID, Text: row.Text, Language: row.Language, Positive: row.Positive, CreatedAt: row.CreatedAt, Minutes: row.Author.Minutes}
		items[i].classify()
	}
	next := result.Response.Cursor
	if len(items) == 0 || next == cursor || next == "*" {
		next = ""
	}
	writeJSON(w, http.StatusOK, map[string]any{"appid": appid, "items": items, "nextCursor": next})
}
