//go:build !windows

package settings

import (
	"net/http"

	"holdexar/server-go/internal/httpx"
)

func registerSteamLocalRoutes(mux *http.ServeMux, _ *handler) {
	mux.HandleFunc("GET /api/v1/settings/steam-local-accounts", func(w http.ResponseWriter, _ *http.Request) {
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"accounts": []any{}})
	})
	mux.HandleFunc("POST /api/v1/settings/steam-local-accounts/import", func(w http.ResponseWriter, r *http.Request) {
		if _, err := decodeSteamIDImport(w, r); err != nil {
			httpx.WriteValidationError(w, err.Error())
			return
		}
		httpx.WriteJSON(w, http.StatusNotFound, map[string]any{"detail": "本机 Steam 账号记录已不可用"})
	})
}
