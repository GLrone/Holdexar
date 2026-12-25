package xlsxreport

import (
	"archive/zip"
	"context"
	"database/sql"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"holdexar/server-go/internal/timeutil"
)

const (
	exportDirName = "exports"
	xlsxSubDir    = "xlsx"
	xlsxSuffix    = ".xlsx"
	zipSuffix     = ".zip"
	maxFileRunes  = 100
)

var specialRegionHeaders = map[string]string{
	"pk": "南亚（South Asia - USD）",
}

var windowsReservedNames = map[string]bool{
	"CON": true, "PRN": true, "AUX": true, "NUL": true,
	"COM1": true, "COM2": true, "COM3": true, "COM4": true, "COM5": true,
	"COM6": true, "COM7": true, "COM8": true, "COM9": true,
	"LPT1": true, "LPT2": true, "LPT3": true, "LPT4": true, "LPT5": true,
	"LPT6": true, "LPT7": true, "LPT8": true, "LPT9": true,
}

type Options struct {
	FileName             string `json:"fileName"`
	Author               string `json:"author"`
	OnlyGames            bool   `json:"onlyGames"`
	OnlyDiscounted       bool   `json:"onlyDiscounted"`
	IncludeRegionalSplit bool   `json:"includeRegionalSplit"`
}

type Result struct {
	Path        string `json:"-"`
	Name        string `json:"name"`
	SizeBytes   int64  `json:"sizeBytes"`
	GameCount   int    `json:"gameCount"`
	SheetCount  int    `json:"sheetCount"`
	RegionCount int    `json:"regionCount"`
	CreatedAt   string `json:"createdAt"`
}

type Item struct {
	Name      string `json:"name"`
	SizeBytes int64  `json:"sizeBytes"`
	CreatedAt string `json:"createdAt"`
}

type ValidationError struct{ Msg string }

func (e ValidationError) Error() string { return e.Msg }

func ExportDir(dataDir string) string {
	path := filepath.Join(dataDir, exportDirName, xlsxSubDir)
	_ = os.MkdirAll(path, 0o700)
	return path
}

func hasAllowedSuffix(name string) bool {
	return strings.HasSuffix(name, xlsxSuffix) || strings.HasSuffix(name, zipSuffix)
}

func SafeReportPath(dataDir, name string) (string, error) {
	return SafePathIn(ExportDir(dataDir), name)
}

func SafePathIn(dir, name string) (string, error) {
	if !isValidStoredName(name, hasAllowedSuffix) {
		return "", fmt.Errorf("非法表格文件名: %q", name)
	}
	base := filepath.Clean(dir)
	path := filepath.Join(base, name)
	if filepath.Clean(path) != filepath.Join(base, name) {
		return "", fmt.Errorf("非法表格文件名: %q", name)
	}
	return path, nil
}

func isValidStoredName(name string, suffixOK func(string) bool) bool {
	if name == "" || name == "." || name == ".." || !suffixOK(name) {
		return false
	}
	if strings.Contains(name, "..") || strings.HasPrefix(name, " ") || strings.HasSuffix(name, " ") || strings.HasPrefix(name, ".") {
		return false
	}
	if utf8.RuneCountInString(name) > maxFileRunes+8 {
		return false
	}
	for _, r := range name {
		if r < 0x20 || r == 0x7f || strings.ContainsRune(`\/:*?"<>|`, r) {
			return false
		}
	}
	stem := strings.TrimSuffix(name, filepath.Ext(name))
	if stem == "" || strings.HasSuffix(stem, ".") || strings.HasSuffix(stem, " ") {
		return false
	}
	if windowsReservedNames[strings.ToUpper(stem)] {
		return false
	}
	return true
}

