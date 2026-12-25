// Package priceevents records changes supported by reliable regional Steam observations.
package priceevents

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"holdexar/server-go/internal/crawler/dbwriter"
	"holdexar/server-go/internal/store"
	"holdexar/server-go/internal/timeutil"
)

const (
	PriceDrop            = "PRICE_DROP"
	PriceIncrease        = "PRICE_INCREASE"
	NewHistoricalLow     = "NEW_HISTORICAL_LOW"
	HistoricalLowMatch   = "HISTORICAL_LOW_MATCH"
	PermanentPriceChange = "PERMANENT_PRICE_CHANGE"
	RegionLocked         = "REGION_LOCKED"
	RegionUnlocked       = "REGION_UNLOCKED"
	PriceUnavailable     = "PRICE_UNAVAILABLE"
	PriceRestored        = "PRICE_RESTORED"
	FreePromo            = "FREE_PROMO"
	Removed              = "REMOVED"
)

type Event struct {
	ID         int64          `json:"id"`
	CycleID    int64          `json:"cycleId"`
	AppID      int64          `json:"appid"`
	Region     *string        `json:"region"`
	Type       string         `json:"eventType"`
	Previous   map[string]any `json:"previous"`
	Current    map[string]any `json:"current"`
	OccurredAt string         `json:"occurredAt"`
	CreatedAt  string         `json:"-"`
}

type CycleScope struct {
	AppIDs  []int64            `json:"appids"`
	Regions []string           `json:"regions"`
	Sparse  map[int64][]string `json:"sparse,omitempty"`
}

func (s CycleScope) RegionsFor(id int64) []string {
	if regions, ok := s.Sparse[id]; ok {
		return regions
	}
	return s.Regions
}

type Detector struct {
	db   *sql.DB
	gate *store.WriteGate
	Now  func() time.Time
}

func New(db *sql.DB, gate *store.WriteGate) *Detector {
	return &Detector{db: db, gate: gate, Now: timeutil.Now}
}

func (d *Detector) now() time.Time {
	if d != nil && d.Now != nil {
		return d.Now().In(timeutil.Beijing)
	}
	return timeutil.Now()
}

const PendingMessage = "价格已更新，提醒还在处理"

func (d *Detector) Detect(ctx context.Context, cycleID int64) ([]Event, error) {
	return d.detect(ctx, cycleID, true)
}

// 取价刚结束时现价仍是本轮结果，无须从历史重建。
func (d *Detector) Finalize(ctx context.Context, cycleID int64) ([]Event, error) {
	return d.detect(ctx, cycleID, false)
}

func (d *Detector) detect(ctx context.Context, cycleID int64, replay bool) ([]Event, error) {
	var started, ended, expected, retry sql.NullString
	query := `SELECT CAST(started_at AS TEXT),CAST(COALESCE(finalizing_at,finished_at) AS TEXT),expected_json,event_retry_json FROM price_cycles WHERE id=?`
	if cycleID < 0 {
		query = `SELECT CAST(started_at AS TEXT),CAST(finished_at AS TEXT),json_extract(stats_json,'$.targets'),event_retry_json FROM crawl_jobs WHERE id=-? AND cycle_id IS NULL`
	}
	err := d.db.QueryRowContext(ctx, query, cycleID).Scan(&started, &ended, &expected, &retry)
	if errors.Is(err, sql.ErrNoRows) || err == nil && !started.Valid {
		return []Event{}, nil
	}
	if err != nil {
		return nil, err
	}
	if retry.Valid && retry.String != "{}" {
		var changes []Event
		dec := json.NewDecoder(strings.NewReader(retry.String))
		dec.UseNumber()
		if err := dec.Decode(&changes); err != nil {
			return nil, err
		}
		if len(changes) == 0 || slices.ContainsFunc(changes, func(e Event) bool { return e.CycleID != cycleID }) {
			return nil, fmt.Errorf("invalid pending changes for %d", cycleID)
		}
		return d.commit(ctx, changes, cycleID, retry)
	}
	var scope struct {
		CycleScope
		Tasks []struct {
			Region string  `json:"region"`
			AppIDs []int64 `json:"appids"`
		} `json:"tasks"`
	}
	if expected.Valid && expected.String != "null" {
		if err = json.Unmarshal([]byte(expected.String), &scope); err != nil {
			return nil, fmt.Errorf("cycle expected scope: %w", err)
		}
		if len(scope.Tasks) > 0 {
			scope.Sparse = make(map[int64][]string)
			for _, task := range scope.Tasks {
				for _, id := range task.AppIDs {
					if _, ok := scope.Sparse[id]; !ok {
						scope.AppIDs = append(scope.AppIDs, id)
					}
					scope.Sparse[id] = append(scope.Sparse[id], task.Region)
				}
			}
		}
	}
	start, err := parseTime(started.String)
	if err != nil {
		return nil, err
	}
	end := d.now()
	if ended.Valid {
		end, err = parseTime(ended.String)
		if err != nil {
			return nil, err
		}
	}
	changes, err := d.changes(ctx, scope.CycleScope, start, end, cycleID, replay && retry.Valid)
	if err != nil {
		return nil, err
	}
	return d.commit(ctx, changes, cycleID, retry)
}

