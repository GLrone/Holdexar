package discovery

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"holdexar/server-go/internal/monitoring"
	"holdexar/server-go/internal/store"
	"holdexar/server-go/internal/timeutil"
)

type CandidateItem struct {
	AppID           int64    `json:"appid"`
	Name            string   `json:"name"`
	NameEn          string   `json:"nameEn"`
	HeaderImage     string   `json:"headerImage"`
	Type            string   `json:"type"`
	Stage           string   `json:"stage"`
	Score           float64  `json:"score"`
	Sources         []string `json:"sources"`
	SourceHits      int      `json:"sourceHits"`
	BestRank        *int     `json:"bestRank"`
	LowScoreStreak  int      `json:"lowScoreStreak"`
	Reason          string   `json:"reason"`
	ReviewCount     int64    `json:"reviewCount"`
	PositiveRate    *int64   `json:"positiveRate"`
	ReleaseDate     string   `json:"releaseDate"`
	Owned           bool     `json:"owned"`
	MonitorState    string   `json:"monitorState"`
	FirstSeenAt     string   `json:"firstSeenAt"`
	LastSeenAt      string   `json:"lastSeenAt"`
	LastProbedAt    string   `json:"lastProbedAt"`
	LastEvaluatedAt string   `json:"lastEvaluatedAt"`
	CooldownUntil   string   `json:"cooldownUntil"`
}

type TagOption struct {
	TagID   int64  `json:"tagId"`
	Name    string `json:"name"`
	NameEn  string `json:"nameEn"`
	Popular int    `json:"gamesCount"`
}

type StatsResult struct {
	RatingTotal     int `json:"ratingTotal"`
	RatingChecked   int `json:"ratingChecked"`
	RatingAvailable int `json:"ratingAvailable"`
	UpcomingRemoved int `json:"upcomingRemoved"`

	Enabled      bool           `json:"enabled"`
	ShadowMode   bool           `json:"shadowMode"`
	Running      bool           `json:"running"`
	MaxAutoPool  int            `json:"maxAutoPool"`
	AutoPoolSize int            `json:"autoPoolSize"`
	Stages       map[string]int `json:"stages"`
	Total        int            `json:"total"`
	LastClean    *CleanReport   `json:"lastClean"`
}

