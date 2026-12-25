package discovery

import (
	"context"
	"database/sql"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"time"

	"holdexar/server-go/internal/crawler"
	"holdexar/server-go/internal/monitoring"
	"holdexar/server-go/internal/steamhttp"
	"holdexar/server-go/internal/store"
	"holdexar/server-go/internal/storebrowse"
)

const upcomingReason = "未发行游戏社区成员低于入库门槛"
const legacyUpcomingReason = "未发行游戏社区成员不足1000人"
const protectedUpcoming = `EXISTS(SELECT 1 FROM wishlist_items w WHERE w.appid=g.appid AND (w.active=1 OR w.owned=1 OR w.wishlisted=1 OR w.manual=1))
 OR EXISTS(SELECT 1 FROM monitor_sources m WHERE m.target_type='game' AND m.target_id=g.appid AND m.active=1 AND m.source NOT IN ('discovery','board','anticipated'))
 OR EXISTS(SELECT 1 FROM discovery_candidates d WHERE d.appid=g.appid AND d.stage='pinned')`

func memberCount(body io.Reader) (int, error) {
	var doc struct {
		XMLName xml.Name `xml:"memberList"`
		Group   string   `xml:"groupID64"`
		Members *int     `xml:"memberCount"`
		Details *int     `xml:"groupDetails>memberCount"`
	}
	if err := xml.NewDecoder(io.LimitReader(body, 1<<20)).Decode(&doc); err != nil {
		return 0, err
	}
	if doc.Group == "" || doc.Members == nil || doc.Details == nil || *doc.Members < 0 || *doc.Details < 0 {
		return 0, fmt.Errorf("社区成员统计缺失")
	}
	return max(*doc.Members, *doc.Details), nil
}

func communitySize(ctx context.Context, client *http.Client, id int64) (int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("https://steamcommunity.com/games/%d/memberslistxml/?xml=1", id), nil)
	if err != nil {
		return 0, err
	}
	res, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return 0, fmt.Errorf("社区返回 HTTP %d", res.StatusCode)
	}
	return memberCount(res.Body)
}

type UpcomingReport struct{ Checked, Low, Unknown, Restored int }

func (s *Service) FilterUpcoming(ctx context.Context, all, apply bool, limit int) (UpcomingReport, error) {
	var report UpcomingReport
	cfg, err := s.Config(ctx)
	if err != nil || !cfg.UpcomingFilter {
		return report, err
	}
	hot := []int64{}
	if cfg.KeepTrending {
		hot, err = s.opts.Boards.GetStrict(ctx, "comingsoon")
		if err != nil || len(hot) == 0 {
			return report, fmt.Errorf("热门未发行榜不可用，保留原目录 (%v)", err)
		}
	}
	hotJSON, _ := json.Marshal(hot)
	now := s.now()
	rows, err := s.db.QueryContext(ctx, `SELECT g.appid FROM games g LEFT JOIN catalog_removals r ON r.appid=g.appid
 WHERE g.type='COMING_SOON' AND g.removed_at IS NULL AND COALESCE(g.is_imported,0)=0 AND (r.appid IS NULL OR r.reason IN (?,?))
 AND NOT (`+protectedUpcoming+`) AND g.appid NOT IN (SELECT value FROM json_each(?))
 AND (? OR g.appid%?=? OR g.created_at>=?) ORDER BY g.appid LIMIT ?`, upcomingReason, legacyUpcomingReason, string(hotJSON), all, cfg.UpcomingDays, (now.Unix()/86400)%int64(cfg.UpcomingDays), now.AddDate(0, 0, -1).Format(time.DateOnly), limit)
	if err != nil {
		return report, err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return report, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return report, err
	}
	if apply {
		err = s.gate.WithWrite(ctx, store.PriorityBackground, func(c *sql.Conn) error {
			res, e := c.ExecContext(ctx, `DELETE FROM catalog_removals WHERE reason IN (?,?) AND appid IN (SELECT g.appid FROM games g WHERE g.type='GAME' OR g.appid IN (SELECT value FROM json_each(?)) OR `+protectedUpcoming+`)`, upcomingReason, legacyUpcomingReason, string(hotJSON))
			if e == nil {
				n, _ := res.RowsAffected()
				report.Restored = int(n)
			}
			return e
		})
		if err != nil {
			return report, err
		}
	}
	client := steamhttp.New(steamhttp.Config{})
	community := &http.Client{Timeout: 15 * time.Second}
	for chunk := range slices.Chunk(ids, 500) {
		if err := ctx.Err(); err != nil {
			return report, err
		}
		var mu sync.Mutex
		var low, keep []int64
		router := crawler.NewRouter()
		_ = router.Register("community", func(task *crawler.Context) error {
			id := task.Task.Body.(int64)
			n, e := communitySize(ctx, community, id)
			if e != nil {
				return e
			}
			mu.Lock()
			defer mu.Unlock()
			if n < cfg.MinMembers {
				low = append(low, id)
			} else {
				keep = append(keep, id)
			}
			return nil
		})
		_ = router.Register("release", func(task *crawler.Context) error {
			batch, e := storebrowse.Fetch(ctx, client, task.Task.Body.([]int64), "us", "english", true, "direct")
			if e != nil {
				return e
			}
			for id, item := range batch.Items {
				if !storebrowse.IsVisible(item) || id <= 0 {
					continue
				}
				if storebrowse.ComingSoon(item) && storebrowse.GameType(item) == "GAME" {
					task.Enqueue(crawler.Task{Type: "community", ID: strconv.FormatInt(id, 10), Body: id})
				} else if !storebrowse.ComingSoon(item) {
					mu.Lock()
					keep = append(keep, id)
					mu.Unlock()
				}
			}
			return nil
		})
		var tasks []crawler.Task
		for i, batch := range storebrowse.PlanBatches(chunk, "us", "english", true, 300) {
			tasks = append(tasks, crawler.Task{Type: "release", ID: fmt.Sprintf("store-%d", i), Body: batch})
		}
		crawler.NewScheduler(router, crawler.WithWorkers(crawler.MaxWorkers)).Run(tasks)
		if err := ctx.Err(); err != nil {
			return report, err
		}
		report.Checked += len(chunk)
		report.Unknown += len(chunk) - len(low) - len(keep)
		report.Low += len(low)
		if apply {
			restored, e := s.applyUpcoming(ctx, low, keep)
			if e != nil {
				return report, e
			}
			report.Restored += restored
		}
		s.opts.Log("未发行关注度检查 %d/%d，低于门槛 %d，资料不足 %d", report.Checked, len(ids), report.Low, report.Unknown)
	}
	return report, nil
}

