package humblechoice

import (
	"context"
	"encoding/json"
	"html"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"holdexar/server-go/internal/storebrowse"
)

const fanBase = "https://www.fanatical.com"

type fanProduct struct {
	ProductID                            string `json:"product_id"`
	Name, Slug, Cover, Type, SteamIDType string
	SteamID                              json.RawMessage
	DRM                                  []string
}

type fanOffer struct {
	ProductID               string `json:"product_id"`
	Name, Slug, Cover, Type string
	Display                 string `json:"display_type"`
	Mystery                 bool
	Start                   int64                   `json:"available_valid_from"`
	End                     int64                   `json:"available_valid_until"`
	Covers                  []struct{ Slug string } `json:"bundle_covers"`
	Tiers                   []struct {
		DisplayTotal int
		Price        map[string]float64
		Products     []fanProduct
	} `json:"bundle_tiers"`
}

var fanCover = regexp.MustCompile(`^[A-Za-z0-9_-]+\.(?:jpe?g|png|webp|avif)$`)
var fanPack = regexp.MustCompile(`(?i)\b(?:(?:double|triple|[0-9]+)[ -]pack|collection|bundle)$`)

func fanImage(cover string) string {
	if !fanCover.MatchString(cover) {
		return ""
	}
	return fanBase + "/cdn/product/original/" + cover
}

func (p fanProduct) id() int64 {
	id, err := strconv.ParseInt(strings.Trim(string(p.SteamID), `"`), 10, 64)
	if err != nil || id < 1 {
		return 0
	}
	return id
}

func (p fanProduct) game() storeGame {
	g := storeGame{Title: strings.TrimSpace(p.Name), Image: fanImage(p.Cover)}
	if slices.Contains(p.DRM, "steam") {
		g.Platform = "steam"
	} else if len(p.DRM) > 0 {
		g.Platform = p.DRM[0]
	}
	id := p.id()
	g.Collection = p.Type == "bundle" || p.SteamIDType == "sub" || p.SteamIDType == "bundle" || (id <= 0 && fanPack.MatchString(g.Title))
	if !g.Collection && g.Platform == "steam" && p.SteamIDType == "app" && id > 0 {
		g.AppID = &id
	}
	return g
}

func (o *fanOffer) bundle(now time.Time, collections map[fanPage][]*storeGame, packages map[storebrowse.ID][]*storeGame) (storeBundle, error) {
	b := storeBundle{Slug: o.Slug, Title: strings.TrimSpace(o.Name), Image: fanImage(o.Cover), URL: fanBase + "/en/" + o.Type + "/" + o.Slug, UpdatedAt: now.UTC().Format(time.RFC3339)}
	pick := o.Type == "pick-and-mix"
	if (!pick && o.Type != "bundle") || !storeSlug.MatchString(o.Slug) || b.Title == "" || len(o.Tiers) == 0 || o.End <= o.Start {
		return b, errStoreData
	}
	if o.Start > 0 {
		b.StartsAt = time.Unix(o.Start, 0).UTC().Format(time.RFC3339)
	}
	b.EndsAt = time.Unix(o.End, 0).UTC().Format(time.RFC3339)
	available := map[string]bool{}
	for _, c := range o.Covers {
		available[c.Slug] = true
	}
	total := 0
	for _, tier := range o.Tiers {
		total += len(tier.Products)
	}
	// 同一组可选项复用一份成员资料，固定档只展示已解锁部分。
	games := make([]storeGame, 0, total)
	products := make([]fanProduct, 0, total)
	seen := map[string]bool{}
	for _, src := range o.Tiers {
		for _, p := range src.Products {
			if pick && len(available) > 0 && !available[p.Slug] {
				continue
			}
			if !storeSlug.MatchString(p.Slug) || strings.TrimSpace(p.Name) == "" {
				return b, errStoreData
			}
			if seen[p.Slug] {
				continue
			}
			seen[p.Slug] = true
			games = append(games, p.game())
			products = append(products, p)
		}
		tier := storeTier{Price: src.Price["USD"], Currency: "USD", Prices: src.Price, Games: games}
		if tier.Price <= 0 || src.DisplayTotal <= 0 || len(games) < src.DisplayTotal {
			return b, errStoreData
		}
		for code, amount := range tier.Prices {
			if !storeCurrency.MatchString(code) || amount <= 0 {
				delete(tier.Prices, code)
			}
		}
		if pick {
			tier.Pick = src.DisplayTotal
		}
		b.Tiers = append(b.Tiers, tier)
	}
	for i, p := range products {
		if !games[i].Collection {
			continue
		}
		games[i].ProductID = p.ProductID
		if p.Type == "bundle" || p.Type == "game" {
			games[i].ProductURL = fanBase + "/en/" + p.Type + "/" + p.Slug
		}
		if id := p.id(); id > 0 && games[i].Platform == "steam" && (p.SteamIDType == "bundle" || p.SteamIDType == "sub") {
			key := storebrowse.ID{PackageID: id}
			if p.SteamIDType == "bundle" {
				key = storebrowse.ID{BundleID: id}
			}
			packages[key] = append(packages[key], &games[i])
		} else if p.Type == "bundle" && (games[i].Platform == "steam" || games[i].Platform == "") {
			page := fanPage{p.ProductID, p.Slug, p.Type, games[i].Title}
			collections[page] = append(collections[page], &games[i])
		} else if p.Type == "game" && games[i].Platform == "steam" && p.ProductID != "" && o.ProductID != "" {
			// 随包兑换的多项商品只在母包详情列出内容。
			page := fanPage{o.ProductID, o.Slug, o.Type, b.Title}
			games[i].ProductURL = b.URL
			collections[page] = append(collections[page], &games[i])
		}
	}
	return b, nil
}

