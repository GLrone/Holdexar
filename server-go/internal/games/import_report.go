package games

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"path/filepath"
	"strings"

	"holdexar/server-go/internal/derived"
	"holdexar/server-go/internal/httpx"
	"holdexar/server-go/internal/store"
	"holdexar/server-go/internal/timeutil"
)

const (
	maxImportUploadBytes = 128 << 20
	htmlReportDataMarker = `id="holdexar-report-data" type="application/json">`
)

type importRegion struct {
	code     string
	name     string
	currency string
}

type importedTagMeta struct {
	id int
	zh string
	en string
}

type importedPrice struct {
	regionCode      string
	currency        string
	price           *int64
	originalPrice   *int64
	discountPercent int64
	subID           *int64
	status          string
	cnyFen          *int64
	discountEndTs   *int64
	steamAnswer     string
}

type importedGame struct {
	appid           int64
	name            string
	nameEn          *string
	nameCn          *string
	headerImage     *string
	releaseDate     *string
	positiveRate    *int64
	positiveReviews int64
	reviewCount     int64
	discount        int64
	discountEnd     int64
	hlFlag          int64
	ppFlag          int64
	familySharing   bool
	tradingCards    bool
	xgpTier         *string
	epicDate        *string
	hbData          *string
	seriesID        *string
	bundleCount     *int64
	smartScore      *float64
	tags            []int
	prices          []importedPrice
}

type importExtras struct {
	rates map[string]float64
	tags  []importedTagMeta
}

type importResult struct {
	Source          string `json:"source"`
	Format          string `json:"format"`
	TotalParsed     int    `json:"totalParsed"`
	Inserted        int    `json:"inserted"`
	Updated         int    `json:"updated"`
	SkippedExisting int    `json:"skippedExisting"`
	PriceRows       int    `json:"priceRows"`
	RegionsMatched  int    `json:"regionsMatched"`
	Warning         string `json:"warning"`
}

type importSourceSummary struct {
	Name       string `json:"name"`
	Count      int    `json:"count"`
	ImportedAt string `json:"importedAt"`
}

type htmlImportPayload struct {
	Regions []struct {
		Code     string `json:"c"`
		Name     string `json:"n"`
		Currency string `json:"u"`
	} `json:"regions"`
	Rates map[string]float64 `json:"rates"`
	Tags  []struct {
		ID int    `json:"id"`
		Zh string `json:"zh"`
		En string `json:"en"`
	} `json:"tags"`
	Games []struct {
		ID            int64            `json:"id"`
		Name          string           `json:"n"`
		NameEn        string           `json:"ne"`
		Rate          *float64         `json:"r"`
		Reviews       int64            `json:"rc"`
		Discount      int64            `json:"d"`
		DiscountEnd   int64            `json:"de"`
		HL            int64            `json:"hl"`
		PP            int64            `json:"pp"`
		Prices        map[string][]any `json:"p"`
		SubID         int64            `json:"sid"`
		FamilySharing int              `json:"fs"`
		TradingCards  int              `json:"tc"`
		HB            string           `json:"hb"`
		EpicDate      string           `json:"ep"`
		XGP           string           `json:"xgp"`
		ReleaseDate   string           `json:"rd"`
		SmartScore    *float64         `json:"sc"`
		SeriesID      string           `json:"s"`
		BundleCount   int64            `json:"bc"`
		HeaderImage   string           `json:"img"`
		Tags          []int            `json:"tg"`
	} `json:"games"`
}

func jsonAnyInt64(v any) (int64, bool) {
	switch x := v.(type) {
	case json.Number:
		if n, err := x.Int64(); err == nil {
			return n, true
		}
		if f, err := x.Float64(); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) {
			return int64(math.Round(f)), true
		}
	case float64:
		if !math.IsNaN(x) && !math.IsInf(x, 0) {
			return int64(math.Round(x)), true
		}
	case int64:
		return x, true
	case int:
		return int64(x), true
	}
	return 0, false
}

func nonEmptyPtr(s string) *string {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	return &s
}

