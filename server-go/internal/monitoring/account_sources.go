package monitoring

import (
	"context"
	"database/sql"
	"encoding/json"
)

func shouldTrackOwnedTx(ctx context.Context, conn *sql.Conn) bool {
	var raw sql.NullString
	err := conn.QueryRowContext(ctx, `SELECT value_json FROM app_settings WHERE key='discovery.config'`).Scan(&raw)
	if err != nil || !raw.Valid || raw.String == "" {
		return true
	}
	var cfg struct {
		ShadowMode  *bool `json:"shadowMode"`
		RetireOwned *bool `json:"retireOwned"`
	}
	if json.Unmarshal([]byte(raw.String), &cfg) != nil {
		return true
	}
	shadow := true
	if cfg.ShadowMode != nil {
		shadow = *cfg.ShadowMode
	}
	retireOwned := true
	if cfg.RetireOwned != nil {
		retireOwned = *cfg.RetireOwned
	}
	return shadow || !retireOwned
}

func (s *Service) SyncGameSourcesTx(ctx context.Context, conn *sql.Conn, ids []int64) (map[int64]string, error) {
	ids = dedup(ids)
	trackOwned := shouldTrackOwnedTx(ctx, conn)
	desired := map[int64][]string{}
	rows, e := conn.QueryContext(ctx, `SELECT appid,MAX(wishlisted),MAX(owned) FROM wishlist_items WHERE active=1 AND appid IN(SELECT value FROM json_each(?)) GROUP BY appid`, encode(ids))
	if e != nil {
		return nil, e
	}
	for rows.Next() {
		var id int64
		var wishlisted, owned bool
		if e = rows.Scan(&id, &wishlisted, &owned); e != nil {
			rows.Close()
			return nil, e
		}
		if wishlisted {
			desired[id] = append(desired[id], "family_wishlist")
		}
		if owned && trackOwned {
			desired[id] = append(desired[id], "owned")
		}
	}
	e = rows.Err()
	rows.Close()
	if e != nil {
		return nil, e
	}
	return s.ApplyTx(ctx, conn, "game", ids, Change{Sources: desired, Managed: []string{"family_wishlist", "owned"}})
}
