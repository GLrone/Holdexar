package htmlreport

import (
	"bytes"
	"context"
	"database/sql"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"html"
	"maps"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"

	"holdexar/server-go/internal/bundles"
	"holdexar/server-go/internal/games"
	"holdexar/server-go/internal/timeutil"
)

//go:embed assets/template.html
var templateHTML string

//go:embed assets/store_shared.css
var storeSharedCSS string

//go:embed assets/report_shell.css
var reportShellCSS string

//go:embed assets/report.js
var reportJS string

//go:embed assets/bundleCompletion.mjs
var bundleCompletionJS string

//go:embed assets/icons/site_logo_light.png
var iconLogoLight []byte

//go:embed assets/icons/site_logo_dark.png
var iconLogoDark []byte

//go:embed assets/icons/logo_steam.png
var iconSteam []byte

//go:embed assets/icons/logo_family.png
var iconFamily []byte

//go:embed assets/icons/logo_card.png
var iconCard []byte

//go:embed assets/icons/logo_epic.ico
var iconEpic []byte

//go:embed assets/icons/logo_hb.ico
var iconHB []byte

//go:embed assets/icons/logo_xgp.ico
var iconXGP []byte

//go:embed assets/icons/logo_steampy.png
var iconSteamPY []byte

//go:embed assets/icons/logo_steamcici.jpg
var iconSteamCICI []byte

const (
	exportDirName = "exports"
	htmlSubDir    = "html"
	reportSuffix  = ".html"
	defaultTitle  = "Holdexar Steam 跨区比价报告"
	dlcExemptID   = 2778580
	maxFileRunes  = 100
)

var windowsReservedNames = map[string]bool{
	"CON": true, "PRN": true, "AUX": true, "NUL": true,
	"COM1": true, "COM2": true, "COM3": true, "COM4": true, "COM5": true,
	"COM6": true, "COM7": true, "COM8": true, "COM9": true,
	"LPT1": true, "LPT2": true, "LPT3": true, "LPT4": true, "LPT5": true,
	"LPT6": true, "LPT7": true, "LPT8": true, "LPT9": true,
}

type Options struct {
	Top100         []int64 `json:"-"`
	Userscript     string  `json:"-"`
	FileName       string  `json:"fileName,omitempty"`
	Title          string  `json:"title"`
	AuthorLabel    string  `json:"authorLabel,omitempty"`
	AuthorURL      string  `json:"authorUrl,omitempty"`
	IncludeBundles bool    `json:"includeBundles"`
	OnlyDiscounted bool    `json:"onlyDiscounted"`
	ExcludeDlc     bool    `json:"excludeDlc"`
}

type Result struct {
	Path        string `json:"-"`
	Name        string `json:"name"`
	Title       string `json:"title"`
	SizeBytes   int64  `json:"sizeBytes"`
	GameCount   int    `json:"gameCount"`
	BundleCount int    `json:"bundleCount"`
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
	path := filepath.Join(dataDir, exportDirName, htmlSubDir)
	_ = os.MkdirAll(path, 0o700)
	return path
}

func SafeReportPath(dataDir, name string) (string, error) {
	return SafePathIn(ExportDir(dataDir), name)
}

func SafePathIn(dir, name string) (string, error) {
	if !isValidReportFileName(name) {
		return "", fmt.Errorf("非法报告文件名: %q", name)
	}
	base := filepath.Clean(dir)
	path := filepath.Join(base, name)
	if filepath.Clean(path) != filepath.Join(base, name) {
		return "", fmt.Errorf("非法报告文件名: %q", name)
	}
	return path, nil
}

func isValidReportFileName(name string) bool {
	if name == "" || name == "." || name == ".." || !strings.HasSuffix(name, reportSuffix) {
		return false
	}
	if strings.Contains(name, "..") || strings.HasPrefix(name, " ") || strings.HasSuffix(name, " ") || strings.HasPrefix(name, ".") {
		return false
	}
	if len([]rune(name)) > maxFileRunes+len(reportSuffix) {
		return false
	}
	for _, r := range name {
		if r < 0x20 || r == 0x7f || strings.ContainsRune(`\/:*?"<>|`, r) {
			return false
		}
	}
	stem := strings.TrimSuffix(name, reportSuffix)
	if stem == "" || strings.HasSuffix(stem, ".") || strings.HasSuffix(stem, " ") {
		return false
	}
	return !windowsReservedNames[strings.ToUpper(stem)]
}

