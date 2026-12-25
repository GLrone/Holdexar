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
	"holdexar/server-go/internal/store"
)

type aliasList struct {
	Aliases []string `json:"aliases"`
}

func (list *aliasList) normalize() bool {
	if list.Aliases == nil || len(list.Aliases) > 32 {
		return false
	}
	seen := map[string]bool{}
	out := list.Aliases[:0]
	for _, input := range list.Aliases {
		s := strings.TrimSpace(input)
		key := store.NameKey(s)
		if key == "" || utf8.RuneCountInString(s) > 64 || strings.IndexFunc(s, unicode.IsControl) >= 0 {
			return false
		}
		if !seen[key] {
			seen[key] = true
			out = append(out, s)
		}
	}
	list.Aliases = out
	return true
}

func (h *handler) handleAliases(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	id, err := parseAppID(r.PathValue("appid"))
	if err != nil || id <= 0 {
		writeBadAppID(w)
		return
	}
	ctx := r.Context()
	var list aliasList
	if r.Method == http.MethodGet {
		var raw string
		err = h.db.QueryRowContext(ctx, `SELECT COALESCE(a.aliases,'[]') FROM games g
			LEFT JOIN game_aliases a USING(appid) WHERE g.appid=?`, id).Scan(&raw)
		if err == nil {
			err = json.Unmarshal([]byte(raw), &list.Aliases)
		}
	} else {
		if httpx.DecodeJSON(w, r, 32<<10, &list) != nil || !list.normalize() {
			httpx.WriteValidationError(w, "最多设置 32 个别名，每个别名需含文字或数字，最多 64 个字符")
			return
		}
		if h.writes == nil || h.writes.Gate == nil {
			writeJSON(w, 503, detailNull())
			return
		}
		raw, _ := json.Marshal(list.Aliases)
		err = h.writes.Gate.WithWrite(ctx, store.PriorityInteractive, func(conn *sql.Conn) error {
			var name string
			var en, cn *string
			if err := conn.QueryRowContext(ctx, "SELECT name,name_en,name_cn FROM games WHERE appid=?", id).Scan(&name, &en, &cn); err != nil {
				return err
			}
			var err error
			if len(list.Aliases) == 0 {
				_, err = conn.ExecContext(ctx, "DELETE FROM game_aliases WHERE appid=?", id)
			} else {
				_, err = conn.ExecContext(ctx, `INSERT INTO game_aliases(appid,aliases) VALUES(?,?)
					ON CONFLICT(appid) DO UPDATE SET aliases=excluded.aliases`, id, string(raw))
			}
			if err != nil {
				return err
			}
			_, err = conn.ExecContext(ctx, `INSERT OR REPLACE INTO games_name_fts(rowid,appid,name_bi)
				VALUES(?,?,name_index(?,?,?,?))`, id, id, name, en, cn, string(raw))
			return err
		})
	}
	switch {
	case errors.Is(err, sql.ErrNoRows):
		httpx.WriteError(w, 404, "游戏不存在")
	case err != nil:
		writeJSON(w, 500, detailNull())
	default:
		writeJSON(w, 200, list)
	}
}
