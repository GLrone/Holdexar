package games

import (
	"cmp"
	"context"
	"database/sql"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"holdexar/server-go/internal/edition"
)

type versionRegionPrice struct {
	Cents         int64   `json:"cents"`
	Formatted     string  `json:"formatted"`
	Discount      int64   `json:"discount"`
	CnyFen        *int64  `json:"cnyFen"`
	SubID         int64   `json:"subId"`
	RegionVariant *string `json:"regionVariant,omitempty"`
}

type gameVersionPrices struct {
	EditionKey string                        `json:"editionKey"`
	Label      *string                       `json:"label"`
	SubID      int64                         `json:"subId"`
	Suffix     *string                       `json:"suffix"`
	IsGold     bool                          `json:"isGold"`
	Regions    map[string]versionRegionPrice `json:"regions"`
}

type versionHistoryRow struct {
	region        string
	subID         int64
	suffix        *string
	isGold        bool
	isBundle      bool
	price         int64
	originalPrice *int64
	discount      *int64
	currency      *string
	cnyFen        *int64
	snapshotAt    string
	editionKey    string
	regionVariant *string
	isUpgrade     bool
}

type subCatalogMeta struct {
	editionKey    string
	label         *string
	regionVariant *string
	replacesSubID *int64
	isGold        bool
	isUpgrade     bool
}

func sqliteHasTable(ctx context.Context, db *sql.DB, name string) bool {
	var ok int
	err := db.QueryRowContext(ctx, "SELECT 1 FROM sqlite_schema WHERE type='table' AND name=?", name).Scan(&ok)
	return err == nil && ok == 1
}

func joinInt64s(vals []int64) string {
	parts := make([]string, len(vals))
	for i, v := range vals {
		parts[i] = strconv.FormatInt(v, 10)
	}
	return strings.Join(parts, ",")
}

func resolveSubChain(ctx context.Context, db *sql.DB, appid, subID int64) []int64 {
	if !sqliteHasTable(ctx, db, "edition_overrides") {
		return []int64{subID}
	}
	rows, err := db.QueryContext(ctx, `
		WITH RECURSIVE chain(s) AS (
			SELECT ?
			UNION
			SELECT o.replaces_sub_id FROM edition_overrides o JOIN chain c ON o.sub_id = c.s
			WHERE o.appid = ? AND o.replaces_sub_id IS NOT NULL
		)
		SELECT s FROM chain WHERE s > 0`, subID, appid)
	if err != nil {
		return []int64{subID}
	}
	defer rows.Close()
	out := []int64{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err == nil && id > 0 {
			out = append(out, id)
		}
	}
	if len(out) == 0 {
		return []int64{subID}
	}
	return out
}

func loadSubCatalogMeta(ctx context.Context, db *sql.DB, appid int64) (map[int64]subCatalogMeta, error) {
	out := map[int64]subCatalogMeta{}
	if sqliteHasTable(ctx, db, "game_sub_catalog") {
		rows, err := db.QueryContext(ctx, `
			SELECT sub_id, edition_key, edition_label, region_variant, is_gold, is_upgrade
			FROM game_sub_catalog WHERE appid=?`, appid)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var sub int64
			var key string
			var lbl, rv sql.NullString
			var gold, up int
			if err := rows.Scan(&sub, &key, &lbl, &rv, &gold, &up); err != nil {
				rows.Close()
				return nil, err
			}
			var lblPtr, rvPtr *string
			if lbl.Valid && lbl.String != "" {
				s := lbl.String
				lblPtr = &s
			}
			if rv.Valid && rv.String != "" {
				s := rv.String
				rvPtr = &s
			}
			out[sub] = subCatalogMeta{
				editionKey: key, label: lblPtr, regionVariant: rvPtr,
				isGold: gold != 0, isUpgrade: up != 0,
			}
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		rows.Close()
	}
	if sqliteHasTable(ctx, db, "edition_overrides") {
		rows, err := db.QueryContext(ctx, `
			SELECT sub_id, edition_key, edition_label, region_variant, replaces_sub_id
			FROM edition_overrides WHERE appid=?`, appid)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var sub int64
			var key string
			var lbl, rv sql.NullString
			var rep sql.NullInt64
			if err := rows.Scan(&sub, &key, &lbl, &rv, &rep); err != nil {
				rows.Close()
				return nil, err
			}
			cur := out[sub]
			if key != "" {
				cur.editionKey = key
				cur.isGold = key == "gold"
				cur.isUpgrade = false
			}
			if lbl.Valid && lbl.String != "" {
				s := lbl.String
				cur.label = &s
			} else if key == "standard" {
				cur.label = nil
			}
			if rv.Valid && rv.String != "" {
				s := rv.String
				cur.regionVariant = &s
			}
			if rep.Valid && rep.Int64 > 0 {
				v := rep.Int64
				cur.replacesSubID = &v
			}
			out[sub] = cur
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		rows.Close()
	}
	return out, nil
}

