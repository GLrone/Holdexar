package rates

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"holdexar/server-go/internal/httpx"
)

func parseOptionalStart(r *http.Request) (string, error) {
	if vals, ok := r.URL.Query()["start"]; ok && strings.TrimSpace(vals[0]) != "" {
		return strings.TrimSpace(vals[0]), nil
	}
	if r.Body == nil {
		return "", nil
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 4096))
	if err != nil || len(strings.TrimSpace(string(body))) == 0 {
		return "", err
	}
	var payload struct {
		Start string `json:"start"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return "", errors.New("请求体 JSON 无效")
	}
	return strings.TrimSpace(payload.Start), nil
}

func (s *Service) registerWrites(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v1/rates/refresh", func(w http.ResponseWriter, r *http.Request) {
		result, e := s.Refresh(r.Context())
		if e != nil {
			status := 500
			if errors.Is(e, ErrSourcesUnavailable) {
				status = 502
			}
			httpx.WriteJSON(w, status, map[string]any{"detail": e.Error()})
			return
		}
		httpx.WriteJSON(w, 200, result)
	})
	mux.HandleFunc("PUT /api/v1/rates/history/start", func(w http.ResponseWriter, r *http.Request) {
		raw, err := parseOptionalStart(r)
		if err != nil {
			httpx.WriteValidationError(w, err.Error())
			return
		}
		horizon := s.now().AddDate(0, 0, -1).Format("2006-01-02")
		if _, err := normalizeHistoryStart(raw, horizon); err != nil {
			httpx.WriteValidationError(w, err.Error())
			return
		}
		saved, err := s.SetHistoryStart(r.Context(), raw)
		if err != nil {
			httpx.WriteJSON(w, 500, map[string]any{"detail": err.Error()})
			return
		}
		httpx.WriteJSON(w, 200, map[string]any{"historyStart": saved})
	})
	mux.HandleFunc("/api/v1/rates/history/start", httpx.MethodNotAllowed("PUT"))
	mux.HandleFunc("POST /api/v1/rates/history/repair", func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		dryRun := false
		if values, ok := query["dry_run"]; ok {
			switch strings.ToLower(values[0]) {
			case "1", "true", "t", "on", "y", "yes":
				dryRun = true
			case "0", "false", "f", "off", "n", "no":
			default:
				httpx.WriteValidationError(w, "参数 dry_run 必须为布尔值")
				return
			}
		}
		limitN, limitGiven, limitErr := httpx.QueryInt(query, "max_windows", 0, nil, nil)
		if limitErr != nil {
			httpx.WriteValidationError(w, limitErr.Error())
			return
		}
		var limit *int
		if limitGiven {
			n := int(limitN)
			limit = &n
		}
		startRaw, startErr := parseOptionalStart(r)
		if startErr != nil {
			httpx.WriteValidationError(w, startErr.Error())
			return
		}
		if startRaw != "" {
			horizon := s.now().AddDate(0, 0, -1).Format("2006-01-02")
			if _, err := normalizeHistoryStart(startRaw, horizon); err != nil {
				httpx.WriteValidationError(w, err.Error())
				return
			}
		}
		result, e := s.Repair(r.Context(), dryRun, limit, startRaw)
		if e != nil {
			httpx.WriteJSON(w, 500, map[string]any{"detail": e.Error()})
			return
		}
		httpx.WriteJSON(w, 200, result)
	})
}
