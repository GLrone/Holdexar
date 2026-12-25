package notifications

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"holdexar/server-go/internal/httpx"
	"holdexar/server-go/internal/metadata"
	"holdexar/server-go/internal/store"
	"holdexar/server-go/internal/timeutil"
)

const inboxReadAtKey = "inbox.read_at"

type inboxItem struct {
	ID              string  `json:"id"`
	Category        string  `json:"category"` // new_low | low_match | drop | discount | free | watch_update | system_error
	EventType       string  `json:"eventType"`
	AppID           *int64  `json:"appid,omitempty"`
	GameName        string  `json:"gameName,omitempty"`
	NameEn          string  `json:"nameEn,omitempty"`
	HeaderImage     string  `json:"headerImage,omitempty"`
	Region          string  `json:"region,omitempty"`
	BeforePriceText string  `json:"beforePriceText,omitempty"`
	AfterPriceText  string  `json:"afterPriceText,omitempty"`
	Source          string  `json:"source"`
	Title           string  `json:"title"`
	Detail          string  `json:"detail,omitempty"`
	OccurredAt      string  `json:"occurredAt"`
	Unread          bool    `json:"unread"`
	ActionRoute     string  `json:"actionRoute"`
	ActionURL       string  `json:"actionUrl,omitempty"`
	Retryable       bool    `json:"retryable,omitempty"`
	JobID           *int64  `json:"jobId,omitempty"`
	JobKind         *string `json:"jobKind,omitempty"`
}

type inboxGroup struct {
	Category    string      `json:"category"`
	Items       []inboxItem `json:"items"`
	UnreadCount int         `json:"unreadCount"`
	HasMore     bool        `json:"hasMore"`
}

// 收件箱分类即展示顺序：新史低只收创新低，追平史低单独一类；降价只收原价永降，普通折扣归打折。
var inboxCategories = []string{"new_low", "low_match", "drop", "discount", "free", "watch_update", "system_error"}

// 原价调整在降价里只取下调、在关注动态里只取上调，所以同时出现在两类里。
var priceEventCategoryTypes = map[string][]string{
	"new_low":      {"NEW_HISTORICAL_LOW"},
	"low_match":    {"HISTORICAL_LOW_MATCH"},
	"drop":         {"PERMANENT_PRICE_CHANGE"},
	"discount":     {"PRICE_DROP"},
	"free":         {"FREE_PROMO"},
	"watch_update": {"PRICE_INCREASE", "REGION_LOCKED", "REGION_UNLOCKED", "PRICE_UNAVAILABLE", "PRICE_RESTORED", "REMOVED", "PERMANENT_PRICE_CHANGE"},
}

// 三类内容事实互斥划分、各取最近记录，避免捆绑包之类的大量事实挤掉喜加一。
var factNoticeScopes = map[string]string{
	"free":         `(source='epic_free' OR kind IN ('free_rotation','steam_free'))`,
	"system_error": `(source='alerts' AND kind<>'security_mail_test')`,
	"watch_update": `NOT (source='epic_free' OR kind IN ('free_rotation','steam_free')) AND NOT (source='alerts' AND kind<>'security_mail_test')`,
}

func (h *handler) registerInbox(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/inbox", h.getInbox)
	if h.options.Gate != nil {
		mux.HandleFunc("POST /api/v1/inbox/read", h.markInboxRead)
	}
}

