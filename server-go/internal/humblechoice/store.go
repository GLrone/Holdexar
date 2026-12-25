package humblechoice

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"holdexar/server-go/internal/httpx"
	"holdexar/server-go/internal/settings"
	"holdexar/server-go/internal/store"
)

type storefront struct {
	*Service
	name, source, key string
	slot              chan struct{}
	fetch             func(context.Context, string, time.Time, storeSnapshot) (storeSnapshot, error)
}

func (s *Service) initStores() {
	s.stores = map[string]*storefront{
		"hb":        {Service: s, name: "Humble", source: "hb_choice", fetch: s.humbleStore},
		"fanatical": {Service: s, name: "Fanatical", source: "fanatical", fetch: s.fanatical},
		"gmg":       {Service: s, name: "Green Man Gaming", source: "gmg", fetch: s.gmg},
	}
	for id, shop := range s.stores {
		shop.key = id + "_store.bundles"
		shop.slot = make(chan struct{}, 1)
	}
}

type storeGame struct {
	SavedMembers   bool        `json:"savedMembers,omitempty"`
	FreeStarter    bool        `json:"freeStarter,omitempty"`
	EditionUnknown bool        `json:"editionUnknown,omitempty"`
	ProductID      string      `json:"productId,omitempty"`
	SteamTitle     string      `json:"steamTitle,omitempty"`
	ProductURL     string      `json:"productUrl,omitempty"`
	Members        []storeGame `json:"members,omitempty"`
	Collection     bool        `json:"collection,omitempty"`
	Title          string      `json:"title"`
	Image          string      `json:"image"`
	Platform       string      `json:"platform"`
	AppID          *int64      `json:"appid"`
	Catalogued     bool        `json:"catalogued,omitempty"`
}

type storeTier struct {
	Pick     int                `json:"pick,omitempty"`
	Prices   map[string]float64 `json:"prices,omitempty"`
	Price    float64            `json:"price"`
	Currency string             `json:"currency"`
	Games    []storeGame        `json:"games"`
}

type storeBundle struct {
	Slug      string      `json:"slug"`
	Title     string      `json:"title"`
	URL       string      `json:"url"`
	Image     string      `json:"image"`
	StartsAt  string      `json:"startsAt"`
	EndsAt    string      `json:"endsAt"`
	Sold      *int64      `json:"sold"`
	Seen      bool        `json:"seen"`
	UpdatedAt string      `json:"updatedAt"`
	Tiers     []storeTier `json:"tiers"`
}

type storeSnapshot struct {
	RefreshFailed bool          `json:"refreshFailed,omitempty"`
	Removed       []string      `json:"-"`
	Items         []storeBundle `json:"items"`
	UpdatedAt     string        `json:"updatedAt"`
	Failed        []string      `json:"failed"`
}

func (s *storefront) readStore(ctx context.Context, db interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}) (storeSnapshot, error) {
	snapshot := storeSnapshot{Items: []storeBundle{}, Failed: []string{}}
	var raw string
	err := db.QueryRowContext(ctx, "SELECT value_json FROM app_settings WHERE key=?", s.key).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return snapshot, nil
	}
	if err != nil {
		return snapshot, err
	}
	err = json.Unmarshal([]byte(raw), &snapshot)
	return snapshot, err
}

func (b storeBundle) active(now time.Time) bool {
	start, _ := time.Parse(time.RFC3339, b.StartsAt)
	end, _ := time.Parse(time.RFC3339, b.EndsAt)
	return !start.After(now) && (b.EndsAt == "" || end.After(now))
}

func (catalog storeSnapshot) games(visit func(*storeGame)) {
	for _, b := range catalog.Items {
		for _, tier := range b.Tiers {
			for i := range tier.Games {
				game := &tier.Games[i]
				if game.Collection || len(game.Members) > 0 {
					for j := range game.Members {
						visit(&game.Members[j])
					}
				} else {
					visit(game)
				}
			}
		}
	}
}

