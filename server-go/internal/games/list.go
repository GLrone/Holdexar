package games

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"holdexar/server-go/internal/derived"
	"holdexar/server-go/internal/httpx"
	"holdexar/server-go/internal/store"
	"holdexar/server-go/internal/timeutil"
	"holdexar/server-go/internal/wishlist"
)

const toleranceFenDefault = 500
const dlcExemptAppids = 2778580

const (
	CurrentCNJoin = " JOIN game_current_prices cp1 ON cp1.appid = g.appid AND cp1.region_code = 'CN' AND cp1.price_status = 'ok'"
	SmartOrderBy  = "(cp1.price IS NOT NULL AND cp1.price > 0) DESC, g.smart_score DESC, g.appid DESC"

	hlPriorityCase = "CASE WHEN cp1.discount_percent = 0 THEN 0 WHEN cp1.discount_percent IS NULL THEN 0" +
		" WHEN g.hl_flag = 1 THEN (CASE WHEN g.review_count > 1000 THEN 4 ELSE 3 END)" +
		" WHEN g.hl_flag = 2 THEN 3 WHEN g.hl_flag = 3 THEN 2 ELSE 1 END"
	regionGroupCase = "CASE WHEN g.hl_flag IN (1, 2) THEN 0 WHEN cp1.discount_percent > 0 THEN 1 ELSE 2 END"
	complexSort     = "(cp1.price IS NOT NULL AND cp1.price > 0) DESC, " + hlPriorityCase + " DESC," +
		" g.diff_fen / 1000.0 DESC, g.review_count / 1000.0 DESC, g.positive_rate DESC"
	// 导入快照含大量低评测/低分长尾条目；成交类排序先把它们降到后排，避让真实在售目录。
	importRankGuard = "CASE WHEN COALESCE(g.is_imported, 0) = 1 AND (g.review_count < 100 OR g.positive_rate IS NULL OR g.smart_score IS NULL OR g.smart_score < 0.55) THEN 1 ELSE 0 END, "
)

var (
	flagPattern         = regexp.MustCompile(`^(|hl|pp|any|deals|deals_new|(new|flat|nonhl)(,(new|flat|nonhl))*)$`)
	boardPattern        = regexp.MustCompile(`^(|topsellers|popularnew|specials|comingsoon)$`)
	giftModePattern     = regexp.MustCompile(`^(|out|in)$`)
	giftSenderPattern   = regexp.MustCompile(`^(|[a-z]{2})$`)
	giftReceiversPat    = regexp.MustCompile(`^([a-z]{2}(,[a-z]{2})*)?$`)
	diffTypePattern     = regexp.MustCompile(`^(absolute|percent)$`)
	followStatusPattern = regexp.MustCompile(`^(|dropped|hl|changed|history_missing)$`)
)

type listParams struct {
	board             string
	orderedIDs        []int64
	sort              string
	limit             int
	after             string
	q                 string
	region            string
	filterMode        string
	onlyDiscounted    bool
	minDiscount       int
	maxTargetPrice    *int
	onlyFamilySharing bool
	onlyTradingCards  bool
	isLowest          bool
	flag              string
	giftMode          string
	giftSender        string
	giftReceivers     string
	minRating         int
	maxRating         *int
	minReviews        int
	maxReviews        *int
	minPrice          *int
	maxPrice          *int
	onlyHb            bool
	onlyEpic          bool
	onlyXgp           bool
	hideOwned         bool
	hideFamilySharing bool
	diffMinFen        *int
	diffMaxFen        *int
	diffType          string
	toleranceFen      *int
	strictLowest      bool
	excludeDlc        bool
	removed           bool
	wishlistPriority  bool
	monitoredOnly     bool
	followStatus      string
	tagIDs            []int
	tagMode           string
}

var pyIntRe = regexp.MustCompile(`^[+-]?[0-9](_?[0-9])*(\.0(_?0+)*)?$`)

// pyInt 宽松整数解析（支持空白/下划线/"5.0" 收整），越界大数钳到 int64 极值交约束校验。
func pyInt(s string) (int, bool) {
	t := strings.TrimSpace(s)
	if !pyIntRe.MatchString(t) {
		return 0, false
	}
	t = strings.ReplaceAll(t, "_", "")
	if i := strings.IndexByte(t, '.'); i >= 0 {
		t = t[:i]
	}
	v, err := strconv.Atoi(t)
	if err != nil {
		if strings.HasPrefix(t, "-") {
			return math.MinInt64, true
		}
		return math.MaxInt64, true
	}
	return v, true
}

func intPtr(v int) *int { return &v }

func setFirstErr(errMsg *string, msg string) {
	if *errMsg == "" {
		*errMsg = msg
	}
}

func checkInt(errMsg *string, q url.Values, name string, ge, le *int) (int, bool, bool) {
	vals, ok := q[name]
	if !ok {
		return 0, false, true
	}
	v, ok := pyInt(vals[0])
	if !ok {
		setFirstErr(errMsg, fmt.Sprintf("参数 %s 必须为整数", name))
		return 0, true, false
	}
	if ge != nil && v < *ge {
		setFirstErr(errMsg, fmt.Sprintf("参数 %s 不能小于 %d", name, *ge))
		return v, true, false
	}
	if le != nil && v > *le {
		setFirstErr(errMsg, fmt.Sprintf("参数 %s 不能大于 %d", name, *le))
		return v, true, false
	}
	return v, true, true
}

