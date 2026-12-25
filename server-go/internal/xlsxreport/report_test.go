package xlsxreport

import (
	"archive/zip"
	"context"
	"database/sql"
	"encoding/xml"
	"io"
	"strings"
	"testing"

	_ "modernc.org/sqlite"
)

func setupTestDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	stmts := []string{
		`CREATE TABLE crawl_regions (code TEXT PRIMARY KEY, name TEXT, currency TEXT, enabled INTEGER, sort INTEGER)`,
		`CREATE TABLE fx_rates (currency_code TEXT PRIMARY KEY, rate_to_cny REAL)`,
		`CREATE TABLE catalog_removals (appid INTEGER PRIMARY KEY, reason TEXT)`,
		`CREATE TABLE games (
			appid INTEGER PRIMARY KEY, name TEXT, name_cn TEXT, name_en TEXT, type TEXT,
			store_url TEXT, positive_rate INTEGER, positive_reviews INTEGER, review_count INTEGER,
			hl_flag INTEGER, series_id TEXT, removed_at TEXT, is_imported INTEGER NOT NULL DEFAULT 0
		)`,
		`CREATE TABLE game_current_prices (
			appid INTEGER, region_code TEXT, currency TEXT, price INTEGER,
			discount_percent INTEGER, price_status TEXT, cny_fen INTEGER, steam_answer TEXT
		)`,
		`INSERT INTO crawl_regions VALUES
			('cn','中国','CNY',1,0),('ua','乌克兰','UAH',1,1),('tw','中国台湾','TWD',1,2),('pk','南亚','USD',1,3),('us','美国','USD',0,9)`,
		`INSERT INTO fx_rates VALUES ('UAH',0.17),('TWD',0.22),('USD',7.2)`,
		`INSERT INTO games VALUES
			(100,'Alpha','阿尔法','Alpha','GAME',NULL,9500,9500,10000,1,'AlphaSeries',NULL,0),
			(101,'Alpha 2','阿尔法2','Alpha 2','DLC',NULL,8000,400,500,0,'AlphaSeries',NULL,0),
			(200,'LockedGame','锁区游戏','LockedGame','GAME',NULL,9000,1800,2000,0,'',NULL,0),
			(300,'PaidZeroEA','付费混零','PaidZeroEA','GAME',NULL,8800,880,1000,0,'',NULL,0),
			(350,'PureF2P','纯免费','PureF2P','GAME',NULL,8500,850,1000,0,'',NULL,0),
			(400,'ComingSoon','未发行','ComingSoon','COMING_SOON',NULL,0,0,0,0,'',NULL,0),
			(500,'RemovedGame','已移除','RemovedGame','GAME',NULL,9000,90,100,0,'',NULL,0)`,
		`INSERT INTO catalog_removals VALUES (500,'user')`,
		`INSERT INTO game_current_prices VALUES
			(100,'CN','CNY',20000,50,'ok',20000,'ok'),
			(100,'UA','UAH',80000,50,'ok',13600,'ok'),
			(100,'TW','TWD',70000,50,'ok',15400,'ok'),
			(100,'PK','USD',2000,50,'ok',14400,'ok'),
			(101,'CN','CNY',10000,0,'ok',10000,'ok'),
			(101,'UA','UAH',50000,0,'ok',NULL,'ok'),
			(200,'CN','CNY',NULL,0,'locked',NULL,'locked'),
			(200,'UA','UAH',40000,40,'ok',6800,'ok'),
			(200,'TW','TWD',NULL,0,'missing',NULL,''),
			(300,'CN','CNY',12400,50,'ok',12400,'ok'),
			(300,'UA','UAH',0,0,'ok',0,'ok'),
			(300,'TW','TWD',70000,50,'ok',15400,'ok'),
			(350,'CN','CNY',0,0,'ok',0,'free'),
			(350,'UA','UAH',0,0,'ok',0,'free')`,
	}
	for _, s := range stmts {
		if _, err := db.Exec(s); err != nil {
			t.Fatalf("seed failed: %v", err)
		}
	}
	return db
}

func readZipEntries(t *testing.T, path string) map[string]string {
	t.Helper()
	zr, err := zip.OpenReader(path)
	if err != nil {
		t.Fatalf("open zip %s: %v", path, err)
	}
	defer zr.Close()
	out := make(map[string]string, len(zr.File))
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatalf("open entry %s: %v", f.Name, err)
		}
		raw, err := io.ReadAll(rc)
		_ = rc.Close()
		if err != nil {
			t.Fatalf("read entry %s: %v", f.Name, err)
		}
		out[f.Name] = string(raw)
	}
	return out
}

