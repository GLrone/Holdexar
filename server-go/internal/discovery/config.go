package discovery

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"holdexar/server-go/internal/store"
	"holdexar/server-go/internal/timeutil"
)

const (
	ConfigKey    = "discovery.config"
	LastCleanKey = "discovery.last_clean"
)

type SourcesConfig struct {
	TopSellers bool `json:"topsellers"`
	PopularNew bool `json:"popularnew"`
	ComingSoon bool `json:"comingsoon"`
	Specials   bool `json:"specials"`
	Featured   bool `json:"featured"`
}

type Config struct {
	CatalogDays         int           `json:"catalogDays"`
	MissingFirst        bool          `json:"missingFirst"`
	UpcomingFilter      bool          `json:"upcomingFilter"`
	MinMembers          int           `json:"minMembers"`
	UpcomingDays        int           `json:"upcomingDays"`
	KeepTrending        bool          `json:"keepTrending"`
	BundleAuto          bool          `json:"bundleAuto"`
	BundlePercent       int           `json:"bundlePercent"`
	BundleDays          int           `json:"bundleDays"`
	BundleFollowed      bool          `json:"bundleFollowed"`
	BundleQuality       bool          `json:"bundleQuality"`
	BundleUnknown       bool          `json:"bundleUnknown"`
	BundleDlc           bool          `json:"bundleDlc"`
	CriticFloor         int           `json:"criticFloor"`
	MetaBonus           int           `json:"metaBonus"`
	OpenBonus           int           `json:"openBonus"`
	RatingAuto          bool          `json:"ratingAuto"`
	RatingWorkers       int           `json:"ratingWorkers"`
	RatingDays          int           `json:"ratingDays"`
	RatingOldYears      int           `json:"ratingOldYears"`
	RatingOldDays       int           `json:"ratingOldDays"`
	RatingEmptyDays     int           `json:"ratingEmptyDays"`
	QualityWeight       int           `json:"qualityWeight"`
	SignalWeight        int           `json:"signalWeight"`
	FreshWeight         int           `json:"freshWeight"`
	TagWeight           int           `json:"tagWeight"`
	Enabled             bool          `json:"enabled"`
	ShadowMode          bool          `json:"shadowMode"`
	MaxAutoPool         int           `json:"maxAutoPool"`
	ExploreRatioPct     int           `json:"exploreRatioPct"`
	MinReviews          int64         `json:"minReviews"`
	MinPositiveRate     int64         `json:"minPositiveRate"`
	AllowNewReleases    bool          `json:"allowNewReleases"`
	NewReleaseMaxDays   int           `json:"newReleaseMaxDays"`
	ExcludeDLC          bool          `json:"excludeDlc"`
	ExcludeAdult        bool          `json:"excludeAdult"`
	RetireOwned         bool          `json:"retireOwned"`
	NotifyOwned         bool          `json:"notifyOwned"`
	RetireStreak        int           `json:"retireStreak"`
	RetireCooldownDays  int           `json:"retireCooldownDays"`
	AdmitScoreThreshold float64       `json:"admitScoreThreshold"`
	KeepScoreThreshold  float64       `json:"keepScoreThreshold"`
	Sources             SourcesConfig `json:"sources"`
	TagIDs              []int64       `json:"tagIds"`
	ExcludeTagIDs       []int64       `json:"excludeTagIds"`
	Keywords            []string      `json:"keywords"`
}

type CleanPreviewItem struct {
	AppID        int64    `json:"appid"`
	Name         string   `json:"name"`
	Score        float64  `json:"score"`
	Stage        string   `json:"stage"`
	Action       string   `json:"action"`
	Reason       string   `json:"reason"`
	Sources      []string `json:"sources"`
	ReviewCount  int64    `json:"reviewCount"`
	PositiveRate *int64   `json:"positiveRate"`
	Owned        bool     `json:"owned"`
}

type CleanReport struct {
	RanAt         string             `json:"ranAt"`
	ShadowMode    bool               `json:"shadowMode"`
	Sampled       int                `json:"sampled"`
	Probed        int                `json:"probed"`
	Evaluated     int                `json:"evaluated"`
	Admitted      int                `json:"admitted"`
	Observing     int                `json:"observing"`
	Retired       int                `json:"retired"`
	OwnedRetired  int                `json:"ownedRetired"`
	Capped        int                `json:"capped"`
	AutoPoolSize  int                `json:"autoPoolSize"`
	SourceErrors  []string           `json:"sourceErrors"`
	AdmitPreview  []CleanPreviewItem `json:"admitPreview"`
	RetirePreview []CleanPreviewItem `json:"retirePreview"`
}

