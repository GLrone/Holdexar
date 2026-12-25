package humblechoice

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"holdexar/server-go/internal/httpx"
	"holdexar/server-go/internal/occupancy"
	"holdexar/server-go/internal/settings"
	"holdexar/server-go/internal/store"
	"holdexar/server-go/internal/storebrowse"
)

const storeFetchConcurrency = 4

func runBounded(ctx context.Context, n, limit int, fn func(int)) {
	if n <= 0 {
		return
	}
	if limit <= 0 || limit > n {
		limit = n
	}
	sem := make(chan struct{}, limit)
	var wg sync.WaitGroup
loop:
	for i := range n {
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			break loop
		}
		wg.Go(func() {
			defer func() { <-sem }()
			fn(i)
		})
	}
	wg.Wait()
}

var errStoreBusy = errors.New("正在刷新在售包")

func (s *Service) SyncStore(ctx context.Context) (map[string]any, error) {
	return s.stores["hb"].sync(ctx)
}

func (s *Service) SyncFanatical(ctx context.Context) (map[string]any, error) {
	return s.stores["fanatical"].sync(ctx)
}

func (s *Service) SyncGMG(ctx context.Context) (map[string]any, error) {
	return s.stores["gmg"].sync(ctx)
}

func (s *storefront) sync(ctx context.Context) (map[string]any, error) {
	count, failed, err := s.refreshStore(ctx, "")
	if errors.Is(err, ErrDisabled) || errors.Is(err, errStoreBusy) {
		return map[string]any{"skipped": err.Error()}, nil
	}
	if err == nil && len(failed) > 0 {
		err = fmt.Errorf("%d 个在售包详情获取失败", len(failed))
	}
	return map[string]any{"updated": count, "failed": failed}, err
}

func (s *storefront) refreshStoreHTTP(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	_, _, err := s.refreshStore(r.Context(), slug)
	if err == nil {
		s.storeResponse(w, r)
		return
	}
	code := http.StatusBadGateway
	switch {
	case errors.Is(err, sql.ErrNoRows):
		code = http.StatusNotFound
	case errors.Is(err, errStoreBusy), errors.Is(err, ErrDisabled):
		code = http.StatusConflict
	}
	s.opts.Log("%s 在售包刷新未完成 │ 状态=%d 原因=%v", s.name, code, err)
	httpx.WriteJSON(w, code, map[string]any{"detail": "无法刷新在售包，已保留原有数据"})
}

func (s *Service) humbleStore(ctx context.Context, slug string, now time.Time, _ storeSnapshot) (storeSnapshot, error) {
	listings := []storeListing{{Slug: slug}}
	if slug == "" {
		raw, err := s.request(ctx, storeBase, 4<<20)
		if err != nil {
			return storeSnapshot{}, err
		}
		listings, err = parseStoreList(raw)
		if err != nil {
			return storeSnapshot{}, err
		}
	}

	bundles := make([]storeBundle, len(listings))
	runBounded(ctx, len(listings), storeFetchConcurrency, func(i int) {
		listing := listings[i]
		raw, err := s.request(ctx, storeBase+"/"+listing.Slug, 8<<20)
		if err == nil {
			bundles[i], err = parseStoreDetail(raw, listing, now)
		}
		if err != nil {
			s.opts.Log("Humble 在售包详情未更新 │ 包=%s 原因=%v", listing.Slug, err)
		}
	})
	if err := ctx.Err(); err != nil {
		return storeSnapshot{}, err
	}
	batch := storeSnapshot{UpdatedAt: now.UTC().Format(time.RFC3339), Failed: []string{}}
	for i, b := range bundles {
		if b.Slug == "" {
			batch.Failed = append(batch.Failed, listings[i].Slug)
			continue
		}
		batch.Items = append(batch.Items, b)
	}
	if len(batch.Items) == 0 {
		return batch, errStoreData
	}
	return batch, nil
}

