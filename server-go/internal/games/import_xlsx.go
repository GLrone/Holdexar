package games

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"math"
	"path"
	"strconv"
	"strings"
)

const (
	maxXLSXMemberBytes = 64 << 20
	maxXLSXTotalBytes  = 256 << 20
)

type xlsxWorkbook struct {
	Sheets []struct {
		Name string `xml:"name,attr"`
		RID  string `xml:"http://schemas.openxmlformats.org/officeDocument/2006/relationships id,attr"`
	} `xml:"sheets>sheet"`
}

type xlsxRels struct {
	Relationships []struct {
		ID     string `xml:"Id,attr"`
		Target string `xml:"Target,attr"`
	} `xml:"Relationship"`
}

type xlsxSharedStrings struct {
	Items []struct {
		T string `xml:"t"`
		R []struct {
			T string `xml:"t"`
		} `xml:"r"`
	} `xml:"si"`
}

func readZipMemberBounded(f *zip.File, budget *int64) ([]byte, error) {
	if f.UncompressedSize64 > maxXLSXMemberBytes {
		return nil, fmt.Errorf("表格内部文件过大: %s", f.Name)
	}
	rc, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	limit := int64(maxXLSXMemberBytes)
	if *budget < limit {
		limit = *budget
	}
	data, err := io.ReadAll(io.LimitReader(rc, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("表格解压内容超出上限")
	}
	*budget -= int64(len(data))
	return data, nil
}

func readXLSXSharedStrings(files map[string]*zip.File, budget *int64) ([]string, error) {
	f := files["xl/sharedstrings.xml"]
	if f == nil {
		return nil, nil
	}
	raw, err := readZipMemberBounded(f, budget)
	if err != nil {
		return nil, err
	}
	var doc xlsxSharedStrings
	if err := xml.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("解析共享字符串表失败: %w", err)
	}
	out := make([]string, len(doc.Items))
	for i, si := range doc.Items {
		if len(si.R) > 0 {
			var b strings.Builder
			for _, run := range si.R {
				b.WriteString(run.T)
			}
			out[i] = b.String()
		} else {
			out[i] = si.T
		}
	}
	return out, nil
}

func findXLSXTargetSheet(files map[string]*zip.File, budget *int64) (*zip.File, error) {
	wbFile := files["xl/workbook.xml"]
	if wbFile == nil {
		return nil, errors.New("缺少 xl/workbook.xml，不是有效的 Excel 文件")
	}
	wbRaw, err := readZipMemberBounded(wbFile, budget)
	if err != nil {
		return nil, err
	}
	var wb xlsxWorkbook
	if err := xml.Unmarshal(wbRaw, &wb); err != nil {
		return nil, fmt.Errorf("解析工作簿结构失败: %w", err)
	}
	if len(wb.Sheets) == 0 {
		return nil, errors.New("Excel 文件不包含任何工作表")
	}
	relMap := map[string]string{}
	if relFile := files["xl/_rels/workbook.xml.rels"]; relFile != nil {
		relRaw, err := readZipMemberBounded(relFile, budget)
		if err != nil {
			return nil, err
		}
		var rels xlsxRels
		if err := xml.Unmarshal(relRaw, &rels); err != nil {
			return nil, fmt.Errorf("解析工作表关联失败: %w", err)
		}
		for _, r := range rels.Relationships {
			relMap[r.ID] = r.Target
		}
	}
	chosen := wb.Sheets[0]
	for _, s := range wb.Sheets {
		if strings.EqualFold(strings.TrimSpace(s.Name), "ALL") {
			chosen = s
			break
		}
	}
	target := relMap[chosen.RID]
	if target == "" {
		return nil, errors.New("未能定位目标工作表")
	}
	target = strings.TrimPrefix(strings.ReplaceAll(target, "\\", "/"), "/")
	if !strings.HasPrefix(strings.ToLower(target), "xl/") {
		target = path.Join("xl", target)
	}
	f := files[strings.ToLower(target)]
	if f == nil {
		return nil, fmt.Errorf("缺少工作表文件: %s", target)
	}
	return f, nil
}

func xlsxColIndex(cellRef string) int {
	col := 0
	for i := 0; i < len(cellRef); i++ {
		ch := cellRef[i]
		if ch >= 'A' && ch <= 'Z' {
			col = col*26 + int(ch-'A'+1)
		} else if ch >= 'a' && ch <= 'z' {
			col = col*26 + int(ch-'a'+1)
		} else {
			break
		}
	}
	if col == 0 {
		return -1
	}
	return col - 1
}