func (s *Service) RecordHits(ctx context.Context, source string, appids []int64) error {
	source = strings.TrimSpace(source)
	if source == "" || len(appids) == 0 {
		return nil
	}
	ordered := make([]int64, 0, len(appids))
	seen := make(map[int64]bool, len(appids))
	for _, id := range appids {
		if id > 0 && !seen[id] {
			seen[id] = true
			ordered = append(ordered, id)
		}
	}
	if len(ordered) == 0 {
		return nil
	}
	now := s.now().Format("2006-01-02 15:04:05.000000")
	return s.gate.WithWrite(ctx, store.PriorityBackground, func(conn *sql.Conn) error {
		existing := map[int64][]string{}
		rawIDs, _ := json.Marshal(ordered)
		rows, err := conn.QueryContext(ctx,
			`SELECT appid, sources_json FROM discovery_candidates WHERE appid IN (SELECT CAST(value AS INTEGER) FROM json_each(?))`,
			string(rawIDs))
		if err != nil {
			return err
		}
		for rows.Next() {
			var id int64
			var raw string
			if err := rows.Scan(&id, &raw); err != nil {
				rows.Close()
				return err
			}
			var srcs []string
			_ = json.Unmarshal([]byte(raw), &srcs)
			existing[id] = srcs
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		rows.Close()

		for idx, id := range ordered {
			rank := idx + 1
			srcs := existing[id]
			if !slices.Contains(srcs, source) {
				srcs = append(srcs, source)
				slices.Sort(srcs)
			}
			rawSrc, _ := json.Marshal(srcs)
			_, err := conn.ExecContext(ctx, `
INSERT INTO discovery_candidates(appid, stage, score, sources_json, source_hits, best_rank, low_score_streak, first_seen_at, last_seen_at, updated_at)
VALUES(?, ?, 0, ?, 1, ?, 0, ?, ?, ?)
ON CONFLICT(appid) DO UPDATE SET
	sources_json = excluded.sources_json,
	source_hits = discovery_candidates.source_hits + 1,
	best_rank = CASE WHEN discovery_candidates.best_rank IS NULL OR excluded.best_rank < discovery_candidates.best_rank THEN excluded.best_rank ELSE discovery_candidates.best_rank END,
	last_seen_at = excluded.last_seen_at,
	updated_at = excluded.updated_at`,
				id, StageDiscovered, string(rawSrc), rank, now, now, now)
			if err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *Service) ListCandidates(ctx context.Context, stage, query string, limit, offset int) ([]CandidateItem, int, error) {
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	if offset < 0 {
		offset = 0
	}
	where := []string{"c.appid NOT IN (SELECT appid FROM catalog_removals)"}
	args := []any{}
	if st := strings.TrimSpace(stage); st != "" && st != "all" {
		where = append(where, "c.stage = ?")
		args = append(args, st)
	}
	if q := strings.TrimSpace(query); q != "" {
		like := "%" + q + "%"
		where = append(where, `(CAST(c.appid AS TEXT) = ? OR COALESCE(g.name,'') LIKE ? OR COALESCE(g.name_en,'') LIKE ? OR COALESCE(c.reason,'') LIKE ?
			OR g.name_cn LIKE ? OR c.appid IN (SELECT rowid FROM games_name_fts WHERE games_name_fts MATCH ?))`)
		args = append(args, q, like, like, like, like, store.NameKeyMatch(q))
	}
	clause := strings.Join(where, " AND ")

	var total int
	if err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM discovery_candidates c LEFT JOIN games g ON g.appid = c.appid WHERE `+clause,
		args...).Scan(&total); err != nil {
		return nil, 0, err
	}

	listArgs := append(append([]any{}, args...), limit, offset)
	rows, err := s.db.QueryContext(ctx, `
SELECT c.appid,
       COALESCE(g.name, 'AppID_' || c.appid),
       COALESCE(g.name_en, ''),
       COALESCE(g.header_image, ''),
       COALESCE(g.type, ''),
       c.stage,
       c.score,
       c.sources_json,
       c.source_hits,
       c.best_rank,
       c.low_score_streak,
       COALESCE(c.reason, ''),
       COALESCE(g.review_count, 0),
       g.positive_rate,
       COALESCE(g.release_date, ''),
       EXISTS(SELECT 1 FROM wishlist_items w WHERE w.appid = c.appid AND w.active = 1 AND w.owned = 1) AS owned,
       COALESCE((SELECT `+monitoring.StateExpression+` FROM monitor_targets t WHERE t.target_type='game' AND t.target_id=c.appid), '') AS monitor_state,
       CAST(c.first_seen_at AS TEXT),
       CAST(c.last_seen_at AS TEXT),
       COALESCE(c.last_probed_at, ''),
       COALESCE(c.last_evaluated_at, ''),
       COALESCE(c.cooldown_until, '')
FROM discovery_candidates c
LEFT JOIN games g ON g.appid = c.appid
WHERE `+clause+`
ORDER BY c.score DESC, c.last_seen_at DESC, c.appid ASC
LIMIT ? OFFSET ?`, listArgs...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	items := make([]CandidateItem, 0)
	for rows.Next() {
		var item CandidateItem
		var rawSrc string
		var bestRank sql.NullInt64
		var posRate sql.NullInt64
		var ownedInt int
		if err := rows.Scan(
			&item.AppID, &item.Name, &item.NameEn, &item.HeaderImage, &item.Type,
			&item.Stage, &item.Score, &rawSrc, &item.SourceHits, &bestRank,
			&item.LowScoreStreak, &item.Reason, &item.ReviewCount, &posRate,
			&item.ReleaseDate, &ownedInt, &item.MonitorState,
			&item.FirstSeenAt, &item.LastSeenAt, &item.LastProbedAt, &item.LastEvaluatedAt, &item.CooldownUntil,
		); err != nil {
			return nil, 0, err
		}
		if bestRank.Valid {
			v := int(bestRank.Int64)
			item.BestRank = &v
		}
		if posRate.Valid {
			v := posRate.Int64
			item.PositiveRate = &v
		}
		item.Owned = ownedInt != 0
		_ = json.Unmarshal([]byte(rawSrc), &item.Sources)
		if item.Sources == nil {
			item.Sources = []string{}
		}
		items = append(items, item)
	}
	return items, total, rows.Err()
}

func (s *Service) Stats(ctx context.Context) (StatsResult, error) {
	cfg, err := LoadConfig(ctx, s.db)
	if err != nil {
		return StatsResult{}, err
	}
	last, err := LoadLastClean(ctx, s.db)
	if err != nil {
		return StatsResult{}, err
	}
	stages := map[string]int{
		StageDiscovered: 0,
		StageObserving:  0,
		StageAdmitted:   0,
		StageRetired:    0,
		StagePinned:     0,
		StageBlocked:    0,
	}
	rows, err := s.db.QueryContext(ctx, `SELECT stage, COUNT(*) FROM discovery_candidates WHERE appid NOT IN (SELECT appid FROM catalog_removals) GROUP BY stage`)
	if err != nil {
		return StatsResult{}, err
	}
	total := 0
	for rows.Next() {
		var stage string
		var count int
		if err := rows.Scan(&stage, &count); err != nil {
			rows.Close()
			return StatsResult{}, err
		}
		stages[stage] = count
		total += count
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return StatsResult{}, err
	}
	rows.Close()

	var autoPool int
	err = s.db.QueryRowContext(ctx, `
SELECT COUNT(DISTINCT s.target_id)
FROM monitor_sources s
WHERE s.target_type='game' AND s.active=1 AND s.source IN ('discovery','board','anticipated')
  AND NOT EXISTS(SELECT 1 FROM monitor_exclusions e WHERE e.target_type='game' AND e.target_id=s.target_id AND e.active=1)`).Scan(&autoPool)
	if err != nil {
		return StatsResult{}, err
	}

	var totalGames, checked, available, removed int
	err = s.db.QueryRowContext(ctx, `SELECT count(*),count(ratings_updated_at),count(coalesce(metacritic_score,metacritic_user_score,opencritic_score)),
 (SELECT count(*) FROM catalog_removals WHERE reason IN (?,?)) FROM games WHERE type='GAME' AND removed_at IS NULL AND COALESCE(is_imported,0)=0 AND appid NOT IN (SELECT appid FROM catalog_removals)`, upcomingReason, legacyUpcomingReason).Scan(&totalGames, &checked, &available, &removed)
	if err != nil {
		return StatsResult{}, err
	}
	s.mu.Lock()
	running := s.running
	s.mu.Unlock()
	return StatsResult{
		RatingTotal: totalGames, RatingChecked: checked, RatingAvailable: available, UpcomingRemoved: removed,
		Enabled:      cfg.Enabled,
		ShadowMode:   cfg.ShadowMode,
		Running:      running,
		MaxAutoPool:  cfg.MaxAutoPool,
		AutoPoolSize: autoPool,
		Stages:       stages,
		Total:        total,
		LastClean:    last,
	}, nil
}

func (s *Service) ListTags(ctx context.Context, query string, limit int) ([]TagOption, error) {
	if limit <= 0 {
		limit = 60
	}
	if limit > 200 {
		limit = 200
	}
	args := []any{}
	where := "1=1"
	if q := strings.TrimSpace(query); q != "" {
		like := "%" + q + "%"
		where = "(COALESCE(t.name_zh,'') LIKE ? OR COALESCE(t.name_en,'') LIKE ? OR CAST(t.tagid AS TEXT) = ?)"
		args = append(args, like, like, q)
	}
	args = append(args, limit)
	rows, err := s.db.QueryContext(ctx, `
SELECT t.tagid, COALESCE(NULLIF(t.name_zh,''), NULLIF(t.name_en,''), CAST(t.tagid AS TEXT)), COALESCE(t.name_en, ''),
       COUNT(gt.appid) AS games_count
FROM tags t
LEFT JOIN game_tags gt ON gt.tagid = t.tagid
WHERE `+where+`
GROUP BY t.tagid, t.name_zh, t.name_en
ORDER BY games_count DESC, t.tagid ASC
LIMIT ?`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]TagOption, 0)
	for rows.Next() {
		var item TagOption
		if err := rows.Scan(&item.TagID, &item.Name, &item.NameEn, &item.Popular); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (s *Service) Pin(ctx context.Context, appid int64) (string, error) {
	now := s.now().Format("2006-01-02 15:04:05.000000")
	off := false
	var monitorState string
	err := s.gate.WithWrite(ctx, store.PriorityInteractive, func(conn *sql.Conn) error {
		states, err := s.opts.Monitor.ApplyTx(ctx, conn, "game", []int64{appid}, monitoring.Change{
			Sources:  map[int64][]string{appid: {"manual"}},
			AddOnly:  true,
			Excluded: &off,
			Reason:   "用户手动固定保留",
		})
		if err != nil {
			return err
		}
		monitorState = states[appid]
		_, err = conn.ExecContext(ctx, `
INSERT INTO discovery_candidates(appid, stage, score, sources_json, source_hits, low_score_streak, reason, first_seen_at, last_seen_at, updated_at)
VALUES(?, ?, 1.0, '["manual"]', 1, 0, '用户手动固定保留', ?, ?, ?)
ON CONFLICT(appid) DO UPDATE SET stage=?, low_score_streak=0, reason='用户手动固定保留', cooldown_until=NULL, updated_at=?`,
			appid, StagePinned, now, now, now, StagePinned, now)
		return err
	})
	return monitorState, err
}

func (s *Service) Block(ctx context.Context, appid int64, reason string) (string, error) {
	now := s.now().Format("2006-01-02 15:04:05.000000")
	if strings.TrimSpace(reason) == "" {
		reason = "用户手动屏蔽自动发现"
	}
	on := true
	var monitorState string
	err := s.gate.WithWrite(ctx, store.PriorityInteractive, func(conn *sql.Conn) error {
		states, err := s.opts.Monitor.ApplyTx(ctx, conn, "game", []int64{appid}, monitoring.Change{
			Sources:  map[int64][]string{},
			Managed:  []string{"discovery", "board", "anticipated"},
			Excluded: &on,
			Reason:   reason,
		})
		if err != nil {
			return err
		}
		monitorState = states[appid]
		_, err = conn.ExecContext(ctx, `
INSERT INTO discovery_candidates(appid, stage, score, sources_json, source_hits, low_score_streak, reason, first_seen_at, last_seen_at, updated_at)
VALUES(?, ?, 0, '[]', 0, 0, ?, ?, ?, ?)
ON CONFLICT(appid) DO UPDATE SET stage=?, reason=?, cooldown_until=NULL, updated_at=?`,
			appid, StageBlocked, reason, now, now, now, StageBlocked, reason, now)
		return err
	})
	return monitorState, err
}

func (s *Service) Restore(ctx context.Context, appid int64) (string, error) {
	now := s.now().Format("2006-01-02 15:04:05.000000")
	off := false
	var monitorState string
	err := s.gate.WithWrite(ctx, store.PriorityInteractive, func(conn *sql.Conn) error {
		states, err := s.opts.Monitor.ApplyTx(ctx, conn, "game", []int64{appid}, monitoring.Change{
			Excluded: &off,
		})
		if err != nil {
			return err
		}
		monitorState = states[appid]
		_, err = conn.ExecContext(ctx, `
UPDATE discovery_candidates
SET stage=?, low_score_streak=0, cooldown_until=NULL, reason='已恢复候选，等待下轮评估', updated_at=?
WHERE appid=?`, StageDiscovered, now, appid)
		return err
	})
	return monitorState, err
}

func parseTime(raw string) (time.Time, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}, false
	}
	for _, layout := range []string{"2006-01-02 15:04:05.999999999", "2006-01-02 15:04:05", "2006-01-02T15:04:05.999999999", time.RFC3339Nano} {
		if t, err := time.ParseInLocation(layout, raw, timeutil.Beijing); err == nil {
			return t.In(timeutil.Beijing), true
		}
	}
	return time.Time{}, false
}
