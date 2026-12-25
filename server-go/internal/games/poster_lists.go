package games

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"unicode"
	"unicode/utf8"

	"holdexar/server-go/internal/httpx"
	"holdexar/server-go/internal/settings"
	"holdexar/server-go/internal/store"
)

const posterListPrefix = "poster.list."

type posterList struct {
	AppIDs    []int64 `json:"appids"`
	Title     string  `json:"title"`
	Region    string  `json:"region"`
	Highlight string  `json:"highlightRegion"`
	Theme     string  `json:"theme"`
	Layout    string  `json:"layout"`
	PerPage   int     `json:"perPage"`
}

func cleanGameIDs(input []int64) ([]int64, bool) {
	if len(input) == 0 || len(input) > 10000 {
		return nil, false
	}
	seen := make(map[int64]bool, len(input))
	ids := make([]int64, 0, len(input))
	for _, id := range input {
		if id <= 0 || id > 4294967295 {
			return nil, false
		}
		if !seen[id] {
			ids = append(ids, id)
			seen[id] = true
		}
	}
	return ids, true
}

func (p *posterList) valid() bool {
	if utf8.RuneCountInString(p.Title) > 256 ||
		p.PerPage < 0 || p.PerPage > 500 || (p.Theme != "light" && p.Theme != "dark") ||
		(p.Layout != "full" && p.Layout != "compact") || !giftSenderPattern.MatchString(p.Region) || !giftSenderPattern.MatchString(p.Highlight) {
		return false
	}
	ids, ok := cleanGameIDs(p.AppIDs)
	if !ok {
		return false
	}
	p.AppIDs = ids
	return true
}

func decodeGameIDs(w http.ResponseWriter, r *http.Request, limit int) []int64 {
	w.Header().Set("Cache-Control", "no-store")
	var body struct {
		AppIDs []int64 `json:"appids"`
	}
	if httpx.DecodeJSON(w, r, 256<<10, &body) != nil || len(body.AppIDs) > limit {
		httpx.WriteValidationError(w, "请检查游戏编号列表")
		return nil
	}
	ids, ok := cleanGameIDs(body.AppIDs)
	if !ok {
		httpx.WriteValidationError(w, "请检查游戏编号列表")
	}
	return ids
}

func (h *handler) postPosterItems(w http.ResponseWriter, r *http.Request) {
	ids := decodeGameIDs(w, r, 10000)
	if ids == nil {
		return
	}
	ctx := r.Context()
	if h.maintainDerived != nil {
		h.maintainDerived(ctx)
	}
	result, err := h.listGames(ctx, listParams{orderedIDs: ids, limit: len(ids)})
	if err != nil {
		writeJSON(w, 500, detailNull())
		return
	}
	writeJSON(w, 200, map[string]any{"items": result["items"]})
}

func (h *handler) getPosterLists(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	ctx := r.Context()
	name := strings.TrimSpace(r.URL.Query().Get("name"))
	if name == "" {
		rows, err := h.db.QueryContext(ctx, `SELECT key, json_array_length(value_json,'$.appids'), CAST(updated_at AS TEXT)
            FROM app_settings WHERE key GLOB ? ORDER BY updated_at DESC, key`, posterListPrefix+"*")
		if err != nil {
			writeJSON(w, 500, detailNull())
			return
		}
		defer rows.Close()
		lists := make([]map[string]any, 0)
		for rows.Next() {
			var key, version string
			var count int
			if err := rows.Scan(&key, &count, &version); err != nil {
				writeJSON(w, 500, detailNull())
				return
			}
			lists = append(lists, map[string]any{"name": strings.TrimPrefix(key, posterListPrefix), "count": count, "version": version})
		}
		if rows.Err() != nil {
			writeJSON(w, 500, detailNull())
			return
		}
		writeJSON(w, 200, map[string]any{"lists": lists})
		return
	}
	var raw, version string
	err := h.db.QueryRowContext(ctx, "SELECT value_json, CAST(updated_at AS TEXT) FROM app_settings WHERE key=?", posterListPrefix+name).Scan(&raw, &version)
	if errors.Is(err, sql.ErrNoRows) {
		httpx.WriteError(w, 404, "榜单不存在")
		return
	}
	var list posterList
	if err != nil || json.Unmarshal([]byte(raw), &list) != nil || !list.valid() {
		writeJSON(w, 500, detailNull())
		return
	}
	if h.maintainDerived != nil {
		h.maintainDerived(ctx)
	}
	result, err := h.listGames(ctx, listParams{orderedIDs: list.AppIDs, limit: len(list.AppIDs)})
	if err != nil {
		writeJSON(w, 500, detailNull())
		return
	}
	writeJSON(w, 200, struct {
		posterList
		Version string `json:"version"`
		Items   any    `json:"items"`
	}{list, version, result["items"]})
}

func (h *handler) writePosterList(w http.ResponseWriter, r *http.Request) {
	if h.writes == nil || h.writes.Gate == nil {
		writeJSON(w, 500, detailNull())
		return
	}
	name := strings.TrimSpace(r.URL.Query().Get("name"))
	if name == "" || utf8.RuneCountInString(name) > 48 || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		httpx.WriteValidationError(w, "榜单名称需为 1 到 48 个字符")
		return
	}
	var list posterList
	if r.Method == http.MethodPut {
		if httpx.DecodeJSON(w, r, 256<<10, &list) != nil || !list.valid() {
			httpx.WriteValidationError(w, "请检查榜单游戏和排版设置")
			return
		}
	}
	key := posterListPrefix + name
	revision := r.URL.Query().Get("version")
	ctx := r.Context()
	conflict := errors.New("榜单已变更，请重新打开已保存的榜单")
	err := h.writes.Gate.WithWrite(ctx, store.PriorityInteractive, func(conn *sql.Conn) error {
		var current string
		err := conn.QueryRowContext(ctx, "SELECT CAST(updated_at AS TEXT) FROM app_settings WHERE key=?", key).Scan(&current)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if current != revision || (r.Method == http.MethodDelete && current == "") {
			return conflict
		}
		if r.Method == http.MethodDelete {
			return settings.DeleteValue(ctx, conn, key)
		}
		return settings.WriteValue(ctx, conn, key, list)
	})
	if errors.Is(err, conflict) {
		httpx.WriteError(w, 409, conflict.Error())
		return
	}
	if err != nil {
		writeJSON(w, 500, detailNull())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
