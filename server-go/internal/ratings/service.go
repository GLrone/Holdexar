package ratings

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"holdexar/server-go/internal/crawler"
	"holdexar/server-go/internal/discovery"
	"holdexar/server-go/internal/netenv"
	"holdexar/server-go/internal/occupancy"
	"holdexar/server-go/internal/steamhttp"
	"holdexar/server-go/internal/store"
	"holdexar/server-go/internal/timeutil"
)

const (
	DefaultDetailsURL   = "https://store.steampowered.com/api/appdetails"
	DefaultAugmentedURL = "https://api.augmentedsteam.com"
	DefaultPerCycle     = -1

	DefaultBudget = 0

	requestTimeout        = 12 * time.Second
	augmentedWindow          = 300 * time.Second
	augmentedMaxPerWindow    = 120
	flushEvery               = crawler.MaxWorkers
	maxConsecutiveFailBatch  = 2
)

// DetailsURL 与 AugmentedURL 为默认上游地址，可被测试统一指向本地模拟上游。
var (
	DetailsURL   = DefaultDetailsURL
	AugmentedURL = DefaultAugmentedURL
)

type Summary struct {
	CycleID  int64 `json:"cycleId"`
	Selected int   `json:"selected"`
	Checked  int   `json:"checked"`
	Partial  int   `json:"partial"`
	Failed   int   `json:"failed"`
	Skipped  int   `json:"skipped"`
}

// Service 从 Augmented Steam 与 Steam appdetails 拉取 Metacritic 媒体分、Metacritic 用户分与 OpenCritic 分。
type Service struct {
	DB    *sql.DB
	Gate  *store.WriteGate
	Now   func() time.Time
	Logf           func(string, ...any)
	Proxy          func(context.Context) (string, error)
	NetworkBlocked func(context.Context) bool

	DetailsURL   string
	AugmentedURL string
	PerCycle     int

	Budget time.Duration

	mu      sync.Mutex
	running chan struct{}

	clientsMu    sync.Mutex
	steamClient  *steamhttp.Client
	augClient    *steamhttp.Client
	proxyClients map[string]*steamhttp.Client
}

func NewService(db *sql.DB, gate *store.WriteGate) *Service {
	return &Service{
		DB:       db,
		Gate:     gate,
		Now:      timeutil.Now,
		Logf:     func(string, ...any) {},
		PerCycle: DefaultPerCycle,

		Budget:      DefaultBudget,
		steamClient: steamhttp.New(steamhttp.Config{Timeout: requestTimeout}),
		augClient: steamhttp.New(steamhttp.Config{
			Timeout:    requestTimeout,
			RateLimits: crawler.NewExitRateLimits(nil, augmentedMaxPerWindow, augmentedWindow, crawler.NewRateLimiter(augmentedMaxPerWindow, augmentedWindow)),
			Breakers:   crawler.NewExitBreakers(nil, crawler.NewBreaker429()),
			Phantom:    noPhantom,
		}),
		proxyClients: map[string]*steamhttp.Client{},
	}
}

func noPhantom([]byte, string) (any, bool) { return nil, false }

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now().In(timeutil.Beijing)
	}
	return timeutil.Now()
}

func (s *Service) begin(ctx context.Context) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.running != nil || ctx.Err() != nil {
		return false
	}
	s.running = make(chan struct{})
	return true
}