func parseHTMLReportImport(data []byte, knownRegions []importRegion) ([]importedGame, importExtras, int, error) {
	raw := string(data)
	_, tail, ok := strings.Cut(raw, htmlReportDataMarker)
	if !ok {
		return nil, importExtras{}, 0, errors.New("未找到 Holdexar 报告数据块，请上传本程序导出的 HTML 报告")
	}
	jsonText, _, ok := strings.Cut(tail, "</script>")
	if !ok {
		return nil, importExtras{}, 0, errors.New("HTML 报告数据块不完整")
	}
	dec := json.NewDecoder(strings.NewReader(strings.TrimSpace(jsonText)))
	dec.UseNumber()
	var payload htmlImportPayload
	if err := dec.Decode(&payload); err != nil {
		return nil, importExtras{}, 0, fmt.Errorf("解析 HTML 报告数据失败: %w", err)
	}
	if len(payload.Games) == 0 {
		return nil, importExtras{}, 0, errors.New("HTML 报告中不包含游戏数据")
	}

	extras := importExtras{
		rates: make(map[string]float64, len(payload.Rates)),
		tags:  make([]importedTagMeta, 0, len(payload.Tags)),
	}
	for code, rate := range payload.Rates {
		c := strings.ToUpper(strings.TrimSpace(code))
		if c != "" && rate > 0 && !math.IsNaN(rate) && !math.IsInf(rate, 0) {
			extras.rates[c] = rate
		}
	}
	for _, tm := range payload.Tags {
		if tm.ID > 0 && (strings.TrimSpace(tm.Zh) != "" || strings.TrimSpace(tm.En) != "") {
			extras.tags = append(extras.tags, importedTagMeta{
				id: tm.ID,
				zh: strings.TrimSpace(tm.Zh),
				en: strings.TrimSpace(tm.En),
			})
		}
	}

	regionCurr := make(map[string]string, len(knownRegions)+len(payload.Regions))
	for _, r := range knownRegions {
		regionCurr[strings.ToUpper(r.code)] = r.currency
	}
	matchedSet := map[string]bool{}
	for _, r := range payload.Regions {
		code := strings.ToUpper(strings.TrimSpace(r.Code))
		if code != "" {
			if strings.TrimSpace(r.Currency) != "" {
				regionCurr[code] = strings.ToUpper(strings.TrimSpace(r.Currency))
			}
			matchedSet[code] = true
		}
	}

	seen := map[int64]bool{}
	out := make([]importedGame, 0, len(payload.Games))
	for _, item := range payload.Games {
		name := strings.TrimSpace(item.Name)
		if item.ID <= 0 || name == "" || seen[item.ID] {
			continue
		}
		seen[item.ID] = true
		g := importedGame{
			appid:         item.ID,
			name:          name,
			nameEn:        nonEmptyPtr(item.NameEn),
			nameCn:        nonEmptyPtr(name),
			headerImage:   nonEmptyPtr(item.HeaderImage),
			releaseDate:   nonEmptyPtr(item.ReleaseDate),
			reviewCount:   max(int64(0), item.Reviews),
			discount:      item.Discount,
			discountEnd:   item.DiscountEnd,
			hlFlag:        item.HL,
			ppFlag:        item.PP,
			familySharing: item.FamilySharing != 0,
			tradingCards:  item.TradingCards != 0,
			xgpTier:       nonEmptyPtr(item.XGP),
			epicDate:      nonEmptyPtr(item.EpicDate),
			hbData:        nonEmptyPtr(item.HB),
			seriesID:      nonEmptyPtr(item.SeriesID),
			smartScore:    item.SmartScore,
			tags:          item.Tags,
		}
		if item.BundleCount > 0 {
			bc := item.BundleCount
			g.bundleCount = &bc
		}
		if item.Rate != nil && *item.Rate > 0 && !math.IsNaN(*item.Rate) {
			bp := int64(math.Round(*item.Rate * 100))
			if bp > 10000 {
				bp = 10000
			}
			g.positiveRate = &bp
			if g.reviewCount > 0 {
				g.positiveReviews = int64(math.Round(float64(g.reviewCount) * float64(bp) / 10000.0))
			}
		}
		for rc, cell := range item.Prices {
			code := strings.ToUpper(strings.TrimSpace(rc))
			if code == "" || len(cell) < 3 {
				continue
			}
			fen, ok := jsonAnyInt64(cell[0])
			if !ok || fen < 0 {
				continue
			}
			statusFlag, _ := jsonAnyInt64(cell[2])
			matchedSet[code] = true
			p := importedPrice{
				regionCode: code,
				currency:   regionCurr[code],
				status:     "ok",
				cnyFen:     &fen,
			}
			if statusFlag == 1 {
				zero := int64(0)
				p.cnyFen = &zero
				p.price = &zero
				p.steamAnswer = "free"
			}
			if len(cell) >= 4 {
				if sub, ok := jsonAnyInt64(cell[3]); ok && sub > 0 {
					s := sub
					p.subID = &s
				}
			}
			if len(cell) >= 5 {
				if native, ok := jsonAnyInt64(cell[4]); ok && native >= 0 {
					n := native
					p.price = &n
				}
			}
			if p.price == nil && fen > 0 {
				if rate, ok := extras.rates[p.currency]; ok && rate > 0 {
					est := int64(math.Round(float64(fen) / rate))
					p.price = &est
				} else {
					v := fen
					p.price = &v
				}
			}
			if item.Discount > 0 && item.Discount < 100 && p.price != nil && *p.price > 0 {
				p.discountPercent = item.Discount
				orig := int64(math.Round(float64(*p.price) / (1.0 - float64(item.Discount)/100.0)))
				p.originalPrice = &orig
				if item.DiscountEnd > 0 {
					de := item.DiscountEnd
					p.discountEndTs = &de
				}
			}
			if code == "CN" && p.subID == nil && item.SubID > 0 {
				s := item.SubID
				p.subID = &s
			}
			g.prices = append(g.prices, p)
		}
		out = append(out, g)
	}
	if len(out) == 0 {
		return nil, extras, len(matchedSet), errors.New("HTML 报告未解析出有效游戏记录")
	}
	return out, extras, len(matchedSet), nil
}

