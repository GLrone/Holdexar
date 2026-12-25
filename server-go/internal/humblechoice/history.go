package humblechoice

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"holdexar/server-go/internal/occupancy"
	"holdexar/server-go/internal/sched"
	"holdexar/server-go/internal/settings"
	"holdexar/server-go/internal/store"
)

const (
	defaultCuratorListsURL = "https://store.steampowered.com/curator/41079348-Humble-Choice-Tag/ajaxgetlists/"
	defaultCuratorListURL  = "https://store.steampowered.com/curator/41079348-Humble-Choice-Tag/list/%s/"
	defaultHistoryJSONURL  = "https://raw.githubusercontent.com/Appsolutely-Wonderful/humble_retriever/main/games.json"
	defaultC12hURL         = "https://c12h.github.io/HumbleBundle/Humble-monthlies.html"
	defaultBrowseURL       = "https://api.steampowered.com/IStoreBrowseService/GetItems/v1/"
	historySchemaVersion   = 1
	curatorPageSize        = 50
	historyBrowseBatch     = 80
)

var (
	retrieverMonthRe = regexp.MustCompile(`^([A-Za-z]+)\s+(\d{4})\s+(?:MONTHLY|GAMES)$`)
	curatorMonthRe   = regexp.MustCompile(`(?i)^Humble\s+(?:Choice|Monthly)\s+([A-Za-z]+)\s+(\d{4})$`)
	steamImgAppRe    = regexp.MustCompile(`/steam/apps/(\d+)/`)
	curatorDataRe    = regexp.MustCompile(`data-curatorlistdata=(?:"([^"]+)"|'([^']+)')`)
	c12hSummaryRe    = regexp.MustCompile(`(?is)<summary[^>]*>(.*?)</summary>`)
	c12hSectionEndRe = regexp.MustCompile(`(?is)</details>|<summary\b`)
	c12hMonthRe      = regexp.MustCompile(`^([A-Za-z]+)\s+(\d{4})$`)
	c12hAppLinkRe    = regexp.MustCompile(`(?is)<a\b[^>]*\bhref\s*=\s*["']?(?:https?://store\.steampowered\.com)?/app/(\d+)[^>]*>(.*?)</a>`)
	htmlTagRe        = regexp.MustCompile(`<[^>]+>`)
	preCuratorFoldRe = strings.NewReplacer("™", "", "®", "", "©", "", "’", "'", "–", "-", "—", "-", "&", " and ", "û", "u", "ü", "u", "ö", "o", "ä", "a", "é", "e", "è", "e", "á", "a", "à", "a", "í", "i", "ó", "o", "ñ", "n", "ç", "c")
	preCuratorEdRe   = regexp.MustCompile(`(?i)(?:\+\s*(?:[^+]*\b)?dlc\b|\((?:early access|pc|windows|mac|linux|steam)\)|re-elected|the complete first season|complete first season|game of the year(?: edition)?|goty(?: edition)?|(?:standard|complete|deluxe|definitive|ultimate|anniversary|royal|gold|enhanced|special|extended|collector'?s|core|supermax|masterpiece|doppelganger|pc|windows) edition|director'?s cut|remastered|deluxe|enhanced|hd)\b`)
)

type historyState struct {
	Version      int               `json:"version"`
	CheckedMonth string            `json:"checkedMonth,omitempty"`
	Complete     bool              `json:"complete"`
	PreCurator   bool              `json:"preCurator"`
	C12h         bool              `json:"c12h"`
	Lists        map[string]string `json:"lists,omitempty"`
}

type historyMonthBatch struct {
	listID string
	label  string
	marks  []mark
}

type retrieverEntry struct {
	Name  string `json:"name"`
	Image string `json:"image"`
}

func (s *Service) readHistoryState(ctx context.Context) (historyState, error) {
	var raw sql.NullString
	err := s.db.QueryRowContext(ctx, `SELECT value_json FROM app_settings WHERE key=?`, historyStateKey).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return historyState{Version: historySchemaVersion, Lists: map[string]string{}}, nil
	}
	if err != nil {
		return historyState{}, err
	}
	var st historyState
	if json.Unmarshal([]byte(raw.String), &st) != nil {
		return historyState{Version: historySchemaVersion, Lists: map[string]string{}}, nil
	}
	if st.Lists == nil {
		st.Lists = map[string]string{}
	}
	return st, nil
}