func checkBool(errMsg *string, q url.Values, name string) (bool, bool) {
	vals, ok := q[name]
	if !ok {
		return false, false
	}
	switch strings.ToLower(vals[0]) {
	case "true", "t", "y", "yes", "on", "1":
		return true, true
	case "false", "f", "n", "no", "off", "0":
		return false, true
	}
	setFirstErr(errMsg, fmt.Sprintf("参数 %s 必须为布尔值", name))
	return false, false
}

func checkStrMax(errMsg *string, q url.Values, name string, maxLen int) string {
	vals, ok := q[name]
	if !ok {
		return ""
	}
	s := vals[0]
	if utf8.RuneCountInString(s) > maxLen {
		setFirstErr(errMsg, fmt.Sprintf("参数 %s 长度不能超过 %d 个字符", name, maxLen))
	}
	return s
}

func checkStrPattern(errMsg *string, q url.Values, name string, re *regexp.Regexp) string {
	vals, ok := q[name]
	if !ok {
		return ""
	}
	s := vals[0]
	if !re.MatchString(s) {
		setFirstErr(errMsg, fmt.Sprintf("参数 %s 格式无效", name))
	}
	return s
}

func parseListParams(r *http.Request) (listParams, string) {
	q := r.URL.Query()
	p := listParams{
		sort:       q.Get("sort"),
		after:      q.Get("after"),
		filterMode: q.Get("filterMode"),
	}
	var errMsg string
	if p.sort == "" {
		p.sort = "default"
	}
	p.board = checkStrPattern(&errMsg, q, "board", boardPattern)
	if p.filterMode == "" && p.board == "" {
		p.filterMode = "global"
	}

	p.q = checkStrMax(&errMsg, q, "q", 200)
	p.region = checkStrMax(&errMsg, q, "region", 6)

	p.limit = 40
	if v, present, ok := checkInt(&errMsg, q, "limit", intPtr(1), intPtr(100)); present && ok {
		p.limit = v
	}
	if v, ok := checkBool(&errMsg, q, "onlyDiscounted"); ok {
		p.onlyDiscounted = v
	}
	p.minDiscount, _, _ = checkInt(&errMsg, q, "minDiscount", intPtr(0), intPtr(100))
	if v, present, ok := checkInt(&errMsg, q, "maxTargetPrice", intPtr(0), nil); present && ok {
		p.maxTargetPrice = &v
	}
	p.onlyFamilySharing, _ = checkBool(&errMsg, q, "onlyFamilySharing")
	p.onlyTradingCards, _ = checkBool(&errMsg, q, "onlyTradingCards")
	if v, ok := checkBool(&errMsg, q, "isLowest"); ok {
		p.isLowest = v
	}
	p.flag = checkStrPattern(&errMsg, q, "flag", flagPattern)
	p.giftMode = checkStrPattern(&errMsg, q, "giftMode", giftModePattern)
	p.giftSender = checkStrPattern(&errMsg, q, "giftSender", giftSenderPattern)
	p.giftReceivers = checkStrPattern(&errMsg, q, "giftReceivers", giftReceiversPat)
	if v, present, ok := checkInt(&errMsg, q, "minRating", intPtr(0), intPtr(100)); present && ok {
		p.minRating = v
	}
	if v, present, ok := checkInt(&errMsg, q, "maxRating", intPtr(0), intPtr(100)); present && ok {
		p.maxRating = &v
	}
	if v, present, ok := checkInt(&errMsg, q, "minReviews", intPtr(0), nil); present && ok {
		p.minReviews = v
	}
	p.tagMode = q.Get("tagMode")
	if p.tagMode != "" && p.tagMode != "any" && p.tagMode != "all" {
		setFirstErr(&errMsg, "分类匹配方式无效")
	}
	if q.Has("tag") {
		for _, part := range strings.Split(q.Get("tag"), ",") {
			id, ok := pyInt(part)
			if !ok || id < 1 {
				setFirstErr(&errMsg, "游戏分类编号无效")
				break
			}
			p.tagIDs = append(p.tagIDs, id)
		}
		slices.Sort(p.tagIDs)
		p.tagIDs = slices.Compact(p.tagIDs)
	}
	if v, present, ok := checkInt(&errMsg, q, "maxReviews", intPtr(0), nil); present && ok {
		p.maxReviews = &v
	}
	if v, present, ok := checkInt(&errMsg, q, "minPrice", nil, nil); present && ok {
		p.minPrice = &v
	}
	if v, present, ok := checkInt(&errMsg, q, "maxPrice", nil, nil); present && ok {
		p.maxPrice = &v
	}
	if v, ok := checkBool(&errMsg, q, "onlyHb"); ok {
		p.onlyHb = v
	}
	if v, ok := checkBool(&errMsg, q, "onlyEpic"); ok {
		p.onlyEpic = v
	}
	if v, ok := checkBool(&errMsg, q, "onlyXgp"); ok {
		p.onlyXgp = v
	}
	if v, ok := checkBool(&errMsg, q, "hideOwned"); ok {
		p.hideOwned = v
	}
	if v, ok := checkBool(&errMsg, q, "hideFamilySharing"); ok {
		p.hideFamilySharing = v
	}
	if v, present, ok := checkInt(&errMsg, q, "diffMin", nil, nil); present && ok {
		p.diffMinFen = &v
	}
	if v, present, ok := checkInt(&errMsg, q, "diffMax", nil, nil); present && ok {
		p.diffMaxFen = &v
	}
	p.diffType = checkStrPattern(&errMsg, q, "diffType", diffTypePattern)
	if p.diffType == "" {
		p.diffType = "absolute"
	}
	if v, present, ok := checkInt(&errMsg, q, "toleranceFen", intPtr(0), nil); present && ok {
		p.toleranceFen = &v
	}
	if v, ok := checkBool(&errMsg, q, "strictLowest"); ok {
		p.strictLowest = v
	}
	if v, ok := checkBool(&errMsg, q, "wishlistPriority"); ok {
		p.wishlistPriority = v
	}
	if v, ok := checkBool(&errMsg, q, "excludeDlc"); ok {
		p.excludeDlc = v
	}
	if v, ok := checkBool(&errMsg, q, "removed"); ok {
		p.removed = v
	}
	if v, ok := checkBool(&errMsg, q, "monitoredOnly"); ok {
		p.monitoredOnly = v
	}
	p.followStatus = checkStrPattern(&errMsg, q, "followStatus", followStatusPattern)
	if errMsg != "" {
		return p, errMsg
	}
	p.region = strings.ToUpper(strings.TrimSpace(p.region))
	return p, ""
}

