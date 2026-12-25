package edition

import (
	"cmp"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"golang.org/x/net/html"
)

const AddOnKey = "addon"

// Info describes the canonical logical identity and physical qualifiers of a purchase option.
type Info struct {
	EditionKey    string
	EditionLabel  string
	RegionVariant string
	IsGold        bool
	IsUpgrade     bool
}

type editionAlias struct {
	phrase string
	key    string
	label  string
}

var (
	languageTailRE   = regexp.MustCompile(`(?i)\s*[\(\[]\s*(?:EN/CN|[A-Za-z]{4,}(?:\s*/\s*[A-Za-z]{4,})+)\s*[\)\]]\s*$`)
	regionParenRE    = regexp.MustCompile(`(?i)\s*[\(\[]\s*(WW|EMEA|RU/CIS|RU\s*/\s*CIS|RU|CIS|CN|SC|TC|Asia|ROW|LATAM|JP|DE|AU|NA|EU|US|KR|SEA|SA|TR|Global|Worldwide|International|Rest of World|Non-Japan|Low Violence|No Violence)\s*[\)\]]\s*$`)
	regionTailWordRE = regexp.MustCompile(`(?i)\s+(RU/CIS|RU\s+CIS|WW|EMEA|ROW|LATAM|RU)$`)
	prepurchaseRE    = regexp.MustCompile(`(?i)(?:\s*[-–—:,]?\s*\bwith\s+pre-purchase\s+bonus\b|\s*[\(\[]\s*pre-?purchase\s*[\)\]]|\s*[-–—:,]?\s*\bpre-purchase\s+bonus\b)\s*$`)
	currencyRE       = regexp.MustCompile(`(?i)руб\.?|р\.|kr|zł|Kč|Ft|дин|lei|лв|kn|ман\.?|Rp|KD|SR|QR|RM|S/\.?|\$U|CHF|USD|EUR|GBP|RUB|KZT|UAH|TRY|INR|BRL|IDR|JPY|TWD|HKD|SGD|CNY|CLP|COP|PEN|AED|SAR|QAR|KWD|BHD|OMR|JOD|ILS|ZAR|MYR|THB|PHP|VND|NZD|AUD|CAD|DKK|NOK|PLN|SEK|ARS|MXN|UYU|KRW|HUF`)
	prefixCurrencyRE = regexp.MustCompile(`^[A-Za-z]{1,4}\$|^[A-Za-z]{1,2}[\s\d/]`)
	priceDigitsRE    = regexp.MustCompile(`^\s*\d[\d.,\s]*-{0,2}\s*$`)
	upgradeRE        = regexp.MustCompile(`(?i)(?:\bupgrade\b|\bseason\s+pass\b|\bdlc\s+(?:pack|collection|bundle|set)\b|\b(?:2|3|4|two|three|four)[- ]pack\b|\bdouble\s+pack\b|\bsubscription\b|\bmembership\b|\bcommercial\s+license\b|\bmultiplayer\s+standalone\b|\bshark\s+card\b|^\(\s*\d+\s*(?:month|year)s?\s*\)$|^\d+\s*(?:month|year)s?$|^\+\s*(?:soundtrack|season\s+pass)\b|^with\s+artbook$|^soundtrack$|^ost$)`)
	trailingSlashRE  = regexp.MustCompile(`^/\s*`)

	standardAliases = map[string]bool{
		"":                         true,
		"standard edition":         true,
		"standard digital edition": true,
		"standard":                 true,
		"标准版":                      true,
		"steam edition":            true,
	}

	canonicalEditions = []editionAlias{
		{"standard edition", "standard", ""},
		{"standard digital edition", "standard", ""},
		{"标准版", "standard", ""},
		{"super deluxe edition", "super_deluxe", "Super Deluxe Edition"},
		{"super deluxe", "super_deluxe", "Super Deluxe Edition"},
		{"premium deluxe edition", "premium_deluxe", "Premium Deluxe Edition"},
		{"ultimate deluxe edition", "ultimate_deluxe", "Ultimate Deluxe Edition"},
		{"special digital deluxe edition", "special_deluxe", "Special Digital Deluxe Edition"},
		{"digital deluxe edition", "deluxe", "Digital Deluxe Edition"},
		{"digital deluxe version", "deluxe", "Digital Deluxe Edition"},
		{"digital deluxe", "deluxe", "Digital Deluxe Edition"},
		{"数字豪华版", "deluxe", "Digital Deluxe Edition"},
		{"deluxe edition", "deluxe", "Deluxe Edition"},
		{"deluxe pack", "deluxe", "Deluxe Edition"},
		{"deluxe kit", "deluxe", "Deluxe Edition"},
		{"deluxe", "deluxe", "Deluxe Edition"},
		{"豪华版", "deluxe", "Deluxe Edition"},
		{"ultimate edition", "ultimate", "Ultimate Edition"},
		{"ultimate pack", "ultimate", "Ultimate Edition"},
		{"ultimate", "ultimate", "Ultimate Edition"},
		{"终极版", "ultimate", "Ultimate Edition"},
		{"gold edition", "gold", "Gold Edition"},
		{"黄金版", "gold", "Gold Edition"},
		{"gold", "gold", "Gold Edition"},
		{"game of the year edition", "goty", "Game of the Year Edition"},
		{"goty edition", "goty", "GOTY Edition"},
		{"game of the year", "goty", "Game of the Year Edition"},
		{"年度版", "goty", "Game of the Year Edition"},
		{"definitive edition", "definitive", "Definitive Edition"},
		{"决定版", "definitive", "Definitive Edition"},
		{"complete edition", "complete", "Complete Edition"},
		{"完全版", "complete", "Complete Edition"},
		{"complete collection", "complete", "Complete Collection"},
		{"complete pack", "complete", "Complete Pack"},
		{"digital premium edition", "premium", "Digital Premium Edition"},
		{"premium plus edition", "premium_plus", "Premium Plus Edition"},
		{"premium edition", "premium", "Premium Edition"},
		{"steam special edition", "special", "Steam Special Edition"},
		{"special edition", "special", "Special Edition"},
		{"anniversary edition", "anniversary", "Anniversary Edition"},
		{"collector's edition", "collectors", "Collector's Edition"},
		{"legendary edition", "legendary", "Legendary Edition"},
		{"legend edition", "legendary", "Legend Edition"},
		{"enhanced edition", "enhanced", "Enhanced Edition"},
		{"supporter's edition", "supporter", "Supporter's Edition"},
		{"supporter edition", "supporter", "Supporter Edition"},
		{"starter edition", "starter", "Starter Edition"},
		{"starter editon", "starter", "Starter Edition"},
		{"starter deluxe edition", "starter_deluxe", "Starter Deluxe Edition"},
		{"year one edition", "year_one", "Year One Edition"},
		{"year 1 edition", "year_one", "Year 1 Edition"},
		{"royal edition", "royal", "Royal Edition"},
		{"prime edition", "prime", "Prime Edition"},
		{"pro edition", "pro", "Pro Edition"},
	}

	fallbackEditionKeys = []string{
		"game of the year edition", "goty edition", "digital deluxe edition",
		"super deluxe edition", "premium deluxe edition", "deluxe edition",
		"ultimate edition", "gold edition", "special edition", "premium edition",
		"complete edition", "definitive edition", "enhanced edition",
		"anniversary edition", "collector's edition", "legendary edition",
		"year one edition", "year 1 edition", "royal edition", "prime edition",
	}
)

