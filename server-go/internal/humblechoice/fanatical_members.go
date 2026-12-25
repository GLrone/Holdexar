package humblechoice

import (
	"context"
	_ "embed"
	"encoding/json"
	"html"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
)

type fanPage struct {
	ID               string `json:"_id"`
	Slug, Type, Name string
}

type fanDetails struct {
	fanPage
	Bundles []struct {
		DisplayTotal int
		Games        []struct {
			fanPage
			Desc, Cover string
			DRM         struct{ Steam bool }
			Steam       struct {
				Type string
				ID   int64
			}
		}
	}
}

//go:embed fanatical_editions.json
var fanEditionData []byte

// 只补商品组成，价格、在售和档位始终由商店提供。
var fanEditions = sync.OnceValue(func() map[string]storeGame {
	var entries map[string]storeGame
	if json.Unmarshal(fanEditionData, &entries) != nil {
		return nil
	}
	for id, g := range entries {
		g.Platform = "steam"
		for i := range g.Members {
			g.Members[i].Platform = "steam"
		}
		entries[id] = g
	}
	return entries
})

func fanConfirmed(prior storeSnapshot) map[string]storeGame {
	confirmed := map[string]storeGame{}
	for _, offer := range prior.Items {
		for _, tier := range offer.Tiers {
			for _, g := range tier.Games {
				if g.Collection && g.ProductID != "" && len(g.Members) > 0 && !slices.ContainsFunc(g.Members, func(m storeGame) bool {
					return m.Platform != "steam" || m.AppID == nil || *m.AppID <= 0
				}) {
					confirmed[g.ProductID] = g
				}
			}
		}
	}
	return confirmed
}

func restoreFanMembers(g *storeGame, previous map[string]storeGame) {
	old, ok := previous[g.ProductID]
	if !ok {
		old, ok = fanEditions()[g.ProductID]
	}
	if ok && old.Title == g.Title && old.ProductURL == g.ProductURL && old.Image == g.Image {
		g.SavedMembers = true
		g.Platform, g.Members = old.Platform, slices.Clone(old.Members)
	}
}

func (s *Service) fanGroup(ctx context.Context, page fanPage, games []*storeGame, previous map[string]storeGame) {
	var detail fanDetails
	if page.ID != "" {
		raw, _, err := s.fanJSON(ctx, "/api/products-group/"+page.Slug+"/en", 4<<20)
		if err == nil && json.Unmarshal(raw, &detail) == nil && detail.ID != "" {
			if detail.fanPage != page || len(detail.Bundles) != 1 {
				return
			}
			for _, g := range games {
				if members := detail.members(g); len(members) > 0 {
					g.Platform, g.Members = "steam", members
				}
			}
			return
		}
	}
	var fallback []storeGame
	checked := false
	for _, g := range games {
		restoreFanMembers(g, previous)
		if len(g.Members) == 0 && page.ID == g.ProductID && g.Platform == "steam" {
			if !checked {
				fallback = s.fanListedMembers(ctx, page.Slug, g.Title)
				checked = true
			}
			g.Members = slices.Clone(fallback)
		}
	}
}

func (d *fanDetails) members(g *storeGame) []storeGame {
	tier := d.Bundles[0]
	if tier.DisplayTotal <= 0 || tier.DisplayTotal != len(tier.Games) {
		return nil
	}
	var out []storeGame
	for _, member := range tier.Games {
		if d.ID != g.ProductID {
			if member.ID == g.ProductID && member.Name == g.Title && member.Type == "game" && member.DRM.Steam {
				return fanActivationMembers(member.Desc)
			}
			continue
		}
		id, name := member.Steam.ID, strings.TrimSpace(member.Name)
		if !member.DRM.Steam || (member.Type != "game" && member.Type != "dlc") || member.Steam.Type != "app" || id <= 0 || name == "" {
			return nil
		}
		// 同款多份保留兑换份数，估值按应用编号去重。
		out = append(out, storeGame{Title: name, AppID: &id, Platform: "steam", Image: fanImage(member.Cover)})
	}
	return out
}

var fanActivation = regexp.MustCompile(`(?is)^\s*<p>(?:1|one) key activates the following:</p>\s*<ul>((?:\s*<li>[^<]+</li>\s*)+)</ul>\s*(?:(?:<p>[^<]*</p>\s*)*<p>Plus (two|three|four|[0-9]+) [^<]*add-ons\b[^<]*</p>\s*<ul>((?:\s*<li>[^<]+</li>\s*)+)</ul>\s*)?$`)
var fanItem = regexp.MustCompile(`(?i)<li>([^<]+)</li>`)

func fanActivationMembers(desc string) []storeGame {
	lists := fanActivation.FindStringSubmatch(desc)
	if lists == nil {
		return nil
	}
	items := fanItem.FindAllStringSubmatch(lists[1], -1)
	if lists[2] != "" {
		n, _ := strconv.Atoi(lists[2])
		if n == 0 {
			n = map[string]int{"two": 2, "three": 3, "four": 4}[strings.ToLower(lists[2])]
		}
		addons := fanItem.FindAllStringSubmatch(lists[3], -1)
		if n != len(addons) {
			return nil
		}
		items = append(items, addons...)
	}
	if len(items) < 2 {
		return nil
	}
	var out []storeGame
	for _, item := range items {
		name := strings.TrimSpace(html.UnescapeString(item[1]))
		if name == "" || strings.Contains(name, "...") || strings.Contains(name, "…") {
			return nil
		}
		out = append(out, storeGame{Title: name, Platform: "steam"})
	}
	return out
}