func (s *Service) applyUpcoming(ctx context.Context, low, keep []int64) (int, error) {
	lowJSON, _ := json.Marshal(low)
	keepJSON, _ := json.Marshal(keep)
	restored := 0
	err := s.gate.WithWrite(ctx, store.PriorityBackground, func(c *sql.Conn) error {
		res, e := c.ExecContext(ctx, "DELETE FROM catalog_removals WHERE reason IN (?,?) AND appid IN (SELECT value FROM json_each(?))", upcomingReason, legacyUpcomingReason, string(keepJSON))
		if e != nil {
			return e
		}
		n, _ := res.RowsAffected()
		restored = int(n)
		rows, e := c.QueryContext(ctx, `INSERT INTO catalog_removals(appid,reason,removed_at)
 SELECT g.appid,?,? FROM games g WHERE g.appid IN (SELECT value FROM json_each(?)) AND g.type='COMING_SOON'
 AND NOT (`+protectedUpcoming+`) ON CONFLICT(appid) DO NOTHING RETURNING appid`, upcomingReason, s.now().Format("2006-01-02 15:04:05"), string(lowJSON))
		if e != nil {
			return e
		}
		var removed []int64
		for rows.Next() {
			var id int64
			if e := rows.Scan(&id); e != nil {
				rows.Close()
				return e
			}
			removed = append(removed, id)
		}
		rows.Close()
		if e := rows.Err(); e != nil {
			return e
		}
		if len(removed) == 0 {
			return nil
		}
		raw, _ := json.Marshal(removed)
		rows, e = c.QueryContext(ctx, `SELECT DISTINCT target_id FROM monitor_sources WHERE target_type='game' AND active=1 AND target_id IN (SELECT value FROM json_each(?))`, string(raw))
		if e != nil {
			return e
		}
		removed = removed[:0]
		for rows.Next() {
			var id int64
			if e := rows.Scan(&id); e != nil {
				rows.Close()
				return e
			}
			removed = append(removed, id)
		}
		rows.Close()
		if e := rows.Err(); e != nil {
			return e
		}
		_, e = s.opts.Monitor.ApplyTx(ctx, c, "game", removed, monitoring.Change{Sources: map[int64][]string{}, Managed: []string{"discovery", "board", "anticipated"}, Reason: upcomingReason})
		return e
	})
	return restored, err
}