func init() {
	slices.SortStableFunc(fallbackEditionKeys, func(a, b string) int { return cmp.Compare(len(b), len(a)) })
}

func IsGold(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	if strings.Contains(lower, "commercial license") {
		return false
	}
	return strings.Contains(lower, "gold edition") || strings.Contains(name, "黄金版") || lower == "gold"
}

func priceSegment(s string) bool {
	marked := currencyRE.MatchString(s)
	cleaned := currencyRE.ReplaceAllString(s, "")
	if prefixCurrencyRE.MatchString(cleaned) {
		marked = true
		prefix := prefixCurrencyRE.FindString(cleaned)
		cleaned = cleaned[len(prefix):]
		if len(prefix) > 0 {
			last := prefix[len(prefix)-1]
			if last >= '0' && last <= '9' {
				cleaned = string(last) + cleaned
			}
		}
	}
	cleaned = strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Sc, r) {
			marked = true
			return -1
		}
		return r
	}, cleaned)
	return marked && priceDigitsRE.MatchString(cleaned)
}

func stripOptionHTML(option string) string {
	if !strings.ContainsAny(option, "<&") {
		return strings.TrimSpace(strings.ReplaceAll(option, "\u00a0", " "))
	}
	doc, err := html.Parse(strings.NewReader(option))
	if err != nil {
		return strings.TrimSpace(strings.ReplaceAll(option, "\u00a0", " "))
	}
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		switch n.Type {
		case html.TextNode:
			b.WriteString(n.Data)
			return
		case html.ElementNode:
			switch strings.ToLower(n.Data) {
			case "span", "script", "style":
				return
			case "br":
				b.WriteByte(' ')
				return
			}
		}
		for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
			walk(ch)
		}
	}
	walk(doc)
	return strings.TrimSpace(strings.ReplaceAll(b.String(), "\u00a0", " "))
}

