package humblechoice

import (
	"cmp"
	"encoding/json"
	"errors"
	"html"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

const storeBase = "https://www.humblebundle.com/games"

var storeSlug = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)
var storeCurrency = regexp.MustCompile(`^[A-Z]{3}$`)
var storeRef = regexp.MustCompile(`^\$.*:tiers:([0-9]+):bundleItems:([0-9]+)$`)
var errStoreData = errors.New("未能取得完整的在售包资料")

type storeListing struct {
	Slug     string `json:"slug"`
	Category string `json:"category"`
	Sold     *int64 `json:"numSold"`
}

func parseStoreList(raw []byte) ([]storeListing, error) {
	source, ok := extractJSONValue(flightPayload(string(raw)), `"feedItems"`)
	var feed []struct {
		Value storeListing `json:"value"`
	}
	if !ok || json.Unmarshal([]byte(source), &feed) != nil {
		return nil, errStoreData
	}
	var out []storeListing
	seen := map[string]bool{}
	for _, row := range feed {
		v := row.Value
		if v.Category != "games" || seen[v.Slug] {
			continue
		}
		if !storeSlug.MatchString(v.Slug) {
			return nil, errStoreData
		}
		seen[v.Slug] = true
		out = append(out, v)
	}
	if len(out) == 0 {
		return nil, errStoreData
	}
	return out, nil
}

func storeImage(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Host != "hb-prd.imgix.net" {
		return ""
	}
	return raw
}

var humbleEditionList = regexp.MustCompile(`(?is)^\s*<p>([^<]+?)\s+(?:bundle|edition)\s+includes(?:\s+(?:the\s+)?base\s+game(?:\s+(?:and|plus)\s+|,\s*)[^<]+|(?:\s+the\s+following)?\s*:)\s*</p>\s*<ul>((?:\s*<li>[^<]+</li>\s*){2,})</ul>\s*$`)

// 只认与版本声明紧邻的完整清单，首项须是本体，附加项须同属该系列。
func humbleEditionMembers(title string, raw json.RawMessage) []storeGame {
	key := steamTitleKey(title)
	edition := storeEdition.FindStringSubmatch(key)
	var desc string
	if edition == nil || json.Unmarshal(raw, &desc) != nil {
		return nil
	}
	list := humbleEditionList.FindStringSubmatch(desc)
	if list == nil {
		return nil
	}
	base := strings.TrimSpace(strings.TrimSuffix(key, edition[0]))
	heading := steamTitleKey(html.UnescapeString(list[1]))
	prefix, ok := strings.CutSuffix(" "+heading, " "+edition[1])
	series := strings.TrimPrefix(cmp.Or(strings.TrimSpace(prefix), base), "the ") + " "
	if !ok || base == "" || !strings.HasPrefix(strings.TrimPrefix(base, "the ")+" ", series) {
		return nil
	}
	var members []storeGame
	seen := map[string]bool{}
	for i, row := range fanItem.FindAllStringSubmatch(list[2], -1) {
		name := strings.TrimSpace(html.UnescapeString(row[1]))
		member := steamTitleKey(name)
		if member == "" || seen[member] || strings.Contains(name, "...") || strings.Contains(name, "…") {
			return nil
		}
		if (i == 0 && member != base) || (i > 0 && !strings.HasPrefix(strings.TrimPrefix(member, "the "), series)) {
			return nil
		}
		seen[member] = true
		members = append(members, storeGame{Title: name, Platform: "steam"})
	}
	return members
}

func storeMember(raw json.RawMessage, tiers []storeTier) (storeGame, error) {
	if len(raw) > 0 && raw[0] == '"' {
		// 高档共享条目在页面中以首个出现位置引用，按源顺序解析后才能排序。
		var ref string
		if json.Unmarshal(raw, &ref) != nil {
			return storeGame{}, errStoreData
		}
		parts := storeRef.FindStringSubmatch(ref)
		if parts == nil {
			return storeGame{}, errStoreData
		}
		t, err1 := strconv.Atoi(parts[1])
		i, err2 := strconv.Atoi(parts[2])
		if err1 != nil || err2 != nil || t >= len(tiers) || i >= len(tiers[t].Games) {
			return storeGame{}, errStoreData
		}
		return tiers[t].Games[i], nil
	}
	var item struct {
		Title             string
		ThumbnailImageURL string
		SteamAppID        json.RawMessage
		Description       json.RawMessage
		DeliveryMethods   []string
	}
	if json.Unmarshal(raw, &item) != nil || strings.TrimSpace(item.Title) == "" {
		return storeGame{}, errStoreData
	}
	game := storeGame{Title: strings.TrimSpace(item.Title), Image: storeImage(item.ThumbnailImageURL)}
	if len(item.DeliveryMethods) > 0 {
		game.Platform = item.DeliveryMethods[0]
	}
	if slices.Contains(item.DeliveryMethods, "steam") {
		game.Platform = "steam"
		if id, err := strconv.ParseInt(strings.Trim(string(item.SteamAppID), `"`), 10, 64); err == nil && id > 0 {
			game.AppID = &id
		} else if members := humbleEditionMembers(game.Title, item.Description); len(members) > 1 {
			game.Collection = true
			game.Members = members
		}
	}
	return game, nil
}

func parseStoreDetail(raw []byte, listing storeListing, now time.Time) (storeBundle, error) {
	var page struct {
		Slug, Title, ThumbnailImageURL string
		StartDate, EndDate             time.Time
		NumSold                        *int64
		TotalItems                     int
		Tiers                          []struct {
			Price struct {
				Amount       float64
				CurrencyCode string
			}
			BundleItems []json.RawMessage
		}
	}
	_, source, ok := strings.Cut(flightPayload(string(raw)), `"bundlePage":`)
	if !ok || json.NewDecoder(strings.NewReader(source)).Decode(&page) != nil || page.Slug != listing.Slug || strings.TrimSpace(page.Title) == "" || page.StartDate.IsZero() || !page.StartDate.Before(page.EndDate) || len(page.Tiers) == 0 {
		return storeBundle{}, errStoreData
	}
	bundle := storeBundle{
		Slug: page.Slug, Title: page.Title, URL: storeBase + "/" + page.Slug, Image: storeImage(page.ThumbnailImageURL),
		StartsAt: page.StartDate.UTC().Format(time.RFC3339), EndsAt: page.EndDate.UTC().Format(time.RFC3339),
		UpdatedAt: now.UTC().Format(time.RFC3339), Sold: cmp.Or(page.NumSold, listing.Sold),
	}
	for _, t := range page.Tiers {
		tier := storeTier{Price: t.Price.Amount, Currency: t.Price.CurrencyCode}
		if tier.Price <= 0 || !storeCurrency.MatchString(tier.Currency) || len(t.BundleItems) == 0 {
			return storeBundle{}, errStoreData
		}
		for _, entry := range t.BundleItems {
			game, err := storeMember(entry, bundle.Tiers)
			if err != nil {
				return storeBundle{}, err
			}
			tier.Games = append(tier.Games, game)
		}
		bundle.Tiers = append(bundle.Tiers, tier)
	}
	slices.SortStableFunc(bundle.Tiers, func(a, b storeTier) int { return cmp.Compare(a.Price, b.Price) })
	if page.TotalItems > 0 && len(bundle.Tiers[len(bundle.Tiers)-1].Games) != page.TotalItems {
		return storeBundle{}, errStoreData
	}
	return bundle, nil
}