func sanitizeBaseFileName(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	for _, ext := range []string{xlsxSuffix, zipSuffix} {
		if len(s) >= len(ext) && strings.EqualFold(s[len(s)-len(ext):], ext) {
			s = strings.TrimSpace(s[:len(s)-len(ext)])
		}
	}
	if s == "" {
		return "", nil
	}
	var b strings.Builder
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			continue
		}
		if strings.ContainsRune(`\/:*?"<>|`, r) {
			b.WriteRune('_')
			continue
		}
		b.WriteRune(r)
	}
	cleaned := strings.Trim(strings.TrimSpace(b.String()), ".")
	for strings.Contains(cleaned, "..") {
		cleaned = strings.ReplaceAll(cleaned, "..", "_")
	}
	cleaned = strings.TrimSpace(cleaned)
	if cleaned == "" {
		return "", ValidationError{Msg: "文件名不能仅包含特殊符号"}
	}
	if utf8.RuneCountInString(cleaned) > maxFileRunes {
		return "", ValidationError{Msg: fmt.Sprintf("文件名不能超过 %d 个字符", maxFileRunes)}
	}
	if windowsReservedNames[strings.ToUpper(cleaned)] {
		return "", ValidationError{Msg: "文件名不能使用系统保留名称"}
	}
	return cleaned, nil
}

func List(dataDir string) []Item {
	return ListIn(ExportDir(dataDir))
}

func ListIn(dir string) []Item {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return []Item{}
	}
	items := make([]Item, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !hasAllowedSuffix(entry.Name()) {
			continue
		}
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		items = append(items, Item{
			Name:      entry.Name(),
			SizeBytes: info.Size(),
			CreatedAt: info.ModTime().In(timeutil.Beijing).Format("2006-01-02 15:04:05"),
		})
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].CreatedAt != items[j].CreatedAt {
			return items[i].CreatedAt > items[j].CreatedAt
		}
		return items[i].Name > items[j].Name
	})
	return items
}

type regionSpec struct {
	code     string
	name     string
	header   string
	currency string
}

type priceEntry struct {
	present bool
	locked  bool
	cny     float64
}

type gameItem struct {
	appid           string
	name            string
	storeURL        string
	discount        string
	hasDiscount     int
	isNewLow        int
	rateFloat       float64
	rateStr         string
	reviewsTotal    int64
	reviewsPositive int64
	prices          map[string]priceEntry
	cnPrice         priceEntry
	lowestRegion    string
	seriesID        string
}

func regionShortName(regionName string) string {
	switch regionName {
	case "中国":
		return "国区"
	case "中国香港":
		return "港区"
	case "中国台湾":
		return "台区"
	}
	runes := []rune(regionName)
	if len(runes) <= 2 {
		return regionName
	}
	return string(runes[0]) + "区"
}

func formatRegionHeader(code, name, currency string) string {
	if h, ok := specialRegionHeaders[code]; ok {
		return h
	}
	return fmt.Sprintf("%s（%s）", name, currency)
}