func cleanOptionTitle(option string) string {
	cleaned := stripOptionHTML(option)
	segments := strings.Split(cleaned, " - ")
	for i := range segments {
		segments[i] = strings.TrimSpace(segments[i])
	}
	for len(segments) > 1 && priceSegment(segments[len(segments)-1]) {
		segments = segments[:len(segments)-1]
	}
	var kept []string
	for _, s := range segments {
		if s != "" {
			kept = append(kept, s)
		}
	}
	return strings.TrimSpace(strings.Join(kept, " - "))
}

func foldBaseText(s string) string {
	s = strings.ReplaceAll(s, "™", "")
	s = strings.ReplaceAll(s, "®", "")
	s = strings.ReplaceAll(s, "©", "")
	s = strings.ReplaceAll(s, "–", "-")
	s = strings.ReplaceAll(s, "—", "-")
	s = strings.ReplaceAll(s, "：", ":")
	s = strings.ReplaceAll(s, "’", "'")
	return strings.ToLower(strings.Join(strings.Fields(strings.TrimSpace(s)), " "))
}

func stripTitlePrefix(name, nameEn string) (string, bool) {
	if name == "" || nameEn == "" {
		return "", false
	}
	lower := strings.ToLower(strings.TrimSpace(languageTailRE.ReplaceAllString(name, "")))
	base := strings.ToLower(strings.TrimSpace(languageTailRE.ReplaceAllString(nameEn, "")))
	if lower == base {
		return "", true
	}
	for _, sep := range []string{" ", ":", "："} {
		if strings.HasPrefix(lower, base+sep) {
			runes := []rune(name)
			offset := len([]rune(nameEn)) + len([]rune(sep))
			if offset <= len(runes) {
				return strings.TrimSpace(strings.Trim(string(runes[offset:]), " -–—:：")), true
			}
		}
	}
	fName := foldBaseText(languageTailRE.ReplaceAllString(name, ""))
	fBase := foldBaseText(languageTailRE.ReplaceAllString(nameEn, ""))
	if fBase != "" {
		if fName == fBase {
			return "", true
		}
		for _, sep := range []string{" ", ":", " - "} {
			if strings.HasPrefix(fName, fBase+sep) {
				if rest, ok := stripFoldedPrefixRaw(name, fBase); ok {
					return strings.TrimSpace(strings.Trim(rest, " -–—:：")), true
				}
			}
		}
		if idx := strings.Index(fName, " / "+fBase); idx > 0 {
			rest := strings.TrimSpace(fName[idx+len(" / "+fBase):])
			return strings.TrimSpace(strings.Trim(rest, " -–—:：")), true
		}
	}
	return "", false
}

func stripFoldedPrefixRaw(raw, foldedBase string) (string, bool) {
	target := strings.ReplaceAll(foldedBase, " ", "")
	ti := 0
	tRunes := []rune(target)
	rRunes := []rune(raw)
	i := 0
	for i < len(rRunes) && ti < len(tRunes) {
		r := unicode.ToLower(rRunes[i])
		if r == '™' || r == '®' || r == '©' || unicode.IsSpace(r) {
			i++
			continue
		}
		switch r {
		case '–', '—':
			r = '-'
		case '：':
			r = ':'
		case '’':
			r = '\''
		}
		if r == tRunes[ti] {
			ti++
			i++
			continue
		}
		return "", false
	}
	if ti < len(tRunes) {
		return "", false
	}
	return string(rRunes[i:]), true
}

