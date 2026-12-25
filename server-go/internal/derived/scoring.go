package derived

import (
	"math"
	"time"
	"unicode"
)

const (
	// 捆绑包四因子线性权重（合集排序口径，与游戏智能排序分开维护）
	wSave        = 0.50
	wQuality     = 0.28
	wTiming      = 0.14
	wFamiliarity = 0.08

	// 游戏智能排序：质量做基底，省钱与时机乘在质量上；有中文名另加小分
	qualityBase    = 0.68
	saveLever      = 0.24
	timingLever    = 0.08
	familiarWeight = 0.08
	cnNameBonus    = 0.003

	familiarCapReviews = 100000

	// 时机四档（键 = hl_flag）：无折扣一律 0，史低+90%off 不重复奖励
	timingFlatLow  = 0.75
	timingNewLow   = 1.00
	timingDiscount = 0.35

	noReviewFloor    = 0.20
	noReviewTauYears = 2.0
)

func SaveScore(diffFen *int64) float64 {
	var d float64
	if diffFen != nil && *diffFen > 0 {
		d = float64(*diffFen) / 100.0
	}
	return math.Min(1.0, math.Log1p(d/20.0)/math.Log(11))
}

func releaseAgeYears(releaseDate *string, now time.Time) float64 {
	if releaseDate == nil || *releaseDate == "" {
		return 0.0
	}
	head := *releaseDate
	if len(head) > 10 {
		head = head[:10]
	}
	day, err := time.Parse("2006-01-02", head)
	if err != nil {
		return 0.0
	}
	ny, nm, nd := now.Date()
	today := time.Date(ny, nm, nd, 0, 0, 0, 0, time.UTC)
	return math.Max(0.0, today.Sub(day).Hours()/24.0/365.25)
}

// QualityScore 有评测做置信度收缩；零评测随发行年数滑向地板，有评测缺好评率取中性 0.5。
func QualityScore(positiveRate, reviewCount *int64, releaseDate *string, now time.Time) float64 {
	var n int64
	if reviewCount != nil {
		n = *reviewCount
	}
	if n > 0 {
		if positiveRate == nil {
			return 0.5
		}
		p := float64(*positiveRate) / 10000.0
		return p - (p-0.5)*math.Pow(2.0, -math.Log10(float64(n+1)))
	}
	age := releaseAgeYears(releaseDate, now)
	return noReviewFloor + (0.5-noReviewFloor)*math.Exp(-age/noReviewTauYears)
}

func TimingScore(hlFlag, discountPercent *int64) float64 {
	if discountPercent == nil || *discountPercent <= 0 {
		return 0.0
	}
	var flag int64
	if hlFlag != nil {
		flag = *hlFlag
	}
	switch flag {
	case 1:
		return timingNewLow
	case 2:
		return timingFlatLow
	}
	return timingDiscount
}

func FamiliarityScore(reviewCount *int64) float64 {
	var n int64
	if reviewCount != nil {
		n = *reviewCount
	}
	return math.Min(1.0, math.Log10(float64(n+1))/math.Log10(familiarCapReviews+1))
}

// HasChineseName 任一标题含汉字即算有中文名（兼容中英/日文汉字混排标题）。
func HasChineseName(name, nameCN string) bool {
	for _, r := range name {
		if unicode.Is(unicode.Han, r) {
			return true
		}
	}
	for _, r := range nameCN {
		if unicode.Is(unicode.Han, r) {
			return true
		}
	}
	return false
}

func SmartScore(diffFen, positiveRate, reviewCount, hlFlag, discountPercent *int64, releaseDate *string, name, nameCN string, now time.Time) float64 {
	score := QualityWeightedScore(
		QualityScore(positiveRate, reviewCount, releaseDate, now),
		SaveScore(diffFen),
		TimingScore(hlFlag, discountPercent),
		FamiliarityScore(reviewCount),
	)
	if HasChineseName(name, nameCN) {
		score += cnNameBonus
	}
	return score
}

// QualityWeightedScore 游戏智能排序合成：质量做基底，省钱与时机只乘在质量上。
func QualityWeightedScore(quality, save, timing, familiarity float64) float64 {
	return quality*(qualityBase+saveLever*save+timingLever*timing) + familiarWeight*familiarity
}

// BlendScore 捆绑包四因子线性加权（与游戏排序口径分开，合集排序保持不变）。
func BlendScore(save, quality, timing, familiarity float64) float64 {
	return wSave*save + wQuality*quality + wTiming*timing + wFamiliarity*familiarity
}
