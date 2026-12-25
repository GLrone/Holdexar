package metadata

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
	"golang.org/x/sync/singleflight"
	"holdexar/server-go/internal/httpx"
	"holdexar/server-go/internal/jobrun"
	"holdexar/server-go/internal/netenv"
	"holdexar/server-go/internal/store"
	"holdexar/server-go/internal/timeutil"
)

const GamePassJob = "xgp_departures"
const wireIndex = "https://news.xbox.com/en-us/tag/xbox-game-pass/"
const announcementDays = 45

var (
	wireURL = regexp.MustCompile(`^https://news\.xbox\.com/en-us/([0-9]{4}/[0-9]{2}/[0-9]{2})/(?:xbox-)?game-pass-([a-z]+-[0-9]{4})-wave-[1-9][0-9]*/$`)
	leaving = regexp.MustCompile(`(?i)^Leaving (?:on )?([a-z]+ [0-9]{1,2})(?:,? ([0-9]{4}))?$`)
	pcList  = regexp.MustCompile(`(?i)(?:^|, | and |, and )PC(?:, | and |$)`)
)

type GamePass struct {
	DB             *sql.DB
	Gate           *store.WriteGate
	Client         *http.Client
	DataDir        string
	Now            func() time.Time
	NetworkBlocked func(context.Context) bool
	active         singleflight.Group
}

type departure struct {
	Name     string `json:"name"`
	LeavesOn string `json:"leavesOn"`
}

type bulletin struct {
	SourceURL string      `json:"sourceUrl"`
	Region    string      `json:"region"`
	Platform  string      `json:"platform"`
	Items     []departure `json:"items"`
}

func published(raw string, today time.Time) (time.Time, bool) {
	match := wireURL.FindStringSubmatch(raw)
	if match == nil {
		return time.Time{}, false
	}
	date, err := time.Parse("2006/01/02", match[1])
	return date, err == nil && strings.EqualFold(match[2], date.Format("January-2006")) &&
		!date.After(today) && !date.AddDate(0, 0, announcementDays).Before(today)
}

