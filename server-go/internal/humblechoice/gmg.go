package humblechoice

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"math"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/html"
)

const gmgBase = "https://bundles.greenmangaming.com/bundles/"

func gmgAttr(n *html.Node, key string) string {
	for _, attr := range n.Attr {
		if attr.Key == key {
			return attr.Val
		}
	}
	return ""
}

func gmgClass(n *html.Node, class string) bool {
	return slices.Contains(strings.Fields(gmgAttr(n, "class")), class)
}

func gmgText(n *html.Node) string {
	var words []string
	for node := range n.Descendants() {
		if node.Type == html.TextNode {
			words = append(words, strings.Fields(node.Data)...)
		}
	}
	return strings.Join(words, " ")
}

func gmgSlug(href string, index bool) string {
	link, err := url.Parse(strings.TrimSpace(href))
	if err != nil || link.User != nil || link.RawPath != "" {
		return ""
	}
	prefix := "/bundles/"
	if index {
		prefix = "/bundle/"
	}
	if link.Host != "" || link.Scheme != "" {
		official := link.Host == "bundles.greenmangaming.com" || link.Host == "www.greenmangamingbundles.com"
		if link.Scheme != "https" || (index && link.Host != "gamebundleguardian.com") || (!index && !official) {
			return ""
		}
	}
	path, ok := strings.CutPrefix(link.Path, prefix)
	slug := strings.TrimSuffix(path, "/")
	if !ok || !storeSlug.MatchString(slug) {
		return ""
	}
	return slug
}

func gmgLinks(root *html.Node, index bool) []string {
	var slugs []string
	for a := range root.Descendants() {
		if a.Type != html.ElementNode || a.Data != "a" {
			continue
		}
		slug := gmgSlug(gmgAttr(a, "href"), index)
		if slug == "" {
			continue
		}
		if index && !strings.Contains(gmgText(a), "Green Man Gaming") {
			continue
		}
		if !index && slices.Contains(strings.Fields(strings.ToUpper(gmgText(a.Parent))), "ENDED") {
			continue
		}
		slugs = append(slugs, slug)
	}
	return slugs
}

func gmgListings(raw []byte, index bool) []string {
	root, err := html.Parse(bytes.NewReader(raw))
	if err != nil {
		return nil
	}
	return gmgLinks(root, index)
}

func gmgTaggedListings(raw []byte) []string {
	root, err := html.Parse(bytes.NewReader(raw))
	if err != nil {
		return nil
	}
	var slugs []string
	for n := range root.Descendants() {
		var page struct {
			Props struct {
				Bundles []struct{ Store, Slug string }
			}
		}
		if data := gmgAttr(n, "data-page"); data == "" || json.Unmarshal([]byte(data), &page) != nil {
			continue
		}
		for _, item := range page.Props.Bundles {
			if item.Store == "green_man_gaming_bundles" && storeSlug.MatchString(item.Slug) {
				slugs = append(slugs, item.Slug)
			}
		}
	}
	return slugs
}

func (s *Service) gmgList(ctx context.Context) []string {
	// 公开目录和更新订阅只提供候选名称，仍由商店逐包确认在售状态和价格。
	var official, current, recent, tagged []string
	var wg sync.WaitGroup
	wg.Go(func() {
		raw, _ := s.request(ctx, "https://www.greenmangaming.com/bundles/", 4<<20)
		official = gmgListings(raw, false)
	})
	wg.Go(func() {
		raw, _ := s.request(ctx, "https://gamebundleguardian.com/", 4<<20)
		current = gmgListings(raw, true)
	})
	wg.Go(func() {
		raw, _ := s.request(ctx, "https://www.dekudeals.com/bundles", 4<<20)
		tagged = gmgTaggedListings(raw)
	})
	wg.Go(func() {
		raw, _ := s.request(ctx, "https://gamebundleguardian.com/rss.xml", 2<<20)
		var feed struct {
			Items []struct {
				Link        string `xml:"link"`
				Description string `xml:"description"`
			} `xml:"channel>item"`
		}
		if xml.Unmarshal(raw, &feed) != nil {
			return
		}
		for _, item := range feed.Items {
			if slug := gmgSlug(item.Link, true); slug != "" && strings.Contains(item.Description, "Green Man Gaming") {
				recent = append(recent, slug)
			}
		}
	})
	wg.Wait()
	s.opts.Log("Green Man Gaming 在售包候选 │ 商店=%d 公开目录=%d 订阅=%d 分类目录=%d", len(official), len(current), len(recent), len(tagged))
	return slices.Concat(official, current, recent, tagged)
}