func (s *Service) historyCurrent(st historyState) bool {
	return st.Complete && st.Version >= historySchemaVersion && st.CheckedMonth == s.opts.Now().In(sched.DefaultLoc).Format("2006-01")
}

func (s *Service) StartHistorySync() {
	if s.life.Err() != nil {
		return
	}
	if enabled, err := s.moduleEnabled(s.life); err != nil || !enabled {
		return
	}
	if st, err := s.readHistoryState(s.life); err != nil || s.historyCurrent(st) {
		return
	}
	s.jobs.Add(1)
	go func() {
		defer s.jobs.Done()
		if _, err := s.SyncHistory(s.life, false); err != nil && s.life.Err() == nil {
			s.opts.Log("Humble Choice 历史期次同步暂未完成，下轮自动重试 │ 原因=%v", err)
		}
	}()
}

// SyncHistory backfills Steam-only Humble Choice/Monthly history without non-Steam records.
func (s *Service) SyncHistory(ctx context.Context, force bool) (map[string]any, error) {
	return s.syncHistory(ctx, force, -1)
}

func (s *Service) syncHistory(ctx context.Context, force bool, months int) (map[string]any, error) {
	if enabled, err := s.moduleEnabled(ctx); err != nil {
		return nil, err
	} else if !enabled {
		return map[string]any{"skipped": ErrDisabled.Error()}, nil
	}
	if !s.historyBusy.CompareAndSwap(false, true) {
		return map[string]any{"source": HistoryJob, "ok": true, "skipped": true, "running": true}, nil
	}
	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	s.historyMu.Lock()
	s.historyCancel = cancel
	s.historyDone = done
	s.historyMu.Unlock()
	defer func() {
		cancel()
		close(done)
		s.historyMu.Lock()
		s.historyCancel = nil
		s.historyDone = nil
		s.historyMu.Unlock()
		s.historyBusy.Store(false)
	}()

	st, err := s.readHistoryState(runCtx)
	if err != nil {
		return nil, err
	}
	if months < 0 && s.historyCurrent(st) && !force {
		return map[string]any{"source": HistoryJob, "ok": true, "skipped": true}, nil
	}
	if force {
		st = historyState{Version: historySchemaVersion, Lists: map[string]string{}}
	}

	preCount := 0
	c12hCount := 0
	var errs []string
	if months <= 0 && !st.PreCurator {
		batches, err := s.fetchPreCuratorSteamBatches(runCtx)
		if err != nil {
			errs = append(errs, fmt.Sprintf("早期月包源失败：%v", err))
		} else {
			if err := s.persistHistoryCheckpoint(runCtx, batches, true, false, &st); err != nil {
				return nil, err
			}
			for _, b := range batches {
				preCount += len(b.marks)
			}
		}
	}

	if months <= 0 && !st.C12h {
		batches, err := s.fetchC12hSteamBatches(runCtx)
		if err != nil {
			errs = append(errs, fmt.Sprintf("补充月包对照表失败：%v", err))
		} else {
			if err := s.persistHistoryCheckpoint(runCtx, batches, false, true, &st); err != nil {
				return nil, err
			}
			for _, b := range batches {
				c12hCount += len(b.marks)
			}
		}
	}

	curatorCount, curatorComplete, curatorErr := s.syncCuratorHistory(runCtx, &st, months)
	if curatorErr != nil {
		errs = append(errs, fmt.Sprintf("鉴赏家月度清单部分失败：%v", curatorErr))
	}

	hydrated := true
	if s.opts.Hydrate != nil {
		ids, err := s.historyAppIDs(runCtx, s.historyCutoff(months))
		if err != nil {
			return nil, err
		}
		if len(ids) > 0 {
			if err := s.opts.Hydrate(runCtx, ids); err != nil {
				hydrated = false
				if errors.Is(err, occupancy.ErrCrawlerBusy) {
					s.opts.Log("Humble Choice 商店资料补全已让位，待价格采集结束后重试")
				} else {
					errs = append(errs, fmt.Sprintf("商店资料补全部分失败：%v", err))
				}
			}
		}
	}

	if months > 0 && curatorComplete && hydrated {
		s.opts.Log("Humble Choice 月包更新 │ 月数=%d，新增=%d", months, curatorCount)
		return map[string]any{"source": HistoryJob, "ok": true, "curator": curatorCount}, nil
	}
	if st.PreCurator && st.C12h && curatorComplete && hydrated {
		st.CheckedMonth = s.opts.Now().In(sched.DefaultLoc).Format("2006-01")
		st.Complete = true
		st.Version = historySchemaVersion
		if err := s.saveHistoryState(runCtx, st); err != nil {
			return nil, err
		}
		s.opts.Log("Humble Choice 历史期次同步完成 │ 早期新增=%d，对照表新增=%d，鉴赏家新增=%d，已完结期次=%d",
			preCount, c12hCount, curatorCount, len(st.Lists))
		return map[string]any{
			"source": HistoryJob, "ok": true, "complete": true,
			"preCurator": preCount, "c12h": c12hCount, "curator": curatorCount, "lists": len(st.Lists),
		}, nil
	}
	errMsg := strings.Join(errs, "；")
	if errMsg == "" && !hydrated {
		return map[string]any{
			"source": HistoryJob, "ok": true, "deferred": true, "complete": false,
			"preCurator": preCount, "c12h": c12hCount, "curator": curatorCount, "lists": len(st.Lists),
		}, nil
	}
	return map[string]any{
		"source": HistoryJob, "ok": false, "complete": false,
		"preCurator": preCount, "c12h": c12hCount, "curator": curatorCount, "lists": len(st.Lists), "error": errMsg,
	}, errors.New(errMsg)
}