func parseAppID(s string) (int64, error) {
	return strconv.ParseInt(s, 10, 64)
}

func (h *handler) primarySteamID(ctx context.Context) string {
	var sid string
	if err := h.db.QueryRowContext(ctx, `SELECT steam_id FROM steam_accounts ORDER BY bound_at, steam_id LIMIT 1`).Scan(&sid); err == nil && sid != "" {
		return sid
	}
	var raw string
	if err := h.db.QueryRowContext(ctx, `SELECT value_json FROM app_settings WHERE key='account.steam_id'`).Scan(&raw); err == nil && raw != "" {
		_ = json.Unmarshal([]byte(raw), &sid)
	}
	return strings.TrimSpace(sid)
}

func decodeCursor(after string) int {
	if after == "" {
		return 0
	}
	raw, err := base64.URLEncoding.DecodeString(after)
	if err != nil {
		raw, err = base64.RawURLEncoding.DecodeString(after)
		if err != nil {
			return 0
		}
	}
	var data struct {
		Offset int `json:"offset"`
	}
	if json.Unmarshal(raw, &data) != nil {
		return 0
	}
	if data.Offset < 0 {
		return 0
	}
	return data.Offset
}

// encodeCursor 保持 {"offset": N} 游标格式（冒号后带空格）。
func encodeCursor(offset int) string {
	return base64.URLEncoding.EncodeToString([]byte(fmt.Sprintf(`{"offset": %d}`, offset)))
}

// beijingCutoff 永降徽章时效窗起点（UTC+8 naive，天窗 14 天）。
func beijingCutoff() string {
	return timeutil.FormatMicro(timeutil.Now().AddDate(0, 0, -14))
}

