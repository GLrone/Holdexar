package xlsxreport

import (
	"archive/zip"
	"bufio"
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

type cellKind uint8

const (
	cellEmpty cellKind = iota
	cellString
	cellNumber
	cellInt
	cellFormula
)

type cell struct {
	kind cellKind
	str  string
	num  float64
	ival int64
}

func strCell(s string) cell {
	if s == "" {
		return cell{kind: cellEmpty}
	}
	return cell{kind: cellString, str: s}
}

func numCell(v float64) cell {
	return cell{kind: cellNumber, num: math.Round(v*100) / 100}
}

func intCell(v int64) cell {
	return cell{kind: cellInt, ival: v}
}

func formulaCell(expr string) cell {
	if expr == "" {
		return cell{kind: cellEmpty}
	}
	return cell{kind: cellFormula, str: expr}
}

type sheetSpec struct {
	title     string
	tableName string
	headers   []string
	rows      [][]cell
}

func colLetter(idx int) string {
	var buf [8]byte
	pos := len(buf)
	for idx > 0 {
		idx--
		pos--
		buf[pos] = byte('A' + idx%26)
		idx /= 26
	}
	return string(buf[pos:])
}

func sanitizeXML(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if r == 0x09 || r == 0x0A || r == 0x0D ||
			(r >= 0x20 && r <= 0xD7FF) ||
			(r >= 0xE000 && r <= 0xFFFD) ||
			(r >= 0x10000 && r <= 0x10FFFF) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func xmlEsc(s string) string {
	var buf bytes.Buffer
	_ = xml.EscapeText(&buf, []byte(sanitizeXML(s)))
	return buf.String()
}

func safeTableName(raw string, used map[string]bool) string {
	var b strings.Builder
	for _, r := range raw {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' {
			b.WriteRune(r)
		}
	}
	name := b.String()
	if name == "" {
		name = "Table1"
	} else {
		first, _ := utf8.DecodeRuneInString(name)
		if unicode.IsDigit(first) {
			name = "Table_" + name
		}
	}
	base := name
	for seq := 2; used[strings.ToLower(name)]; seq++ {
		name = fmt.Sprintf("%s_%d", base, seq)
	}
	used[strings.ToLower(name)] = true
	return name
}

func truncateSheetTitle(raw string) string {
	cleaned := strings.NewReplacer(`\`, "_", `/`, "_", `?`, "_", `*`, "_", `[`, "_", `]`, "_", `:`, "_").Replace(raw)
	runes := []rune(cleaned)
	if len(runes) > 31 {
		runes = runes[:31]
	}
	if len(runes) == 0 {
		return "Sheet"
	}
	return string(runes)
}

func writeWorkbook(dst io.Writer, sheets []sheetSpec, author string, now time.Time) error {
	zw := zip.NewWriter(dst)
	defer zw.Close()

	usedTableNames := make(map[string]bool, len(sheets))
	tableIDs := make([]int, len(sheets))
	tableNames := make([]string, len(sheets))
	nextTableID := 1
	for i, s := range sheets {
		if len(s.rows) > 0 && len(s.headers) > 0 {
			tableIDs[i] = nextTableID
			tableNames[i] = safeTableName(s.tableName, usedTableNames)
			nextTableID++
		}
	}

	if err := writeContentTypes(zw, len(sheets), tableIDs); err != nil {
		return err
	}
	if err := writeZipText(zw, "_rels/.rels",
		`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>`+
			`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">`+
			`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="xl/workbook.xml"/>`+
			`<Relationship Id="rId2" Type="http://schemas.openxmlformats.org/package/2006/relationships/metadata/core-properties" Target="docProps/core.xml"/>`+
			`<Relationship Id="rId3" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/extended-properties" Target="docProps/app.xml"/>`+
			`</Relationships>`); err != nil {
		return err
	}
	if err := writeCoreProps(zw, author, now); err != nil {
		return err
	}
	if err := writeZipText(zw, "docProps/app.xml",
		`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>`+
			`<Properties xmlns="http://schemas.openxmlformats.org/officeDocument/2006/extended-properties">`+
			`<Application>Holdexar</Application></Properties>`); err != nil {
		return err
	}
	if err := writeStyles(zw); err != nil {
		return err
	}
	if err := writeWorkbookXML(zw, sheets); err != nil {
		return err
	}
	if err := writeWorkbookRels(zw, len(sheets)); err != nil {
		return err
	}

	for i, s := range sheets {
		sheetIdx := i + 1
		if err := writeSheet(zw, sheetIdx, s, tableIDs[i], author); err != nil {
			return err
		}
		if tableIDs[i] > 0 {
			if err := writeSheetRels(zw, sheetIdx, tableIDs[i]); err != nil {
				return err
			}
			if err := writeTable(zw, tableIDs[i], tableNames[i], s); err != nil {
				return err
			}
		}
	}
	return zw.Close()
}

func writeZipText(zw *zip.Writer, name, body string) error {
	w, err := zw.Create(name)
	if err != nil {
		return err
	}
	_, err = io.WriteString(w, body)
	return err
}

func writeContentTypes(zw *zip.Writer, sheetCount int, tableIDs []int) error {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>`)
	b.WriteString(`<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">`)
	b.WriteString(`<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>`)
	b.WriteString(`<Default Extension="xml" ContentType="application/xml"/>`)
	b.WriteString(`<Override PartName="/xl/workbook.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/>`)
	b.WriteString(`<Override PartName="/xl/styles.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.styles+xml"/>`)
	b.WriteString(`<Override PartName="/docProps/core.xml" ContentType="application/vnd.openxmlformats-package.core-properties+xml"/>`)
	b.WriteString(`<Override PartName="/docProps/app.xml" ContentType="application/vnd.openxmlformats-officedocument.extended-properties+xml"/>`)
	for i := 1; i <= sheetCount; i++ {
		fmt.Fprintf(&b, `<Override PartName="/xl/worksheets/sheet%d.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/>`, i)
	}
	for _, tid := range tableIDs {
		if tid > 0 {
			fmt.Fprintf(&b, `<Override PartName="/xl/tables/table%d.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.table+xml"/>`, tid)
		}
	}
	b.WriteString(`</Types>`)
	return writeZipText(zw, "[Content_Types].xml", b.String())
}

func writeCoreProps(zw *zip.Writer, author string, now time.Time) error {
	ts := now.UTC().Format(time.RFC3339)
	escAuthor := xmlEsc(author)
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>`)
	b.WriteString(`<cp:coreProperties xmlns:cp="http://schemas.openxmlformats.org/package/2006/metadata/core-properties" xmlns:dc="http://purl.org/dc/elements/1.1/" xmlns:dcterms="http://purl.org/dc/terms/" xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance">`)
	if author != "" {
		fmt.Fprintf(&b, `<dc:creator>%s</dc:creator><cp:lastModifiedBy>%s</cp:lastModifiedBy>`, escAuthor, escAuthor)
	}
	fmt.Fprintf(&b, `<dcterms:created xsi:type="dcterms:W3CDTF">%s</dcterms:created>`, ts)
	fmt.Fprintf(&b, `<dcterms:modified xsi:type="dcterms:W3CDTF">%s</dcterms:modified>`, ts)
	b.WriteString(`</cp:coreProperties>`)
	return writeZipText(zw, "docProps/core.xml", b.String())
}

func writeStyles(zw *zip.Writer) error {
	// Style 0 = 默认正文，Style 1 = 浅灰末行署名（#D3D3D3）。
	const stylesXML = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
		`<styleSheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main">` +
		`<fonts count="2">` +
		`<font><sz val="11"/><color theme="1"/><name val="Calibri"/><family val="2"/><scheme val="minor"/></font>` +
		`<font><sz val="11"/><color rgb="FFD3D3D3"/><name val="Calibri"/><family val="2"/></font>` +
		`</fonts>` +
		`<fills count="2"><fill><patternFill patternType="none"/></fill><fill><patternFill patternType="gray125"/></fill></fills>` +
		`<borders count="1"><border><left/><right/><top/><bottom/><diagonal/></border></borders>` +
		`<cellStyleXfs count="1"><xf numFmtId="0" fontId="0" fillId="0" borderId="0"/></cellStyleXfs>` +
		`<cellXfs count="2">` +
		`<xf numFmtId="0" fontId="0" fillId="0" borderId="0" xfId="0"/>` +
		`<xf numFmtId="0" fontId="1" fillId="0" borderId="0" xfId="0" applyFont="1"/>` +
		`</cellXfs>` +
		`<cellStyles count="1"><cellStyle name="Normal" xfId="0" builtinId="0"/></cellStyles>` +
		`<tableStyles count="0" defaultTableStyle="TableStyleMedium9" defaultPivotStyle="PivotStyleLight16"/>` +
		`</styleSheet>`
	return writeZipText(zw, "xl/styles.xml", stylesXML)
}

func writeWorkbookXML(zw *zip.Writer, sheets []sheetSpec) error {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>`)
	b.WriteString(`<workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships">`)
	b.WriteString(`<bookViews><workbookView activeTab="0"/></bookViews><sheets>`)
	for i, s := range sheets {
		fmt.Fprintf(&b, `<sheet name="%s" sheetId="%d" r:id="rId%d"/>`, xmlEsc(truncateSheetTitle(s.title)), i+1, i+1)
	}
	b.WriteString(`</sheets><calcPr calcId="124519" fullCalcOnLoad="1"/></workbook>`)
	return writeZipText(zw, "xl/workbook.xml", b.String())
}

func writeWorkbookRels(zw *zip.Writer, sheetCount int) error {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>`)
	b.WriteString(`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">`)
	for i := 1; i <= sheetCount; i++ {
		fmt.Fprintf(&b, `<Relationship Id="rId%d" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet%d.xml"/>`, i, i)
	}
	fmt.Fprintf(&b, `<Relationship Id="rId%d" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/styles" Target="styles.xml"/>`, sheetCount+1)
	b.WriteString(`</Relationships>`)
	return writeZipText(zw, "xl/_rels/workbook.xml.rels", b.String())
}

func cellDisplayLen(c cell) int {
	switch c.kind {
	case cellString:
		return utf8.RuneCountInString(c.str)
	case cellFormula:
		return utf8.RuneCountInString(c.str) + 1
	case cellNumber:
		return len(strconv.FormatFloat(c.num, 'f', -1, 64))
	case cellInt:
		return len(strconv.FormatInt(c.ival, 10))
	default:
		return 0
	}
}

func writeSheet(zw *zip.Writer, sheetIdx int, s sheetSpec, tableID int, author string) error {
	entry, err := zw.Create(fmt.Sprintf("xl/worksheets/sheet%d.xml", sheetIdx))
	if err != nil {
		return err
	}
	bw := bufio.NewWriterSize(entry, 64*1024)
	w := func(str string) { _, _ = bw.WriteString(str) }

	maxCol := len(s.headers)
	dataRows := len(s.rows)
	hasData := dataRows > 0 && maxCol > 0
	lastRow := 1 + dataRows
	if hasData && author != "" {
		lastRow += 2
	}

	w(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>`)
	w(`<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships">`)
	if maxCol > 0 {
		fmt.Fprintf(bw, `<dimension ref="A1:%s%d"/>`, colLetter(maxCol), lastRow)
	}
	w(`<sheetViews><sheetView workbookViewId="0">`)
	if hasData {
		w(`<pane xSplit="2" ySplit="1" topLeftCell="C2" activePane="bottomRight" state="frozen"/>`)
		w(`<selection pane="topRight"/><selection pane="bottomLeft"/><selection pane="bottomRight" activeCell="A1" sqref="A1"/>`)
	}
	w(`</sheetView></sheetViews><sheetFormatPr baseColWidth="8" defaultRowHeight="15"/>`)

	if hasData {
		widths := make([]int, maxCol)
		for ci, h := range s.headers {
			widths[ci] = utf8.RuneCountInString(h)
		}
		sampleLimit := min(dataRows, 9)
		for ri := 0; ri < sampleLimit; ri++ {
			row := s.rows[ri]
			for ci := 0; ci < len(row) && ci < maxCol; ci++ {
				if l := cellDisplayLen(row[ci]); l > widths[ci] {
					widths[ci] = l
				}
			}
		}
		w(`<cols>`)
		for ci, maxLen := range widths {
			width := min(max(maxLen+2, 8), 35)
			fmt.Fprintf(bw, `<col min="%d" max="%d" width="%d" customWidth="1"/>`, ci+1, ci+1, width)
		}
		w(`</cols>`)
	}

	colNames := make([]string, maxCol)
	for ci := 0; ci < maxCol; ci++ {
		colNames[ci] = colLetter(ci + 1)
	}

	w(`<sheetData>`)
	if maxCol > 0 {
		w(`<row r="1">`)
		for ci, h := range s.headers {
			fmt.Fprintf(bw, `<c r="%s1" t="inlineStr"><is><t>%s</t></is></c>`, colNames[ci], xmlEsc(h))
		}
		w(`</row>`)
	}

	for ri, row := range s.rows {
		rowNum := strconv.Itoa(ri + 2)
		w(`<row r="`)
		w(rowNum)
		w(`">`)
		for ci, c := range row {
			if ci >= maxCol || c.kind == cellEmpty {
				continue
			}
			ref := colNames[ci] + rowNum
			switch c.kind {
			case cellString:
				w(`<c r="`)
				w(ref)
				w(`" t="inlineStr"><is><t>`)
				w(xmlEsc(c.str))
				w(`</t></is></c>`)
			case cellNumber:
				w(`<c r="`)
				w(ref)
				w(`"><v>`)
				w(strconv.FormatFloat(c.num, 'f', -1, 64))
				w(`</v></c>`)
			case cellInt:
				w(`<c r="`)
				w(ref)
				w(`"><v>`)
				w(strconv.FormatInt(c.ival, 10))
				w(`</v></c>`)
			case cellFormula:
				w(`<c r="`)
				w(ref)
				w(`"><f>`)
				w(xmlEsc(c.str))
				w(`</f></c>`)
			}
		}
		w(`</row>`)
	}

	if hasData && author != "" {
		watermarkRow := 1 + dataRows + 2
		fmt.Fprintf(bw, `<row r="%d"><c r="A%d" s="1" t="inlineStr"><is><t xml:space="preserve">@%s </t></is></c></row>`,
			watermarkRow, watermarkRow, xmlEsc(author))
	}
	w(`</sheetData>`)

	w(`<pageMargins left="0.75" right="0.75" top="1" bottom="1" header="0.5" footer="0.5"/>`)
	if hasData && author != "" {
		footer := xmlEsc("&C&KC0C0C0@ " + author)
		fmt.Fprintf(bw, `<headerFooter><oddFooter>%s</oddFooter><evenFooter>%s</evenFooter></headerFooter>`, footer, footer)
	}
	if tableID > 0 {
		w(`<tableParts count="1"><tablePart r:id="rId1"/></tableParts>`)
	}
	w(`</worksheet>`)
	return bw.Flush()
}

func writeSheetRels(zw *zip.Writer, sheetIdx, tableID int) error {
	body := fmt.Sprintf(
		`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>`+
			`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">`+
			`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/table" Target="../tables/table%d.xml"/>`+
			`</Relationships>`, tableID)
	return writeZipText(zw, fmt.Sprintf("xl/worksheets/_rels/sheet%d.xml.rels", sheetIdx), body)
}

func writeTable(zw *zip.Writer, tableID int, displayName string, s sheetSpec) error {
	ref := fmt.Sprintf("A1:%s%d", colLetter(len(s.headers)), len(s.rows)+1)
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>`)
	fmt.Fprintf(&b, `<table xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" id="%d" name="%s" displayName="%s" ref="%s" headerRowCount="1">`,
		tableID, xmlEsc(displayName), xmlEsc(displayName), ref)
	fmt.Fprintf(&b, `<autoFilter ref="%s"/>`, ref)
	fmt.Fprintf(&b, `<tableColumns count="%d">`, len(s.headers))
	for i, h := range s.headers {
		fmt.Fprintf(&b, `<tableColumn id="%d" name="%s"/>`, i+1, xmlEsc(h))
	}
	b.WriteString(`</tableColumns>`)
	b.WriteString(`<tableStyleInfo name="TableStyleMedium9" showFirstColumn="0" showLastColumn="0" showRowStripes="1" showColumnStripes="0"/>`)
	b.WriteString(`</table>`)
	return writeZipText(zw, fmt.Sprintf("xl/tables/table%d.xml", tableID), b.String())
}