func (d *Detector) DetectWindow(ctx context.Context, appIDs []int64, regions []string, start, end time.Time, cycleID int64) ([]Event, error) {
	changes, err := d.changes(ctx, CycleScope{AppIDs: appIDs, Regions: regions}, start, end, cycleID, false)
	if err != nil {
		return nil, err
	}
	return d.commit(ctx, changes, cycleID, sql.NullString{})
}

func (d *Detector) changes(ctx context.Context, scope CycleScope, start, end time.Time, cycleID int64, replay bool) ([]Event, error) {
	appIDs := scope.AppIDs
	regionSet := map[string]bool{}
	addRegion := func(r string) {
		if r = strings.ToUpper(strings.TrimSpace(r)); r != "" {
			regionSet[r] = true
		}
	}
	for _, r := range scope.Regions {
		addRegion(r)
	}
	for _, codes := range scope.Sparse {
		for _, r := range codes {
			addRegion(r)
		}
	}
	regions := make([]string, 0, len(regionSet))
	for r := range regionSet {
		regions = append(regions, r)
	}
	slices.Sort(regions)
	if len(appIDs) == 0 || len(regions) == 0 {
		return []Event{}, nil
	}
	apps, _ := json.Marshal(appIDs)
	regs, _ := json.Marshal(regions)
	observed, err := observations(ctx, d.db, string(apps), string(regs), start, end, replay)
	if err != nil {
		return nil, err
	}
	if len(scope.Sparse) > 0 {
		observed = slices.DeleteFunc(observed, func(o observation) bool {
			return !slices.ContainsFunc(scope.RegionsFor(o.app), func(code string) bool {
				return strings.EqualFold(strings.TrimSpace(code), o.region)
			})
		})
	}
	snaps, prev, had, err := evidence(ctx, d.db, observed, start, end)
	if err != nil {
		return nil, err
	}
	states, err := previousStates(ctx, d.db, string(apps), start)
	if err != nil {
		return nil, err
	}
	pending := []Event{}
	appendEvent := func(a int64, r string, kind string, before, after map[string]any, at string) {
		var region *string
		if r != "" {
			rr := r
			region = &rr
		}
		pending = append(pending, Event{CycleID: cycleID, AppID: a, Region: region, Type: kind, Previous: before, Current: after, OccurredAt: iso(at)})
	}
	for _, cur := range observed {
		key := unit{cur.app, cur.region}
		snap, hasSnap := snaps[key]
		prior, hasPrev := prev[key]
		if hasSnap && cur.status == "ok" {
			if hasPrev && positive(prior.price) && positive(cur.price) {
				if cur.price.Int64 < prior.price.Int64 {
					appendEvent(cur.app, cur.region, PriceDrop, prior.payload(cur.region), snap.payload(cur.region), snap.at)
				} else if cur.price.Int64 > prior.price.Int64 {
					appendEvent(cur.app, cur.region, PriceIncrease, prior.payload(cur.region), snap.payload(cur.region), snap.at)
				}
			}
			if hasPrev && positive(cur.price) && positive(prior.low) {
				kind := ""
				if cur.price.Int64 < prior.low.Int64 {
					kind = NewHistoricalLow
				} else if cur.price.Int64 == prior.low.Int64 && prior.price.Int64 != prior.low.Int64 {
					kind = HistoricalLowMatch
				}
				if kind != "" {
					p := prior.payload(cur.region)
					p["low"] = prior.low.Int64
					appendEvent(cur.app, cur.region, kind, p, snap.payload(cur.region), snap.at)
				}
			}
			if hasPrev && snap.original.Valid && prior.original.Valid && snap.original.Int64 != prior.original.Int64 {
				appendEvent(cur.app, cur.region, PermanentPriceChange, prior.payload(cur.region), snap.payload(cur.region), snap.at)
			}
		}
		state := states[key]
		if state == "" && had[key] {
			state = "ok"
		}
		kind := ""
		switch {
		case state == "ok" && cur.status == "locked":
			kind = RegionLocked
		case state == "locked" && cur.status == "ok":
			kind = RegionUnlocked
		case (state == "ok" || state == "locked") && failed(cur.status):
			kind = PriceUnavailable
		case failed(state) && cur.status == "ok":
			kind = PriceRestored
		}
		if kind != "" {
			payload := cur.payload(cur.region)
			payload["status"] = cur.status
			appendEvent(cur.app, cur.region, kind, map[string]any{"status": state}, payload, cur.at)
		}
	}
	for _, a := range appIDs {
		candidates := append([]string{"CN"}, regions...)
		for _, r := range candidates {
			key := unit{a, r}
			snap, ok := snaps[key]
			if !ok || !snap.price.Valid || snap.price.Int64 != 0 || !positive(snap.original) {
				continue
			}
			if _, ok := prev[key]; ok {
				p := snap.payload(r)
				p["freeKind"] = "promo"
				appendEvent(a, "", FreePromo, map[string]any{"freeKind": nil}, p, snap.at)
			}
			break
		}
	}
	rows, err := d.db.QueryContext(ctx, `SELECT appid,CAST(removed_at AS TEXT) FROM games WHERE appid IN(SELECT value FROM json_each(?)) AND removed_at>=? AND removed_at<=?`, string(apps), stamp(start), stamp(end))
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var a int64
		var at string
		if err = rows.Scan(&a, &at); err != nil {
			rows.Close()
			return nil, err
		}
		appendEvent(a, "", Removed, map[string]any{"removedAt": nil}, map[string]any{"removedAt": iso(at)}, at)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	return pending, nil
}

