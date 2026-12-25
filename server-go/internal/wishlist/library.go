package wishlist

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
)

func (s *Service) primary(ctx context.Context, legacy bool) (string, error) {
	var sid string
	e := s.pool.DB.QueryRowContext(ctx, `SELECT steam_id FROM steam_accounts ORDER BY bound_at,steam_id LIMIT 1`).Scan(&sid)
	if e != nil && !errors.Is(e, sql.ErrNoRows) {
		return "", e
	}
	if sid == "" && legacy {
		var raw string
		e = s.pool.DB.QueryRowContext(ctx, `SELECT value_json FROM app_settings WHERE key='account.steam_id'`).Scan(&raw)
		if e != nil && !errors.Is(e, sql.ErrNoRows) {
			return "", e
		}
		if raw != "" {
			if e = json.Unmarshal([]byte(raw), &sid); e != nil {
				return "", e
			}
		}
	}
	return sid, nil
}

// 仅按主账号估值时，关注别人的游戏不等于自己拥有或可以家庭共享。
const primaryOwnershipSQL = `WITH ids AS (SELECT value appid FROM json_each(?1)), facts AS (
 SELECT w.appid,w.steamid,w.owned,w.wishlisted FROM wishlist_items w
 WHERE w.steamid=?2 AND w.active=1 AND w.appid IN ids
 UNION ALL
 SELECT f.appid,CAST(o.value AS TEXT),1,0 FROM family_groups g
 JOIN family_library_snapshots f ON f.family_groupid=g.family_groupid
 JOIN json_each(f.owners_json) o
 WHERE g.steamid=?2 AND g.family_groupid<>'' AND f.appid IN ids
 AND CAST(o.value AS TEXT)<>'' AND (NOT f.excluded OR CAST(o.value AS TEXT)=?2)
)
SELECT w.appid,MAX(w.owned),MAX(w.wishlisted),w.steamid,COALESCE(NULLIF(a.platform,''),'steam'),a.label,a.persona_name,a.avatar_url
FROM facts w LEFT JOIN tracked_accounts a ON a.steamid=w.steamid
GROUP BY w.appid,w.steamid ORDER BY a.created_at,w.steamid`

