package metadata

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"holdexar/server-go/internal/timeutil"
)

const (
	CatalogURL    = "https://www.xbox.com/en-US/xbox-game-pass/games"
	leavingList   = "cc7fc951-d00f-410e-9e02-5e4628e04163"
	pcPlan        = "cfq7ttc0kgq8"
	recentList    = "06323672-b8c8-43cc-b0de-32d5a9834749"
	upcomingList  = "4165f752-d702-49c8-886b-fb57936f6bae"
	siglBase      = "https://catalog.gamepass.com/sigls/v3?id="
	siglPC        = "&language=en-us&market=US&platformContext=pc&subscriptionContext=" + pcPlan
	catalogIndex  = siglBase + leavingList + siglPC
	recentIndex   = siglBase + recentList + siglPC
	upcomingIndex = siglBase + upcomingList + siglPC
	productIndex  = "https://displaycatalog.mp.microsoft.com/v7.0/products?market=US&languages=en-US&bigIds="
)

type leavingGame struct {
	departure
	Cover     string `json:"cover"`
	ExpiresAt string `json:"expiresAt"`
}

type catalogProduct struct {
	ProductID, ProductType string
	LocalizedProperties    []struct {
		ProductTitle, Language string
		Images                 []struct{ ImagePurpose, URI string }
	}
	DisplaySkuAvailabilities []struct {
		Sku            struct{ SkuType string }
		Availabilities []struct {
			Actions, Markets []string
			Conditions       struct {
				StartDate, EndDate string
				ClientConditions   struct {
					AllowedPlatforms []struct{ PlatformName string }
				}
			}
			LicensingData struct {
				SatisfyingEntitlementKeys []struct{ EntitlementKeys []string }
			}
		}
	}
}

func (p catalogProduct) pcExpiry(now time.Time) (time.Time, error) {
	var end time.Time
	for _, sku := range p.DisplaySkuAvailabilities {
		if sku.Sku.SkuType != "full" {
			continue
		}
		for _, a := range sku.Availabilities {
			c := a.Conditions
			if !slices.Contains(a.Actions, "License") || !slices.Contains(a.Markets, "US") ||
				!slices.Contains(c.ClientConditions.AllowedPlatforms, struct{ PlatformName string }{"Windows.Desktop"}) {
				continue
			}
			pc := false
			for _, set := range a.LicensingData.SatisfyingEntitlementKeys {
				for _, plan := range set.EntitlementKeys {
					if strings.HasPrefix(strings.ToLower(plan), "big:"+pcPlan+":") {
						pc = true
					}
				}
			}
			if !pc {
				continue
			}
			start, e1 := time.Parse(time.RFC3339, c.StartDate)
			until, e2 := time.Parse(time.RFC3339, c.EndDate)
			if e1 != nil || e2 != nil || start.After(now) || !until.After(now) {
				continue
			}
			if until.After(now.AddDate(0, 0, announcementDays)) || !end.IsZero() && !end.Equal(until) {
				return time.Time{}, errors.New("PC 订阅到期时间不确定")
			}
			end = until
		}
	}
	if end.IsZero() {
		return end, errors.New("缺少美国 PC 订阅到期时间")
	}
	return end, nil
}

func (p catalogProduct) leaving(now time.Time) (leavingGame, error) {
	var game leavingGame
	end, err := p.pcExpiry(now)
	if err != nil {
		return game, err
	}
	for _, loc := range p.LocalizedProperties {
		if loc.Language != "en" && !strings.EqualFold(loc.Language, "en-US") {
			continue
		}
		game.Name = strings.TrimSpace(strings.TrimSuffix(loc.ProductTitle, " (Game Preview)"))
		for _, img := range loc.Images {
			link := "https:" + strings.TrimPrefix(img.URI, "https:")
			if !strings.HasPrefix(link, "https://store-images.s-microsoft.com/image/") {
				continue
			}
			if img.ImagePurpose == "TitledHeroArt" || img.ImagePurpose == "SuperHeroArt" || img.ImagePurpose == "BoxArt" || img.ImagePurpose == "Poster" {
				game.Cover = link
				if img.ImagePurpose == "TitledHeroArt" {
					break
				}
			}
		}
		break
	}
	if game.Name == "" || p.ProductType != "Game" {
		return game, errors.New("缺少美国 PC 游戏资料")
	}
	// 公告日是到期前最后一个完整的太平洋日，精确时刻另外保留。
	game.LeavesOn = end.In(timeutil.Pacific()).AddDate(0, 0, -1).Format(time.DateOnly)
	game.ExpiresAt = end.UTC().Format(time.RFC3339)
	return game, nil
}

var productCode = regexp.MustCompile(`^[A-Z0-9]{12}$`)

func (g *GamePass) listIDs(ctx context.Context, address, listID, title string) ([]string, error) {
	raw, err := g.fetch(ctx, address)
	if err != nil {
		return nil, err
	}
	var list []struct{ SiglID, Title, ID string }
	if json.Unmarshal(raw, &list) != nil || len(list) == 0 || list[0].SiglID != listID || !strings.EqualFold(list[0].Title, title) {
		return nil, errors.New("美国 PC 游戏目录无效")
	}
	ids := make([]string, 0, len(list)-1)
	pending := make(map[string]bool)
	for _, entry := range list[1:] {
		if !productCode.MatchString(entry.ID) {
			return nil, errors.New("目录商品编号无效")
		}
		if !pending[entry.ID] {
			ids = append(ids, entry.ID)
			pending[entry.ID] = true
		}
	}
	return ids, nil
}

func (g *GamePass) catalog(ctx context.Context, now time.Time) ([]leavingGame, error) {
	ids, err := g.listIDs(ctx, catalogIndex, leavingList, "Leaving soon")
	if err != nil {
		return nil, err
	}
	games := make([]leavingGame, 0, len(ids))
	if len(ids) == 0 {
		return games, nil
	}
	pending := make(map[string]bool, len(ids))
	for _, id := range ids {
		pending[id] = true
	}
	raw, err := g.fetch(ctx, productIndex+strings.Join(ids, ","))
	if err != nil {
		return nil, err
	}
	var details struct{ Products []catalogProduct }
	if err = json.Unmarshal(raw, &details); err != nil {
		return nil, errors.New("微软商品资料无效")
	}
	for _, product := range details.Products {
		if !pending[product.ProductID] {
			continue
		}
		game, err := product.leaving(now)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", product.ProductID, err)
		}
		games = append(games, game)
		delete(pending, product.ProductID)
	}
	if len(pending) > 0 {
		return nil, errors.New("微软商品资料缺失")
	}
	return games, nil
}