func (d *Detector) commit(ctx context.Context, pending []Event, cycleID int64, retry sql.NullString) ([]Event, error) {
	if len(pending) == 0 && !retry.Valid {
		return []Event{}, nil
	}
	table, condition := eventOwner(cycleID)
	// 只暂存已判定的变化，避免后续同价刷新覆盖原观察时刻。
	if retry.String == "{}" && len(pending) > 0 {
		raw, err := json.Marshal(pending)
		if err != nil {
			return nil, err
		}
		err = d.gate.WithWrite(ctx, store.PriorityBackground, func(c *sql.Conn) error {
			_, err := c.ExecContext(ctx, `UPDATE `+table+` SET event_retry_json=? WHERE `+condition+` AND event_retry_json='{}'`, string(raw), cycleID)
			return err
		})
		if err != nil {
			return nil, err
		}
	}
	written := []Event{}
	err := d.gate.WithWrite(ctx, store.PriorityBackground, func(conn *sql.Conn) error {
		var persistErr error
		written, persistErr = d.persist(ctx, conn, pending, cycleID)
		if persistErr != nil || !retry.Valid {
			return persistErr
		}
		if cycleID > 0 {
			_, persistErr = conn.ExecContext(ctx, `UPDATE price_cycles SET event_retry_json=NULL,
				status=CASE WHEN status='partial' AND error=? THEN 'completed' ELSE status END,
				error=CASE WHEN status='partial' AND error=? THEN NULL ELSE error END WHERE id=?`, PendingMessage, PendingMessage, cycleID)
		} else {
			_, persistErr = conn.ExecContext(ctx, `UPDATE crawl_jobs SET event_retry_json=NULL WHERE id=-? AND cycle_id IS NULL`, cycleID)
		}
		return persistErr
	})
	if err != nil {
		return nil, err
	}
	return written, nil
}

type queryer interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

type unit struct {
	app    int64
	region string
}
type observation struct {
	app                                  int64
	region, status, currency, at, source string
	price, original, cny, sub, low       sql.NullInt64
}

