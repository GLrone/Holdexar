package games

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"holdexar/server-go/internal/httpx"
	"holdexar/server-go/internal/metadata"
	"holdexar/server-go/internal/monitoring"
	"holdexar/server-go/internal/store"
	"holdexar/server-go/internal/timeutil"
)

type personalGame struct {
	Note      string          `json:"note"`
	Groups    []personalGroup `json:"groups"`
	Departure *passDeparture  `json:"departure,omitempty"`
	Arrival   *passArrival    `json:"arrival,omitempty"`
}

type passArrival struct {
	Kind     string `json:"kind"`
	StartsAt string `json:"startsAt,omitempty"`
	URL      string `json:"url"`
}

type passDeparture struct {
	ExpiresAt string `json:"expiresAt,omitempty"`
	Date      string `json:"date"`
	URL       string `json:"url"`
	Mode      string `json:"mode"`
}

type personalGroup struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

const knownAccount = `(?='' OR EXISTS(SELECT 1 FROM steam_accounts WHERE steam_id=?)
	OR EXISTS(SELECT 1 FROM tracked_accounts WHERE steamid=?))`

func (h *handler) personalGames(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	ids := decodeGameIDs(w, r, 500)
	if ids == nil {
		return
	}
	account := r.URL.Query().Get("account")
	groupsOnly := r.URL.Query().Get("groupsOnly") == "1"
	if groupsOnly {
		account = ""
	}
	raw, _ := json.Marshal(ids)
	now := time.Now()
	utc := now.UTC().Format(time.RFC3339)
	rows, err := h.db.QueryContext(r.Context(), `WITH ids AS (SELECT value FROM json_each(?)),
		members AS (
			SELECT f.appid,g.id,g.name FROM ids i JOIN follow_group_items f ON f.appid=i.value
			JOIN follow_groups g ON g.id=f.group_id AND g.kind='custom'
			UNION
			SELECT t.target_id,g.id,g.name FROM ids i JOIN monitor_targets t ON t.target_type='game' AND t.target_id=i.value
			JOIN monitor_sources ms ON ms.target_type=t.target_type AND ms.target_id=t.target_id AND ms.active=1
			JOIN follow_groups g ON g.kind='shared' AND ms.source='share:' || g.id
			WHERE `+monitoring.StateExpression+`='active'
		)
		SELECT i.value, coalesce(n.note,''), coalesce(g.id,0), coalesce(g.name,''),
		coalesce(d.leaves_on,''),coalesce(d.source_url,''),coalesce(d.source_mode,''),coalesce(d.expires_at,''),
		coalesce(a.kind,''),coalesce(a.starts_at,'')
		FROM ids i
		LEFT JOIN game_notes n ON NOT ? AND n.appid=i.value AND n.account=?
		LEFT JOIN members g ON g.appid=i.value
		LEFT JOIN game_pass_departures d ON NOT ? AND d.appid=i.value AND d.region='US' AND d.platform='PC'
		AND CASE WHEN d.expires_at='' THEN d.leaves_on>=? ELSE d.expires_at>? END
		LEFT JOIN `+metadata.PassArrivalsSQL+` a ON NOT ? AND a.appid=i.value
		WHERE `+knownAccount+` ORDER BY g.id`, string(raw), groupsOnly, account, groupsOnly, now.In(timeutil.Pacific()).Format(time.DateOnly), utc, metadata.PassRecentSince(now), utc, utc, groupsOnly, account, account, account)
	if err != nil {
		writeJSON(w, 500, detailNull())
		return
	}
	defer rows.Close()
	result := make(map[int64]personalGame)
	for rows.Next() {
		var id int64
		var note string
		var group personalGroup
		var departure passDeparture
		var arrival passArrival
		if err := rows.Scan(&id, &note, &group.ID, &group.Name, &departure.Date, &departure.URL, &departure.Mode, &departure.ExpiresAt, &arrival.Kind, &arrival.StartsAt); err != nil {
			writeJSON(w, 500, detailNull())
			return
		}
		item := result[id]
		item.Note = note
		if departure.Date != "" && (departure.URL == metadata.CatalogURL || strings.HasPrefix(departure.URL, "https://news.xbox.com/en-us/")) {
			item.Departure = &departure
		}
		if arrival.Kind != "" {
			arrival.URL = metadata.CatalogURL
			item.Arrival = &arrival
		}
		if group.ID > 0 {
			item.Groups = append(item.Groups, group)
		}
		result[id] = item
	}
	if rows.Err() != nil {
		writeJSON(w, 500, detailNull())
		return
	}
	if len(result) == 0 {
		httpx.WriteError(w, 404, "未找到所选账号")
		return
	}
	writeJSON(w, 200, result)
}

func (h *handler) saveNote(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	id, err := parseAppID(r.PathValue("appid"))
	if err != nil || id <= 0 {
		writeBadAppID(w)
		return
	}
	var body struct {
		Account string  `json:"account"`
		Note    *string `json:"note"`
	}
	if httpx.DecodeJSON(w, r, 16<<10, &body) != nil || body.Note == nil ||
		utf8.RuneCountInString(*body.Note) > 1000 || strings.ContainsRune(*body.Note, 0) {
		httpx.WriteValidationError(w, "请填写不超过 1000 字的备注")
		return
	}
	if h.writes == nil || h.writes.Gate == nil {
		writeJSON(w, 503, detailNull())
		return
	}
	account, note := body.Account, strings.TrimSpace(*body.Note)
	ctx := r.Context()
	err = h.writes.Gate.WithWrite(ctx, store.PriorityInteractive, func(conn *sql.Conn) error {
		var exists int
		if err := conn.QueryRowContext(ctx, `SELECT 1 FROM games WHERE appid=? AND `+knownAccount, id, account, account, account).Scan(&exists); err != nil {
			return err
		}
		if note == "" {
			_, err := conn.ExecContext(ctx, "DELETE FROM game_notes WHERE account=? AND appid=?", account, id)
			return err
		}
		_, err := conn.ExecContext(ctx, `INSERT INTO game_notes(account,appid,note) VALUES(?,?,?)
			ON CONFLICT(account,appid) DO UPDATE SET note=excluded.note`, account, id, note)
		return err
	})
	switch {
	case errors.Is(err, sql.ErrNoRows):
		httpx.WriteError(w, 404, "未找到所选账号或游戏")
	case err != nil:
		writeJSON(w, 500, detailNull())
	default:
		writeJSON(w, 200, map[string]string{"note": note})
	}
}