func stripRegionAndBonusTags(s string) (clean, regionVariant string) {
	clean = strings.TrimSpace(s)
	var variants []string
	for {
		if loc := regionParenRE.FindStringSubmatchIndex(clean); loc != nil {
			tag := strings.TrimSpace(clean[loc[2]:loc[3]])
			variants = append([]string{normalizeRegionVariant(tag)}, variants...)
			clean = strings.TrimSpace(clean[:loc[0]])
			continue
		}
		trimmed := languageTailRE.ReplaceAllString(clean, "")
		if trimmed != clean {
			clean = strings.TrimSpace(trimmed)
			continue
		}
		trimmed = prepurchaseRE.ReplaceAllString(clean, "")
		if trimmed != clean {
			clean = strings.TrimSpace(trimmed)
			continue
		}
		if loc := regionTailWordRE.FindStringSubmatchIndex(clean); loc != nil {
			tag := strings.TrimSpace(clean[loc[2]:loc[3]])
			variants = append([]string{normalizeRegionVariant(tag)}, variants...)
			clean = strings.TrimSpace(clean[:loc[0]])
			continue
		}
		break
	}
	if v := standaloneRegionVariant(clean); v != "" {
		variants = append(variants, v)
		clean = ""
	}
	clean = strings.TrimSpace(strings.Trim(clean, "-–—:："))
	return clean, strings.Join(variants, "/")
}

func standaloneRegionVariant(s string) string {
	switch strings.ToUpper(strings.TrimSpace(s)) {
	case "RU", "RU CIS", "RU/CIS", "CIS", "WW", "EMEA", "ROW", "NON-JAPAN", "[NON-JAPAN]":
		return normalizeRegionVariant(s)
	}
	return ""
}

func normalizeRegionVariant(tag string) string {
	u := strings.ToUpper(strings.TrimSpace(strings.Trim(tag, "[]()")))
	switch u {
	case "RU CIS", "RU / CIS":
		return "RU/CIS"
	case "NON-JAPAN":
		return "non-JAPAN"
	case "LOW VIOLENCE":
		return "Low Violence"
	case "NO VIOLENCE":
		return "No Violence"
	}
	return strings.TrimSpace(strings.Trim(tag, "[]()"))
}

func stripAltSlashPrefix(suffix string) string {
	if trailingSlashRE.MatchString(suffix) {
		rest := trailingSlashRE.ReplaceAllString(suffix, "")
		lower := strings.ToLower(rest)
		for _, a := range canonicalEditions {
			if strings.HasSuffix(lower, " "+a.phrase) || lower == a.phrase {
				return rest[len(rest)-len(a.phrase):]
			}
		}
	}
	return suffix
}

func editionSlug(label string) string {
	var b strings.Builder
	prevUnderscore := true
	for _, r := range strings.ToLower(label) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
			prevUnderscore = false
		} else if !prevUnderscore {
			b.WriteByte('_')
			prevUnderscore = true
		}
	}
	return strings.Trim(b.String(), "_")
}

func isUpgradeText(rawSuffix, cleanOption string) bool {
	lowerOpt := strings.ToLower(cleanOption)
	if IsGold(cleanOption) && strings.Contains(lowerOpt, "commercial license") {
		return true
	}
	lowerRaw := strings.ToLower(rawSuffix)
	if strings.Contains(lowerRaw, "includes ") &&
		(strings.Contains(lowerRaw, "deluxe") ||
			strings.Contains(lowerRaw, "collector") ||
			strings.Contains(lowerRaw, "gold") ||
			strings.Contains(lowerRaw, "ultimate")) {
		return false
	}
	return upgradeRE.MatchString(strings.TrimSpace(rawSuffix))
}

