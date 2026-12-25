package wishlist

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"holdexar/server-go/internal/store"
)

type membership struct {
	ID                              int64
	Added                           sql.NullString
	Priority                        *int64
	NewAt                           *string
	Active, Owned, Wished, Excluded bool
}

type accountSync struct {
	wish            []Wish
	owned           []OwnedGame
	source          string
	ownedError      error
	profile         map[string]any
	autoCrawl       bool
	requireWishlist bool
}

func wishlistAddedStamp(addedAt int64, fallback time.Time) (string, error) {
	at := fallback
	if addedAt != 0 {
		at = time.Unix(addedAt, 0).In(wishlistZone)
	}
	if at.Year() < 1 || at.Year() > 9999 {
		return "", fmt.Errorf("Steam 愿望单时间无效")
	}
	return trackedStamp(at), nil
}

func (s *Service) SyncAccount(parent context.Context, sid string, autoCrawl bool) (map[string]any, error) {
	return s.syncAccount(parent, sid, autoCrawl, false)
}
func (s *Service) syncAccount(parent context.Context, sid string, autoCrawl, reserved bool) (map[string]any, error) {
	ctx, done, e := s.work(parent)
	if e != nil {
		return nil, e
	}
	defer done()
	if !reserved {
		if !s.beginSync(sid) {
			return map[string]any{"steamid": sid, "inflight": true, "wishlistCount": 0, "ownedCount": 0, "added": 0, "addedOwned": 0, "active": 0, "newAppids": []int64{}, "newOwnedAppids": []int64{}, "newWishlistAppids": []int64{}}, nil
		}
		defer s.finishSync(sid)
	}
	before, e := s.tracked(ctx, s.pool.DB, sid)
	if e != nil {
		return nil, e
	}
	kinds := syncKinds(before.Kinds)
	data := accountSync{profile: map[string]any{}, autoCrawl: autoCrawl}
	if before.Platform == platformCommunity {
		if kinds["wishlist"] {
			res, e := s.syncCommunityAccount(ctx, before)
			if e != nil {
				return nil, e
			}
			data.wish = make([]Wish, 0, len(res.Items))
			for _, it := range res.Items {
				if it.AppID > 0 {
					data.wish = append(data.wish, Wish{AppID: it.AppID, AddedAt: it.AddedAt})
				}
			}
			if res.Nickname != "" {
				data.profile["persona_name"] = res.Nickname
			}
			if res.Avatar != "" {
				data.profile["avatar_url"] = res.Avatar
			}
		}
	} else {
		if kinds["wishlist"] {
			data.wish, e = s.opts.Steam.Wishlist(ctx, sid)
			if e != nil {
				return nil, e
			}
		}
		if kinds["owned"] {
			data.owned, data.source, data.ownedError = s.opts.Steam.Owned(ctx, sid)
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if s.opts.Persona != nil {
			if profile, e := s.opts.Persona(ctx, sid); e == nil {
				data.profile = profile
			}
		}
	}
	return s.saveAccountSync(ctx, before, data)
}

func (s *Service) syncVerifiedWishlist(ctx context.Context, before trackedRow, wishes []Wish) (map[string]any, error) {
	if wishes == nil {
		return nil, &InputError{"未能读取完整愿望单"}
	}
	return s.saveAccountSync(ctx, before, accountSync{wish: wishes, requireWishlist: true})
}

func (s *Service) saveAccountSync(ctx context.Context, before trackedRow, data accountSync) (map[string]any, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	sid := before.ID
	newIDs, newOwned, newWishlist := []int64{}, []int64{}, []int64{}
	wishCrawl, ownedCrawl := []int64{}, []int64{}
	activeCount := 0
	e := s.pool.Gate.WithWrite(ctx, store.PriorityBackground, func(conn *sql.Conn) error {
		current, e := s.tracked(ctx, conn, sid)
		if e != nil {
			return e
		}
		if current.Created != before.Created {
			return fmt.Errorf("%w: %s", ErrAccountMissing, sid)
		}
		latest := syncKinds(current.Kinds)
		wishSynced := data.wish != nil && latest["wishlist"]
		if data.requireWishlist && !wishSynced {
			return &InputError{"该账号的愿望单追踪已关闭"}
		}
		ownedSynced := data.owned != nil && latest["owned"] && data.ownedError == nil
		now := s.now()
		stamp := trackedStamp(now)
		rows, e := conn.QueryContext(ctx, `SELECT appid,CAST(added_at AS TEXT),active,owned,wishlisted,excluded,steam_priority,CAST(wishlist_new_at AS TEXT) FROM wishlist_items WHERE steamid=?`, sid)
		if e != nil {
			return e
		}
		items := map[int64]*membership{}
		for rows.Next() {
			row := &membership{}
			if e = rows.Scan(&row.ID, &row.Added, &row.Active, &row.Owned, &row.Wished, &row.Excluded, &row.Priority, &row.NewAt); e != nil {
				rows.Close()
				return e
			}
			items[row.ID] = row
		}
		e = rows.Err()
		rows.Close()
		if e != nil {
			return e
		}
		old := map[int64]bool{}
		for id := range items {
			old[id] = true
		}
		wishedIDs, ownedIDs := map[int64]bool{}, map[int64]bool{}
		if wishSynced {
			for _, entry := range data.wish {
				if entry.AppID <= 0 {
					return &InputError{"愿望单包含无效游戏"}
				}
				if wishedIDs[entry.AppID] {
					continue
				}
				wishedIDs[entry.AppID] = true
				row := items[entry.AppID]
				if row == nil {
					row = &membership{ID: entry.AppID}
					items[entry.AppID] = row
					newIDs = append(newIDs, entry.AppID)
				}
				if !row.Added.Valid || entry.AddedAt != 0 {
					added, e := wishlistAddedStamp(entry.AddedAt, now)
					if e != nil {
						return e
					}
					row.Added = sql.NullString{String: added, Valid: true}
				}
				if !row.Wished && current.WishlistSynced.Valid {
					row.NewAt = &stamp
					newWishlist = append(newWishlist, entry.AppID)
				}
				row.Priority = entry.Priority
				row.Wished = true
				if !row.Active && !row.Excluded {
					row.Active = true
				}
			}
		}
		if ownedSynced {
			for _, entry := range data.owned {
				ownedIDs[entry.AppID] = true
				row := items[entry.AppID]
				if !old[entry.AppID] {
					newOwned = append(newOwned, entry.AppID)
				}
				if row == nil {
					row = &membership{ID: entry.AppID, Added: sql.NullString{String: stamp, Valid: true}, Active: true}
					items[entry.AppID] = row
					newIDs = append(newIDs, entry.AppID)
				} else if !row.Active && !row.Excluded {
					row.Active = true
				}
			}
			for id, row := range items {
				row.Owned = ownedIDs[id]
			}
		}
		if wishSynced {
			for id, row := range items {
				if wishedIDs[id] {
					continue
				}
				row.Wished = false
				row.Priority, row.NewAt = nil, nil
				if !row.Owned {
					row.Active = false
				}
			}
		}
		ids := make([]int64, 0, len(items))
		for id := range items {
			ids = append(ids, id)
		}
		slices.Sort(ids)
		updates := make([][8]any, 0, len(ids))
		for _, id := range ids {
			row := items[id]
			var at any
			if row.Added.Valid {
				at = row.Added.String
			}
			updates = append(updates, [8]any{id, at, row.Active, row.Owned, row.Wished, row.Excluded, row.Priority, row.NewAt})
			if row.Active {
				activeCount++
			}
		}
		if len(updates) > 0 {
			raw, e := json.Marshal(updates)
			if e != nil {
				return e
			}
			_, e = conn.ExecContext(ctx, `INSERT INTO wishlist_items(steamid,appid,added_at,active,owned,wishlisted,excluded,steam_priority,wishlist_new_at,manual,manual_pool,board_pool)
 SELECT ?,CAST(json_extract(j.value,'$[0]') AS INTEGER),json_extract(j.value,'$[1]'),json_extract(j.value,'$[2]'),json_extract(j.value,'$[3]'),json_extract(j.value,'$[4]'),json_extract(j.value,'$[5]'),json_extract(j.value,'$[6]'),json_extract(j.value,'$[7]'),0,0,0 FROM json_each(?) j WHERE 1
 ON CONFLICT(steamid,appid) DO UPDATE SET added_at=excluded.added_at,active=excluded.active,owned=excluded.owned,wishlisted=excluded.wishlisted,steam_priority=excluded.steam_priority,wishlist_new_at=excluded.wishlist_new_at`, sid, string(raw))
			if e != nil {
				return e
			}
		}
		states, e := s.pool.Monitor.SyncGameSourcesTx(ctx, conn, ids)
		if e != nil {
			return e
		}
		for _, id := range newIDs {
			if states[id] == "active" {
				if items[id].Wished {
					wishCrawl = append(wishCrawl, id)
				} else if items[id].Owned {
					ownedCrawl = append(ownedCrawl, id)
				}
			}
		}
		name, avatar := text(data.profile["persona_name"]), s.accountAvatar(before.Platform, text(data.profile["avatar_url"]))
		_, e = conn.ExecContext(ctx, `UPDATE tracked_accounts SET last_sync_at=?,wishlist_synced_at=CASE WHEN ? THEN ? ELSE wishlist_synced_at END,persona_name=CASE WHEN ?!='' THEN ? ELSE persona_name END,avatar_url=CASE WHEN ?!='' THEN ? ELSE avatar_url END WHERE steamid=?`, stamp, wishSynced, stamp, name, name, avatar, avatar, sid)
		return e
	})
	if e != nil {
		return nil, e
	}
	var failure any
	var ownedSource any
	if data.ownedError != nil {
		failure = data.ownedError.Error()
		s.opts.Log("已购清单未更新，本次保留既有数据 │ SteamID=%s，原因=%v", sid, failure)
	} else if data.source != "" {
		ownedSource = data.source
	}
	result := map[string]any{"steamid": sid, "wishlistCount": len(data.wish), "ownedCount": len(data.owned), "ownedSource": ownedSource, "ownedError": failure, "added": len(newIDs), "addedOwned": len(newOwned), "active": activeCount, "newAppids": newIDs, "newOwnedAppids": newOwned, "newWishlistAppids": newWishlist}
	if data.autoCrawl && len(newIDs) > 0 {
		triggered := false
		if s.opts.Crawl != nil && (len(wishCrawl) > 0 || len(ownedCrawl) > 0) {
			triggered, e = s.startPrices(ctx, wishCrawl, ownedCrawl)
			if e != nil {
				s.opts.Log("账号数据已保存，首次价格更新尚未开始 │ SteamID=%s，原因=%v", sid, e)
			}
		}
		result["crawlTriggered"] = triggered
	}
	s.opts.Log("账户同步完成 │ SteamID=%s，愿望单=%d，已购=%d，新增=%d，愿望单新增=%d，活跃=%d", sid, len(data.wish), len(data.owned), len(newIDs), len(newWishlist), activeCount)
	return result, nil
}