// grouped=1 按类返回、每类各自取最近 limit 条；否则合并为按时间排序的单列表。
func (h *handler) getInbox(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	category := strings.TrimSpace(q.Get("category"))
	if category == "" {
		category = "all"
	}
	if category != "all" && !slices.Contains(inboxCategories, category) {
		httpx.WriteValidationError(w, "无效的收件箱分类")
		return
	}
	one, maxLimit := int64(1), int64(200)
	limit, _, err := httpx.QueryInt(q, "limit", 60, &one, &maxLimit)
	if err != nil {
		httpx.WriteValidationError(w, err.Error())
		return
	}

	readAt := h.readInboxReadAt(r.Context())
	wanted := inboxCategories
	if category != "all" {
		wanted = []string{category}
	}
	groups := make([]inboxGroup, 0, len(wanted))
	unreadCount := 0
	unreadCategories := 0
	for _, cat := range wanted {
		items, more, err := h.inboxCategory(r.Context(), cat, readAt, int(limit))
		if err != nil {
			httpx.WriteJSON(w, http.StatusInternalServerError, httpx.DetailNull())
			return
		}
		if len(items) == 0 {
			continue
		}
		count := 0
		for i := range items {
			if items[i].Unread {
				count++
			}
		}
		unreadCount += count
		if count > 0 {
			unreadCategories++
		}
		groups = append(groups, inboxGroup{Category: cat, Items: items, UnreadCount: count, HasMore: more})
	}
	if q.Get("grouped") == "1" {
		httpx.WriteJSON(w, http.StatusOK, map[string]any{
			"groups": groups, "unreadCount": unreadCategories, "readAt": emptyToNil(readAt),
		})
		return
	}
	items := make([]inboxItem, 0, int(limit))
	hasMore := false
	for _, group := range groups {
		items = append(items, group.Items...)
		hasMore = hasMore || group.HasMore
	}
	slices.SortStableFunc(items, byNewest)
	hasMore = hasMore || len(items) > int(limit)
	if len(items) > int(limit) {
		items = items[:int(limit)]
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"items": items, "unreadCount": unreadCount, "readAt": emptyToNil(readAt), "hasMore": hasMore,
	})
}

// isAfterWatermark 判断记录时间是否严格晚于已读水位线；未设水位线时全部视为未读。
func isAfterWatermark(occurredAt, readAt string) bool {
	if readAt == "" {
		return true
	}
	ot, okO := timeutil.ParseStored(occurredAt)
	rt, okR := timeutil.ParseStored(readAt)
	if okO && okR {
		return ot.After(rt)
	}
	return occurredAt > readAt
}

// 每类各自取最近 limit 条；设过已读水位线后仅保留水位线之后的新消息，避免已读消息反复出现。
func (h *handler) inboxCategory(ctx context.Context, category, readAt string, limit int) ([]inboxItem, bool, error) {
	items, more, err := h.inboxSourceItems(ctx, category, readAt, limit)
	if err != nil {
		return nil, false, err
	}
	filtered := make([]inboxItem, 0, len(items))
	for _, item := range items {
		if item.Category != category {
			continue
		}
		if !isAfterWatermark(item.OccurredAt, readAt) {
			continue
		}
		item.Unread = true
		filtered = append(filtered, item)
	}
	filtered = mergeRegions(filtered)
	slices.SortStableFunc(filtered, byNewest)
	if len(filtered) > limit {
		filtered, more = filtered[:limit], true
	}
	return filtered, more, nil
}

// 各来源多取一条判断是否还有更多，供前端继续加载；命中已读水位线即截断并标记无更多。
func (h *handler) inboxSourceItems(ctx context.Context, category, readAt string, limit int) ([]inboxItem, bool, error) {
	take := max(limit*12, 60)
	items, exhausted, err := h.priceEventItems(ctx, category, readAt, limit, take)
	if err != nil {
		return nil, false, err
	}
	more := !exhausted
	if _, ok := factNoticeScopes[category]; ok {
		notices, err := h.queryFactNoticeInbox(ctx, limit+1, category)
		if err != nil {
			return nil, false, err
		}
		unreadNotices := filterAfterWatermark(notices, readAt)
		more = more || len(unreadNotices) > limit
		items = append(items, unreadNotices...)
	}
	switch category {
	case "watch_update":
		alerts, err := h.queryAlertEventInbox(ctx, take+1)
		if err != nil {
			return nil, false, err
		}
		unreadAlerts := filterAfterWatermark(alerts, readAt)
		more = more || len(unreadAlerts) > take
		items = append(items, unreadAlerts...)
		passItems, err := h.passInbox(ctx, limit+1)
		if err != nil {
			return nil, false, err
		}
		items = append(items, passItems...)
	case "system_error":
		most := min(limit, 20)
		failures, err := h.querySystemErrorInbox(ctx, most+1)
		if err != nil {
			return nil, false, err
		}
		unreadFailures := filterAfterWatermark(failures, readAt)
		more = more || len(unreadFailures) > most
		items = append(items, unreadFailures[:min(len(unreadFailures), most)]...)
	}
	return items, more, nil
}