func (catalog storeSnapshot) ids() []int64 {
	var ids []int64
	seen := map[int64]bool{}
	catalog.games(func(g *storeGame) {
		if g.AppID != nil && !seen[*g.AppID] {
			seen[*g.AppID] = true
			ids = append(ids, *g.AppID)
		}
	})
	return ids
}

type storeTitle struct{ en, cn string }

func (s *Service) storeTitles(ctx context.Context, ids []int64) (map[int64]storeTitle, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	raw, _ := json.Marshal(ids)
	rows, err := s.db.QueryContext(ctx, `SELECT appid, COALESCE(NULLIF(name_en, ''),name), COALESCE(NULLIF(name_cn, ''),name)
		FROM games WHERE appid IN (SELECT value FROM json_each(?))`, string(raw))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	available := map[int64]storeTitle{}
	for rows.Next() {
		var id int64
		var name storeTitle
		if err := rows.Scan(&id, &name.en, &name.cn); err != nil {
			return nil, err
		}
		available[id] = name
	}
	return available, rows.Err()
}

func (s *Service) markCatalogued(ctx context.Context, catalog storeSnapshot) error {
	available, err := s.storeTitles(ctx, catalog.ids())
	if err != nil {
		return err
	}
	catalog.games(func(g *storeGame) {
		if g.AppID != nil {
			name, ok := available[*g.AppID]
			g.Catalogued = ok
			var titles []string
			if name.cn != "" && !strings.EqualFold(name.cn, g.Title) && !strings.EqualFold(name.cn, name.en) {
				titles = append(titles, name.cn)
			}
			if name.en != "" && !strings.EqualFold(name.en, g.Title) {
				titles = append(titles, name.en)
			}
			g.SteamTitle = strings.Join(titles, " · ")
			g.EditionUnknown = !g.FreeStarter && differentEdition(g.Title, name.en)
		}
	})
	return nil
}

func (s *storefront) storeResponse(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	busy := len(s.slot) > 0
	catalog, err := s.readStore(ctx, s.db)
	var automatic bool
	if err == nil {
		automatic, err = settings.ContentEnabled(ctx, s.db, s.source)
	}
	if err == nil && automatic && s.source == "hb_choice" {
		automatic, err = s.moduleEnabled(ctx)
	}
	if err == nil {
		now := s.opts.Now()
		catalog.Items = slices.DeleteFunc(catalog.Items, func(b storeBundle) bool { return !b.active(now) })
		err = s.markCatalogued(ctx, catalog)
	}
	if err != nil {
		s.respond(w, nil, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, struct {
		storeSnapshot
		Busy      bool `json:"busy"`
		Automatic bool `json:"automatic"`
	}{catalog, busy, automatic})
}

func (s *Service) registerStore(mux *http.ServeMux) {
	for id, shop := range s.stores {
		shop.register(mux, "/api/v1/metadata/"+id+"/bundles")
	}
}

func (s *storefront) register(mux *http.ServeMux, path string) {
	mux.HandleFunc("GET "+path, s.storeResponse)
	mux.HandleFunc("POST "+path+"/refresh", s.refreshStoreHTTP)
	mux.HandleFunc("POST "+path+"/{slug}/refresh", s.refreshStoreHTTP)
	mux.HandleFunc("POST "+path+"/{slug}/seen", func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		slug := r.PathValue("slug")
		err := s.gate.WithWrite(ctx, store.PriorityInteractive, func(conn *sql.Conn) error {
			catalog, err := s.readStore(ctx, conn)
			if err != nil {
				return err
			}
			for i, item := range catalog.Items {
				if item.Slug != slug {
					continue
				}
				if item.Seen {
					return nil
				}
				catalog.Items[i].Seen = true
				return settings.WriteValue(ctx, conn, s.key, catalog)
			}
			return sql.ErrNoRows
		})
		if errors.Is(err, sql.ErrNoRows) {
			http.NotFound(w, r)
			return
		}
		if err != nil {
			s.respond(w, nil, err)
			return
		}
		s.storeResponse(w, r)
	})
}
