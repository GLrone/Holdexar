package discovery

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"holdexar/server-go/internal/boards"
	"holdexar/server-go/internal/crawler/dbwriter"
	"holdexar/server-go/internal/derived"
	"holdexar/server-go/internal/events"
	"holdexar/server-go/internal/jobrun"
	"holdexar/server-go/internal/monitoring"
	"holdexar/server-go/internal/netcheck"
	"holdexar/server-go/internal/occupancy"
	"holdexar/server-go/internal/sched"
	"holdexar/server-go/internal/steamhttp"
	"holdexar/server-go/internal/store"
	"holdexar/server-go/internal/storebrowse"
	"holdexar/server-go/internal/timeutil"
)

const (
	CleanJob              = "discovery_clean"
	defaultProbeLimit     = 250
	probeBatchSize        = 100
	probeStaleInterval    = 7 * 24 * time.Hour
	maxBoardSample        = 300
	maxCustomPerRun       = 4
	maxPreviewItems       = 30
	defaultColdStartDelay = 30 * time.Second
	defaultRetryDelay     = 2 * time.Minute
	maxBootstrapBackoff   = 5 * time.Minute
)

var ErrBusy = errors.New("自动发现清洗正在执行，请稍后再试")

type ProbeFetchFunc func(ctx context.Context, ids []int64, cc, lang string, extras bool) (map[int64]storebrowse.Item, error)

type Options struct {
	Boards           *boards.Client
	Monitor          *monitoring.Service
	Bus              *events.Bus
	Recorder         *jobrun.Recorder
	NetCheck         *netcheck.Checker
	Proxy            func(context.Context) (string, error)
	ProbeFetch       ProbeFetchFunc
	FilterUpcoming   bool
	OnAdmitted       func(context.Context, []int64)
	OnBootstrapReady func(context.Context)
	ColdStartDelay   time.Duration
	RetryDelay       time.Duration
	LoopInterval     time.Duration
	DataDir          string
	Now              func() time.Time
	Log              func(string, ...any)
}

type CleanOptions struct {
	Sample     bool
	Probe      bool
	ProbeLimit int
	DryRun     *bool
}

type Service struct {
	db   *sql.DB
	gate *store.WriteGate
	opts Options

	mu      sync.Mutex
	running bool
	closing bool
	cursor  int
	wg      sync.WaitGroup
}

func New(db *sql.DB, gate *store.WriteGate, opts Options) *Service {
	if opts.Now == nil {
		opts.Now = timeutil.Now
	}
	if opts.Log == nil {
		opts.Log = func(string, ...any) {}
	}
	return &Service{db: db, gate: gate, opts: opts}
}

func (s *Service) now() time.Time { return s.opts.Now().In(timeutil.Beijing) }

func (s *Service) Config(ctx context.Context) (Config, error) {
	return LoadConfig(ctx, s.db)
}

func (s *Service) SaveConfig(ctx context.Context, cfg Config) (Config, error) {
	saved, err := SaveConfig(ctx, s.gate, cfg, s.now())
	if err == nil && s.opts.Bus != nil {
		s.opts.Bus.Publish("settings.changed", events.KV{Key: "keys", Val: []string{ConfigKey}})
	}
	return saved, err
}