func filterAfterWatermark(items []inboxItem, readAt string) []inboxItem {
	if readAt == "" {
		return items
	}
	out := make([]inboxItem, 0, len(items))
	for _, it := range items {
		if isAfterWatermark(it.OccurredAt, readAt) {
			out = append(out, it)
		}
	}
	return out
}

// 每款游戏在每个地区各记一条：先多取再按游戏合并，合并后不足 limit 条且未触达已读水位线才继续扩大取数。
func (h *handler) priceEventItems(ctx context.Context, category, readAt string, limit, take int) ([]inboxItem, bool, error) {
	types := priceEventCategoryTypes[category]
	for size, most := take, take*16; ; size *= 4 {
		items, err := h.queryPriceEventInbox(ctx, category, types, size)
		if err != nil {
			return nil, false, err
		}
		unread := filterAfterWatermark(items, readAt)
		reachedWatermark := readAt != "" && len(unread) < len(items)
		if len(mergeRegions(unread)) >= limit || len(items) < size || reachedWatermark || size >= most {
			return unread, len(items) < size || reachedWatermark, nil
		}
	}
}

func byNewest(a, b inboxItem) int {
	if c := cmp.Compare(b.OccurredAt, a.OccurredAt); c != 0 {
		return c
	}
	return cmp.Compare(b.ID, a.ID)
}

// byMergePreference 同游戏多地区合并排序：时间新者优先；同轮采集（时间相差 ≤2 秒）优先展示国区价格。
func byMergePreference(candidate, current inboxItem) bool {
	ct, okC := timeutil.ParseStored(candidate.OccurredAt)
	et, okE := timeutil.ParseStored(current.OccurredAt)
	if okC && okE {
		diff := ct.Sub(et)
		if diff < 0 {
			diff = -diff
		}
		if diff <= 2*time.Second {
			cCN := strings.EqualFold(candidate.Region, "CN")
			eCN := strings.EqualFold(current.Region, "CN")
			if cCN != eCN {
				return cCN
			}
		}
	}
	return byNewest(candidate, current) < 0
}

// 同一款游戏在每个地区各有一条同类事件，合并成一条：保留代表条并标注地区数。
func mergeRegions(items []inboxItem) []inboxItem {
	type entry struct {
		item    inboxItem
		regions map[string]bool
	}
	entries := map[string]*entry{}
	for _, item := range items {
		key := item.ID
		if item.Source == "price_monitor" || item.Source == "alert_rule" {
			var appid int64
			if item.AppID != nil {
				appid = *item.AppID
			}
			key = fmt.Sprintf("%s|%d|%s", item.Source, appid, item.EventType)
		}
		e, ok := entries[key]
		if !ok {
			e = &entry{item: item, regions: map[string]bool{}}
			entries[key] = e
		}
		e.regions[item.Region] = true
		if e.item.Unread {
			item.Unread = true
		}
		if byMergePreference(item, e.item) {
			e.item = item
		}
	}
	out := make([]inboxItem, 0, len(entries))
	for _, e := range entries {
		if len(e.regions) > 1 {
			e.item.Detail += fmt.Sprintf(" · %d 个地区", len(e.regions))
		}
		out = append(out, e.item)
	}
	return out
}

func (h *handler) markInboxRead(w http.ResponseWriter, r *http.Request) {
	now := h.now()
	nowStr := timeutil.FormatISO(timeutil.FormatMicro(now))
	raw, _ := json.Marshal(nowStr)
	err := h.options.Gate.WithWrite(r.Context(), store.PriorityInteractive, func(conn *sql.Conn) error {
		_, e := conn.ExecContext(r.Context(),
			`INSERT INTO app_settings(key, value_json, updated_at) VALUES(?,?,?)
			 ON CONFLICT(key) DO UPDATE SET value_json=excluded.value_json, updated_at=excluded.updated_at`,
			inboxReadAtKey, string(raw), timeutil.FormatMicro(now))
		return e
	})
	if err != nil {
		httpx.WriteJSON(w, http.StatusInternalServerError, httpx.DetailNull())
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "readAt": nowStr})
}

func (h *handler) readInboxReadAt(ctx context.Context) string {
	val, ok, err := h.settingValue(ctx, inboxReadAtKey)
	if err != nil || !ok {
		return ""
	}
	s, _ := val.(string)
	return strings.TrimSpace(s)
}

