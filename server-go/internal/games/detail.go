package games

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"

	"holdexar/server-go/internal/timeutil"
)

type gameDetail struct {
	Appid                 int64                     `json:"appid"`
	Name                  string                    `json:"name"`
	NameCn                *string                   `json:"nameCn"`
	NameEn                *string                   `json:"nameEn"`
	Type                  string                    `json:"type"`
	HeaderImage           string                    `json:"headerImage"`
	StoreURL              string                    `json:"storeUrl"`
	ChineseSupport        *string                   `json:"chineseSupport"`
	FamilySharing         bool                      `json:"familySharing"`
	TradingCards          bool                      `json:"tradingCards"`
	ReleaseDate           *string                   `json:"releaseDate"`
	Tags                  []tagItem                 `json:"tags"`
	Developers            []any                     `json:"developers"`
	Publishers            []any                     `json:"publishers"`
	PositiveRate          *pyFloat                  `json:"positiveRate"`
	PositiveReviews       int64                     `json:"positiveReviews"`
	ReviewCount           int64                     `json:"reviewCount"`
	MetacriticScore       *int64                    `json:"metacriticScore"`
	MetacriticURL         *string                   `json:"metacriticUrl"`
	MetacriticUserScore   *int64                    `json:"metacriticUserScore"`
	MetacriticUserVerdict *string                   `json:"metacriticUserVerdict"`
	MetacriticUserURL     *string                   `json:"metacriticUserUrl"`
	OpenCriticScore       *int64                    `json:"opencriticScore"`
	OpenCriticVerdict     *string                   `json:"opencriticVerdict"`
	OpenCriticURL         *string                   `json:"opencriticUrl"`
	IsAdult               bool                      `json:"isAdult"`
	XgpTier               *string                   `json:"xgpTier"`
	IsVisualNovel         bool                      `json:"isVisualNovel"`
	HlFlag                int64                     `json:"hlFlag"`
	HistoryLowState       *string                   `json:"historyLowState"`
	PpFlag                int64                     `json:"ppFlag"`
	PpChangedAt           *string                   `json:"ppChangedAt"`
	SeriesID              *string                   `json:"seriesId"`
	IsHb                  bool                      `json:"isHb"`
	IsEpic                bool                      `json:"isEpic"`
	EpicDate              *string                   `json:"epicDate"`
	HbData                *string                   `json:"hbData"`
	BundleCount           *int64                    `json:"bundleCount"`
	ViewCount             int64                     `json:"viewCount"`
	RemovedAt             *string                   `json:"removedAt"`
	StoreDataMissing      bool                      `json:"storeDataMissing"`
	FreeKind              *string                   `json:"freeKind"`
	PromoEndAt            *int64                    `json:"promoEndAt"`
	PriceMatrix           map[string][]any          `json:"priceMatrix"`
	UnavailableRegions    []string                  `json:"unavailableRegions"`
	CnPriceCents          *int64                    `json:"cnPriceCents"`
	CnCnyFen              *int64                    `json:"cnCnyFen"`
	CnDiscount            int64                     `json:"cnDiscount"`
	CnDiscountEndsAt      *int64                    `json:"cnDiscountEndsAt"`
	LowestCnyFen          *int64                    `json:"lowestCnyFen"`
	LowestRegionCode      string                    `json:"lowestRegionCode"`
	SavingsFen            int64                     `json:"savingsFen"`
	Versions              []versionItem             `json:"versions"`
	LinkedBundles         []bundleItem              `json:"linkedBundles"`
	RegionLinkage         map[string]regionLinkInfo `json:"regionLinkage,omitempty"`
	IsImported            bool                      `json:"isImported,omitempty"`
	ImportedSource        string                    `json:"importedSource,omitempty"`
	ImportedAt            *string                   `json:"importedAt,omitempty"`
}

type regionLinkInfo struct {
	SubID         *int64  `json:"subId"`
	UpdatedAt     *string `json:"updatedAt"`
	EditionKey    string  `json:"editionKey"`
	RegionVariant *string `json:"regionVariant,omitempty"`
	Consistency   string  `json:"consistency"`
}

type tagItem struct {
	TagID  int64   `json:"tagid"`
	Name   *string `json:"name"`
	NameEn *string `json:"nameEn"`
}

