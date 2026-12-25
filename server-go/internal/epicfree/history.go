package epicfree

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode"

	"holdexar/server-go/internal/occupancy"
	"holdexar/server-go/internal/sched"
	"holdexar/server-go/internal/settings"
	"holdexar/server-go/internal/store"
)

const (
	defaultHistoryURL  = "https://raw.githubusercontent.com/josephmate/EpicFreeGamesList/main/epic_free_games.json"
	defaultBrowseURL   = "https://api.steampowered.com/IStoreBrowseService/GetItems/v1/"
	defaultSuggestURL  = "https://api.steampowered.com/IStoreQueryService/SearchSuggestions/v1/"
	historySchemaVer   = 1
	historyBrowseBatch = 80
)

var (
	steamLinkAppRe = regexp.MustCompile(`/app/(\d+)`)
	historyEdition = regexp.MustCompile(`(?i)\s*(?::|-)?\s*(?:pc edition|\(pc\)|\(windows\)|windows edition|standard edition|game of the year edition|goty edition|goty|anniversary edition|complete edition|deluxe edition|definitive edition|ultimate edition|masterpiece edition|enhanced edition|gold edition|director's cut|remastered)\b`)
	historyFoldRe  = strings.NewReplacer(
		"™", "", "®", "", "©", "", "'", "", "’", "",
		"–", " ", "—", " ", "_", " ", "&", " and ",
		"á", "a", "à", "a", "â", "a", "ä", "a",
		"é", "e", "è", "e", "ê", "e", "ë", "e",
		"í", "i", "ì", "i", "î", "i", "ï", "i",
		"ó", "o", "ò", "o", "ô", "o", "ö", "o",
		"ú", "u", "ù", "u", "û", "u", "ü", "u",
		"ñ", "n", "ç", "c",
	)
)

type historyEntry struct {
	Title      string `json:"gameTitle"`
	FreeDate   string `json:"freeDate"`
	Platform   string `json:"platform"`
	SteamURL   string `json:"steamUrl"`
	SteamDBURL string `json:"steamDBUrl"`
}

type historyCandidate struct {
	Title       string
	Start       *string
	DirectAppID int64
}

type steamBrowseItem struct {
	AppID   int64  `json:"appid"`
	Success int    `json:"success"`
	Visible bool   `json:"visible"`
	Name    string `json:"name"`
	Type    int    `json:"type"`
	IsFree  bool   `json:"is_free"`
}

func (s *Service) historyComplete(ctx context.Context) (bool, error) {
	var raw string
	err := s.db.QueryRowContext(ctx, `SELECT value_json FROM app_settings WHERE key=?`, historyKey).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var ver int
	return json.Unmarshal([]byte(raw), &ver) == nil && ver >= historySchemaVer, nil
}

// StartHistorySync triggers background historical backfill when incomplete.
func (s *Service) StartHistorySync() {
	s.mu.Lock()
	if s.closed || !s.enabled || s.life.Err() != nil {
		s.mu.Unlock()
		return
	}
	s.mu.Unlock()
	if done, err := s.historyComplete(s.life); err != nil || done {
		return
	}
	s.jobs.Add(1)
	go func() {
		defer s.jobs.Done()
		ctx, cancel := context.WithCancel(s.life)
		stop := context.AfterFunc(s.module, cancel)
		defer func() { stop(); cancel() }()
		if _, err := s.SyncHistory(ctx, false); err != nil && ctx.Err() == nil {
			s.opts.Log("Epic 历史免费记录暂未补全，下轮自动重试 │ 原因=%v", err)
		}
	}()
}

