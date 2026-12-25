package humblechoice

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"holdexar/server-go/internal/derived"
	"holdexar/server-go/internal/modulectl"
	"holdexar/server-go/internal/notifications"
	"holdexar/server-go/internal/sched"
	"holdexar/server-go/internal/settings"
	"holdexar/server-go/internal/store"
	"holdexar/server-go/internal/timeutil"
)

const (
	stateKey        = "hb_choice_last_month"
	HistoryJob      = "hb_history"
	historyStateKey = "hb_choice.history_state"
)

type Options struct {
	Client          *http.Client
	MembershipURL   string
	SearchURL       string
	SuggestURL      string
	CuratorListsURL string
	CuratorListURL  string
	HistoryJSONURL  string
	C12hURL         string
	BrowseURL       string
	AutoHistory     bool
	// Proxy 返回代理地址及可用标记；nil 时回落系统代理。
	Proxy     func(context.Context) (string, bool)
	Now       func() time.Time
	Crawl     func(context.Context, []int64) (int64, error)
	Hydrate   func(context.Context, []int64) error
	AutoPrice func(context.Context) (bool, error)
	Log       func(string, ...any)
}

type Service struct {
	db            *sql.DB
	gate          *store.WriteGate
	opts          Options
	slot          chan struct{}
	ctl           *modulectl.Control
	busy          atomic.Bool
	historyBusy   atomic.Bool
	stores        map[string]*storefront
	life          context.Context
	cancel        context.CancelFunc
	historyMu     sync.Mutex
	historyCancel context.CancelFunc
	historyDone   chan struct{}
	jobs          sync.WaitGroup
}

func New(db *sql.DB, gate *store.WriteGate, opts Options) *Service {
	if opts.Client == nil {
		opts.Client = publicClient(opts.Proxy)
	}
	if opts.MembershipURL == "" {
		opts.MembershipURL = membershipURL
	}
	if opts.SearchURL == "" {
		opts.SearchURL = steamSearchURL
		if opts.SuggestURL == "" {
			opts.SuggestURL = steamSuggestURL
		}
	}
	if opts.CuratorListsURL == "" {
		opts.CuratorListsURL = defaultCuratorListsURL
	}
	if opts.CuratorListURL == "" {
		opts.CuratorListURL = defaultCuratorListURL
	}
	if opts.HistoryJSONURL == "" {
		opts.HistoryJSONURL = defaultHistoryJSONURL
	}
	if opts.C12hURL == "" {
		opts.C12hURL = defaultC12hURL
	}
	if opts.BrowseURL == "" {
		opts.BrowseURL = defaultBrowseURL
	}
	if opts.Now == nil {
		opts.Now = timeutil.Now
	}
	if opts.Log == nil {
		opts.Log = func(string, ...any) {}
	}
	life, cancel := context.WithCancel(context.Background())
	s := &Service{db: db, gate: gate, opts: opts, slot: make(chan struct{}, 1), ctl: modulectl.New(ModuleEnabledKey), life: life, cancel: cancel}
	s.initStores()
	return s
}

