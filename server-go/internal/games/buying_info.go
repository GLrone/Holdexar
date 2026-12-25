package games

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"

	"holdexar/server-go/internal/httpx"
	"holdexar/server-go/internal/steamhttp"
	"holdexar/server-go/internal/storebrowse"
)

var buyingDetailsURL = "https://store.steampowered.com/api/appdetails"

type buyingLanguage struct {
	ID        int   `json:"elanguage"`
	Interface *bool `json:"supported"`
	Subtitles *bool `json:"subtitles"`
	Audio     *bool `json:"full_audio"`
}

type buyingDLC struct {
	AppID       int64  `json:"appid"`
	Name        string `json:"name"`
	NameEn      string `json:"nameEn,omitempty"`
	HeaderImage string `json:"headerImage,omitempty"`
	PriceMinor  *int64 `json:"priceMinor"`
	CnyFen      *int64 `json:"cnyFen"`
}

type buyingInfo struct {
	AppID       int64          `json:"appid"`
	Region      string         `json:"region"`
	Currency    string         `json:"currency"`
	Simplified  buyingLanguage `json:"simplified"`
	Traditional buyingLanguage `json:"traditional"`
	Account     string         `json:"account"`
	DRM         string         `json:"drm"`
	Workshop    *bool          `json:"workshop"`
	DLC         []buyingDLC    `json:"dlc"`
	Partial     bool           `json:"partial"`
}

func (h *handler) handleBuyingInfo(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseUint(r.PathValue("appid"), 10, 32)
	if err != nil || id == 0 {
		writeBadAppID(w)
		return
	}
	region := strings.ToUpper(r.URL.Query().Get("region"))
	if region == "" {
		region = "CN"
	}
	if regionToCurrency[region] == "" {
		httpx.WriteValidationError(w, "Invalid region")
		return
	}

	ctx := r.Context()
	client := h.reviews.clientFor(ctx)
	info := buyingInfo{AppID: int64(id), Region: region, Currency: regionToCurrency[region]}
	var languages, details bool
	var workshop *bool
	var wg sync.WaitGroup
	wg.Go(func() { languages, workshop = info.loadFeatures(ctx, client) })
	wg.Go(func() { details = info.loadDetails(ctx, client) })
	wg.Wait()
	if workshop != nil && (*workshop || info.Workshop == nil) {
		info.Workshop = workshop
	}
	if !languages && !details && info.Workshop == nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"detail": "FETCH_FAILED"})
		return
	}
	info.Partial = !languages || !details
	if len(info.DLC) > 0 {
		h.loadDLC(ctx, client, &info)
	}
	writeJSON(w, http.StatusOK, info)
}

func acquireSem(ctx context.Context, sem chan struct{}) bool {
	select {
	case sem <- struct{}{}:
		return true
	case <-ctx.Done():
		return false
	}
}

func hasWorkshop(id int) bool { return id == 30 || id == 51 }

func (info *buyingInfo) loadFeatures(ctx context.Context, client *steamhttp.Client) (bool, *bool) {
	input, _ := json.Marshal(map[string]any{
		"ids":          []storebrowse.ID{{AppID: info.AppID}},
		"context":      map[string]any{"language": "schinese", "country_code": info.Region, "steam_realm": 1},
		"data_request": map[string]bool{"include_supported_languages": true, "include_categories": true},
	})
	_, raw, err := client.GetJSON(ctx, storebrowse.BrowseURL+"?input_json="+url.QueryEscape(string(input)), "")
	var result struct {
		Response struct {
			Items []struct {
				AppID      int64 `json:"appid"`
				Success    int   `json:"success"`
				Categories struct {
					Features []int `json:"feature_categoryids"`
				} `json:"categories"`
				Languages []buyingLanguage `json:"supported_languages"`
			} `json:"store_items"`
		} `json:"response"`
	}
	if err != nil || json.Unmarshal(raw, &result) != nil || len(result.Response.Items) != 1 {
		return false, nil
	}
	item := result.Response.Items[0]
	if item.AppID != info.AppID || item.Success != 1 {
		return false, nil
	}
	for _, lang := range item.Languages {
		switch lang.ID {
		case 6:
			info.Simplified = lang
		case 7:
			info.Traditional = lang
		}
	}
	if len(item.Categories.Features) == 0 {
		return len(item.Languages) > 0, nil
	}
	listed := slices.ContainsFunc(item.Categories.Features, hasWorkshop)
	return len(item.Languages) > 0, &listed
}