type versionItem struct {
	Suffix string `json:"suffix"`
	IsGold bool   `json:"isGold"`
	SubID  *int64 `json:"subId"`
}

type bundleItem struct {
	BundleID          int64  `json:"bundleId"`
	Name              string `json:"name"`
	HeaderImage       string `json:"headerImage"`
	URL               string `json:"url"`
	MustPurchaseAsSet int64  `json:"mustPurchaseAsSet"`
	ItemKind          int64  `json:"itemKind"`
	PriceCny          *int64 `json:"priceCny"`
	LowestRegion      string `json:"lowestRegion"`
	LowestPriceFen    *int64 `json:"lowestPriceFen"`
	DiffFen           int64  `json:"diffFen"`
}

func (h *handler) gameDetail(ctx context.Context, appid int64) (*gameDetail, error) {
	rates, err := h.loadRates(ctx)
	if err != nil {
		return nil, err
	}

	var g gameRow
	var storeURL, chineseSupport *string
	var positiveReviews, viewCount int64
	var developers, publishers sql.NullString
	var freeKind *string
	var promoEndAt *int64
	var metacriticScore, metacriticUserScore, opencriticScore *int64
	var metacriticURL, metacriticUserVerdict, metacriticUserURL, opencriticVerdict, opencriticURL *string
	err = h.db.QueryRowContext(ctx,
		"SELECT appid, name, name_cn, name_en, history_low_state, type, header_image, store_url, chinese_support,"+
			" family_sharing, trading_cards, release_date, developers, publishers, positive_rate,"+
			" positive_reviews, review_count, is_adult, xgp_tier, is_visual_novel, hl_flag, pp_flag,"+
			" CAST(pp_changed_at AS TEXT), series_id, is_hb, is_epic, epic_date, hb_data, bundle_count, view_count,"+
			" CAST(removed_at AS TEXT), min_cny_fen, diff_fen, free_kind, promo_end_at,"+
			" metacritic_score, metacritic_url, metacritic_user_score, metacritic_user_verdict, metacritic_user_url,"+
			" opencritic_score, opencritic_verdict, opencritic_url,"+
			" COALESCE(is_imported, 0), COALESCE(imported_source, ''), CAST(imported_at AS TEXT) FROM games WHERE appid = ?",
		appid,
	).Scan(
		&g.appid, &g.name, &g.nameCn, &g.nameEn, &g.historyLowState, &g.typ, &g.headerImage, &storeURL, &chineseSupport,
		&g.familySharing, &g.tradingCards, &g.releaseDate, &developers, &publishers, &g.positiveRate,
		&positiveReviews, &g.reviewCount, &g.isAdult, &g.xgpTier, &g.isVisualNovel, &g.hlFlag, &g.ppFlag,
		&g.ppChangedAt, &g.seriesID, &g.isHb, &g.isEpic, &g.epicDate, &g.hbData, &g.bundleCount, &viewCount,
		&g.removedAt, &g.minCnyFen, &g.diffFen, &freeKind, &promoEndAt,
		&metacriticScore, &metacriticURL, &metacriticUserScore, &metacriticUserVerdict, &metacriticUserURL,
		&opencriticScore, &opencriticVerdict, &opencriticURL,
		&g.isImported, &g.importedSource, &g.importedAt,
	)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("游戏详情查询失败: %w", err)
	}

	priceRows, err := h.queryDetailPrices(ctx, appid)
	if err != nil {
		return nil, err
	}

	type priceEntry struct {
		code         string
		cents        int64
		cnyFen       *int64
		discount     int64
		discountEnds *int64
		subID        *int64
		updatedAt    *string
	}
	var entries []priceEntry
	unavailable := make([]string, 0)
	for _, p := range priceRows {
		code := strings.ToUpper(p.regionCode)
		if p.priceStatus == "missing" || p.priceStatus == "blocked" {
			unavailable = append(unavailable, code)
			continue
		}
		if p.price == nil {
			continue
		}
		cents := *p.price
		cnyFen := p.cnyFen
		if cnyFen == nil && cents > 0 {
			currency := ""
			if p.currency != nil {
				currency = *p.currency
			}
			if currency == "" {
				currency = regionToCurrency[code]
			}
			if currency != "" {
				cnyFen = convertMinorToCnyFen(cents, currency, rates)
			}
		}
		discount := p.discountPercent
		entries = append(entries, priceEntry{
			code: code, cents: cents, cnyFen: cnyFen,
			discount: discount, discountEnds: p.discountEndTs,
			subID: p.subID, updatedAt: timeutil.FormatISOPtr(p.updatedAt),
		})
	}

	priceMatrix := map[string][]any{}
	for code, currency := range regionToCurrency {
		for _, e := range entries {
			if e.code != code {
				continue
			}
			priceMatrix[code] = []any{
				FormatMinorUnits(e.cents, currency), derefZero(e.cnyFen), e.cents, e.discount,
			}
			break
		}
	}

	var cnData *priceEntry
	for i := range entries {
		if entries[i].code == "CN" {
			cnData = &entries[i]
			break
		}
	}
	var cnPriceCents, cnCnyFen, cnDiscountEnds *int64
	cnDiscount := int64(0)
	if cnData != nil {
		v := cnData.cents
		cnPriceCents = &v
		cnCnyFen = cnData.cnyFen
		cnDiscount = cnData.discount
		cnDiscountEnds = cnData.discountEnds
	}

	lowestRegionCode := ""
	for _, e := range entries {
		if e.code != "CN" && g.minCnyFen != nil && e.cnyFen != nil && *e.cnyFen == *g.minCnyFen {
			lowestRegionCode = strings.ToLower(e.code)
			break
		}
	}

	catMeta, err := loadSubCatalogMeta(ctx, h.db, appid)
	if err != nil {
		return nil, err
	}
	versions := make([]versionItem, 0)
	vrows, err := h.db.QueryContext(ctx,
		"SELECT DISTINCT version_suffix, is_gold, sub_id FROM game_price_history WHERE appid = ?", appid)
	if err != nil {
		return nil, fmt.Errorf("版本查询失败: %w", err)
	}
	for vrows.Next() {
		var suffix sql.NullString
		var isGold sql.NullInt64
		var subID sql.NullInt64
		if err := vrows.Scan(&suffix, &isGold, &subID); err != nil {
			vrows.Close()
			return nil, fmt.Errorf("版本行读取失败: %w", err)
		}
		if subID.Valid && catMeta[subID.Int64].isUpgrade {
			continue
		}
		if suffix.Valid && strings.TrimSpace(suffix.String) != "" {
			versions = append(versions, versionItem{
				Suffix: suffix.String, IsGold: isGold.Int64 != 0, SubID: nullableInt64(subID),
			})
		}
	}
	if err := vrows.Err(); err != nil {
		vrows.Close()
		return nil, fmt.Errorf("版本行遍历失败: %w", err)
	}
	vrows.Close()

	tags, err := h.namedTags(ctx, appid)
	if err != nil {
		return nil, err
	}
	bundles, err := h.linkedBundles(ctx, appid)
	if err != nil {
		return nil, err
	}
	histSubs := loadCurrentSubByRegion(ctx, h.db, appid)
	var cnSubID *int64
	cnEditionKey := "standard"
	if cnData != nil {
		cnSubID = cnData.subID
	}
	if cnSubID == nil {
		if sid, ok := histSubs["CN"]; ok && sid > 0 {
			v := sid
			cnSubID = &v
		}
	}
	if cnSubID != nil {
		if m, ok := catMeta[*cnSubID]; ok && m.editionKey != "" {
			cnEditionKey = m.editionKey
		}
	}
	regionLinkage := make(map[string]regionLinkInfo, len(entries))
	for _, e := range entries {
		sub := e.subID
		if sub == nil {
			if sid, ok := histSubs[e.code]; ok && sid > 0 {
				v := sid
				sub = &v
			}
		}
		edKey := "standard"
		var rv *string
		if sub != nil {
			if m, ok := catMeta[*sub]; ok {
				if m.editionKey != "" {
					edKey = m.editionKey
				}
				rv = m.regionVariant
			}
		}
		consistency := "unverified"
		if rv != nil && *rv != "" {
			consistency = "region_variant"
		} else if sub != nil && *sub > 0 && cnSubID != nil && *cnSubID > 0 {
			if *sub == *cnSubID {
				consistency = "same_sub"
			} else if edKey == cnEditionKey {
				consistency = "same_edition"
			} else {
				consistency = "region_variant"
			}
		} else if sub != nil && *sub > 0 && e.code == "CN" {
			consistency = "same_sub"
		}
		regionLinkage[e.code] = regionLinkInfo{
			SubID:         sub,
			UpdatedAt:     e.updatedAt,
			EditionKey:    edKey,
			RegionVariant: rv,
			Consistency:   consistency,
		}
	}

	headerImage := buildSteamHeaderURL(appid)
	if g.headerImage != nil && *g.headerImage != "" {
		headerImage = *g.headerImage
	}
	storeURLValue := buildSteamStoreURL(appid)
	if storeURL != nil && *storeURL != "" {
		storeURLValue = *storeURL
	}
	typ := "game"
	if g.typ != nil && *g.typ != "" {
		typ = *g.typ
	}

	detail := &gameDetail{
		Appid: g.appid, Name: displayNameOf(g.name, g.nameCn), NameCn: g.nameCn, NameEn: g.nameEn, Type: typ,
		HeaderImage: headerImage, StoreURL: storeURLValue,
		ChineseSupport: chineseSupport, FamilySharing: g.familySharing, TradingCards: g.tradingCards,
		ReleaseDate: g.releaseDate, Tags: tags,
		Developers: parseJSONList(developers), Publishers: parseJSONList(publishers),
		PositiveRate: rateRatio(g.positiveRate), PositiveReviews: positiveReviews, ReviewCount: g.reviewCount,
		MetacriticScore: metacriticScore, MetacriticURL: metacriticURL, MetacriticUserScore: metacriticUserScore,
		MetacriticUserVerdict: metacriticUserVerdict, MetacriticUserURL: metacriticUserURL,
		OpenCriticScore: opencriticScore, OpenCriticVerdict: opencriticVerdict, OpenCriticURL: opencriticURL,
		IsAdult: g.isAdult, XgpTier: g.xgpTier, IsVisualNovel: g.isVisualNovel,
		HlFlag: g.hlFlag, HistoryLowState: g.historyLowState, PpFlag: g.ppFlag, PpChangedAt: timeutil.FormatISOPtr(g.ppChangedAt),
		SeriesID: g.seriesID, IsHb: g.isHb, IsEpic: g.isEpic, EpicDate: g.epicDate, HbData: g.hbData,
		BundleCount: g.bundleCount, ViewCount: viewCount, RemovedAt: timeutil.FormatISOPtr(g.removedAt),
		StoreDataMissing: len(entries) == 0, FreeKind: freeKind, PromoEndAt: promoEndAt,
		PriceMatrix: priceMatrix, UnavailableRegions: sortedStrings(unavailable),
		CnPriceCents: cnPriceCents, CnCnyFen: cnCnyFen, CnDiscount: cnDiscount,
		CnDiscountEndsAt: cnDiscountEnds, LowestCnyFen: g.minCnyFen, LowestRegionCode: lowestRegionCode,
		SavingsFen: g.diffFen, Versions: versions, LinkedBundles: bundles,
		RegionLinkage: regionLinkage,
	}
	if g.isImported {
		detail.IsImported = true
		detail.ImportedSource = g.importedSource
		detail.ImportedAt = timeutil.FormatISOPtr(g.importedAt)
	}
	return detail, nil
}