func (s *Service) Sample(ctx context.Context, cfg Config) (int, []string) {
	if s.opts.Boards == nil {
		return 0, nil
	}
	total := 0
	var errs []string
	record := func(source string, ids []int64) {
		if len(ids) == 0 {
			return
		}
		if len(ids) > maxBoardSample {
			ids = ids[:maxBoardSample]
		}
		if err := s.RecordHits(ctx, source, ids); err != nil {
			errs = append(errs, fmt.Sprintf("%s 写入失败：%v", source, err))
			return
		}
		total += len(ids)
	}

	boardFlags := []struct {
		key string
		on  bool
	}{
		{"topsellers", cfg.Sources.TopSellers},
		{"popularnew", cfg.Sources.PopularNew},
		{"comingsoon", cfg.Sources.ComingSoon},
		{"specials", cfg.Sources.Specials},
	}
	for _, b := range boardFlags {
		if !b.on || ctx.Err() != nil {
			continue
		}
		ids, err := s.opts.Boards.FetchLive(ctx, b.key)
		if err != nil {
			s.opts.Log("发现采样跳过 │ 来源=board:%s，原因=%v", b.key, err)
			errs = append(errs, fmt.Sprintf("榜单 %s 采样失败：%v", b.key, err))
			continue
		}
		record("board:"+b.key, ids)
	}

	if cfg.Sources.Featured && ctx.Err() == nil {
		sections, err := s.opts.Boards.FeaturedCategories(ctx, "us")
		if err != nil {
			s.opts.Log("发现采样跳过 │ 来源=featured，原因=%v", err)
			errs = append(errs, fmt.Sprintf("精选分区采样失败：%v", err))
		} else {
			keys := make([]string, 0, len(sections))
			for k := range sections {
				keys = append(keys, k)
			}
			slices.Sort(keys)
			for _, k := range keys {
				record("featured:"+k, sections[k])
			}
		}
	}

	type customQuery struct {
		source string
		params url.Values
	}
	var queries []customQuery
	for _, kw := range cfg.Keywords {
		q := url.Values{}
		q.Set("term", kw)
		q.Set("category1", "998")
		q.Set("hidef2p", "1")
		q.Set("ndl", "1")
		queries = append(queries, customQuery{source: "keyword:" + kw, params: q})
	}
	for _, tagID := range cfg.TagIDs {
		q := url.Values{}
		q.Set("tags", strconv.FormatInt(tagID, 10))
		q.Set("category1", "998")
		q.Set("hidef2p", "1")
		q.Set("sort_by", "Reviews_DESC")
		q.Set("ndl", "1")
		queries = append(queries, customQuery{source: fmt.Sprintf("tag:%d", tagID), params: q})
	}
	if len(queries) > 0 && ctx.Err() == nil {
		s.mu.Lock()
		start := s.cursor % len(queries)
		count := min(len(queries), maxCustomPerRun)
		s.cursor = (start + count) % len(queries)
		s.mu.Unlock()
		for i := 0; i < count && ctx.Err() == nil; i++ {
			item := queries[(start+i)%len(queries)]
			ids, err := s.opts.Boards.Search(ctx, item.params, 50, 1)
			if err != nil {
				s.opts.Log("发现采样跳过 │ 来源=%s，原因=%v", item.source, err)
				errs = append(errs, fmt.Sprintf("自定义检索 %s 失败：%v", item.source, err))
				continue
			}
			record(item.source, ids)
		}
	}
	if total == 0 && ctx.Err() == nil {
		fallbackQ := url.Values{
			"sort_by":   {"Reviews_DESC"},
			"category1": {"998"},
			"hidef2p":   {"1"},
			"ndl":       {"1"},
		}
		ids, err := s.opts.Boards.Search(ctx, fallbackQ, maxBoardSample, 3)
		if err != nil {
			s.opts.Log("发现兜底检索跳过 │ 来源=fallback:reviews，原因=%v", err)
			errs = append(errs, fmt.Sprintf("兜底检索失败：%v", err))
		} else {
			record("fallback:reviews", ids)
		}
	}
	return total, errs
}

func (s *Service) Probe(ctx context.Context, limit int) (int, error) {
	if limit <= 0 {
		limit = defaultProbeLimit
	}
	cutoff := s.now().Add(-probeStaleInterval).Format("2006-01-02 15:04:05.000000")
	rows, err := s.db.QueryContext(ctx, `
SELECT c.appid
FROM discovery_candidates c
WHERE NOT EXISTS(SELECT 1 FROM catalog_removals cr WHERE cr.appid=c.appid) AND c.stage IN (?, ?)
  AND (c.last_probed_at IS NULL OR c.last_probed_at < ?)
ORDER BY c.last_probed_at IS NOT NULL ASC, c.source_hits DESC, c.last_seen_at DESC
LIMIT ?`, StageDiscovered, StageObserving, cutoff, limit)
	if err != nil {
		return 0, err
	}
	var pending []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return 0, err
		}
		pending = append(pending, id)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, err
	}
	rows.Close()
	return s.probeIDs(ctx, pending, true)
}

// HydrateMissing fills localized store metadata and initial region price for unhydrated IDs without adding monitor targets.
func (s *Service) HydrateMissing(ctx context.Context, ids []int64) (int, error) {
	if occupancy.CrawlerBusy() {
		return 0, occupancy.ErrCrawlerBusy
	}
	unique := make([]int64, 0, len(ids))
	seen := make(map[int64]bool, len(ids))
	for _, id := range ids {
		if id > 0 && !seen[id] {
			seen[id] = true
			unique = append(unique, id)
		}
	}
	if len(unique) == 0 {
		return 0, nil
	}
	cc, _ := s.probeRegion(ctx)
	var missing []int64
	for chunk := range slices.Chunk(unique, 400) {
		raw, _ := json.Marshal(chunk)
		rows, err := s.db.QueryContext(ctx, `
SELECT g.appid,
	(g.updated_at IS NOT NULL AND COALESCE(g.header_image,'')<>'' AND g.type IS NOT NULL
 AND coalesce(g.developers,'[]')<>'[]' AND coalesce(g.publishers,'[]')<>'[]'
 AND (g.type='COMING_SOON' OR g.positive_rate IS NOT NULL)) AS has_meta,
	EXISTS(SELECT 1 FROM game_current_prices p WHERE p.appid=g.appid AND p.region_code=?) AS has_price
FROM games g
WHERE g.appid IN (SELECT CAST(value AS INTEGER) FROM json_each(?))`, cc, string(raw))
		if err != nil {
			return 0, err
		}
		complete := map[int64]bool{}
		for rows.Next() {
			var id int64
			var hasMeta, hasPrice bool
			if err := rows.Scan(&id, &hasMeta, &hasPrice); err != nil {
				rows.Close()
				return 0, err
			}
			if hasMeta && hasPrice {
				complete[id] = true
			}
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return 0, err
		}
		rows.Close()
		for _, id := range chunk {
			if !complete[id] {
				missing = append(missing, id)
			}
		}
	}
	return s.probeIDs(ctx, missing, false)
}

