package metadata

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"holdexar/server-go/internal/derived"
	"holdexar/server-go/internal/storebrowse"
)

var passMarks = strings.NewReplacer("™", "", "®", "", "©", "", "’", "'")
var passPC = regexp.MustCompile(`(?i)\s+(?:\(PC\)|- PC|for PC)$`)
var passWord = regexp.MustCompile(`[a-z0-9]+`)

func passTitle(name string) string {
	name = strings.Join(strings.Fields(passMarks.Replace(name)), " ")
	return strings.TrimSuffix(strings.ToLower(passPC.ReplaceAllString(name, "")), " - standard edition")
}

func (g *GamePass) matchArrivals(ctx context.Context, items []arrivingGame) error {
	if len(items) == 0 {
		return nil
	}
	rows, err := g.DB.QueryContext(ctx, `SELECT product_id,coalesce(appid,0),source_title_cn FROM game_pass_arrivals WHERE region='US' AND platform='PC'`)
	if err != nil {
		return err
	}
	defer rows.Close()
	previous := map[string]arrivingGame{}
	for rows.Next() {
		var old arrivingGame
		if err = rows.Scan(&old.ProductID, &old.AppID, &old.NameCN); err != nil {
			return err
		}
		previous[old.ProductID] = old
	}
	if err = rows.Err(); err != nil {
		return err
	}

	pending := map[string]int{}
	used := map[int64]bool{}
	var terms []string
	candidates := make([]int64, len(items))
	localNames := map[int64]string{}
	for i := range items {
		item := &items[i]
		old := previous[item.ProductID]
		if item.NameCN == "" {
			item.NameCN = old.NameCN
		}
		if old.AppID > 0 {
			item.AppID = old.AppID
		}
		if item.AppID > 0 {
			used[item.AppID] = true
			continue
		}
		key := passTitle(item.Name)
		if key == "" {
			continue
		}
		if _, duplicate := pending[key]; duplicate {
			pending[key] = -1
			continue
		}
		pending[key] = i
		var longest string
		for _, word := range passWord.FindAllString(key, -1) {
			if len(word) > len(longest) {
				longest = word
			}
		}
		if longest != "" {
			terms = append(terms, `"`+longest+`"`)
		}
	}
	if len(terms) > 0 {
		// 全文索引只筛候选，别名、拼音和缩写不能作为绑定依据。
		games, err := g.DB.QueryContext(ctx, `SELECT appid,coalesce(name,''),coalesce(name_en,''),coalesce(name_cn,'') FROM games
WHERE upper(coalesce(type,'')) IN ('','GAME','COMING_SOON') AND appid IN (SELECT rowid FROM games_name_fts WHERE games_name_fts MATCH ?)`, strings.Join(terms, " OR "))
		if err != nil {
			return err
		}
		defer games.Close()
		for games.Next() {
			var id int64
			var name, en, cn string
			if err = games.Scan(&id, &name, &en, &cn); err != nil {
				return err
			}
			if cn == "" && derived.HasChineseName(name, "") {
				cn = name
			}
			for _, title := range []string{name, en} {
				if i, ok := pending[passTitle(title)]; ok && i >= 0 {
					if candidates[i] != 0 && candidates[i] != id {
						candidates[i] = -1
					} else {
						candidates[i] = id
						localNames[id] = cn
					}
				}
			}
		}
		if err = games.Err(); err != nil {
			return err
		}
	}
	lookup, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	var group sync.WaitGroup
	search, stop := context.WithTimeout(lookup, 5*time.Second)
	sem := make(chan struct{}, 4)
searchLoop:
	for title, i := range pending {
		if i < 0 || candidates[i] != 0 || g.Client == nil {
			continue
		}
		select {
		case sem <- struct{}{}:
		case <-search.Done():
			break searchLoop
		}
		group.Go(func() {
			defer func() { <-sem }()
			candidates[i] = g.passSearch(search, title)
		})
	}
	group.Wait()
	stop()
	var ids []int64
	byID := map[int64]int{}
	for i, id := range candidates {
		if id <= 0 || used[id] {
			continue
		}
		if _, exists := byID[id]; exists {
			byID[id] = -1
			continue
		}
		byID[id] = i
	}
	for id, i := range byID {
		if i < 0 {
			continue
		}
		if cn, local := localNames[id]; local {
			items[i].AppID = id
			if cn != "" {
				items[i].NameCN = cn
			}
			continue
		}
		ids = append(ids, id)
	}
	for _, batch := range storebrowse.PlanBatches(ids, "US", "schinese", false, 0) {
		group.Go(func() {
			for id, name := range g.passSteamGames(lookup, batch) {
				item := &items[byID[id]]
				if derived.HasChineseName(name, "") {
					if item.NameCN == "" {
						item.NameCN = name
					}
				} else if passTitle(name) != passTitle(item.Name) {
					continue
				}
				item.AppID = id
			}
		})
	}
	group.Wait()
	return ctx.Err()
}

func (g *GamePass) passSteamGames(ctx context.Context, batch []int64) map[int64]string {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, storebrowse.BuildURL(batch, "US", "schinese", false), nil)
	if err != nil || req.URL.Scheme != "https" || req.URL.Host != "api.steampowered.com" {
		return nil
	}
	raw, err := g.read(req)
	if err != nil {
		return nil
	}
	details, err := storebrowse.ParseResponse(raw, batch)
	if err != nil {
		return nil
	}
	games := map[int64]string{}
	for _, id := range batch {
		data := details.Items[id]
		if !storebrowse.IsVisible(data) || data["appid"] != float64(id) || data["type"] != float64(0) {
			continue
		}
		if name, ok := data["name"].(string); ok && name != "" {
			games[id] = name
		}
	}
	return games
}

func (g *GamePass) passSearch(ctx context.Context, title string) int64 {
	query := url.Values{"cc": {"US"}, "l": {"english"}, "term": {title}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://store.steampowered.com/api/storesearch/?"+query.Encode(), nil)
	if err != nil {
		return 0
	}
	raw, err := g.read(req)
	var result struct {
		Items []struct {
			Type, Name string
			ID         json.Number
		}
	}
	if err != nil || json.Unmarshal(raw, &result) != nil {
		return 0
	}
	var found int64
	for _, item := range result.Items {
		id, err := item.ID.Int64()
		if err != nil || id <= 0 || item.Type != "app" || passTitle(item.Name) != title {
			continue
		}
		if found != 0 && found != id {
			return 0
		}
		found = id
	}
	return found
}