// SyncHistory backfills Steam-only Epic giveaway history without seed files.
func (s *Service) SyncHistory(ctx context.Context, force bool) (map[string]any, error) {
	ctx, done, err := s.begin(ctx)
	if err != nil {
		return nil, err
	}
	defer done()
	if !s.historyBusy.CompareAndSwap(false, true) {
		return map[string]any{"source": HistoryJob, "ok": true, "skipped": true, "running": true}, nil
	}
	defer s.historyBusy.Store(false)

	if !force {
		doneBefore, err := s.historyComplete(ctx)
		if err != nil {
			return nil, err
		}
		if doneBefore {
			return map[string]any{"source": HistoryJob, "ok": true, "skipped": true}, nil
		}
	}

	var entries []historyEntry
	if err := s.readJSONRetry(ctx, s.opts.HistoryURL, nil, &entries); err != nil {
		return map[string]any{"source": HistoryJob, "ok": false, "error": err.Error()}, err
	}
	candidates := collectPCHistoryCandidates(entries)
	if len(candidates) == 0 {
		return map[string]any{"source": HistoryJob, "ok": true, "checked": 0, "marked": 0}, nil
	}

	directIDs := make([]int64, 0, len(candidates))
	seenDirect := map[int64]bool{}
	for _, cand := range candidates {
		if cand.DirectAppID > 0 && !seenDirect[cand.DirectAppID] {
			seenDirect[cand.DirectAppID] = true
			directIDs = append(directIDs, cand.DirectAppID)
		}
	}
	steamItems, browseErr := s.fetchBrowseItems(ctx, directIDs)
	if browseErr != nil {
		return map[string]any{"source": HistoryJob, "ok": false, "error": browseErr.Error()}, browseErr
	}

	var tags []gameTag
	var unresolved []historyCandidate
	for _, cand := range candidates {
		if cand.DirectAppID > 0 {
			if item, ok := steamItems[cand.DirectAppID]; ok && validHistorySteamItem(cand.Title, item) {
				tags = append(tags, gameTag{AppID: cand.DirectAppID, Name: item.Name, Title: cand.Title, Start: cand.Start})
				continue
			}
		}
		unresolved = append(unresolved, cand)
	}

	resolvedTags, suggestErr := s.resolveHistoryBySuggest(ctx, unresolved)
	tags = append(tags, resolvedTags...)

	now := s.opts.Now().In(sched.DefaultLoc)
	marked, err := s.mark(ctx, tags, now)
	if err != nil {
		return nil, err
	}
	if s.opts.Hydrate != nil && len(tags) > 0 {
		allIDs := make([]int64, 0, len(tags))
		seenID := make(map[int64]bool, len(tags))
		for _, tag := range tags {
			if tag.AppID > 0 && !seenID[tag.AppID] {
				seenID[tag.AppID] = true
				allIDs = append(allIDs, tag.AppID)
			}
		}
		if err := s.opts.Hydrate(ctx, allIDs); err != nil {
			if errors.Is(err, occupancy.ErrCrawlerBusy) {
				s.opts.Log("Epic 历史资料补全已让位，待价格采集结束后重试")
				return map[string]any{"source": HistoryJob, "ok": true, "deferred": true, "marked": len(marked)}, nil
			}
			return map[string]any{"source": HistoryJob, "ok": false, "marked": len(marked), "error": err.Error()}, err
		}
	}
	if suggestErr != nil {
		return map[string]any{"source": HistoryJob, "ok": false, "marked": len(marked), "error": suggestErr.Error()}, suggestErr
	}
	if err := s.gate.WithWrite(ctx, store.PriorityBackground, func(conn *sql.Conn) error {
		return settings.WriteValue(ctx, conn, historyKey, historySchemaVer)
	}); err != nil {
		return nil, err
	}
	s.opts.Log("Epic 历史免费记录同步完成 │ 候选=%d，Steam 匹配=%d，新增标记=%d", len(candidates), len(tags), len(marked))
	return map[string]any{"source": HistoryJob, "ok": true, "checked": len(candidates), "matched": len(tags), "marked": len(marked)}, nil
}

func collectPCHistoryCandidates(entries []historyEntry) []historyCandidate {
	byTitle := map[string]int{}
	out := make([]historyCandidate, 0, len(entries))
	for _, entry := range entries {
		plat := strings.ToLower(strings.TrimSpace(entry.Platform))
		if plat != "" && plat != "pc" {
			continue
		}
		title := strings.TrimSpace(entry.Title)
		if title == "" {
			continue
		}
		start := normalizeEpicDate(entry.FreeDate)
		appID := extractSteamAppID(entry.SteamURL)
		if appID == 0 {
			appID = extractSteamAppID(entry.SteamDBURL)
		}
		key := strings.ToLower(title)
		if idx, exists := byTitle[key]; exists {
			if out[idx].Start == nil || (start != nil && compareEpicDate(*start, *out[idx].Start) < 0) {
				out[idx].Start = start
			}
			if out[idx].DirectAppID == 0 && appID > 0 {
				out[idx].DirectAppID = appID
			}
			continue
		}
		byTitle[key] = len(out)
		out = append(out, historyCandidate{Title: title, Start: start, DirectAppID: appID})
	}
	return out
}

func extractSteamAppID(raw string) int64 {
	match := steamLinkAppRe.FindStringSubmatch(raw)
	if match == nil {
		return 0
	}
	id, err := strconv.ParseInt(match[1], 10, 64)
	if err != nil || id <= 0 {
		return 0
	}
	return id
}

func (s *Service) fetchBrowseItems(ctx context.Context, ids []int64) (map[int64]steamBrowseItem, error) {
	items := make(map[int64]steamBrowseItem, len(ids))
	for chunk := range slices.Chunk(ids, historyBrowseBatch) {
		idObjs := make([]map[string]int64, len(chunk))
		for i, id := range chunk {
			idObjs[i] = map[string]int64{"appid": id}
		}
		payload, err := json.Marshal(map[string]any{
			"ids":          idObjs,
			"context":      map[string]any{"language": "english", "country_code": "US", "steam_realm": 1},
			"data_request": map[string]any{"include_basic_info": true},
		})
		if err != nil {
			return nil, err
		}
		address := s.opts.BrowseURL + "?" + (url.Values{"input_json": {string(payload)}}).Encode()
		var resp struct {
			Response struct {
				StoreItems []steamBrowseItem `json:"store_items"`
			} `json:"response"`
		}
		if err := s.readJSONRetry(ctx, address, map[string]string{"Accept": "application/json"}, &resp); err != nil {
			return nil, err
		}
		for _, item := range resp.Response.StoreItems {
			if item.AppID > 0 {
				items[item.AppID] = item
			}
		}
	}
	return items, nil
}