func (s *Service) probeIDs(ctx context.Context, pending []int64, markDiscovery bool) (int, error) {
	if len(pending) == 0 {
		return 0, nil
	}

	cc, currency := s.probeRegion(ctx)
	fetch, err := s.probeFetcher(ctx)
	if err != nil {
		return 0, err
	}
	writer := dbwriter.NewWriter(s.db, s.gate)
	writer.Now = s.now
	writer.Log = s.opts.Log
	if s.opts.DataDir != "" {
		writer.SeriesOverrides, _ = derived.LoadSeriesOverrides(s.opts.DataDir)
	}
	_ = writer.LoadFxRates(ctx)

	probed := 0
	var firstErr error
	for start := 0; start < len(pending) && ctx.Err() == nil; start += probeBatchSize {
		if !markDiscovery && occupancy.CrawlerBusy() {
			return probed, occupancy.ErrCrawlerBusy
		}
		end := min(start+probeBatchSize, len(pending))
		batch := pending[start:end]
		zhItems, zhErr := fetch(ctx, batch, cc, "schinese", true)
		enItems, enErr := fetch(ctx, batch, cc, "english", zhErr != nil)
		if zhErr != nil && enErr != nil {
			if firstErr == nil {
				firstErr = zhErr
			}
			s.opts.Log("发现探针批次失败，留待下轮重试 │ 批次=%d，原因=%v", len(batch), zhErr)
			continue
		}
		if zhItems == nil {
			zhItems = map[int64]storebrowse.Item{}
		}
		if enItems == nil {
			enItems = map[int64]storebrowse.Item{}
		}
		var entries []dbwriter.BatchEntry
		nonGames := map[int64]string{}
		tags := map[int64][][2]int64{}
		var comingSoon []int64
		for _, id := range batch {
			zh := zhItems[id]
			en := enItems[id]
			src := zh
			if src == nil {
				src = en
			}
			if src == nil {
				continue
			}
			if storebrowse.ComingSoon(src) {
				comingSoon = append(comingSoon, id)
			}
			typ := storebrowse.GameType(src)
			if typ != "GAME" && typ != "DLC" {
				nonGames[id] = typ
				continue
			}
			priceItem := src
			if en != nil {
				priceItem = en
			}
			entry, _, _ := storebrowse.BuildEntry(id, cc, currency, priceItem, zh, en, nil, s.now())
			if entry.Game.Name != nil || entry.Game.NameEn != nil {
				entries = append(entries, entry)
			}
			if t := storebrowse.Tags(src); len(t) > 0 {
				tags[id] = t
			}
		}
		if len(entries) > 0 {
			if _, err := writer.UpsertTaskBatch(ctx, entries); err != nil {
				return probed, err
			}
		}
		if markDiscovery && len(nonGames) > 0 {
			if err := writer.MarkNonGameTypesBatch(ctx, nonGames); err != nil {
				return probed, err
			}
		}
		if len(tags) > 0 {
			if err := writer.UpsertTagsBatch(ctx, tags); err != nil {
				return probed, err
			}
		}
		if len(comingSoon) > 0 {
			_ = writer.MarkComingSoonBatch(ctx, comingSoon)
		}
		if markDiscovery {
			if err := s.markProbed(ctx, batch); err != nil {
				return probed, err
			}
		}
		probed += len(batch)
	}
	return probed, firstErr
}

func (s *Service) probeRegion(ctx context.Context) (string, string) {
	var code, currency string
	err := s.db.QueryRowContext(ctx, `SELECT code, currency FROM crawl_regions WHERE enabled=1 ORDER BY CASE WHEN UPPER(code)='CN' THEN 0 ELSE 1 END, sort ASC LIMIT 1`).Scan(&code, &currency)
	if err != nil || strings.TrimSpace(code) == "" {
		return "CN", "CNY"
	}
	return strings.ToUpper(code), strings.ToUpper(currency)
}