func DefaultConfig() Config {
	return Config{
		CatalogDays:         7,
		MissingFirst:        true,
		UpcomingFilter:      true,
		MinMembers:          1000,
		UpcomingDays:        7,
		KeepTrending:        true,
		BundleAuto:          true,
		BundlePercent:       80,
		BundleDays:          1,
		BundleFollowed:      true,
		BundleQuality:       true,
		BundleUnknown:       true,
		BundleDlc:           false,
		CriticFloor:         60,
		MetaBonus:           10,
		OpenBonus:           10,
		RatingAuto:          true,
		RatingWorkers:       60,
		RatingDays:          7,
		RatingOldYears:      2,
		RatingOldDays:       30,
		RatingEmptyDays:     90,
		QualityWeight:       50,
		SignalWeight:        25,
		FreshWeight:         10,
		TagWeight:           15,
		Enabled:             true,
		ShadowMode:          false,
		MaxAutoPool:         1000,
		ExploreRatioPct:     20,
		MinReviews:          50,
		MinPositiveRate:     70,
		AllowNewReleases:    true,
		NewReleaseMaxDays:   45,
		ExcludeDLC:          true,
		ExcludeAdult:        false,
		RetireOwned:         true,
		NotifyOwned:         false,
		RetireStreak:        2,
		RetireCooldownDays:  14,
		AdmitScoreThreshold: 0.62,
		KeepScoreThreshold:  0.48,
		Sources: SourcesConfig{
			TopSellers: true,
			PopularNew: true,
			ComingSoon: true,
			Specials:   true,
			Featured:   true,
		},
		TagIDs:        []int64{},
		ExcludeTagIDs: []int64{},
		Keywords:      []string{},
	}
}

func (c Config) Normalize() Config {
	def := DefaultConfig()
	c.CatalogDays = max(1, min(90, c.CatalogDays))
	c.MinMembers = max(0, min(10000000, c.MinMembers))
	c.UpcomingDays = max(1, min(90, c.UpcomingDays))
	c.BundlePercent = max(1, min(100, c.BundlePercent))
	c.BundleDays = max(1, min(90, c.BundleDays))
	c.CriticFloor = max(0, min(99, c.CriticFloor))
	c.MetaBonus = max(0, min(100, c.MetaBonus))
	c.OpenBonus = max(0, min(100, c.OpenBonus))
	c.RatingWorkers = max(1, min(60, c.RatingWorkers))
	c.RatingDays = max(1, min(365, c.RatingDays))
	c.RatingOldYears = max(1, min(50, c.RatingOldYears))
	c.RatingOldDays = max(1, min(365, c.RatingOldDays))
	c.RatingEmptyDays = max(1, min(365, c.RatingEmptyDays))
	c.QualityWeight = max(0, min(100, c.QualityWeight))
	c.SignalWeight = max(0, min(100, c.SignalWeight))
	c.FreshWeight = max(0, min(100, c.FreshWeight))
	c.TagWeight = max(0, min(100, c.TagWeight))
	if c.QualityWeight+c.SignalWeight+c.FreshWeight+c.TagWeight == 0 {
		c.QualityWeight, c.SignalWeight, c.FreshWeight, c.TagWeight = def.QualityWeight, def.SignalWeight, def.FreshWeight, def.TagWeight
	}

	if c.MaxAutoPool <= 0 {
		c.MaxAutoPool = def.MaxAutoPool
	}
	c.MaxAutoPool = max(50, min(c.MaxAutoPool, 20000))
	c.ExploreRatioPct = max(0, min(c.ExploreRatioPct, 50))
	if c.MinReviews < 0 {
		c.MinReviews = 0
	}
	if c.MinReviews > 100000 {
		c.MinReviews = 100000
	}
	if c.MinPositiveRate < 0 {
		c.MinPositiveRate = 0
	}
	if c.MinPositiveRate > 100 {
		c.MinPositiveRate = 100
	}
	if c.NewReleaseMaxDays <= 0 {
		c.NewReleaseMaxDays = def.NewReleaseMaxDays
	}
	c.NewReleaseMaxDays = max(7, min(c.NewReleaseMaxDays, 180))
	if c.RetireStreak <= 0 {
		c.RetireStreak = def.RetireStreak
	}
	c.RetireStreak = max(1, min(c.RetireStreak, 10))
	if c.RetireCooldownDays <= 0 {
		c.RetireCooldownDays = def.RetireCooldownDays
	}
	c.RetireCooldownDays = max(1, min(c.RetireCooldownDays, 90))
	if c.AdmitScoreThreshold <= 0 || c.AdmitScoreThreshold > 1 {
		c.AdmitScoreThreshold = def.AdmitScoreThreshold
	}
	if c.KeepScoreThreshold <= 0 || c.KeepScoreThreshold > 1 {
		c.KeepScoreThreshold = def.KeepScoreThreshold
	}
	if c.KeepScoreThreshold > c.AdmitScoreThreshold {
		c.KeepScoreThreshold = c.AdmitScoreThreshold
	}
	c.TagIDs = normalizeTagIDs(c.TagIDs)
	c.ExcludeTagIDs = normalizeTagIDs(c.ExcludeTagIDs)
	c.Keywords = normalizeKeywords(c.Keywords)
	return c
}

