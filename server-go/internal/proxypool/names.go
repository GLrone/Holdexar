package proxypool

import "strings"

func NameKeys(name string) []string {
	text := strings.TrimSpace(name)
	if text == "" {
		return nil
	}
	keys := []string{text}
	if base := nameBase(text); base != "" && base != text {
		keys = append(keys, base)
	}
	return keys
}
