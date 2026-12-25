package games

import (
	"net/http"
	"strings"

	"holdexar/server-go/internal/httpx"
	"holdexar/server-go/internal/wishlist"
)

type wishlistRankItem struct {
	AppID       int64    `json:"appid"`
	Name        string   `json:"name"`
	NameEn      string   `json:"nameEn"`
	Price       *int64   `json:"price"`
	Discount    *int64   `json:"discount"`
	Reviews     *int64   `json:"reviews"`
	Rating      *pyFloat `json:"rating"`
	ReleaseDate *string  `json:"releaseDate"`
	Unreleased  bool     `json:"unreleased"`
	DiffFen     *int64   `json:"diffFen"`
	BoardRank   *int64   `json:"boardRank"`
}

func (h *handler) handleWishlistRanking(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	ctx := r.Context()
	q := r.URL.Query()
	sid := strings.TrimSpace(q.Get("steamid"))
	if sid == "" {
		httpx.WriteValidationError(w, "请选择要查看的账号")
		return
	}
	sort := q.Get("sort")
	order := buildOrderBy(sort, false)
	rank, join := "NULL", ""
	args := []any{sid}
	if q.Get("followStore") == "true" && sort != "top100" {
		prefix, values, err := wishlist.OrderPrefixFor(ctx, h.db, false)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, detailNull())
			return
		}
		if prefix != "" {
			order = prefix + ", " + order
			args = append(args, values...)
		}
	}
	switch sort {
	case "new2026":
		order = "COALESCE(g.release_date LIKE '2026%',0) DESC, " + order
	case "top100":
		if h.boardGet == nil {
			writeJSON(w, http.StatusServiceUnavailable, detailNull())
			return
		}
		ids, err := h.boardGet(ctx, "topsellers")
		if err != nil || len(ids) == 0 {
			writeJSON(w, http.StatusBadGateway, map[string]any{"detail": "FETCH_FAILED"})
			return
		}
		rank = "board.pos + 1"
		join = " LEFT JOIN (SELECT value AS appid, MIN(key) AS pos FROM json_each(?) GROUP BY value) board ON board.appid = wi.appid"
		args = []any{catalogJSON(ids[:min(100, len(ids))]), sid}
		order = "board.pos IS NULL, " + order + ", " + buildOrderBy("default", false)
	}
	if h.maintainDerived != nil {
		h.maintainDerived(ctx)
	}
	// 从追踪账号出发，区分空愿望单和已移除的账号。
	rows, err := h.db.QueryContext(ctx, `SELECT COALESCE(wi.appid,0), COALESCE(NULLIF(g.name_cn,''),g.name,''), COALESCE(g.name_en,''),
		cp1.price, cp1.discount_percent, g.review_count, g.positive_rate, NULLIF(g.release_date,''),
		COALESCE(g.type='COMING_SOON',0), g.diff_fen, `+rank+`
		FROM tracked_accounts a
		LEFT JOIN wishlist_items wi ON wi.steamid=a.steamid AND wi.wishlisted=1
		LEFT JOIN games g ON g.appid=wi.appid LEFT`+CurrentCNJoin+join+`
		WHERE a.steamid=? ORDER BY `+order+", wi.appid DESC", args...)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, detailNull())
		return
	}
	defer rows.Close()
	items := []wishlistRankItem{}
	known := false
	for rows.Next() {
		known = true
		var item wishlistRankItem
		var rate *int64
		if err := rows.Scan(&item.AppID, &item.Name, &item.NameEn, &item.Price, &item.Discount, &item.Reviews,
			&rate, &item.ReleaseDate, &item.Unreleased, &item.DiffFen, &item.BoardRank); err != nil {
			writeJSON(w, http.StatusInternalServerError, detailNull())
			return
		}
		if item.AppID > 0 {
			item.Rating = rateRatio(rate)
			items = append(items, item)
		}
	}
	if rows.Err() != nil {
		writeJSON(w, http.StatusInternalServerError, detailNull())
		return
	}
	if !known {
		httpx.WriteError(w, http.StatusNotFound, "未找到所选账号")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}
