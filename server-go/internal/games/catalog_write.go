package games

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"holdexar/server-go/internal/httpx"
	"holdexar/server-go/internal/monitoring"
	"holdexar/server-go/internal/store"
)

const (
	// catalogRemovalReason 移除链挂的监控排除 reason：恢复只解这一档。
	catalogRemovalReason    = "catalog_removed"
	catalogRestoreReason    = "catalog_restored"
	catalogRemovalRowReason = "user_removed"
)

func cleanCatalogIDs(ids []int64) []int64 {
	out := []int64{}
	seen := map[int64]bool{}
	for _, id := range ids {
		if id > 0 && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}

func catalogJSON(ids []int64) string {
	b, _ := json.Marshal(ids)
	return string(b)
}

func (h *handler) handleRemove(w http.ResponseWriter, r *http.Request) {
	h.handleCatalogWrite(w, r, h.removeGames)
}

func (h *handler) handleRestore(w http.ResponseWriter, r *http.Request) {
	h.handleCatalogWrite(w, r, h.restoreGames)
}

func (h *handler) handleCatalogWrite(w http.ResponseWriter, r *http.Request, run func(context.Context, []int64) (map[string]any, error)) {
	if h.writes == nil || h.writes.Gate == nil {
		writeJSON(w, http.StatusInternalServerError, detailNull())
		return
	}
	ids, ok := parseGameIdsBody(w, r)
	if !ok {
		return
	}
	result, err := run(r.Context(), ids)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, detailNull())
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func parseGameIdsBody(w http.ResponseWriter, r *http.Request) ([]int64, bool) {
	body, ok := decodeJSONBody(w, r)
	if !ok {
		return nil, false
	}
	raw, present := body["appids"]
	if !present {
		httpx.WriteValidationError(w, "参数 appids 不能为空")
		return nil, false
	}
	items, ok := raw.([]any)
	if !ok {
		httpx.WriteValidationError(w, "参数 appids 必须为列表")
		return nil, false
	}
	if len(items) < 1 {
		httpx.WriteValidationError(w, "参数 appids 至少需要 1 项")
		return nil, false
	}
	if len(items) > 500 {
		httpx.WriteValidationError(w, "参数 appids 最多包含 500 项")
		return nil, false
	}
	ids := make([]int64, 0, len(items))
	for i, item := range items {
		v, ok := pyIntFromBody(item)
		if !ok {
			httpx.WriteValidationError(w, fmt.Sprintf("参数 appids 第 %d 项必须为整数", i))
			return nil, false
		}
		ids = append(ids, v)
	}
	return ids, true
}

func (h *handler) removeGames(ctx context.Context, appids []int64) (map[string]any, error) {
	clean := cleanCatalogIDs(appids)
	if len(clean) == 0 {
		return map[string]any{"removed": 0, "missing": 0}, nil
	}
	d := h.writes
	known := map[int64]bool{}
	now := time.Now().In(beijingZone).Format("2006-01-02 15:04:05.000000")
	err := d.Gate.WithWrite(ctx, store.PriorityInteractive, func(conn *sql.Conn) error {
		rows, e := conn.QueryContext(ctx,
			`SELECT DISTINCT appid FROM games WHERE appid IN (SELECT value FROM json_each(?))`,
			catalogJSON(clean))
		if e != nil {
			return e
		}
		for rows.Next() {
			var id int64
			if e := rows.Scan(&id); e != nil {
				rows.Close()
				return e
			}
			known[id] = true
		}
		if e := rows.Err(); e != nil {
			rows.Close()
			return e
		}
		rows.Close()
		targets := []int64{}
		for _, id := range clean {
			if known[id] {
				targets = append(targets, id)
			}
		}
		if len(targets) == 0 {
			return nil
		}
		// WHERE 1 用于消歧 SQLite SELECT 形态下的 ON CONFLICT 语法。
		if _, e = conn.ExecContext(ctx,
			`INSERT INTO catalog_removals(appid, reason, removed_at)
			 SELECT CAST(j.value AS INTEGER), ?, ? FROM json_each(?) j WHERE 1
			 ON CONFLICT(appid) DO NOTHING`,
			catalogRemovalRowReason, now, catalogJSON(targets)); e != nil {
			return e
		}
		if _, e = conn.ExecContext(ctx,
			`UPDATE wishlist_items SET active=0, excluded=1, manual=0
			 WHERE appid IN (SELECT value FROM json_each(?))`, catalogJSON(targets)); e != nil {
			return e
		}
		on := true
		_, e = d.Monitor.ApplyTx(ctx, conn, "game", targets, monitoring.Change{
			Sources:  map[int64][]string{},
			Managed:  []string{"manual", "favorite", "board", "discovery"},
			Excluded: &on, Reason: catalogRemovalReason,
		})
		return e
	})
	if err != nil {
		return nil, err
	}
	removed := 0
	for _, id := range clean {
		if known[id] {
			removed++
		}
	}
	return map[string]any{"removed": removed, "missing": len(clean) - removed}, nil
}

// restoreGames 删 catalog_removals 行并仅解除无排除或 catalog_removed 排除，保留用户显式排除。
func (h *handler) restoreGames(ctx context.Context, appids []int64) (map[string]any, error) {
	clean := cleanCatalogIDs(appids)
	if len(clean) == 0 {
		return map[string]any{"restored": 0, "missing": 0}, nil
	}
	d := h.writes
	var restored int64
	var recrawl []int64
	err := d.Gate.WithWrite(ctx, store.PriorityInteractive, func(conn *sql.Conn) error {
		res, e := conn.ExecContext(ctx,
			`DELETE FROM catalog_removals WHERE appid IN (SELECT value FROM json_each(?))`,
			catalogJSON(clean))
		if e != nil {
			return e
		}
		restored, _ = res.RowsAffected()
		reasons := map[int64]string{}
		rows, e := conn.QueryContext(ctx,
			`SELECT target_id, reason FROM monitor_exclusions
			 WHERE target_type='game' AND active=1 AND target_id IN (SELECT value FROM json_each(?))`,
			catalogJSON(clean))
		if e != nil {
			return e
		}
		for rows.Next() {
			var id int64
			var reason sql.NullString
			if e := rows.Scan(&id, &reason); e != nil {
				rows.Close()
				return e
			}
			reasons[id] = reason.String
		}
		if e := rows.Err(); e != nil {
			rows.Close()
			return e
		}
		rows.Close()
		for _, id := range clean {
			if reason, ok := reasons[id]; !ok || reason == catalogRemovalReason {
				recrawl = append(recrawl, id)
			}
		}
		if len(recrawl) > 0 {
			off := false
			if _, e = d.Monitor.ApplyTx(ctx, conn, "game", recrawl, monitoring.Change{
				Excluded: &off, Reason: catalogRestoreReason,
			}); e != nil {
				return e
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if len(recrawl) > 0 && d.StartJob != nil {
		if _, e := d.StartJob(ctx, "appids", recrawl, "catalog_restore"); e != nil {
			d.Log("目录恢复后 %d 款未自动取价，留待下一轮刷新 │ 原因=%v", len(recrawl), e)
		}
	}
	return map[string]any{"restored": restored, "missing": len(clean) - int(restored)}, nil
}

func (h *handler) handleRetryRemoved(w http.ResponseWriter, r *http.Request) {
	appid, err := parseAppID(r.PathValue("appid"))
	if err != nil {
		writeBadAppID(w)
		return
	}
	if h.writes == nil || h.writes.Gate == nil {
		writeJSON(w, http.StatusInternalServerError, detailNull())
		return
	}
	d := h.writes
	exists := false
	e := d.Gate.WithWrite(r.Context(), store.PriorityInteractive, func(conn *sql.Conn) error {
		var one int
		if e := conn.QueryRowContext(r.Context(), `SELECT 1 FROM games WHERE appid=?`, appid).Scan(&one); e != nil {
			if errors.Is(e, sql.ErrNoRows) {
				return nil
			}
			return e
		}
		exists = true
		_, e := conn.ExecContext(r.Context(),
			`UPDATE games SET removed_at=NULL, removed_strikes=0 WHERE appid=?`, appid)
		return e
	})
	if e != nil {
		writeJSON(w, http.StatusInternalServerError, detailNull())
		return
	}
	if !exists {
		writeJSON(w, http.StatusNotFound, map[string]any{"detail": fmt.Sprintf("游戏 %d 不存在", appid)})
		return
	}
	if d.StartJob == nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "jobId": nil, "requeued": false,
			"note": "爬取出口未装配"})
		return
	}
	res, e := d.StartJob(r.Context(), "appids", []int64{appid}, "removed_retry")
	if e == nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "jobId": res["id"], "requeued": true})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "jobId": nil, "requeued": false, "note": e.Error()})
}