func (info *buyingInfo) loadDetails(ctx context.Context, client *steamhttp.Client) bool {
	key := strconv.FormatInt(info.AppID, 10)
	_, raw, err := client.GetJSON(ctx, buyingDetailsURL+"?appids="+key+"&cc="+info.Region+"&l=schinese", "", steamhttp.WithAppID(key))
	var result map[string]struct {
		Success bool `json:"success"`
		Data    struct {
			AppID      int64              `json:"steam_appid"`
			Type       string             `json:"type"`
			Account    string             `json:"ext_user_account_notice"`
			DRM        string             `json:"drm_notice"`
			Categories []struct{ ID int } `json:"categories"`
			DLC        []int64            `json:"dlc"`
		} `json:"data"`
	}
	if err != nil || json.Unmarshal(raw, &result) != nil || !result[key].Success || result[key].Data.AppID != info.AppID {
		return false
	}
	data := result[key].Data
	info.Account, info.DRM = strings.TrimSpace(data.Account), strings.TrimSpace(data.DRM)
	if len(data.Categories) > 0 {
		listed := slices.ContainsFunc(data.Categories, func(c struct{ ID int }) bool { return hasWorkshop(c.ID) })
		info.Workshop = &listed
	}
	if data.Type == "game" && data.DLC != nil {
		info.DLC = []buyingDLC{}
		seen := map[int64]bool{info.AppID: true}
		for _, id := range data.DLC {
			if id > 0 && id <= 1<<32-1 && !seen[id] {
				info.DLC = append(info.DLC, buyingDLC{AppID: id})
				seen[id] = true
			}
		}
	}
	return true
}

func (h *handler) loadDLC(ctx context.Context, client *steamhttp.Client, info *buyingInfo) {
	ids := make([]int64, len(info.DLC))
	for i := range info.DLC {
		ids[i] = info.DLC[i].AppID
	}
	batches := storebrowse.PlanBatches(ids, info.Region, "schinese", true, 0)
	results := make([]storebrowse.Batch, len(batches))
	english := make([]storebrowse.Batch, len(batches))
	sem := make(chan struct{}, 6)
	var wg sync.WaitGroup
	for i, batch := range batches {
		if !acquireSem(ctx, sem) {
			break
		}
		wg.Go(func() {
			defer func() { <-sem }()
			results[i], _ = storebrowse.Fetch(ctx, client, batch, info.Region, "schinese", true, "")
		})
		if !acquireSem(ctx, sem) {
			break
		}
		wg.Go(func() {
			defer func() { <-sem }()
			english[i], _ = storebrowse.Fetch(ctx, client, batch, info.Region, "english", false, "")
		})
	}
	prices, err := h.loadPagePrices(ctx, ids)
	wg.Wait()
	info.DLC = info.DLC[:0]
	for i, batch := range batches {
		for _, id := range batch {
			item := results[i].Items[id]
			related, _ := item["related_items"].(map[string]any)
			if item["appid"] != nil && item["appid"] != float64(id) ||
				item["type"] != nil && storebrowse.GameType(item) != "DLC" ||
				related["parent_appid"] != nil && related["parent_appid"] != float64(info.AppID) {
				info.Partial = true
				continue
			}
			row := buyingDLC{AppID: id}
			if item["type"] != nil && related["parent_appid"] != nil && storebrowse.IsVisible(item) && !storebrowse.IsCountryRestricted(item) {
				row.readOffer(item)
				row.HeaderImage = storebrowse.HeaderImage(item)
				en := english[i].Items[id]
				parent, _ := en["related_items"].(map[string]any)
				if en["appid"] == float64(id) && parent["parent_appid"] == float64(info.AppID) && storebrowse.GameType(en) == "DLC" && storebrowse.IsVisible(en) && !storebrowse.IsCountryRestricted(en) {
					row.NameEn, _ = en["name"].(string)
				}
			}
			if row.Name == "" || err != nil {
				info.Partial = true
			}
			for _, p := range prices[id] {
				if row.PriceMinor != nil && p.regionCode == info.Region && p.priceStatus == "ok" &&
					p.currency != nil && *p.currency == info.Currency && p.price != nil && *p.price == *row.PriceMinor {
					row.CnyFen = p.cnyFen
					break
				}
			}
			info.DLC = append(info.DLC, row)
		}
	}
}

func (d *buyingDLC) readOffer(item storebrowse.Item) {
	d.Name, _ = item["name"].(string)
	// 地区现价可能继承自本体，必须有该附加内容自己的单卖选项。
	best, _ := item["best_purchase_option"].(map[string]any)
	if d.Name == "" || best["purchase_option_name"] != d.Name || best["included_game_count"] != 0.0 || best["must_purchase_as_set"] != false || best["bundleid"] != nil {
		return
	}
	pkg, _ := best["packageid"].(float64)
	price, _ := best["final_price_in_cents"].(string)
	minor, err := strconv.ParseInt(price, 10, 32)
	if pkg > 0 && err == nil && minor > 0 {
		d.PriceMinor = &minor
	}
}
