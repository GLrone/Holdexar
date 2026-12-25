package redeem

import (
	"errors"
	"fmt"
	"net/http"
	"strings"

	"holdexar/server-go/internal/httpx"
)

func reply(w http.ResponseWriter, status int, value any) {
	httpx.WriteJSON(w, status, value)
}

func (s *Service) Register(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v1/redeem/keys", s.handleActivateKeys)
	mux.HandleFunc("GET /api/v1/redeem/quota", s.handleQuota)
	mux.HandleFunc("GET /api/v1/redeem/activations", s.handleActivations)
}

func (s *Service) handleActivateKeys(w http.ResponseWriter, r *http.Request) {
	keys, ok := parseActivateRequest(w, r)
	if !ok {
		return
	}
	cleaned := make([]string, 0, len(keys))
	for _, key := range keys {
		if trimmed := strings.TrimSpace(key); trimmed != "" {
			cleaned = append(cleaned, trimmed)
		}
	}
	outcome, err := s.ActivateBatch(r.Context(), cleaned)
	if err != nil {
		var input *InputError
		if errors.As(err, &input) {
			reply(w, 400, map[string]any{"detail": err.Error()})
			return
		}
		reply(w, 502, map[string]any{"detail": fmt.Sprintf("激活请求失败: %s", err)})
		return
	}
	reply(w, 200, outcome)
}

func parseActivateRequest(w http.ResponseWriter, r *http.Request) ([]string, bool) {
	payload, err := httpx.DecodeJSONObject(w, r, 256<<10)
	if err != nil {
		httpx.WriteValidationError(w, err.Error())
		return nil, false
	}
	value, present := payload["keys"]
	if !present {
		httpx.WriteValidationError(w, "缺少参数 keys")
		return nil, false
	}
	items, ok := value.([]any)
	if !ok {
		httpx.WriteValidationError(w, "参数 keys 必须为数组")
		return nil, false
	}
	if len(items) < 1 {
		httpx.WriteValidationError(w, "参数 keys 至少包含 1 个激活码")
		return nil, false
	}
	if len(items) > 100 {
		httpx.WriteValidationError(w, fmt.Sprintf("参数 keys 最多包含 100 个激活码，当前为 %d 个", len(items)))
		return nil, false
	}
	keys := make([]string, 0, len(items))
	for i, item := range items {
		text, ok := item.(string)
		if !ok {
			httpx.WriteValidationError(w, fmt.Sprintf("参数 keys[%d] 必须为字符串", i))
			return nil, false
		}
		keys = append(keys, text)
	}
	return keys, true
}

func (s *Service) handleQuota(w http.ResponseWriter, r *http.Request) {
	quota, err := s.QuotaStatus(r.Context())
	if err != nil {
		reply(w, 500, map[string]any{"detail": err.Error()})
		return
	}
	reply(w, 200, quota)
}

func (s *Service) handleActivations(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limitN, _, err := httpx.QueryInt(q, "limit", 50, nil, nil)
	if err != nil {
		httpx.WriteValidationError(w, err.Error())
		return
	}
	offsetN, _, err := httpx.QueryInt(q, "offset", 0, nil, nil)
	if err != nil {
		httpx.WriteValidationError(w, err.Error())
		return
	}
	page, err := s.SearchActivations(r.Context(), q.Get("status"), q.Get("q"), q.Get("key"), int(limitN), int(offsetN))
	if err != nil {
		var input *InputError
		if errors.As(err, &input) {
			reply(w, 400, map[string]any{"detail": err.Error()})
			return
		}
		reply(w, 500, map[string]any{"detail": err.Error()})
		return
	}
	reply(w, 200, page)
}