func (o observation) payload(region string) map[string]any {
	return map[string]any{"price": nullable(o.price), "originalPrice": nullable(o.original), "cnyFen": nullable(o.cny), "currency": o.currency, "region": region, "subId": nullable(o.sub), "source": o.source, "observedAt": iso(o.at)}
}
func nullable(v sql.NullInt64) any {
	if v.Valid {
		return v.Int64
	}
	return nil
}
func positive(v sql.NullInt64) bool { return v.Valid && v.Int64 > 0 }
func failed(s string) bool          { return s == "missing" || s == "blocked" }
func stamp(t time.Time) string      { return dbwriter.FormatNaive(t.In(timeutil.Beijing)) }
func parseTime(s string) (time.Time, error) {
	for _, layout := range []string{"2006-01-02 15:04:05.999999999", time.RFC3339Nano, "2006-01-02T15:04:05.999999999"} {
		if t, e := time.ParseInLocation(layout, s, timeutil.Beijing); e == nil {
			return t.In(timeutil.Beijing), nil
		}
	}
	return time.Time{}, fmt.Errorf("invalid observation time %q", s)
}
func iso(s string) string {
	if t, e := parseTime(s); e == nil {
		if t.Nanosecond() == 0 {
			return t.Format("2006-01-02T15:04:05")
		}
		return t.Format("2006-01-02T15:04:05.000000")
	}
	return s
}