func (h *handler) handleVersions(w http.ResponseWriter, r *http.Request) {
	appid, err := parseAppID(r.PathValue("appid"))
	if err != nil {
		writeBadAppID(w)
		return
	}
	resp, err := h.gameVersions(r.Context(), appid)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, detailNull())
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func betterEditionWinner(a, b versionHistoryRow, currentSub int64) bool {
	// Newer snapshot beats stale rows to prevent stale sub entries from winning.
	if a.snapshotAt != b.snapshotAt {
		return a.snapshotAt > b.snapshotAt
	}
	// Within the same snapshot round, the active current-price sub_id aligns /versions with priceMatrix and /history.
	if currentSub > 0 && (a.subID == currentSub) != (b.subID == currentSub) {
		return a.subID == currentSub
	}
	ao, bo := int64(0), int64(0)
	if a.originalPrice != nil {
		ao = *a.originalPrice
	}
	if b.originalPrice != nil {
		bo = *b.originalPrice
	}
	if ao > 0 && bo > 0 && ao != bo {
		return ao < bo
	}
	if (ao > 0) != (bo > 0) {
		return ao > 0
	}
	return a.subID < b.subID
}

func loadCurrentSubByRegion(ctx context.Context, db *sql.DB, appid int64) map[string]int64 {
	out := map[string]int64{}
	rows, err := db.QueryContext(ctx, `
		SELECT UPPER(region_code), sub_id FROM game_current_prices
		WHERE appid=? AND price_status='ok' AND sub_id IS NOT NULL AND sub_id > 0`, appid)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var reg string
		var sub int64
		if err := rows.Scan(&reg, &sub); err == nil {
			out[reg] = sub
		}
	}
	return out
}