func (h *handler) loadImportRegions(ctx context.Context) ([]importRegion, error) {
	rows, err := h.db.QueryContext(ctx, `SELECT LOWER(code), name, UPPER(currency) FROM crawl_regions ORDER BY sort, code`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []importRegion
	for rows.Next() {
		var r importRegion
		if err := rows.Scan(&r.code, &r.name, &r.currency); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func computeImportPriceSummary(prices []importedPrice) (minCnyFen *int64, diffFen int64) {
	var cnFen int64
	hasCN := false
	var minFen *int64
	for _, p := range prices {
		if p.status != "ok" || p.cnyFen == nil || *p.cnyFen <= 0 {
			continue
		}
		if minFen == nil || *p.cnyFen < *minFen {
			v := *p.cnyFen
			minFen = &v
		}
	}
	for _, p := range prices {
		if p.regionCode == "CN" && p.status == "ok" && p.cnyFen != nil && *p.cnyFen > 0 {
			cnFen = *p.cnyFen
			hasCN = true
			break
		}
	}
	minCnyFen = minFen
	if hasCN && minCnyFen != nil && cnFen > *minCnyFen {
		diffFen = cnFen - *minCnyFen
	}
	return minCnyFen, diffFen
}

func cleanSourceName(name string) string {
	base := filepath.Base(strings.ReplaceAll(strings.TrimSpace(name), "\\", "/"))
	if base == "" || base == "." || base == "/" {
		return "import"
	}
	runes := []rune(base)
	if len(runes) > 180 {
		base = string(runes[:180])
	}
	return base
}

func (h *handler) applyImportedGames(ctx context.Context, source, format string, parsed []importedGame, regionsMatched int, extras importExtras) (importResult, error) {
	res := importResult{
		Source:         source,
		Format:         format,
		TotalParsed:    len(parsed),
		RegionsMatched: regionsMatched,
		Warning:        "导入数据仅用于游戏商店浏览展示，不会加入监控、不会自动刷新或触发提醒，也不会覆盖现有实时数据。",
	}
	if h.writes == nil || h.writes.Gate == nil {
		return res, errors.New("写入服务未就绪")
	}
	scoreNow := timeutil.Now()
	now := timeutil.FormatMicro(scoreNow)

	err := h.writes.Gate.WithWrite(ctx, store.PriorityInteractive, func(tx *sql.Conn) error {
		if len(extras.rates) > 0 {
			rateStmt, err := tx.PrepareContext(ctx, `INSERT OR IGNORE INTO fx_rates (currency_code, rate_to_cny, fetched_at) VALUES (?, ?, ?)`)
			if err != nil {
				return err
			}
			for code, rate := range extras.rates {
				if _, err := rateStmt.ExecContext(ctx, code, rate, now); err != nil {
					rateStmt.Close()
					return err
				}
			}
			rateStmt.Close()
		}
		if len(extras.tags) > 0 {
			tagMetaStmt, err := tx.PrepareContext(ctx, `INSERT OR IGNORE INTO tags (tagid, name_zh, name_en, updated_at) VALUES (?, ?, ?, ?)`)
			if err != nil {
				return err
			}
			for _, tm := range extras.tags {
				if _, err := tagMetaStmt.ExecContext(ctx, tm.id, tm.zh, tm.en, now); err != nil {
					tagMetaStmt.Close()
					return err
				}
			}
			tagMetaStmt.Close()
		}

		type existingGameState struct {
			isImported  bool
			hasLiveData bool
		}
		existing := make(map[int64]existingGameState, len(parsed))
		ids := make([]int64, len(parsed))
		for i, g := range parsed {
			ids[i] = g.appid
		}
		for start := 0; start < len(ids); start += 500 {
			end := min(len(ids), start+500)
			raw, _ := json.Marshal(ids[start:end])
			rows, err := tx.QueryContext(ctx,
				`SELECT g.appid, COALESCE(g.is_imported, 0),
				        EXISTS (SELECT 1 FROM game_current_prices p WHERE p.appid = g.appid AND COALESCE(p.attempt_outcome, '') != 'imported')
				 FROM games g WHERE g.appid IN (SELECT CAST(value AS INTEGER) FROM json_each(?))`,
				string(raw))
			if err != nil {
				return err
			}
			for rows.Next() {
				var id int64
				var isImp, hasLive int
				if err := rows.Scan(&id, &isImp, &hasLive); err != nil {
					rows.Close()
					return err
				}
				existing[id] = existingGameState{isImported: isImp != 0, hasLiveData: hasLive != 0}
			}
			if err := rows.Err(); err != nil {
				rows.Close()
				return err
			}
			rows.Close()
		}

		insertGameStmt, err := tx.PrepareContext(ctx, `
			INSERT INTO games (
				appid, name, name_en, name_cn, type, header_image, store_url,
				family_sharing, trading_cards, xgp_tier, is_epic, epic_date, is_hb, hb_data,
				bundle_count, series_id, hl_flag, pp_flag, min_cny_fen, diff_fen, smart_score,
				is_adult, is_visual_novel, release_date, removed_strikes,
				positive_rate, positive_reviews, review_count, view_count,
				created_at, updated_at, is_imported, imported_source, imported_at
			) VALUES (
				?, ?, ?, ?, 'GAME', ?, ?,
				?, ?, ?, ?, ?, ?, ?,
				?, ?, ?, ?, ?, ?, ?,
				0, 0, ?, 0,
				?, ?, ?, 0,
				?, ?, 1, ?, ?
			)`)
		if err != nil {
			return err
		}
		defer insertGameStmt.Close()

		updateGameStmt, err := tx.PrepareContext(ctx, `
			UPDATE games SET
				name = ?, name_en = ?, name_cn = ?, header_image = ?,
				family_sharing = ?, trading_cards = ?, xgp_tier = ?, is_epic = ?, epic_date = ?, is_hb = ?, hb_data = ?,
				bundle_count = ?, series_id = ?, hl_flag = ?, pp_flag = ?, min_cny_fen = ?, diff_fen = ?, smart_score = ?,
				release_date = ?, positive_rate = ?, positive_reviews = ?, review_count = ?,
				updated_at = ?, imported_source = ?, imported_at = ?
			WHERE appid = ? AND COALESCE(is_imported, 0) = 1`)
		if err != nil {
			return err
		}
		defer updateGameStmt.Close()

		fillSkeletonStmt, err := tx.PrepareContext(ctx, `
			UPDATE games SET
				name = COALESCE(NULLIF(name, ''), ?),
				name_en = COALESCE(NULLIF(name_en, ''), ?),
				name_cn = COALESCE(NULLIF(name_cn, ''), ?),
				header_image = COALESCE(NULLIF(header_image, ''), ?),
				family_sharing = ?, trading_cards = ?,
				xgp_tier = COALESCE(NULLIF(xgp_tier, ''), ?),
				is_epic = MAX(COALESCE(is_epic, 0), ?),
				epic_date = COALESCE(NULLIF(epic_date, ''), ?),
				is_hb = MAX(COALESCE(is_hb, 0), ?),
				hb_data = COALESCE(NULLIF(hb_data, ''), ?),
				bundle_count = COALESCE(NULLIF(bundle_count, 0), ?),
				series_id = COALESCE(NULLIF(series_id, ''), ?),
				hl_flag = ?, pp_flag = ?, min_cny_fen = ?, diff_fen = ?, smart_score = ?,
				release_date = COALESCE(NULLIF(release_date, ''), ?),
				positive_rate = ?, positive_reviews = ?, review_count = ?,
				updated_at = ?, imported_source = ?, imported_at = ?
			WHERE appid = ? AND COALESCE(is_imported, 0) = 0`)
		if err != nil {
			return err
		}
		defer fillSkeletonStmt.Close()

		deletePricesStmt, err := tx.PrepareContext(ctx, `DELETE FROM game_current_prices WHERE appid = ?`)
		if err != nil {
			return err
		}
		defer deletePricesStmt.Close()

		deleteImportedPricesStmt, err := tx.PrepareContext(ctx, `DELETE FROM game_current_prices WHERE appid = ? AND attempt_outcome = 'imported'`)
		if err != nil {
			return err
		}
		defer deleteImportedPricesStmt.Close()

		deleteTagsStmt, err := tx.PrepareContext(ctx, `DELETE FROM game_tags WHERE appid = ?`)
		if err != nil {
			return err
		}
		defer deleteTagsStmt.Close()

		insertTagStmt, err := tx.PrepareContext(ctx, `INSERT OR IGNORE INTO game_tags (appid, tagid, weight) VALUES (?, ?, ?)`)
		if err != nil {
			return err
		}
		defer insertTagStmt.Close()

		insertPriceStmt, err := tx.PrepareContext(ctx, `
			INSERT INTO game_current_prices (
				appid, region_code, currency, price, original_price, discount_percent,
				sub_id, price_status, fail_count, cny_fen, discount_end_ts,
				attempt_outcome, steam_answer, last_success_at, updated_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, 0, ?, ?, 'imported', ?, NULL, ?)`)
		if err != nil {
			return err
		}
		defer insertPriceStmt.Close()

		for _, g := range parsed {
			st, exists := existing[g.appid]
			if exists && !st.isImported && st.hasLiveData {
				res.SkippedExisting++
				continue
			}
			minCnyFen, diffFen := computeImportPriceSummary(g.prices)
			nameCN := ""
			if g.nameCn != nil {
				nameCN = *g.nameCn
			}
			// Always recompute full-precision smart_score with the same formula as live Store data.
			diffPtr := diffFen
			revPtr := g.reviewCount
			hlPtr := g.hlFlag
			discPtr := g.discount
			score := derived.SmartScore(&diffPtr, g.positiveRate, &revPtr, &hlPtr, &discPtr, g.releaseDate, g.name, nameCN, scoreNow)
			isEpic := g.epicDate != nil
			isHB := g.hbData != nil
			if exists && st.isImported {
				if _, err := updateGameStmt.ExecContext(ctx,
					g.name, g.nameEn, g.nameCn, g.headerImage,
					g.familySharing, g.tradingCards, g.xgpTier, isEpic, g.epicDate, isHB, g.hbData,
					g.bundleCount, g.seriesID, g.hlFlag, g.ppFlag, minCnyFen, diffFen, score,
					g.releaseDate, g.positiveRate, g.positiveReviews, g.reviewCount,
					now, source, now, g.appid,
				); err != nil {
					return err
				}
				if _, err := deletePricesStmt.ExecContext(ctx, g.appid); err != nil {
					return err
				}
				if len(g.tags) > 0 {
					if _, err := deleteTagsStmt.ExecContext(ctx, g.appid); err != nil {
						return err
					}
				}
				res.Updated++
			} else if exists {
				// Empty catalog skeleton (no fetched prices yet): populate display-only imported data while keeping is_imported=0.
				epicInt, hbInt := 0, 0
				if isEpic {
					epicInt = 1
				}
				if isHB {
					hbInt = 1
				}
				if _, err := fillSkeletonStmt.ExecContext(ctx,
					g.name, g.nameEn, g.nameCn, g.headerImage,
					g.familySharing, g.tradingCards, g.xgpTier, epicInt, g.epicDate, hbInt, g.hbData,
					g.bundleCount, g.seriesID, g.hlFlag, g.ppFlag, minCnyFen, diffFen, score,
					g.releaseDate, g.positiveRate, g.positiveReviews, g.reviewCount,
					now, source, now, g.appid,
				); err != nil {
					return err
				}
				if _, err := deleteImportedPricesStmt.ExecContext(ctx, g.appid); err != nil {
					return err
				}
				res.Updated++
			} else {
				if _, err := insertGameStmt.ExecContext(ctx,
					g.appid, g.name, g.nameEn, g.nameCn, g.headerImage, buildSteamStoreURL(g.appid),
					g.familySharing, g.tradingCards, g.xgpTier, isEpic, g.epicDate, isHB, g.hbData,
					g.bundleCount, g.seriesID, g.hlFlag, g.ppFlag, minCnyFen, diffFen, score,
					g.releaseDate, g.positiveRate, g.positiveReviews, g.reviewCount,
					now, now, source, now,
				); err != nil {
					return err
				}
				res.Inserted++
			}
			for _, p := range g.prices {
				var answer *string
				if p.steamAnswer != "" {
					s := p.steamAnswer
					answer = &s
				}
				if _, err := insertPriceStmt.ExecContext(ctx,
					g.appid, p.regionCode, nonEmptyPtr(p.currency), p.price, p.originalPrice, p.discountPercent,
					p.subID, p.status, p.cnyFen, p.discountEndTs, answer, now,
				); err != nil {
					return err
				}
				res.PriceRows++
			}
			for idx, tagID := range g.tags {
				if tagID <= 0 {
					continue
				}
				weight := max(1, len(g.tags)-idx)
				if _, err := insertTagStmt.ExecContext(ctx, g.appid, tagID, weight); err != nil {
					return err
				}
			}
		}
		return nil
	})
	return res, err
}

func (h *handler) handleImportReport(w http.ResponseWriter, r *http.Request) {
	if h.writes == nil || h.writes.Gate == nil {
		httpx.WriteError(w, http.StatusServiceUnavailable, "导入服务暂不可用")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxImportUploadBytes)
	if err := r.ParseMultipartForm(16 << 20); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "上传文件无效或超出 128 MB 上限")
		return
	}
	defer func() {
		if r.MultipartForm != nil {
			_ = r.MultipartForm.RemoveAll()
		}
	}()
	file, header, err := r.FormFile("file")
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "请选择要导入的文件（字段名 file）")
		return
	}
	defer file.Close()

	source := cleanSourceName(header.Filename)
	ext := strings.ToLower(filepath.Ext(source))
	var format string
	switch ext {
	case ".html", ".htm":
		format = "html"
	case ".xlsx":
		format = "xlsx"
	default:
		httpx.WriteError(w, http.StatusBadRequest, "仅支持 .html、.htm 或 .xlsx 文件")
		return
	}

	raw, err := io.ReadAll(io.LimitReader(file, maxImportUploadBytes+1))
	if err != nil || len(raw) == 0 || int64(len(raw)) > maxImportUploadBytes {
		httpx.WriteError(w, http.StatusBadRequest, "读取上传文件失败或文件为空")
		return
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		httpx.WriteError(w, http.StatusBadRequest, "上传文件内容为空")
		return
	}

	regions, err := h.loadImportRegions(r.Context())
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "读取区服列表失败")
		return
	}

	var parsed []importedGame
	var extras importExtras
	var regionsMatched int
	if format == "html" {
		parsed, extras, regionsMatched, err = parseHTMLReportImport(raw, regions)
	} else {
		parsed, regionsMatched, err = parseXLSXImport(raw, regions)
	}
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}

	res, err := h.applyImportedGames(r.Context(), source, format, parsed, regionsMatched, extras)
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "保存导入数据失败: "+err.Error())
		return
	}
	httpx.WriteJSON(w, http.StatusOK, res)
}