func (h *handler) listGames(ctx context.Context, p listParams) (map[string]any, error) {
	offset := decodeCursor(p.after)
	regionCode := p.region
	isLocked := regionCode == "LOCKED"
	hasRegion := regionCode != "" && regionCode != "CN" && regionCode != "LOCKED"

	var conds []string
	var args []any
	conds = append(conds, "g.name IS NOT NULL", "g.name != ''")
	tolerance := toleranceFenDefault
	if p.toleranceFen != nil {
		tolerance = *p.toleranceFen
	}
	// 榜单默认保留暂未定价的游戏，选区后只展示该区有价的条目。
	allRanks := p.board != "" && (regionCode == "" || hasRegion && p.filterMode == "")
	if isLocked {
		conds = append(conds, "cp1.appid IS NULL",
			"EXISTS (SELECT 1 FROM game_current_prices lp WHERE lp.appid = g.appid AND ((lp.region_code = 'CN' AND lp.price_status = 'locked') OR (lp.region_code != 'CN' AND lp.price_status = 'ok' AND lp.cny_fen > 0)))")
	} else if !allRanks {
		conds = append(conds, "cp1.price IS NOT NULL", "cp1.price > 0")
		if regionCode == "CN" && p.board == "" {
			conds = append(conds, "COALESCE(g.min_cny_fen, cp1.price) >= cp1.price - ?")
			args = append(args, tolerance)
		}
		if p.isLowest {
			conds = append(conds, "COALESCE(g.min_cny_fen, cp1.price) >= cp1.price - ?",
				"cp1.cny_fen IS NOT NULL")
			args = append(args, tolerance)
		}
	}
	if p.strictLowest {
		t := 0
		if p.toleranceFen != nil {
			t = *p.toleranceFen
		}
		conds = append(conds, "g.diff_fen > ?")
		args = append(args, t)
	}
	if hasRegion && allRanks {
		conds = append(conds, "cp2.price > 0")
	} else if hasRegion {
		conds = append(conds, "cp1.cny_fen IS NOT NULL")
		switch p.filterMode {
		case "cheaper":
			conds = append(conds, "cp2.cny_fen < cp1.price - 100")
		case "highdiff":
			conds = append(conds,
				"(cp1.discount_percent = 0 OR cp1.discount_percent IS NULL)",
				"cp1.price - cp2.cny_fen >= 5000",
				"COALESCE(g.min_cny_fen, cp2.cny_fen) >= cp2.cny_fen - ?")
			args = append(args, tolerance)
		default:
			conds = append(conds,
				"cp2.cny_fen < cp1.price - 100",
				"COALESCE(g.min_cny_fen, cp2.cny_fen) >= cp2.cny_fen - ?")
			args = append(args, tolerance)
		}
	}
	if p.monitoredOnly {
		conds = append(conds, `g.appid IN (
			SELECT appid FROM wishlist_items WHERE active = 1 AND (wishlisted = 1 OR manual = 1 OR manual_pool = 1)
			UNION ALL
			SELECT target_id FROM monitor_sources WHERE target_type = 'game' AND active = 1
				AND source IN ('favorite','manual','family_wishlist')
		)`)
	}
	switch p.followStatus {
	case "dropped":
		conds = append(conds, "cp1.discount_percent > 0")
	case "hl":
		conds = append(conds, "g.hl_flag IN (1, 2)")
	case "changed":
		conds = append(conds, "(g.pp_flag > 0 OR EXISTS (SELECT 1 FROM price_events pe WHERE pe.appid = g.appid AND pe.occurred_at >= ?))")
		args = append(args, beijingCutoff())
	case "history_missing":
		conds = append(conds, "NOT EXISTS (SELECT 1 FROM game_price_history h WHERE h.appid = g.appid AND h.price_status = 'ok')")
	}
	discountColumn := "cp1.discount_percent"
	if p.board != "" && hasRegion {
		discountColumn = "cp2.discount_percent"
	}
	if p.minDiscount > 0 {
		conds = append(conds, discountColumn+" >= ?")
		args = append(args, p.minDiscount)
	} else if p.onlyDiscounted {
		conds = append(conds, discountColumn+" > 0")
	}
	if p.onlyFamilySharing {
		conds = append(conds, "g.family_sharing = 1")
	}
	if p.onlyTradingCards {
		conds = append(conds, "g.trading_cards = 1")
	}
	if p.maxTargetPrice != nil {
		price := "g.min_cny_fen"
		if hasRegion {
			price = "cp2.cny_fen"
		}
		conds = append(conds, price+" > 0 AND "+price+" <= ?")
		args = append(args, *p.maxTargetPrice)
	}
	if p.minRating > 0 {
		conds = append(conds, "g.positive_rate >= ?")
		args = append(args, p.minRating*100)
	}
	if p.maxRating != nil && *p.maxRating < 100 {
		conds = append(conds, "g.positive_rate <= ?")
		args = append(args, *p.maxRating*100)
	}
	if p.minReviews > 0 {
		conds = append(conds, "g.review_count >= ?")
		args = append(args, p.minReviews)
	}
	if p.maxReviews != nil && *p.maxReviews > 0 {
		conds = append(conds, "g.review_count <= ?")
		args = append(args, *p.maxReviews)
	}
	if p.minPrice != nil {
		conds = append(conds, "cp1.price >= ?")
		args = append(args, *p.minPrice)
	}
	if p.maxPrice != nil {
		conds = append(conds, "cp1.price <= ?")
		args = append(args, *p.maxPrice)
	}
	if p.diffMinFen != nil || p.diffMaxFen != nil {
		expr := "g.diff_fen"
		if hasRegion {
			expr = "cp1.price - cp2.cny_fen"
		}
		if p.diffType == "percent" {
			if p.diffMinFen != nil {
				conds = append(conds, "("+expr+") * 100 >= ? * cp1.price")
				args = append(args, *p.diffMinFen)
			}
			if p.diffMaxFen != nil {
				conds = append(conds, "("+expr+") * 100 <= ? * cp1.price")
				args = append(args, *p.diffMaxFen)
			}
		} else {
			if p.diffMinFen != nil {
				conds = append(conds, "("+expr+") >= ?")
				args = append(args, *p.diffMinFen)
			}
			if p.diffMaxFen != nil {
				conds = append(conds, "("+expr+") <= ?")
				args = append(args, *p.diffMaxFen)
			}
		}
	}
	if p.sort == "new2026" {
		conds = append(conds, "g.release_date LIKE '2026%'")
	} else if p.sort == "release" {
		conds = append(conds, "g.release_date != '' AND g.release_date <= ?")
		args = append(args, timeutil.Now().Format("2006-01-02"))
	}
	if p.onlyHb {
		conds = append(conds, "g.is_hb = 1")
	}
	if p.onlyEpic {
		conds = append(conds, "g.is_epic = 1")
	}
	if p.onlyXgp {
		conds = append(conds, "g.xgp_tier IS NOT NULL")
	}
	if p.hideOwned || p.hideFamilySharing {
		primary := h.primarySteamID(ctx)
		if p.hideOwned {
			if primary != "" {
				conds = append(conds, "NOT EXISTS (SELECT 1 FROM wishlist_items w WHERE w.appid = g.appid AND w.active = 1 AND w.owned = 1 AND w.steamid = ?)")
				args = append(args, primary)
			} else {
				conds = append(conds, "NOT EXISTS (SELECT 1 FROM wishlist_items w WHERE w.appid = g.appid AND w.active = 1 AND w.owned = 1)")
			}
		}
		if p.hideFamilySharing && primary != "" {
			conds = append(conds, "NOT EXISTS (SELECT 1 FROM wishlist_items w WHERE w.appid = g.appid AND w.active = 1 AND w.owned = 1 AND w.steamid != ?)")
			args = append(args, primary)
		}
	}
	if err := appendFlagCondition(p.flag, &conds, &args); err != nil {
		return nil, err
	}
	appendGiftCondition(p, &conds, &args)
	if p.excludeDlc {
		conds = append(conds, fmt.Sprintf(
			"(g.type IS NULL OR g.type != 'DLC' OR g.appid IN (%d))", dlcExemptAppids))
	}
	if p.removed {
		conds = append(conds, "EXISTS (SELECT 1 FROM catalog_removals cr WHERE cr.appid = g.appid)")
	} else {
		conds = append(conds, "NOT EXISTS (SELECT 1 FROM catalog_removals cr WHERE cr.appid = g.appid)")
	}

	join := CurrentCNJoin
	if isLocked || allRanks {
		join = " LEFT" + join
	}
	srCol, srJoin, headArgs := "", "", args
	if hasRegion {
		srCol = ", cp2.cny_fen AS sr_cny_fen"
		srJoin = " JOIN game_current_prices cp2 ON cp2.appid = g.appid AND cp2.region_code = ?" +
			" AND cp2.price_status = 'ok' AND cp2.cny_fen IS NOT NULL"
		headArgs = append([]any{regionCode}, args...)
	}
	if p.board != "" {
		srCol += ", board.pos + 1"
	} else if p.sort == "top100" {
		if h.boardGet == nil {
			return nil, fmt.Errorf("热销榜暂时不可用")
		}
		ids, err := h.boardGet(ctx, "topsellers")
		if err != nil {
			return nil, err
		}
		if len(ids) == 0 {
			return nil, fmt.Errorf("热销榜暂时不可用")
		}
		p.orderedIDs = ids[:min(100, len(ids))]
	}
	if len(p.orderedIDs) > 0 {
		board, _ := json.Marshal(p.orderedIDs)
		join += " JOIN (SELECT value AS appid, MIN(key) AS pos FROM json_each(?) GROUP BY value) board ON board.appid = g.appid"
		headArgs = append([]any{string(board)}, headArgs...)
	}
	where := strings.Join(conds, " AND ")

	var total int64
	countSQL := "SELECT COUNT(*) FROM games g" + join + srJoin + " WHERE "
	var indexed bool
	if len(p.tagIDs) == 1 {
		where += " AND EXISTS (SELECT 1 FROM game_tags gt WHERE gt.appid = g.appid AND gt.tagid = ?)"
		headArgs = append(headArgs, p.tagIDs[0])
	} else if len(p.tagIDs) > 1 {
		tags, _ := json.Marshal(p.tagIDs)
		where += " AND g.appid IN (SELECT appid FROM game_tags WHERE tagid IN (SELECT value FROM json_each(?))"
		headArgs = append(headArgs, string(tags))
		if p.tagMode == "all" {
			where += " GROUP BY appid HAVING COUNT(DISTINCT tagid) = ?"
			headArgs = append(headArgs, len(p.tagIDs))
		}
		where += ")"
	}
	if p.q != "" {
		fts, err := nameFTSTerms(ctx, h.db, p.q)
		if err != nil {
			return nil, err
		}
		if matchExpr := nameMatch(p.q, fts); matchExpr != "" {
			candidates := "SELECT CAST(appid AS INTEGER) FROM games_name_fts WHERE games_name_fts MATCH ?"
			ftsArgs := append(slices.Clone(headArgs), matchExpr)
			if id, err := strconv.ParseInt(p.q, 10, 64); err == nil && id > 0 {
				candidates += " UNION ALL SELECT ?"
				ftsArgs = append(ftsArgs, id)
			}
			if sids, extraExprs := expandSeriesForQuery(ctx, h.db, p.q, strings.Join(fts, " AND ")); len(sids) > 0 || len(extraExprs) > 0 {
				if len(sids) > 0 {
					ph := strings.TrimSuffix(strings.Repeat("?,", len(sids)), ",")
					candidates += " UNION ALL SELECT appid FROM games WHERE series_id IN (" + ph + ")"
					for _, sid := range sids {
						ftsArgs = append(ftsArgs, sid)
					}
				}
				for _, expr := range extraExprs {
					candidates += " UNION ALL SELECT CAST(appid AS INTEGER) FROM games_name_fts WHERE games_name_fts MATCH ?"
					ftsArgs = append(ftsArgs, expr)
				}
			}
			ftsWhere := where + " AND g.appid IN (" + candidates + ")"
			if err := h.db.QueryRowContext(ctx, countSQL+ftsWhere, ftsArgs...).Scan(&total); err != nil {
				return nil, fmt.Errorf("游戏全文检索失败: %w", err)
			}
			if total > 0 {
				where, headArgs, indexed = ftsWhere, ftsArgs, true
			}
		}
		if !indexed {
			like := "%" + p.q + "%"
			where += " AND (g.name LIKE ? OR g.name_en LIKE ? OR g.name_cn LIKE ? OR g.developers LIKE ?" +
				" OR g.publishers LIKE ? OR g.series_id LIKE ? OR g.appid IN (" +
				"SELECT gt.appid FROM game_tags gt JOIN tags t USING(tagid) WHERE t.name_zh LIKE ? OR t.name_en LIKE ?))"
			headArgs = append(headArgs, like, like, like, like, like, like, like, like)
		}
	}
	var hydrateErr error
	if p.board != "" && h.hydrateBoard != nil {
		// 筛选后的游标不是原始排名；按榜序补缺，直到已核对的区间可填满本页与下页入口。
		for start := offset; start < len(p.orderedIDs); start += 100 {
			end := min(len(p.orderedIDs), start+100)
			hydrateErr = h.hydrateBoard(ctx, p.orderedIDs[start:end])
			if hydrateErr != nil || end == len(p.orderedIDs) {
				break
			}
			var n int
			if err := h.db.QueryRowContext(ctx, countSQL+where+" AND board.pos < ?", append(headArgs, end)...).Scan(&n); err != nil {
				return nil, err
			}
			if n-offset > p.limit {
				break
			}
		}
		indexed = false
	}
	order := buildOrderBy(p.sort, hasRegion)
	if isLocked {
		order = "COALESCE(g.min_cny_fen, 999999) ASC, g.appid DESC"
	}
	var prefixArgs []any
	switch {
	case len(p.orderedIDs) > 0:
		order = "board.pos ASC"
	case p.sort == "reviews" || p.sort == "rating" || p.sort == "release" ||
		p.flag == "deals" || p.flag == "deals_new":
		// 公开榜单按排名字段排序，不插入个人关注项。
	default:
		prefix, values, err := wishlist.OrderPrefixFor(ctx, h.db, p.wishlistPriority)
		if err != nil {
			return nil, err
		}
		if prefix != "" {
			order = prefix + ", " + order
			prefixArgs = values
		}
		if key := store.NameKey(p.q); indexed && (p.sort == "default" || p.sort == "smart") && key != "" {
			order = "g.appid IN (" + store.AliasMatchesSQL + ") DESC, " + order
			prefixArgs = append([]any{key, key}, prefixArgs...)
		}
	}
	query := "SELECT g.appid, g.name, g.name_en, g.type, g.positive_rate, g.review_count," +
		" g.is_adult, g.xgp_tier, g.is_visual_novel, g.release_date, g.min_cny_fen, g.diff_fen," +
		" g.smart_score, g.header_image, g.hl_flag, g.pp_flag, CAST(g.pp_changed_at AS TEXT), CAST(g.updated_at AS TEXT)," +
		" g.family_sharing, g.trading_cards, g.series_id, g.is_hb, g.is_epic, g.epic_date," +
		" g.hb_data, g.bundle_count, g.removed_at, g.history_low_state, g.name_cn," +
		" COALESCE(g.is_imported, 0), COALESCE(g.imported_source, ''), CAST(g.imported_at AS TEXT)," +
		" cp1.appid AS cn_appid, cp1.price AS cn_price, cp1.discount_percent AS cn_discount_percent," +
		" cp1.discount_end_ts AS cn_discount_end_ts, cp1.cny_fen AS cn_cny_fen" + srCol +
		" FROM games g" + join + srJoin + " WHERE " + where +
		" ORDER BY " + order + " LIMIT ? OFFSET ?"
	allArgs := append(slices.Clone(headArgs), prefixArgs...)
	allArgs = append(allArgs, p.limit+1, offset)
	rows, err := h.db.QueryContext(ctx, query, allArgs...)
	if err != nil {
		return nil, fmt.Errorf("游戏列表查询失败: %w", err)
	}

	type listRow struct {
		rank int
		game gameRow
		cn   *cnRow
		sr   *int64
	}
	var listRows []listRow
	for rows.Next() {
		var gr gameRow
		var cnAppid, cnPrice, cnDiscount, cnDiscountEnd, cnCnyFen sql.NullInt64
		dest := []any{
			&gr.appid, &gr.name, &gr.nameEn, &gr.typ, &gr.positiveRate, &gr.reviewCount,
			&gr.isAdult, &gr.xgpTier, &gr.isVisualNovel, &gr.releaseDate, &gr.minCnyFen, &gr.diffFen,
			&gr.smartScore, &gr.headerImage, &gr.hlFlag, &gr.ppFlag, &gr.ppChangedAt, &gr.updatedAt,
			&gr.familySharing, &gr.tradingCards, &gr.seriesID, &gr.isHb, &gr.isEpic, &gr.epicDate,
			&gr.hbData, &gr.bundleCount, &gr.removedAt, &gr.historyLowState, &gr.nameCn,
			&gr.isImported, &gr.importedSource, &gr.importedAt,
			&cnAppid, &cnPrice, &cnDiscount, &cnDiscountEnd, &cnCnyFen,
		}
		var sr sql.NullInt64
		if hasRegion {
			dest = append(dest, &sr)
		}
		var rank int
		if p.board != "" {
			dest = append(dest, &rank)
		}
		if err := rows.Scan(dest...); err != nil {
			rows.Close()
			return nil, fmt.Errorf("游戏列表行读取失败: %w", err)
		}
		lr := listRow{game: gr, rank: rank}
		if cnAppid.Valid {
			lr.cn = &cnRow{
				price:           nullableInt64(cnPrice),
				discountPercent: cnDiscount.Int64,
				discountEndTs:   nullableInt64(cnDiscountEnd),
				cnyFen:          nullableInt64(cnCnyFen),
			}
		}
		if hasRegion && sr.Valid {
			v := sr.Int64
			lr.sr = &v
		}
		listRows = append(listRows, lr)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, fmt.Errorf("游戏列表行遍历失败: %w", err)
	}
	rows.Close()

	if len(listRows) == 0 && hydrateErr != nil {
		return nil, hydrateErr
	}
	hasMore := len(listRows) > p.limit
	if hasMore {
		listRows = listRows[:p.limit]
	}
	if !indexed {
		if offset == 0 && !hasMore {
			total = int64(len(listRows))
		} else if err := h.db.QueryRowContext(ctx, countSQL+where, headArgs...).Scan(&total); err != nil {
			return nil, fmt.Errorf("游戏列表计数查询失败: %w", err)
		}
	}

	appids := make([]int64, 0, len(listRows))
	for _, r := range listRows {
		appids = append(appids, r.game.appid)
	}
	priceRows, err := h.loadPagePrices(ctx, appids)
	if err != nil {
		return nil, err
	}
	regionsExpected := h.enabledRegions(ctx)
	observed := derived.PriceObservations{}
	for _, prices := range priceRows {
		for _, p := range prices {
			observed.Record(p.appid, p.regionCode, p.priceStatus, p.updatedAt, p.lastSuccessAt)
		}
	}
	pending, err := observed.Pending(ctx, h.db, timeutil.FormatMicro(timeutil.Now()))
	if err != nil {
		return nil, err
	}
	var historyMap map[int64]bool
	if p.monitoredOnly && len(appids) > 0 {
		historyMap, err = h.loadHasHistory(ctx, appids)
		if err != nil {
			return nil, err
		}
	}

	items := make([]listItem, 0, len(listRows))
	for _, r := range listRows {
		it := buildListItem(r.game, r.cn, priceRows[r.game.appid], regionsExpected, pending)
		it.BoardRank = r.rank
		if historyMap != nil {
			hasHist := historyMap[r.game.appid]
			it.HasHistory = &hasHist
		}
		items = append(items, it)
	}
	var nextCursor any
	if hasMore {
		nextCursor = encodeCursor(offset + p.limit)
	}
	return map[string]any{
		"items":      items,
		"total":      total,
		"hasMore":    hasMore,
		"nextCursor": nextCursor,
	}, nil
}

