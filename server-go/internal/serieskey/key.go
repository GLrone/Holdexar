package serieskey

import (
	"regexp"
	"strings"
)

var roman = map[string]string{
	"ii": "2", "iii": "3", "iv": "4", "vi": "6", "vii": "7", "viii": "8",
	"ix": "9", "xi": "11", "xii": "12", "xiii": "13", "xiv": "14", "xv": "15",
}

var forcedPrefixes = []struct {
	head   string
	series []string
}{
	{"crisis core final fantasy", []string{"final", "fantasy"}},
	{"lightning returns", []string{"final", "fantasy"}},
	{"stranger of paradise final fantasy", []string{"final", "fantasy"}},
	{"world of final fantasy", []string{"final", "fantasy"}},
	{"ender lilies", []string{"ender", "series"}},
	{"ender magnolia", []string{"ender", "series"}},
}

var genericMinor = map[string]bool{
	"of": true, "the": true, "a": true, "an": true, "and": true,
	"&": true, "to": true, "am": true,
}

var englishSplit = regexp.MustCompile(`[^a-z0-9]+`)
var chineseKeep = regexp.MustCompile(`[^\x{4e00}-\x{9fff}]+`)

func EnglishTokens(name string) []string {
	lowered := strings.ToLower(name)
	lowered = strings.ReplaceAll(lowered, "'", "")
	lowered = strings.ReplaceAll(lowered, "’", "")
	tokens := strings.Fields(englishSplit.ReplaceAllString(lowered, " "))
	for i, token := range tokens {
		if number, ok := roman[token]; ok {
			tokens[i] = number
		}
	}
	return tokens
}

func Chinese(name string) string {
	return chineseKeep.ReplaceAllString(name, "")
}

func Tokens(name string, nameEn *string) []string {
	if nameEn != nil && *nameEn != "" {
		name = *nameEn
	}
	tokens := EnglishTokens(name)
	joined := strings.Join(tokens, " ")
	for _, prefix := range forcedPrefixes {
		if strings.HasPrefix(joined, prefix.head) {
			return append(append([]string{}, prefix.series...), tokens[len(strings.Fields(prefix.head)):]...)
		}
	}
	return tokens
}

func IsGenericMinor(token string) bool {
	return genericMinor[token]
}

func AllDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func IsSequelNumber(token string) bool {
	return token != "0" && AllDigits(token)
}

const (
	EnglishFirst = iota
	EnglishSecond
	ChineseFirst
	BucketCount
)

// Bucket keys are persisted by SQLite. Change them together with the index version.
func Bucket(kind int, tokens []string, chinese string) string {
	switch kind {
	case EnglishFirst:
		if len(tokens) > 1 && (tokens[0] == "the" || tokens[0] == "a" || tokens[0] == "an") {
			return tokens[1]
		}
		if len(tokens) > 0 {
			return tokens[0]
		}
	case EnglishSecond:
		if len(tokens) > 1 && !IsGenericMinor(tokens[1]) && !AllDigits(tokens[1]) {
			return tokens[1]
		}
	case ChineseFirst:
		chars := []rune(chinese)
		if len(chars) >= 2 {
			return string(chars[:2])
		}
	}
	return ""
}
