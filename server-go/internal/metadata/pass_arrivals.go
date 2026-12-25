package metadata

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"holdexar/server-go/internal/derived"
	"holdexar/server-go/internal/store"
	"holdexar/server-go/internal/timeutil"
)

const (
	passProducts   = "https://catalog.gamepass.com/products?market=US&language=en-US&hydration=MobileDetailsForPC"
	passProductsCN = "https://catalog.gamepass.com/products?market=US&language=zh-CN&hydration=MobileDetailsForPC"
	recentDays     = 90
)

type arrivingGame struct {
	ProductID, Name, NameCN, Cover, StartsAt, Kind string
	AppID                                          int64
}

type passProduct struct {
	ProductTitle, ProductType, PCComingSoonDate string
	AllowedPlatforms                            []string
	ImageHero, ImagePoster, ImageTile           struct{ URI string }
}

func (g *GamePass) passDetails(ctx context.Context, ids []string, chinese bool) (map[string]passProduct, error) {
	address := passProducts
	if chinese {
		address = passProductsCN
	}
	body, err := json.Marshal(map[string][]string{"Products": ids})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, address, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	raw, err := g.read(req)
	if err != nil {
		return nil, err
	}
	var data struct{ Products map[string]passProduct }
	if json.Unmarshal(raw, &data) != nil || data.Products == nil {
		return nil, errors.New("未取得 PC 入库资料")
	}
	return data.Products, nil
}

func (p passProduct) arrival(id, kind, cn string, now time.Time) (arrivingGame, error) {
	var item arrivingGame
	if p.ProductType == "" || strings.TrimSpace(p.ProductTitle) == "" || p.ProductType == "Game" && len(p.AllowedPlatforms) == 0 {
		return item, errors.New("PC 入库商品资料不完整")
	}
	if p.ProductType != "Game" || !slices.Contains(p.AllowedPlatforms, "Windows.Desktop") {
		return item, nil
	}
	// 订阅生效时间独立于商店发售日和当前促销授权窗口。
	when, err := time.Parse(time.RFC3339, p.PCComingSoonDate)
	if p.PCComingSoonDate != "" && err != nil {
		return item, errors.New("PC 入库时刻无效")
	}
	if !when.IsZero() && when.Year() < 9998 {
		if kind == "both" {
			kind = "recent"
			if when.After(now) {
				kind = "upcoming"
			}
		}
		if kind == "recent" && (when.After(now) || when.Before(now.AddDate(0, 0, -recentDays))) || kind == "upcoming" && !when.After(now) {
			return item, nil
		}
		item.StartsAt = when.UTC().Format(time.RFC3339)
	}
	if kind == "both" {
		return item, errors.New("PC 入库目录状态冲突")
	}
	item.ProductID, item.Kind = id, kind
	item.Name = strings.TrimSpace(strings.TrimSuffix(p.ProductTitle, " (Game Preview)"))
	cn = strings.TrimSpace(strings.TrimSuffix(cn, " (游戏预览版)"))
	if derived.HasChineseName(cn, "") {
		item.NameCN = cn
	}
	for _, img := range []string{p.ImageHero.URI, p.ImagePoster.URI, p.ImageTile.URI} {
		if strings.HasPrefix(img, "https://store-images.s-microsoft.com/image/") {
			item.Cover = img
			if !strings.Contains(img, "?") {
				item.Cover += "?w=320"
			}
			break
		}
	}
	return item, nil
}

func (g *GamePass) refreshArrivals(ctx context.Context, now time.Time) (int, int, error) {
	var recent, upcoming []string
	var wg sync.WaitGroup
	var errRecent, errUpcoming error
	wg.Go(func() { recent, errRecent = g.listIDs(ctx, recentIndex, recentList, "Recently added") })
	wg.Go(func() { upcoming, errUpcoming = g.listIDs(ctx, upcomingIndex, upcomingList, "Coming to Game Pass") })
	wg.Wait()
	if err := errors.Join(errRecent, errUpcoming); err != nil {
		return 0, 0, err
	}
	ids := slices.Clone(recent)
	kinds := make(map[string]string)
	for _, id := range recent {
		kinds[id] = "recent"
	}
	for _, id := range upcoming {
		if kinds[id] == "" {
			kinds[id] = "upcoming"
			ids = append(ids, id)
		} else {
			kinds[id] = "both"
		}
	}
	items := make([]arrivingGame, 0, len(ids))
	for batch := range slices.Chunk(ids, 100) {
		var cn map[string]passProduct
		wg.Go(func() { cn, _ = g.passDetails(ctx, batch, true) })
		en, err := g.passDetails(ctx, batch, false)
		wg.Wait()
		if err != nil {
			return 0, 0, err
		}
		for _, id := range batch {
			item, err := en[id].arrival(id, kinds[id], cn[id].ProductTitle, now)
			if err != nil {
				return 0, 0, err
			}
			if item.ProductID != "" {
				items = append(items, item)
			}
		}
	}
	if err := g.matchArrivals(ctx, items); err != nil {
		return 0, 0, err
	}
	counts := map[string]int{}
	for _, item := range items {
		counts[item.Kind]++
	}
	return counts["recent"], counts["upcoming"], g.saveArrivals(ctx, items, now)
}