func appendFlagCondition(flag string, conds *[]string, args *[]any) error {
	const verifiedLow = "g.history_low_state IN ('recorded_low', 'confirmed_low')"
	switch flag {
	case "":
	case "hl":
		*conds = append(*conds, "g.hl_flag IN (1, 2)")
	case "pp":
		*conds = append(*conds, "g.pp_flag = 1")
	case "deals":
		*conds = append(*conds, "(cp1.discount_percent > 0 OR (g.hl_flag IN (1, 2) AND "+verifiedLow+") OR (g.pp_flag = 1 AND g.pp_changed_at >= ?))")
		*args = append(*args, beijingCutoff())
	case "deals_new":
		*conds = append(*conds, "g.hl_flag = 1 AND "+verifiedLow)
	case "any":
		*conds = append(*conds,
			"(g.hl_flag IN (1, 2) OR (g.pp_flag = 1 AND COALESCE(cp1.discount_percent, 0) = 0"+
				" AND g.pp_changed_at IS NOT NULL AND g.pp_changed_at >= ?))")
		*args = append(*args, beijingCutoff())
	default:
		var parts []string
		for _, part := range strings.Split(flag, ",") {
			switch part {
			case "new":
				parts = append(parts, "g.hl_flag = 1")
			case "flat":
				parts = append(parts, "g.hl_flag = 2")
			case "nonhl":
				parts = append(parts, "g.hl_flag NOT IN (1, 2)")
			}
		}
		if len(parts) > 0 {
			*conds = append(*conds, "("+strings.Join(parts, " OR ")+")")
		}
	}
	return nil
}

