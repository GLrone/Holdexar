package rates

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"holdexar/server-go/internal/httpx"
)

const (
	clusterGapDays      = 7
	historyStartKey     = "fx.history_start"
	defaultHistoryStart = "2010-01-01"
	minHistoryStart     = "1999-01-04"
	maxWindowDays       = 365
)

type gapCurrency struct {
	Missing int    `json:"missing"`
	Carried int    `json:"carried"`
	First   string `json:"first"`
	Last    string `json:"last"`
}

type gapWindow struct {
	Start string `json:"start"`
	End   string `json:"end"`
	Days  int    `json:"days"`
}

type gapScan struct {
	Currencies   map[string]gapCurrency `json:"currencies"`
	Windows      []gapWindow            `json:"windows"`
	TotalDays    int                    `json:"totalDays"`
	TotalPairs   int                    `json:"totalPairs"`
	Horizon      string                 `json:"horizon"`
	HistoryStart string                 `json:"historyStart"`
}

func normalizeHistoryStart(raw, horizon string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", errors.New("起始日期不能为空")
	}
	if len(s) == 4 && isAllDigits(s) {
		s += "-01-01"
	} else if len(s) == 7 && s[4] == '-' && isAllDigits(s[:4]) && isAllDigits(s[5:]) {
		s += "-01"
	}
	parsed, err := time.Parse("2006-01-02", s)
	if err != nil || parsed.Format("2006-01-02") != s {
		return "", errors.New("起始日期格式应为 YYYY 或 YYYY-MM-DD")
	}
	if s < minHistoryStart {
		return "", fmt.Errorf("起始日期不能早于 %s", minHistoryStart)
	}
	if horizon != "" && s > horizon {
		return "", fmt.Errorf("起始日期不能晚于 %s", horizon)
	}
	return s, nil
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func loadHistoryStart(ctx context.Context, db *sql.DB, horizon string) string {
	var raw string
	err := db.QueryRowContext(ctx, "SELECT value_json FROM app_settings WHERE key = ?", historyStartKey).Scan(&raw)
	if err != nil {
		return defaultHistoryStart
	}
	var value string
	if json.Unmarshal([]byte(raw), &value) != nil {
		value = strings.Trim(strings.TrimSpace(raw), `"`)
	}
	normalized, err := normalizeHistoryStart(value, horizon)
	if err != nil {
		return defaultHistoryStart
	}
	return normalized
}

func (h *handler) historyGaps(w http.ResponseWriter, r *http.Request) {
	today := beijingTodayFn()
	horizon := today.AddDate(0, 0, -1).Format("2006-01-02")
	startOverride := ""
	if vals, ok := r.URL.Query()["start"]; ok && strings.TrimSpace(vals[0]) != "" {
		normalized, err := normalizeHistoryStart(vals[0], horizon)
		if err != nil {
			httpx.WriteValidationError(w, err.Error())
			return
		}
		startOverride = normalized
	}
	result, err := scanHistoryGaps(r.Context(), h.db, today, startOverride)
	if err != nil {
		http.Error(w, "缺口扫描失败："+err.Error(), http.StatusInternalServerError)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, result)
}

// scanHistoryGaps 从历史起始日扫描全部白名单币种至昨天，跳过历史源已覆写过的日期以避免休市币种反复重拉。
func scanHistoryGaps(ctx context.Context, db *sql.DB, today time.Time, startOverride string) (*gapScan, error) {
	horizon := today.AddDate(0, 0, -1).Format("2006-01-02")
	historyStart := startOverride
	if historyStart == "" {
		historyStart = loadHistoryStart(ctx, db, horizon)
	}
	marks, providerDays, err := loadMarks(ctx, db)
	if err != nil {
		return nil, err
	}

	result := &gapScan{
		Currencies:   map[string]gapCurrency{},
		Windows:      []gapWindow{},
		Horizon:      horizon,
		HistoryStart: historyStart,
	}
	if historyStart > horizon {
		return result, nil
	}
	pending := map[string]bool{}
	totalPairs := 0

	codes := make([]string, 0, len(allowedCurrencies))
	for code := range allowedCurrencies {
		codes = append(codes, code)
	}
	slices.Sort(codes)

	spanDays := diffDays(historyStart, horizon) + 1
	for _, code := range codes {
		days := marks[code]
		missing, carried, first, last := 0, 0, "", ""
		for i := 0; i < spanDays; i++ {
			day := addDays(historyStart, i)
			if providerDays[day] {
				continue
			}
			kind, recorded := days[day]
			isCarried := recorded && kind == "carried"
			if !recorded || isCarried {
				if isCarried {
					carried++
				} else {
					missing++
				}
				if first == "" {
					first = day
				}
				last = day
				pending[day] = true
			}
		}
		if first == "" {
			continue
		}
		result.Currencies[code] = gapCurrency{
			Missing: missing, Carried: carried, First: first, Last: last,
		}
		totalPairs += missing + carried
	}
	result.TotalPairs = totalPairs
	result.TotalDays = len(pending)
	result.Windows = buildWindows(pending)
	return result, nil
}