func (s *Service) gmg(ctx context.Context, slug string, now time.Time, prior storeSnapshot) (storeSnapshot, error) {
	out := storeSnapshot{Items: []storeBundle{}, Failed: []string{}}
	pending := []string{slug}
	known := map[string]bool{}
	if slug == "" {
		pending = append(s.gmgList(ctx), prior.Failed...)
		for _, b := range prior.Items {
			known[b.Slug] = true
			pending = append(pending, b.Slug)
		}
	}
	// 官方推荐可能跨过图书和软件包，且会互相指回。
	const maxGMGBundles = 200
	seen := map[string]bool{}
	for len(pending) > 0 && len(seen) < maxGMGBundles {
		var slugs []string
		for _, key := range pending {
			if len(seen) >= maxGMGBundles {
				break
			}
			if !seen[key] && storeSlug.MatchString(key) {
				seen[key] = true
				slugs = append(slugs, key)
			}
		}
		if len(slugs) == 0 {
			break
		}
		pending = nil
		pages := make([]gmgPage, len(slugs))
		runBounded(ctx, len(slugs), storeFetchConcurrency, func(i int) {
			key := slugs[i]
			raw, err := s.request(ctx, gmgBase+key+"/", 4<<20)
			if err == nil {
				pages[i], err = parseGMGDetail(raw, key)
			}
			if err != nil {
				s.opts.Log("Green Man Gaming 在售包详情未更新 │ 包=%s 原因=%v", key, err)
			}
		})
		if err := ctx.Err(); err != nil {
			return out, err
		}
		for i, b := range pages {
			key := slugs[i]
			if slug == "" {
				pending = append(pending, b.related...)
			}
			switch {
			case b.expired || (b.EndsAt != "" && !b.active(now)):
				out.Removed = append(out.Removed, key)
			case len(b.Tiers) > 0:
				out.Items = append(out.Items, b.storeBundle)
			case b.Slug == "" || known[key] || slug != "":
				out.Failed = append(out.Failed, key)
			}
		}
	}
	if len(seen) == 0 || (len(out.Items) == 0 && len(out.Removed) == 0 && len(out.Failed) > 0) {
		return out, errStoreData
	}
	return out, nil
}

func gmgImage(link string) string {
	if strings.HasPrefix(link, "https://media.greenmangamingbundles.com/") {
		return link
	}
	return ""
}

func gmgGame(figure *html.Node) storeGame {
	var game storeGame
	for n := range figure.Descendants() {
		switch {
		case n.Data == "img" && game.Image == "":
			game.Image = gmgImage(gmgAttr(n, "src"))
		case gmgClass(n, "game-title"):
			game.Title = gmgText(n)
		case n.Data == "span" && gmgText(n) == "Steam":
			game.Platform = "steam"
		}
	}
	parts := strings.Split(game.Title, " + ")
	if len(parts) > 1 {
		game.Collection = true
		for _, part := range parts {
			member := storeGame{Title: part, Platform: game.Platform}
			switch strings.ToLower(part) {
			case "artbook", "art book", "ost", "soundtrack", "digital soundtrack":
				member.Platform = "extra"
			}
			game.Members = append(game.Members, member)
		}
	} else {
		name := strings.ToLower(game.Title)
		game.Collection = strings.HasSuffix(name, " collection") || strings.HasSuffix(name, " anthology") || strings.HasSuffix(name, " trilogy")
	}
	return game
}