func appendGiftCondition(p listParams, conds *[]string, args *[]any) {
	var targets []string
	for _, part := range strings.Split(p.giftReceivers, ",") {
		t := strings.ToUpper(strings.TrimSpace(part))
		if t != "" {
			targets = append(targets, t)
		}
	}
	sender := strings.ToUpper(strings.TrimSpace(p.giftSender))
	priced := "s1.price_status = 'ok' AND s1.cny_fen IS NOT NULL AND s1.cny_fen > 0" +
		" AND t1.price_status = 'ok' AND t1.cny_fen IS NOT NULL AND t1.cny_fen > 0"
	pair := "s1.appid = g.appid AND t1.appid = g.appid"
	switch {
	case p.giftMode == "out" && sender != "" && len(targets) > 0:
		ph := strings.TrimSuffix(strings.Repeat("?,", len(targets)), ",")
		*conds = append(*conds,
			"EXISTS (SELECT 1 FROM game_current_prices s1, game_current_prices t1 WHERE "+pair+
				" AND s1.region_code = ? AND t1.region_code != ? AND t1.region_code IN ("+ph+")"+
				" AND t1.cny_fen * 100 <= s1.cny_fen * 115 AND "+priced+")")
		*args = append(*args, sender, sender)
		for _, t := range targets {
			*args = append(*args, t)
		}
	case p.giftMode == "in" && len(targets) > 0:
		*conds = append(*conds,
			"EXISTS (SELECT 1 FROM game_current_prices s1, game_current_prices t1 WHERE "+pair+
				" AND t1.region_code = ? AND s1.region_code != ?"+
				" AND t1.cny_fen * 100 <= s1.cny_fen * 115 AND "+priced+")")
		*args = append(*args, targets[0], targets[0])
	}
}

