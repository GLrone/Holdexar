package games

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"holdexar/server-go/internal/httpx"
	"holdexar/server-go/internal/store"
)

const ftsAppidCap = 1000
const ftsMaxTokens = 32
const seriesExpandSampleLimit = 200
const maxExpandedSeries = 3

func (h *handler) handleCatalogSearch(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var msg string
	q := checkStrMax(&msg, r.URL.Query(), "q", 200)
	if msg != "" {
		httpx.WriteValidationError(w, msg)
		return
	}
	if r.URL.Query().Get("idsOnly") == "1" {
		ids, err := indexedAppIDs(r.Context(), h.db, store.NameKeyMatch(q), -1)
		if err != nil {
			writeJSON(w, 500, detailNull())
			return
		}
		writeJSON(w, 200, map[string]any{"appids": ids})
		return
	}
	items, err := SearchCatalog(r.Context(), h.db, q, 20)
	if err != nil {
		writeJSON(w, 500, detailNull())
		return
	}
	writeJSON(w, 200, map[string]any{"items": items})
}

// SearchCatalog 检索目录名（不做价格 JOIN）：优先 games_name_fts，无命中或不可用时退回 LIKE。
func SearchCatalog(ctx context.Context, db *sql.DB, term string, limit int) ([]map[string]any, error) {
	q := strings.TrimSpace(term)
	if q == "" || limit <= 0 {
		return []map[string]any{}, nil
	}
	appids, err := ftsAppids(ctx, db, q)
	if err != nil {
		appids = nil
	}
	if id, err := strconv.ParseInt(q, 10, 64); err == nil && id > 0 {
		appids = append(appids, id)
	}
	if len(appids) > 0 {
		rows, err := catalogRows(ctx, db, appids, q, limit)
		if err != nil {
			return nil, err
		}
		if len(rows) > 0 {
			return rows, nil
		}
	}
	return catalogRows(ctx, db, nil, q, limit)
}

func nameFTSTerms(ctx context.Context, db *sql.DB, q string) ([]string, error) {
	var bi string
	if err := db.QueryRowContext(ctx, "SELECT name_bigram(?, '')", q).Scan(&bi); err != nil {
		return nil, err
	}
	pieces := strings.Fields(bi)
	if len(pieces) == 0 {
		return nil, nil
	}
	if len(pieces) > ftsMaxTokens {
		pieces = pieces[:ftsMaxTokens]
	}
	quoted := make([]string, len(pieces))
	for i, p := range pieces {
		quoted[i] = `"` + strings.ReplaceAll(p, `"`, `""`) + `"`
	}
	return quoted, nil
}

func nameMatch(q string, quoted []string) string {
	terms := strings.Join(quoted, " AND ")
	key := store.NameKeyMatch(q)
	if terms == "" {
		return key
	}
	return "(" + terms + ") OR " + key
}

func ftsAppids(ctx context.Context, db *sql.DB, q string) ([]int64, error) {
	quoted, err := nameFTSTerms(ctx, db, q)
	if err != nil {
		return nil, err
	}
	return indexedAppIDs(ctx, db, nameMatch(q, quoted), ftsAppidCap)
}