func (g *GamePass) saveArrivals(ctx context.Context, items []arrivingGame, now time.Time) error {
	raw, err := json.Marshal(items)
	if err != nil {
		return err
	}
	return g.Gate.WithWrite(ctx, store.PriorityBackground, func(conn *sql.Conn) error {
		_, err := conn.ExecContext(ctx, `DELETE FROM game_pass_arrivals WHERE region='US' AND platform='PC'
  AND NOT EXISTS (SELECT 1 FROM json_each(?) WHERE value->>'ProductID'=product_id AND nullif(value->>'AppID',0) IS appid)`, string(raw))
		if err != nil {
			return err
		}
		_, err = conn.ExecContext(ctx, `INSERT INTO game_pass_arrivals(product_id,appid,region,platform,source_title,source_title_cn,cover_url,starts_at,kind,observed_at)
 SELECT value->>'ProductID',nullif(value->>'AppID',0),'US','PC',value->>'Name',value->>'NameCN',value->>'Cover',value->>'StartsAt',value->>'Kind',?
 FROM json_each(?) WHERE true
 ON CONFLICT(product_id,region,platform) DO UPDATE SET
 source_title=excluded.source_title,source_title_cn=coalesce(nullif(excluded.source_title_cn,''),source_title_cn),
 cover_url=coalesce(nullif(excluded.cover_url,''),cover_url),starts_at=excluded.starts_at,kind=excluded.kind,
 observed_at=CASE WHEN excluded.starts_at=starts_at AND excluded.kind=kind THEN observed_at ELSE excluded.observed_at END`, timeutil.FormatMicro(now), string(raw))
		return err
	})
}

// 三处读取均以官方清单确认状态，过时的预告不自行转成已入库。
const PassArrivalsSQL = `(SELECT * FROM game_pass_arrivals WHERE region='US' AND platform='PC' AND
 (starts_at='' OR (kind='recent' AND starts_at BETWEEN ? AND ?) OR (kind='upcoming' AND starts_at>?)))`

func PassRecentSince(now time.Time) string {
	return now.AddDate(0, 0, -recentDays).UTC().Format(time.RFC3339)
}

func (g *GamePass) listArrivals(ctx context.Context, now time.Time) (map[string][]map[string]any, error) {
	rows, err := g.DB.QueryContext(ctx, `SELECT coalesce(a.appid,0),g.appid IS NOT NULL,
 coalesce(nullif(g.name_cn,''),nullif(a.source_title_cn,''),nullif(g.name,''),a.source_title),
 coalesce(nullif(g.name_en,''),a.source_title),coalesce(nullif(g.header_image,''),a.cover_url),a.starts_at,a.kind
 FROM `+PassArrivalsSQL+` a LEFT JOIN games g USING(appid)
 ORDER BY a.starts_at='',CASE WHEN a.kind='recent' THEN a.starts_at END DESC,a.starts_at,a.source_title`,
		PassRecentSince(now), now.UTC().Format(time.RFC3339), now.UTC().Format(time.RFC3339))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	groups := map[string][]map[string]any{"recent": {}, "upcoming": {}}
	for rows.Next() {
		var id int64
		var local bool
		var name, en, cover, startsAt, kind string
		if err := rows.Scan(&id, &local, &name, &en, &cover, &startsAt, &kind); err != nil {
			return nil, err
		}
		groups[kind] = append(groups[kind], map[string]any{"appid": id, "hasLocal": local, "name": name, "nameEn": en, "headerImage": cover, "startsAt": startsAt, "sourceUrl": CatalogURL})
	}
	return groups, rows.Err()
}