func normalizeTagIDs(ids []int64) []int64 {
	out := make([]int64, 0, len(ids))
	seen := map[int64]bool{}
	for _, id := range ids {
		if id > 0 && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
		if len(out) >= 50 {
			break
		}
	}
	slices.Sort(out)
	return out
}

func normalizeKeywords(items []string) []string {
	out := make([]string, 0, len(items))
	seen := map[string]bool{}
	for _, raw := range items {
		k := strings.TrimSpace(raw)
		if k == "" {
			continue
		}
		if runes := []rune(k); len(runes) > 64 {
			k = string(runes[:64])
		}
		lower := strings.ToLower(k)
		if seen[lower] {
			continue
		}
		seen[lower] = true
		out = append(out, k)
		if len(out) >= 20 {
			break
		}
	}
	return out
}

func LoadConfig(ctx context.Context, db *sql.DB) (Config, error) {
	cfg := DefaultConfig()
	var raw sql.NullString
	err := db.QueryRowContext(ctx, `SELECT value_json FROM app_settings WHERE key=?`, ConfigKey).Scan(&raw)
	if err == sql.ErrNoRows {
		return cfg, nil
	}
	if err != nil {
		return cfg, err
	}
	if !raw.Valid || strings.TrimSpace(raw.String) == "" {
		return cfg, nil
	}
	if err := json.Unmarshal([]byte(raw.String), &cfg); err != nil {
		return DefaultConfig(), nil
	}
	return cfg.Normalize(), nil
}

func SaveConfig(ctx context.Context, gate *store.WriteGate, cfg Config, now time.Time) (Config, error) {
	normalized := cfg.Normalize()
	raw, err := json.Marshal(normalized)
	if err != nil {
		return normalized, err
	}
	ts := now.In(timeutil.Beijing).Format("2006-01-02 15:04:05.000000")
	err = gate.WithWrite(ctx, store.PriorityInteractive, func(conn *sql.Conn) error {
		_, e := conn.ExecContext(ctx,
			`INSERT INTO app_settings(key, value_json, updated_at) VALUES(?, ?, ?)
			 ON CONFLICT(key) DO UPDATE SET value_json=excluded.value_json, updated_at=excluded.updated_at`,
			ConfigKey, string(raw), ts)
		return e
	})
	return normalized, err
}

func LoadLastClean(ctx context.Context, db *sql.DB) (*CleanReport, error) {
	var raw sql.NullString
	err := db.QueryRowContext(ctx, `SELECT value_json FROM app_settings WHERE key=?`, LastCleanKey).Scan(&raw)
	if err == sql.ErrNoRows || !raw.Valid || strings.TrimSpace(raw.String) == "" {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var report CleanReport
	if err := json.Unmarshal([]byte(raw.String), &report); err != nil {
		return nil, nil
	}
	if report.SourceErrors == nil {
		report.SourceErrors = []string{}
	}
	if report.AdmitPreview == nil {
		report.AdmitPreview = []CleanPreviewItem{}
	}
	if report.RetirePreview == nil {
		report.RetirePreview = []CleanPreviewItem{}
	}
	return &report, nil
}

func saveLastClean(ctx context.Context, gate *store.WriteGate, report CleanReport, now time.Time) error {
	raw, err := json.Marshal(report)
	if err != nil {
		return err
	}
	ts := now.In(timeutil.Beijing).Format("2006-01-02 15:04:05.000000")
	return gate.WithWrite(ctx, store.PriorityBackground, func(conn *sql.Conn) error {
		_, e := conn.ExecContext(ctx,
			`INSERT INTO app_settings(key, value_json, updated_at) VALUES(?, ?, ?)
			 ON CONFLICT(key) DO UPDATE SET value_json=excluded.value_json, updated_at=excluded.updated_at`,
			LastCleanKey, string(raw), ts)
		return e
	})
}
