// Package xlsx writes a minimal, conservative .xlsx (Office Open XML
// SpreadsheetML) using only the standard library.
//
// Text is always stored as an inline string (t="inlineStr"), never as a
// formula or a shared string, so a value such as "=cmd|..." can never be
// evaluated by Excel (no formula injection). Numbers are numeric cells.
// Characters that are illegal in XML 1.0 are stripped.
//
// A workbook is a list of sheets; each sheet has rows of cells, optional
// column widths, an optional frozen header and an optional autoFilter. Cell
// styles are a fixed set (see Style) kept in styles.xml.
package xlsx

import (
	"archive/zip"
	"bytes"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
)

// Style is an index into the fixed cellXfs table of styles.xml.
type Style int

// The available styles. The order must match styleXML.
const (
	StyleDefault Style = iota
	StyleHeader        // bold, grey fill, bottom border, wrapped
	StyleAuto          // green fill (status auto)
	StyleReview        // amber fill (status auto_warn, auto_ddsql)
	StyleManual        // red fill (status manual)
	StyleTitle         // bold 14 pt
	StyleWrap          // wrapped text, top aligned
	StyleNumber        // one decimal place
	StyleBold          // bold
	StyleMuted         // grey italic
	numStyles
)

// MaxCellChars is Excel's limit of characters in one cell.
const MaxCellChars = 32767

// Cell is one cell: text or a number.
type Cell struct {
	Text  string
	Num   float64
	IsNum bool
	Style Style
}

// Text returns a text cell.
func Text(s string) Cell { return Cell{Text: s} }

// Styled returns a text cell with a style.
func Styled(s string, st Style) Cell { return Cell{Text: s, Style: st} }

// Int returns a numeric cell.
func Int(n int) Cell { return Cell{Num: float64(n), IsNum: true} }

// IntStyled returns a numeric cell with a style.
func IntStyled(n int, st Style) Cell { return Cell{Num: float64(n), IsNum: true, Style: st} }

// Float returns a numeric cell with one decimal place.
func Float(f float64) Cell { return Cell{Num: f, IsNum: true, Style: StyleNumber} }

// Range is a rectangle of cells, 1-based and inclusive.
type Range struct {
	Row1, Col1, Row2, Col2 int
}

// Sheet is one worksheet.
type Sheet struct {
	Name string
	Rows [][]Cell
	// Widths are column widths in characters; 0 keeps the default.
	Widths []float64
	// FreezeRows freezes that many top rows (0 for none).
	FreezeRows int
	// AutoFilter, when non-nil, puts filter buttons on that range (its first
	// row is the header).
	AutoFilter *Range
}

// Workbook is an ordered list of sheets.
type Workbook struct {
	Sheets []*Sheet
	// Modified is stored as the zip entry time; zero uses a fixed date so the
	// output is reproducible.
	Modified time.Time
}

// AddSheet appends a sheet with a name made valid and unique.
func (w *Workbook) AddSheet(name string) *Sheet {
	s := &Sheet{Name: w.uniqueName(SafeSheetName(name))}
	w.Sheets = append(w.Sheets, s)
	return s
}

func (w *Workbook) uniqueName(name string) string {
	taken := func(n string) bool {
		for _, s := range w.Sheets {
			if strings.EqualFold(s.Name, n) {
				return true
			}
		}
		return false
	}
	if !taken(name) {
		return name
	}
	for i := 2; ; i++ {
		suffix := " (" + strconv.Itoa(i) + ")"
		base := name
		if r := []rune(base); len(r) > 31-len(suffix) {
			base = string(r[:31-len(suffix)])
		}
		if n := base + suffix; !taken(n) {
			return n
		}
	}
}

// SafeSheetName makes name a valid sheet name: at most 31 characters, none of
// [ ] : * ? / \, not empty, no leading or trailing apostrophe.
func SafeSheetName(name string) string {
	var b strings.Builder
	for _, r := range name {
		switch r {
		case '[', ']', ':', '*', '?', '/', '\\':
			b.WriteByte(' ')
		default:
			b.WriteRune(r)
		}
	}
	s := strings.TrimSpace(CleanXML(b.String()))
	s = strings.Trim(s, "'")
	if r := []rune(s); len(r) > 31 {
		s = strings.TrimSpace(string(r[:31]))
		s = strings.Trim(s, "'")
	}
	if s == "" {
		s = "Sheet"
	}
	return s
}