func (s *Service) fetchPreCuratorSteamBatches(ctx context.Context) ([]historyMonthBatch, error) {
	raw, err := s.fetchHistoryBytes(ctx, s.opts.HistoryJSONURL, 8<<20)
	if err != nil {
		return nil, err
	}
	var payload map[string][]retrieverEntry
	if json.Unmarshal(raw, &payload) != nil {
		return nil, errors.New("早期月包历史清单格式无效")
	}
	byMonth := map[string]map[int64]string{}
	candidateIDs := map[int64]bool{}
	for key, items := range payload {
		label, ok := parsePreCuratorLabel(key)
		if !ok {
			continue
		}
		for _, item := range items {
			m := steamImgAppRe.FindStringSubmatch(item.Image)
			if m == nil {
				continue
			}
			id, err := strconv.ParseInt(m[1], 10, 64)
			if err != nil || id <= 0 {
				continue
			}
			if byMonth[label] == nil {
				byMonth[label] = map[int64]string{}
			}
			byMonth[label][id] = strings.TrimSpace(item.Name)
			candidateIDs[id] = true
		}
	}
	if len(candidateIDs) == 0 {
		return nil, errors.New("早期月包历史清单未解析出有效记录")
	}
	validItems, err := s.filterValidSteamIDs(ctx, candidateIDs)
	if err != nil {
		return nil, err
	}
	return buildMonthBatches(byMonth, validItems, func(id int64, title, steamName string) bool {
		return titlesMatchPreCurator(title, steamName)
	}), nil
}

func (s *Service) fetchC12hSteamBatches(ctx context.Context) ([]historyMonthBatch, error) {
	raw, err := s.fetchHistoryBytes(ctx, s.opts.C12hURL, 8<<20)
	if err != nil {
		return nil, err
	}
	byMonth := map[string]map[int64]string{}
	candidateIDs := map[int64]bool{}
	for _, loc := range c12hSummaryRe.FindAllSubmatchIndex(raw, -1) {
		summaryText := strings.TrimSpace(html.UnescapeString(htmlTagRe.ReplaceAllString(string(raw[loc[2]:loc[3]]), " ")))
		label, ok := parseC12hMonthLabel(summaryText)
		if !ok {
			continue
		}
		section := raw[loc[1]:]
		if endLoc := c12hSectionEndRe.FindIndex(section); endLoc != nil {
			section = section[:endLoc[0]]
		}
		for _, match := range c12hAppLinkRe.FindAllSubmatch(section, -1) {
			id, err := strconv.ParseInt(string(match[1]), 10, 64)
			if err != nil || id <= 0 {
				continue
			}
			title := strings.TrimSpace(html.UnescapeString(htmlTagRe.ReplaceAllString(string(match[2]), " ")))
			if byMonth[label] == nil {
				byMonth[label] = map[int64]string{}
			}
			byMonth[label][id] = title
			candidateIDs[id] = true
		}
	}
	if len(candidateIDs) == 0 {
		return nil, errors.New("补充月包对照表解析为空")
	}
	validItems, err := s.filterValidSteamIDs(ctx, candidateIDs)
	if err != nil {
		return nil, err
	}
	return buildMonthBatches(byMonth, validItems, nil), nil
}

