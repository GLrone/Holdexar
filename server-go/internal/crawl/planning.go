package crawl

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"holdexar/server-go/internal/discovery"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"holdexar/server-go/internal/derived"
	"holdexar/server-go/internal/store"
	"holdexar/server-go/internal/timeutil"
)

type Spec struct {
	Scope           string         `json:"scope,omitempty"`
	Kind            string         `json:"kind,omitempty"`
	AppIDs          []int64        `json:"appids,omitempty"`
	ResolvedAppIDs  []int64        `json:"resolved_appids,omitempty"`
	ResolvedRegions []string       `json:"resolved_regions,omitempty"`
	Execution       map[string]any `json:"execution,omitempty"`
}

func (s Spec) MarshalJSON() ([]byte, error) {
	fields := map[string]any{}
	if s.Scope != "" {
		fields["scope"] = s.Scope
	}
	if s.Kind != "" {
		fields["kind"] = s.Kind
	}
	if len(s.AppIDs) > 0 {
		fields["appids"] = s.AppIDs
	}
	if len(s.Execution) > 0 {
		fields["execution"] = s.Execution
	}
	if s.ResolvedAppIDs != nil {
		fields["resolved_appids"] = s.ResolvedAppIDs
	}
	if s.ResolvedRegions != nil {
		fields["resolved_regions"] = s.ResolvedRegions
	}
	return json.Marshal(fields)
}

type Region struct{ Code, Currency string }
type TargetBatch struct {
	AppIDs []int64
	Region string
}

type Planner struct {
	DB    *sql.DB
	Gate  *store.WriteGate
	Now   func() time.Time
	Board func(context.Context, string) ([]int64, error)
	Log   func(string, ...any)
}

func (p *Planner) planNow() time.Time {
	if p.Now != nil {
		return p.Now()
	}
	return timeutil.Now()
}

func (p *Planner) setting(ctx context.Context, key string, fallback any) (any, error) {
	var raw sql.NullString
	err := p.DB.QueryRowContext(ctx, "SELECT value_json FROM app_settings WHERE key=?", key).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return fallback, nil
	}
	if err != nil {
		return nil, err
	}
	if !raw.Valid {
		return nil, nil
	}
	var v any
	if err = json.Unmarshal([]byte(raw.String), &v); err != nil {
		return nil, err
	}
	return v, nil
}

func planTruthy(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case bool:
		return x
	case float64:
		return x != 0
	case string:
		return x != ""
	case []any:
		return len(x) > 0
	case map[string]any:
		return len(x) > 0
	}
	return true
}

var errNoRegions = errors.New("未启用任何监控地区：请先在「我的关注」页勾选需要关注的地区")

