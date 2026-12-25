package history

import (
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"

	"holdexar/server-go/internal/httpx"
)

// Register 历史采集任务、自动补全开关及用户主动请求。
func (s *Service) Register(mux *http.ServeMux) {
	mux.HandleFunc("PUT /api/v1/history/automatic", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Enabled *bool `json:"enabled"`
		}
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
		dec.DisallowUnknownFields()
		if dec.Decode(&body) != nil || body.Enabled == nil || dec.Decode(new(any)) != io.EOF {
			httpx.WriteValidationError(w, "参数 enabled 必须为布尔值")
			return
		}
		if err := s.setAutomatic(r.Context(), *body.Enabled); err != nil {
			httpx.WriteJSON(w, http.StatusInternalServerError, map[string]any{"detail": err.Error()})
			return
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]bool{"automaticEnabled": *body.Enabled})
	})
	mux.HandleFunc("GET /api/v1/history/tasks", func(w http.ResponseWriter, r *http.Request) {
		limit := 50
		if raw := r.URL.Query().Get("limit"); raw != "" {
			if n, e := strconv.Atoi(raw); e == nil {
				limit = n
			}
		}
		enabled, e := s.automaticEnabled(r.Context())
		if e != nil {
			httpx.WriteJSON(w, http.StatusInternalServerError, map[string]any{"detail": e.Error()})
			return
		}
		tasks, e := s.ListTasks(r.Context(), limit)
		if e != nil {
			httpx.WriteJSON(w, http.StatusInternalServerError, map[string]any{"detail": e.Error()})
			return
		}
		type taskView struct {
			ID         int64  `json:"id"`
			State      string `json:"state"`
			Kind       string `json:"kind"`
			Priority   int    `json:"priority"`
			Automatic  bool   `json:"automatic"`
			AppID      int64  `json:"appid,omitempty"`
			Region     string `json:"region,omitempty"`
			AppCount   int    `json:"appCount"`
			RowsStored int    `json:"rowsStored"`
			RowsAdded  *int   `json:"rowsAdded,omitempty"`
			Retries    int    `json:"retries"`
			LastError  string `json:"lastError"`
			CreatedAt  string `json:"createdAt"`
			UpdatedAt  string `json:"updatedAt"`
			FinishedAt string `json:"finishedAt"`
		}
		items := make([]taskView, 0, len(tasks))
		s.runnerMu.Lock()
		activeID := s.activeID
		s.runnerMu.Unlock()
		for _, t := range tasks {
			var appids []int64
			if json.Unmarshal([]byte(t.ScopeJSON), &appids) != nil {
				appids = nil
			}
			var checkpoint struct {
				RowsAdded *int `json:"rowsAdded"`
			}
			if t.Checkpoint != "" {
				_ = json.Unmarshal([]byte(t.Checkpoint), &checkpoint)
			}
			view := taskView{
				ID: t.ID, State: t.State, Kind: t.Kind, Priority: t.Priority,
				Automatic: t.automatic(), AppCount: len(appids), Region: taskRegionOverride(t.DedupKey),
				RowsAdded:  checkpoint.RowsAdded,
				RowsStored: t.RowsStored, Retries: t.Retries, LastError: t.LastError,
				CreatedAt: t.CreatedAt, UpdatedAt: t.UpdatedAt, FinishedAt: t.FinishedAt,
			}
			if len(appids) == 1 {
				view.AppID = appids[0]
			}
			switch t.State {
			case StatePending, StateRunning, StatePartial, StateRetryPending:
				if view.Automatic && !enabled {
					view.State = "paused"
				} else if t.ID == activeID {
					view.State = StateRunning
				} else if t.State == StateRunning {
					view.State = StatePending
				}
			}
			items = append(items, view)
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{
			"items": items, "automaticEnabled": enabled, "providerAvailable": s.resolveProvider(r.Context()) != "",
		})
	})
	mux.HandleFunc("POST /api/v1/games/{appid}/history/collect", func(w http.ResponseWriter, r *http.Request) {
		appid, e := strconv.ParseInt(r.PathValue("appid"), 10, 64)
		if e != nil || appid <= 0 {
			httpx.WriteValidationError(w, "参数 appid 无效")
			return
		}
		region := strings.TrimSpace(r.URL.Query().Get("region"))
		if region != "" && !validRegionParam(region) {
			httpx.WriteValidationError(w, "参数 region 无效")
			return
		}
		task, created, e := s.EnqueueAppRegion(r.Context(), appid, region)
		if e != nil {
			httpx.WriteJSON(w, http.StatusInternalServerError, map[string]any{"detail": e.Error()})
			return
		}
		s.tickMu.Lock()
		s.wakePending()
		s.tickMu.Unlock()
		httpx.WriteJSON(w, http.StatusOK, map[string]any{
			"taskId": task.ID, "state": task.State, "created": created, "priority": task.Priority,
		})
	})
}

func validRegionParam(raw string) bool {
	if len(raw) != 2 {
		return false
	}
	for i := 0; i < 2; i++ {
		c := raw[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')) {
			return false
		}
	}
	return true
}
