package games

import (
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"holdexar/server-go/internal/timeutil"
)

type gameRow struct {
	appid         int64
	name          string
	nameCn        *string
	nameEn        *string
	historyLowState *string
	typ           *string
	positiveRate  *int64
	reviewCount   int64
	isAdult       bool
	xgpTier       *string
	isVisualNovel bool
	releaseDate   *string
	minCnyFen     *int64
	diffFen       int64
	smartScore    *float64
	headerImage   *string
	hlFlag        int64
	ppFlag        int64
	ppChangedAt   *string
	updatedAt     *string
	familySharing bool
	tradingCards  bool
	seriesID      *string
	isHb          bool
	isEpic        bool
	epicDate      *string
	hbData        *string
	bundleCount     *int64
	removedAt       *string
	isImported      bool
	importedSource  string
	importedAt      *string
}

type cnRow struct {
	price           *int64
	discountPercent int64
	discountEndTs   *int64
	cnyFen          *int64
}

type priceRow struct {
	appid           int64
	regionCode      string
	currency        *string
	price           *int64
	discountPercent int64
	priceStatus     string
	cnyFen          *int64
	discountEndTs   *int64
	subID           *int64
	attemptOutcome  *string
	steamAnswer     *string
	lastSuccessAt   *string
	updatedAt       *string
}

type listItem struct {
	BoardRank          int              `json:"boardRank,omitempty"`
	Appid              int64            `json:"appid"`
	Name               string           `json:"name"`
	NameCn             *string          `json:"nameCn"`
	NameEn             *string          `json:"nameEn"`
	Discount           int64            `json:"discount"`
	DiscountLabel      string           `json:"discountLabel"`
	DiscountEndsAt     *int64           `json:"discountEndsAt"`
	PositiveRate       *pyFloat         `json:"positiveRate"`
	ReviewCount        int64            `json:"reviewCount"`
	IsAdult            bool             `json:"isAdult"`
	XgpTier            *string          `json:"xgpTier"`
	IsVisualNovel      bool             `json:"isVisualNovel"`
	ReleaseDate        string           `json:"releaseDate"`
	BasePriceFen       *int64           `json:"basePriceFen"`
	LowestPriceFen     *int64           `json:"lowestPriceFen"`
	SavingsFen         int64            `json:"savingsFen"`
	HeaderImage        string           `json:"headerImage"`
	PriceMatrix        map[string][]any `json:"priceMatrix"`
	UnavailableRegions []string         `json:"unavailableRegions"`
	HlFlag             int64            `json:"hlFlag"`
	HistoryLowState    *string          `json:"historyLowState"`
	PpFlag             int64            `json:"ppFlag"`
	PpChangedAt        *string          `json:"ppChangedAt"`
	UpdatedAt          *string          `json:"updatedAt"`
	PriceData          map[string]any   `json:"priceData"`
	FamilySharing      bool             `json:"familySharing"`
	TradingCards       bool             `json:"tradingCards"`
	SeriesID           *string          `json:"seriesId"`
	IsHb               bool             `json:"isHb"`
	IsEpic             bool             `json:"isEpic"`
	EpicDate           *string          `json:"epicDate"`
	HbData             *string          `json:"hbData"`
	BundleCount        *int64           `json:"bundleCount"`
	RemovedAt          *string          `json:"removedAt"`
	HasHistory         *bool            `json:"hasHistory,omitempty"`
	IsImported         bool             `json:"isImported,omitempty"`
	ImportedSource     string           `json:"importedSource,omitempty"`
	ImportedAt         *string          `json:"importedAt,omitempty"`
}

func derefZero(v *int64) int64 {
	if v == nil {
		return 0
	}
	return *v
}

type pyFloat float64

func (f pyFloat) MarshalJSON() ([]byte, error) {
	v := float64(f)
	if v == math.Trunc(v) && math.Abs(v) < 1e16 {
		return []byte(strconv.FormatFloat(v, 'f', 1, 64)), nil
	}
	return []byte(strconv.FormatFloat(v, 'g', -1, 64)), nil
}

func rateRatio(v *int64) *pyFloat {
	if v == nil {
		return nil
	}
	f := pyFloat(float64(*v) / 100)
	return &f
}

func buildSteamHeaderURL(appid int64) string {
	return "https://shared.akamai.steamstatic.com/store_item_assets/steam/apps/" +
		strconv.FormatInt(appid, 10) + "/header.jpg"
}

func buildSteamStoreURL(appid int64) string {
	return "https://store.steampowered.com/app/" + strconv.FormatInt(appid, 10) + "/"
}

// displayNameOf：展示名优先中文名，未采集回退原名
func displayNameOf(name string, nameCn *string) string {
	if nameCn != nil && *nameCn != "" {
		return *nameCn
	}
	return name
}