func buildMonthBatches(byMonth map[string]map[int64]string, validItems map[int64]string, keep func(id int64, title, steamName string) bool) []historyMonthBatch {
	labels := make([]string, 0, len(byMonth))
	for label := range byMonth {
		labels = append(labels, label)
	}
	slices.Sort(labels)
	batches := make([]historyMonthBatch, 0, len(labels))
	for _, label := range labels {
		var marks []mark
		for id, title := range byMonth[label] {
			steamName, ok := validItems[id]
			if !ok {
				continue
			}
			if keep != nil && !keep(id, title, steamName) {
				continue
			}
			if title == "" {
				title = steamName
			}
			if title == "" {
				title = fmt.Sprintf("appid %d", id)
			}
			marks = append(marks, mark{AppID: id, Title: title})
		}
		slices.SortFunc(marks, func(a, b mark) int { return int(a.AppID - b.AppID) })
		if len(marks) > 0 {
			batches = append(batches, historyMonthBatch{label: label, marks: marks})
		}
	}
	return batches
}

func parsePreCuratorLabel(key string) (string, bool) {
	m := retrieverMonthRe.FindStringSubmatch(strings.TrimSpace(key))
	if m == nil {
		return "", false
	}
	mon := parseMonth(m[1])
	year, err := strconv.Atoi(m[2])
	if mon == 0 || err != nil || year < 2015 {
		return "", false
	}
	// 2019-05 起全量交由 Steam 鉴赏家清单处理，早期仅收 2015-11～2019-04。
	if year > 2019 || (year == 2019 && mon >= time.May) {
		return "", false
	}
	return fmt.Sprintf("HB慈善包%02d年%d月包", year%100, mon), true
}

func parseC12hMonthLabel(summary string) (string, bool) {
	m := c12hMonthRe.FindStringSubmatch(strings.TrimSpace(summary))
	if m == nil {
		return "", false
	}
	mon := parseMonth(m[1])
	year, err := strconv.Atoi(m[2])
	if mon == 0 || err != nil || year < 2015 {
		return "", false
	}
	return fmt.Sprintf("HB慈善包%02d年%d月包", year%100, mon), true
}

func titlesMatchPreCurator(want, got string) bool {
	w := cleanPreCuratorTitle(want)
	g := cleanPreCuratorTitle(got)
	if w == "" || g == "" {
		return false
	}
	if w == g || strings.TrimPrefix(w, "the ") == strings.TrimPrefix(g, "the ") {
		return true
	}
	if prefix, _, hasSlash := strings.Cut(got, "/"); hasSlash && !strings.Contains(want, "/") {
		if p := cleanPreCuratorTitle(prefix); p != "" && p == w {
			return true
		}
	}
	if base, suffix, hasColon := strings.Cut(got, ":"); hasColon && !strings.Contains(want, ":") {
		// 仅允许补充非续作副标题，避免将正传商店图错绑到续作实体。
		if b := cleanPreCuratorTitle(base); b != "" && b == w && !hasSequelMarker(suffix) {
			return true
		}
	}
	if base, suffix, hasColon := strings.Cut(want, ":"); hasColon && !strings.Contains(got, ":") {
		if b := cleanPreCuratorTitle(base); b != "" && b == g && !hasSequelMarker(suffix) {
			return true
		}
	}
	return false
}

func cleanPreCuratorTitle(raw string) string {
	s := preCuratorFoldRe.Replace(strings.ToLower(raw))
	s = preCuratorEdRe.ReplaceAllString(s, " ")
	s = strings.ReplaceAll(s, "'s ", " ")
	s = strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsNumber(r) || unicode.IsSpace(r) {
			return r
		}
		return ' '
	}, s)
	return strings.Join(strings.Fields(s), " ")
}

func hasSequelMarker(raw string) bool {
	for _, tok := range strings.Fields(cleanPreCuratorTitle(raw)) {
		switch tok {
		case "2", "3", "4", "5", "6", "7", "8", "9", "ii", "iii", "iv", "v", "vi", "vii", "viii", "ix", "x", "part", "chapter", "episode":
			return true
		}
	}
	return false
}

