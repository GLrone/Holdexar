package games

import (
	"context"
	"database/sql"
	"net/http"

	"holdexar/server-go/internal/httpx"
	"holdexar/server-go/internal/monitoring"
	"holdexar/server-go/internal/store"
)

type WriteDeps struct {
	Gate     *store.WriteGate
	Monitor  *monitoring.Service
	StartJob func(ctx context.Context, scope string, ids []int64, kind string) (map[string]any, error)
	Log      func(string, ...any)
}

type Options struct {
	BoardGet        func(context.Context, string) ([]int64, error)
	HydrateBoard    func(context.Context, []int64) error
	Proxy           func(context.Context) (string, error)
	QuoteProxy      func(context.Context) (string, error)
	Writes          *WriteDeps
	MaintainDerived func(context.Context)
}

// Register 注册 games 域端点；两级子路径统一经通配路由分发并优先匹配 boards 字面段。
func Register(mux *http.ServeMux, db *sql.DB, backfill *HistoryBackfill, opts Options) {
	quoteProxy := opts.QuoteProxy
	if quoteProxy == nil {
		quoteProxy = opts.Proxy
	}
	h := &handler{db: db, backfill: backfill, boardGet: opts.BoardGet, hydrateBoard: opts.HydrateBoard, writes: opts.Writes,
		reviews: reviewSource{proxy: opts.Proxy}, cdk: newCDKFetcher(db, quoteProxy), maintainDerived: opts.MaintainDerived}
	mux.HandleFunc("GET /api/v1/games", h.handleList)
	mux.HandleFunc("POST /api/v1/games/import", h.handleImportReport)
	mux.HandleFunc("GET /api/v1/games/import/status", h.handleImportStatus)
	mux.HandleFunc("DELETE /api/v1/games/import", h.handleImportClear)
	mux.HandleFunc("GET /api/v1/games/wishlist-ranking", h.handleWishlistRanking)
	mux.HandleFunc("GET /api/v1/games/market", h.handleMarket)
	mux.HandleFunc("GET /api/v1/games/market/boards", h.handleMarketBoards)
	mux.HandleFunc("POST /api/v1/games/market/quotes", h.handleMarketQuotes)
	mux.HandleFunc("GET /api/v1/games/cover", h.handleCover)
	mux.HandleFunc("GET /api/v1/export/poster/lists", h.getPosterLists)
	mux.HandleFunc("PUT /api/v1/export/poster/lists", h.writePosterList)
	mux.HandleFunc("DELETE /api/v1/export/poster/lists", h.writePosterList)
	mux.HandleFunc("POST /api/v1/export/poster/items", h.postPosterItems)
	mux.HandleFunc("GET /api/v1/games/top100", h.handleTop100)
	mux.HandleFunc("GET /api/v1/games/tags", h.handleTags)
	mux.HandleFunc("GET /api/v1/games/search", h.handleCatalogSearch)
	mux.HandleFunc("POST /api/v1/games/discount-patterns", h.discountPatterns)
	mux.HandleFunc("POST /api/v1/games/personal", h.personalGames)
	mux.HandleFunc("PUT /api/v1/games/{appid}/note", h.saveNote)
	mux.HandleFunc("GET /api/v1/games/{appid}/aliases", h.handleAliases)
	mux.HandleFunc("PUT /api/v1/games/{appid}/aliases", h.handleAliases)
	mux.HandleFunc("GET /api/v1/games/{appid}", h.handleDetail)
	mux.HandleFunc("GET /api/v1/games/{appid}/{action}", h.handleGameSubresource)
	mux.HandleFunc("POST /api/v1/games/price-context-batch", h.handlePriceContextBatch)
	mux.HandleFunc("POST /api/v1/games/remove", h.handleRemove)
	mux.HandleFunc("POST /api/v1/games/restore", h.handleRestore)
	mux.HandleFunc("POST /api/v1/games/{appid}/{action}", h.handleGameSubresourcePost)
	mux.HandleFunc("POST /api/v1/games/{appid}/history/backfill", h.handleBackfill)
}

func (h *handler) handleGameSubresource(w http.ResponseWriter, r *http.Request) {
	appid := r.PathValue("appid")
	action := r.PathValue("action")
	if appid == "boards" {
		h.handleBoard(w, r, action)
		return
	}
	switch action {
	case "history":
		h.handleHistory(w, r)
	case "price-context":
		h.handlePriceContext(w, r)
	case "versions":
		h.handleVersions(w, r)
	case "bundles":
		h.handleBundles(w, r)
	case "cdk":
		h.handleCDK(w, r)
	case "reviews":
		h.handleReviews(w, r)
	case "buying-info":
		h.handleBuyingInfo(w, r)
	case "series":
		h.handleSeries(w, r)
	default:
		http.NotFound(w, r)
	}
}

func (h *handler) handleGameSubresourcePost(w http.ResponseWriter, r *http.Request) {
	switch r.PathValue("action") {
	case "retry-removed":
		h.handleRetryRemoved(w, r)
	default:
		http.NotFound(w, r)
	}
}

type handler struct {
	db              *sql.DB
	backfill        *HistoryBackfill
	boardGet        func(context.Context, string) ([]int64, error)
	hydrateBoard    func(context.Context, []int64) error
	writes          *WriteDeps
	cdk             *cdkFetcher
	reviews         reviewSource
	maintainDerived func(context.Context)
}

func (h *handler) handleList(w http.ResponseWriter, r *http.Request) {
	if h.maintainDerived != nil {
		h.maintainDerived(r.Context())
	}
	p, detail := parseListParams(r)
	if detail != "" {
		httpx.WriteValidationError(w, detail)
		return
	}
	if p.board != "" {
		if h.boardGet == nil {
			writeJSON(w, http.StatusServiceUnavailable, detailNull())
			return
		}
		ids, err := h.boardGet(r.Context(), p.board)
		if err != nil || len(ids) == 0 {
			writeJSON(w, http.StatusBadGateway, map[string]any{"detail": "FETCH_FAILED"})
			return
		}
		p.orderedIDs = ids
	}
	resp, err := h.listGames(r.Context(), p)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, detailNull())
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (h *handler) handleDetail(w http.ResponseWriter, r *http.Request) {
	appid, err := parseAppID(r.PathValue("appid"))
	if err != nil {
		writeBadAppID(w)
		return
	}
	d, err := h.gameDetail(r.Context(), appid)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, detailNull())
		return
	}
	if d == nil {
		writeJSON(w, http.StatusNotFound, map[string]any{"detail": "游戏不存在"})
		return
	}
	writeJSON(w, http.StatusOK, d)
}

func writeBadAppID(w http.ResponseWriter) {
	httpx.WriteValidationError(w, "参数 appid 必须为整数")
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	httpx.WriteJSON(w, status, payload)
}

func detailNull() map[string]any {
	return httpx.DetailNull()
}