func buildListItem(g gameRow, cn *cnRow, prices []priceRow, regionsExpected []string, pendingUnits map[string]bool) listItem {
	var baseCnPrice *int64
	if cn != nil {
		baseCnPrice = cn.price
	}

	type priceEntry struct {
		cents    int64
		cnyFen   *int64
		stale    bool
		discount int64
	}
	priceMap := map[string]priceEntry{}
	unavailable := make([]string, 0)
	for _, p := range prices {
		code := strings.ToUpper(p.regionCode)
		if code == "" {
			continue
		}
		stale := p.attemptOutcome == nil || *p.attemptOutcome != "success"
		if p.priceStatus == "missing" || p.priceStatus == "blocked" {
			unavailable = append(unavailable, code)
		}
		if p.price == nil || *p.price <= 0 {
			continue
		}
		discount := p.discountPercent
		priceMap[code] = priceEntry{cents: *p.price, cnyFen: p.cnyFen, stale: stale, discount: discount}
	}

	allPrices := map[string][]any{}
	lowestCnyFen := minNonNil(baseCnPrice, g.minCnyFen)
	for code, currency := range regionToCurrency {
		e, ok := priceMap[code]
		if !ok {
			continue
		}
		allPrices[code] = []any{
			FormatMinorUnits(e.cents, currency), derefZero(e.cnyFen), e.cents, e.discount, e.stale,
		}
	}
	discount := int64(0)
	if cn != nil {
		discount = cn.discountPercent
	}

	coverage := buildCoverage(prices, regionsExpected)
	priceData := regionalFreshness(prices, regionsExpected, pendingUnits)
	priceData["coverage"] = coverage

	var releaseDate string
	if g.releaseDate != nil {
		releaseDate = *g.releaseDate
	}
	headerImage := buildSteamHeaderURL(g.appid)
	if g.headerImage != nil && *g.headerImage != "" {
		headerImage = *g.headerImage
	}

	it := listItem{
		Appid:              g.appid,
		Name:               displayNameOf(g.name, g.nameCn),
		NameCn:             g.nameCn,
		NameEn:             g.nameEn,
		Discount:           discount,
		DiscountLabel:      discountLabel(discount),
		DiscountEndsAt:     cnDiscountEnds(cn),
		PositiveRate:       rateRatio(g.positiveRate),
		ReviewCount:        g.reviewCount,
		IsAdult:            g.isAdult,
		XgpTier:            g.xgpTier,
		IsVisualNovel:      g.isVisualNovel,
		ReleaseDate:        releaseDate,
		BasePriceFen:       baseCnPrice,
		LowestPriceFen:     lowestCnyFen,
		SavingsFen:         g.diffFen,
		HeaderImage:        headerImage,
		PriceMatrix:        allPrices,
		UnavailableRegions: sortedStrings(unavailable),
		HlFlag:             g.hlFlag,
		HistoryLowState:    g.historyLowState,
		PpFlag:             g.ppFlag,
		PpChangedAt:        timeutil.FormatISOPtr(g.ppChangedAt),
		UpdatedAt:          timeutil.FormatISOPtr(g.updatedAt),
		PriceData:          priceData,
		FamilySharing:      g.familySharing,
		TradingCards:       g.tradingCards,
		SeriesID:           g.seriesID,
		IsHb:               g.isHb,
		IsEpic:             g.isEpic,
		EpicDate:           g.epicDate,
		HbData:             g.hbData,
		BundleCount:        g.bundleCount,
		RemovedAt:          timeutil.FormatISOPtr(g.removedAt),
	}
	if g.isImported {
		it.IsImported = true
		it.ImportedSource = g.importedSource
		it.ImportedAt = timeutil.FormatISOPtr(g.importedAt)
	}
	return it
}

func discountLabel(discount int64) string {
	if discount > 0 {
		return "-" + strconv.FormatInt(discount, 10) + "%"
	}
	return ""
}

func cnDiscountEnds(cn *cnRow) *int64 {
	if cn == nil {
		return nil
	}
	return cn.discountEndTs
}

