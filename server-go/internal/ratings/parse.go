package ratings

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// metacriticOutcome：Steam appdetails 的 Metacritic 媒体均分结果。
// Answered=true 表示拿到了格式正确的响应；Set=true 表示本次响应可决定媒体分（nil 即无分，需要清空）；Set=false 时保留库内旧值。
type metacriticOutcome struct {
	Answered bool
	Set      bool
	Score    *int
	URL      string
}

type scoreItem struct {
	Score   int
	Verdict string
	URL     string
}

// augmentedOutcome：对 Augmented Steam 接口 reviews 节的提取结果，nil 表示该来源无分（需要清空）。
type augmentedOutcome struct {
	Answered   bool
	OpenCritic *scoreItem
	MetaUser   *scoreItem
}

func validScore(v *int) bool {
	return v != nil && *v >= 0 && *v <= 100
}

// parseAppDetails 解析 appdetails?filters=metacritic 的响应；key 为 appid 字符串。
func parseAppDetails(body []byte, appid int64) (metacriticOutcome, error) {
	var env map[string]json.RawMessage
	if err := json.Unmarshal(body, &env); err != nil {
		return metacriticOutcome{}, fmt.Errorf("响应解析失败: %w", err)
	}
	raw, ok := env[strconv.FormatInt(appid, 10)]
	if !ok {
		return metacriticOutcome{}, errors.New("响应缺少 AppID 条目")
	}
	var entry struct {
		Success bool            `json:"success"`
		Data    json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(raw, &entry); err != nil {
		return metacriticOutcome{}, fmt.Errorf("AppID 条目解析失败: %w", err)
	}
	if !entry.Success {
		// success:false 既可能是下架也可能是上游限速，不能据此清空既有分数。
		return metacriticOutcome{Answered: true}, nil
	}
	out := metacriticOutcome{Answered: true, Set: true}
	data := bytes.TrimSpace(entry.Data)
	if len(data) == 0 || data[0] != '{' {
		// filters=metacritic 无评分时 Steam 返回 "data":[]。
		return out, nil
	}
	var payload struct {
		Metacritic *struct {
			Score *int   `json:"score"`
			URL   string `json:"url"`
		} `json:"metacritic"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		return metacriticOutcome{}, fmt.Errorf("data 解析失败: %w", err)
	}
	if payload.Metacritic != nil && validScore(payload.Metacritic.Score) {
		score := *payload.Metacritic.Score
		out.Score = &score
		out.URL = strings.TrimSpace(payload.Metacritic.URL)
	}
	return out, nil
}

func parseAugmented(body []byte) (augmentedOutcome, error) {
	var env map[string]json.RawMessage
	if err := json.Unmarshal(body, &env); err != nil {
		return augmentedOutcome{}, fmt.Errorf("响应解析失败: %w", err)
	}
	raw, ok := env["reviews"]
	if !ok {
		return augmentedOutcome{}, errors.New("响应缺少 reviews 节")
	}
	if isJSONNull(raw) {
		return augmentedOutcome{Answered: true}, nil
	}
	var reviews struct {
		MetaUser   json.RawMessage `json:"metauser"`
		OpenCritic json.RawMessage `json:"opencritic"`
	}
	if err := json.Unmarshal(raw, &reviews); err != nil {
		return augmentedOutcome{}, fmt.Errorf("reviews 解析失败: %w", err)
	}
	out := augmentedOutcome{Answered: true}
	var err error
	if out.OpenCritic, err = parseScoreItem(reviews.OpenCritic); err != nil {
		return augmentedOutcome{}, err
	}
	if out.MetaUser, err = parseScoreItem(reviews.MetaUser); err != nil {
		return augmentedOutcome{}, err
	}
	return out, nil
}

func isJSONNull(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null"))
}

func parseScoreItem(raw json.RawMessage) (*scoreItem, error) {
	if isJSONNull(raw) {
		return nil, nil
	}
	var item struct {
		Score   *int   `json:"score"`
		Verdict string `json:"verdict"`
		URL     string `json:"url"`
	}
	if err := json.Unmarshal(raw, &item); err != nil {
		return nil, fmt.Errorf("评分条目解析失败: %w", err)
	}
	if !validScore(item.Score) {
		return nil, nil
	}
	return &scoreItem{Score: *item.Score, Verdict: strings.TrimSpace(item.Verdict), URL: strings.TrimSpace(item.URL)}, nil
}