func (s *Service) resolveHistoryBySuggest(ctx context.Context, unresolved []historyCandidate) ([]gameTag, error) {
	if len(unresolved) == 0 {
		return nil, nil
	}
	tags := make([]gameTag, 0, len(unresolved))
	var mu sync.Mutex
	var firstErr error
	sem := make(chan struct{}, 4)
	var wg sync.WaitGroup
loop:
	for _, cand := range unresolved {
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			break loop
		}
		wg.Go(func() {
			defer func() { <-sem }()
			item, ok, err := s.searchSteamHistoryItem(ctx, cand.Title)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				if firstErr == nil {
					firstErr = err
				}
				return
			}
			if ok {
				tags = append(tags, gameTag{AppID: item.AppID, Name: item.Name, Title: cand.Title, Start: cand.Start})
			}
		})
	}
	wg.Wait()
	if ctx.Err() != nil {
		return tags, ctx.Err()
	}
	return tags, firstErr
}

func (s *Service) searchSteamHistoryItem(ctx context.Context, title string) (steamBrowseItem, bool, error) {
	cleaned := cleanHistoryTitle(title)
	if cleaned == "" {
		return steamBrowseItem{}, false, nil
	}
	terms := []string{title}
	if !strings.EqualFold(cleaned, strings.TrimSpace(title)) {
		terms = append(terms, cleaned)
	}
	var lastErr error
	for _, term := range terms {
		body, err := json.Marshal(map[string]any{
			"search_term":  term,
			"context":      map[string]any{"language": "english", "country_code": "US"},
			"max_results":  10,
			"data_request": map[string]any{"include_basic_info": true},
		})
		if err != nil {
			continue
		}
		address := s.opts.SuggestURL + "?" + (url.Values{"input_json": {string(body)}}).Encode()
		var resp struct {
			Response struct {
				StoreItems []steamBrowseItem `json:"store_items"`
			} `json:"response"`
		}
		if err := s.readJSONRetry(ctx, address, map[string]string{"Accept": "application/json"}, &resp); err != nil {
			lastErr = err
			continue
		}
		lastErr = nil
		var candidate steamBrowseItem
		matches := 0
		for _, item := range resp.Response.StoreItems {
			if item.AppID <= 0 || !validHistorySteamItem(title, item) {
				continue
			}
			if strings.EqualFold(strings.TrimSpace(item.Name), strings.TrimSpace(title)) {
				return item, true, nil
			}
			if candidate.AppID == 0 {
				candidate = item
				matches = 1
			} else if candidate.AppID != item.AppID {
				matches++
			}
		}
		if matches == 1 {
			return candidate, true, nil
		}
	}
	return steamBrowseItem{}, false, lastErr
}

func validHistorySteamItem(want string, item steamBrowseItem) bool {
	if item.Type != 0 || item.IsFree || strings.TrimSpace(item.Name) == "" {
		return false
	}
	if item.Success != 0 && item.Success != 1 {
		return false
	}
	return historyTitlesMatch(want, item.Name)
}

func historyTitlesMatch(want, got string) bool {
	w := cleanHistoryTitle(want)
	g := cleanHistoryTitle(got)
	if w != "" && w == g {
		return true
	}
	if prefix, _, hasSlash := strings.Cut(got, "/"); hasSlash && !strings.Contains(want, "/") {
		if p := cleanHistoryTitle(prefix); p != "" && p == w {
			return true
		}
	}
	return false
}

func cleanHistoryTitle(raw string) string {
	s := historyFoldRe.Replace(strings.ToLower(raw))
	s = historyEdition.ReplaceAllString(s, "")
	s = strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsNumber(r) || unicode.IsSpace(r) {
			return r
		}
		return ' '
	}, s)
	return strings.Join(strings.Fields(s), " ")
}

func compareEpicDate(a, b string) int {
	pa, okA := parseNormalizedDate(a)
	pb, okB := parseNormalizedDate(b)
	if !okA || !okB {
		return strings.Compare(a, b)
	}
	if pa[0] != pb[0] {
		return pa[0] - pb[0]
	}
	if pa[1] != pb[1] {
		return pa[1] - pb[1]
	}
	return pa[2] - pb[2]
}

func parseNormalizedDate(raw string) ([3]int, bool) {
	parts := strings.Split(raw, "-")
	if len(parts) != 3 {
		return [3]int{}, false
	}
	var out [3]int
	for i, part := range parts {
		n, err := strconv.Atoi(part)
		if err != nil {
			return [3]int{}, false
		}
		out[i] = n
	}
	return out, true
}

func (s *Service) readJSONRetry(ctx context.Context, address string, headers map[string]string, dest any) error {
	var err error
	for attempt := 0; attempt < 2; attempt++ {
		if err = readJSON(ctx, s.client, address, headers, s.allowlist, dest); err == nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
	return err
}