func (p *Planner) Regions(ctx context.Context, requested []string) ([]Region, error) {
	rows, err := p.DB.QueryContext(ctx, "SELECT code,currency,enabled FROM crawl_regions ORDER BY sort,code")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	all := map[string]Region{}
	enabled := []Region{}
	for rows.Next() {
		var r Region
		var on bool
		if err = rows.Scan(&r.Code, &r.Currency, &on); err != nil {
			return nil, err
		}
		r.Code = strings.ToLower(r.Code)
		all[r.Code] = r
		if on {
			enabled = append(enabled, r)
		}
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	if len(requested) == 0 {
		if len(enabled) == 0 {
			return nil, errNoRegions
		}
		return enabled, nil
	}
	out := []Region{}
	seen := map[string]bool{}
	for _, code := range requested {
		code = strings.ToLower(strings.TrimSpace(code))
		if code == "" {
			continue
		}
		r, ok := all[code]
		if !ok {
			return nil, fmt.Errorf("未知区服代码: %s", code)
		}
		if !seen[code] {
			seen[code] = true
			out = append(out, r)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("区服参数为空")
	}
	return out, nil
}

const planActiveMonitor = `SELECT s.target_id,MAX(s.priority) AS priority FROM monitor_sources s
 JOIN monitor_targets t ON t.target_type=s.target_type AND t.target_id=s.target_id
 WHERE s.target_type='game' AND s.active=1 AND NOT EXISTS
 (SELECT 1 FROM monitor_exclusions e WHERE e.target_type=s.target_type AND e.target_id=s.target_id AND e.active=1)
 GROUP BY s.target_id`

const catalogIDs = "SELECT g.appid FROM games g " + catalogFilter
const catalogFilter = `WHERE NOT EXISTS(SELECT 1 FROM catalog_removals cr WHERE cr.appid=g.appid) AND g.removed_at IS NULL AND g.free_kind IS NULL AND COALESCE(g.is_imported,0)=0
 AND NOT EXISTS(SELECT 1 FROM monitor_sources s WHERE s.target_type='game' AND s.target_id=g.appid AND s.active=1)
 AND NOT EXISTS(SELECT 1 FROM monitor_exclusions e WHERE e.target_type='game' AND e.target_id=g.appid AND e.active=1)`

func (p *Planner) weeklyCatalog(ctx context.Context, hours int) ([]int64, error) {
	cfg, err := discovery.LoadConfig(ctx, p.DB)
	if err != nil {
		return nil, err
	}
	ids, err := p.planIDs(ctx, `WITH recent AS (
 SELECT CAST(a.value AS INTEGER) AS appid, c.started_at AS attempted FROM price_cycles c,
 json_each(CASE WHEN json_valid(c.specs_json) THEN c.specs_json ELSE '[]' END) j,
 json_each(j.value,'$.resolved_appids') a
 WHERE c.started_at>=? AND json_extract(j.value,'$.scope')='catalog'
 AND json_extract(j.value,'$.execution.state')='done'
 ), ranked AS (
 SELECT g.appid, NULL AS attempted,
 (coalesce(g.header_image,'')='' OR g.type IS NULL OR (g.type='GAME' AND g.positive_rate IS NULL)
 OR coalesce(g.developers,'[]')='[]' OR coalesce(g.publishers,'[]')='[]') AS incomplete,g.updated_at
 FROM games g `+catalogFilter+`
 UNION ALL SELECT appid,attempted,NULL,NULL FROM recent
 ) SELECT appid FROM ranked GROUP BY appid HAVING max(incomplete) IS NOT NULL
 ORDER BY max(attempted),CASE WHEN ? THEN max(incomplete) END DESC,max(updated_at),appid`, p.planNow().AddDate(0, 0, -cfg.CatalogDays).Format("2006-01-02 15:04:05"), cfg.MissingFirst)
	rounds := max(1, 24*cfg.CatalogDays/max(1, hours))
	return ids[:(len(ids)+rounds-1)/rounds], err
}

func (p *Planner) ResolveScope(ctx context.Context, scope string, ids []int64) ([]int64, error) {
	if scope == "appids" {
		return append([]int64{}, ids...), nil
	}
	var query string
	switch scope {
	case "pool":
		query = `WITH active AS (` + planActiveMonitor + `) SELECT a.target_id FROM active a LEFT JOIN games g ON g.appid=a.target_id
 WHERE COALESCE(g.free_kind,'')!='f2p' ORDER BY a.priority DESC,
 (COALESCE(g.hl_flag,0)>0 OR EXISTS(SELECT 1 FROM game_current_prices p WHERE p.appid=a.target_id AND p.discount_percent>0)) DESC,a.target_id`
	case "catalog":
		query = catalogIDs + " ORDER BY g.appid"
	case "wishlist", "wishlist_only", "owned":
		filter := ""
		if scope == "wishlist_only" {
			filter = " AND w.owned=0"
		}
		if scope == "owned" {
			filter = " AND w.owned=1"
		}
		query = `SELECT w.appid FROM wishlist_items w LEFT JOIN games g ON g.appid=w.appid WHERE w.active=1` + filter + `
 AND COALESCE(g.free_kind,'')!='f2p' GROUP BY w.appid ORDER BY MAX(w.manual) DESC,
 MAX(w.manual OR w.wishlisted) DESC,(COALESCE(g.hl_flag,0)>0 OR EXISTS
 (SELECT 1 FROM game_current_prices p WHERE p.appid=w.appid AND p.discount_percent>0)) DESC,w.appid`
	case "discounts", "specials":
		enabled, err := p.setting(ctx, "fetch.boards", true)
		if err != nil {
			return nil, err
		}
		if !planTruthy(enabled) {
			return []int64{}, nil
		}
		if p.Board == nil {
			return nil, fmt.Errorf("榜单获取尚未接入")
		}
		board, err := p.Board(ctx, "specials")
		if err != nil {
			return nil, err
		}
		query = `SELECT target_id FROM monitor_targets WHERE target_type='game' UNION SELECT appid FROM games WHERE free_kind='f2p' UNION SELECT appid FROM catalog_removals`
		if scope == "specials" {
			query += ` UNION SELECT appid FROM games WHERE removed_at IS NULL AND free_kind IS NULL`
		}
		excluded, err := p.planIDs(ctx, query)
		if err != nil {
			return nil, err
		}
		blocked := map[int64]bool{}
		for _, id := range excluded {
			blocked[id] = true
		}
		out := []int64{}
		for _, id := range board {
			if !blocked[id] {
				blocked[id] = true
				out = append(out, id)
			}
		}
		return out, nil
	default:
		return nil, fmt.Errorf("未知 scope: %s", scope)
	}
	return p.planIDs(ctx, query)
}

func (p *Planner) clearEmptyRegionRows(ctx context.Context, missingCutoff, blockedCutoff string) error {
	deleted := int64(0)
	err := p.Gate.WithWrite(ctx, store.PriorityBackground, func(conn *sql.Conn) error {
		result, e := conn.ExecContext(ctx, `DELETE FROM game_current_prices WHERE region_code='' AND
 ((price_status='missing' AND updated_at<?) OR (price_status='blocked' AND updated_at<?))`,
			missingCutoff, blockedCutoff)
		if e != nil {
			return e
		}
		deleted, e = result.RowsAffected()
		return e
	})
	if err != nil {
		return err
	}
	if deleted > 0 && p.Log != nil {
		p.Log("已清除 %d 行空区的补抓尝试痕迹 │ 行数=%d", deleted, deleted)
	}
	return nil
}

func (p *Planner) planIDs(ctx context.Context, query string, args ...any) ([]int64, error) {
	rows, err := p.DB.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := []int64{}
	for rows.Next() {
		var id int64
		if err = rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func planSpecKey(s Spec) string {
	kind := s.Kind
	if kind == "manual" || kind == "scheduled" {
		kind = ""
	}
	v := map[string]any{}
	if s.Scope != "" {
		v["scope"] = s.Scope
	}
	if kind != "" {
		v["kind"] = kind
	}
	if len(s.AppIDs) > 0 {
		v["appids"] = s.AppIDs
	}
	raw, _ := json.Marshal(v)
	return string(raw)
}

func (p *Planner) DefaultSpecs(ctx context.Context, full bool) ([]Spec, error) {
	keys := []string{"crawl.queue_missing", "crawl.queue_pool", "crawl.catalog_refresh", "crawl.queue_discounts"}
	fallbacks := []any{true, true, true, true}
	v := make([]any, len(keys))
	for i, key := range keys {
		var err error
		v[i], err = p.setting(ctx, key, fallbacks[i])
		if err != nil {
			return nil, err
		}
	}
	catalog := v[2]
	out := []Spec{}
	if !full && planTruthy(v[0]) {
		out = append(out, Spec{Kind: "missing"})
	}
	if planTruthy(v[1]) {
		out = append(out, Spec{Scope: "pool"})
	}
	if !full && !planTruthy(catalog) && planTruthy(v[3]) {
		out = append(out, Spec{Scope: "discounts", Kind: "discounts"})
	}
	if full || planTruthy(catalog) {
		out = append(out, Spec{Scope: "catalog"})
	}
	if !full && planTruthy(catalog) {
		out = append(out, Spec{Scope: "specials", Kind: "specials_backfill"})
	}
	history, err := readCycleHistory(ctx, p.DB, `SELECT id,specs_json,0 FROM price_cycles WHERE specs_json IS NOT NULL ORDER BY id`)
	if err != nil {
		return nil, err
	}
	order := resolveCycleStages(history).order
	rank := map[string]int{}
	for i, key := range order {
		rank[key] = i
	}
	slices.SortStableFunc(out, func(a, b Spec) int {
		ra, ok := rank[planSpecKey(a)]
		if !ok {
			ra = len(rank)
		}
		rb, ok := rank[planSpecKey(b)]
		if !ok {
			rb = len(rank)
		}
		return cmp.Compare(ra, rb)
	})
	// 手动全量先更新所选游戏，再补剩余缺价与榜单。
	if full {
		if planTruthy(v[0]) {
			out = append(out, Spec{Kind: "missing"})
		}
		if planTruthy(catalog) {
			out = append(out, Spec{Scope: "specials", Kind: "specials_backfill"})
		}
	}
	return out, nil
}

const jobTargetResultsSQL = `WITH target_jobs AS MATERIALIZED (
 SELECT id,json_extract(stats_json,'$.targets.appids') appids,json_extract(stats_json,'$.targets.regions') regions,
 json_extract(stats_json,'$.targets.tasks') tasks,replace(json_extract(stats_json,'$.targetStartedAt'),'T',' ') threshold
 FROM crawl_jobs WHERE status IN ('failed','interrupted')
 AND NOT EXISTS(SELECT 1 FROM price_cycles c WHERE c.id=crawl_jobs.cycle_id AND c.status='cancelled')
 AND CASE WHEN json_valid(stats_json) THEN json_type(stats_json,'$.targets')='object'
     AND json_extract(stats_json,'$.targetStartedAt') IS NOT NULL END
 AND (?1 IS NULL OR id IN (SELECT value FROM json_each(?1)))
), units AS (
 SELECT j.id job_id,CAST(a.value AS INTEGER) appid,upper(r.value) region,j.threshold FROM target_jobs j,json_each(j.appids) a,json_each(j.regions) r
 UNION ALL SELECT j.id,CAST(a.value AS INTEGER),upper(json_extract(t.value,'$.region')),j.threshold FROM target_jobs j,json_each(j.tasks) t,json_each(t.value,'$.appids') a
), target_bounds AS MATERIALIZED (
 SELECT MIN(threshold) AS min_t FROM target_jobs
), skipped AS (
 SELECT s.value unit,MAX(replace(json_extract(j.stats_json,'$.targetStartedAt'),'T',' ')) threshold
 FROM target_bounds tb,crawl_jobs j,json_each(CASE WHEN json_valid(j.stats_json) THEN j.stats_json END,'$.skipUnits') s
 WHERE tb.min_t IS NOT NULL AND j.stats_json LIKE '%"skipUnits"%' AND CASE WHEN json_valid(j.stats_json) THEN replace(json_extract(j.stats_json,'$.targetStartedAt'),'T',' ') >= tb.min_t END
 GROUP BY s.value
), unit_results AS (
 SELECT u.*,CASE WHEN (p.price_status IN ('ok','locked','missing','blocked')
     AND (p.updated_at>=u.threshold OR p.last_success_at>=u.threshold)) OR s.threshold>=u.threshold THEN 1 ELSE 0 END settled
 FROM units u
 LEFT JOIN game_current_prices p ON p.appid=u.appid AND p.region_code=u.region
 LEFT JOIN skipped s ON s.unit=CAST(u.appid AS TEXT)||':'||u.region
)`

type missingUnit struct {
	id int64
	cc string
}

const missingUnitLimit = 8000

func (p *Planner) Missing(ctx context.Context, cooldown time.Duration) ([]TargetBatch, error) {
	tasks, _, err := p.missingWithAny(ctx, cooldown)
	return tasks, err
}

func (p *Planner) missingWithAny(ctx context.Context, cooldown time.Duration) ([]TargetBatch, bool, error) {
	return p.planMissing(ctx, cooldown, false)
}

func (p *Planner) planMissing(ctx context.Context, cooldown time.Duration, manual bool) ([]TargetBatch, bool, error) {
	limit := missingUnitLimit
	if manual {
		limit = math.MaxInt
	}
	now := p.planNow().In(timeutil.Beijing)
	format := "2006-01-02 15:04:05.000000"
	cutoff0 := now.Format(format)
	cutoffCooldown := now.Add(-cooldown).Format(format)
	blockedCutoff := now.Add(-7 * 24 * time.Hour).Format(format)
	// 空区行无对应区服，过冷却即清理以免长期占位。
	if err := p.clearEmptyRegionRows(ctx, cutoffCooldown, blockedCutoff); err != nil {
		return nil, false, err
	}
	excluded, err := p.planIDs(ctx, `SELECT t.target_id FROM monitor_targets t WHERE t.target_type='game' AND NOT ? AND
 NOT EXISTS(SELECT 1 FROM monitor_sources s WHERE s.target_type=t.target_type AND s.target_id=t.target_id AND s.active=1)
 UNION SELECT target_id FROM monitor_exclusions WHERE target_type='game' AND active=1
 UNION SELECT appid FROM catalog_removals
 UNION SELECT appid FROM games WHERE removed_at IS NOT NULL OR free_kind='f2p' OR COALESCE(is_imported,0)=1 OR UPPER(COALESCE(type,'')) IN ('COMING_SOON','MUSIC','DEMO','MOD','TOOL')`, manual)
	if err != nil {
		return nil, false, err
	}
	blocked := make(map[int64]bool, len(excluded))
	for _, id := range excluded {
		blocked[id] = true
	}
	picked := map[missingUnit]bool{}
	hasAny := false
	rows, err := p.DB.QueryContext(ctx, `SELECT appid,region_code,price_status,CAST(updated_at AS TEXT) FROM (
 SELECT appid,region_code,price_status,updated_at FROM game_current_prices WHERE (price_status='missing' OR (price_status IN ('ok','locked') AND attempt_outcome='failed')) AND region_code!='' AND updated_at<?
 UNION ALL
 SELECT appid,region_code,price_status,updated_at FROM game_current_prices WHERE price_status='blocked' AND region_code!='' AND updated_at<?
 UNION ALL
 SELECT g.appid,upper(r.code),'missing','' FROM games g CROSS JOIN crawl_regions r
 WHERE ? AND r.enabled=1 AND g.type IN ('GAME','DLC') AND g.free_kind IS NULL AND g.removed_at IS NULL AND COALESCE(g.is_imported,0)=0
 AND EXISTS(SELECT 1 FROM game_current_prices v WHERE v.appid=g.appid AND v.price IS NOT NULL)
 AND NOT EXISTS(SELECT 1 FROM game_current_prices u WHERE u.appid=g.appid AND u.region_code=upper(r.code))
) ORDER BY updated_at`, cutoff0, blockedCutoff, manual)
	if err != nil {
		return nil, false, err
	}
	for rows.Next() {
		var id int64
		var rc, status, updatedAt string
		if e := rows.Scan(&id, &rc, &status, &updatedAt); e != nil {
			rows.Close()
			return nil, false, e
		}
		cc := strings.ToLower(rc)
		if blocked[id] || cc == "" {
			continue
		}
		hasAny = true
		if (status == "blocked" || updatedAt < cutoffCooldown) && len(picked) < limit {
			picked[missingUnit{id: id, cc: cc}] = true
		}
	}
	if err = rows.Err(); err != nil {
		rows.Close()
		return nil, false, err
	}
	rows.Close()

	if len(picked) < limit {
		extra, extraAny, e := p.unobservedUnits(ctx, blocked, picked, cutoff0, cutoffCooldown, limit-len(picked))
		if e != nil {
			return nil, false, e
		}
		if extraAny {
			hasAny = true
		}
		for _, u := range extra {
			picked[u] = true
		}
	}
	units := make([]missingUnit, 0, len(picked))
	for u := range picked {
		units = append(units, u)
	}
	slices.SortFunc(units, func(a, b missingUnit) int {
		if c := cmp.Compare(a.id, b.id); c != 0 {
			return c
		}
		return cmp.Compare(a.cc, b.cc)
	})
	byRegion := map[string][]int64{}
	for _, u := range units {
		byRegion[u.cc] = append(byRegion[u.cc], u.id)
	}
	codes := make([]string, 0, len(byRegion))
	for cc := range byRegion {
		codes = append(codes, cc)
	}
	slices.Sort(codes)
	out := make([]TargetBatch, 0, len(codes))
	for _, cc := range codes {
		ids := byRegion[cc]
		for i := 0; i < len(ids); i += 300 {
			end := i + 300
			if end > len(ids) {
				end = len(ids)
			}
			out = append(out, TargetBatch{AppIDs: ids[i:end], Region: cc})
		}
	}
	return out, hasAny, nil
}

func (p *Planner) unobservedUnits(ctx context.Context, blocked map[int64]bool, picked map[missingUnit]bool, cutoff0, cutoffCooldown string, limit int) ([]missingUnit, bool, error) {
	type packedUnit struct {
		appid int64
		reg   uint16
	}
	type unitThreshold struct {
		maxAll    string
		maxRepair string
	}
	regionIdx := map[string]uint16{}
	lowerRegions := []string{""}
	internRegion := func(raw string) uint16 {
		upper := strings.ToUpper(raw)
		if upper == "" {
			return 0
		}
		if idx, ok := regionIdx[upper]; ok {
			return idx
		}
		idx := uint16(len(lowerRegions))
		regionIdx[upper] = idx
		lowerRegions = append(lowerRegions, strings.ToLower(upper))
		return idx
	}
	units := map[packedUnit]unitThreshold{}
	minT := ""
	addUnit := func(id int64, reg uint16, th string, inRepair bool) {
		if reg == 0 || blocked[id] || picked[missingUnit{id: id, cc: lowerRegions[reg]}] {
			return
		}
		k := packedUnit{appid: id, reg: reg}
		cur := units[k]
		if th > cur.maxAll {
			cur.maxAll = th
		}
		if inRepair && th > cur.maxRepair {
			cur.maxRepair = th
		}
		units[k] = cur
	}
	err := derived.VisitPriceTargets(ctx, p.DB, cutoff0, func(ids []int64, regions []string, th string) {
		if minT == "" || th < minT {
			minT = th
		}
		inRepair := th < cutoffCooldown
		for _, r := range regions {
			reg := internRegion(r)
			for _, id := range ids {
				addUnit(id, reg, th, inRepair)
			}
		}
	})
	if err != nil {
		return nil, false, err
	}
	if len(units) == 0 {
		return nil, false, nil
	}

	settle := func(id int64, reg uint16, obs string) {
		if reg == 0 || obs == "" {
			return
		}
		k := packedUnit{appid: id, reg: reg}
		cur, ok := units[k]
		if !ok {
			return
		}
		if obs >= cur.maxAll {
			delete(units, k)
		} else if cur.maxRepair != "" && obs >= cur.maxRepair {
			cur.maxRepair = ""
			units[k] = cur
		}
	}

	err = derived.VisitPriceSkips(ctx, p.DB, minT, func(skipTh string, list []string) bool {
		for _, entry := range list {
			idStr, regStr, ok := strings.Cut(entry, ":")
			if !ok {
				continue
			}
			reg := regionIdx[regStr]
			if reg == 0 {
				continue
			}
			id, e := strconv.ParseInt(idStr, 10, 64)
			if e != nil || strconv.FormatInt(id, 10) != idStr {
				continue
			}
			settle(id, reg, skipTh)
		}
		return len(units) > 0
	})
	if err != nil || len(units) == 0 {
		return nil, false, err
	}
	priceRows, err := p.DB.QueryContext(ctx, `SELECT appid,region_code,COALESCE(CAST(updated_at AS TEXT),''),COALESCE(CAST(last_success_at AS TEXT),'')
 FROM game_current_prices WHERE price_status IN ('ok','locked','missing','blocked') AND (updated_at>=? OR last_success_at>=?)`, minT, minT)
	if err != nil {
		return nil, false, err
	}
	for priceRows.Next() {
		var id int64
		var rc, ua, lsa string
		if e := priceRows.Scan(&id, &rc, &ua, &lsa); e != nil {
			priceRows.Close()
			return nil, false, e
		}
		reg := regionIdx[rc]
		if reg == 0 {
			continue
		}
		obs := ua
		if lsa > obs {
			obs = lsa
		}
		settle(id, reg, obs)
		if len(units) == 0 {
			break
		}
	}
	if err = priceRows.Err(); err != nil {
		priceRows.Close()
		return nil, false, err
	}
	priceRows.Close()
	if len(units) == 0 {
		return nil, false, nil
	}

	rem := make([]missingUnit, 0, min(len(units), limit))
	for k, th := range units {
		if th.maxRepair != "" {
			rem = append(rem, missingUnit{id: k.appid, cc: lowerRegions[k.reg]})
		}
	}
	slices.SortFunc(rem, func(a, b missingUnit) int {
		if c := cmp.Compare(a.id, b.id); c != 0 {
			return c
		}
		return cmp.Compare(a.cc, b.cc)
	})
	if len(rem) > limit {
		rem = rem[:limit]
	}
	return rem, true, nil
}