func (h *handler) handleImportStatus(w http.ResponseWriter, r *http.Request) {
	rows, err := h.db.QueryContext(r.Context(), `
		SELECT COALESCE(imported_source, ''), COUNT(*), COALESCE(MAX(CAST(imported_at AS TEXT)), '')
		FROM games
		WHERE COALESCE(is_imported, 0) = 1
		   OR (COALESCE(imported_source, '') != '' AND NOT EXISTS (
		       SELECT 1 FROM game_current_prices p
		       WHERE p.appid = games.appid AND COALESCE(p.attempt_outcome, '') != 'imported'
		   ))
		GROUP BY COALESCE(imported_source, '')
		ORDER BY MAX(imported_at) DESC, imported_source ASC`)
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "查询导入状态失败")
		return
	}
	defer rows.Close()
	total := 0
	sources := []importSourceSummary{}
	for rows.Next() {
		var s importSourceSummary
		if err := rows.Scan(&s.Name, &s.Count, &s.ImportedAt); err != nil {
			httpx.WriteError(w, http.StatusInternalServerError, "解析导入状态失败")
			return
		}
		total += s.Count
		sources = append(sources, s)
	}
	if err := rows.Err(); err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "遍历导入状态失败")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"count":   total,
		"sources": sources,
	})
}