func (s *Service) Ownership(ctx context.Context, ids []int64, primaryOnly bool) (map[string]any, error) {
	primary, e := s.primary(ctx, true)
	if e != nil {
		return nil, e
	}
	query := `SELECT w.appid,w.owned,w.wishlisted,a.steamid,COALESCE(NULLIF(a.platform,''),'steam'),a.label,a.persona_name,a.avatar_url FROM wishlist_items w JOIN tracked_accounts a ON a.steamid=w.steamid WHERE w.active=1 AND w.appid IN(SELECT value FROM json_each(?)) ORDER BY a.created_at,a.steamid`
	args := []any{poolJSON(ids)}
	if primaryOnly {
		if primary == "" {
			return map[string]any{"ownerships": map[int64]any{}, "primaryBound": false}, nil
		}
		query = primaryOwnershipSQL
		args = append(args, primary)
	}
	rows, e := s.pool.DB.QueryContext(ctx, query, args...)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	type group struct {
		kind           string
		names, avatars []string
	}
	groups := map[int64]*group{}
	primaryWishes := map[int64]bool{}
	rank := map[string]int{"wishlist": 1, "family": 2, "owned": 3}
	for rows.Next() {
		var id int64
		var owned, wished bool
		var sid, platform string
		var label, name, avatar sql.NullString
		if e = rows.Scan(&id, &owned, &wished, &sid, &platform, &label, &name, &avatar); e != nil {
			return nil, e
		}
		if primaryOnly && wished && sid == primary {
			primaryWishes[id] = true
		}
		kind := "wishlist"
		if owned {
			kind = "owned"
			if primary != "" && primary != sid {
				kind = "family"
			}
		} else if !wished {
			continue
		}
		who := label.String
		if who == "" {
			who = name.String
		}
		if who == "" {
			who = sid
		}
		if primary == sid {
			who = "我"
		}
		g := groups[id]
		if g == nil || rank[kind] > rank[g.kind] {
			g = &group{kind: kind, names: []string{}, avatars: []string{}}
			groups[id] = g
		}
		if g.kind == kind {
			g.names = append(g.names, who)
			g.avatars = append(g.avatars, s.accountAvatar(platform, avatar.String))
		}
	}
	if e = rows.Err(); e != nil {
		return nil, e
	}
	out := map[int64]any{}
	for id, g := range groups {
		entry := map[string]any{"type": g.kind, "owners": g.names, "ownerAvatars": g.avatars}
		if primaryWishes[id] {
			entry["wishlisted"] = true
		}
		out[id] = entry
	}
	result := map[string]any{"ownerships": out}
	if primaryOnly {
		result["primaryBound"] = true
	}
	return result, nil
}
func (s *Service) OwnedLibrary(ctx context.Context) (map[string]any, error) {
	allAccounts, e := s.Accounts(ctx)
	if e != nil {
		return nil, e
	}
	accounts := make([]map[string]any, 0, len(allAccounts))
	for _, a := range allAccounts {
		if a["platform"] == platformSteam {
			accounts = append(accounts, a)
		}
	}
	for i, j := 0, len(accounts)-1; i < j; i, j = i+1, j-1 {
		accounts[i], accounts[j] = accounts[j], accounts[i]
	}
	primary, e := s.primary(ctx, false)
	if e != nil {
		return nil, e
	}
	stats := map[string]map[string]any{}
	for _, a := range accounts {
		sid := a["steamid"].(string)
		a["isPrimary"] = primary != "" && sid == primary
		a["ownedCount"] = 0
		a["valueFen"] = int64(0)
		a["freeCount"] = 0
		delete(a, "itemCount")
		stats[sid] = a
	}
	rows, e := s.pool.DB.QueryContext(ctx, `SELECT w.appid,w.steamid,CAST(w.added_at AS TEXT),g.name,g.name_en,g.header_image,g.release_date,p.cny_fen,p.original_price,p.discount_percent,
 p.cny_fen IS NULL AND COALESCE(p.price_status,'missing') NOT IN ('locked','blocked')
 AND COALESCE(p.steam_answer,'') NOT IN ('locked','no_options')
 AND COALESCE(g.type,'GAME') IN ('GAME','DLC') AND COALESCE(g.free_kind,'')!='f2p'
 AND g.removed_at IS NULL AND NOT EXISTS(SELECT 1 FROM catalog_removals cr WHERE cr.appid=w.appid)
 FROM wishlist_items w LEFT JOIN games g ON g.appid=w.appid
 LEFT JOIN game_current_prices p ON p.appid=w.appid AND p.region_code='CN'
 WHERE w.active=1 AND w.owned=1 ORDER BY w.appid,w.added_at IS NULL,w.added_at,w.steamid`)
	if e != nil {
		return nil, e
	}
	games := []map[string]any{}
	index := map[int64]map[string]any{}
	ids := []int64{}
	for rows.Next() {
		var id int64
		var sid string
		var at, name, en, image, date sql.NullString
		var price, original, discount sql.NullInt64
		var needsCnPrice bool
		if e = rows.Scan(&id, &sid, &at, &name, &en, &image, &date, &price, &original, &discount, &needsCnPrice); e != nil {
			rows.Close()
			return nil, e
		}
		g := index[id]
		if g == nil {
			g = map[string]any{"appid": id, "name": nullPoolString(name), "nameEn": nullPoolString(en), "headerImage": nullPoolString(image), "releaseDate": nullPoolString(date), "cnPriceFen": nullNumber(price), "needsCnPrice": needsCnPrice, "originalPriceFen": nullNumber(original), "discount": discount.Int64, "tags": []map[string]any{}, "owners": []map[string]any{}}
			index[id] = g
			games = append(games, g)
			ids = append(ids, id)
		}
		stamp, _ := poolISO(at)
		g["owners"] = append(g["owners"].([]map[string]any), map[string]any{"steamid": sid, "addedAt": stamp})
		if a := stats[sid]; a != nil {
			a["ownedCount"] = a["ownedCount"].(int) + 1
			if price.Valid {
				a["valueFen"] = a["valueFen"].(int64) + price.Int64
				if price.Int64 == 0 {
					a["freeCount"] = a["freeCount"].(int) + 1
				}
			}
		}
	}
	e = rows.Err()
	rows.Close()
	if e != nil {
		return nil, e
	}
	if len(ids) > 0 {
		rows, e = s.pool.DB.QueryContext(ctx, `SELECT gt.appid,gt.tagid,t.name_zh,t.name_en FROM game_tags gt JOIN tags t ON t.tagid=gt.tagid WHERE gt.appid IN(SELECT value FROM json_each(?)) AND (t.name_zh IS NOT NULL OR t.name_en IS NOT NULL) ORDER BY gt.appid,gt.weight DESC,gt.tagid`, poolJSON(ids))
		if e != nil {
			return nil, e
		}
		for rows.Next() {
			var id, tag int64
			var zh, en sql.NullString
			if e = rows.Scan(&id, &tag, &zh, &en); e != nil {
				rows.Close()
				return nil, e
			}
			g := index[id]
			g["tags"] = append(g["tags"].([]map[string]any), map[string]any{"tagid": tag, "name": nullPoolString(zh), "nameEn": nullPoolString(en)})
		}
		e = rows.Err()
		rows.Close()
		if e != nil {
			return nil, e
		}
	}
	slices.SortStableFunc(accounts, func(a, b map[string]any) int {
		if a["isPrimary"] != b["isPrimary"] {
			if a["isPrimary"].(bool) {
				return -1
			}
			return 1
		}
		return cmp.Compare(b["ownedCount"].(int), a["ownedCount"].(int))
	})
	return map[string]any{"accounts": accounts, "games": games, "generatedAt": s.now().Format("2006-01-02T15:04:05.000000")}, nil
}
func nullNumber(n sql.NullInt64) any {
	if n.Valid {
		return n.Int64
	}
	return nil
}