func NewGamePassClient() *http.Client {
	return &http.Client{Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func NewGamePassClientWithProxy(proxy func(context.Context) (string, error)) *http.Client {
	if proxy == nil {
		return NewGamePassClient()
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = func(r *http.Request) (*url.URL, error) {
		raw, err := proxy(r.Context())
		if err != nil || raw == "" {
			return nil, nil
		}
		return url.Parse(raw)
	}
	return &http.Client{
		Timeout:       20 * time.Second,
		Transport:     transport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func (g *GamePass) fetch(ctx context.Context, address string) ([]byte, error) {
	if address != catalogIndex && address != recentIndex && address != upcomingIndex && !strings.HasPrefix(address, productIndex) && address != wireIndex && !wireURL.MatchString(address) {
		return nil, errors.New("未知的 Xbox 数据源")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, err
	}
	return g.read(req)
}

func (g *GamePass) read(req *http.Request) ([]byte, error) {
	if g.NetworkBlocked != nil && g.NetworkBlocked(req.Context()) {
		return nil, errors.New(netenv.TakeoverReason)
	}
	resp, err := g.Client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("无法连接 %s", req.URL.Hostname())
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s 返回 HTTP %d", req.URL.Hostname(), resp.StatusCode)
	}
	const limit = 12 << 20
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || len(body) > limit {
		return nil, errors.New("Xbox 官方公告内容不完整")
	}
	return body, nil
}

func (g *GamePass) page(ctx context.Context, address string) (*html.Node, error) {
	body, err := g.fetch(ctx, address)
	if err != nil {
		return nil, err
	}
	return html.Parse(bytes.NewReader(body))
}

func wireText(node *html.Node) string {
	var text strings.Builder
	for n := range node.Descendants() {
		if n.Type == html.TextNode {
			text.WriteString(n.Data)
		}
	}
	return strings.Join(strings.Fields(text.String()), " ")
}

func parseDepartures(doc *html.Node, post time.Time) []departure {
	var day string
	var items []departure
	for n := range doc.Descendants() {
		switch n.DataAtom {
		case atom.H1, atom.H2, atom.H3, atom.H4, atom.H5, atom.H6:
			day = ""
			match := leaving.FindStringSubmatch(wireText(n))
			if match == nil {
				continue
			}
			year := match[2]
			if year == "" {
				year = post.Format("2006")
			}
			date, err := time.Parse("January 2 2006", match[1]+" "+year)
			if err != nil {
				continue
			}
			if match[2] == "" && post.Month() == time.December && date.Month() == time.January {
				date = date.AddDate(1, 0, 0)
			}
			day = date.Format(time.DateOnly)
		case atom.Li:
			if day == "" {
				continue
			}
			text := wireText(n)
			i := strings.LastIndex(text, " (")
			if i > 0 && strings.HasSuffix(text, ")") && pcList.MatchString(text[i+2:len(text)-1]) {
				items = append(items, departure{strings.TrimSuffix(text[:i], " (Game Preview)"), day})
			}
		}
	}
	return items
}

func (g *GamePass) wire(ctx context.Context, today time.Time) (bulletin, error) {
	doc, err := g.page(ctx, wireIndex)
	if err != nil {
		return bulletin{}, err
	}
	base, _ := url.Parse(wireIndex)
	var latest time.Time
	var address string
	for n := range doc.Descendants() {
		if n.DataAtom != atom.A {
			continue
		}
		for _, attr := range n.Attr {
			if attr.Key == "href" {
				target, err := base.Parse(attr.Val)
				if err != nil {
					continue
				}
				if date, ok := published(target.String(), today); ok && date.After(latest) {
					latest, address = date, target.String()
				}
			}
		}
	}
	if address == "" {
		return bulletin{}, errors.New("未找到近期 Xbox Game Pass 公告")
	}
	doc, err = g.page(ctx, address)
	if err != nil {
		return bulletin{}, err
	}
	return bulletin{address, "US", "PC", parseDepartures(doc, latest)}, nil
}

func (g *GamePass) local() (bulletin, error) {
	dir := os.Getenv("METADATA_DATA_DIR")
	if dir == "" {
		dir = filepath.Join(g.DataDir, "metadata")
	}
	file, err := os.Open(filepath.Join(dir, "xgp_departures.json"))
	if err != nil {
		return bulletin{}, err
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, (1<<20)+1))
	var b bulletin
	if err != nil || len(raw) > 1<<20 || json.Unmarshal(raw, &b) != nil {
		return bulletin{}, errors.New("本地公告格式无效")
	}
	return b, nil
}

func (b bulletin) upcoming(today time.Time) ([]departure, error) {
	post, ok := published(b.SourceURL, today)
	if !ok || b.Region != "US" || b.Platform != "PC" {
		return nil, errors.New("未能确认美国区 PC 离库公告来源")
	}
	var items []departure
	for _, row := range b.Items {
		when, err := time.Parse(time.DateOnly, row.LeavesOn)
		row.Name = strings.TrimSpace(row.Name)
		if err != nil || when.Before(post) || when.After(post.AddDate(0, 0, announcementDays)) || row.Name == "" {
			return nil, errors.New("离库公告的游戏名或日期无效")
		}
		if !when.Before(today) {
			items = append(items, row)
		}
	}
	if len(items) == 0 {
		return nil, errors.New("公告中没有明确的待离库 PC 游戏")
	}
	return items, nil
}

func (g *GamePass) Refresh(ctx context.Context) (map[string]any, error) {
	call := g.active.DoChan(GamePassJob, func() (any, error) { return g.refresh(ctx) })
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case result := <-call:
		val, _ := result.Val.(map[string]any)
		return val, result.Err
	}
}

func (g *GamePass) refresh(ctx context.Context) (map[string]any, error) {
	if g.NetworkBlocked != nil && g.NetworkBlocked(ctx) {
		return map[string]any{"skipped": netenv.TakeoverReason}, nil
	}
	now := g.Now()
	var wg sync.WaitGroup
	var recent, upcoming int
	var arrivalsErr error
	wg.Go(func() { recent, upcoming, arrivalsErr = g.refreshArrivals(ctx, now) })
	result, err := g.refreshDepartures(ctx, now)
	wg.Wait()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if arrivalsErr != nil && err != nil {
		return result, errors.Join(err, arrivalsErr)
	}
	if err != nil {
		result = map[string]any{"ok": true, "mode": "online", "departureError": "离库清单暂时无法更新"}
	}
	if arrivalsErr != nil {
		result["arrivalsError"] = "入库清单暂时无法更新"
	} else {
		result["recent"], result["upcoming"] = recent, upcoming
	}
	return result, nil
}

func (g *GamePass) refreshDepartures(ctx context.Context, now time.Time) (map[string]any, error) {
	today, _ := time.Parse(time.DateOnly, now.In(timeutil.Pacific()).Format(time.DateOnly))
	games, catalogErr := g.catalog(ctx, now)
	if catalogErr == nil {
		return g.saveDepartures(ctx, games, CatalogURL, "online", now)
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	mode := "online"
	b, err := g.wire(ctx, today)
	if err != nil && ctx.Err() == nil {
		local, localErr := g.local()
		if localErr == nil {
			mode, b, err = "local", local, nil
		} else if !errors.Is(localErr, os.ErrNotExist) {
			err = errors.New("官网暂不可用，请检查本地公告的格式和读取权限")
			return map[string]any{"mode": "local", "detail": err.Error()}, err
		}
	}
	if err != nil {
		return nil, fmt.Errorf("微软目录: %v，Xbox 公告: %w", catalogErr, err)
	}
	items, err := b.upcoming(today)
	if err != nil {
		return map[string]any{"mode": mode, "detail": err.Error()}, err
	}
	for _, row := range items {
		games = append(games, leavingGame{departure: row})
	}
	return g.saveDepartures(ctx, games, b.SourceURL, mode, now)
}

func (g *GamePass) saveDepartures(ctx context.Context, items []leavingGame, source, mode string, now time.Time) (map[string]any, error) {
	raw, err := json.Marshal(items)
	if err != nil {
		return nil, err
	}
	// 每个公告名仅接受一个游戏，原名和英文名同时命中也只算一次。
	var matches string
	var matched int
	err = g.DB.QueryRowContext(ctx, `WITH incoming AS (
 SELECT lower(value->>'name') AS title,value AS item FROM json_each(?)
), candidates AS (
 SELECT appid, lower(trim(name)) AS title FROM games
 WHERE lower(trim(name)) IN (SELECT title FROM incoming) AND upper(COALESCE(type,'')) IN ('','GAME')
 UNION SELECT appid, lower(trim(name_en)) FROM games
 WHERE lower(trim(name_en)) IN (SELECT title FROM incoming) AND upper(COALESCE(type,'')) IN ('','GAME')
), unique_titles AS (
 SELECT title, min(appid) AS appid FROM candidates GROUP BY title HAVING count(*)=1
), hits AS (
 SELECT item,appid FROM incoming LEFT JOIN unique_titles USING(title)
 WHERE appid IS NOT NULL OR ?
 GROUP BY coalesce(appid,title) HAVING count(DISTINCT item->>'leavesOn')=1
)
SELECT json_group_array(json_set(item,'$.appid',appid)),count(appid) FROM hits`, string(raw), source == CatalogURL).Scan(&matches, &matched)
	if err != nil {
		return nil, err
	}
	var changed int64
	err = g.Gate.WithWrite(ctx, store.PriorityBackground, func(conn *sql.Conn) error {
		result, err := conn.ExecContext(ctx, `INSERT INTO game_pass_departures(appid,region,platform,leaves_on,source_url,source_mode,observed_at,source_title,cover_url,expires_at)
SELECT value->>'appid','US','PC',value->>'leavesOn',?,?,?,value->>'name',value->>'cover',value->>'expiresAt' FROM json_each(?) WHERE true
ON CONFLICT DO UPDATE SET
 appid=excluded.appid, leaves_on=excluded.leaves_on, source_url=excluded.source_url, source_mode=excluded.source_mode,
 source_title=excluded.source_title, cover_url=excluded.cover_url, expires_at=excluded.expires_at,
 observed_at=CASE WHEN excluded.leaves_on=leaves_on AND appid IS excluded.appid THEN observed_at ELSE excluded.observed_at END
WHERE (excluded.source_url=? OR (source_url<>? AND excluded.source_url>=source_url
 AND (excluded.source_mode='online' OR source_mode='local' OR leaves_on<?)))
 AND (excluded.appid IS NOT appid OR excluded.leaves_on<>leaves_on OR excluded.source_url<>source_url OR excluded.source_mode<>source_mode
 OR excluded.source_title IS NOT source_title OR excluded.cover_url<>cover_url OR excluded.expires_at<>expires_at)`,
			source, mode, timeutil.FormatMicro(now), matches, CatalogURL, CatalogURL, now.In(timeutil.Pacific()).Format(time.DateOnly))
		if err != nil {
			return err
		}
		changed, err = result.RowsAffected()
		if err != nil || source != CatalogURL {
			return err
		}
		// 仅完整目录可以撤回同源记录。
		result, err = conn.ExecContext(ctx, `DELETE FROM game_pass_departures WHERE source_url=? AND region='US' AND platform='PC'
 AND source_title NOT IN (SELECT value->>'name' FROM json_each(?))`, source, matches)
		if err != nil {
			return err
		}
		n, err := result.RowsAffected()
		changed += n
		return err
	})
	return map[string]any{"ok": err == nil, "mode": mode, "sourceUrl": source, "listed": len(items), "matched": matched, "changed": changed}, err
}

func (g *GamePass) Register(mux *http.ServeMux, recorder *jobrun.Recorder) {
	mux.HandleFunc("GET /api/v1/metadata/xgp/departures", g.listDepartures)
	mux.HandleFunc("POST /api/v1/metadata/xgp/departures/refresh", func(w http.ResponseWriter, r *http.Request) {
		result, err := recorder.RunManual(r.Context(), GamePassJob, "manual_refresh_button", func() (map[string]any, error) { return g.Refresh(r.Context()) })
		if err != nil {
			detail, _ := result["detail"].(string)
			if detail == "" {
				detail = "未能更新 Game Pass 清单"
			}
			httpx.WriteJSON(w, http.StatusBadGateway, map[string]any{"mode": result["mode"], "detail": detail + "，已保留原有记录"})
			return
		}
		httpx.WriteJSON(w, http.StatusOK, result)
	})
}

func (g *GamePass) listDepartures(w http.ResponseWriter, r *http.Request) {
	now := g.Now()
	rows, err := g.DB.QueryContext(r.Context(), `SELECT coalesce(d.appid,0),
 coalesce(nullif(g.name_cn,''),nullif(g.name,''),d.source_title,g.name_en,''),
 coalesce(nullif(g.name_en,''),d.source_title,''),coalesce(nullif(g.header_image,''),d.cover_url),
 d.leaves_on,d.source_url,d.source_mode,d.expires_at
 FROM game_pass_departures d LEFT JOIN games g USING(appid)
 WHERE d.region='US' AND d.platform='PC' AND
 CASE WHEN d.expires_at='' THEN d.leaves_on>=? ELSE d.expires_at>? END
 ORDER BY d.leaves_on,d.expires_at,d.source_title,d.appid`, now.In(timeutil.Pacific()).Format(time.DateOnly), now.UTC().Format(time.RFC3339))
	if err != nil {
		httpx.WriteError(w, 500, "无法读取离库清单")
		return
	}
	defer rows.Close()
	items := []map[string]any{}
	for rows.Next() {
		var id int64
		var name, en, cover, date, source, mode, end string
		if err := rows.Scan(&id, &name, &en, &cover, &date, &source, &mode, &end); err != nil {
			httpx.WriteError(w, 500, "无法读取游戏资料")
			return
		}
		if source != CatalogURL && !wireURL.MatchString(source) {
			continue
		}
		items = append(items, map[string]any{"appid": id, "name": name, "nameEn": en, "headerImage": cover, "leavesOn": date, "sourceUrl": source, "mode": mode, "expiresAt": end})
	}
	if rows.Err() != nil {
		httpx.WriteError(w, 500, "读取离库清单失败")
		return
	}
	result, err := g.listArrivals(r.Context(), now)
	if err != nil {
		httpx.WriteError(w, 500, "读取入库清单失败")
		return
	}
	var state string
	err = g.DB.QueryRowContext(r.Context(), `WITH latest AS (
 SELECT id,status FROM agent_runs WHERE runner='job' AND meta->>'job'=? ORDER BY rowid DESC LIMIT 1
)
SELECT CASE WHEN status='running' THEN 'running' WHEN status!='done' THEN 'failed'
 WHEN json_extract(payload,'$.summary.arrivalsError') IS NOT NULL THEN 'arrivalsError'
 WHEN json_extract(payload,'$.summary.departureError') IS NOT NULL THEN 'departureError'
 ELSE 'ok' END FROM latest LEFT JOIN agent_events e ON e.run_id=latest.id AND e.event_type='step.completed'`, GamePassJob).Scan(&state)
	if errors.Is(err, sql.ErrNoRows) {
		state = "pending"
	} else if err != nil {
		httpx.WriteError(w, 500, "读取 Game Pass 更新状态失败")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	httpx.WriteJSON(w, 200, map[string]any{"items": items, "recent": result["recent"], "upcoming": result["upcoming"], "updateState": state})
}