// buildCoverage 以启用区服为分母统计活表尝试状态，regions 仅列非成功区。
func buildCoverage(rows []priceRow, regionsExpected []string) map[string]any {
	if len(regionsExpected) == 0 {
		return nil
	}
	rowsByRegion := map[string]*priceRow{}
	for i := range rows {
		c := strings.ToUpper(rows[i].regionCode)
		if c != "" {
			rowsByRegion[c] = &rows[i]
		}
	}
	problems := map[string]any{}
	success := 0
	for _, code := range regionsExpected {
		p := rowsByRegion[code]
		if p == nil {
			problems[code] = map[string]any{
				"outcome": "notAttempted", "answer": nil, "lastSuccessAt": nil,
			}
			continue
		}
		if p.attemptOutcome != nil && *p.attemptOutcome == "success" {
			success++
			continue
		}
		outcome := "failed"
		if p.attemptOutcome != nil && *p.attemptOutcome != "" {
			outcome = *p.attemptOutcome
		}
		problems[code] = map[string]any{
			"outcome": outcome, "answer": p.steamAnswer, "lastSuccessAt": timeutil.FormatISOPtr(p.lastSuccessAt),
		}
	}
	failed, notAttempted := 0, 0
	for _, v := range problems {
		m := v.(map[string]any)
		switch m["outcome"] {
		case "failed":
			failed++
		case "notAttempted":
			notAttempted++
		}
	}
	expected := len(regionsExpected)
	var cov any
	if expected > 0 {
		cov = timeutil.RoundN(float64(success)/float64(expected), 4)
	}
	return map[string]any{
		"expectedUnits": expected,
		"success":       success,
		"failed":        failed,
		"notAttempted":  notAttempted,
		"coverage":      cov,
		"regions":       problems,
	}
}

const (
	freshHours   = 6.0
	laggingHours = 12.0
)

func regionalFreshness(rows []priceRow, regions []string, pendingUnits map[string]bool) map[string]any {
	indexed := map[string]*priceRow{}
	for i := range rows {
		c := strings.ToUpper(rows[i].regionCode)
		if c != "" {
			indexed[c] = &rows[i]
		}
	}
	codes := make([]string, 0, len(regions))
	for _, cc := range regions {
		codes = append(codes, strings.ToUpper(cc))
	}
	if len(codes) == 0 {
		for c := range indexed {
			codes = append(codes, c)
		}
	}
	now := timeutil.Now()
	units := make(map[string]any, len(codes))
	var minText *string
	var minTime time.Time
	for _, code := range codes {
		row := indexed[code]
		if row == nil {
			units[code] = map[string]any{
				"status": "notAttempted", "outcome": "notAttempted", "answer": nil,
				"lastSuccessAt": nil, "lastAttemptAt": nil, "ageHours": nil, "freshness": nil,
				"pending": true, "needsUpdate": true,
			}
			continue
		}
		obs, age, fresh := freshnessOf(row.lastSuccessAt, now)
		outcome := "failed"
		if row.attemptOutcome != nil && *row.attemptOutcome != "" {
			outcome = *row.attemptOutcome
		}
		pending := pendingUnits[strconv.FormatInt(row.appid, 10)+":"+code] ||
			(outcome != "success" && row.priceStatus != "blocked")
		ageAny := any(nil)
		if age != nil {
			ageAny = *age
		}
		needsUpdate := pending || outcome != "success" || age == nil || *age >= freshHours
		units[code] = map[string]any{
			"status":        row.priceStatus,
			"outcome":       outcome,
			"answer":        row.steamAnswer,
			"lastSuccessAt": obs,
			"lastAttemptAt": timeutil.FormatISOPtr(row.updatedAt),
			"ageHours":      ageAny,
			"freshness":     fresh,
			"pending":       pending,
			"needsUpdate":   needsUpdate,
		}
		if row.lastSuccessAt != nil {
			if t, ok := timeutil.ParseStored(*row.lastSuccessAt); ok {
				if minText == nil || t.Before(minTime) {
					t2 := t
					minTime = t2
					text := *row.lastSuccessAt
					minText = &text
				}
			}
		}
	}
	obs, age, fresh := freshnessOf(minText, now)
	ageAny := any(nil)
	if age != nil {
		ageAny = *age
	}
	return map[string]any{
		"observedAt": obs, "ageHours": ageAny, "freshness": fresh, "regions": units,
	}
}

func freshnessOf(observedAt *string, now time.Time) (any, *float64, any) {
	if observedAt == nil {
		return nil, nil, nil
	}
	t, ok := timeutil.ParseStored(*observedAt)
	if !ok {
		return nil, nil, nil
	}
	age := timeutil.RoundN(timeutil.PyHours(now.Sub(t)), 3)
	var bucket string
	switch {
	case age < freshHours:
		bucket = "fresh"
	case age < laggingHours:
		bucket = "lagging"
	default:
		bucket = "stale"
	}
	obs := timeutil.FormatISO(*observedAt)
	return obs, &age, bucket
}

func minNonNil(a, b *int64) *int64 {
	switch {
	case a == nil && b == nil:
		return nil
	case a == nil:
		return b
	case b == nil:
		return a
	case *a < *b:
		return a
	default:
		return b
	}
}

func sortedStrings(s []string) []string {
	out := make([]string, len(s))
	copy(out, s)
	slices.Sort(out)
	return out
}