func indexedAppIDs(ctx context.Context, db *sql.DB, expr string, limit int) ([]int64, error) {
	query := "SELECT appid FROM games_name_fts WHERE games_name_fts MATCH ? LIMIT ?"
	if limit > 0 {
		query = "SELECT f.appid FROM games_name_fts f JOIN games g ON g.appid = CAST(f.appid AS INTEGER) WHERE f.games_name_fts MATCH ? ORDER BY g.review_count DESC, g.appid DESC LIMIT ?"
	}
	rows, err := db.QueryContext(ctx, query, expr, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	appids := []int64{}
	for rows.Next() {
		var appid int64
		if err := rows.Scan(&appid); err != nil {
			return nil, err
		}
		appids = append(appids, appid)
	}
	return appids, rows.Err()
}

func catalogRows(ctx context.Context, db *sql.DB, appids []int64, q string, limit int) ([]map[string]any, error) {
	base := "SELECT g.appid, COALESCE(NULLIF(g.name_cn,''),g.name), g.name_en, g.positive_rate, g.review_count," +
		" cp.cny_fen, cp.discount_percent FROM games g" +
		" LEFT JOIN game_current_prices cp ON cp.appid = g.appid AND cp.region_code = 'CN'" +
		" AND cp.price_status = 'ok' WHERE "
	var args []any
	order := "g.review_count DESC, g.appid DESC"
	if len(appids) > 0 {
		candidates := "SELECT value FROM json_each(?)"
		if key := store.NameKey(q); key != "" {
			base = "WITH personal AS (" + store.AliasMatchesSQL + ") " + base
			args = append(args, key, key)
			candidates += " UNION ALL SELECT appid FROM personal"
			order = "g.appid IN personal DESC, " + order
		}
		ids, _ := json.Marshal(appids)
		args = append(args, string(ids))
		base += "g.appid IN (" + candidates + ")"
	} else {
		like := "%" + q + "%"
		base += "(g.name LIKE ? OR g.name_en LIKE ? OR g.name_cn LIKE ?)"
		args = append(args, like, like, like)
	}
	base += " AND g.appid NOT IN (SELECT appid FROM catalog_removals)" +
		" ORDER BY " + order + " LIMIT ?"
	args = append(args, limit)

	rows, err := db.QueryContext(ctx, base, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]map[string]any, 0)
	for rows.Next() {
		var appid int64
		var name string
		var nameEn *string
		var positiveRate *int64
		var reviewCount int64
		var cnyFen *int64
		var discount *int64
		if err := rows.Scan(&appid, &name, &nameEn, &positiveRate, &reviewCount, &cnyFen, &discount); err != nil {
			return nil, err
		}
		item := map[string]any{
			"appid":        appid,
			"name":         name,
			"nameEn":       nameEn,
			"basePriceFen": cnyFen,
			"discount":     discountValue(discount),
			"positiveRate": rateRatio(positiveRate),
			"reviewCount":  reviewCount,
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func discountValue(d *int64) int64 {
	if d == nil {
		return 0
	}
	return *d
}

// shouldExpandSeries 仅对中文系列名查询开启跨语言同系列补全，避免具体续作（含数字或冒号）扩偏。
func shouldExpandSeries(q string) bool {
	trimmed := strings.TrimSpace(q)
	if utf8.RuneCountInString(trimmed) < 2 {
		return false
	}
	hasHan := false
	for _, r := range trimmed {
		if unicode.In(r, unicode.Han) {
			hasHan = true
		}
		if unicode.IsDigit(r) || r == ':' || r == '：' {
			return false
		}
	}
	return hasHan
}

func asciiWords(s string) []string {
	var words []string
	var cur strings.Builder
	flush := func() {
		if cur.Len() > 0 {
			words = append(words, cur.String())
			cur.Reset()
		}
	}
	for _, r := range s {
		if r == '\'' || r == '’' {
			continue
		}
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			cur.WriteRune(unicode.ToLower(r))
		} else {
			flush()
		}
	}
	flush()
	return words
}

func seriesMatchesTitle(seriesID, title string) bool {
	sWords := asciiWords(seriesID)
	if len(sWords) == 0 {
		return false
	}
	tWords := asciiWords(title)
	if len(tWords) == 0 {
		return false
	}
	tSet := make(map[string]struct{}, len(tWords))
	for _, w := range tWords {
		tSet[w] = struct{}{}
	}
	for _, w := range sWords {
		if _, ok := tSet[w]; !ok {
			return false
		}
	}
	return true
}

func englishPrefixKey(title string) string {
	// 截断到首个冒号/破折号/括号前，提取前 2 个纯英文词作为系列前缀。
	cut := title
	for i, r := range title {
		if r == ':' || r == '：' || r == '-' || r == '–' || r == '—' || r == '(' || r == '[' {
			cut = title[:i]
			break
		}
	}
	words := asciiWords(cut)
	var clean []string
	for _, w := range words {
		if len(clean) == 0 && (w == "the" || w == "a" || w == "an") {
			continue
		}
		allDigits := true
		for _, r := range w {
			if !unicode.IsDigit(r) {
				allDigits = false
				break
			}
		}
		if allDigits {
			break
		}
		clean = append(clean, w)
		if len(clean) == 2 {
			break
		}
	}
	if len(clean) < 2 {
		return ""
	}
	return strings.Join(clean, " ")
}

func ftsPhraseExpr(text string) string {
	words := asciiWords(text)
	if len(words) == 0 {
		return ""
	}
	if len(words) == 1 && len(words[0]) < 5 {
		return ""
	}
	quoted := make([]string, len(words))
	for i, w := range words {
		quoted[i] = `"` + strings.ReplaceAll(w, `"`, `""`) + `"`
	}
	return strings.Join(quoted, " AND ")
}

// expandSeriesForQuery 从中文直接命中中提炼可信的英文系列标识，补全同系列中未含中文名的英文作品。
func expandSeriesForQuery(ctx context.Context, db *sql.DB, q, matchExpr string) ([]string, []string) {
	if !shouldExpandSeries(q) || matchExpr == "" {
		return nil, nil
	}
	rows, err := db.QueryContext(ctx,
		`SELECT COALESCE(g.series_id, ''), COALESCE(NULLIF(g.name_en, ''), g.name, '')
		 FROM games_name_fts f
		 JOIN games g ON g.appid = CAST(f.appid AS INTEGER)
		 WHERE f.games_name_fts MATCH ? AND g.removed_at IS NULL
		 LIMIT ?`, matchExpr, seriesExpandSampleLimit)
	if err != nil {
		return nil, nil
	}
	defer rows.Close()

	total := 0
	seriesCounts := map[string]int{}
	seriesConfirmed := map[string]bool{}
	prefixCounts := map[string]int{}
	for rows.Next() {
		var sid, title string
		if err := rows.Scan(&sid, &title); err != nil {
			return nil, nil
		}
		total++
		sid = strings.TrimSpace(sid)
		if sid != "" {
			seriesCounts[sid]++
			if seriesMatchesTitle(sid, title) {
				seriesConfirmed[sid] = true
			}
		}
		if pfx := englishPrefixKey(title); pfx != "" {
			prefixCounts[pfx]++
		}
	}
	if total == 0 || rows.Err() != nil {
		return nil, nil
	}

	type kv struct {
		key   string
		count int
	}
	var confirmed []kv
	for sid, cnt := range seriesCounts {
		if seriesConfirmed[sid] && cnt*4 >= total {
			confirmed = append(confirmed, kv{sid, cnt})
		}
	}
	slices.SortFunc(confirmed, func(a, b kv) int {
		if a.count != b.count {
			return b.count - a.count
		}
		return strings.Compare(a.key, b.key)
	})
	if len(confirmed) > maxExpandedSeries {
		confirmed = confirmed[:maxExpandedSeries]
	}

	var seriesIDs []string
	var extraExprs []string
	seenExpr := map[string]bool{}
	for _, item := range confirmed {
		seriesIDs = append(seriesIDs, item.key)
		if expr := ftsPhraseExpr(item.key); expr != "" && !seenExpr[expr] {
			seenExpr[expr] = true
			extraExprs = append(extraExprs, expr)
		}
	}

	// 若未命中可信 series_id（如系列尚未归组或标签异常），按英文共同前缀补全。
	if len(seriesIDs) == 0 {
		var prefixes []kv
		for pfx, cnt := range prefixCounts {
			if cnt*2 >= total && (cnt >= 2 || total == 1) {
				prefixes = append(prefixes, kv{pfx, cnt})
			}
		}
		slices.SortFunc(prefixes, func(a, b kv) int {
			if a.count != b.count {
				return b.count - a.count
			}
			return strings.Compare(a.key, b.key)
		})
		if len(prefixes) > 1 {
			prefixes = prefixes[:1]
		}
		for _, item := range prefixes {
			if expr := ftsPhraseExpr(item.key); expr != "" && !seenExpr[expr] {
				seenExpr[expr] = true
				extraExprs = append(extraExprs, expr)
			}
		}
	}
	return seriesIDs, extraExprs
}