func buildOrderBy(sort string, regionMode bool) string {
	switch sort {
	case "smart":
		return SmartOrderBy
	case "top100":
		return "board.pos ASC"
	case "reviews":
		return "g.review_count DESC, g.positive_rate DESC, g.appid DESC"
	case "rating":
		return "g.positive_rate DESC, g.review_count DESC, g.appid DESC"
	case "release":
		return "g.release_date DESC, g.appid DESC"
	}
	prefix := ""
	if regionMode {
		prefix = regionGroupCase + ", "
		if sort == "diff_rate" {
			return importRankGuard + "CASE WHEN cp1.price > 0 AND cp2.cny_fen IS NOT NULL THEN CAST(cp1.price - cp2.cny_fen AS REAL) / cp1.price ELSE -1.0 END DESC, " + prefix + "g.positive_rate DESC, g.appid DESC"
		}
		if sort == "discount" {
			return importRankGuard + "COALESCE(cp2.discount_percent, 0) DESC, " + prefix + "(cp1.price - cp2.cny_fen) DESC, g.appid DESC"
		}
		if sort == "price_asc" {
			return "CASE WHEN cp2.cny_fen > 0 THEN cp2.cny_fen ELSE 99999999 END ASC, g.positive_rate DESC, g.appid DESC"
		}
		if sort == "tag" {
			return "COALESCE((SELECT COALESCE(NULLIF(t.name_zh, ''), t.name_en) FROM game_tags gt JOIN tags t ON t.tagid = gt.tagid WHERE gt.appid = g.appid ORDER BY gt.weight DESC, gt.tagid ASC LIMIT 1), 'zzz') ASC, " + prefix + "(cp1.price - cp2.cny_fen) DESC, g.appid DESC"
		}
		if sort == "rate" {
			return prefix + "g.review_count / 1000.0 DESC, g.positive_rate DESC, g.appid DESC"
		}
		if sort == "new2026" {
			return prefix + "g.release_date DESC, g.appid DESC"
		}
		return importRankGuard + prefix + "(cp1.price - cp2.cny_fen) DESC, g.positive_rate DESC, g.appid DESC"
	}
	switch sort {
	case "rate":
		return "g.review_count / 1000.0 DESC, g.positive_rate DESC, g.appid DESC"
	case "discount":
		return importRankGuard + "cp1.discount_percent DESC, " + complexSort + ", g.appid DESC"
	case "price_asc":
		return "CASE WHEN g.min_cny_fen > 0 THEN g.min_cny_fen ELSE 99999999 END ASC, g.positive_rate DESC, g.appid DESC"
	case "tag":
		return "COALESCE((SELECT COALESCE(NULLIF(t.name_zh, ''), t.name_en) FROM game_tags gt JOIN tags t ON t.tagid = gt.tagid WHERE gt.appid = g.appid ORDER BY gt.weight DESC, gt.tagid ASC LIMIT 1), 'zzz') ASC, g.diff_fen DESC, g.appid DESC"
	case "new2026":
		return "g.release_date DESC, g.appid DESC"
	case "updated":
		return "g.updated_at DESC, g.appid DESC"
	case "diff":
		return importRankGuard + "g.diff_fen / 500.0 DESC, " + complexSort + ", g.appid DESC"
	case "diff_rate":
		return importRankGuard + "CASE WHEN cp1.price > 0 AND g.diff_fen > 0 THEN CAST(g.diff_fen AS REAL) / cp1.price ELSE -1.0 END DESC, " + complexSort + ", g.appid DESC"
	default:
		return importRankGuard + complexSort + ", g.appid DESC"
	}
}