func (h *handler) handleImportClear(w http.ResponseWriter, r *http.Request) {
	if h.writes == nil || h.writes.Gate == nil {
		httpx.WriteError(w, http.StatusServiceUnavailable, "导入服务暂不可用")
		return
	}
	ctx := r.Context()
	var deleted int64
	err := h.writes.Gate.WithWrite(ctx, store.PriorityInteractive, func(tx *sql.Conn) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM game_tags WHERE appid IN (SELECT appid FROM games WHERE COALESCE(is_imported, 0) = 1)`); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM game_current_prices WHERE appid IN (SELECT appid FROM games WHERE COALESCE(is_imported, 0) = 1)`); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `DELETE FROM games WHERE COALESCE(is_imported, 0) = 1`)
		if err != nil {
			return err
		}
		deleted, err = res.RowsAffected()
		if err != nil {
			return err
		}
		// Clean up imported prices written onto empty catalog skeletons without deleting the catalog rows.
		if _, err := tx.ExecContext(ctx, `DELETE FROM game_current_prices WHERE attempt_outcome = 'imported'`); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `
			UPDATE games SET
				min_cny_fen = NULL, diff_fen = 0, hl_flag = 0, pp_flag = 0, smart_score = NULL,
				positive_rate = NULL, positive_reviews = 0, review_count = 0,
				imported_source = '', imported_at = NULL
			WHERE COALESCE(is_imported, 0) = 0 AND COALESCE(imported_source, '') != ''
			  AND NOT EXISTS (
			      SELECT 1 FROM game_current_prices p
			      WHERE p.appid = games.appid AND COALESCE(p.attempt_outcome, '') != 'imported'
			  )`)
		return err
	})
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "清空导入数据失败")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"deleted": deleted})
}