// ClassifySuffix normalizes an extracted edition suffix string into canonical identity.
func ClassifySuffix(rawSuffix string, isGoldHint, isBundle bool) Info {
	if isBundle {
		cleanSuffix, regionVar := stripRegionAndBonusTags(rawSuffix)
		return Info{
			EditionKey:    "bundle",
			EditionLabel:  cleanSuffix,
			RegionVariant: regionVar,
			IsGold:        isGoldHint || IsGold(cleanSuffix),
		}
	}
	cleanSuffix, regionVar := stripRegionAndBonusTags(rawSuffix)
	cleanSuffix = stripAltSlashPrefix(cleanSuffix)
	isUp := isUpgradeText(cleanSuffix, rawSuffix)
	lowerSuffix := strings.ToLower(strings.TrimSpace(cleanSuffix))
	if standardAliases[lowerSuffix] {
		if isGoldHint {
			return Info{
				EditionKey:    "gold",
				EditionLabel:  "Gold Edition",
				RegionVariant: regionVar,
				IsGold:        true,
				IsUpgrade:     isUp,
			}
		}
		return Info{
			EditionKey:    "standard",
			RegionVariant: regionVar,
			IsUpgrade:     isUp,
		}
	}
	if !isUp {
		for _, a := range canonicalEditions {
			if lowerSuffix == a.phrase {
				return Info{
					EditionKey:    a.key,
					EditionLabel:  a.label,
					RegionVariant: regionVar,
					IsGold:        a.key == "gold" || isGoldHint,
				}
			}
		}
	}
	label := cleanSuffix
	key := "custom:" + editionSlug(label)
	if key == "custom:" {
		key = "custom"
	}
	return Info{
		EditionKey:    key,
		EditionLabel:  label,
		RegionVariant: regionVar,
		IsGold:        isGoldHint || IsGold(cleanSuffix),
		IsUpgrade:     isUp,
	}
}

// Classify converts a Steam purchase option name into canonical edition identity and metadata.
func Classify(option, nameEn string, isBundle bool) Info {
	name := cleanOptionTitle(option)
	if name == "" {
		if isBundle {
			return Info{EditionKey: "bundle"}
		}
		return Info{EditionKey: "standard"}
	}
	noTags, regionVar := stripRegionAndBonusTags(name)
	if nameEn != "" && foldBaseText(noTags) == foldBaseText(languageTailRE.ReplaceAllString(nameEn, "")) {
		return Info{
			EditionKey:    "standard",
			RegionVariant: regionVar,
			IsUpgrade:     isUpgradeText(noTags, name),
		}
	}

	rawSuffix, prefixMatched := stripTitlePrefix(name, nameEn)
	if prefixMatched {
		info := ClassifySuffix(rawSuffix, false, isBundle)
		if regionVar != "" {
			if info.RegionVariant == "" {
				info.RegionVariant = regionVar
			} else if !strings.Contains(info.RegionVariant, regionVar) {
				info.RegionVariant = regionVar + "/" + info.RegionVariant
			}
		}
		return info
	}

	lowerClean := strings.ToLower(noTags)
	for _, key := range fallbackEditionKeys {
		if strings.Contains(lowerClean, key) {
			for _, a := range canonicalEditions {
				if a.phrase == key {
					return Info{
						EditionKey:    a.key,
						EditionLabel:  a.label,
						RegionVariant: regionVar,
						IsGold:        a.key == "gold" && !strings.Contains(lowerClean, "commercial license"),
						IsUpgrade:     isUpgradeText(key, name) || isUpgradeText(noTags, name),
					}
				}
			}
		}
	}
	if IsGold(name) {
		return Info{
			EditionKey:    "gold",
			EditionLabel:  "Gold Edition",
			RegionVariant: regionVar,
			IsGold:        true,
			IsUpgrade:     isUpgradeText(name, name),
		}
	}
	if strings.Contains(lowerClean, "commercial license") || isUpgradeText(noTags, name) {
		return Info{
			EditionKey:    "custom:" + editionSlug(noTags),
			EditionLabel:  noTags,
			RegionVariant: regionVar,
			IsUpgrade:     true,
		}
	}
	return Info{
		EditionKey:    "standard",
		RegionVariant: regionVar,
	}
}
