package regions

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestFlagsIntegrity(t *testing.T) {
	seedsRaw, err := os.ReadFile(filepath.Join("..", "store", "bootstrap_seeds.sql"))
	if err != nil {
		t.Fatalf("读取 bootstrap_seeds.sql 失败: %v", err)
	}
	seedsText := string(seedsRaw)
	start := strings.Index(seedsText, `INSERT INTO "crawl_regions"`)
	end := strings.Index(seedsText, `INSERT INTO "fx_rates"`)
	if start < 0 || end <= start {
		t.Fatal("未定位到 crawl_regions 种子段")
	}
	regionRe := regexp.MustCompile(`(?m)^\('([a-z]{2})',\s*'`)
	matches := regionRe.FindAllStringSubmatch(seedsText[start:end], -1)
	if len(matches) == 0 {
		t.Fatal("未从 crawl_regions 种子段解析到区码")
	}

	flagsDir := filepath.Join("..", "..", "..", "web", "public", "flags")
	required := map[string]bool{"bd": true}
	for _, m := range matches {
		code := strings.ToLower(m[1])
		required[code] = true
		if _, err := os.Stat(filepath.Join(flagsDir, code+".png")); err != nil {
			t.Errorf("区服缺旗帜素材: %s.png", code)
		}
	}

	currenciesRaw, err := os.ReadFile(filepath.Join("..", "..", "..", "web", "src", "api", "currencies.ts"))
	if err != nil {
		t.Fatalf("读取 currencies.ts 失败: %v", err)
	}
	ccRe := regexp.MustCompile(`cc:\s*'([A-Za-z]{2})'`)
	for _, m := range ccRe.FindAllStringSubmatch(string(currenciesRaw), -1) {
		cc := strings.ToLower(m[1])
		required[cc] = true
		if _, err := os.Stat(filepath.Join(flagsDir, cc+".png")); err != nil {
			t.Errorf("币种表 cc 缺旗帜素材: %s.png", cc)
		}
	}

	entries, err := os.ReadDir(flagsDir)
	if err != nil {
		t.Fatalf("读取 flags 目录失败: %v", err)
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(strings.ToLower(entry.Name()), ".png") {
			continue
		}
		stem := strings.ToLower(strings.TrimSuffix(entry.Name(), filepath.Ext(entry.Name())))
		if !required[stem] {
			t.Errorf("flags/ 存在孤儿素材: %s", entry.Name())
		}
	}
}
