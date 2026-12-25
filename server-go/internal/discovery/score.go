package discovery

import (
	"fmt"
	"math"
	"strings"
	"time"

	"holdexar/server-go/internal/derived"
	"holdexar/server-go/internal/timeutil"
)

const (
	StageDiscovered = "discovered"
	StageObserving  = "observing"
	StageAdmitted   = "admitted"
	StageRetired    = "retired"
	StagePinned     = "pinned"
	StageBlocked    = "blocked"
)

type CandidateInput struct {
	AppID           int64
	Name            string
	GameType        string
	ReleaseDate     *string
	PositiveRate    *int64
	Metacritic      *int
	MetacriticUser  *int
	OpenCritic      *int
	ReviewCount     int64
	IsAdult         bool
	Removed         bool
	FreeGame        bool
	BestDiscountPct int64
	TagIDs          []int64
	Sources         []string
	SourceHits      int
	BestRank        *int
	CurrentStage    string
	LowScoreStreak  int
	Owned           bool
	Protected       bool
	Excluded        bool
	InAutoPool      bool
	HasMetadata     bool
	InCooldown      bool
}

type ScoreBreakdown struct {
	Quality     float64
	Signal      float64
	Freshness   float64
	TagBoost    float64
	CriticBonus float64
	Total       float64
}

type EvalResult struct {
	Action      string // "admit", "observe", "keep", "retire", "skip"
	NextStage   string
	NextStreak  int
	Score       float64
	Breakdown   ScoreBreakdown
	Reason      string
	IsExplore   bool
	OwnedRetire bool
}

// 同一平台的有效评分取均值，缺分不扣分。
func platformBonus(floor, capPoints int, scores ...*int) float64 {
	sum, n := 0, 0
	for _, v := range scores {
		if v != nil && *v >= 0 && *v <= 100 {
			sum += *v
			n++
		}
	}
	if n == 0 || floor >= 100 {
		return 0
	}
	return max(0, float64(sum)/float64(n)-float64(floor)) * float64(capPoints) / float64(100-floor) / 100
}

func Score(in CandidateInput, cfg Config, now time.Time) ScoreBreakdown {
	now = now.In(timeutil.Beijing)
	rc := in.ReviewCount
	quality := derived.QualityScore(in.PositiveRate, &rc, in.ReleaseDate, now)

	distinctSources := len(in.Sources)
	sourceFactor := min(1.0, float64(distinctSources)/3.0)
	rankBonus := 0.0
	if in.BestRank != nil && *in.BestRank > 0 {
		rankBonus = max(0.0, 1.0-float64(*in.BestRank-1)/300.0)
	}
	discountBonus := 0.0
	if in.BestDiscountPct >= 50 {
		discountBonus = 1.0
	} else if in.BestDiscountPct >= 20 {
		discountBonus = 0.5
	}
	signal := min(1.0, 0.50*sourceFactor+0.30*rankBonus+0.20*discountBonus)

	freshness := 0.25
	if ageDays, ok := releaseAgeDays(in.ReleaseDate, now); ok {
		switch {
		case ageDays < 0:
			freshness = 0.90
		case ageDays <= float64(cfg.NewReleaseMaxDays):
			freshness = 1.0
		case ageDays <= 180:
			freshness = 0.70
		case ageDays <= 365:
			freshness = 0.45
		default:
			freshness = 0.20
		}
	}

	tagBoost := 0.0
	if len(cfg.TagIDs) > 0 && len(in.TagIDs) > 0 {
		want := make(map[int64]bool, len(cfg.TagIDs))
		for _, id := range cfg.TagIDs {
			want[id] = true
		}
		matched := 0
		for _, id := range in.TagIDs {
			if want[id] {
				matched++
			}
		}
		if matched > 0 {
			tagBoost = min(1.0, 0.65+0.15*float64(matched-1))
		}
	}
	for _, src := range in.Sources {
		if strings.HasPrefix(src, "keyword:") || strings.HasPrefix(src, "tag:") {
			tagBoost = max(tagBoost, 0.85)
			break
		}
	}

	bonus := platformBonus(cfg.CriticFloor, cfg.MetaBonus, in.Metacritic, in.MetacriticUser) + platformBonus(cfg.CriticFloor, cfg.OpenBonus, in.OpenCritic)
	total := (float64(cfg.QualityWeight)*quality+float64(cfg.SignalWeight)*signal+float64(cfg.FreshWeight)*freshness+float64(cfg.TagWeight)*tagBoost)/100 + bonus
	total = math.Round(max(0.0, min(1.0, total))*1000) / 1000
	return ScoreBreakdown{
		Quality:     math.Round(quality*1000) / 1000,
		Signal:      math.Round(signal*1000) / 1000,
		Freshness:   math.Round(freshness*1000) / 1000,
		TagBoost:    math.Round(tagBoost*1000) / 1000,
		CriticBonus: bonus,
		Total:       total,
	}
}