const priceEventInboxFrom = `
		SELECT p.id, p.appid, COALESCE(NULLIF(g.name_cn,''), g.name, ''), COALESCE(g.header_image,''),
		       UPPER(COALESCE(p.region_code,'')), p.event_type, COALESCE(p.previous_json,''), COALESCE(p.current_json,''),
		       CAST(p.occurred_at AS TEXT)
		FROM price_events p
		LEFT JOIN games g ON g.appid = p.appid
		WHERE p.event_type = ?`

// 原价下调由两份载荷的原价在库内比较。
const priceCutPredicate = `CAST(json_extract(p.current_json,'$.originalPrice') AS INTEGER) < CAST(json_extract(p.previous_json,'$.originalPrice') AS INTEGER)`

// 同一次变价会同时记一条现价下降和一条创/平史低，后者已归新史低或史低。
const lowSiblingExists = `EXISTS (SELECT 1 FROM price_events n WHERE n.appid = p.appid AND n.occurred_at = p.occurred_at
		AND n.event_type IN ('NEW_HISTORICAL_LOW','HISTORICAL_LOW_MATCH') AND COALESCE(n.region_code,'') = COALESCE(p.region_code,''))`

const priceEventInboxTail = ` ORDER BY p.occurred_at DESC, p.id DESC LIMIT ?`

const (
	priceEventInboxSQL = priceEventInboxFrom + priceEventInboxTail

	// 原价上调与下调在库内分开取，连续的上调挤不掉下调，反之亦然。
	priceCutInboxSQL   = priceEventInboxFrom + ` AND ` + priceCutPredicate + priceEventInboxTail
	priceRaiseInboxSQL = priceEventInboxFrom + ` AND NOT (` + priceCutPredicate + `)` + priceEventInboxTail

	// 打折只收普通折扣：原价下调与创/平史低的那次现价下降已各归其类。
	discountInboxSQL = priceEventInboxFrom + ` AND NOT (` + priceCutPredicate + `) AND NOT ` + lowSiblingExists + priceEventInboxTail
)

func (h *handler) queryPriceEventInbox(ctx context.Context, category string, types []string, limit int) ([]inboxItem, error) {
	if len(types) == 0 || !hasTable(ctx, h.db, "price_events") {
		return nil, nil
	}
	var out []inboxItem
	for _, evType := range types {
		var rows *sql.Rows
		var err error
		switch {
		case evType == "PERMANENT_PRICE_CHANGE" && category == "drop":
			rows, err = h.db.QueryContext(ctx, priceCutInboxSQL, evType, limit)
		case evType == "PERMANENT_PRICE_CHANGE" && category == "watch_update":
			rows, err = h.db.QueryContext(ctx, priceRaiseInboxSQL, evType, limit)
		case evType == "PRICE_DROP":
			rows, err = h.db.QueryContext(ctx, discountInboxSQL, evType, limit)
		default:
			rows, err = h.db.QueryContext(ctx, priceEventInboxSQL, evType, limit)
		}
		if err != nil {
			return nil, err
		}
		items, err := scanPriceEvents(rows)
		rows.Close()
		if err != nil {
			return nil, err
		}
		out = append(out, items...)
	}
	return out, nil
}

func scanPriceEvents(rows *sql.Rows) ([]inboxItem, error) {
	var out []inboxItem
	for rows.Next() {
		var id, appid int64
		var name, header, region, evType, prevRaw, curRaw string
		var occurredAt sql.NullString
		if err := rows.Scan(&id, &appid, &name, &header, &region, &evType, &prevRaw, &curRaw, &occurredAt); err != nil {
			return nil, err
		}
		if !occurredAt.Valid || occurredAt.String == "" {
			continue
		}
		prev := decodeJSONMap(prevRaw)
		cur := decodeJSONMap(curRaw)
		currency := CurrencyForRegion(region)
		if currency == "" {
			currency = "CNY"
		}
		beforeTxt, afterTxt := priceEventPair(evType, currency, prev, cur)
		cat := classifyPriceEvent(evType, prev, cur)
		detail := eventLabel(evType)
		if evType == "PERMANENT_PRICE_CHANGE" {
			detail = "原价上调"
			if cat == "drop" {
				detail = "原价下调"
			}
		}
		title := name
		if title == "" {
			title = fmt.Sprintf("AppID %d", appid)
		}
		if header == "" && appid > 0 {
			header = fmt.Sprintf("https://shared.akamai.steamstatic.com/store_item_assets/steam/apps/%d/header.jpg", appid)
		}
		aid := appid
		out = append(out, inboxItem{
			ID:              fmt.Sprintf("pe:%d", id),
			Category:        cat,
			EventType:       evType,
			AppID:           &aid,
			GameName:        name,
			HeaderImage:     header,
			Region:          region,
			BeforePriceText: beforeTxt,
			AfterPriceText:  afterTxt,
			Source:          "price_monitor",
			Title:           title,
			Detail:          detail,
			OccurredAt:      timeutil.FormatISO(occurredAt.String),
			ActionRoute:     fmt.Sprintf("/game/%d", appid),
		})
	}
	return out, rows.Err()
}