func (h *handler) queryDetailPrices(ctx context.Context, appid int64) ([]priceRow, error) {
	rows, err := h.db.QueryContext(ctx,
		"SELECT appid, region_code, currency, price, discount_percent,"+
			" price_status, cny_fen, discount_end_ts, sub_id, CAST(updated_at AS TEXT) FROM game_current_prices WHERE appid = ?", appid)
	if err != nil {
		return nil, fmt.Errorf("详情价格查询失败: %w", err)
	}
	defer rows.Close()
	var out []priceRow
	for rows.Next() {
		var p priceRow
		if err := rows.Scan(&p.appid, &p.regionCode, &p.currency, &p.price,
			&p.discountPercent, &p.priceStatus, &p.cnyFen, &p.discountEndTs, &p.subID, &p.updatedAt); err != nil {
			return nil, fmt.Errorf("详情价格行读取失败: %w", err)
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (h *handler) namedTags(ctx context.Context, appid int64) ([]tagItem, error) {
	rows, err := h.db.QueryContext(ctx,
		"SELECT gt.tagid, t.name_zh, t.name_en FROM game_tags gt"+
			" LEFT JOIN tags t ON t.tagid = gt.tagid WHERE gt.appid = ?"+
			" ORDER BY gt.weight DESC, gt.tagid", appid)
	if err != nil {
		return nil, fmt.Errorf("标签查询失败: %w", err)
	}
	defer rows.Close()
	out := make([]tagItem, 0)
	for rows.Next() {
		var tagid sql.NullInt64
		var nameZh, nameEn sql.NullString
		if err := rows.Scan(&tagid, &nameZh, &nameEn); err != nil {
			return nil, fmt.Errorf("标签行读取失败: %w", err)
		}
		if !nameZh.Valid && !nameEn.Valid {
			continue
		}
		item := tagItem{TagID: tagid.Int64}
		if nameZh.Valid {
			v := nameZh.String
			item.Name = &v
		}
		if nameEn.Valid {
			v := nameEn.String
			item.NameEn = &v
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (h *handler) linkedBundles(ctx context.Context, appid int64) ([]bundleItem, error) {
	rows, err := h.db.QueryContext(ctx,
		`SELECT bundle_id, name, header_image, url, must_purchase_as_set, item_kind, min_cny_fen, diff_fen
		FROM bundles b WHERE (instr(b.app_ids, CAST(?1 AS TEXT)) > 0 OR b.app_ids GLOB '*[eE]*') AND EXISTS (
			SELECT 1 FROM json_each(CASE WHEN json_valid(b.app_ids) THEN
				CASE WHEN json_type(b.app_ids) = 'array' THEN b.app_ids END END) a
			WHERE a.type IN ('integer','real') AND a.value = ?1
		) ORDER BY diff_fen DESC, bundle_id ASC`, appid)
	if err != nil {
		return nil, fmt.Errorf("捆绑包主档查询失败: %w", err)
	}
	defer rows.Close()

	type bundleRowT struct {
		bundleID          int64
		name              string
		headerImage       *string
		url               *string
		mustPurchaseAsSet *int64
		itemKind          *int64
		minCnyFen         *int64
		diffFen           int64
	}
	var bundles []bundleRowT
	var hitIDs []int64
	for rows.Next() {
		var b bundleRowT
		var mps, kind sql.NullInt64
		if err := rows.Scan(&b.bundleID, &b.name, &b.headerImage, &b.url, &mps, &kind,
			&b.minCnyFen, &b.diffFen); err != nil {
			return nil, fmt.Errorf("捆绑包主档行读取失败: %w", err)
		}
		if mps.Valid {
			v := mps.Int64
			b.mustPurchaseAsSet = &v
		}
		if kind.Valid {
			v := kind.Int64
			b.itemKind = &v
		}
		bundles = append(bundles, b)
		hitIDs = append(hitIDs, b.bundleID)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("捆绑包主档行遍历失败: %w", err)
	}
	rows.Close()
	if len(hitIDs) == 0 {
		return []bundleItem{}, nil
	}
	ids, err := json.Marshal(hitIDs)
	if err != nil {
		return nil, err
	}

	cnRows, err := h.db.QueryContext(ctx,
		"SELECT bundle_id, region_code, cny_fen FROM bundle_region_prices WHERE bundle_id IN (SELECT value FROM json_each(?))",
		string(ids))
	if err != nil {
		return nil, fmt.Errorf("捆绑包区价查询失败: %w", err)
	}
	defer cnRows.Close()
	type regionPrice struct {
		code string
		fen  *int64
	}
	byBundle := map[int64][]regionPrice{}
	for cnRows.Next() {
		var bid int64
		var code string
		var fen sql.NullInt64
		if err := cnRows.Scan(&bid, &code, &fen); err != nil {
			return nil, fmt.Errorf("捆绑包区价行读取失败: %w", err)
		}
		var p *int64
		if fen.Valid {
			v := fen.Int64
			p = &v
		}
		byBundle[bid] = append(byBundle[bid], regionPrice{code: strings.ToUpper(code), fen: p})
	}
	if err := cnRows.Err(); err != nil {
		return nil, fmt.Errorf("捆绑包区价行遍历失败: %w", err)
	}

	out := make([]bundleItem, 0, len(bundles))
	for _, b := range bundles {
		regions := byBundle[b.bundleID]
		var cnFen *int64
		for _, r := range regions {
			if r.code == "CN" {
				cnFen = r.fen
				break
			}
		}
		lowestCnyFen := minNonNil(cnFen, b.minCnyFen)
		lowestRegion := ""
		if lowestCnyFen != nil {
			if cnFen != nil && *cnFen <= *lowestCnyFen {
				lowestRegion = "cn"
			} else {
				for _, r := range regions {
					if r.code != "CN" && r.fen != nil && *r.fen == *lowestCnyFen {
						lowestRegion = strings.ToLower(r.code)
						break
					}
				}
			}
		}
		kind := int64(-1)
		if b.itemKind != nil {
			kind = *b.itemKind
		}
		if kind != 0 && kind != 1 {
			if b.mustPurchaseAsSet != nil {
				kind = *b.mustPurchaseAsSet
			} else {
				kind = 0
			}
		}
		url := ""
		if b.url != nil {
			url = *b.url
		}
		if url == "" {
			kindWord := "bundle"
			if kind == 1 {
				kindWord = "sub"
			}
			url = fmt.Sprintf("https://store.steampowered.com/%s/%d/", kindWord, b.bundleID)
		}
		image := bundleFallbackImage(b.bundleID, kind)
		if n := normalizeBundleImage(b.headerImage); n != nil {
			image = *n
		}
		mps := int64(-1)
		if b.mustPurchaseAsSet != nil {
			mps = *b.mustPurchaseAsSet
		}
		out = append(out, bundleItem{
			BundleID: b.bundleID, Name: b.name, HeaderImage: image, URL: url,
			MustPurchaseAsSet: mps, ItemKind: kind, PriceCny: cnFen,
			LowestRegion: lowestRegion, LowestPriceFen: lowestCnyFen, DiffFen: b.diffFen,
		})
	}
	return out, nil
}

var bundleImageHosts = regexp.MustCompile(
	`(?i)^https?://shared\.(?:fastly\.steamstatic|cdn\.queniuqe)\.com`)

func normalizeBundleImage(url *string) *string {
	if url == nil || *url == "" {
		return nil
	}
	if bundleImageHosts.MatchString(*url) {
		v := bundleImageHosts.ReplaceAllString(*url, "https://shared.akamai.steamstatic.com")
		return &v
	}
	v := *url
	return &v
}

func bundleFallbackImage(bundleID, itemKind int64) string {
	kind := "bundles"
	if itemKind == 1 {
		kind = "subs"
	}
	return fmt.Sprintf(
		"https://shared.akamai.steamstatic.com/store_item_assets/steam/%s/%d/header.jpg",
		kind, bundleID)
}

func parseJSONList(v sql.NullString) []any {
	if !v.Valid || v.String == "" {
		return []any{}
	}
	var out []any
	if json.Unmarshal([]byte(v.String), &out) != nil {
		return []any{}
	}
	return out
}

func nullableInt64(v sql.NullInt64) *int64 {
	if !v.Valid {
		return nil
	}
	val := v.Int64
	return &val
}

const ratesTTL = 300 * time.Second

var ratesCache struct {
	mu    sync.Mutex
	at    time.Time
	rates map[string]float64
}

func (h *handler) loadRates(ctx context.Context) (map[string]float64, error) {
	ratesCache.mu.Lock()
	defer ratesCache.mu.Unlock()
	if ratesCache.rates != nil && time.Since(ratesCache.at) < ratesTTL {
		return ratesCache.rates, nil
	}
	rates := make(map[string]float64, len(defaultExchangeRates)+1)
	for k, v := range defaultExchangeRates {
		rates[k] = v
	}
	rows, err := h.db.QueryContext(ctx, "SELECT currency_code, rate_to_cny FROM fx_rates")
	if err != nil {
		return nil, fmt.Errorf("汇率查询失败: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var code string
		var rate float64
		if err := rows.Scan(&code, &rate); err != nil {
			return nil, fmt.Errorf("汇率行读取失败: %w", err)
		}
		rates[strings.ToUpper(code)] = rate
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("汇率行遍历失败: %w", err)
	}
	rates["CNY"] = 1.0
	ratesCache.rates = rates
	ratesCache.at = time.Now()
	return rates, nil
}