func (s *Service) filterValidSteamIDs(ctx context.Context, idsMap map[int64]bool) (map[int64]string, error) {
	ids := make([]int64, 0, len(idsMap))
	for id := range idsMap {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	valid := make(map[int64]string, len(ids))
	for chunk := range slices.Chunk(ids, historyBrowseBatch) {
		idObjs := make([]map[string]int64, len(chunk))
		for i, id := range chunk {
			idObjs[i] = map[string]int64{"appid": id}
		}
		body, err := json.Marshal(map[string]any{
			"ids":          idObjs,
			"context":      map[string]any{"language": "english", "country_code": "US", "steam_realm": 1},
			"data_request": map[string]any{"include_basic_info": true},
		})
		if err != nil {
			return nil, err
		}
		address := s.opts.BrowseURL + "?" + (url.Values{"input_json": {string(body)}}).Encode()
		raw, err := s.fetchHistoryBytes(ctx, address, 4<<20)
		if err != nil {
			return nil, err
		}
		var resp struct {
			Response struct {
				StoreItems []struct {
					AppID   int64  `json:"appid"`
					Success int    `json:"success"`
					Name    string `json:"name"`
					Type    int    `json:"type"`
				} `json:"store_items"`
			} `json:"response"`
		}
		if json.Unmarshal(raw, &resp) != nil {
			return nil, errors.New("Steam 商品验证返回无效")
		}
		for _, item := range resp.Response.StoreItems {
			if item.AppID > 0 && item.Success == 1 && (item.Type == 0 || item.Type == 4) {
				valid[item.AppID] = strings.TrimSpace(item.Name)
			}
		}
	}
	return valid, nil
}

type curatorListMeta struct {
	listID string
	label  string
}

func (s *Service) syncCuratorHistory(ctx context.Context, st *historyState, months int) (int, bool, error) {
	lists, err := s.fetchCuratorLists(ctx)
	if err != nil {
		return 0, false, err
	}
	if len(lists) == 0 {
		return 0, false, errors.New("Steam 鉴赏家未返回任何月度清单")
	}
	cutoff := s.historyCutoff(months)
	var pending []curatorListMeta
	for _, item := range lists {
		if historyPeriod(item.label) < cutoff || st.Lists[item.listID] == item.label {
			continue
		}
		pending = append(pending, item)
	}
	if len(pending) == 0 {
		return 0, true, nil
	}

	results := make([][]int64, len(pending))
	listErrs := make([]error, len(pending))
	sem := make(chan struct{}, 3)
	var wg sync.WaitGroup
loop:
	for i, meta := range pending {
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			break loop
		}
		wg.Go(func() {
			defer func() { <-sem }()
			results[i], listErrs[i] = s.fetchCuratorListAppIDs(ctx, meta.listID)
		})
	}
	wg.Wait()
	if ctx.Err() != nil {
		return 0, false, ctx.Err()
	}

	var succeeded []historyMonthBatch
	var firstErr error
	added := 0
	for i, meta := range pending {
		if listErrs[i] != nil {
			if firstErr == nil {
				firstErr = listErrs[i]
			}
			continue
		}
		marks := make([]mark, len(results[i]))
		for j, id := range results[i] {
			marks[j] = mark{AppID: id, Title: fmt.Sprintf("appid %d", id)}
		}
		added += len(marks)
		succeeded = append(succeeded, historyMonthBatch{listID: meta.listID, label: meta.label, marks: marks})
	}

	for chunk := range slices.Chunk(succeeded, 15) {
		if err := s.persistHistoryCheckpoint(ctx, chunk, false, false, st); err != nil {
			return added, false, err
		}
	}
	return added, firstErr == nil, firstErr
}

func (s *Service) fetchCuratorLists(ctx context.Context) ([]curatorListMeta, error) {
	var all []curatorListMeta
	seen := map[string]bool{}
	for start := 0; ; start += curatorPageSize {
		sep := "?"
		if strings.Contains(s.opts.CuratorListsURL, "?") {
			sep = "&"
		}
		address := fmt.Sprintf("%s%sstart=%d&count=%d", s.opts.CuratorListsURL, sep, start, curatorPageSize)
		raw, err := s.fetchHistoryBytes(ctx, address, 4<<20)
		if err != nil {
			return nil, err
		}
		var page struct {
			TotalCount  int `json:"total_count"`
			ListDetails []struct {
				ListID json.RawMessage `json:"listid"`
				Title  string          `json:"title"`
			} `json:"list_details"`
		}
		if json.Unmarshal(raw, &page) != nil {
			return nil, errors.New("Steam 鉴赏家清单分页格式无效")
		}
		if len(page.ListDetails) == 0 {
			break
		}
		for _, item := range page.ListDetails {
			lid := strings.TrimSpace(strings.Trim(string(item.ListID), `"`))
			if lid == "" || seen[lid] {
				continue
			}
			label, ok := parseCuratorMonthLabel(item.Title)
			if !ok {
				continue
			}
			seen[lid] = true
			all = append(all, curatorListMeta{listID: lid, label: label})
		}
		if start+len(page.ListDetails) >= page.TotalCount {
			break
		}
	}
	return all, nil
}