func (h *handler) gameVersions(ctx context.Context, appid int64) (map[string]any, error) {
	catMeta, err := loadSubCatalogMeta(ctx, h.db, appid)
	if err != nil {
		return nil, err
	}
	currentSubs := loadCurrentSubByRegion(ctx, h.db, appid)
	rows, err := h.db.QueryContext(ctx,
		`SELECT UPPER(region_code), sub_id, is_gold, version_suffix, COALESCE(is_bundle, 0), price,
		        original_price, discount_percent, currency, cny_fen, COALESCE(CAST(snapshot_at AS TEXT), '')
		 FROM game_price_history
		 WHERE appid=? AND price_status='ok' AND price IS NOT NULL AND price > 0
		   AND sub_id IS NOT NULL AND (product_unknown IS NULL OR product_unknown = 0)
		 ORDER BY snapshot_at ASC, id ASC`, appid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	type pairKey struct {
		region string
		subID  int64
	}
	latest := map[pairKey]versionHistoryRow{}
	pairOrder := []pairKey{}
	for rows.Next() {
		var it versionHistoryRow
		var gold, bundle sql.NullBool
		var subID sql.NullInt64
		if err = rows.Scan(&it.region, &subID, &gold, &it.suffix, &bundle, &it.price,
			&it.originalPrice, &it.discount, &it.currency, &it.cnyFen, &it.snapshotAt); err != nil {
			return nil, err
		}
		it.isGold, it.isBundle = gold.Bool, bundle.Bool
		it.subID = subID.Int64
		if it.isBundle {
			continue
		}
		pk := pairKey{it.region, it.subID}
		if prev, ok := latest[pk]; !ok {
			pairOrder = append(pairOrder, pk)
		} else if (it.suffix == nil || *it.suffix == "") && prev.suffix != nil && *prev.suffix != "" {
			it.suffix = prev.suffix
		}
		latest[pk] = it
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}

	rates, err := h.loadRates(ctx)
	if err != nil {
		return nil, err
	}

	// Enrich each latest (region, sub_id) with canonical edition identity.
	candidates := make([]versionHistoryRow, 0, len(pairOrder))
	for _, pk := range pairOrder {
		it := latest[pk]
		rawSuf := ""
		if it.suffix != nil {
			rawSuf = *it.suffix
		}
		info := edition.ClassifySuffix(rawSuf, it.isGold, false)
		it.editionKey = info.EditionKey
		if info.EditionLabel == "" {
			it.suffix = nil
		} else {
			lbl := info.EditionLabel
			it.suffix = &lbl
		}
		it.isGold = info.IsGold
		it.isUpgrade = info.IsUpgrade
		if info.RegionVariant != "" {
			rv := info.RegionVariant
			it.regionVariant = &rv
		}
		if m, ok := catMeta[it.subID]; ok {
			if m.editionKey != "" {
				it.editionKey = m.editionKey
			}
			it.suffix = m.label
			it.isGold = m.isGold
			it.isUpgrade = m.isUpgrade
			if m.regionVariant != nil {
				it.regionVariant = m.regionVariant
			}
		}
		if it.isUpgrade {
			continue
		}
		candidates = append(candidates, it)
	}

	// Group across regions by logical editionKey with strict same-region conflict guard:
	// at most one sub_id per (editionKey, region); losing same-region subs split to sub:<id>.
	type groupMeta struct {
		editionKey string
		suffix     *string
		isGold     bool
		cnSubID    int64
		minSubID   int64
		regions    map[string]versionHistoryRow
	}
	groups := map[string]*groupMeta{}
	var groupOrder []string

	byEdRegion := map[string]map[string][]versionHistoryRow{}
	for _, c := range candidates {
		if byEdRegion[c.editionKey] == nil {
			byEdRegion[c.editionKey] = map[string][]versionHistoryRow{}
		}
		byEdRegion[c.editionKey][c.region] = append(byEdRegion[c.editionKey][c.region], c)
	}

	addToGroup := func(gKey, edKey string, row versionHistoryRow) {
		g, ok := groups[gKey]
		if !ok {
			g = &groupMeta{
				editionKey: edKey,
				suffix:     row.suffix,
				isGold:     row.isGold,
				minSubID:   row.subID,
				regions:    map[string]versionHistoryRow{},
			}
			groups[gKey] = g
			groupOrder = append(groupOrder, gKey)
		}
		if row.subID < g.minSubID {
			g.minSubID = row.subID
		}
		if row.region == "CN" && g.cnSubID == 0 {
			g.cnSubID = row.subID
		}
		if g.suffix == nil && row.suffix != nil && *row.suffix != "" {
			g.suffix = row.suffix
		}
		g.isGold = g.isGold || row.isGold
		g.regions[row.region] = row
	}

	// Iterate in candidate arrival order so primary groups preserve deterministic order.
	assigned := map[pairKey]bool{}
	for _, c := range candidates {
		pk := pairKey{c.region, c.subID}
		if assigned[pk] {
			continue
		}
		peers := byEdRegion[c.editionKey][c.region]
		winner := peers[0]
		curSub := int64(0)
		if c.editionKey == "standard" {
			curSub = currentSubs[c.region]
		}
		for _, p := range peers[1:] {
			if betterEditionWinner(p, winner, curSub) {
				winner = p
			}
		}
		for _, p := range peers {
			assigned[pairKey{p.region, p.subID}] = true
			if p.subID == winner.subID {
				addToGroup(c.editionKey, c.editionKey, p)
			} else {
				addToGroup("sub:"+strconv.FormatInt(p.subID, 10), "sub:"+strconv.FormatInt(p.subID, 10), p)
			}
		}
	}

	versions := make([]gameVersionPrices, 0, len(groupOrder))
	for _, gKey := range groupOrder {
		g := groups[gKey]
		repSub := g.minSubID
		if g.cnSubID > 0 {
			repSub = g.cnSubID
		}
		regMap := make(map[string]versionRegionPrice, len(g.regions))
		for region, row := range g.regions {
			cnyFen := row.cnyFen
			if cnyFen == nil {
				currency := ""
				if row.currency != nil && *row.currency != "" {
					currency = *row.currency
				} else {
					currency = regionToCurrency[region]
				}
				if currency != "" {
					cnyFen = convertMinorToCnyFen(row.price, currency, rates)
				}
			}
			discount := int64(0)
			if row.discount != nil {
				discount = *row.discount
			}
			formatted := strconv.FormatInt(row.price, 10)
			if currency := regionToCurrency[region]; currency != "" {
				formatted = FormatMinorUnits(row.price, currency)
			}
			regMap[region] = versionRegionPrice{
				Cents: row.price, Formatted: formatted, Discount: discount, CnyFen: cnyFen,
				SubID: row.subID, RegionVariant: row.regionVariant,
			}
		}
		versions = append(versions, gameVersionPrices{
			EditionKey: g.editionKey,
			Label:      g.suffix,
			SubID:      repSub,
			Suffix:     g.suffix,
			IsGold:     g.isGold,
			Regions:    regMap,
		})
	}

	// Standard edition first, then by (suffix, isGold, subId).
	slices.SortStableFunc(versions, func(a, b gameVersionPrices) int {
		ka, kb := versionPriceKey(a), versionPriceKey(b)
		if c := cmp.Compare(ka.first, kb.first); c != 0 {
			return c
		}
		if c := cmp.Compare(ka.suffix, kb.suffix); c != 0 {
			return c
		}
		if ka.gold != kb.gold {
			if !ka.gold {
				return -1
			}
			return 1
		}
		return cmp.Compare(a.SubID, b.SubID)
	})
	return map[string]any{"versions": versions}, nil
}

type versionPriceSortKey struct {
	first  int
	suffix string
	gold   bool
}

func versionPriceKey(v gameVersionPrices) versionPriceSortKey {
	k := versionPriceSortKey{first: 1, gold: v.IsGold}
	if v.Suffix != nil {
		k.suffix = *v.Suffix
	}
	if v.EditionKey == "standard" || (k.suffix == "" && !v.IsGold && !strings.HasPrefix(v.EditionKey, "sub:")) {
		k.first = 0
	}
	return k
}
