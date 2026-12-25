package crawl

import (
	"context"
	"fmt"
	"holdexar/server-go/internal/discovery"
	"strings"
	"sync"

	"holdexar/server-go/internal/crawler"
	"holdexar/server-go/internal/crawler/dbwriter"
	"holdexar/server-go/internal/storebrowse"
)

func needsMetadataPrefetch(g dbwriter.GameData, known bool) bool {
	if !known || g.UpdatedAt == nil {
		return true
	}
	if g.Name == nil || strings.TrimSpace(*g.Name) == "" || strings.HasPrefix(*g.Name, "AppID_") {
		return true
	}
	if g.HeaderImage == nil || strings.TrimSpace(*g.HeaderImage) == "" {
		return true
	}
	return g.Type == nil || g.ReviewCount == nil || (*g.Type != "COMING_SOON" && g.PositiveRate == nil) || len(g.Developers) == 0 || len(g.Publishers) == 0
}

func (p *Planner) metadataOnly(ctx context.Context, hours int) ([]int64, error) {
	// 无需查价的游戏和未识别的包内成员只补资料。
	cfg, err := discovery.LoadConfig(ctx, p.DB)
	if err != nil {
		return nil, err
	}
	rounds := max(1, 24*cfg.CatalogDays/hours)
	return p.planIDs(ctx, `WITH pending AS (
 SELECT appid FROM games WHERE removed_at IS NULL AND free_kind IS NOT NULL AND COALESCE(is_imported,0)=0 AND appid NOT IN (SELECT appid FROM catalog_removals)
 UNION SELECT CAST(j.value AS INTEGER) FROM bundles b,json_each(CASE WHEN json_valid(b.app_ids) THEN b.app_ids ELSE '[]' END) j
 WHERE CAST(j.value AS INTEGER)>0 AND NOT EXISTS (SELECT 1 FROM games WHERE appid=CAST(j.value AS INTEGER))
 ) SELECT p.appid FROM pending p LEFT JOIN games g ON g.appid=p.appid
 WHERE NOT EXISTS(SELECT 1 FROM monitor_exclusions e WHERE e.target_type='game' AND e.target_id=p.appid AND e.active=1)
 AND NOT EXISTS(SELECT 1 FROM monitor_sources s WHERE s.target_type='game' AND s.target_id=p.appid AND s.active=1 AND coalesce(g.free_kind,'')!='f2p')
 AND p.appid % ? = ? ORDER BY g.updated_at,p.appid`,
		rounds, (p.planNow().Unix()/3600/int64(hours))%int64(rounds))
}

func saveFetchedMetadata(ctx context.Context, w *dbwriter.Writer, games map[int64]dbwriter.GameData, localized map[string]map[int64]storebrowse.Item) error {
	var entries []dbwriter.BatchEntry
	tags := map[int64][][2]int64{}
	for id, g := range games {
		item := localized["schinese"][id]
		if item == nil {
			item = localized["english"][id]
		}
		if item == nil || (g.Name == nil && g.NameEn == nil) {
			continue
		}
		if storebrowse.ComingSoon(item) && g.Type != nil && *g.Type == "GAME" {
			typ := "COMING_SOON"
			g.Type = &typ
		}
		entries = append(entries, dbwriter.BatchEntry{Game: g})
		if t := storebrowse.Tags(item); len(t) > 0 {
			tags[id] = t
		}
	}
	results, aux, err := w.UpsertBatchWithAux(ctx, entries, dbwriter.AuxBatch{Tags: tags})
	if err != nil {
		return err
	}
	if aux.WriteErr != nil {
		return aux.WriteErr
	}
	if aux.TagsErr != nil {
		return aux.TagsErr
	}
	for _, ok := range results {
		if !ok {
			return fmt.Errorf("游戏资料未能全部保存")
		}
	}
	return nil
}

func (r *Runtime) regionalGames(ctx, workCtx context.Context, fetch crawlFetch, task TargetBatch, items map[int64]storebrowse.Item, games map[int64]dbwriter.GameData) (map[int64]dbwriter.GameData, error) {
	var pending []int64
	local := map[int64]dbwriter.GameData{}
	add := func(id int64, item storebrowse.Item) bool {
		if !storebrowse.IsVisible(item) {
			return false
		}
		game, ok := storebrowse.BuildGame(id, nil, item, nil, r.now())
		if !ok || game.Name == nil {
			return false
		}
		local[id] = game
		return true
	}
	for _, id := range task.AppIDs {
		if _, known := games[id]; !known && storebrowse.IsVisible(items[id]) && !add(id, items[id]) {
			pending = append(pending, id)
		}
	}
	if len(pending) == 0 {
		return local, nil
	}
	for _, batch := range storebrowse.PlanBatches(pending, task.Region, "english", true, 300) {
		extra, err := r.fetchWithNetCheck(ctx, workCtx, fetch, batch, task.Region, "english", true)
		if err != nil {
			return local, err
		}
		for _, id := range batch {
			add(id, extra[id])
		}
	}
	return local, nil
}

func (r *Runtime) prefetchMetadata(ctx, workCtx context.Context, ids []int64, route *jobRoute) (map[string]map[int64]storebrowse.Item, error) {
	localized := map[string]map[int64]storebrowse.Item{"schinese": {}, "english": {}}
	for _, lang := range []string{"schinese", "english"} {
		pending := append([]int64{}, ids...)
		for _, cc := range []string{"cn", "us", "ua", "id", "pk"} {
			if len(pending) == 0 || ctx.Err() != nil {
				break
			}
			var mu sync.Mutex
			router := crawler.NewRouter()
			_ = router.Register("metadata", func(task *crawler.Context) error {
				fetch := task.Client.(crawlFetch)
				items, err := r.fetchWithNetCheck(ctx, route.request, fetch, task.Task.Body.([]int64), cc, lang, true)
				if err != nil && context.Cause(route.request) == crawler.ErrReschedule {
					return crawler.ErrReschedule
				}
				if err != nil {
					if task.RetryLane() {
						return crawler.ErrRetryLane
					}
					return err
				}
				mu.Lock()
				defer mu.Unlock()
				for id, item := range items {
					if storebrowse.IsVisible(item) {
						localized[lang][id] = item
					}
				}
				return nil
			})

			work := []crawler.Task{}
			for i, batch := range storebrowse.PlanBatches(pending, cc, lang, true, 300) {
				work = append(work, crawler.Task{ID: fmt.Sprintf("meta:%s:%s:%d", lang, cc, i), Type: "metadata", Body: batch})
			}
			if _, err := r.runBatches(ctx, workCtx, route, router, work, nil); err != nil {
				return nil, err
			}
			next := []int64{}
			for _, id := range pending {
				if _, ok := localized[lang][id]; !ok {
					next = append(next, id)
				}
			}
			pending = next
		}
	}
	return localized, nil
}
