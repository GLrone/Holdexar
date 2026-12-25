package wishlist

import (
	"context"
	"database/sql"
	"net/http"

	"holdexar/server-go/internal/store"
	"holdexar/server-go/internal/timeutil"
)

type accountWish struct {
	AppID    int64   `json:"appid"`
	Priority *int64  `json:"priority"`
	AddedAt  *string `json:"addedAt"`
	NewAt    *string `json:"newAt"`
	Owned    bool    `json:"owned"`
	Active   bool    `json:"active"`
}

type accountWishlistView struct {
	SteamID     string        `json:"steamid"`
	SyncedAt    *string       `json:"syncedAt"`
	Total       int           `json:"total"`
	NewCount    int           `json:"newCount"`
	OwnedAppIDs []int64       `json:"ownedAppids"`
	Items       []accountWish `json:"items"`
}

func (s *Service) accountWishlist(ctx context.Context, sid string) (accountWishlistView, error) {
	view := accountWishlistView{Items: []accountWish{}, OwnedAppIDs: []int64{}}
	rows, err := s.pool.DB.QueryContext(ctx, `SELECT a.steamid,replace(a.wishlist_synced_at,' ','T'),
 COALESCE(w.appid,0),w.steam_priority,replace(w.added_at,' ','T'),replace(w.wishlist_new_at,' ','T'),
 COALESCE(w.owned,0),COALESCE(w.active,0),COALESCE(w.wishlisted,0)
 FROM tracked_accounts a LEFT JOIN wishlist_items w ON w.steamid=a.steamid AND (w.wishlisted=1 OR w.owned=1)
 WHERE a.steamid=? ORDER BY CASE WHEN w.steam_priority>0 THEN w.steam_priority END ASC NULLS LAST,
 w.added_at DESC,w.appid`, sid)
	if err != nil {
		return view, err
	}
	defer rows.Close()
	for rows.Next() {
		var item accountWish
		var wishlisted bool
		if err = rows.Scan(&view.SteamID, &view.SyncedAt, &item.AppID, &item.Priority, &item.AddedAt, &item.NewAt, &item.Owned, &item.Active, &wishlisted); err != nil {
			return view, err
		}
		if item.Owned {
			view.OwnedAppIDs = append(view.OwnedAppIDs, item.AppID)
		}
		if wishlisted && item.AppID != 0 {
			view.Items = append(view.Items, item)
			if item.NewAt != nil {
				view.NewCount++
			}
		}
	}
	if err = rows.Err(); err != nil {
		return view, err
	}
	if view.SteamID == "" {
		return view, ErrAccountMissing
	}
	view.Total = len(view.Items)
	return view, nil
}

func (s *Service) markWishlistRead(ctx context.Context, sid, through string) (int64, error) {
	cutoff, ok := timeutil.ParseStored(through)
	if !ok {
		return 0, &InputError{"请刷新愿望单后重试"}
	}
	var marked int64
	err := s.pool.Gate.WithWrite(ctx, store.PriorityInteractive, func(conn *sql.Conn) error {
		if _, err := s.tracked(ctx, conn, sid); err != nil {
			return err
		}
		result, err := conn.ExecContext(ctx, `UPDATE wishlist_items SET wishlist_new_at=NULL
 WHERE steamid=? AND wishlisted=1 AND wishlist_new_at<=?`, sid, trackedStamp(cutoff))
		if err != nil {
			return err
		}
		marked, err = result.RowsAffected()
		return err
	})
	return marked, err
}

func (s *Service) registerAccountWishlist(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/accounts/{steamid}/wishlist", func(w http.ResponseWriter, r *http.Request) {
		view, err := s.accountWishlist(r.Context(), r.PathValue("steamid"))
		trackingReply(w, view, err, 404)
	})
	mux.HandleFunc("POST /api/v1/accounts/{steamid}/wishlist/read", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Through string `json:"through"`
		}
		if !trackingBody(w, r, &body) {
			return
		}
		marked, err := s.markWishlistRead(r.Context(), r.PathValue("steamid"), body.Through)
		trackingReply(w, map[string]int64{"marked": marked}, err, 404)
	})
}