func (s *Service) Close(ctx context.Context) error {
	s.mu.Lock()
	done := s.running
	s.mu.Unlock()
	if done == nil {
		return nil
	}
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// 启动补缺和价格周期共用一次在途刷新。
func (s *Service) Start(ctx context.Context, cycleID int64) {
	if !s.begin(ctx) {
		return
	}
	go func() {
		if _, err := s.refresh(ctx, cycleID); err != nil && ctx.Err() == nil {
			s.Logf("评分更新未完成：%v", err)
		}
	}()
}

func (s *Service) RefreshCycle(ctx context.Context, cycleID int64) (Summary, error) {
	if s == nil || s.DB == nil {
		return Summary{}, errors.New("评分服务未初始化")
	}
	if !s.begin(ctx) {
		return Summary{CycleID: cycleID}, ctx.Err()
	}
	return s.refresh(ctx, cycleID)
}

func (s *Service) refresh(ctx context.Context, cycleID int64) (Summary, error) {
	defer func() { s.mu.Lock(); close(s.running); s.running = nil; s.mu.Unlock() }()
	summary := Summary{CycleID: cycleID}
	if s.NetworkBlocked != nil && s.NetworkBlocked(ctx) {
		s.Logf("评分更新已暂停：%s", netenv.TakeoverReason)
		return summary, nil
	}
	if occupancy.CrawlerBusy() {
		s.Logf("评分更新已让位：当前正在执行价格采集")
		return summary, nil
	}
	ids, err := s.candidates(ctx, cycleID, s.now())
	if err != nil {
		return summary, err
	}
	summary.Selected = len(ids)
	if len(ids) == 0 {
		return summary, nil
	}
	s.Logf("评分更新开始 │ 周期=%d，候选=%d 款", cycleID, len(ids))
	work := ctx
	if s.Budget > 0 {
		var cancel context.CancelFunc
		work, cancel = context.WithTimeout(ctx, s.Budget)
		defer cancel()
	}
	type result struct {
		mc               metacriticOutcome
		aug              augmentedOutcome
		steamErr, augErr error
	}
	consecutiveFailedBatches := 0
	for batch := range slices.Chunk(ids, flushEvery) {
		if work.Err() != nil {
			break
		}
		if s.NetworkBlocked != nil && s.NetworkBlocked(work) {
			s.Logf("评分更新已暂停：%s", netenv.TakeoverReason)
			break
		}
		if occupancy.CrawlerBusy() {
			s.Logf("评分更新已让位：当前正在执行价格采集")
			break
		}
		cfg, err := discovery.LoadConfig(work, s.DB)
		if err != nil {
			return summary, err
		}
		if !cfg.RatingAuto {
			break
		}
		results := make([]result, len(batch))
		router := crawler.NewRouter()
		_ = router.Register("media", func(task *crawler.Context) error {
			i := task.Task.Body.(int)
			results[i].mc, results[i].steamErr = s.fetchMetacritic(work, batch[i])
			return results[i].steamErr
		})
		_ = router.Register("reviews", func(task *crawler.Context) error {
			i := task.Task.Body.(int)
			results[i].aug, results[i].augErr = s.fetchAugmented(work, batch[i])
			return results[i].augErr
		})
		tasks := make([]crawler.Task, 0, len(batch)*2)
		for i, id := range batch {
			for _, kind := range []string{"media", "reviews"} {
				tasks = append(tasks, crawler.Task{ID: kind + strconv.FormatInt(id, 10), Type: kind, Body: i})
			}
		}
		crawler.NewScheduler(router, crawler.WithWorkers(cfg.RatingWorkers)).Run(tasks)
		pending := make([]ratingUpdate, 0, len(batch))
		var firstErr error
		batchChecked, batchPartial, batchFailed := 0, 0, 0
		now := s.now()
		for i, res := range results {
			if firstErr == nil {
				firstErr = errors.Join(res.steamErr, res.augErr)
			}
			update, state := buildUpdate(batch[i], res.mc, res.aug, now)
			switch state {
			case stateChecked:
				summary.Checked++
				batchChecked++
			case statePartial:
				summary.Partial++
				batchPartial++
			default:
				if work.Err() == nil {
					summary.Failed++
					batchFailed++
				}
			}
			if update != nil {
				pending = append(pending, *update)
			}
		}
		if err := s.writeBatch(ctx, pending); err != nil {
			return summary, err
		}
		s.Logf("评分更新 │ 周期=%d，候选=%d，完成=%d，部分=%d，失败=%d，本批首错=%v", cycleID, summary.Selected, summary.Checked, summary.Partial, summary.Failed, firstErr)
		if batchChecked == 0 && batchPartial == 0 && batchFailed > 0 {
			consecutiveFailedBatches++
			if consecutiveFailedBatches >= maxConsecutiveFailBatch {
				s.Logf("评分更新连续 %d 批全部失败，已提前暂停本轮更新", consecutiveFailedBatches)
				break
			}
		} else {
			consecutiveFailedBatches = 0
		}
	}
	summary.Skipped = summary.Selected - summary.Checked - summary.Partial - summary.Failed
	return summary, ctx.Err()
}

func (s *Service) candidates(ctx context.Context, cycleID int64, now time.Time) ([]int64, error) {
	cfg, err := discovery.LoadConfig(ctx, s.DB)
	if err != nil || !cfg.RatingAuto {
		return nil, err
	}
	limit := s.PerCycle
	if limit <= 0 {
		limit = -1
	}
	// 从未完成双源检查的游戏优先；老游戏和明确无评分的游戏降低复查频率。
	rows, err := s.DB.QueryContext(ctx, `WITH current AS (
 SELECT CAST(j.value AS INTEGER) FROM price_cycles c,json_each(CASE WHEN json_valid(c.expected_json) THEN c.expected_json ELSE '{}' END,'$.appids') j
 WHERE c.id=?
 )
 SELECT appid FROM games WHERE type='GAME' AND removed_at IS NULL AND COALESCE(is_imported,0)=0
 AND appid NOT IN (SELECT appid FROM catalog_removals)
 AND (ratings_updated_at IS NULL OR ratings_updated_at < CASE
 WHEN metacritic_score IS NULL AND metacritic_user_score IS NULL AND opencritic_score IS NULL THEN ?
 WHEN date(release_date) <= ? THEN ? ELSE ? END)
 ORDER BY ratings_updated_at IS NOT NULL,
 (metacritic_score IS NULL AND metacritic_user_score IS NULL AND opencritic_score IS NULL AND ratings_updated_at IS NULL) DESC,
 appid IN (SELECT * FROM current) DESC,ratings_updated_at,appid LIMIT ?`,
		cycleID, timeutil.FormatMicro(now.AddDate(0, 0, -cfg.RatingEmptyDays)), now.AddDate(-cfg.RatingOldYears, 0, 0).Format(time.DateOnly), timeutil.FormatMicro(now.AddDate(0, 0, -cfg.RatingOldDays)), timeutil.FormatMicro(now.AddDate(0, 0, -cfg.RatingDays)), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func (s *Service) fetchMetacritic(ctx context.Context, appid int64) (metacriticOutcome, error) {
	base := s.DetailsURL
	if base == "" {
		base = DetailsURL
	}
	if base == "" {
		base = DefaultDetailsURL
	}
	sep := "?"
	if strings.Contains(base, "?") {
		sep = "&"
	}
	url := fmt.Sprintf("%s%sappids=%d&filters=metacritic&cc=us&l=english", base, sep, appid)
	_, body, err := s.steamClientFor(ctx).GetJSON(ctx, url, "", steamhttp.WithAppID(strconv.FormatInt(appid, 10)))
	if err != nil {
		return metacriticOutcome{}, err
	}
	out, err := parseAppDetails(body, appid)
	if err != nil {
		return metacriticOutcome{}, err
	}
	return out, nil
}

func (s *Service) fetchAugmented(ctx context.Context, appid int64) (augmentedOutcome, error) {
	base := strings.TrimRight(s.AugmentedURL, "/")
	if base == "" {
		base = strings.TrimRight(AugmentedURL, "/")
	}
	if base == "" {
		base = DefaultAugmentedURL
	}
	url := fmt.Sprintf("%s/app/%d/v2", base, appid)
	_, body, err := s.augmentedClientFor(ctx).GetJSON(ctx, url, "")
	if err != nil {
		return augmentedOutcome{}, err
	}
	out, err := parseAugmented(body)
	if err != nil {
		return augmentedOutcome{}, err
	}
	return out, nil
}

func (s *Service) steamClientFor(ctx context.Context) *steamhttp.Client {
	return s.clientFor(ctx, "steam", s.steamClient, func(proxy string) *steamhttp.Client {
		return steamhttp.New(steamhttp.Config{Timeout: requestTimeout, ProxyURL: proxy})
	})
}

func (s *Service) augmentedClientFor(ctx context.Context) *steamhttp.Client {
	return s.clientFor(ctx, "augmented", s.augClient, func(proxy string) *steamhttp.Client {
		return steamhttp.New(steamhttp.Config{
			Timeout:    requestTimeout,
			ProxyURL:   proxy,
			RateLimits: crawler.NewExitRateLimits(nil, augmentedMaxPerWindow, augmentedWindow, crawler.NewRateLimiter(augmentedMaxPerWindow, augmentedWindow)),
			Breakers:   crawler.NewExitBreakers(nil, crawler.NewBreaker429()),
			Phantom:    noPhantom,
		})
	})
}

func (s *Service) clientFor(ctx context.Context, kind string, fallback *steamhttp.Client, build func(string) *steamhttp.Client) *steamhttp.Client {
	if fallback == nil {
		fallback = steamhttp.New(steamhttp.Config{Timeout: requestTimeout})
	}
	if s.Proxy == nil {
		return fallback
	}
	proxyURL, err := s.Proxy(ctx)
	if err != nil || proxyURL == "" {
		return fallback
	}
	key := kind + "|" + proxyURL
	s.clientsMu.Lock()
	defer s.clientsMu.Unlock()
	if s.proxyClients == nil {
		s.proxyClients = map[string]*steamhttp.Client{}
	}
	if cl, ok := s.proxyClients[key]; ok {
		return cl
	}
	cl := build(proxyURL)
	s.proxyClients[key] = cl
	return cl
}

const (
	stateFailed = iota
	statePartial
	stateChecked
)

type ratingUpdate struct {
	query string
	args  []any
}

// buildUpdate 组装入库语句：两个来源都答复时写全量并推进刷新时间；仅一个来源答复时只写该来源字段，留待下轮重试另一来源。
func buildUpdate(appid int64, mc metacriticOutcome, aug augmentedOutcome, now time.Time) (*ratingUpdate, int) {
	switch {
	case mc.Answered && aug.Answered:
		muScore, muVerdict, muURL := scoreArgs(aug.MetaUser)
		ocScore, ocVerdict, ocURL := scoreArgs(aug.OpenCritic)
		stamp := timeutil.FormatMicro(now)
		if mc.Set {
			return &ratingUpdate{
				query: `UPDATE games SET metacritic_score=?,metacritic_url=?,metacritic_user_score=?,metacritic_user_verdict=?,metacritic_user_url=?,opencritic_score=?,opencritic_verdict=?,opencritic_url=?,ratings_updated_at=? WHERE appid=?`,
				args:  []any{nullScore(mc.Score), nullText(mc.URL), muScore, muVerdict, muURL, ocScore, ocVerdict, ocURL, stamp, appid},
			}, stateChecked
		}
		return &ratingUpdate{
			query: `UPDATE games SET metacritic_user_score=?,metacritic_user_verdict=?,metacritic_user_url=?,opencritic_score=?,opencritic_verdict=?,opencritic_url=?,ratings_updated_at=? WHERE appid=?`,
			args:  []any{muScore, muVerdict, muURL, ocScore, ocVerdict, ocURL, stamp, appid},
		}, stateChecked
	case mc.Answered:
		if !mc.Set {
			return nil, statePartial
		}
		return &ratingUpdate{
			query: `UPDATE games SET metacritic_score=?,metacritic_url=? WHERE appid=?`,
			args:  []any{nullScore(mc.Score), nullText(mc.URL), appid},
		}, statePartial
	case aug.Answered:
		muScore, muVerdict, muURL := scoreArgs(aug.MetaUser)
		ocScore, ocVerdict, ocURL := scoreArgs(aug.OpenCritic)
		return &ratingUpdate{
			query: `UPDATE games SET metacritic_user_score=?,metacritic_user_verdict=?,metacritic_user_url=?,opencritic_score=?,opencritic_verdict=?,opencritic_url=? WHERE appid=?`,
			args:  []any{muScore, muVerdict, muURL, ocScore, ocVerdict, ocURL, appid},
		}, statePartial
	default:
		return nil, stateFailed
	}
}

func (s *Service) writeBatch(ctx context.Context, batch []ratingUpdate) error {
	if len(batch) == 0 {
		return nil
	}
	if s.Gate == nil {
		return errors.New("缺少写闸")
	}
	return s.Gate.WithWrite(ctx, store.PriorityBackground, func(conn *sql.Conn) error {
		for _, update := range batch {
			if _, err := conn.ExecContext(ctx, update.query, update.args...); err != nil {
				return err
			}
		}
		return nil
	})
}

func scoreArgs(item *scoreItem) (any, any, any) {
	if item == nil {
		return nil, nil, nil
	}
	return item.Score, nullText(item.Verdict), nullText(item.URL)
}

func nullScore(score *int) any {
	if score == nil {
		return nil
	}
	return *score
}

func nullText(text string) any {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}
	return text
}