func (s *Service) fanatical(ctx context.Context, slug string, now time.Time, prior storeSnapshot) (storeSnapshot, error) {
	batch := storeSnapshot{Items: []storeBundle{}, Failed: []string{}, UpdatedAt: now.UTC().Format(time.RFC3339)}
	raw, err := s.fanCatalog(ctx)
	if err != nil {
		return batch, err
	}
	var offers []fanOffer
	if err = json.Unmarshal(raw, &offers); err != nil {
		return batch, errStoreData
	}
	collections := map[fanPage][]*storeGame{}
	packages := map[storebrowse.ID][]*storeGame{}
	seen := map[string]bool{}
	for _, o := range offers {
		if o.Display != "bundle" || o.Mystery || (slug != "" && slug != o.Slug) || seen[o.Slug] || (o.End > 0 && o.End <= now.Unix()) || o.Start > now.Unix() {
			continue
		}
		b, err := o.bundle(now, collections, packages)
		if err != nil {
			if !storeSlug.MatchString(o.Slug) {
				return batch, errStoreData
			}
			batch.Failed = append(batch.Failed, o.Slug)
			continue
		}
		seen[o.Slug] = true
		batch.Items = append(batch.Items, b)
	}
	if len(batch.Items) == 0 {
		return batch, errStoreData
	}
	var ids []storebrowse.ID
	for id := range packages {
		ids = append(ids, id)
	}
	groups := storebrowse.PlanIDBatches(ids, "US", "english", false, 0)
	previous := fanConfirmed(prior)
	pageList := make([]fanPage, 0, len(collections))
	for page := range collections {
		pageList = append(pageList, page)
	}
	totalTasks := len(groups) + len(pageList)
	runBounded(ctx, totalTasks, storeFetchConcurrency, func(i int) {
		if i < len(groups) {
			s.fanPackages(ctx, groups[i], packages)
			return
		}
		page := pageList[i-len(groups)]
		s.fanGroup(ctx, page, collections[page], previous)
	})
	for _, games := range packages {
		for _, g := range games {
			if len(g.Members) == 0 {
				restoreFanMembers(g, previous)
			}
		}
	}
	return batch, ctx.Err()
}