func parseCuratorMonthLabel(title string) (string, bool) {
	m := curatorMonthRe.FindStringSubmatch(strings.TrimSpace(title))
	if m == nil {
		return "", false
	}
	mon := parseMonth(m[1])
	year, err := strconv.Atoi(m[2])
	if mon == 0 || err != nil || year < 2015 {
		return "", false
	}
	return fmt.Sprintf("HB慈善包%02d年%d月包", year%100, mon), true
}

func (s *Service) fetchCuratorListAppIDs(ctx context.Context, listID string) ([]int64, error) {
	address := fmt.Sprintf(s.opts.CuratorListURL, url.PathEscape(listID))
	raw, err := s.fetchHistoryBytes(ctx, address, 4<<20)
	if err != nil {
		return nil, err
	}
	m := curatorDataRe.FindSubmatch(raw)
	if m == nil {
		return nil, fmt.Errorf("清单 %s 缺少推荐数据", listID)
	}
	encoded := string(m[1])
	if encoded == "" {
		encoded = string(m[2])
	}
	var groups []struct {
		Lists []struct {
			Apps []struct {
				App struct {
					AppID int64 `json:"appid"`
				} `json:"recommended_app"`
			} `json:"apps"`
		} `json:"multi_detail_lists"`
	}
	if json.Unmarshal([]byte(html.UnescapeString(encoded)), &groups) != nil {
		return nil, fmt.Errorf("清单 %s 数据解析失败", listID)
	}
	seen := map[int64]bool{}
	var ids []int64
	for _, g := range groups {
		for _, lst := range g.Lists {
			for _, a := range lst.Apps {
				if id := a.App.AppID; id > 0 && !seen[id] {
					seen[id] = true
					ids = append(ids, id)
				}
			}
		}
	}
	return ids, nil
}

func (s *Service) persistHistoryCheckpoint(ctx context.Context, batches []historyMonthBatch, markPre, markC12h bool, st *historyState) error {
	now := s.opts.Now().In(sched.DefaultLoc)
	stamp := now.Format("2006-01-02 15:04:05.000000")
	next := historyState{
		Version:      historySchemaVersion,
		Complete:     st.Complete,
		CheckedMonth: st.CheckedMonth,
		PreCurator:   st.PreCurator || markPre,
		C12h:         st.C12h || markC12h,
		Lists:        make(map[string]string, len(st.Lists)+len(batches)),
	}
	for k, v := range st.Lists {
		next.Lists[k] = v
	}
	for _, b := range batches {
		if b.listID != "" {
			next.Lists[b.listID] = b.label
		}
	}
	err := s.gate.WithWrite(ctx, store.PriorityBackground, func(conn *sql.Conn) error {
		for _, b := range batches {
			if err := writeHBMarksTx(ctx, conn, b.label, b.marks, now, stamp); err != nil {
				return err
			}
		}
		return settings.WriteValue(ctx, conn, historyStateKey, next)
	})
	if err == nil {
		*st = next
	}
	return err
}

func (s *Service) saveHistoryState(ctx context.Context, st historyState) error {
	return s.gate.WithWrite(ctx, store.PriorityBackground, func(conn *sql.Conn) error {
		return settings.WriteValue(ctx, conn, historyStateKey, st)
	})
}

func (s *Service) historyAppIDs(ctx context.Context, cutoff string) ([]int64, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT appid,coalesce(hb_data,'') FROM games WHERE is_hb=1 ORDER BY appid`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		var labels string
		if err := rows.Scan(&id, &labels); err != nil {
			return nil, err
		}
		for label := range strings.SplitSeq(labels, ",") {
			if cutoff == "" || historyPeriod(strings.TrimSpace(label)) >= cutoff {
				ids = append(ids, id)
				break
			}
		}
	}
	return ids, rows.Err()
}

func (s *Service) fetchHistoryBytes(ctx context.Context, address string, limit int64) ([]byte, error) {
	var raw []byte
	var err error
	for attempt := 0; attempt < 2; attempt++ {
		if attempt > 0 {
			select {
			case <-time.After(time.Second):
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		reqCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
		raw, err = s.request(reqCtx, address, limit)
		cancel()
		if err == nil {
			return raw, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
	}
	return nil, err
}