type gmgLevel struct {
	name  string
	price float64
	count int
}

func gmgOption(label *html.Node) gmgLevel {
	var item gmgLevel
	for n := range label.Descendants() {
		switch {
		case n.Data == "input" && gmgAttr(n, "name") == "amount":
			_, amount, _ := strings.Cut(gmgAttr(n, "value"), ":")
			item.price, _ = strconv.ParseFloat(amount, 64)
		case gmgClass(n, "bundle-type"):
			item.name = gmgText(n)
		case n.Data == "small":
			count, _, _ := strings.Cut(gmgText(n), " ")
			item.count, _ = strconv.Atoi(count)
		}
	}
	return item
}

type gmgPage struct {
	storeBundle
	related []string
	expired bool
}

func parseGMGDetail(raw []byte, slug string) (gmgPage, error) {
	root, err := html.Parse(bytes.NewReader(raw))
	if err != nil {
		return gmgPage{}, errStoreData
	}
	b := gmgPage{storeBundle: storeBundle{Slug: slug}, related: gmgLinks(root, false)}
	var currency, kind string
	var levels []gmgLevel
	groups := map[string][]storeGame{}
	for n := range root.Descendants() {
		if n.Type != html.ElementNode {
			continue
		}
		switch {
		case n.Data == "meta":
			val := gmgAttr(n, "content")
			switch gmgAttr(n, "property") {
			case "og:title":
				b.Title, _, _ = strings.Cut(val, " | ")
			case "og:url":
				b.URL = val
			case "og:image":
				b.Image = gmgImage(val)
			}
		case gmgClass(n, "type") && kind == "":
			kind = gmgText(n)
			if b.URL == gmgBase+slug+"/" && (kind == "book bundle" || kind == "software bundle") {
				return b, nil
			}
		case gmgClass(n, "expired-banner") && b.URL == gmgBase+slug+"/" && b.Title != "":
			b.expired = true
			return b, nil
		case gmgAttr(n, "id") == "bundle-end-timestamp":
			ms, err := strconv.ParseInt(gmgText(n), 10, 64)
			if err != nil || ms < 1_000_000_000_000 || ms >= 10_000_000_000_000 {
				return gmgPage{}, errStoreData
			}
			b.EndsAt = time.UnixMilli(ms).UTC().Format(time.RFC3339)
		case n.Data == "input" && gmgAttr(n, "name") == "currency_code":
			currency = gmgAttr(n, "value")
		case n.Data == "label":
			for _, attr := range n.Attr {
				if attr.Key == "data-bundle-radio-card" {
					levels = append(levels, gmgOption(n))
				}
			}
		case n.Data == "figure" && gmgClass(n, "bundle-item"):
			var meta struct {
				Tier string `json:"tier_name"`
			}
			game := gmgGame(n)
			if json.Unmarshal([]byte(gmgAttr(n, "hx-vals")), &meta) != nil || meta.Tier == "" || game.Title == "" {
				return gmgPage{}, errStoreData
			}
			groups[meta.Tier] = append(groups[meta.Tier], game)
		}
	}
	if kind != "game bundle" || b.URL != gmgBase+slug+"/" || b.Title == "" || b.EndsAt == "" || !storeCurrency.MatchString(currency) || len(levels) == 0 || len(groups) != len(levels) {
		return gmgPage{}, errStoreData
	}
	// 每款只标首次解锁档；以商店标出的各档总数校验累加结果。
	var unlocked []storeGame
	last := 0.0
	for _, level := range levels {
		items := groups[level.name]
		unlocked = append(unlocked, items...)
		if len(items) == 0 || len(unlocked) != level.count || !(level.price > last) || math.IsInf(level.price, 0) {
			return gmgPage{}, errStoreData
		}
		b.Tiers = append(b.Tiers, storeTier{Price: level.price, Currency: currency, Games: slices.Clone(unlocked)})
		last = level.price
		delete(groups, level.name)
	}
	return b, nil
}