func (s *Service) fanPackages(ctx context.Context, ids []storebrowse.ID, packages map[storebrowse.ID][]*storeGame) {
	body, _ := json.Marshal(map[string]any{"ids": ids, "context": map[string]any{"country_code": "US", "language": "english", "steam_realm": 1}, "data_request": map[string]bool{"include_basic_info": true, "include_included_items": true}})
	raw, err := s.request(ctx, s.opts.BrowseURL+"?"+url.Values{"input_json": {string(body)}}.Encode(), 4<<20)
	var data struct {
		Response struct {
			Items []struct {
				ID       int64
				Type     int `json:"item_type"`
				Success  int
				IDs      []int64 `json:"included_appids"`
				Included struct {
					Apps []struct {
						AppID int64
						Name  string
					} `json:"included_apps"`
				} `json:"included_items"`
			} `json:"store_items"`
		}
	}
	if err != nil || json.Unmarshal(raw, &data) != nil {
		return
	}
	for _, item := range data.Response.Items {
		if item.Success != 1 || (item.Type != 1 && item.Type != 2) {
			continue
		}
		key := storebrowse.ID{PackageID: item.ID}
		if item.Type == 2 {
			key = storebrowse.ID{BundleID: item.ID}
		}
		if !slices.Contains(ids, key) {
			continue
		}
		var out []storeGame
		seen := map[int64]bool{}
		for _, app := range item.Included.Apps {
			if app.AppID > 0 && app.Name != "" && !seen[app.AppID] && slices.Contains(item.IDs, app.AppID) {
				seen[app.AppID] = true
				out = append(out, storeGame{Title: app.Name, Platform: "steam", AppID: &app.AppID})
			}
		}
		if len(out) == len(item.IDs) {
			for _, g := range packages[key] {
				g.Members = slices.Clone(out)
			}
		}
	}
}

var fanMeta = regexp.MustCompile(`<meta name="description" content="([^"]+)"`)
var fanCount = regexp.MustCompile(`(?i)\b(double|triple|[0-9]+)[ -]pack$`)
var fanSummary = regexp.MustCompile(`^(?: combines | bundles | is here — [23] games, )(.+?)(?: into (?:a single bundle|one epic collection)| together for less|, one great price)`)

// 只接受商店逐个列出的完整成员，缺项时整组保留未知。
func (s *Service) fanListedMembers(ctx context.Context, key, title string) []storeGame {
	if names, ok := strings.CutSuffix(title, " Double Pack"); ok && strings.Count(names, " + ") == 1 {
		left, right, _ := strings.Cut(strings.TrimSuffix(names, " -"), " + ")
		if len(left) > 2 && len(right) > 2 {
			return []storeGame{{Title: left, Platform: "steam"}, {Title: right, Platform: "steam"}}
		}
	}
	raw, err := s.request(ctx, fanBase+"/en/bundle/"+key, 2<<20)
	if err != nil {
		return nil
	}
	meta := fanMeta.FindSubmatch(raw)
	if meta == nil {
		return nil
	}
	summary := html.UnescapeString(string(meta[1]))
	if strings.Contains(summary, "...") || strings.Contains(summary, "…") {
		return nil
	}
	if names, ok := strings.CutSuffix(title, " Double Pack"); ok {
		names = strings.TrimSuffix(names, " -")
		left, right, found := strings.Cut(strings.ReplaceAll(names, " & ", " and "), " and ")
		// 商品标题会省略副标题前的冒号，成员名以逐字核对过的商品说明为准。
		count := len(strings.Fields(left)) + len(strings.Fields(right)) + 1
		words := strings.Fields(strings.TrimRight(summary, "!."))
		if found && left != "" && right != "" && !strings.Contains(right, " and ") && len(words) >= count {
			listed := strings.Join(words[len(words)-count:], " ")
			if strings.EqualFold(strings.ReplaceAll(listed, ":", ""), strings.ReplaceAll(left+" and "+right, ":", "")) {
				if first, second, ok := strings.Cut(listed, " and "); ok {
					return []storeGame{{Title: first, Platform: "steam"}, {Title: second, Platform: "steam"}}
				}
			}
		}
	}
	desc, ok := strings.CutPrefix(summary, title)
	match := fanSummary.FindStringSubmatch(desc)
	if !ok || match == nil {
		return nil
	}
	left, right, found := strings.Cut(match[1], " and ")
	if !found || (strings.Contains(right, " and ") && (title != left+" 1 & 2 Double Pack" || !strings.HasPrefix(right, left+" 2: "))) {
		return nil
	}
	names := append(strings.Split(left, ", "), right)
	if count := fanCount.FindStringSubmatch(title); count != nil {
		n, _ := strconv.Atoi(count[1])
		switch strings.ToLower(count[1]) {
		case "double":
			n = 2
		case "triple":
			n = 3
		}
		if len(names) != n {
			return nil
		}
	} else if len(names) > 3 {
		return nil
	}
	var members []storeGame
	for _, name := range names {
		if strings.TrimSpace(name) == "" {
			return nil
		}
		members = append(members, storeGame{Platform: "steam", Title: name})
	}
	return members
}