func observations(ctx context.Context, c queryer, apps, regions string, start, end time.Time, replay bool) ([]observation, error) {
	query := `SELECT appid,upper(trim(region_code)),price,cny_fen,lower(trim(price_status)),sub_id,CAST(updated_at AS TEXT),upper(trim(COALESCE(currency,''))) FROM game_current_prices WHERE appid IN(SELECT value FROM json_each(?1)) AND upper(trim(region_code)) IN(SELECT value FROM json_each(?2)) AND updated_at>=?3 AND updated_at<=?4 AND attempt_outcome='success' AND last_success_at=updated_at AND (price_status!='ok' OR steam_answer IN('ok','free'))`
	if replay {
		// 暂存变化前中断，只用原窗口内的官方标准版历史还原已被覆盖的现价。
		query += ` UNION ALL
			SELECT p.appid,upper(trim(p.region_code)),h.price,h.cny_fen,'ok',h.sub_id,CAST(h.snapshot_at AS TEXT),upper(trim(h.currency))
			FROM game_current_prices p JOIN game_price_history h ON h.id=(
				SELECT s.id FROM game_price_history s WHERE s.appid=p.appid AND s.region_code=p.region_code
				AND s.snapshot_at BETWEEN ?3 AND ?4 AND s.source='steam' AND s.price_status='ok'
				AND s.sub_id>0 AND s.currency!='' AND ` + standard("s") + ` ORDER BY s.snapshot_at DESC,s.id DESC LIMIT 1)
			WHERE p.updated_at>?4 AND p.appid IN(SELECT value FROM json_each(?1))
			AND upper(trim(p.region_code)) IN(SELECT value FROM json_each(?2))`
	}
	rows, err := c.QueryContext(ctx, query+" ORDER BY 1,2", apps, regions, stamp(start), stamp(end))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []observation{}
	for rows.Next() {
		o := observation{source: "steam"}
		if err = rows.Scan(&o.app, &o.region, &o.price, &o.cny, &o.status, &o.sub, &o.at, &o.currency); err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

func standard(alias string) string {
	return "(" + alias + ".is_gold IS NULL OR " + alias + ".is_gold=0) AND (" + alias + ".version_suffix IS NULL OR " + alias + ".version_suffix='' OR LOWER(TRIM(" + alias + ".version_suffix)) IN ('standard edition','standard digital edition')) AND (" + alias + ".is_bundle IS NULL OR " + alias + ".is_bundle=0) AND (" + alias + ".product_unknown IS NULL OR " + alias + ".product_unknown=0)"
}
func reliable(alias string) string {
	return alias + ".price_status='ok' AND " + alias + ".price>0 AND " + standard(alias) + " AND (" + alias + ".source='steam' OR (" + alias + ".source!='steam' AND EXISTS(SELECT 1 FROM game_price_history k WHERE k.appid=" + alias + ".appid AND k.region_code=" + alias + ".region_code AND k.sub_id=" + alias + ".sub_id AND k.currency=" + alias + ".currency AND k.source='steam' AND k.price_status='ok' AND k.price>0 AND k.snapshot_at<=w.b AND " + standard("k") + ")))"
}

func evidence(ctx context.Context, c queryer, observed []observation, start, end time.Time) (map[unit]observation, map[unit]observation, map[unit]bool, error) {
	snaps := map[unit]observation{}
	previous := map[unit]observation{}
	had := map[unit]bool{}
	if len(observed) == 0 {
		return snaps, previous, had, nil
	}
	want := []map[string]any{}
	units := []map[string]any{}
	current := map[unit]observation{}
	for _, o := range observed {
		key := unit{o.app, o.region}
		current[key] = o
		units = append(units, map[string]any{"a": o.app, "r": o.region})
		if positive(o.sub) && o.currency != "" {
			want = append(want, map[string]any{"a": o.app, "r": o.region, "s": o.sub.Int64, "c": o.currency, "t": o.at})
		}
	}
	if len(want) > 0 {
		wanted, _ := json.Marshal(want)
		rows, err := c.QueryContext(ctx, `WITH wanted AS(SELECT value->>'a' a,value->>'r' r,value->>'s' s,value->>'c' c,value->>'t' t FROM json_each(?)) SELECT w.a,w.r,h.price,h.original_price,h.cny_fen,CAST(h.snapshot_at AS TEXT),h.currency,h.sub_id FROM wanted w JOIN game_price_history h ON h.id=(SELECT h2.id FROM game_price_history h2 WHERE h2.appid=w.a AND h2.region_code=w.r AND h2.sub_id=w.s AND h2.currency=w.c AND h2.source='steam' AND h2.price_status='ok' AND h2.snapshot_at>=? AND h2.snapshot_at<=? AND h2.snapshot_at<=w.t AND `+standard("h2")+` ORDER BY h2.snapshot_at DESC,h2.id DESC LIMIT 1)`, string(wanted), stamp(start), stamp(end))
		if err != nil {
			return nil, nil, nil, err
		}
		for rows.Next() {
			o := observation{source: "steam"}
			if err = rows.Scan(&o.app, &o.region, &o.price, &o.original, &o.cny, &o.at, &o.currency, &o.sub); err != nil {
				rows.Close()
				return nil, nil, nil, err
			}
			key := unit{o.app, o.region}
			if o.price == current[key].price {
				snaps[key] = o
			}
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, nil, nil, err
		}
		for _, w := range want {
			key := unit{w["a"].(int64), w["r"].(string)}
			w["b"] = w["t"]
			if s, ok := snaps[key]; ok {
				w["b"] = s.at
			}
		}
		wanted, _ = json.Marshal(want)
		rows, err = c.QueryContext(ctx, `WITH wanted AS(SELECT value->>'a' a,value->>'r' r,value->>'s' s,value->>'c' c,value->>'b' b FROM json_each(?)) SELECT w.a,w.r,p.price,p.original_price,p.cny_fen,CAST(p.snapshot_at AS TEXT),p.currency,p.sub_id,p.source,(SELECT MIN(h.price) FROM game_price_history h WHERE h.appid=w.a AND h.region_code=w.r AND h.sub_id=w.s AND h.currency=w.c AND h.snapshot_at<w.b AND `+reliable("h")+`) FROM wanted w JOIN game_price_history p ON p.id=(SELECT h2.id FROM game_price_history h2 WHERE h2.appid=w.a AND h2.region_code=w.r AND h2.sub_id=w.s AND h2.currency=w.c AND h2.snapshot_at<w.b AND `+reliable("h2")+` ORDER BY h2.snapshot_at DESC,h2.id DESC LIMIT 1)`, string(wanted))
		if err != nil {
			return nil, nil, nil, err
		}
		for rows.Next() {
			var o observation
			if err = rows.Scan(&o.app, &o.region, &o.price, &o.original, &o.cny, &o.at, &o.currency, &o.sub, &o.source, &o.low); err != nil {
				rows.Close()
				return nil, nil, nil, err
			}
			previous[unit{o.app, o.region}] = o
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, nil, nil, err
		}
	}
	unitJSON, _ := json.Marshal(units)
	rows, err := c.QueryContext(ctx, `SELECT value->>'a',value->>'r' FROM json_each(?) w WHERE EXISTS(SELECT 1 FROM game_price_history h WHERE h.appid=w.value->>'a' AND h.region_code=w.value->>'r' AND h.snapshot_at<? AND h.sub_id>0 AND COALESCE(h.currency,'')!='' AND h.price>0 AND h.source='steam' AND h.price_status='ok' AND `+standard("h")+`)`, string(unitJSON), stamp(start))
	if err != nil {
		return nil, nil, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var k unit
		if err = rows.Scan(&k.app, &k.region); err != nil {
			return nil, nil, nil, err
		}
		had[k] = true
	}
	return snaps, previous, had, rows.Err()
}

func previousStates(ctx context.Context, c queryer, apps string, start time.Time) (map[unit]string, error) {
	// 恢复可能晚于下次观察，按发生时间合并待写与已写的地区变化。
	rows, err := c.QueryContext(ctx, `WITH retries(payload) AS (
		SELECT event_retry_json FROM price_cycles WHERE event_retry_json IS NOT NULL
		UNION ALL SELECT event_retry_json FROM crawl_jobs WHERE event_retry_json IS NOT NULL AND cycle_id IS NULL
	), states(appid,region,status,at,id) AS (
		SELECT appid,region_code,json_extract(current_json,'$.status'),occurred_at,id FROM price_events
		WHERE appid IN(SELECT value FROM json_each(?1)) AND event_type IN('REGION_LOCKED','REGION_UNLOCKED','PRICE_UNAVAILABLE','PRICE_RESTORED')
		UNION ALL
		SELECT value->>'appid',value->>'region',value->>'$.current.status',replace(value->>'occurredAt','T',' '),0
		FROM retries,json_each(payload) WHERE value->>'appid' IN(SELECT value FROM json_each(?1))
	), ranked AS (
		SELECT appid,region,status,row_number() OVER(PARTITION BY appid,region ORDER BY at DESC,id DESC) seq
		FROM states WHERE at<=?2 AND status!=''
	) SELECT appid,upper(trim(coalesce(region,''))),status FROM ranked WHERE seq=1`, apps, stamp(start))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[unit]string{}
	for rows.Next() {
		var k unit
		var state string
		if err = rows.Scan(&k.app, &k.region, &state); err != nil {
			return nil, err
		}
		out[k] = state
	}
	return out, rows.Err()
}

func (d *Detector) persist(ctx context.Context, c *sql.Conn, pending []Event, cycleID int64) ([]Event, error) {
	written := []Event{}
	now := stamp(d.now())
	for offset := 0; offset < len(pending); offset += 500 {
		upper := offset + 500
		if upper > len(pending) {
			upper = len(pending)
		}
		batch := pending[offset:upper]
		values := make([]string, len(batch))
		args := make([]any, 0, len(batch)*8)
		for i, e := range batch {
			before, err := json.Marshal(e.Previous)
			if err != nil {
				return nil, err
			}
			after, err := json.Marshal(e.Current)
			if err != nil {
				return nil, err
			}
			at, err := parseTime(e.OccurredAt)
			if err != nil {
				return nil, err
			}
			values[i] = "(?,?,?,?,?,?,?,?)"
			args = append(args, e.CycleID, e.AppID, e.Region, e.Type, string(before), string(after), stamp(at), now)
		}
		rows, err := c.QueryContext(ctx, `INSERT INTO price_events(cycle_id,appid,region_code,event_type,previous_json,current_json,occurred_at,created_at) VALUES `+strings.Join(values, ",")+` ON CONFLICT DO NOTHING RETURNING id,cycle_id,appid,region_code,event_type,previous_json,current_json,CAST(occurred_at AS TEXT),CAST(created_at AS TEXT)`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var e Event
			var region sql.NullString
			var before, after string
			if err = rows.Scan(&e.ID, &e.CycleID, &e.AppID, &region, &e.Type, &before, &after, &e.OccurredAt, &e.CreatedAt); err != nil {
				rows.Close()
				return nil, err
			}
			if region.Valid {
				e.Region = &region.String
			}
			if err = json.Unmarshal([]byte(before), &e.Previous); err != nil {
				rows.Close()
				return nil, err
			}
			if err = json.Unmarshal([]byte(after), &e.Current); err != nil {
				rows.Close()
				return nil, err
			}
			e.OccurredAt = iso(e.OccurredAt)
			written = append(written, e)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, err
		}
	}
	if len(written) > 0 && cycleID != 0 {
		table, condition := eventOwner(cycleID)
		_, err := c.ExecContext(ctx, `UPDATE `+table+` SET notification_scan_json=json_object('state','pending','cursor',COALESCE(json_extract(notification_scan_json,'$.cursor'),0)) WHERE `+condition+` AND COALESCE(json_extract(notification_scan_json,'$.state'),'') NOT IN('pending','scanning')`, cycleID)
		if err != nil {
			return nil, err
		}
	}
	return written, nil
}

func eventOwner(id int64) (string, string) {
	if id < 0 {
		return "crawl_jobs", "id=-? AND cycle_id IS NULL"
	}
	return "price_cycles", "id=?"
}