// loadMarks 兼容无 canonical 列旧行（取 fetched_at 日期），同日多行保留语义更强的一条，并记录历史源已落盘的日期。
func loadMarks(ctx context.Context, db *sql.DB) (map[string]map[string]string, map[string]bool, error) {
	rows, err := db.QueryContext(ctx,
		// CAST 回文本：驱动会按 DATE/DATETIME 声明列解析成 time.Time，读端要的是库内原文
		"SELECT currency_code, CAST(rate_date AS TEXT), CAST(fetched_at AS TEXT), source_kind, source FROM fx_rate_history")
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()

	marks := map[string]map[string]string{}
	providerDays := map[string]bool{}
	for rows.Next() {
		var code string
		var rateDate, fetchedAt, kind, source sql.NullString
		if err := rows.Scan(&code, &rateDate, &fetchedAt, &kind, &source); err != nil {
			return nil, nil, err
		}
		code = strings.ToUpper(code)
		if !allowedCurrencies[code] {
			continue
		}
		day, ok := dayOf(rateDate)
		if !ok {
			day, ok = dayOf(fetchedAt)
		}
		if !ok {
			continue
		}
		if strings.EqualFold(source.String, historySource) {
			providerDays[day] = true
		}
		resolved := resolveKind(kind, source)
		bucket := marks[code]
		if bucket == nil {
			bucket = map[string]string{}
			marks[code] = bucket
		}
		if cur, seen := bucket[day]; !seen || kindRank(resolved) > kindRank(cur) {
			bucket[day] = resolved
		}
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	return marks, providerDays, nil
}

func dayOf(v sql.NullString) (string, bool) {
	if !v.Valid || len(v.String) < 10 {
		return "", false
	}
	head := v.String[:10]
	if _, err := time.Parse("2006-01-02", head); err != nil {
		return "", false
	}
	return head, true
}

// resolveKind bing.currencyapi 一律判 carried；缺 source_kind 时 backfill 判 carried，其余 observed。
func resolveKind(kind, source sql.NullString) string {
	if strings.EqualFold(source.String, "bing.currencyapi") {
		return "carried"
	}
	if kind.Valid && kind.String != "" {
		return strings.ToLower(kind.String)
	}
	switch strings.ToLower(source.String) {
	case "backfill", "bing.currencyapi":
		return "carried"
	}
	return "observed"
}

func kindRank(kind string) int {
	switch kind {
	case "observed":
		return 3
	case "derived":
		return 2
	case "carried":
		return 1
	}
	return 0
}

// buildWindows 将间隔 ≤ clusterGapDays 的待修复日并段，并按 maxWindowDays 切分。
func buildWindows(pending map[string]bool) []gapWindow {
	days := make([]string, 0, len(pending))
	for d := range pending {
		days = append(days, d)
	}
	slices.Sort(days)
	windows := []gapWindow{}
	for i := 0; i < len(days); {
		j := i
		for j+1 < len(days) && diffDays(days[j], days[j+1]) <= clusterGapDays {
			j++
		}
		for cursor := days[i]; cursor <= days[j]; {
			end := addDays(cursor, maxWindowDays-1)
			if end > days[j] {
				end = days[j]
			}
			windows = append(windows, gapWindow{
				Start: cursor, End: end, Days: diffDays(cursor, end) + 1,
			})
			cursor = addDays(end, 1)
		}
		i = j + 1
	}
	return windows
}

func diffDays(a, b string) int {
	ta, errA := time.Parse("2006-01-02", a)
	tb, errB := time.Parse("2006-01-02", b)
	if errA != nil || errB != nil {
		return 0
	}
	return int(tb.Sub(ta).Hours() / 24)
}

func addDays(day string, n int) string {
	t, err := time.Parse("2006-01-02", day)
	if err != nil {
		return day
	}
	return t.AddDate(0, 0, n).Format("2006-01-02")
}
