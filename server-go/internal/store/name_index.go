package store

import (
	"database/sql/driver"
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/mozillazg/go-pinyin"
	"modernc.org/sqlite"
)

// NameKey 让拼音、英文缩写和个人别名与原名分词互不干扰。
func NameKey(s string) string {
	key := strings.Map(func(r rune) rune {
		if r >= '！' && r <= '～' {
			r -= '！' - '!'
		}
		if r == 'ü' || r == 'Ü' {
			return 'v'
		}
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return unicode.ToLower(r)
		}
		return -1
	}, s)
	if key == "" {
		return ""
	}
	return "hxkey" + key
}

var latinPrefix = regexp.MustCompile("^[A-Za-z]{3,}$")

// 只在索引命中的个人别名中核对完整缩写，避免无关别名改变原名排序。
const AliasMatchesSQL = `SELECT appid FROM game_aliases
	WHERE appid IN (SELECT rowid FROM games_name_fts WHERE games_name_fts MATCH ?)
	AND instr(' ' || name_index('', '', '', aliases) || ' ', ' ' || ? || ' ') > 0`

func NameKeyMatch(q string) string {
	key := NameKey(q)
	if key == "" {
		return `""`
	}
	if latinPrefix.MatchString(q) {
		return key + "*"
	}
	return key
}

func nameIndexUDF(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
	name, en, cn := udfText(args[0]), udfText(args[1]), udfText(args[2])
	var aliases []string
	if raw := udfText(args[3]); raw != "" {
		if err := json.Unmarshal([]byte(raw), &aliases); err != nil {
			return nil, err
		}
	}
	keys := []string{nameBigram(name + " " + en + " " + cn)}
	add := func(s string) {
		if key := NameKey(s); key != "" && !slices.Contains(keys, key) {
			keys = append(keys, key)
		}
	}
	index := func(s string) {
		var full, initials strings.Builder
		var han, inWord bool
		for _, r := range s {
			switch {
			case unicode.Is(unicode.Han, r):
				if py := pinyin.SinglePinyin(r, pinyin.Args{}); len(py) > 0 {
					han = true
					full.WriteString(py[0])
					initials.WriteByte(py[0][0])
				}
				inWord = false
			case unicode.IsDigit(r):
				full.WriteRune(r)
				initials.WriteRune(r)
				inWord = false
			case unicode.IsLetter(r):
				full.WriteRune(r)
				if !inWord {
					initials.WriteRune(r)
				}
				inWord = true
			case r != '\'' && r != '’':
				inWord = false
			}
		}
		if han {
			add(full.String())
		}
		if initials.Len() > 1 {
			add(initials.String())
		}
	}
	index(name)
	if en != name {
		index(en)
	}
	if cn != name && cn != en {
		index(cn)
	}
	for _, alias := range aliases {
		add(alias)
		index(alias)
	}
	return strings.Join(keys, " "), nil
}