func (s *Service) probeFetcher(ctx context.Context) (ProbeFetchFunc, error) {
	if s.opts.ProbeFetch != nil {
		return s.opts.ProbeFetch, nil
	}
	proxyURL := ""
	if s.opts.Proxy != nil {
		if p, err := s.opts.Proxy(ctx); err == nil {
			proxyURL = p
		}
	}
	client := steamhttp.New(steamhttp.Config{ProxyURL: proxyURL, NetCheck: s.opts.NetCheck})
	return func(ctx context.Context, ids []int64, cc, lang string, extras bool) (map[int64]storebrowse.Item, error) {
		batch, err := storebrowse.FetchAt(ctx, client, storebrowse.BrowseURL, ids, cc, lang, extras, "")
		if err != nil && ctx.Err() == nil {
			select {
			case <-time.After(300 * time.Millisecond):
				batch, err = storebrowse.FetchAt(ctx, client, storebrowse.BrowseURL, ids, cc, lang, extras, "")
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		return batch.Items, err
	}, nil
}

func (s *Service) markProbed(ctx context.Context, ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	raw, _ := json.Marshal(ids)
	now := s.now().Format("2006-01-02 15:04:05.000000")
	return s.gate.WithWrite(ctx, store.PriorityBackground, func(conn *sql.Conn) error {
		_, err := conn.ExecContext(ctx,
			`UPDATE discovery_candidates SET last_probed_at=?, updated_at=? WHERE appid IN (SELECT CAST(value AS INTEGER) FROM json_each(?))`,
			now, now, string(raw))
		return err
	})
}

func (s *Service) Clean(ctx context.Context, opt CleanOptions) (CleanReport, error) {
	s.mu.Lock()
	if s.closing {
		s.mu.Unlock()
		return CleanReport{}, context.Canceled
	}
	if s.running {
		s.mu.Unlock()
		return CleanReport{}, ErrBusy
	}
	s.running = true
	s.wg.Add(1)
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.running = false
		s.mu.Unlock()
		s.wg.Done()
	}()

	cfg, err := LoadConfig(ctx, s.db)
	if err != nil {
		return CleanReport{}, err
	}
	shadow := cfg.ShadowMode
	if opt.DryRun != nil {
		shadow = *opt.DryRun
	}
	report := CleanReport{
		RanAt:         s.now().Format("2006-01-02 15:04:05"),
		ShadowMode:    shadow,
		SourceErrors:  []string{},
		AdmitPreview:  []CleanPreviewItem{},
		RetirePreview: []CleanPreviewItem{},
	}

	if opt.Sample {
		sampled, errs := s.Sample(ctx, cfg)
		report.Sampled = sampled
		report.SourceErrors = append(report.SourceErrors, errs...)
	}
	if opt.Probe && ctx.Err() == nil {
		probed, err := s.Probe(ctx, opt.ProbeLimit)
		report.Probed = probed
		if err != nil {
			s.opts.Log("发现单区探针未完全完成：%v", err)
			report.SourceErrors = append(report.SourceErrors, fmt.Sprintf("单区资料探针部分失败：%v", err))
		}
	}

	if opt.Sample && !shadow && s.opts.FilterUpcoming {
		if _, e := s.FilterUpcoming(ctx, false, true, -1); e != nil {
			report.SourceErrors = append(report.SourceErrors, e.Error())
			s.opts.Log("未发行游戏筛选未完成：%v", e)
		}
	}
	inputs, err := s.loadEvaluationInputs(ctx)
	if err != nil {
		return report, err
	}
	report.Evaluated = len(inputs)

	type evaluatedRow struct {
		in  CandidateInput
		res EvalResult
	}
	rows := make([]evaluatedRow, 0, len(inputs))
	now := s.now()
	for _, in := range inputs {
		rows = append(rows, evaluatedRow{in: in, res: Evaluate(in, cfg, now)})
	}

	// 按优先级与综合评分分配自动监控席位：保留在池 > 新准入 > 新游观察。
	var keptAuto, newAdmits, newObserves, retires []int
	for i := range rows {
		r := &rows[i]
		switch r.res.Action {
		case "keep":
			if r.in.InAutoPool && !r.in.Protected {
				keptAuto = append(keptAuto, i)
			}
		case "admit":
			newAdmits = append(newAdmits, i)
		case "observe":
			newObserves = append(newObserves, i)
		case "retire":
			retires = append(retires, i)
		}
	}
	sortByScoreDesc := func(indices []int) {
		slices.SortFunc(indices, func(a, b int) int {
			if c := cmp.Compare(rows[b].res.Score, rows[a].res.Score); c != 0 {
				return c
			}
			return cmp.Compare(rows[a].in.AppID, rows[b].in.AppID)
		})
	}
	sortByScoreDesc(keptAuto)
	if len(keptAuto) > cfg.MaxAutoPool {
		for _, idx := range keptAuto[cfg.MaxAutoPool:] {
			rows[idx].res.Action = "retire"
			rows[idx].res.NextStage = StageRetired
			rows[idx].res.Reason = "超出自动观察上限"
			retires = append(retires, idx)
		}
		keptAuto = keptAuto[:cfg.MaxAutoPool]
	}
	sortByScoreDesc(newAdmits)
	sortByScoreDesc(newObserves)
	sortByScoreDesc(retires)

	exploreCap := cfg.MaxAutoPool * cfg.ExploreRatioPct / 100
	totalUsed := len(keptAuto)
	coreRemaining := max(0, cfg.MaxAutoPool-exploreCap-totalUsed)
	if len(newObserves) == 0 {
		coreRemaining = max(0, cfg.MaxAutoPool-totalUsed)
	}

	var admittedIDs []int64
	admitGranted := map[int]bool{}
	for _, idx := range newAdmits {
		if coreRemaining > 0 && totalUsed < cfg.MaxAutoPool {
			admitGranted[idx] = true
			admittedIDs = append(admittedIDs, rows[idx].in.AppID)
			coreRemaining--
			totalUsed++
		} else {
			rows[idx].res.Action = "skip"
			rows[idx].res.NextStage = StageDiscovered
			rows[idx].res.Reason = "超出自动监控容量上限"
			report.Capped++
		}
	}

	exploreUsed := 0
	for _, idx := range newObserves {
		if exploreUsed < exploreCap && totalUsed < cfg.MaxAutoPool {
			admitGranted[idx] = true
			admittedIDs = append(admittedIDs, rows[idx].in.AppID)
			exploreUsed++
			totalUsed++
		} else {
			rows[idx].res.Action = "skip"
			rows[idx].res.NextStage = StageDiscovered
			rows[idx].res.Reason = "超出新游探索配额上限"
			report.Capped++
		}
	}

	var retireAutoIDs, retireOwnedIDs []int64
	for _, idx := range retires {
		r := rows[idx]
		if r.res.OwnedRetire {
			retireOwnedIDs = append(retireOwnedIDs, r.in.AppID)
			report.OwnedRetired++
		} else {
			retireAutoIDs = append(retireAutoIDs, r.in.AppID)
		}
		report.Retired++
		if len(report.RetirePreview) < maxPreviewItems {
			report.RetirePreview = append(report.RetirePreview, previewItem(r.in, r.res))
		}
	}

	for _, idx := range newAdmits {
		if !admitGranted[idx] {
			continue
		}
		r := rows[idx]
		report.Admitted++
		if len(report.AdmitPreview) < maxPreviewItems {
			report.AdmitPreview = append(report.AdmitPreview, previewItem(r.in, r.res))
		}
	}
	for _, idx := range newObserves {
		if !admitGranted[idx] {
			continue
		}
		r := rows[idx]
		report.Observing++
		if len(report.AdmitPreview) < maxPreviewItems {
			report.AdmitPreview = append(report.AdmitPreview, previewItem(r.in, r.res))
		}
	}
	report.AutoPoolSize = totalUsed

	nowStr := now.Format("2006-01-02 15:04:05.000000")
	cooldownStr := now.Add(time.Duration(cfg.RetireCooldownDays) * 24 * time.Hour).Format("2006-01-02 15:04:05.000000")

	if err := s.gate.WithWrite(ctx, store.PriorityBackground, func(conn *sql.Conn) error {
		if !shadow && s.opts.Monitor != nil {
			if len(admittedIDs) > 0 {
				sources := make(map[int64][]string, len(admittedIDs))
				for _, id := range admittedIDs {
					sources[id] = []string{"discovery"}
				}
				if _, err := s.opts.Monitor.ApplyTx(ctx, conn, "game", admittedIDs, monitoring.Change{
					Sources: sources,
					AddOnly: true,
					Reason:  "自动发现清洗纳入",
				}); err != nil {
					return err
				}
			}
			if len(retireAutoIDs) > 0 {
				if _, err := s.opts.Monitor.ApplyTx(ctx, conn, "game", retireAutoIDs, monitoring.Change{
					Sources: map[int64][]string{},
					Managed: []string{"discovery", "board", "anticipated"},
					Reason:  "自动发现清洗淘汰",
				}); err != nil {
					return err
				}
			}
			if len(retireOwnedIDs) > 0 {
				if _, err := s.opts.Monitor.ApplyTx(ctx, conn, "game", retireOwnedIDs, monitoring.Change{
					Sources: map[int64][]string{},
					Managed: []string{"discovery", "board", "anticipated", "owned"},
					Reason:  "账号已拥有自动移出监控",
				}); err != nil {
					return err
				}
			}
		}

		for chunk := range slices.Chunk(rows, 1000) {
			values := make([][]any, 0, len(chunk))
			for _, row := range chunk {
				var cooldown any
				if row.res.Action == "retire" {
					cooldown = cooldownStr
				}
				values = append(values, []any{row.in.AppID, row.res.NextStage, row.res.Score, row.res.NextStreak, row.res.Reason, cooldown})
			}
			raw, err := json.Marshal(values)
			if err != nil {
				return err
			}
			query := `INSERT INTO discovery_candidates(appid, stage, score, sources_json, source_hits, low_score_streak, reason, first_seen_at, last_seen_at, last_evaluated_at, cooldown_until, updated_at)
 SELECT value->>0,value->>1,value->>2,'[]',0,value->>3,value->>4,?2,?2,?2,value->>5,?2 FROM json_each(?1) WHERE true
 ON CONFLICT(appid) DO UPDATE SET stage=excluded.stage,score=excluded.score,low_score_streak=excluded.low_score_streak,
 reason=excluded.reason,last_evaluated_at=excluded.last_evaluated_at,
 cooldown_until=coalesce(excluded.cooldown_until,discovery_candidates.cooldown_until),updated_at=excluded.updated_at`
			if shadow {
				query = `UPDATE discovery_candidates AS c SET score=j.value->>2,reason=j.value->>4,last_evaluated_at=?2,updated_at=?2
 FROM json_each(?1) j WHERE c.appid=j.value->>0`
			}
			if _, err = conn.ExecContext(ctx, query, string(raw), nowStr); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return report, err
	}

	if err := saveLastClean(ctx, s.gate, report, now); err != nil {
		s.opts.Log("发现清洗报告落盘失败：%v", err)
	}
	if s.opts.Bus != nil {
		s.opts.Bus.Publish("discovery.cleaned",
			events.KV{Key: "shadowMode", Val: report.ShadowMode},
			events.KV{Key: "admitted", Val: report.Admitted},
			events.KV{Key: "observing", Val: report.Observing},
			events.KV{Key: "retired", Val: report.Retired},
		)
	}
	if !shadow && len(admittedIDs) > 0 && s.opts.OnAdmitted != nil {
		s.opts.OnAdmitted(ctx, admittedIDs)
	}
	s.opts.Log("发现清洗完成 │ 影子=%t，采样=%d，探针=%d，评估=%d，准入=%d，观察=%d，淘汰=%d（已拥有=%d）",
		report.ShadowMode, report.Sampled, report.Probed, report.Evaluated, report.Admitted, report.Observing, report.Retired, report.OwnedRetired)
	return report, nil
}

// 精品资格按准入条件判断，不受观察席位数量影响。
func (s *Service) QualityIDs(ctx context.Context) ([]int64, error) {
	cfg, err := s.Config(ctx)
	if err != nil || !cfg.Enabled || cfg.ShadowMode {
		return nil, err
	}
	inputs, err := s.loadEvaluationInputs(ctx)
	if err != nil {
		return nil, err
	}
	now := s.now()
	ids := []int64{}
	for _, in := range inputs {
		if in.Protected || in.GameType != "GAME" || in.FreeGame || in.Removed || in.PositiveRate == nil {
			continue
		}
		in.InAutoPool = false
		if Evaluate(in, cfg, now).Action == "admit" {
			ids = append(ids, in.AppID)
		}
	}
	return ids, nil
}

func (s *Service) loadEvaluationInputs(ctx context.Context) ([]CandidateInput, error) {
	rows, err := s.db.QueryContext(ctx, `
WITH universe AS (
	SELECT appid FROM discovery_candidates
 UNION
 SELECT appid FROM games WHERE type='GAME' AND removed_at IS NULL AND free_kind IS NULL AND COALESCE(is_imported,0)=0
 UNION
	SELECT target_id AS appid FROM monitor_sources
	WHERE target_type='game' AND active=1 AND source IN ('discovery','board','anticipated','owned')
)
SELECT u.appid,
       COALESCE(g.name, 'AppID_' || u.appid),
       COALESCE(g.type, ''),
       g.release_date,
       g.positive_rate,
       g.metacritic_score, g.metacritic_user_score, g.opencritic_score,
       COALESCE(g.review_count, 0),
       COALESCE(g.is_adult, 0),
       g.removed_at IS NOT NULL,
       COALESCE(g.free_kind, '') = 'f2p',
       COALESCE((SELECT MAX(p.discount_percent) FROM game_current_prices p WHERE p.appid=u.appid AND p.price_status='ok'), 0),
       g.appid IS NOT NULL AND g.updated_at IS NOT NULL,
       COALESCE(c.stage, 'discovered'),
       COALESCE(c.sources_json, '[]'),
       COALESCE(c.source_hits, 0),
       c.best_rank,
       COALESCE(c.low_score_streak, 0),
       COALESCE(c.cooldown_until, ''),
       EXISTS(SELECT 1 FROM wishlist_items w WHERE w.appid=u.appid AND w.active=1 AND w.owned=1),
       EXISTS(SELECT 1 FROM monitor_sources s WHERE s.target_type='game' AND s.target_id=u.appid AND s.active=1 AND s.source IN ('favorite','manual','family_wishlist','import')),
       EXISTS(SELECT 1 FROM monitor_exclusions e WHERE e.target_type='game' AND e.target_id=u.appid AND e.active=1),
       EXISTS(SELECT 1 FROM monitor_sources s WHERE s.target_type='game' AND s.target_id=u.appid AND s.active=1 AND s.source IN ('discovery','board','anticipated','owned'))
FROM universe u
LEFT JOIN games g ON g.appid = u.appid
LEFT JOIN discovery_candidates c ON c.appid = u.appid WHERE NOT EXISTS(SELECT 1 FROM catalog_removals cr WHERE cr.appid=u.appid)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	now := s.now()
	inputs := make([]CandidateInput, 0)
	ids := make([]int64, 0)
	for rows.Next() {
		var in CandidateInput
		var relDate sql.NullString
		var posRate sql.NullInt64
		var isAdult, removed, isFree, hasMeta, owned, protected, excluded, inAuto int
		var rawSrc, cooldownRaw string
		var bestRank sql.NullInt64
		if err := rows.Scan(
			&in.AppID, &in.Name, &in.GameType, &relDate, &posRate, &in.Metacritic, &in.MetacriticUser, &in.OpenCritic, &in.ReviewCount,
			&isAdult, &removed, &isFree, &in.BestDiscountPct, &hasMeta,
			&in.CurrentStage, &rawSrc, &in.SourceHits, &bestRank, &in.LowScoreStreak, &cooldownRaw,
			&owned, &protected, &excluded, &inAuto,
		); err != nil {
			return nil, err
		}
		if relDate.Valid {
			v := relDate.String
			in.ReleaseDate = &v
		}
		if posRate.Valid {
			v := posRate.Int64
			in.PositiveRate = &v
		}
		if bestRank.Valid {
			v := int(bestRank.Int64)
			in.BestRank = &v
		}
		in.IsAdult = isAdult != 0
		in.Removed = removed != 0
		in.FreeGame = isFree != 0
		in.HasMetadata = hasMeta != 0
		in.Owned = owned != 0
		in.Protected = protected != 0
		in.Excluded = excluded != 0
		in.InAutoPool = inAuto != 0
		if t, ok := parseTime(cooldownRaw); ok && t.After(now) {
			in.InCooldown = true
		}
		_ = json.Unmarshal([]byte(rawSrc), &in.Sources)
		if in.Sources == nil {
			in.Sources = []string{}
		}
		inputs = append(inputs, in)
		ids = append(ids, in.AppID)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return inputs, nil
	}

	tagMap, err := s.loadGameTags(ctx, ids)
	if err != nil {
		return nil, err
	}
	for i := range inputs {
		inputs[i].TagIDs = tagMap[inputs[i].AppID]
	}
	return inputs, nil
}

func (s *Service) loadGameTags(ctx context.Context, ids []int64) (map[int64][]int64, error) {
	out := make(map[int64][]int64, len(ids))
	raw, _ := json.Marshal(ids)
	rows, err := s.db.QueryContext(ctx,
		`SELECT appid, tagid FROM game_tags WHERE appid IN (SELECT CAST(value AS INTEGER) FROM json_each(?))`,
		string(raw))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var appid, tagid int64
		if err := rows.Scan(&appid, &tagid); err != nil {
			return nil, err
		}
		out[appid] = append(out[appid], tagid)
	}
	return out, rows.Err()
}

func previewItem(in CandidateInput, res EvalResult) CleanPreviewItem {
	return CleanPreviewItem{
		AppID:        in.AppID,
		Name:         in.Name,
		Score:        res.Score,
		Stage:        res.NextStage,
		Action:       res.Action,
		Reason:       res.Reason,
		Sources:      in.Sources,
		ReviewCount:  in.ReviewCount,
		PositiveRate: in.PositiveRate,
		Owned:        in.Owned,
	}
}

// NeedsColdBootstrap 判断当前是否处于无监控、无账号与无周期的空白池状态；
// games 目录行不计入——随包种子导入的目录不构成任何监控池行为，否则冷自举在有种子安装形态下永不触发。
func (s *Service) NeedsColdBootstrap(ctx context.Context) (bool, error) {
	var count int
	if err := s.db.QueryRowContext(ctx, `
SELECT (SELECT COUNT(*) FROM monitor_targets)
     + (SELECT COUNT(*) FROM tracked_accounts)
     + (SELECT COUNT(*) FROM price_cycles WHERE COALESCE(units_expected, 0) > 0)`).Scan(&count); err != nil {
		return false, err
	}
	if count > 0 {
		return false, nil
	}
	var cfgRaw string
	err := s.db.QueryRowContext(ctx, `SELECT value_json FROM app_settings WHERE key=?`, ConfigKey).Scan(&cfgRaw)
	if errors.Is(err, sql.ErrNoRows) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	cfg := DefaultConfig()
	if json.Unmarshal([]byte(cfgRaw), &cfg) != nil {
		return false, nil
	}
	return cfg.Enabled && !cfg.ShadowMode, nil
}

// BootstrapBlank 仅在纯空白库首次自举时启用主动发现并落盘首批监控队列。
func (s *Service) BootstrapBlank(ctx context.Context) (CleanReport, error) {
	need, err := s.NeedsColdBootstrap(ctx)
	if err != nil || !need {
		return CleanReport{}, err
	}
	var hasCfg bool
	if err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM app_settings WHERE key=?)`, ConfigKey).Scan(&hasCfg); err != nil {
		return CleanReport{}, err
	}
	if !hasCfg {
		cfg := DefaultConfig()
		cfg.ShadowMode = false
		if _, err := s.SaveConfig(ctx, cfg); err != nil {
			return CleanReport{}, err
		}
		s.opts.Log("检测到纯空白环境（无种子库与账号），已自动启用自主发现并启动首次队列自举")
	}
	return s.Clean(ctx, CleanOptions{Sample: true, Probe: true})
}

func (s *Service) scheduleDelay(custom, fallback time.Duration) time.Duration {
	if custom > 0 {
		return custom
	}
	return fallback
}

func (s *Service) RegisterSchedules(ctx context.Context, clock *sched.Scheduler) error {
	var trigger sched.Trigger = sched.DailyTrigger{Hour: 4, Minute: 15}
	if s.opts.LoopInterval > 0 {
		trigger = sched.IntervalTrigger{Start: s.now().Add(s.opts.LoopInterval), Period: s.opts.LoopInterval}
	}
	retryAttempt := 0
	var retryMu sync.Mutex
	err := clock.Register(CleanJob, trigger, func(rc *sched.RunCtx) {
		var report CleanReport
		var coldBootstrap bool
		body := func() (map[string]any, error) {
			cfg, err := LoadConfig(ctx, s.db)
			if err != nil {
				return nil, err
			}
			if !cfg.Enabled {
				return map[string]any{"skipped": "自动发现与清洗已关闭"}, nil
			}
			cold, err := s.NeedsColdBootstrap(ctx)
			if err != nil {
				return nil, err
			}
			coldBootstrap = cold
			if cold {
				report, err = s.BootstrapBlank(ctx)
			} else {
				report, err = s.Clean(ctx, CleanOptions{Sample: true, Probe: true})
			}
			if err != nil {
				return nil, err
			}
			return map[string]any{
				"shadowMode":   report.ShadowMode,
				"sampled":      report.Sampled,
				"probed":       report.Probed,
				"evaluated":    report.Evaluated,
				"admitted":     report.Admitted,
				"observing":    report.Observing,
				"retired":      report.Retired,
				"ownedRetired": report.OwnedRetired,
				"sourceErrors": len(report.SourceErrors),
			}, nil
		}
		var err error
		if s.opts.Recorder != nil {
			_, err = s.opts.Recorder.Run(ctx, CleanJob, body)
		} else {
			_, err = body()
		}
		if err != nil && ctx.Err() == nil {
			s.opts.Log("自动发现定时清洗未完成：%v", err)
		}
		retryMu.Lock()
		defer retryMu.Unlock()
		if coldBootstrap && (err != nil || (report.Sampled == 0 || (report.Admitted+report.Observing == 0 && report.AutoPoolSize == 0))) {
			base := s.scheduleDelay(s.opts.RetryDelay, defaultRetryDelay)
			backoff := base << min(retryAttempt, 4)
			if backoff > maxBootstrapBackoff && s.opts.RetryDelay == 0 {
				backoff = maxBootstrapBackoff
			}
			retryAttempt++
			nextAt := rc.Now().Add(backoff)
			rc.SetNext(nextAt)
			s.opts.Log("首次发现暂未形成有效队列，已安排退避重试 │ 等待=%s", backoff)
			return
		}
		retryAttempt = 0
		if coldBootstrap && s.opts.OnBootstrapReady != nil {
			s.opts.OnBootstrapReady(ctx)
		}
	}, sched.WithMisfireUnlimited())
	if err != nil {
		return err
	}
	cold, err := s.NeedsColdBootstrap(ctx)
	if err == nil && cold {
		delay := s.scheduleDelay(s.opts.ColdStartDelay, defaultColdStartDelay)
		return clock.SetNext(CleanJob, s.now().Add(delay))
	}
	return nil
}

func (s *Service) Close(ctx context.Context) error {
	s.mu.Lock()
	s.closing = true
	s.mu.Unlock()
	done := make(chan struct{})
	go func() {
		s.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