func (s *storefront) refreshStore(ctx context.Context, slug string) (int, []string, error) {
	select {
	case s.slot <- struct{}{}:
		defer func() { <-s.slot }()
	default:
		return 0, nil, errStoreBusy
	}
	if s.life.Err() != nil {
		return 0, nil, s.life.Err()
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(s.life, cancel)
	defer stop()
	if s.source == "hb_choice" {
		if enabled, err := s.moduleEnabled(ctx); err != nil {
			return 0, nil, err
		} else if !enabled {
			return 0, nil, ErrDisabled
		}
	}

	old, err := s.readStore(ctx, s.db)
	if err != nil {
		return 0, nil, err
	}
	if slug != "" && !slices.ContainsFunc(old.Items, func(b storeBundle) bool { return b.Slug == slug }) {
		return 0, nil, sql.ErrNoRows
	}
	now := s.opts.Now()
	batch, err := s.fetch(ctx, slug, now, old)
	if err != nil {
		if slug == "" && ctx.Err() == nil {
			saveErr := s.gate.WithWrite(ctx, store.PriorityBackground, func(conn *sql.Conn) error {
				prior, e := s.readStore(ctx, conn)
				if e != nil {
					return e
				}
				prior.RefreshFailed = true
				if s.source == "gmg" && len(batch.Failed) > 0 {
					prior.Failed = batch.Failed
				}
				return settings.WriteValue(ctx, conn, s.key, prior)
			})
			return 0, batch.Failed, errors.Join(err, saveErr)
		}
		return 0, batch.Failed, err
	}
	singleRemoved := len(batch.Items) == 0 && len(batch.Removed) == 1 && batch.Removed[0] == slug && len(batch.Failed) == 0
	if batch.Items == nil || (len(batch.Items) == 0 && len(batch.Removed) == 0 && len(batch.Failed) > 0) ||
		(slug != "" && !singleRemoved && (len(batch.Items) != 1 || batch.Items[0].Slug != slug)) {
		return 0, batch.Failed, errStoreData
	}
	batch.UpdatedAt = now.UTC().Format(time.RFC3339)
	if batch.Failed == nil {
		batch.Failed = []string{}
	}
	for i := range batch.Items {
		batch.Items[i].UpdatedAt = batch.UpdatedAt
	}
	reuseLinkedGames(old, batch)
	if err := s.linkStoreGames(ctx, batch, old); err != nil {
		return 0, batch.Failed, err
	}
	s.linkStarterEditions(ctx, batch)
	if err := ctx.Err(); err != nil {
		return 0, nil, err
	}
	err = s.gate.WithWrite(ctx, store.PriorityBackground, func(conn *sql.Conn) error {
		prior, err := s.readStore(ctx, conn)
		if err != nil {
			return err
		}
		next := batch
		next.Items = slices.Clone(batch.Items)
		for _, old := range prior.Items {
			i := slices.IndexFunc(next.Items, func(b storeBundle) bool { return b.Slug == old.Slug })
			if i >= 0 {
				next.Items[i].Seen = old.Seen
				continue
			}
			if !slices.Contains(next.Removed, old.Slug) && (slug != "" || slices.Contains(next.Failed, old.Slug)) {
				next.Items = append(next.Items, old)
			}
		}
		if slug != "" {
			next.RefreshFailed = prior.RefreshFailed
			next.UpdatedAt = prior.UpdatedAt
			next.Failed = slices.DeleteFunc(prior.Failed, func(v string) bool { return v == slug })
		}
		slices.SortStableFunc(next.Items, func(a, b storeBundle) int {
			return cmp.Or(strings.Compare(a.EndsAt, b.EndsAt), strings.Compare(a.Slug, b.Slug))
		})
		return settings.WriteValue(ctx, conn, s.key, next)
	})
	if err != nil {
		return 0, batch.Failed, err
	}
	s.opts.Log("%s 在售包刷新 │ 范围=%s 更新=%d 未更新=%d", s.name, cmp.Or(slug, "全部"), len(batch.Items), len(batch.Failed))
	if ids := batch.ids(); len(ids) > 0 && s.opts.Hydrate != nil {
		if err := s.opts.Hydrate(ctx, ids); err != nil {
			if errors.Is(err, occupancy.ErrCrawlerBusy) {
				s.opts.Log("%s 在售包目录补充已让位，待价格采集结束后重试", s.name)
			} else {
				s.opts.Log("%s 在售包目录补充未完成 │ 原因=%v", s.name, err)
			}
		}
	}
	return len(batch.Items), batch.Failed, nil
}

// 只有同一商店、同名同版本且编号唯一的 Steam 游戏才能沿用关联。
func reuseLinkedGames(previous, current storeSnapshot) {
	ids := map[string]int64{}
	collect := func(g *storeGame) {
		key := steamTitleKey(g.Title)
		if g.Platform != "steam" || g.AppID == nil || g.FreeStarter || key == "" {
			return
		}
		if id, ok := ids[key]; ok && id != *g.AppID {
			ids[key] = 0
		} else {
			ids[key] = *g.AppID
		}
	}
	previous.games(collect)
	current.games(collect)
	current.games(func(g *storeGame) {
		if id := ids[steamTitleKey(g.Title)]; id > 0 && g.Platform == "steam" && g.AppID == nil && !strings.HasSuffix(g.Title, ": Free Starter Edition") {
			g.AppID = &id
		}
	})
}

func (s *Service) linkStoreGames(ctx context.Context, batch, prior storeSnapshot) error {
	// 有些商店把付费版本标成本体编号，只沿用能核实版本名的关联。
	var ids []int64
	for _, snapshot := range []storeSnapshot{prior, batch} {
		snapshot.games(func(g *storeGame) {
			if g.AppID != nil && storeEdition.MatchString(steamTitleKey(g.Title)) {
				ids = append(ids, *g.AppID)
			}
		})
	}
	slices.Sort(ids)
	names, err := s.storeTitles(ctx, slices.Compact(ids))
	if err != nil {
		return err
	}
	verified := map[string]int64{}
	for id, name := range names {
		key := steamTitleKey(steamRelease.ReplaceAllString(name.en, ""))
		if other, ok := verified[key]; ok && other != id {
			verified[key] = 0
		} else {
			verified[key] = id
		}
	}
	missing := map[string][]*storeGame{}
	batch.games(func(g *storeGame) {
		if g.Platform != "steam" || g.FreeStarter || strings.HasSuffix(g.Title, ": Free Starter Edition") {
			return
		}
		key := steamTitleKey(g.Title)
		if g.AppID != nil && (!storeEdition.MatchString(key) || !differentEdition(g.Title, names[*g.AppID].en)) {
			return
		}
		if id := verified[key]; id > 0 {
			g.AppID = &id
			return
		}
		missing[g.Title] = append(missing[g.Title], g)
	})
	titles := make([]string, 0, len(missing))
	for title := range missing {
		titles = append(titles, title)
	}
	runBounded(ctx, len(titles), storeFetchConcurrency, func(i int) {
		title := titles[i]
		if id := s.findSteamApp(ctx, title, false, false); id > 0 {
			for _, g := range missing[title] {
				g.AppID = &id
			}
		}
	})
	return nil
}

var storeEdition = regexp.MustCompile(`\b(deluxe|goty|definitive|premium|ultimate|complete|anniversary|enhanced|gold|special|dynasty|collectors?)\b(?: plus)?(?: edition| bundle)?$`)

func differentEdition(title, app string) bool {
	match := storeEdition.FindStringSubmatch(steamTitleKey(title))
	if match == nil {
		return false
	}
	return !slices.Contains(strings.Fields(steamTitleKey(app)), match[1])
}

// 仅当同组附加内容共同指向此本体时，关联兑换清单里的免费入门版。
func (s *Service) linkStarterEditions(ctx context.Context, batch storeSnapshot) {
	var groups [][]storeGame
	var ids []int64
	for _, b := range batch.Items {
		for _, t := range b.Tiers {
			for _, g := range t.Games {
				m := g.Members
				if len(m) < 2 || m[0].AppID != nil || m[0].Platform != "steam" || !strings.HasSuffix(m[0].Title, ": Free Starter Edition") {
					continue
				}
				groups = append(groups, m)
				for _, part := range m[1:] {
					if part.AppID != nil {
						ids = append(ids, *part.AppID)
					}
				}
			}
		}
	}
	if len(ids) == 0 {
		return
	}
	var parents sync.Map
	chunks := storebrowse.PlanBatches(ids, "US", "english", false, 0)
	runBounded(ctx, len(chunks), storeFetchConcurrency, func(i int) {
		chunk := chunks[i]
		address := s.opts.BrowseURL + strings.TrimPrefix(storebrowse.BuildURL(chunk, "US", "english", false), storebrowse.BrowseURL)
		raw, err := s.request(ctx, address, 4<<20)
		var data struct {
			Response struct {
				Items []struct {
					AppID   int64
					Success int
					Related struct {
						Parent int64 `json:"parent_appid"`
					} `json:"related_items"`
				} `json:"store_items"`
			} `json:"response"`
		}
		if err != nil || json.Unmarshal(raw, &data) != nil {
			return
		}
		for _, item := range data.Response.Items {
			if item.Success == 1 && item.Related.Parent > 0 && slices.Contains(chunk, item.AppID) {
				parents.Store(item.AppID, item.Related.Parent)
			}
		}
	})
	for _, group := range groups {
		base := strings.TrimSuffix(group[0].Title, ": Free Starter Edition")
		var parent int64
		for _, part := range group[1:] {
			if part.Platform != "steam" || part.AppID == nil || !strings.HasPrefix(part.Title, base+":") {
				parent = 0
				break
			}
			p, ok := parents.Load(*part.AppID)
			if !ok || (parent > 0 && parent != p.(int64)) {
				parent = 0
				break
			}
			parent = p.(int64)
		}
		if parent > 0 {
			group[0].AppID = &parent
			group[0].FreeStarter = true
		}
	}
}