func Evaluate(in CandidateInput, cfg Config, now time.Time) EvalResult {
	now = now.In(timeutil.Beijing)
	bd := Score(in, cfg, now)
	res := EvalResult{Score: bd.Total, Breakdown: bd, NextStage: in.CurrentStage}

	if in.Excluded || in.CurrentStage == StageBlocked {
		res.Action = "skip"
		res.NextStage = StageBlocked
		res.Reason = "已屏蔽自动收录"
		return res
	}
	if in.Protected || in.CurrentStage == StagePinned {
		res.Action = "keep"
		if in.CurrentStage == StagePinned {
			res.NextStage = StagePinned
		} else {
			res.NextStage = StageAdmitted
		}
		res.Reason = "用户已手动保留或关注"
		return res
	}
	if cfg.RetireOwned && in.Owned {
		if in.InAutoPool {
			res.Action = "retire"
			res.NextStage = StageRetired
			res.OwnedRetire = true
			res.Reason = "账号已拥有，自动移出价格监控"
		} else {
			res.Action = "skip"
			res.NextStage = StageRetired
			res.OwnedRetire = true
			res.Reason = "账号已拥有，跳过自动收录"
		}
		return res
	}
	if !in.HasMetadata {
		res.Action = "skip"
		res.NextStage = StageDiscovered
		res.Reason = "等待单区资料探针"
		return res
	}

	if reject := hardFilterReason(in, cfg); reject != "" {
		if in.InAutoPool {
			res.Action = "retire"
			res.NextStage = StageRetired
			res.Reason = reject
		} else {
			res.Action = "skip"
			res.NextStage = StageRetired
			res.Reason = reject
		}
		return res
	}

	isNew := isNewOrUpcoming(in, cfg, now)
	ratePct := int64(0)
	if in.PositiveRate != nil {
		ratePct = *in.PositiveRate / 100
	}
	customMatch := hasCustomMatch(in, cfg)

	if in.InAutoPool {
		if bd.Total >= cfg.KeepScoreThreshold && (isNew || in.ReviewCount == 0 || ratePct >= max(int64(0), cfg.MinPositiveRate-10)) {
			res.Action = "keep"
			res.NextStage = StageAdmitted
			res.NextStreak = 0
			res.Reason = fmt.Sprintf("综合评分 %.0f 分，继续监控", bd.Total*100)
			return res
		}
		nextStreak := in.LowScoreStreak + 1
		if nextStreak >= cfg.RetireStreak {
			res.Action = "retire"
			res.NextStage = StageRetired
			res.NextStreak = nextStreak
			res.Reason = fmt.Sprintf("连续 %d 轮评分低于保持线（%.0f 分）", nextStreak, bd.Total*100)
			return res
		}
		res.Action = "keep"
		res.NextStage = StageAdmitted
		res.NextStreak = nextStreak
		res.Reason = fmt.Sprintf("评分偏低（%.0f 分），观察 %d/%d 轮", bd.Total*100, nextStreak, cfg.RetireStreak)
		return res
	}

	if in.InCooldown {
		res.Action = "skip"
		res.NextStage = StageRetired
		res.Reason = "淘汰冷却期内，暂不重新收录"
		return res
	}

	if cfg.AllowNewReleases && isNew && (in.ReviewCount < cfg.MinReviews) {
		if len(in.Sources) >= 1 && (bd.Total >= max(0.35, cfg.AdmitScoreThreshold-0.15) || customMatch) {
			res.Action = "observe"
			res.NextStage = StageObserving
			res.IsExplore = true
			res.Reason = "新发或即将发售作品，进入观察席位"
			return res
		}
		res.Action = "skip"
		res.NextStage = StageDiscovered
		res.Reason = "新发作品信号不足，暂留候选"
		return res
	}

	if in.ReviewCount < cfg.MinReviews {
		res.Action = "skip"
		res.NextStage = StageDiscovered
		res.Reason = fmt.Sprintf("评测数不足（%d / %d）", in.ReviewCount, cfg.MinReviews)
		return res
	}
	if in.PositiveRate != nil && ratePct < cfg.MinPositiveRate {
		res.Action = "skip"
		res.NextStage = StageDiscovered
		res.Reason = fmt.Sprintf("好评率未达线（%d%% / %d%%）", ratePct, cfg.MinPositiveRate)
		return res
	}
	if bd.Total >= cfg.AdmitScoreThreshold || (customMatch && bd.Total >= cfg.KeepScoreThreshold) {
		res.Action = "admit"
		res.NextStage = StageAdmitted
		res.Reason = fmt.Sprintf("综合评分 %.0f 分，达标纳入监控", bd.Total*100)
		return res
	}
	res.Action = "skip"
	res.NextStage = StageDiscovered
	res.Reason = fmt.Sprintf("综合评分 %.0f 分，未达准入线", bd.Total*100)
	return res
}