func TestCreateXlsxCustomNameAndOpenXMLValidity(t *testing.T) {
	db := setupTestDB(t)
	dir := t.TempDir()

	res, err := Create(context.Background(), db, dir, Options{
		FileName:  "2026 夏促比价表",
		Author:    "测试署名",
		OnlyGames: true,
	})
	if err != nil {
		t.Fatalf("Create failed: %v", err)
	}
	if res.Name != "2026 夏促比价表.xlsx" {
		t.Fatalf("unexpected name: %q", res.Name)
	}
	if res.GameCount != 5 || res.RegionCount != 4 || res.SheetCount < 4 {
		t.Fatalf("unexpected stats: %+v", res)
	}

	entries := readZipEntries(t, res.Path)
	for name, body := range entries {
		if !strings.HasSuffix(name, ".xml") && !strings.HasSuffix(name, ".rels") {
			continue
		}
		dec := xml.NewDecoder(strings.NewReader(body))
		for {
			_, tokErr := dec.Token()
			if tokErr == io.EOF {
				break
			}
			if tokErr != nil {
				t.Fatalf("invalid xml in %s: %v", name, tokErr)
			}
		}
	}
	if !strings.Contains(entries["docProps/core.xml"], "<dc:creator>测试署名</dc:creator>") {
		t.Fatalf("missing creator metadata: %s", entries["docProps/core.xml"])
	}
	sheet1 := entries["xl/worksheets/sheet1.xml"]
	for _, want := range []string{
		`topLeftCell="C2"`,
		`HYPERLINK(&#34;https://store.steampowered.com/app/100/&#34;, &#34;STEAM商品页&#34;)`,
		`锁区`,
		`-40%`,
		`&amp;C&amp;KC0C0C0@ 测试署名`,
		`@测试署名 `,
	} {
		if !strings.Contains(sheet1, want) {
			t.Errorf("sheet1 missing %q", want)
		}
	}
	if !strings.Contains(entries["xl/tables/table1.xml"], `name="TableStyleMedium9"`) {
		t.Fatalf("missing TableStyleMedium9 in table1.xml")
	}

	// 同名二次生成自动去重
	res2, err := Create(context.Background(), db, dir, Options{FileName: "2026 夏促比价表.xlsx", OnlyGames: true})
	if err != nil {
		t.Fatalf("second Create failed: %v", err)
	}
	if res2.Name != "2026 夏促比价表-1.xlsx" {
		t.Fatalf("expected deduplicated name, got %q", res2.Name)
	}

	// 打包分地区 ZIP
	resZip, err := Create(context.Background(), db, dir, Options{
		FileName:             "分地区打包",
		OnlyGames:            true,
		IncludeRegionalSplit: true,
	})
	if err != nil {
		t.Fatalf("Create zip failed: %v", err)
	}
	if resZip.Name != "分地区打包.zip" {
		t.Fatalf("unexpected zip name: %q", resZip.Name)
	}
	zipEntries := readZipEntries(t, resZip.Path)
	if _, ok := zipEntries["分地区打包.xlsx"]; !ok {
		t.Fatalf("split zip missing summary workbook")
	}
	if _, ok := zipEntries["乌克兰/乌克兰_games.xlsx"]; !ok {
		t.Fatalf("split zip missing regional workbook")
	}
	if len(List(dir)) != 3 {
		t.Fatalf("List expected 3 items, got %d", len(List(dir)))
	}
}

func TestSafeReportPath(t *testing.T) {
	dir := t.TempDir()
	for _, bad := range []string{"", "../a.xlsx", "a/b.xlsx", `a\b.xlsx`, "a:b.xlsx", "CON.xlsx", "a.html", ".xlsx"} {
		if _, err := SafeReportPath(dir, bad); err == nil {
			t.Fatalf("bad path %q was accepted", bad)
		}
	}
	for _, good := range []string{"holdexar-prices-20261221.xlsx", "2026 夏促比价表.xlsx", "分地区打包.zip"} {
		if _, err := SafeReportPath(dir, good); err != nil {
			t.Fatalf("valid path %q rejected: %v", good, err)
		}
	}
}