func (s *Service) Close(ctx context.Context) error {
	s.cancel()
	done := make(chan struct{})
	go func() {
		s.jobs.Wait()
		for _, shop := range s.stores {
			shop.slot <- struct{}{}
			<-shop.slot
		}
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

type state struct {
	Machine         string         `json:"machineName"`
	Product         string         `json:"productName"`
	Marked          int            `json:"marked"`
	SteamAppIDs     []int64        `json:"steamAppIds"`
	Incomplete      bool           `json:"incomplete,omitempty"`
	Signature       string         `json:"sig,omitempty"`
	PlatformGames   []platformGame `json:"platformGames,omitempty"`
	UnresolvedGames []platformGame `json:"unresolvedGames,omitempty"`
}

func bundleSignature(m month) string {
	parts := make([]string, 0, len(m.Steam)+len(m.Others))
	for _, g := range m.Steam {
		parts = append(parts, "steam:"+g.Title)
	}
	for _, g := range m.Others {
		parts = append(parts, g.Platform+":"+g.Title)
	}
	slices.Sort(parts)
	sum := sha256.Sum256([]byte(strings.Join(parts, "\n")))
	return hex.EncodeToString(sum[:8])
}

type mark struct {
	AppID int64  `json:"appid"`
	Title string `json:"title"`
}

func (s *Service) state(ctx context.Context) (state, error) {
	var value state
	var raw sql.NullString
	err := s.db.QueryRowContext(ctx, "SELECT value_json FROM app_settings WHERE key=?", stateKey).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return value, nil
	}
	if err != nil {
		return value, err
	}
	if json.Unmarshal([]byte(raw.String), &value) != nil {
		return state{}, nil
	}
	return value, nil
}

func (s *Service) Run(ctx context.Context, force bool) (map[string]any, error) {
	if enabled, err := s.moduleEnabled(ctx); err != nil {
		return nil, err
	} else if !enabled {
		return map[string]any{"skipped": ErrDisabled.Error()}, nil
	}
	select {
	case s.slot <- struct{}{}:
		s.busy.Store(true)
		defer func() { s.busy.Store(false); <-s.slot }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	result, refreshErr := s.refresh(ctx, force)
	if ctx.Err() != nil {
		return result, ctx.Err()
	}
	if !force && s.opts.AutoPrice != nil {
		enabled, err := s.opts.AutoPrice(ctx)
		if err != nil || !enabled {
			return result, errors.Join(refreshErr, err)
		}
	}
	backfill, err := s.backfill(ctx)
	if result != nil && backfill != nil {
		result["backfill"] = backfill
	}
	return result, errors.Join(refreshErr, err)
}

func (s *Service) refresh(ctx context.Context, force bool) (map[string]any, error) {
	raw, err := s.request(ctx, s.opts.MembershipURL, 4<<20)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return map[string]any{"source": "hb-choice", "ok": false, "error": err.Error()}, nil
	}
	m, err := parseMembership(raw)
	if err != nil {
		return map[string]any{"source": "hb-choice", "ok": false, "error": err.Error()}, nil
	}
	previous, err := s.state(ctx)
	if err != nil {
		return nil, err
	}
	sig := bundleSignature(m)
	if previous.Machine == m.Machine && previous.SteamAppIDs != nil && !previous.Incomplete && previous.Signature == sig && !force {
		return map[string]any{"source": "hb-choice", "ok": true, "skipped": true, "machineName": m.Machine, "lastMarked": previous.Marked}, nil
	}
	matched := make([]int64, len(m.Steam))
	sem := make(chan struct{}, 5)
	var wg sync.WaitGroup
loop:
	for i, pg := range m.Steam {
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			break loop
		}
		wg.Go(func() {
			defer func() { <-sem }()
			matched[i] = s.resolve(ctx, pg.Title)
		})
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	marked, unresolved, unresolvedMeta := []mark{}, []string{}, []platformGame{}
	seen := map[int64]bool{}
	for i, id := range matched {
		if id <= 0 {
			unresolved = append(unresolved, m.Steam[i].Title)
			unresolvedMeta = append(unresolvedMeta, m.Steam[i])
			continue
		}
		if !seen[id] {
			marked = append(marked, mark{id, m.Steam[i].Title})
			seen[id] = true
		}
	}
	label := monthLabel(m)
	complete := len(unresolved) == 0
	if err := s.persist(ctx, m, label, marked, unresolvedMeta, sig, complete); err != nil {
		return nil, err
	}
	if !complete {
		s.opts.Log("Humble Choice 尚有 %d 款待匹配，下轮继续", len(unresolved))
	}
	return map[string]any{
		"source": "hb-choice", "ok": true, "skipped": false, "machineName": m.Machine, "productName": m.Product,
		"label": label, "marked": marked, "unresolved": unresolved, "recorded": complete,
	}, nil
}

func writeHBMarksTx(ctx context.Context, conn *sql.Conn, label string, marked []mark, now time.Time, stamp string) error {
	if len(marked) == 0 {
		return nil
	}
	for chunk := range slices.Chunk(marked, 400) {
		ids := make([]int64, len(chunk))
		for i, tag := range chunk {
			ids[i] = tag.AppID
		}
		before, err := derived.CatalogInputs(ctx, conn, ids)
		if err != nil {
			return err
		}
		raw, err := json.Marshal(chunk)
		if err != nil {
			return err
		}
		_, err = conn.ExecContext(ctx, `INSERT INTO games(appid,name,is_hb,hb_data,is_epic,family_sharing,trading_cards,
			hl_flag,pp_flag,diff_fen,is_adult,is_visual_novel,removed_strikes,positive_reviews,review_count,view_count,created_at)
			SELECT json_extract(value,'$.appid'),json_extract(value,'$.title'),1,?,0,0,0,0,0,0,0,0,0,0,0,0,?
			FROM json_each(?) WHERE true ON CONFLICT(appid) DO UPDATE SET is_hb=1,
			hb_data=CASE WHEN instr(', '||coalesce(games.hb_data,'')||', ', ', '||excluded.hb_data||', ')>0 THEN games.hb_data
			WHEN coalesce(games.hb_data,'')='' THEN excluded.hb_data ELSE games.hb_data||', '||excluded.hb_data END
			WHERE games.is_hb<>1 OR instr(', '||coalesce(games.hb_data,'')||', ', ', '||excluded.hb_data||', ')=0`, label, stamp, string(raw))
		if err != nil {
			return err
		}
		if _, err := derived.UpdatePriceDerived(ctx, conn, ids, derived.Options{Now: now, History: true, CatalogBefore: before}); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) persist(ctx context.Context, m month, label string, marked []mark, unresolvedMeta []platformGame, sig string, complete bool) error {
	now := s.opts.Now().In(sched.DefaultLoc)
	stamp := now.Format("2006-01-02 15:04:05.000000")
	return s.gate.WithWrite(ctx, store.PriorityBackground, func(conn *sql.Conn) error {
		if err := stripStaleStateLabel(ctx, conn, label, marked); err != nil {
			return err
		}
		if err := writeHBMarksTx(ctx, conn, label, marked, now, stamp); err != nil {
			return err
		}
		// 非 Steam 平台与未匹配 Steam 条目均立即入当月快照，防止月包更新初期漏显；通知仍等全量完结。
		if complete || len(marked) > 0 || len(m.Others) > 0 || len(unresolvedMeta) > 0 {
			ids := make([]int64, len(marked))
			for i, game := range marked {
				ids[i] = game.AppID
			}
			if err := settings.WriteValue(ctx, conn, stateKey, state{
				Machine: m.Machine, Product: m.Product, Marked: len(marked), SteamAppIDs: ids,
				Incomplete: !complete, Signature: sig, PlatformGames: m.Others, UnresolvedGames: unresolvedMeta,
			}); err != nil {
				return err
			}
		}
		if !complete {
			return nil
		}
		return recordNotice(ctx, conn, m, label, marked, now, stamp)
	})
}

// 旧版期号误判把同一批游戏写进相邻月份：同批游戏改判新期号时撤掉旧期号的错误标签。
func stripStaleStateLabel(ctx context.Context, conn *sql.Conn, label string, marked []mark) error {
	if len(marked) == 0 {
		return nil
	}
	var raw sql.NullString
	if err := conn.QueryRowContext(ctx, `SELECT value_json FROM app_settings WHERE key=?`, stateKey).Scan(&raw); err != nil || !raw.Valid {
		return nil
	}
	var prev state
	if json.Unmarshal([]byte(raw.String), &prev) != nil {
		return nil
	}
	prevLabel := monthLabel(month{Machine: prev.Machine, Product: prev.Product})
	if prevLabel == "" || prevLabel == label || len(prev.SteamAppIDs) != len(marked) {
		return nil
	}
	next := make(map[int64]bool, len(marked))
	ids := make([]int64, len(marked))
	for i, g := range marked {
		next[g.AppID] = true
		ids[i] = g.AppID
	}
	for _, id := range prev.SteamAppIDs {
		if !next[id] {
			return nil
		}
	}
	return removeHBLabelsTx(ctx, conn, prevLabel, ids)
}

func removeHBLabelsTx(ctx context.Context, conn *sql.Conn, label string, ids []int64) error {
	raw, err := json.Marshal(ids)
	if err != nil {
		return err
	}
	rows, err := conn.QueryContext(ctx, `SELECT appid,coalesce(hb_data,'') FROM games WHERE appid IN (SELECT value FROM json_each(?))`, string(raw))
	if err != nil {
		return err
	}
	type edit struct {
		id   int64
		data string
	}
	var edits []edit
	for rows.Next() {
		var id int64
		var data string
		if err := rows.Scan(&id, &data); err != nil {
			rows.Close()
			return err
		}
		var keep []string
		for part := range strings.SplitSeq(data, ",") {
			if token := strings.TrimSpace(part); token != "" && token != label {
				keep = append(keep, token)
			}
		}
		next := strings.Join(keep, ", ")
		if next != data {
			edits = append(edits, edit{id, next})
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	for _, e := range edits {
		if _, err := conn.ExecContext(ctx, `UPDATE games SET hb_data=? WHERE appid=?`, e.data, e.id); err != nil {
			return err
		}
	}
	return nil
}

var platformZh = map[string]string{
	"blizzard": "Battle.net 战网", "epic": "Epic", "ubisoft": "育碧", "gog": "GOG",
	"origin": "Origin", "ea": "EA App", "itch": "itch.io", "drm-free": "直接下载版",
}

func recordNotice(ctx context.Context, conn *sql.Conn, m month, label string, marked []mark, now time.Time, stamp string) error {
	items := make([]map[string]any, 0, len(marked))
	names := make([]string, 0, len(marked)+len(m.Others))
	raw, err := json.Marshal(marked)
	if err != nil {
		return err
	}
	rows, err := conn.QueryContext(ctx, `SELECT g.appid,g.name FROM json_each(?) t JOIN games g ON g.appid=json_extract(t.value,'$.appid') ORDER BY CAST(t.key AS INTEGER)`, string(raw))
	if err != nil {
		return err
	}
	for rows.Next() {
		var id int64
		var name string
		if err := rows.Scan(&id, &name); err != nil {
			rows.Close()
			return err
		}
		items = append(items, map[string]any{"appid": id, "name": name, "url": monthURL(m.Machine)})
		names = append(names, name)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, pg := range m.Others {
		zh, ok := platformZh[pg.Platform]
		if !ok {
			zh = pg.Platform
		}
		names = append(names, pg.Title+"（"+zh+"）")
	}
	payload := map[string]any{
		"appid": 0, "label": label, "productName": m.Product, "count": len(names),
		"title":  fmt.Sprintf("Humble Choice %s：%d 款可领取", label, len(names)),
		"labels": []string{"Humble Choice"}, "games": names, "url": monthURL(m.Machine), "end": m.End, "items": items,
	}
	raw, err = json.Marshal(payload)
	if err != nil {
		return err
	}
	var id int64
	err = conn.QueryRowContext(ctx, `INSERT INTO fact_notices(source,kind,fact_key,data,occurred_at)
		SELECT 'hb_choice','bundle_changed',?,?,? WHERE NOT EXISTS(
			SELECT 1 FROM fact_notices WHERE source='hb_choice' AND kind='bundle_changed' AND fact_key=?
		) ON CONFLICT(fact_key) DO NOTHING RETURNING id`,
		"hb_choice:"+m.Machine, string(raw), stamp, "hb_choice:"+label).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	payload["eventType"], payload["source"], payload["kind"] = "HB_CHOICE", "hb_choice", "bundle_changed"
	payload["observedAt"] = now.Format(time.RFC3339)
	_, err = notifications.EnqueueFactsTx(ctx, conn, "fact_notice", []notifications.Fact{{ID: id, EventType: "HB_CHOICE", Payload: payload, OccurredAt: now}}, now)
	return err
}

func (s *Service) backfill(ctx context.Context) (map[string]any, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT appid FROM games g WHERE is_hb=1 AND removed_at IS NULL
		AND coalesce(free_kind,'')<>'f2p' AND NOT EXISTS(SELECT 1 FROM game_current_prices p WHERE p.appid=g.appid)
		ORDER BY appid LIMIT 60`)
	if err != nil {
		return nil, err
	}
	ids := []int64{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	result := map[string]any{"source": "hb-backfill", "ok": true, "pending": len(ids), "started": false}
	if len(ids) == 0 {
		return result, nil
	}
	result["jobId"] = nil
	if s.opts.Crawl != nil {
		id, err := s.opts.Crawl(ctx, ids)
		if id > 0 {
			result["jobId"], result["started"] = id, true
		}
		if err != nil && ctx.Err() == nil {
			s.opts.Log("Humble Choice 补价留待后续更新：%v", err)
		}
	}
	return result, ctx.Err()
}