func parseXLSXRows(raw []byte, shared []string) ([][]string, error) {
	dec := xml.NewDecoder(bytes.NewReader(raw))
	var rows [][]string
	var curRow []string
	var inRow, inCell, inVal, inInlineT bool
	var cellType, cellRef string
	var valBuf, inlineBuf strings.Builder
	nextCol := 0

	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("解析工作表 XML 失败: %w", err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "row":
				inRow = true
				curRow = curRow[:0]
				nextCol = 0
			case "c":
				if inRow {
					inCell = true
					cellType = ""
					cellRef = ""
					valBuf.Reset()
					inlineBuf.Reset()
					for _, a := range t.Attr {
						switch a.Name.Local {
						case "t":
							cellType = a.Value
						case "r":
							cellRef = a.Value
						}
					}
				}
			case "v":
				if inCell {
					inVal = true
				}
			case "t":
				if inCell && cellType == "inlineStr" {
					inInlineT = true
				}
			}
		case xml.CharData:
			if inVal {
				valBuf.Write(t)
			} else if inInlineT {
				inlineBuf.Write(t)
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "v":
				inVal = false
			case "t":
				inInlineT = false
			case "c":
				if inCell {
					col := nextCol
					if idx := xlsxColIndex(cellRef); idx >= 0 {
						col = idx
					}
					for len(curRow) <= col {
						curRow = append(curRow, "")
					}
					var val string
					switch cellType {
					case "s":
						idx, err := strconv.Atoi(strings.TrimSpace(valBuf.String()))
						if err == nil && idx >= 0 && idx < len(shared) {
							val = shared[idx]
						}
					case "inlineStr":
						val = inlineBuf.String()
					default:
						val = valBuf.String()
					}
					curRow[col] = val
					nextCol = col + 1
					inCell = false
				}
			case "row":
				if inRow {
					if len(curRow) > 0 {
						cp := make([]string, len(curRow))
						copy(cp, curRow)
						rows = append(rows, cp)
					}
					inRow = false
				}
			}
		}
	}
	return rows, nil
}

func matchRegionHeader(header string, regions []importRegion) string {
	h := strings.TrimSpace(header)
	if h == "" {
		return ""
	}
	lh := strings.ToLower(h)
	// Strip parenthesized currency suffix (supports both ASCII () and fullwidth （）).
	baseName := h
	if idx := strings.IndexAny(h, "（("); idx > 0 {
		baseName = strings.TrimSpace(h[:idx])
	}
	if strings.Contains(baseName, "南亚") || strings.Contains(lh, "south asia") {
		for _, r := range regions {
			if r.code == "pk" {
				return "PK"
			}
		}
	}
	for _, r := range regions {
		if lh == r.code || strings.EqualFold(baseName, r.name) || strings.EqualFold(h, r.name) {
			return strings.ToUpper(r.code)
		}
		fullHeader := fmt.Sprintf("%s（%s）", r.name, r.currency)
		asciiHeader := fmt.Sprintf("%s (%s)", r.name, r.currency)
		if strings.EqualFold(h, fullHeader) || strings.EqualFold(h, asciiHeader) {
			return strings.ToUpper(r.code)
		}
	}
	return ""
}

func parsePercentBP(raw string) *int64 {
	s := strings.TrimSpace(raw)
	if s == "" || strings.EqualFold(s, "N/A") || s == "-" {
		return nil
	}
	isPct := strings.Contains(s, "%")
	s = strings.TrimPrefix(strings.TrimSuffix(s, "%"), "-")
	s = strings.TrimSpace(s)
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || v < 0 || math.IsNaN(v) || math.IsInf(v, 0) {
		return nil
	}
	if !isPct && v > 0 && v <= 1 {
		v *= 100
	}
	bp := int64(math.Round(v * 100))
	if bp > 10000 {
		return nil
	}
	return &bp
}

func parseDiscountPct(raw string) int64 {
	s := strings.TrimSpace(raw)
	if s == "" || s == "-" || strings.EqualFold(s, "N/A") {
		return 0
	}
	isPct := strings.Contains(s, "%")
	s = strings.TrimPrefix(strings.TrimSuffix(s, "%"), "-")
	s = strings.TrimSpace(s)
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || v <= 0 || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	if !isPct && v <= 1 {
		v *= 100
	}
	d := int64(math.Round(v))
	if d > 100 {
		return 100
	}
	return d
}