func hardFilterReason(in CandidateInput, cfg Config) string {
	if in.Removed {
		return "商店已下架"
	}
	if in.FreeGame {
		return "免费游玩，无需价格监控"
	}
	typ := strings.ToUpper(strings.TrimSpace(in.GameType))
	if typ != "" && typ != "GAME" && typ != "COMING_SOON" {
		if typ == "DLC" {
			if cfg.ExcludeDLC {
				return "按规则排除 DLC 内容"
			}
		} else {
			return "非正式游戏类型（" + typ + "）"
		}
	}
	if cfg.ExcludeAdult && in.IsAdult {
		return "按规则排除成人内容"
	}
	if len(cfg.ExcludeTagIDs) > 0 && len(in.TagIDs) > 0 {
		banned := make(map[int64]bool, len(cfg.ExcludeTagIDs))
		for _, id := range cfg.ExcludeTagIDs {
			banned[id] = true
		}
		for _, id := range in.TagIDs {
			if banned[id] {
				return "命中排除标签"
			}
		}
	}
	return ""
}

func isNewOrUpcoming(in CandidateInput, cfg Config, now time.Time) bool {
	if strings.EqualFold(in.GameType, "COMING_SOON") {
		return true
	}
	ageDays, ok := releaseAgeDays(in.ReleaseDate, now)
	if !ok {
		return false
	}
	return ageDays <= float64(cfg.NewReleaseMaxDays)
}

func hasCustomMatch(in CandidateInput, cfg Config) bool {
	for _, src := range in.Sources {
		if strings.HasPrefix(src, "keyword:") || strings.HasPrefix(src, "tag:") {
			return true
		}
	}
	if len(cfg.TagIDs) == 0 || len(in.TagIDs) == 0 {
		return false
	}
	want := make(map[int64]bool, len(cfg.TagIDs))
	for _, id := range cfg.TagIDs {
		want[id] = true
	}
	for _, id := range in.TagIDs {
		if want[id] {
			return true
		}
	}
	return false
}

func releaseAgeDays(releaseDate *string, now time.Time) (float64, bool) {
	if releaseDate == nil {
		return 0, false
	}
	raw := strings.TrimSpace(*releaseDate)
	if len(raw) < 10 {
		return 0, false
	}
	parsed, err := time.ParseInLocation("2006-01-02", raw[:10], timeutil.Beijing)
	if err != nil {
		return 0, false
	}
	return now.In(timeutil.Beijing).Sub(parsed).Hours() / 24.0, true
}