func (h *handler) loadPagePrices(ctx context.Context, appids []int64) (map[int64][]priceRow, error) {
	out := make(map[int64][]priceRow)
	if len(appids) == 0 {
		return out, nil
	}
	ph := strings.TrimSuffix(strings.Repeat("?,", len(appids)), ",")
	query := "SELECT appid, region_code, currency, price, discount_percent, price_status, cny_fen," +
		" attempt_outcome, steam_answer, CAST(last_success_at AS TEXT), CAST(updated_at AS TEXT)" +
		" FROM game_current_prices WHERE appid IN (" + ph + ")"
	args := make([]any, 0, len(appids))
	for _, a := range appids {
		args = append(args, a)
	}
	rows, err := h.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("页级价格查询失败: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var p priceRow
		if err := rows.Scan(&p.appid, &p.regionCode, &p.currency, &p.price, &p.discountPercent,
			&p.priceStatus, &p.cnyFen, &p.attemptOutcome, &p.steamAnswer, &p.lastSuccessAt, &p.updatedAt); err != nil {
			return nil, fmt.Errorf("页级价格行读取失败: %w", err)
		}
		out[p.appid] = append(out[p.appid], p)
	}
	return out, rows.Err()
}

func (h *handler) loadHasHistory(ctx context.Context, appids []int64) (map[int64]bool, error) {
	out := make(map[int64]bool, len(appids))
	if len(appids) == 0 {
		return out, nil
	}
	ph := strings.TrimSuffix(strings.Repeat("?,", len(appids)), ",")
	args := make([]any, 0, len(appids))
	for _, a := range appids {
		args = append(args, a)
	}
	rows, err := h.db.QueryContext(ctx,
		"SELECT DISTINCT appid FROM game_price_history WHERE price_status = 'ok' AND appid IN ("+ph+")",
		args...)
	if err != nil {
		return nil, fmt.Errorf("历史记录存在性查询失败: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}

func (h *handler) enabledRegions(ctx context.Context) []string {
	rows, err := h.db.QueryContext(ctx,
		"SELECT code FROM crawl_regions WHERE enabled = 1 ORDER BY sort, code")
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var code string
		if err := rows.Scan(&code); err != nil {
			return nil
		}
		out = append(out, strings.ToUpper(code))
	}
	if err := rows.Err(); err != nil {
		return nil
	}
	return out
}

type tagSummaryItem struct {
	TagID  int    `json:"tagid"`
	NameZh string `json:"nameZh"`
	NameEn string `json:"nameEn"`
	Count  int    `json:"count"`
}

func (h *handler) handleTags(w http.ResponseWriter, r *http.Request) {
	rows, err := h.db.QueryContext(r.Context(), `
		SELECT gt.tagid, COALESCE(t.name_zh, ''), COALESCE(t.name_en, ''), COUNT(*) AS cnt
		FROM game_tags gt
		JOIN tags t ON t.tagid = gt.tagid
		JOIN games g ON g.appid = gt.appid AND g.removed_at IS NULL
		WHERE COALESCE(t.name_zh, '') <> '' OR COALESCE(t.name_en, '') <> ''
		GROUP BY gt.tagid
		ORDER BY cnt DESC, gt.tagid ASC
		LIMIT 60`)
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "读取游戏分类失败")
		return
	}
	defer rows.Close()
	items := make([]tagSummaryItem, 0, 32)
	for rows.Next() {
		var it tagSummaryItem
		if err := rows.Scan(&it.TagID, &it.NameZh, &it.NameEn, &it.Count); err != nil {
			httpx.WriteError(w, http.StatusInternalServerError, "解析游戏分类失败")
			return
		}
		items = append(items, it)
	}
	if err := rows.Err(); err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "遍历游戏分类失败")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": items})
}