func sanitizeBaseFileName(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if len(s) >= len(reportSuffix) && strings.EqualFold(s[len(s)-len(reportSuffix):], reportSuffix) {
		s = strings.TrimSpace(s[:len(s)-len(reportSuffix)])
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
	if len([]rune(cleaned)) > maxFileRunes {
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
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), reportSuffix) {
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

type regionMeta struct {
	Code     string `json:"c"`
	Name     string `json:"n"`
	Currency string `json:"u"`
}

// priceCell: [cnyFen, formattedNative, statusFlag(0=ok, 1=free, 2=stale), subID, nativeCents]
type gameRecord struct {
	ID            int64             `json:"id"`
	Name          string            `json:"n"`
	NameEn        string            `json:"ne,omitempty"`
	Rate          *float64          `json:"r,omitempty"`
	Reviews       int64             `json:"rc"`
	Discount      int               `json:"d,omitempty"`
	DiscountEnd   int64             `json:"de,omitempty"`
	HL            int               `json:"hl,omitempty"`
	PP            int               `json:"pp,omitempty"`
	CN            int64             `json:"cp"`
	Diff          int64             `json:"df,omitempty"`
	DiffRate      float64           `json:"dr,omitempty"`
	Prices        map[string][5]any `json:"p"`
	SubID         int64             `json:"sid,omitempty"`
	FamilySharing int               `json:"fs,omitempty"`
	TradingCards  int               `json:"tc,omitempty"`
	HB            string            `json:"hb,omitempty"`
	EpicDate      string            `json:"ep,omitempty"`
	XGP           string            `json:"xgp,omitempty"`
	ReleaseDate   string            `json:"rd,omitempty"`
	SmartScore    float64           `json:"sc,omitempty"`
	SeriesID      string            `json:"s,omitempty"`
	BundleCount   int               `json:"bc,omitempty"`
	HeaderImage   string            `json:"img,omitempty"`
	Tags          []int             `json:"tg,omitempty"`
	bundleOnly    bool
}

type tagMeta struct {
	ID    int    `json:"id"`
	Zh    string `json:"zh,omitempty"`
	En    string `json:"en,omitempty"`
	Count int    `json:"c"`
}

type bundleRecord struct {
	ID          int64                  `json:"bid"`
	Name        string                 `json:"n"`
	MPS         int                    `json:"mps,omitempty"`
	IsPackage   bool                   `json:"sub,omitempty"`
	Discount    int                    `json:"d,omitempty"`
	CN          int64                  `json:"cp"`
	Diff        int64                  `json:"df,omitempty"`
	DiffRate    float64                `json:"dr,omitempty"`
	AppIDs      []int64                `json:"aids,omitempty"`
	Prices      map[string]bundlePrice `json:"p"`
	HeaderImage string                 `json:"img,omitempty"`
}

type bundlePrice struct {
	CnyFen       int64   `json:"f"`
	Native       string  `json:"n,omitempty"`
	Currency     string  `json:"u,omitempty"`
	BaseDiscount int     `json:"d,omitempty"`
	AppIDs       []int64 `json:"a,omitempty"`
}

type bundleGameRecord struct {
	ID            int64             `json:"id"`
	Name          string            `json:"n"`
	HeaderImage   string            `json:"img,omitempty"`
	FamilySharing int               `json:"fs,omitempty"`
	Prices        map[string][5]any `json:"p,omitempty"`
}

type reportPayload struct {
	Top100      []int64            `json:"top100,omitempty"`
	Title       string             `json:"title"`
	AuthorLabel string             `json:"authorLabel,omitempty"`
	AuthorURL   string             `json:"authorUrl,omitempty"`
	GeneratedAt string             `json:"generatedAt"`
	Regions     []regionMeta       `json:"regions"`
	Tags        []tagMeta          `json:"tags,omitempty"`
	Rates       map[string]float64 `json:"rates"`
	Games       []gameRecord       `json:"games"`
	Bundles     []bundleRecord     `json:"bundles"`
	BundleGames []bundleGameRecord `json:"bundleGames,omitempty"`
}

// Create 从公开价格与目录表生成单文件离线 HTML 分享报告（不含任何个人凭据、账号或代理信息）。
func Create(ctx context.Context, db *sql.DB, dataDir string, opts Options) (*Result, error) {
	return CreateIn(ctx, db, ExportDir(dataDir), opts)
}

// CreateIn 将单文件离线 HTML 分享报告写入指定导出目录（目录不存在时自动创建）。
func CreateIn(ctx context.Context, db *sql.DB, dir string, opts Options) (*Result, error) {
	explicitFileName, err := sanitizeBaseFileName(opts.FileName)
	if err != nil {
		return nil, err
	}
	title := strings.TrimSpace(opts.Title)
	if title == "" {
		title = defaultTitle
	}
	if len([]rune(title)) > 80 {
		return nil, ValidationError{Msg: "报告标题不能超过 80 个字符"}
	}
	authorLabel := strings.TrimSpace(opts.AuthorLabel)
	if len([]rune(authorLabel)) > 40 {
		return nil, ValidationError{Msg: "自定义按钮文案不能超过 40 个字符"}
	}
	authorURL := strings.TrimSpace(opts.AuthorURL)
	if authorURL != "" && !strings.HasPrefix(authorURL, "https://") && !strings.HasPrefix(authorURL, "http://") {
		return nil, ValidationError{Msg: "跳转链接需以 http:// 或 https:// 开头"}
	}

	regions, enabledSet, err := loadEnabledRegions(ctx, db)
	if err != nil {
		return nil, fmt.Errorf("读取启用地区失败: %w", err)
	}
	rates, err := loadRates(ctx, db)
	if err != nil {
		return nil, fmt.Errorf("读取汇率失败: %w", err)
	}
	bundlesList := []bundleRecord{}
	memberIDs := make(map[int64]bool)
	if opts.IncludeBundles {
		bundlesList, err = loadBundles(ctx, db, enabledSet)
		if err != nil {
			return nil, fmt.Errorf("读取捆绑包数据失败: %w", err)
		}
		for _, b := range bundlesList {
			for _, id := range b.AppIDs {
				memberIDs[id] = true
			}
		}
	}
	gamesList, bundleGames, err := loadGames(ctx, db, enabledSet, rates, opts, memberIDs)
	if err != nil {
		return nil, fmt.Errorf("读取游戏数据失败: %w", err)
	}
	tagsList, err := attachGameTags(ctx, db, gamesList)
	if err != nil {
		tagsList = nil
	}

	now := timeutil.Now()
	genTime := now.Format("2006-01-02 15:04:05")
	payload := reportPayload{
		Top100:      opts.Top100,
		Title:       title,
		AuthorLabel: authorLabel,
		AuthorURL:   authorURL,
		GeneratedAt: genTime,
		Regions:     regions,
		Tags:        tagsList,
		Rates:       rates,
		Games:       gamesList,
		Bundles:     bundlesList,
		BundleGames: bundleGames,
	}

	rawJSON, err := marshalSafeScriptJSON(payload)
	if err != nil {
		return nil, fmt.Errorf("序列化报告数据失败: %w", err)
	}

	css := injectIconsCSS(storeSharedCSS + "\n" + reportShellCSS)
	authorStyle := "display:none;"
	if authorLabel != "" {
		authorStyle = ""
	}

	var buf bytes.Buffer
	buf.Grow(len(templateHTML) + len(css) + len(bundleCompletionJS) + len(reportJS) + len(rawJSON) + len(opts.Userscript) + 1024)
	render := strings.NewReplacer(
		"__REPORT_TITLE__", html.EscapeString(title),
		"__BRAND_NAME__", "Holdexar",
		"__LOGO_LIGHT_B64__", base64.StdEncoding.EncodeToString(iconLogoLight),
		"__LOGO_DARK_B64__", base64.StdEncoding.EncodeToString(iconLogoDark),
		"__GEN_TIME__", genTime,
		"__AUTHOR_LABEL__", html.EscapeString(authorLabel),
		"__AUTHOR_BTN_STYLE__", authorStyle,
		"__REPORT_CSS__", css,
		"__REPORT_DATA__", string(rawJSON),
		"__HELPER_USERSCRIPT__", escapeInlineScriptText(opts.Userscript),
		"__REPORT_JS__", bundleCompletionJS+"\n"+reportJS,
	)
	if _, err := render.WriteString(&buf, templateHTML); err != nil {
		return nil, err
	}

	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("创建报告导出目录失败: %w", err)
	}
	stamp := now.Format("20060102-150405")
	baseName := explicitFileName
	if baseName == "" && strings.TrimSpace(opts.Title) != "" {
		if fromTitle, titleErr := sanitizeBaseFileName(opts.Title); titleErr == nil && fromTitle != "" {
			baseName = fromTitle
		}
	}
	if baseName == "" {
		baseName = fmt.Sprintf("holdexar-report-%s", stamp)
	}
	name := baseName + reportSuffix
	path := filepath.Join(dir, name)
	for seq := 1; ; seq++ {
		if _, err := os.Stat(path); os.IsNotExist(err) {
			break
		}
		name = fmt.Sprintf("%s-%d%s", baseName, seq, reportSuffix)
		path = filepath.Join(dir, name)
	}

	tmpPath := path + ".tmp"
	if err := os.WriteFile(tmpPath, buf.Bytes(), 0o600); err != nil {
		return nil, fmt.Errorf("写入报告临时文件失败: %w", err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		_ = os.Remove(tmpPath)
		return nil, fmt.Errorf("落盘报告文件失败: %w", err)
	}

	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("读取报告文件信息失败: %w", err)
	}

	return &Result{
		Path:        path,
		Name:        name,
		Title:       title,
		SizeBytes:   info.Size(),
		GameCount:   len(gamesList),
		BundleCount: len(bundlesList),
		RegionCount: len(regions),
		CreatedAt:   genTime,
	}, nil
}

var closeScriptTagRe = regexp.MustCompile(`(?i)</script`)

func escapeInlineScriptText(s string) string {
	return closeScriptTagRe.ReplaceAllString(s, `<\/script`)
}

// LoadUserscript 从前端产物目录读取内置的油猴助手脚本，供离线报告内嵌安装。
func LoadUserscript(distDir string) string {
	if strings.TrimSpace(distDir) == "" {
		return ""
	}
	path := filepath.Join(distDir, "userscript", "steamhl-helper.user.js")
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 512<<10 {
		return ""
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return string(raw)
}

func marshalSafeScriptJSON(v any) ([]byte, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	// 防止 JSON 内出现 </script> 或 HTML 注释闭合标签破坏内联脚本块
	b = bytes.ReplaceAll(b, []byte("<"), []byte(`\u003c`))
	b = bytes.ReplaceAll(b, []byte(">"), []byte(`\u003e`))
	b = bytes.ReplaceAll(b, []byte("&"), []byte(`\u0026`))
	return b, nil
}

func loadEnabledRegions(ctx context.Context, db *sql.DB) ([]regionMeta, map[string]bool, error) {
	rows, err := db.QueryContext(ctx,
		`SELECT LOWER(code), name, currency FROM crawl_regions WHERE enabled = 1 ORDER BY CASE WHEN LOWER(code)='cn' THEN 0 ELSE 1 END, sort ASC, code ASC`)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()

	var regions []regionMeta
	enabled := make(map[string]bool)
	hasCN := false
	for rows.Next() {
		var r regionMeta
		if err := rows.Scan(&r.Code, &r.Name, &r.Currency); err != nil {
			return nil, nil, err
		}
		if r.Code == "cn" {
			hasCN = true
		}
		enabled[r.Code] = true
		regions = append(regions, r)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	if !hasCN {
		regions = append([]regionMeta{{Code: "cn", Name: "中国", Currency: "CNY"}}, regions...)
		enabled["cn"] = true
	}
	return regions, enabled, nil
}

func loadRates(ctx context.Context, db *sql.DB) (map[string]float64, error) {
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

func loadGames(ctx context.Context, db *sql.DB, enabled map[string]bool, rates map[string]float64, opts Options, memberIDs map[int64]bool) ([]gameRecord, []bundleGameRecord, error) {
	where := "g.appid NOT IN (SELECT appid FROM catalog_removals) AND COALESCE(g.is_imported,0)=0"
	dlc := fmt.Sprintf("(g.type IS 'DLC' AND g.appid != %d)", dlcExemptID)
	var args []any
	if opts.ExcludeDlc {
		raw, err := json.Marshal(slices.Sorted(maps.Keys(memberIDs)))
		if err != nil {
			return nil, nil, err
		}
		where += " AND (NOT " + dlc + " OR g.appid IN (SELECT value FROM json_each(?)))"
		args = append(args, string(raw))
	}

	query := `
		SELECT g.appid, COALESCE(NULLIF(g.name_cn, ''), g.name), COALESCE(g.name_en, ''),
		       g.positive_rate, g.review_count, g.hl_flag, g.pp_flag, CAST(g.pp_changed_at AS TEXT),
		       g.family_sharing, g.trading_cards, COALESCE(g.hb_data, ''), COALESCE(g.epic_date, ''),
		       COALESCE(g.xgp_tier, ''), COALESCE(g.release_date, ''), COALESCE(g.smart_score, 0),
		       COALESCE(g.series_id, ''), COALESCE(g.bundle_count, 0), COALESCE(g.header_image, ''), ` + dlc + `
		FROM games g LEFT` + games.CurrentCNJoin + `
		WHERE ` + where + `
		ORDER BY ` + games.SmartOrderBy

	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()

	gameMap := make(map[int64]*gameRecord)
	order := make([]int64, 0, 512)
	ppCutoff := timeutil.Now().AddDate(0, 0, -14).Format("2006-01-02 15:04:05")

	for rows.Next() {
		var (
			appid, reviews                                         int64
			name, nameEn, hb, epicDate, xgp, releaseDate, seriesID string
			headerImg                                              string
			posRate                                                sql.NullInt64
			hlFlag, ppFlag, bundleCount                            int
			ppChangedAt                                            sql.NullString
			fs, tc, isDLC                                          bool
			smartScore                                             float64
		)
		if err := rows.Scan(
			&appid, &name, &nameEn, &posRate, &reviews, &hlFlag, &ppFlag, &ppChangedAt,
			&fs, &tc, &hb, &epicDate, &xgp, &releaseDate, &smartScore, &seriesID, &bundleCount, &headerImg, &isDLC,
		); err != nil {
			return nil, nil, err
		}
		rec := &gameRecord{
			ID:          appid,
			Name:        name,
			Reviews:     reviews,
			HL:          hlFlag,
			CN:          -1,
			Prices:      make(map[string][5]any),
			HB:          hb,
			EpicDate:    epicDate,
			XGP:         xgp,
			ReleaseDate: releaseDate,
			SmartScore:  math.Round(smartScore*10000) / 10000,
			SeriesID:    seriesID,
			BundleCount: bundleCount,
			bundleOnly:  opts.ExcludeDlc && isDLC,
		}
		if nameEn != "" && nameEn != name {
			rec.NameEn = nameEn
		}
		if posRate.Valid && posRate.Int64 > 0 {
			r := math.Round(float64(posRate.Int64)/10.0) / 10.0
			rec.Rate = &r
		}
		if fs {
			rec.FamilySharing = 1
		}
		if tc {
			rec.TradingCards = 1
		}
		if ppFlag == 1 && ppChangedAt.Valid && ppChangedAt.String >= ppCutoff {
			rec.PP = 1
		}
		if headerImg != "" && !strings.Contains(headerImg, fmt.Sprintf("/apps/%d/header.jpg", appid)) {
			rec.HeaderImage = headerImg
		}
		gameMap[appid] = rec
		order = append(order, appid)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}

	priceRows, err := db.QueryContext(ctx, `
		SELECT appid, LOWER(region_code), COALESCE(UPPER(currency), ''),
		       price, discount_percent, sub_id, price_status, cny_fen,
		       COALESCE(discount_end_ts, 0), COALESCE(attempt_outcome, '')
		FROM game_current_prices
		WHERE price_status = 'ok'`)
	if err != nil {
		return nil, nil, err
	}
	defer priceRows.Close()

	for priceRows.Next() {
		var (
			appid, discountEnd          int64
			regionCode, currency, pStat string
			outcome                     string
			price, subID, cnyFen        sql.NullInt64
			discount                    int
		)
		if err := priceRows.Scan(&appid, &regionCode, &currency, &price, &discount, &subID, &pStat, &cnyFen, &discountEnd, &outcome); err != nil {
			return nil, nil, err
		}
		if !enabled[regionCode] {
			continue
		}
		rec, ok := gameMap[appid]
		if !ok || !price.Valid {
			continue
		}
		nativeCents := price.Int64
		fen := int64(0)
		if cnyFen.Valid {
			fen = cnyFen.Int64
		} else if nativeCents > 0 {
			if rate, ok := rates[currency]; ok && rate > 0 {
				fen = int64(math.Round(float64(nativeCents) * rate))
			}
		}

		statusFlag := 0
		if nativeCents == 0 {
			statusFlag = 1
			fen = 0
		} else if fen <= 0 {
			continue
		} else if outcome == "failed" {
			statusFlag = 2
		}

		rec.Prices[regionCode] = [5]any{fen, formatNativePrice(nativeCents, currency), statusFlag, subID.Int64, nativeCents}
		if regionCode == "cn" {
			rec.CN = fen
			rec.Discount = discount
			if discountEnd > 0 {
				rec.DiscountEnd = discountEnd
			}
			if subID.Valid && subID.Int64 > 0 {
				rec.SubID = subID.Int64
			}
		}
	}
	if err := priceRows.Err(); err != nil {
		return nil, nil, err
	}

	out := make([]gameRecord, 0, len(order))
	var bundleGames []bundleGameRecord
	for _, appid := range order {
		rec := gameMap[appid]
		if rec.bundleOnly || len(rec.Prices) == 0 || (opts.OnlyDiscounted && rec.Discount <= 0) {
			if memberIDs[appid] {
				bundleGames = append(bundleGames, bundleGameRecord{
					ID: appid, Name: rec.Name, HeaderImage: rec.HeaderImage, FamilySharing: rec.FamilySharing, Prices: rec.Prices,
				})
			}
			continue
		}
		if rec.Discount > 0 {
			rec.PP = 0
		} else {
			rec.HL = 0
		}
		if rec.CN > 0 {
			minFen := rec.CN
			for _, cell := range rec.Prices {
				fen := cell[0].(int64)
				flag := cell[2].(int)
				if flag != 1 && fen > 0 && fen < minFen {
					minFen = fen
				}
			}
			if minFen < rec.CN {
				rec.Diff = rec.CN - minFen
				rec.DiffRate = math.Round((float64(rec.Diff)/float64(rec.CN))*1000.0) / 10.0
			}
		}
		out = append(out, *rec)
	}
	return out, bundleGames, nil
}

func loadBundles(ctx context.Context, db *sql.DB, enabled map[string]bool) ([]bundleRecord, error) {
	rows, err := db.QueryContext(ctx, `
		SELECT bundle_id, name, must_purchase_as_set, COALESCE(item_kind, 0), COALESCE(header_image, ''), COALESCE(app_ids, '[]')
		FROM bundles
		ORDER BY COALESCE(smart_score, 0) DESC, diff_fen DESC, bundle_id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	bMap := make(map[int64]*bundleRecord)
	order := make([]int64, 0, 128)
	for rows.Next() {
		var (
			bid                      int64
			name, headerImg, aidsRaw string
			mps, kind                int
		)
		if err := rows.Scan(&bid, &name, &mps, &kind, &headerImg, &aidsRaw); err != nil {
			return nil, err
		}
		rec := &bundleRecord{
			ID:          bid,
			Name:        name,
			MPS:         mps,
			IsPackage:   kind == 1,
			CN:          -1,
			AppIDs:      bundles.ParseAppIDs(sql.NullString{String: aidsRaw, Valid: true}),
			Prices:      make(map[string]bundlePrice),
			HeaderImage: headerImg,
		}
		bMap[bid] = rec
		order = append(order, bid)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(order) == 0 {
		return []bundleRecord{}, nil
	}

	pRows, err := db.QueryContext(ctx, `
		SELECT bundle_id, LOWER(region_code), COALESCE(UPPER(currency), ''),
		       price, discount_percent, cny_fen, bundle_base_discount, app_ids
		FROM bundle_region_prices
		WHERE price_status = 'ok' AND cny_fen IS NOT NULL AND cny_fen > 0`)
	if err != nil {
		return nil, err
	}
	defer pRows.Close()

	for pRows.Next() {
		var (
			bid, cnyFen          int64
			regionCode, currency string
			price                sql.NullInt64
			aidsRaw              sql.NullString
			discount, base       int
		)
		if err := pRows.Scan(&bid, &regionCode, &currency, &price, &discount, &cnyFen, &base, &aidsRaw); err != nil {
			return nil, err
		}
		if !enabled[regionCode] {
			continue
		}
		rec, ok := bMap[bid]
		if !ok {
			continue
		}
		native := ""
		if price.Valid {
			native = formatNativePrice(price.Int64, currency)
		}
		rec.Prices[regionCode] = bundlePrice{
			CnyFen: cnyFen, Native: native, Currency: currency, BaseDiscount: base,
			AppIDs: bundles.ParseAppIDs(aidsRaw),
		}
		if regionCode == "cn" {
			rec.CN = cnyFen
			rec.Discount = discount
		}
	}
	if err := pRows.Err(); err != nil {
		return nil, err
	}

	out := make([]bundleRecord, 0, len(order))
	for _, bid := range order {
		rec := bMap[bid]
		if len(rec.Prices) == 0 {
			continue
		}
		seen := make(map[int64]bool)
		ids := rec.AppIDs[:0]
		add := func(apps []int64) {
			for _, id := range apps {
				if id > 0 && !seen[id] {
					seen[id] = true
					ids = append(ids, id)
				}
			}
		}
		add(rec.AppIDs)
		for _, code := range slices.Sorted(maps.Keys(rec.Prices)) {
			add(rec.Prices[code].AppIDs)
		}
		rec.AppIDs = ids
		if rec.CN > 0 {
			minFen := rec.CN
			for _, cell := range rec.Prices {
				fen := cell.CnyFen
				if fen > 0 && fen < minFen {
					minFen = fen
				}
			}
			if minFen < rec.CN {
				rec.Diff = rec.CN - minFen
				rec.DiffRate = math.Round((float64(rec.Diff)/float64(rec.CN))*1000.0) / 10.0
			}
		}
		out = append(out, *rec)
	}
	return out, nil
}

var zeroDecimalCurrencies = []string{"JPY", "KRW", "VND", "IDR", "CLP", "COP", "KZT", "TWD"}

var currencySymbols = map[string][2]string{
	"CNY": {"¥", ""}, "USD": {"$", ""}, "EUR": {"€", ""}, "GBP": {"£", ""},
	"JPY": {"¥", ""}, "KRW": {"₩", ""}, "RUB": {"", " ₽"}, "UAH": {"", " ₴"},
	"KZT": {"", " ₸"}, "TRY": {"", " ₺"}, "HKD": {"HK$", ""}, "TWD": {"NT$", ""},
	"SGD": {"S$", ""}, "MYR": {"RM", ""}, "THB": {"฿", ""}, "PHP": {"₱", ""},
	"IDR": {"Rp ", ""}, "VND": {"", "₫"}, "INR": {"₹", ""}, "BRL": {"R$", ""},
	"PLN": {"", " zł"}, "CAD": {"CDN$", ""}, "AUD": {"A$", ""}, "NZD": {"NZ$", ""},
	"CHF": {"CHF ", ""}, "NOK": {"", " kr"}, "MXN": {"Mex$", ""}, "CLP": {"CLP$", ""},
	"COP": {"COL$", ""}, "PEN": {"S/.", ""}, "UYU": {"$U", ""}, "ZAR": {"R ", ""},
	"SAR": {"", " SR"}, "AED": {"", " AED"}, "QAR": {"", " QR"}, "KWD": {"", " KD"},
	"ILS": {"₪", ""}, "CRC": {"₡", ""},
}

func formatNativePrice(cents int64, currency string) string {
	if cents <= 0 {
		return "免费"
	}
	val := float64(cents) / 100.0
	var num string
	if slices.Contains(zeroDecimalCurrencies, currency) {
		num = fmt.Sprintf("%.0f", val)
	} else {
		num = fmt.Sprintf("%.2f", val)
	}
	if sym, ok := currencySymbols[currency]; ok {
		return sym[0] + num + sym[1]
	}
	if currency != "" {
		return num + " " + currency
	}
	return num
}

func dataURI(mime string, raw []byte) string {
	return "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(raw)
}

func injectIconsCSS(css string) string {
	r := strings.NewReplacer(
		"__STEAM_ICON_B64__", dataURI("image/png", iconSteam),
		"__AUTHOR_ICON_B64__", dataURI("image/png", iconLogoLight),
		"__STEAMPY_ICON_B64__", dataURI("image/png", iconSteamPY),
		"__STEAMCICI_ICON_B64__", dataURI("image/jpeg", iconSteamCICI),
		"__EPIC_ICON_B64__", dataURI("image/x-icon", iconEpic),
		"__HB_ICON_B64__", dataURI("image/x-icon", iconHB),
		"__XGP_ICON_B64__", dataURI("image/x-icon", iconXGP),
		"__FAMILY_ICON_B64__", dataURI("image/png", iconFamily),
		"__CARD_ICON_B64__", dataURI("image/png", iconCard),
	)
	return r.Replace(css)
}

// attachGameTags 读取 Top 60 游戏分类并挂载到各游戏条目（表不存在时静默跳过）。
func attachGameTags(ctx context.Context, db *sql.DB, games []gameRecord) ([]tagMeta, error) {
	if len(games) == 0 {
		return nil, nil
	}
	rows, err := db.QueryContext(ctx, `
		SELECT gt.tagid, COALESCE(t.name_zh, ''), COALESCE(t.name_en, ''), COUNT(*) AS cnt
		FROM game_tags gt
		JOIN tags t ON t.tagid = gt.tagid
		WHERE COALESCE(t.name_zh, '') <> '' OR COALESCE(t.name_en, '') <> ''
		GROUP BY gt.tagid
		ORDER BY cnt DESC, gt.tagid ASC
		LIMIT 60`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	topTags := make([]tagMeta, 0, 60)
	topSet := make(map[int]bool, 60)
	for rows.Next() {
		var tm tagMeta
		if err := rows.Scan(&tm.ID, &tm.Zh, &tm.En, &tm.Count); err != nil {
			return nil, err
		}
		topTags = append(topTags, tm)
		topSet[tm.ID] = true
	}
	if err := rows.Err(); err != nil || len(topTags) == 0 {
		return nil, err
	}

	idxByApp := make(map[int64]int, len(games))
	for i := range games {
		idxByApp[games[i].ID] = i
	}
	mRows, err := db.QueryContext(ctx, `SELECT appid, tagid FROM game_tags ORDER BY weight DESC, tagid ASC`)
	if err != nil {
		return topTags, nil
	}
	defer mRows.Close()
	for mRows.Next() {
		var appid int64
		var tagid int
		if err := mRows.Scan(&appid, &tagid); err != nil {
			break
		}
		if !topSet[tagid] {
			continue
		}
		if idx, ok := idxByApp[appid]; ok {
			games[idx].Tags = append(games[idx].Tags, tagid)
		}
	}
	return topTags, nil
}
