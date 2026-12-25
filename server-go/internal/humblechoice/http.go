package humblechoice

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	"holdexar/server-go/internal/httpx"
	"holdexar/server-go/internal/sched"
)

type game struct {
	RetailCurrency   string `json:"retailCurrency,omitempty"`
	labels           string
	AppID            int64   `json:"appid"`
	Name             string  `json:"name"`
	HeaderImage      *string `json:"headerImage"`
	PriceFen         *int64  `json:"priceFen"`
	OriginalPriceFen *int64  `json:"originalPriceFen"`
	Discount         int     `json:"discount"`
	LowestCnyFen     *int64  `json:"lowestCnyFen"`
	Platform         string  `json:"platform,omitempty"`
}

func (s *Service) Offers(ctx context.Context) (map[string]any, error) {
	previous, err := s.state(ctx)
	if err != nil {
		return nil, err
	}
	label := monthLabel(month{Machine: previous.Machine, Product: previous.Product})
	if previous.Machine == "" {
		now := s.opts.Now().In(sched.DefaultLoc)
		label = fmt.Sprintf("HB慈善包%02d年%d月包", now.Year()%100, now.Month())
	}
	condition, arg := "g.is_hb=1 AND instr(g.hb_data,?)>0", label
	if previous.SteamAppIDs != nil {
		ids, err := json.Marshal(previous.SteamAppIDs)
		if err != nil {
			return nil, err
		}
		condition, arg = "g.appid IN (SELECT value FROM json_each(?))", string(ids)
	}
	games, err := s.readGames(ctx, condition, arg)
	if err != nil {
		return nil, err
	}
	games = withOtherPlatforms(games, previous)
	if len(games) == 0 {
		return map[string]any{"source": "hb-offers", "ok": false, "error": "当月包尚未入库（等待每日抓取或手动触发 /metadata/hb/refresh）"}, nil
	}
	return map[string]any{
		"source": "hb-offers", "ok": true, "machineName": optionalText(previous.Machine), "productName": optionalText(previous.Product),
		"label": label, "monthUrl": monthURL(previous.Machine), "skipUrl": "https://www.humblebundle.com/user/skip-month",
		"settingsUrl": "https://www.humblebundle.com/user/settings", "games": games,
	}, nil
}

func (s *Service) readGames(ctx context.Context, condition string, args ...any) ([]game, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT coalesce(g.hb_data,''),g.appid,coalesce(nullif(g.name,''),cast(g.appid AS TEXT)),g.header_image,
		p.price,p.original_price,coalesce(p.discount_percent,0),g.min_cny_fen FROM games g
		LEFT JOIN game_current_prices p ON p.appid=g.appid AND p.region_code='CN' AND p.price_status='ok'
		WHERE `+condition+` ORDER BY coalesce(g.review_count,0) DESC,g.appid`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	games := []game{}
	for rows.Next() {
		var g game
		if err := rows.Scan(&g.labels, &g.AppID, &g.Name, &g.HeaderImage, &g.PriceFen, &g.OriginalPriceFen, &g.Discount, &g.LowestCnyFen); err != nil {
			return nil, err
		}
		games = append(games, g)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return games, nil
}

func withOtherPlatforms(games []game, previous state) []game {
	// 非 Steam 平台与尚未匹配的 Steam 条目均以 appid=0 兜底展示，避免月包刚更新时缺卡。
	for _, pg := range previous.PlatformGames {
		games = append(games, game{
			AppID: 0, Name: pg.Title, Platform: pg.Platform,
			HeaderImage: optionalText(pg.Thumbnail), OriginalPriceFen: pg.RetailFen, RetailCurrency: pg.RetailCurrency,
		})
	}
	for _, pg := range previous.UnresolvedGames {
		games = append(games, game{
			AppID: 0, Name: pg.Title, Platform: "steam",
			HeaderImage: optionalText(pg.Thumbnail), OriginalPriceFen: pg.RetailFen, RetailCurrency: pg.RetailCurrency,
		})
	}
	return games
}

func optionalText(text string) *string {
	if text == "" {
		return nil
	}
	return &text
}

func (s *Service) Register(mux *http.ServeMux) {
	s.registerStore(mux)
	mux.HandleFunc("GET /api/v1/metadata/hb/history", s.historyHTTP)
	mux.HandleFunc("POST /api/v1/metadata/hb/history/refresh", s.historyHTTP)
	mux.HandleFunc("GET /api/v1/metadata/hb/offers", func(w http.ResponseWriter, r *http.Request) {
		result, err := s.Offers(r.Context())
		s.respond(w, result, err)
	})
	mux.HandleFunc("POST /api/v1/metadata/hb/refresh", func(w http.ResponseWriter, r *http.Request) {
		if s.opts.AutoHistory {
			s.StartHistorySync()
		}
		result, err := s.Run(r.Context(), true)
		s.respond(w, result, err)
	})
}

func (s *Service) respond(w http.ResponseWriter, result map[string]any, err error) {
	if err != nil {
		s.opts.Log("Humble Choice 请求未完成：%v", err)
		httpx.WriteJSON(w, http.StatusInternalServerError, map[string]any{"detail": "暂时无法更新 Humble Choice"})
		return
	}
	httpx.WriteJSON(w, http.StatusOK, result)
}
