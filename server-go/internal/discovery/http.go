package discovery

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"holdexar/server-go/internal/httpx"
)

func (s *Service) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/discovery/config/defaults", func(w http.ResponseWriter, r *http.Request) { httpx.WriteJSON(w, 200, DefaultConfig()) })
	mux.HandleFunc("GET /api/v1/discovery/config", func(w http.ResponseWriter, r *http.Request) {
		cfg, err := s.Config(r.Context())
		if err != nil {
			httpx.WriteJSON(w, 500, map[string]any{"detail": err.Error()})
			return
		}
		httpx.WriteJSON(w, 200, cfg)
	})

	mux.HandleFunc("PUT /api/v1/discovery/config", func(w http.ResponseWriter, r *http.Request) {
		cfg, err := s.Config(r.Context())
		if err != nil {
			httpx.WriteJSON(w, 500, map[string]any{"detail": err.Error()})
			return
		}
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
		if err := dec.Decode(&cfg); err != nil {
			httpx.WriteJSON(w, 422, map[string]any{"detail": "发现规则参数无效"})
			return
		}
		var trailing any
		if err := dec.Decode(&trailing); err != io.EOF {
			httpx.WriteJSON(w, 422, map[string]any{"detail": "发现规则参数无效"})
			return
		}
		invalidWeights := min(cfg.QualityWeight, cfg.SignalWeight, cfg.FreshWeight, cfg.TagWeight) < 0 ||
			max(cfg.QualityWeight, cfg.SignalWeight, cfg.FreshWeight, cfg.TagWeight) > 100 ||
			cfg.QualityWeight+cfg.SignalWeight+cfg.FreshWeight+cfg.TagWeight != 100
		if cfg.BundleAuto && !cfg.BundleFollowed && !cfg.BundleQuality || invalidWeights ||
			cfg.KeepScoreThreshold > cfg.AdmitScoreThreshold || cfg.AdmitScoreThreshold > 1 || cfg.KeepScoreThreshold <= 0 {
			httpx.WriteJSON(w, 422, map[string]any{"detail": "请检查达标来源、权重总和与准入保留分数"})
			return
		}
		saved, err := s.SaveConfig(r.Context(), cfg)
		if err != nil {
			httpx.WriteJSON(w, 500, map[string]any{"detail": err.Error()})
			return
		}
		httpx.WriteJSON(w, 200, saved)
	})

	mux.HandleFunc("GET /api/v1/discovery/stats", func(w http.ResponseWriter, r *http.Request) {
		stats, err := s.Stats(r.Context())
		if err != nil {
			httpx.WriteJSON(w, 500, map[string]any{"detail": err.Error()})
			return
		}
		httpx.WriteJSON(w, 200, stats)
	})

	mux.HandleFunc("GET /api/v1/discovery/candidates", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		stage := strings.TrimSpace(q.Get("stage"))
		search := strings.TrimSpace(q.Get("q"))
		limit, _ := strconv.Atoi(q.Get("limit"))
		offset, _ := strconv.Atoi(q.Get("offset"))
		items, total, err := s.ListCandidates(r.Context(), stage, search, limit, offset)
		if err != nil {
			httpx.WriteJSON(w, 500, map[string]any{"detail": err.Error()})
			return
		}
		httpx.WriteJSON(w, 200, map[string]any{
			"items": items,
			"total": total,
		})
	})

	mux.HandleFunc("GET /api/v1/discovery/tags", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		limit, _ := strconv.Atoi(q.Get("limit"))
		items, err := s.ListTags(r.Context(), q.Get("q"), limit)
		if err != nil {
			httpx.WriteJSON(w, 500, map[string]any{"detail": err.Error()})
			return
		}
		httpx.WriteJSON(w, 200, map[string]any{"items": items})
	})

	mux.HandleFunc("POST /api/v1/discovery/clean", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Sample     *bool `json:"sample"`
			Probe      *bool `json:"probe"`
			ProbeLimit int   `json:"probeLimit"`
			DryRun     *bool `json:"dryRun"`
		}
		if r.Body != nil {
			dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
			if err := dec.Decode(&body); err != nil && !errors.Is(err, io.EOF) {
				httpx.WriteJSON(w, 422, map[string]any{"detail": "清洗参数无效"})
				return
			}
		}
		opt := CleanOptions{
			Sample:     body.Sample == nil || *body.Sample,
			Probe:      body.Probe == nil || *body.Probe,
			ProbeLimit: body.ProbeLimit,
			DryRun:     body.DryRun,
		}
		var report CleanReport
		var err error
		if s.opts.Recorder != nil {
			_, err = s.opts.Recorder.RunManual(r.Context(), CleanJob, "manual_discovery_clean", func() (map[string]any, error) {
				var runErr error
				report, runErr = s.Clean(r.Context(), opt)
				if runErr != nil {
					return nil, runErr
				}
				return map[string]any{
					"shadowMode":   report.ShadowMode,
					"sampled":      report.Sampled,
					"probed":       report.Probed,
					"evaluated":    report.Evaluated,
					"admitted":     report.Admitted,
					"observing":    report.Observing,
					"retired":      report.Retired,
					"ownedRetired": report.OwnedRetired,
				}, nil
			})
		} else {
			report, err = s.Clean(r.Context(), opt)
		}
		if errors.Is(err, ErrBusy) {
			httpx.WriteJSON(w, 409, map[string]any{"detail": err.Error()})
			return
		}
		if err != nil {
			httpx.WriteJSON(w, 500, map[string]any{"detail": err.Error()})
			return
		}
		httpx.WriteJSON(w, 200, report)
	})

	mux.HandleFunc("POST /api/v1/discovery/candidates/{appid}/pin", func(w http.ResponseWriter, r *http.Request) {
		appid, ok := parsePathAppID(r)
		if !ok {
			httpx.WriteJSON(w, 422, map[string]any{"detail": "游戏编号无效"})
			return
		}
		state, err := s.Pin(r.Context(), appid)
		if err != nil {
			httpx.WriteJSON(w, 500, map[string]any{"detail": err.Error()})
			return
		}
		httpx.WriteJSON(w, 200, map[string]any{"ok": true, "appid": appid, "stage": StagePinned, "monitorState": state})
	})

	mux.HandleFunc("POST /api/v1/discovery/candidates/{appid}/block", func(w http.ResponseWriter, r *http.Request) {
		appid, ok := parsePathAppID(r)
		if !ok {
			httpx.WriteJSON(w, 422, map[string]any{"detail": "游戏编号无效"})
			return
		}
		var body struct {
			Reason string `json:"reason"`
		}
		if r.Body != nil {
			dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
			if err := dec.Decode(&body); err != nil && !errors.Is(err, io.EOF) {
				httpx.WriteJSON(w, 422, map[string]any{"detail": "屏蔽参数无效"})
				return
			}
		}
		state, err := s.Block(r.Context(), appid, body.Reason)
		if err != nil {
			httpx.WriteJSON(w, 500, map[string]any{"detail": err.Error()})
			return
		}
		httpx.WriteJSON(w, 200, map[string]any{"ok": true, "appid": appid, "stage": StageBlocked, "monitorState": state})
	})

	mux.HandleFunc("POST /api/v1/discovery/candidates/{appid}/restore", func(w http.ResponseWriter, r *http.Request) {
		appid, ok := parsePathAppID(r)
		if !ok {
			httpx.WriteJSON(w, 422, map[string]any{"detail": "游戏编号无效"})
			return
		}
		state, err := s.Restore(r.Context(), appid)
		if err != nil {
			httpx.WriteJSON(w, 500, map[string]any{"detail": err.Error()})
			return
		}
		httpx.WriteJSON(w, 200, map[string]any{"ok": true, "appid": appid, "stage": StageDiscovered, "monitorState": state})
	})
}

func parsePathAppID(r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(strings.TrimSpace(r.PathValue("appid")), 10, 64)
	return id, err == nil && id > 0
}