func (h *handler) passInbox(ctx context.Context, limit int) ([]inboxItem, error) {
	if !hasTable(ctx, h.db, "game_pass_departures") {
		return nil, nil
	}
	prefs, err := LoadPrefs(ctx, h.db)
	if err != nil {
		return nil, err
	}
	leaving := TypeEnabled(prefs, "GAMEPASS_LEAVING")
	recent := TypeEnabled(prefs, "GAMEPASS_RECENT")
	upcoming := TypeEnabled(prefs, "GAMEPASS_UPCOMING")
	if !leaving && !recent && !upcoming {
		return nil, nil
	}
	now := h.now()
	utc := now.UTC().Format(time.RFC3339)
	rows, err := h.db.QueryContext(ctx, `WITH events AS (
		SELECT appid,source_title,'' AS source_title_cn,cover_url,leaves_on,observed_at,source_mode,expires_at AS instant,'leaving' AS kind
		FROM game_pass_departures WHERE ? AND region='US' AND platform='PC'
		AND CASE WHEN expires_at='' THEN leaves_on>=? ELSE expires_at>? END
		UNION ALL
		SELECT appid,source_title,source_title_cn,cover_url,'',observed_at,'online',starts_at,kind
		FROM `+metadata.PassArrivalsSQL+` WHERE (? AND kind='recent') OR (? AND kind='upcoming')
	)
		SELECT d.appid,coalesce(nullif(g.name_cn,''),nullif(d.source_title_cn,''),nullif(g.name,''),nullif(d.source_title,''),g.name_en,''),coalesce(nullif(g.name_en,''),d.source_title,''),
		coalesce(nullif(g.header_image,''),nullif(d.cover_url,''),'https://shared.akamai.steamstatic.com/store_item_assets/steam/apps/'||d.appid||'/header.jpg'),
		d.leaves_on,d.observed_at,d.source_mode,d.instant,d.kind
		FROM events d LEFT JOIN games g USING(appid)
		WHERE d.appid>0
		AND NOT EXISTS (SELECT 1 FROM monitor_exclusions x WHERE x.target_type='game' AND x.target_id=d.appid AND x.active=1)
		AND (EXISTS (SELECT 1 FROM monitor_sources m WHERE m.target_type='game' AND m.target_id=d.appid AND m.active=1 AND m.source='favorite')
		OR EXISTS (SELECT 1 FROM wishlist_items w WHERE w.appid=d.appid AND w.active=1 AND w.wishlisted=1 AND w.excluded=0))
		ORDER BY d.observed_at DESC,d.appid,d.kind LIMIT ?`, leaving, now.In(timeutil.Pacific()).Format(time.DateOnly), utc, metadata.PassRecentSince(now), utc, utc, recent, upcoming, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var items []inboxItem
	for rows.Next() {
		var id int64
		var name, english, image, date, at, mode, instant, kind string
		if err := rows.Scan(&id, &name, &english, &image, &date, &at, &mode, &instant, &kind); err != nil {
			return nil, err
		}
		if strings.EqualFold(strings.TrimSpace(name), strings.TrimSpace(english)) {
			english = ""
		}
		var eventID, beijing string
		if when, err := time.Parse(time.RFC3339, instant); err == nil {
			beijing = "北京时间 " + when.In(timeutil.Beijing).Format("2006-01-02 15:04")
		}
		detail := "美国 PC Game Pass · "
		if kind == "leaving" {
			eventID = fmt.Sprintf("gp:%d:%s", id, date)
			if beijing != "" {
				detail += beijing + " 到期"
			} else {
				detail += date + " 离库"
			}
			if mode == "local" {
				detail += "（本地导入）"
			}
		} else {
			eventID = fmt.Sprintf("gp:%s:%d:%s", kind, id, instant)
			if kind == "upcoming" {
				detail += "即将入库"
			} else {
				detail += "新入库"
			}
			if beijing == "" {
				beijing = "暂无入库时间"
			}
			detail += " · " + beijing
		}
		items = append(items, inboxItem{ID: eventID, Category: "watch_update", EventType: "GAMEPASS_" + strings.ToUpper(kind),
			AppID: &id, GameName: name, NameEn: english, HeaderImage: image, Region: "US", Source: "game_pass", Title: name, Detail: detail,
			OccurredAt: timeutil.FormatISO(at), ActionRoute: fmt.Sprintf("/game/%d", id)})
	}
	return items, rows.Err()
}

func (h *handler) queryAlertEventInbox(ctx context.Context, limit int) ([]inboxItem, error) {
	if !hasTable(ctx, h.db, "alert_events") {
		return nil, nil
	}
	rows, err := h.db.QueryContext(ctx, `
		SELECT a.id, a.appid, COALESCE(NULLIF(g.name_cn,''), g.name, ''), COALESCE(g.header_image,''),
		       UPPER(COALESCE(a.region,'')), a.price, CAST(a.triggered_at AS TEXT), COALESCE(a.details_json,'')
		FROM alert_events a
		LEFT JOIN games g ON g.appid = a.appid
		ORDER BY a.id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []inboxItem
	for rows.Next() {
		var id, appid int64
		var price sql.NullInt64
		var name, header, region, detailsRaw string
		var triggeredAt sql.NullString
		if err := rows.Scan(&id, &appid, &name, &header, &region, &price, &triggeredAt, &detailsRaw); err != nil {
			return nil, err
		}
		if !triggeredAt.Valid || triggeredAt.String == "" {
			continue
		}
		details := decodeJSONMap(detailsRaw)
		currency := stringValue(details["currency"])
		if currency == "" {
			currency = CurrencyForRegion(region)
		}
		if currency == "" {
			currency = "CNY"
		}
		afterTxt := ""
		if price.Valid && price.Int64 > 0 {
			afterTxt = mailMinor(price.Int64, currency)
		}
		evType := stringValue(details["eventType"])
		if evType == "" {
			evType = "RULE_MATCH"
		}
		title := name
		if title == "" {
			title = fmt.Sprintf("AppID %d", appid)
		}
		if edition := stringValue(details["editionLabel"]); edition != "" {
			title += " · " + edition
		}
		if header == "" && appid > 0 {
			header = fmt.Sprintf("https://shared.akamai.steamstatic.com/store_item_assets/steam/apps/%d/header.jpg", appid)
		}
		aid := appid
		out = append(out, inboxItem{
			ID:             fmt.Sprintf("ae:%d", id),
			Category:       "watch_update",
			EventType:      evType,
			AppID:          &aid,
			GameName:       name,
			HeaderImage:    header,
			Region:         region,
			AfterPriceText: afterTxt,
			Source:         "alert_rule",
			Title:          title,
			Detail:         eventLabel(evType),
			OccurredAt:     timeutil.FormatISO(triggeredAt.String),
			ActionRoute:    fmt.Sprintf("/game/%d", appid),
		})
	}
	return out, rows.Err()
}

func (h *handler) queryFactNoticeInbox(ctx context.Context, limit int, category string) ([]inboxItem, error) {
	if !hasTable(ctx, h.db, "fact_notices") {
		return nil, nil
	}
	rows, err := h.db.QueryContext(ctx, `
		SELECT id, source, kind, COALESCE(data,''), CAST(occurred_at AS TEXT)
		FROM fact_notices WHERE `+factNoticeScopes[category]+` ORDER BY id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []inboxItem
	for rows.Next() {
		var id int64
		var source, kind, dataRaw string
		var occurredAt sql.NullString
		if err := rows.Scan(&id, &source, &kind, &dataRaw, &occurredAt); err != nil {
			return nil, err
		}
		if !occurredAt.Valid || occurredAt.String == "" {
			continue
		}
		data := decodeJSONMap(dataRaw)
		title := stringValue(data["title"])
		if title == "" {
			title = stringValue(data["name"])
		}
		if title == "" {
			title = source + " · " + kind
		}
		var appPtr *int64
		actionRoute := "/library"
		if rawID, ok := numericInt64(data["appid"]); ok && rawID > 0 {
			appPtr = &rawID
			actionRoute = fmt.Sprintf("/game/%d", rawID)
		} else if source == "hb_choice" || source == "bundles" {
			actionRoute = "/library?tab=bundles"
		} else if source == "alerts" && kind == "session_exposure" {
			actionRoute = "/settings?s=security"
		} else if source == "alerts" && kind == "security_mail_test" {
			actionRoute = "/alerts"
		}
		link := stringValue(data["url"])
		header := stringValue(data["image"])
		var firstItemAppID int64
		if items, ok := data["items"].([]any); ok && len(items) > 0 {
			if first, ok := items[0].(map[string]any); ok {
				if link == "" {
					link = stringValue(first["url"])
				}
				if header == "" {
					header = stringValue(first["image"])
				}
				if title == "" {
					title = stringValue(first["name"])
				}
				if rawFirstApp, ok := numericInt64(first["appid"]); ok && rawFirstApp > 0 {
					firstItemAppID = rawFirstApp
				}
			}
		}
		if header == "" && appPtr != nil && *appPtr > 0 {
			header = h.lookupGameHeader(ctx, *appPtr)
		}
		if header == "" && firstItemAppID > 0 {
			header = h.lookupGameHeader(ctx, firstItemAppID)
		}
		if header == "" && source == "bundles" {
			if bid, ok := numericInt64(data["bundleId"]); ok && bid > 0 {
				header = h.lookupBundleHeader(ctx, bid)
			}
		}
		region := strings.ToUpper(stringValue(data["regionCode"]))
		afterPrice := stringValue(data["cnPriceText"])
		if afterPrice == "" {
			afterPrice = stringValue(data["priceText"])
		}
		if afterPrice == "" && (source == "epic_free" || kind == "free_rotation" || kind == "steam_free") {
			afterPrice = "免费"
		}
		detail := stringValue(data["summary"])
		if detail == "" {
			detail = stringValue(data["condition"])
		}
		out = append(out, inboxItem{
			ID:             fmt.Sprintf("fn:%d", id),
			EventType:      strings.ToUpper(kind),
			AppID:          appPtr,
			GameName:       stringValue(data["name"]),
			HeaderImage:    header,
			Region:         region,
			AfterPriceText: afterPrice,
			Source:         source,
			Category:       category,
			Title:          title,
			Detail:         detail,
			OccurredAt:     timeutil.FormatISO(occurredAt.String),
			ActionRoute:    actionRoute,
			ActionURL:      epicClaimURL(link),
		})
	}
	return out, rows.Err()
}

func (h *handler) lookupGameHeader(ctx context.Context, appid int64) string {
	if appid <= 0 {
		return ""
	}
	if hasTable(ctx, h.db, "games") {
		var header sql.NullString
		if err := h.db.QueryRowContext(ctx, "SELECT COALESCE(header_image,'') FROM games WHERE appid=?", appid).Scan(&header); err == nil && header.Valid && header.String != "" {
			return header.String
		}
	}
	return fmt.Sprintf("https://shared.akamai.steamstatic.com/store_item_assets/steam/apps/%d/header.jpg", appid)
}

func (h *handler) lookupBundleHeader(ctx context.Context, bundleID int64) string {
	if bundleID <= 0 || !hasTable(ctx, h.db, "bundles") {
		return ""
	}
	var header, appIDsRaw sql.NullString
	if err := h.db.QueryRowContext(ctx,
		"SELECT COALESCE(header_image,''), COALESCE(app_ids,'') FROM bundles WHERE bundle_id=? LIMIT 1", bundleID,
	).Scan(&header, &appIDsRaw); err != nil {
		return ""
	}
	if header.Valid && header.String != "" {
		return header.String
	}
	if appIDsRaw.Valid && strings.TrimSpace(appIDsRaw.String) != "" {
		var ids []int64
		if json.Unmarshal([]byte(appIDsRaw.String), &ids) == nil && len(ids) > 0 && ids[0] > 0 {
			return h.lookupGameHeader(ctx, ids[0])
		}
	}
	return ""
}

// 领取页只认 Epic 商店的 https 地址，界面据此改用系统浏览器打开。
func epicClaimURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Host != "store.epicgames.com" {
		return ""
	}
	return u.String()
}

func (h *handler) querySystemErrorInbox(ctx context.Context, limit int) ([]inboxItem, error) {
	if !hasTable(ctx, h.db, "crawl_jobs") {
		return nil, nil
	}
	rows, err := h.db.QueryContext(ctx, `
		SELECT id, kind, COALESCE(error,''), CAST(COALESCE(finished_at, started_at) AS TEXT)
		FROM crawl_jobs WHERE status IN ('failed', 'interrupted')
		ORDER BY id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []inboxItem
	for rows.Next() {
		var id int64
		var kind, errText string
		var at sql.NullString
		if err := rows.Scan(&id, &kind, &errText, &at); err != nil {
			return nil, err
		}
		if !at.Valid || at.String == "" {
			continue
		}
		jid := id
		jk := kind
		out = append(out, inboxItem{
			ID:          fmt.Sprintf("job:%d", id),
			Category:    "system_error",
			EventType:   "CRAWL_JOB_FAILED",
			Source:      "crawler",
			Title:       kind,
			Detail:      errText,
			OccurredAt:  timeutil.FormatISO(at.String),
			ActionRoute: "/m/status",
			Retryable:   true,
			JobID:       &jid,
			JobKind:     &jk,
		})
	}
	return out, rows.Err()
}

func classifyPriceEvent(evType string, prev, cur map[string]any) string {
	switch evType {
	case "NEW_HISTORICAL_LOW":
		return "new_low"
	case "HISTORICAL_LOW_MATCH":
		return "low_match"
	case "PERMANENT_PRICE_CHANGE":
		if originalPriceDropped(prev, cur) {
			return "drop"
		}
	case "PRICE_DROP":
		return "discount"
	case "FREE_PROMO":
		return "free"
	}
	return "watch_update"
}

// 原价永降才算降价：两份载荷都带原价且新原价更低。
func originalPriceDropped(prev, cur map[string]any) bool {
	before, okBefore := numericInt64(prev["originalPrice"])
	after, okAfter := numericInt64(cur["originalPrice"])
	return okBefore && okAfter && after < before
}

func priceEventPair(evType, currency string, prev, cur map[string]any) (string, string) {
	switch evType {
	case "NEW_HISTORICAL_LOW":
		return mailMinor(prev["low"], currency), mailMinor(cur["price"], currency)
	case "HISTORICAL_LOW_MATCH":
		v := prev["price"]
		if !truthy(v) {
			v = prev["low"]
		}
		return mailMinor(v, currency), mailMinor(cur["price"], currency)
	case "PERMANENT_PRICE_CHANGE":
		return mailMinor(prev["originalPrice"], currency), mailMinor(cur["originalPrice"], currency)
	case "FREE_PROMO":
		before := mailMinor(prev["price"], currency)
		if before == "" {
			before = mailMinor(prev["originalPrice"], currency)
		}
		return before, "免费"
	default:
		return mailMinor(prev["price"], currency), mailMinor(cur["price"], currency)
	}
}

func decodeJSONMap(raw string) map[string]any {
	if strings.TrimSpace(raw) == "" {
		return map[string]any{}
	}
	var out map[string]any
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&out); err != nil || out == nil {
		return map[string]any{}
	}
	return out
}

func numericInt64(v any) (int64, bool) {
	switch n := v.(type) {
	case json.Number:
		v, err := n.Int64()
		return v, err == nil
	case float64:
		return int64(n), true
	case int64:
		return n, true
	}
	return 0, false
}

func hasTable(ctx context.Context, db *sql.DB, name string) bool {
	if db == nil {
		return false
	}
	var ok int
	err := db.QueryRowContext(ctx, "SELECT 1 FROM sqlite_schema WHERE type='table' AND name=?", name).Scan(&ok)
	return err == nil && ok == 1
}

func emptyToNil(s string) any {
	if s == "" {
		return nil
	}
	return s
}