// AddRow appends a row.
func (s *Sheet) AddRow(cells ...Cell) { s.Rows = append(s.Rows, cells) }

// CleanXML removes the characters XML 1.0 does not allow.
func CleanXML(s string) string {
	ok := true
	for _, r := range s {
		if !validXMLRune(r) {
			ok = false
			break
		}
	}
	if ok {
		return s
	}
	var b strings.Builder
	for _, r := range s {
		if validXMLRune(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func validXMLRune(r rune) bool {
	return r == 0x9 || r == 0xA || r == 0xD ||
		(r >= 0x20 && r <= 0xD7FF) ||
		(r >= 0xE000 && r <= 0xFFFD) ||
		(r >= 0x10000 && r <= 0x10FFFF)
}

// escape XML-escapes s for element text and attribute values.
func escape(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch r {
		case '&':
			b.WriteString("&amp;")
		case '<':
			b.WriteString("&lt;")
		case '>':
			b.WriteString("&gt;")
		case '"':
			b.WriteString("&quot;")
		case '\'':
			b.WriteString("&apos;")
		case '\r':
			b.WriteString("&#13;")
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// ColName converts a 1-based column index to letters (1 = A, 27 = AA).
func ColName(n int) string {
	var out []byte
	for n > 0 {
		n--
		out = append([]byte{byte('A' + n%26)}, out...)
		n /= 26
	}
	return string(out)
}

// Ref returns the A1 reference of a 1-based row and column.
func Ref(row, col int) string { return ColName(col) + strconv.Itoa(row) }

func truncate(s string) string {
	if r := []rune(s); len(r) > MaxCellChars {
		return string(r[:MaxCellChars-1]) + "…"
	}
	return s
}

// Write writes the workbook as a zip to w.
func (wb *Workbook) Write(w io.Writer) error {
	if len(wb.Sheets) == 0 {
		return fmt.Errorf("xlsx: a workbook needs at least one sheet")
	}
	mod := wb.Modified
	if mod.IsZero() {
		mod = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	}
	zw := zip.NewWriter(w)
	add := func(name, body string) error {
		h := &zip.FileHeader{Name: name, Method: zip.Deflate, Modified: mod}
		f, err := zw.CreateHeader(h)
		if err != nil {
			return err
		}
		_, err = io.WriteString(f, body)
		return err
	}
	if err := add("[Content_Types].xml", wb.contentTypes()); err != nil {
		return err
	}
	if err := add("_rels/.rels", rootRels); err != nil {
		return err
	}
	if err := add("xl/workbook.xml", wb.workbookXML()); err != nil {
		return err
	}
	if err := add("xl/_rels/workbook.xml.rels", wb.workbookRels()); err != nil {
		return err
	}
	if err := add("xl/styles.xml", stylesXML); err != nil {
		return err
	}
	for i, s := range wb.Sheets {
		if err := add(fmt.Sprintf("xl/worksheets/sheet%d.xml", i+1), s.xml(i == 0)); err != nil {
			return err
		}
	}
	return zw.Close()
}

// Bytes returns the workbook file.
func (wb *Workbook) Bytes() ([]byte, error) {
	var buf bytes.Buffer
	if err := wb.Write(&buf); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

const xmlHeader = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` + "\n"

const rootRels = xmlHeader +
	`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
	`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="xl/workbook.xml"/>` +
	`</Relationships>`

func (wb *Workbook) contentTypes() string {
	var b strings.Builder
	b.WriteString(xmlHeader)
	b.WriteString(`<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">`)
	b.WriteString(`<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>`)
	b.WriteString(`<Default Extension="xml" ContentType="application/xml"/>`)
	b.WriteString(`<Override PartName="/xl/workbook.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/>`)
	for i := range wb.Sheets {
		fmt.Fprintf(&b, `<Override PartName="/xl/worksheets/sheet%d.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/>`, i+1)
	}
	b.WriteString(`<Override PartName="/xl/styles.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.styles+xml"/>`)
	b.WriteString(`</Types>`)
	return b.String()
}

func (wb *Workbook) workbookXML() string {
	var b strings.Builder
	b.WriteString(xmlHeader)
	b.WriteString(`<workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships">`)
	b.WriteString(`<bookViews><workbookView xWindow="0" yWindow="0" windowWidth="28800" windowHeight="16000"/></bookViews>`)
	b.WriteString(`<sheets>`)
	for i, s := range wb.Sheets {
		fmt.Fprintf(&b, `<sheet name="%s" sheetId="%d" r:id="rId%d"/>`, escape(s.Name), i+1, i+1)
	}
	b.WriteString(`</sheets></workbook>`)
	return b.String()
}

func (wb *Workbook) workbookRels() string {
	var b strings.Builder
	b.WriteString(xmlHeader)
	b.WriteString(`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">`)
	for i := range wb.Sheets {
		fmt.Fprintf(&b, `<Relationship Id="rId%d" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet%d.xml"/>`, i+1, i+1)
	}
	fmt.Fprintf(&b, `<Relationship Id="rId%d" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/styles" Target="styles.xml"/>`, len(wb.Sheets)+1)
	b.WriteString(`</Relationships>`)
	return b.String()
}

// xml renders the worksheet. Element order follows the schema: sheetViews,
// sheetFormatPr, cols, sheetData, autoFilter.
func (s *Sheet) xml(selected bool) string {
	var b strings.Builder
	b.WriteString(xmlHeader)
	b.WriteString(`<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main">`)

	maxCol := 0
	for _, r := range s.Rows {
		if len(r) > maxCol {
			maxCol = len(r)
		}
	}
	if len(s.Widths) > maxCol {
		maxCol = len(s.Widths)
	}
	if len(s.Rows) > 0 && maxCol > 0 {
		fmt.Fprintf(&b, `<dimension ref="A1:%s"/>`, Ref(len(s.Rows), maxCol))
	}

	b.WriteString(`<sheetViews><sheetView workbookViewId="0"`)
	if selected {
		b.WriteString(` tabSelected="1"`)
	}
	if s.FreezeRows > 0 {
		fmt.Fprintf(&b, `><pane ySplit="%d" topLeftCell="A%d" activePane="bottomLeft" state="frozen"/>`, s.FreezeRows, s.FreezeRows+1)
		fmt.Fprintf(&b, `<selection pane="bottomLeft" activeCell="A%d" sqref="A%d"/></sheetView>`, s.FreezeRows+1, s.FreezeRows+1)
	} else {
		b.WriteString(`/>`)
	}
	b.WriteString(`</sheetViews>`)
	b.WriteString(`<sheetFormatPr defaultRowHeight="15"/>`)

	var cols strings.Builder
	for i, w := range s.Widths {
		if w > 0 {
			fmt.Fprintf(&cols, `<col min="%d" max="%d" width="%s" customWidth="1"/>`, i+1, i+1, strconv.FormatFloat(w, 'f', -1, 64))
		}
	}
	if cols.Len() > 0 {
		b.WriteString(`<cols>` + cols.String() + `</cols>`)
	}

	b.WriteString(`<sheetData>`)
	for ri, row := range s.Rows {
		fmt.Fprintf(&b, `<row r="%d">`, ri+1)
		for ci, c := range row {
			ref := Ref(ri+1, ci+1)
			st := c.Style
			if st < 0 || st >= numStyles {
				st = StyleDefault
			}
			sattr := ""
			if st != StyleDefault {
				sattr = fmt.Sprintf(` s="%d"`, int(st))
			}
			switch {
			case c.IsNum:
				fmt.Fprintf(&b, `<c r="%s"%s><v>%s</v></c>`, ref, sattr, strconv.FormatFloat(c.Num, 'f', -1, 64))
			case c.Text == "":
				if sattr != "" {
					fmt.Fprintf(&b, `<c r="%s"%s/>`, ref, sattr)
				}
			default:
				fmt.Fprintf(&b, `<c r="%s"%s t="inlineStr"><is><t xml:space="preserve">%s</t></is></c>`, ref, sattr, escape(CleanXML(truncate(c.Text))))
			}
		}
		b.WriteString(`</row>`)
	}
	b.WriteString(`</sheetData>`)

	if f := s.AutoFilter; f != nil && f.Row2 >= f.Row1 && f.Col2 >= f.Col1 {
		fmt.Fprintf(&b, `<autoFilter ref="%s:%s"/>`, Ref(f.Row1, f.Col1), Ref(f.Row2, f.Col2))
	}
	b.WriteString(`</worksheet>`)
	return b.String()
}

// stylesXML is the fixed style sheet. cellXfs index = Style.
//
//	fonts: 0 normal, 1 bold, 2 bold 14, 3 grey italic, 4 dark green, 5 dark amber, 6 dark red
//	fills: 0 none, 1 gray125 (both required), 2 header grey, 3 green, 4 amber, 5 red
//	borders: 0 none, 1 bottom thin
const stylesXML = xmlHeader +
	`<styleSheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main">` +
	`<numFmts count="1"><numFmt numFmtId="164" formatCode="0.0"/></numFmts>` +
	`<fonts count="7">` +
	`<font><sz val="11"/><name val="Calibri"/><family val="2"/></font>` +
	`<font><b/><sz val="11"/><name val="Calibri"/><family val="2"/></font>` +
	`<font><b/><sz val="14"/><name val="Calibri"/><family val="2"/></font>` +
	`<font><i/><sz val="11"/><color rgb="FF5B6573"/><name val="Calibri"/><family val="2"/></font>` +
	`<font><sz val="11"/><color rgb="FF006100"/><name val="Calibri"/><family val="2"/></font>` +
	`<font><sz val="11"/><color rgb="FF9C5700"/><name val="Calibri"/><family val="2"/></font>` +
	`<font><sz val="11"/><color rgb="FF9C0006"/><name val="Calibri"/><family val="2"/></font>` +
	`</fonts>` +
	`<fills count="6">` +
	`<fill><patternFill patternType="none"/></fill>` +
	`<fill><patternFill patternType="gray125"/></fill>` +
	`<fill><patternFill patternType="solid"><fgColor rgb="FFE6E9EE"/><bgColor indexed="64"/></patternFill></fill>` +
	`<fill><patternFill patternType="solid"><fgColor rgb="FFC6EFCE"/><bgColor indexed="64"/></patternFill></fill>` +
	`<fill><patternFill patternType="solid"><fgColor rgb="FFFFEB9C"/><bgColor indexed="64"/></patternFill></fill>` +
	`<fill><patternFill patternType="solid"><fgColor rgb="FFFFC7CE"/><bgColor indexed="64"/></patternFill></fill>` +
	`</fills>` +
	`<borders count="2">` +
	`<border><left/><right/><top/><bottom/><diagonal/></border>` +
	`<border><left/><right/><top/><bottom style="thin"><color auto="1"/></bottom><diagonal/></border>` +
	`</borders>` +
	`<cellStyleXfs count="1"><xf numFmtId="0" fontId="0" fillId="0" borderId="0"/></cellStyleXfs>` +
	`<cellXfs count="10">` +
	`<xf numFmtId="0" fontId="0" fillId="0" borderId="0" xfId="0"/>` +
	`<xf numFmtId="0" fontId="1" fillId="2" borderId="1" xfId="0" applyFont="1" applyFill="1" applyBorder="1" applyAlignment="1"><alignment vertical="top" wrapText="1"/></xf>` +
	`<xf numFmtId="0" fontId="4" fillId="3" borderId="0" xfId="0" applyFont="1" applyFill="1" applyAlignment="1"><alignment vertical="top"/></xf>` +
	`<xf numFmtId="0" fontId="5" fillId="4" borderId="0" xfId="0" applyFont="1" applyFill="1" applyAlignment="1"><alignment vertical="top"/></xf>` +
	`<xf numFmtId="0" fontId="6" fillId="5" borderId="0" xfId="0" applyFont="1" applyFill="1" applyAlignment="1"><alignment vertical="top"/></xf>` +
	`<xf numFmtId="0" fontId="2" fillId="0" borderId="0" xfId="0" applyFont="1"/>` +
	`<xf numFmtId="0" fontId="0" fillId="0" borderId="0" xfId="0" applyAlignment="1"><alignment vertical="top" wrapText="1"/></xf>` +
	`<xf numFmtId="164" fontId="0" fillId="0" borderId="0" xfId="0" applyNumberFormat="1"/>` +
	`<xf numFmtId="0" fontId="1" fillId="0" borderId="0" xfId="0" applyFont="1"/>` +
	`<xf numFmtId="0" fontId="3" fillId="0" borderId="0" xfId="0" applyFont="1"/>` +
	`</cellXfs>` +
	`<cellStyles count="1"><cellStyle name="Normal" xfId="0" builtinId="0"/></cellStyles>` +
	`</styleSheet>`