func cleanFileSegment(name string) string {
	return strings.NewReplacer(`\`, "_", `/`, "_", `:`, "_", `*`, "_", `?`, "_", `"`, "_", `<`, "_", `>`, "_", `|`, "_").Replace(name)
}

func loadEnabledRegions(ctx context.Context, db *sql.DB) ([]regionSpec, map[string]regionSpec, error) {
	rows, err := db.QueryContext(ctx, `
		SELECT LOWER(code), name, UPPER(currency)
		FROM crawl_regions
		WHERE enabled = 1
		ORDER BY CASE WHEN LOWER(code) = 'cn' THEN 0 ELSE 1 END, sort ASC, code ASC`)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()

	var list []regionSpec
	byCode := make(map[string]regionSpec)
	for rows.Next() {
		var code, name, curr string
		if err := rows.Scan(&code, &name, &curr); err != nil {
			return nil, nil, err
		}
		if _, dup := byCode[code]; dup {
			continue
		}
		spec := regionSpec{code: code, name: name, header: formatRegionHeader(code, name, curr), currency: curr}
		list = append(list, spec)
		byCode[code] = spec
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	if _, hasCN := byCode["cn"]; !hasCN {
		cn := regionSpec{code: "cn", name: "中国", header: "中国（CNY）", currency: "CNY"}
		list = append([]regionSpec{cn}, list...)
		byCode["cn"] = cn
	}
	return list, byCode, nil
}

func loadFXRates(ctx context.Context, db *sql.DB) (map[string]float64, error) {
	rates := map[string]float64{"CNY": 1.0}
	rows, err := db.QueryContext(ctx, `SELECT UPPER(currency_code), rate_to_cny FROM fx_rates WHERE rate_to_cny > 0`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var code string
		var rate float64
		if err := rows.Scan(&code, &rate); err != nil {
			return nil, err
		}
		rates[code] = rate
	}
	return rates, rows.Err()
}

type rawPrice struct {
	currency    string
	price       sql.NullInt64
	dp          int
	status      string
	cnyFen      sql.NullInt64
	steamAnswer string
}

func comparablePrices(prices map[string]priceEntry) map[string]float64 {
	positive := make(map[string]float64)
	for code, p := range prices {
		if p.present && !p.locked && p.cny > 0 {
			positive[code] = p.cny
		}
	}
	if len(positive) > 0 {
		return positive
	}
	all := make(map[string]float64)
	for code, p := range prices {
		if p.present && !p.locked {
			all[code] = p.cny
		}
	}
	return all
}

func getDiffTier(diff float64) int {
	switch {
	case diff > 50:
		return 6
	case diff > 40:
		return 5
	case diff > 30:
		return 4
	case diff > 20:
		return 3
	case diff > 10:
		return 2
	case diff > 5:
		return 1
	default:
		return 0
	}
}

func loadGamesAndPrices(ctx context.Context, db *sql.DB, opts Options) ([]regionSpec, map[string]regionSpec, []*gameItem, map[string][]*gameItem, error) {
	regions, byCode, err := loadEnabledRegions(ctx, db)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	fxRates, err := loadFXRates(ctx, db)
	if err != nil {
		return nil, nil, nil, nil, err
	}

	priceMap := make(map[int64]map[string]rawPrice)
	pRows, err := db.QueryContext(ctx, `
		SELECT appid, LOWER(region_code), COALESCE(UPPER(currency), ''),
		       price, COALESCE(discount_percent, 0), price_status, cny_fen,
		       COALESCE(steam_answer, '')
		FROM game_current_prices`)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	defer pRows.Close()

	for pRows.Next() {
		var appid int64
		var rcode string
		var rp rawPrice
		if err := pRows.Scan(&appid, &rcode, &rp.currency, &rp.price, &rp.dp, &rp.status, &rp.cnyFen, &rp.steamAnswer); err != nil {
			return nil, nil, nil, nil, err
		}
		if _, enabled := byCode[rcode]; !enabled {
			continue
		}
		m := priceMap[appid]
		if m == nil {
			m = make(map[string]rawPrice, len(regions))
			priceMap[appid] = m
		}
		m[rcode] = rp
	}
	if err := pRows.Err(); err != nil {
		return nil, nil, nil, nil, err
	}

	gRows, err := db.QueryContext(ctx, `
		SELECT g.appid, COALESCE(g.name, ''), COALESCE(g.name_cn, ''), COALESCE(g.name_en, ''),
		       COALESCE(g.type, ''), COALESCE(g.store_url, ''),
		       g.positive_rate, COALESCE(g.positive_reviews, 0), COALESCE(g.review_count, 0),
		       COALESCE(g.hl_flag, 0), COALESCE(g.series_id, '')
		FROM games g
		WHERE g.removed_at IS NULL
		  AND COALESCE(g.is_imported,0)=0
		  AND g.appid NOT IN (SELECT appid FROM catalog_removals)`)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	defer gRows.Close()

	var allGames []*gameItem
	grouped := make(map[string][]*gameItem)

	for gRows.Next() {
		var (
			appidInt, posReviews, revCount int64
			name, nameCN, nameEN           string
			appType, storeURL, seriesID    string
			posRate                        sql.NullInt64
			hlFlag                         int
		)
		if err := gRows.Scan(&appidInt, &name, &nameCN, &nameEN, &appType, &storeURL, &posRate, &posReviews, &revCount, &hlFlag, &seriesID); err != nil {
			return nil, nil, nil, nil, err
		}
		rt := strings.ToUpper(strings.TrimSpace(appType))
		if opts.OnlyGames && !strings.Contains(rt, "GAME") && !strings.Contains(rt, "DLC") {
			continue
		}
		displayName := strings.TrimSpace(nameCN)
		if displayName == "" {
			displayName = strings.TrimSpace(name)
		}
		if displayName == "" {
			displayName = strings.TrimSpace(nameEN)
		}
		if displayName == "" {
			continue
		}

		appidStr := strconv.FormatInt(appidInt, 10)
		url := strings.TrimSpace(storeURL)
		if url == "" {
			url = fmt.Sprintf("https://store.steampowered.com/app/%d/", appidInt)
		}

		pInfo := priceMap[appidInt]
		prices := make(map[string]priceEntry, len(regions))
		maxValidDP := 0
		hasPaid := false

		for _, reg := range regions {
			rp, ok := pInfo[reg.code]
			if !ok {
				continue
			}
			if rp.status == "locked" {
				prices[reg.code] = priceEntry{present: true, locked: true}
				continue
			}
			if rp.status != "ok" {
				continue
			}
			var val float64
			valid := false
			if rp.cnyFen.Valid {
				val = float64(rp.cnyFen.Int64) / 100.0
				valid = true
			} else if rp.price.Valid && rp.price.Int64 == 0 {
				val = 0
				valid = true
			} else if rp.price.Valid && rp.price.Int64 > 0 {
				curr := rp.currency
				if curr == "" {
					curr = reg.currency
				}
				if rate := fxRates[curr]; rate > 0 {
					val = (float64(rp.price.Int64) / 100.0) * rate
					valid = true
				}
			}
			if !valid {
				continue
			}
			prices[reg.code] = priceEntry{present: true, cny: val}
			if val > 0 {
				hasPaid = true
			}
			if rp.dp > maxValidDP {
				maxValidDP = rp.dp
			}
		}

		if hasPaid {
			for code, pe := range prices {
				if pe.present && !pe.locked && pe.cny == 0 {
					if rp, ok := pInfo[code]; ok && rp.steamAnswer != "free" {
						delete(prices, code)
					}
				}
			}
		}

		cnEntry := prices["cn"]
		dp := 0
		if cnRP, ok := pInfo["cn"]; ok && cnRP.status == "ok" && cnEntry.present && !cnEntry.locked {
			dp = cnRP.dp
		} else if maxValidDP > 0 {
			dp = maxValidDP
		}
		if opts.OnlyDiscounted && dp <= 0 {
			continue
		}
		discount := ""
		hasDiscount := 0
		if dp > 0 {
			discount = fmt.Sprintf("-%d%%", dp)
			hasDiscount = 1
		}

		rateFloat := 0.0
		if revCount > 0 && posReviews > 0 {
			rateFloat = float64(posReviews) / float64(revCount) * 100.0
		} else if posRate.Valid && posRate.Int64 > 0 {
			rateFloat = float64(posRate.Int64) / 100.0
		}
		rateStr := "N/A"
		if rateFloat > 0 {
			rateStr = fmt.Sprintf("%.1f%%", rateFloat)
		}

		comp := comparablePrices(prices)
		lowestRegion := "未发行"
		if len(comp) > 0 {
			bestVal := math.MaxFloat64
			for _, reg := range regions {
				if val, ok := comp[reg.code]; ok && val < bestVal {
					bestVal = val
					lowestRegion = reg.name
				}
			}
		}

		isNewLow := 0
		if hlFlag == 1 {
			isNewLow = 1
		}
		item := &gameItem{
			appid:           appidStr,
			name:            displayName,
			storeURL:        url,
			discount:        discount,
			hasDiscount:     hasDiscount,
			isNewLow:        isNewLow,
			rateFloat:       rateFloat,
			rateStr:         rateStr,
			reviewsTotal:    revCount,
			reviewsPositive: posReviews,
			prices:          prices,
			cnPrice:         cnEntry,
			lowestRegion:    lowestRegion,
			seriesID:        strings.TrimSpace(seriesID),
		}

		groupedToAny := false
		if cnVal, ok := comp["cn"]; ok && cnVal > 0 {
			for _, reg := range regions {
				if reg.code == "cn" {
					continue
				}
				if val, ok := comp[reg.code]; ok && val < cnVal {
					folder := cleanFileSegment(reg.name)
					grouped[folder] = append(grouped[folder], item)
					groupedToAny = true
				}
			}
		}
		if !groupedToAny {
			folder := cleanFileSegment(lowestRegion)
			grouped[folder] = append(grouped[folder], item)
		}

		allGames = append(allGames, item)
	}
	if err := gRows.Err(); err != nil {
		return nil, nil, nil, nil, err
	}
	return regions, byCode, allGames, grouped, nil
}

type sortTuple struct {
	hasDiscount     int
	isUnlocked      int
	hlPriority      int
	isRegionLowest  int
	primarySortVal  float64
	reviewTier      int64
	rateFloat       float64
}

func compareSortTuple(a, b sortTuple) bool {
	if a.hasDiscount != b.hasDiscount {
		return a.hasDiscount > b.hasDiscount
	}
	if a.isUnlocked != b.isUnlocked {
		return a.isUnlocked > b.isUnlocked
	}
	if a.hlPriority != b.hlPriority {
		return a.hlPriority > b.hlPriority
	}
	if a.isRegionLowest != b.isRegionLowest {
		return a.isRegionLowest > b.isRegionLowest
	}
	if a.primarySortVal != b.primarySortVal {
		return a.primarySortVal > b.primarySortVal
	}
	if a.reviewTier != b.reviewTier {
		return a.reviewTier > b.reviewTier
	}
	return a.rateFloat > b.rateFloat
}

func buildComplexKey(g *gameItem) sortTuple {
	isUnlocked := 0
	if g.cnPrice.present && !g.cnPrice.locked {
		isUnlocked = 1
	}
	comp := comparablePrices(g.prices)
	primary := 0.0
	if isUnlocked == 1 {
		minForeign := math.MaxFloat64
		for code, val := range comp {
			if code != "cn" && val < minForeign {
				minForeign = val
			}
		}
		diff := 0.0
		if cnVal, ok := comp["cn"]; ok && minForeign < math.MaxFloat64 {
			if d := cnVal - minForeign; d > 0 {
				diff = d
			}
		}
		primary = float64(getDiffTier(diff))
	} else {
		minPrice := 99999.0
		for _, val := range comp {
			if val < minPrice {
				minPrice = val
			}
		}
		primary = -minPrice
	}
	hlPriority := 0
	if g.hasDiscount == 1 && g.isNewLow == 1 && g.reviewsTotal > 1000 {
		hlPriority = 1
	}
	return sortTuple{
		hasDiscount:    g.hasDiscount,
		isUnlocked:     isUnlocked,
		hlPriority:     hlPriority,
		primarySortVal: primary,
		reviewTier:     g.reviewsTotal / 1000,
		rateFloat:      g.rateFloat,
	}
}

func buildRegionKey(g *gameItem, regionCode string) sortTuple {
	isUnlocked := 0
	if g.cnPrice.present && !g.cnPrice.locked {
		isUnlocked = 1
	}
	comp := comparablePrices(g.prices)
	globalMin := math.MaxFloat64
	for _, val := range comp {
		if val < globalMin {
			globalMin = val
		}
	}
	regionVal, hasRegion := comp[regionCode]
	isRegionLowest := 0
	if hasRegion && globalMin < math.MaxFloat64 && math.Abs(regionVal-globalMin) < 0.01 {
		isRegionLowest = 1
	}
	primary := 0.0
	if cnVal, hasCN := comp["cn"]; isUnlocked == 1 && hasCN && hasRegion {
		diff := cnVal - regionVal
		if diff < 0 {
			diff = 0
		}
		primary = float64(getDiffTier(diff))
	} else if isUnlocked == 0 {
		if globalMin < math.MaxFloat64 {
			primary = -globalMin
		} else {
			primary = -99999
		}
	}
	hlPriority := 0
	if g.hasDiscount == 1 && g.isNewLow == 1 && g.reviewsTotal > 1000 {
		hlPriority = 1
	}
	return sortTuple{
		hasDiscount:    g.hasDiscount,
		isUnlocked:     isUnlocked,
		hlPriority:     hlPriority,
		isRegionLowest: isRegionLowest,
		primarySortVal: primary,
		reviewTier:     g.reviewsTotal / 1000,
		rateFloat:      g.rateFloat,
	}
}

func sortGames(items []*gameItem, regionCode string) {
	keys := make([]sortTuple, len(items))
	for i, g := range items {
		if regionCode == "" {
			keys[i] = buildComplexKey(g)
		} else {
			keys[i] = buildRegionKey(g, regionCode)
		}
	}
	order := make([]int, len(items))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(i, j int) bool {
		return compareSortTuple(keys[order[i]], keys[order[j]])
	})
	sorted := make([]*gameItem, len(items))
	for i, idx := range order {
		sorted[i] = items[idx]
	}
	copy(items, sorted)
}

func applySeriesGrouping(items []*gameItem) []*gameItem {
	seriesMembers := make(map[string][]*gameItem)
	for _, g := range items {
		if g.seriesID != "" {
			seriesMembers[g.seriesID] = append(seriesMembers[g.seriesID], g)
		}
	}
	out := make([]*gameItem, 0, len(items))
	added := make(map[string]bool, len(items))
	for _, g := range items {
		if added[g.appid] {
			continue
		}
		if members := seriesMembers[g.seriesID]; g.seriesID != "" && len(members) >= 2 {
			for _, m := range members {
				if !added[m.appid] {
					out = append(out, m)
					added[m.appid] = true
				}
			}
		} else {
			out = append(out, g)
			added[g.appid] = true
		}
	}
	return out
}

func selectTopForeignCodes(first *gameItem, regionCode string, regions []regionSpec) []string {
	comp := comparablePrices(first.prices)
	type cand struct {
		code string
		val  float64
	}
	var cands []cand
	for _, reg := range regions {
		if reg.code == "cn" {
			continue
		}
		if val, ok := comp[reg.code]; ok {
			cands = append(cands, cand{code: reg.code, val: val})
		}
	}
	sort.SliceStable(cands, func(i, j int) bool { return cands[i].val < cands[j].val })
	top := make([]string, 0, 4)
	for i := 0; i < len(cands) && i < 4; i++ {
		top = append(top, cands[i].code)
	}
	if regionCode != "" && regionCode != "cn" {
		found := false
		for _, c := range top {
			if c == regionCode {
				found = true
				break
			}
		}
		if !found {
			if _, exists := first.prices[regionCode]; exists {
				if len(top) >= 4 {
					top[len(top)-1] = regionCode
				} else {
					top = append(top, regionCode)
				}
			}
		}
	}
	return top
}

func formatPriceCell(pe priceEntry) cell {
	if !pe.present {
		return cell{kind: cellEmpty}
	}
	if pe.locked {
		return strCell("锁区")
	}
	return numCell(pe.cny)
}

func hyperlinkCell(storeURL string) cell {
	if storeURL == "" {
		return cell{kind: cellEmpty}
	}
	safe := strings.ReplaceAll(storeURL, `"`, "")
	return formulaCell(fmt.Sprintf(`HYPERLINK("%s", "STEAM商品页")`, safe))
}

func buildAllSheet(allGames []*gameItem, regions []regionSpec) sheetSpec {
	headers := make([]string, 0, 8+len(regions))
	headers = append(headers, "AppID", "游戏名", "STEAM商品页", "折扣", "好评率", "评论数", "最低价区", "国区差价")
	for _, reg := range regions {
		headers = append(headers, reg.header)
	}

	rows := make([][]cell, 0, len(allGames))
	for _, g := range allGames {
		comp := comparablePrices(g.prices)
		if len(comp) == 0 {
			continue
		}
		bestVal := math.MaxFloat64
		bestCode := ""
		bestHeader := ""
		for _, reg := range regions {
			if val, ok := comp[reg.code]; ok && val < bestVal {
				bestVal = val
				bestCode = reg.code
				bestHeader = reg.header
			}
		}
		var diffCell cell
		if cnVal, ok := comp["cn"]; ok {
			if bestCode == "cn" {
				diffCell = strCell("-")
			} else {
				diffCell = numCell(cnVal - bestVal)
			}
		} else if g.cnPrice.locked {
			diffCell = strCell("锁区")
		}

		row := make([]cell, 0, len(headers))
		row = append(row,
			strCell(g.appid),
			strCell(g.name),
			hyperlinkCell(g.storeURL),
			strCell(g.discount),
			strCell(g.rateStr),
			intCell(g.reviewsTotal),
			strCell(bestHeader),
			diffCell,
		)
		for _, reg := range regions {
			row = append(row, formatPriceCell(g.prices[reg.code]))
		}
		rows = append(rows, row)
	}
	return sheetSpec{title: "ALL", tableName: "TableALL", headers: headers, rows: rows}
}

func buildRegionSheet(
	title string,
	tableName string,
	items []*gameItem,
	regionName string,
	regionCode string,
	regions []regionSpec,
	byCode map[string]regionSpec,
	omitCNExtraCols bool,
) sheetSpec {
	isCN := omitCNExtraCols && regionName == "中国"
	topCodes := selectTopForeignCodes(items[0], regionCode, regions)
	shortName := regionShortName(regionName)

	var headers []string
	if isCN {
		headers = []string{"AppID", "游戏名", "STEAM商品页", "折扣", "好评率", "评论数", "中国 (CNY)"}
	} else {
		headers = []string{"AppID", "游戏名", "STEAM商品页", "折扣", "好评率", "评论数", fmt.Sprintf("是否为%s最低", shortName), "中国 (CNY)"}
	}
	for _, c := range topCodes {
		headers = append(headers, fmt.Sprintf("%s (CNY)", byCode[c].name))
	}
	if !isCN {
		headers = append(headers, fmt.Sprintf("%s与国区差价", shortName))
	}

	rows := make([][]cell, 0, len(items))
	for _, g := range items {
		comp := comparablePrices(g.prices)
		globalMin := math.MaxFloat64
		for _, val := range comp {
			if val < globalMin {
				globalMin = val
			}
		}
		isLowest := "否"
		if regionCode != "" {
			if rv, ok := comp[regionCode]; ok && globalMin < math.MaxFloat64 && math.Abs(rv-globalMin) < 0.01 {
				isLowest = "是"
			}
		}

		row := make([]cell, 0, len(headers))
		row = append(row,
			strCell(g.appid),
			strCell(g.name),
			hyperlinkCell(g.storeURL),
			strCell(g.discount),
			strCell(g.rateStr),
			intCell(g.reviewsTotal),
		)
		if !isCN {
			row = append(row, strCell(isLowest))
		}
		row = append(row, formatPriceCell(g.cnPrice))

		var firstForeign float64
		hasFirstForeign := false
		for idx, c := range topCodes {
			if idx == 0 {
				if fv, ok := comp[c]; ok {
					firstForeign = fv
					hasFirstForeign = true
				}
			}
			row = append(row, formatPriceCell(g.prices[c]))
		}
		if !isCN {
			cnVal, hasCN := comp["cn"]
			var rv float64
			hasRV := false
			if regionCode != "" {
				rv, hasRV = comp[regionCode]
			} else if hasFirstForeign {
				rv, hasRV = firstForeign, true
			}
			if hasCN && hasRV {
				row = append(row, numCell(math.Abs(rv-cnVal)))
			} else {
				row = append(row, strCell("-"))
			}
		}
		rows = append(rows, row)
	}
	return sheetSpec{title: title, tableName: tableName, headers: headers, rows: rows}
}

// Create 从公开价格与目录表生成多区比价 Excel 报表（单文件 .xlsx 或含各区独立表的 .zip）。
func Create(ctx context.Context, db *sql.DB, dataDir string, opts Options) (*Result, error) {
	return CreateIn(ctx, db, ExportDir(dataDir), opts)
}

// CreateIn 将多区比价 Excel 报表写入指定导出目录（目录不存在时自动创建）。
func CreateIn(ctx context.Context, db *sql.DB, dir string, opts Options) (*Result, error) {
	baseName, err := sanitizeBaseFileName(opts.FileName)
	if err != nil {
		return nil, err
	}
	author := strings.TrimSpace(opts.Author)
	if utf8.RuneCountInString(author) > 40 {
		return nil, ValidationError{Msg: "作者署名不能超过 40 个字符"}
	}

	regions, byCode, allGames, grouped, err := loadGamesAndPrices(ctx, db, opts)
	if err != nil {
		return nil, fmt.Errorf("读取表格导出数据失败: %w", err)
	}

	nameToCode := make(map[string]string, len(regions))
	for _, r := range regions {
		nameToCode[cleanFileSegment(r.name)] = r.code
	}

	sortGames(allGames, "")
	allGames = applySeriesGrouping(allGames)

	sortedRegions := make([]string, 0, len(grouped))
	for rName, items := range grouped {
		if len(items) == 0 {
			continue
		}
		sortGames(items, nameToCode[rName])
		grouped[rName] = applySeriesGrouping(items)
		sortedRegions = append(sortedRegions, rName)
	}
	sort.Slice(sortedRegions, func(i, j int) bool {
		ci := strings.Contains(sortedRegions[i], "中国")
		cj := strings.Contains(sortedRegions[j], "中国")
		if ci != cj {
			return ci
		}
		return sortedRegions[i] < sortedRegions[j]
	})

	allSheet := buildAllSheet(allGames, regions)
	summarySheets := make([]sheetSpec, 0, 1+len(sortedRegions))
	summarySheets = append(summarySheets, allSheet)
	for _, rName := range sortedRegions {
		summarySheets = append(summarySheets, buildRegionSheet(
			truncateSheetTitle(rName),
			"Table_"+cleanFileSegment(rName),
			grouped[rName],
			rName,
			nameToCode[rName],
			regions,
			byCode,
			true,
		))
	}

	now := timeutil.Now()
	genTime := now.Format("2006-01-02 15:04:05")
	suffix := xlsxSuffix
	if opts.IncludeRegionalSplit {
		suffix = zipSuffix
	}
	if baseName == "" {
		baseName = "holdexar-prices-" + now.Format("20060102-150405")
	}

	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("创建表格导出目录失败: %w", err)
	}
	name := baseName + suffix
	path := filepath.Join(dir, name)
	for seq := 1; ; seq++ {
		if _, statErr := os.Stat(path); os.IsNotExist(statErr) {
			break
		}
		name = fmt.Sprintf("%s-%d%s", baseName, seq, suffix)
		path = filepath.Join(dir, name)
	}

	tmpPath := path + ".tmp"
	f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, fmt.Errorf("创建表格临时文件失败: %w", err)
	}
	var writeErr error
	if opts.IncludeRegionalSplit {
		writeErr = writeSplitArchive(f, baseName+xlsxSuffix, summarySheets, sortedRegions, grouped, nameToCode, regions, byCode, author, now)
	} else {
		writeErr = writeWorkbook(f, summarySheets, author, now)
	}
	closeErr := f.Close()
	if writeErr != nil || closeErr != nil {
		_ = os.Remove(tmpPath)
		if writeErr != nil {
			return nil, fmt.Errorf("写入表格文件失败: %w", writeErr)
		}
		return nil, fmt.Errorf("关闭表格文件失败: %w", closeErr)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		_ = os.Remove(tmpPath)
		return nil, fmt.Errorf("落盘表格文件失败: %w", err)
	}

	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("读取表格文件信息失败: %w", err)
	}
	return &Result{
		Path:        path,
		Name:        name,
		SizeBytes:   info.Size(),
		GameCount:   len(allSheet.rows),
		SheetCount:  len(summarySheets),
		RegionCount: len(regions),
		CreatedAt:   genTime,
	}, nil
}

func writeSplitArchive(
	dst *os.File,
	summaryName string,
	summarySheets []sheetSpec,
	sortedRegions []string,
	grouped map[string][]*gameItem,
	nameToCode map[string]string,
	regions []regionSpec,
	byCode map[string]regionSpec,
	author string,
	now time.Time,
) error {
	zw := zip.NewWriter(dst)
	defer zw.Close()

	sw, err := zw.Create(summaryName)
	if err != nil {
		return err
	}
	if err := writeWorkbook(sw, summarySheets, author, now); err != nil {
		return err
	}
	for _, rName := range sortedRegions {
		items := grouped[rName]
		if len(items) == 0 {
			continue
		}
		entryPath := fmt.Sprintf("%s/%s_games.xlsx", rName, rName)
		rw, err := zw.Create(entryPath)
		if err != nil {
			return err
		}
		sheet := buildRegionSheet(
			"Steam Games",
			"Table_"+cleanFileSegment(rName),
			items,
			rName,
			nameToCode[rName],
			regions,
			byCode,
			false,
		)
		if err := writeWorkbook(rw, []sheetSpec{sheet}, author, now); err != nil {
			return err
		}
	}
	return zw.Close()
}