func parseXLSXImport(data []byte, regions []importRegion) ([]importedGame, int, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, 0, errors.New("无法读取 Excel 文件，请确认是有效的 .xlsx 表格")
	}
	files := make(map[string]*zip.File, len(zr.File))
	for _, f := range zr.File {
		files[strings.ToLower(strings.ReplaceAll(f.Name, "\\", "/"))] = f
	}
	budget := int64(maxXLSXTotalBytes)
	shared, err := readXLSXSharedStrings(files, &budget)
	if err != nil {
		return nil, 0, err
	}
	sheetFile, err := findXLSXTargetSheet(files, &budget)
	if err != nil {
		return nil, 0, err
	}
	sheetRaw, err := readZipMemberBounded(sheetFile, &budget)
	if err != nil {
		return nil, 0, err
	}
	rows, err := parseXLSXRows(sheetRaw, shared)
	if err != nil {
		return nil, 0, err
	}
	if len(rows) < 2 {
		return nil, 0, errors.New("表格中没有可导入的游戏数据行")
	}

	regionCurr := make(map[string]string, len(regions))
	for _, r := range regions {
		regionCurr[strings.ToUpper(r.code)] = r.currency
	}

	header := rows[0]
	colAppID, colName, colDiscount, colRate, colReviews := -1, -1, -1, -1, -1
	regionCols := map[int]string{}
	matchedSet := map[string]bool{}
	for idx, h := range header {
		key := strings.TrimSpace(h)
		switch {
		case strings.EqualFold(key, "AppID"):
			colAppID = idx
		case key == "游戏名" || strings.EqualFold(key, "Name"):
			colName = idx
		case key == "折扣" || strings.EqualFold(key, "Discount"):
			colDiscount = idx
		case key == "好评率" || strings.EqualFold(key, "PositiveRate"):
			colRate = idx
		case key == "评论数" || strings.EqualFold(key, "Reviews"):
			colReviews = idx
		default:
			if code := matchRegionHeader(key, regions); code != "" {
				regionCols[idx] = code
				matchedSet[code] = true
			}
		}
	}
	if colAppID < 0 || colName < 0 {
		return nil, 0, errors.New("表格缺少必需的 AppID 或 游戏名 列")
	}

	cellAt := func(row []string, idx int) string {
		if idx < 0 || idx >= len(row) {
			return ""
		}
		return strings.TrimSpace(row[idx])
	}

	seen := map[int64]bool{}
	var out []importedGame
	for _, row := range rows[1:] {
		rawID := cellAt(row, colAppID)
		if rawID == "" {
			continue
		}
		if f, err := strconv.ParseFloat(rawID, 64); err == nil && !strings.ContainsAny(rawID, "a-zA-Z") {
			rawID = strconv.FormatInt(int64(math.Round(f)), 10)
		}
		appid, err := strconv.ParseInt(rawID, 10, 64)
		if err != nil || appid <= 0 || seen[appid] {
			continue
		}
		name := cellAt(row, colName)
		if name == "" {
			continue
		}
		seen[appid] = true
		g := importedGame{
			appid:    appid,
			name:     name,
			discount: parseDiscountPct(cellAt(row, colDiscount)),
		}
		if colRate >= 0 {
			g.positiveRate = parsePercentBP(cellAt(row, colRate))
		}
		if colReviews >= 0 {
			if rv, err := strconv.ParseFloat(strings.ReplaceAll(cellAt(row, colReviews), ",", ""), 64); err == nil && rv >= 0 {
				g.reviewCount = int64(math.Round(rv))
			}
		}
		if g.positiveRate != nil && g.reviewCount > 0 {
			g.positiveReviews = int64(math.Round(float64(g.reviewCount) * float64(*g.positiveRate) / 10000.0))
		}
		for col, code := range regionCols {
			raw := cellAt(row, col)
			if raw == "" || raw == "-" {
				continue
			}
			if raw == "锁区" || strings.EqualFold(raw, "locked") {
				g.prices = append(g.prices, importedPrice{
					regionCode: code,
					currency:   regionCurr[code],
					status:     "locked",
				})
				continue
			}
			cleaned := strings.TrimSpace(strings.TrimPrefix(strings.ReplaceAll(raw, ",", ""), "¥"))
			val, err := strconv.ParseFloat(cleaned, 64)
			if err != nil || val < 0 || math.IsNaN(val) || math.IsInf(val, 0) {
				continue
			}
			cnyFen := int64(math.Round(val * 100))
			p := importedPrice{
				regionCode: code,
				currency:   regionCurr[code],
				status:     "ok",
				cnyFen:     &cnyFen,
			}
			if g.discount > 0 && g.discount < 100 {
				p.discountPercent = g.discount
			}
			if code == "CN" {
				priceCopy := cnyFen
				p.price = &priceCopy
				p.currency = "CNY"
				if g.discount > 0 && g.discount < 100 && priceCopy > 0 {
					orig := int64(math.Round(float64(priceCopy) / (1.0 - float64(g.discount)/100.0)))
					p.originalPrice = &orig
				}
			} else if cnyFen == 0 {
				zero := int64(0)
				p.price = &zero
			}
			if cnyFen == 0 {
				p.steamAnswer = "free"
			}
			g.prices = append(g.prices, p)
		}
		out = append(out, g)
	}
	if len(out) == 0 {
		return nil, len(matchedSet), errors.New("未解析出有效的游戏记录")
	}
	return out, len(matchedSet), nil
}
