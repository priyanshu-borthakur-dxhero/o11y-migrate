package xlsx

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"io"
	"strings"
	"testing"
)

func readZip(t *testing.T, data []byte) map[string]string {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			t.Fatal(err)
		}
		out[f.Name] = string(b)
	}
	return out
}

func wellFormed(t *testing.T, name, s string) {
	t.Helper()
	d := xml.NewDecoder(strings.NewReader(s))
	for {
		if _, err := d.Token(); err != nil {
			if err == io.EOF {
				return
			}
			t.Fatalf("%s is not well-formed XML: %v", name, err)
		}
	}
}

func TestWorkbookParts(t *testing.T) {
	wb := &Workbook{}
	s := wb.AddSheet("Data")
	s.AddRow(Styled("Name", StyleHeader), Styled("N", StyleHeader))
	s.AddRow(Text("a & <b>"), Int(3))
	s.AddRow(Text("=1+1"), Float(1.5))
	s.Widths = []float64{20, 8}
	s.FreezeRows = 1
	s.AutoFilter = &Range{Row1: 1, Col1: 1, Row2: 3, Col2: 2}
	wb.AddSheet("Second").AddRow(Text("x"))
	data, err := wb.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	parts := readZip(t, data)
	for _, want := range []string{"[Content_Types].xml", "_rels/.rels", "xl/workbook.xml", "xl/_rels/workbook.xml.rels", "xl/styles.xml", "xl/worksheets/sheet1.xml", "xl/worksheets/sheet2.xml"} {
		if _, ok := parts[want]; !ok {
			t.Errorf("missing part %s", want)
		}
	}
	for n, body := range parts {
		wellFormed(t, n, body)
	}
	sh := parts["xl/worksheets/sheet1.xml"]
	for _, want := range []string{
		`<pane ySplit="1" topLeftCell="A2" activePane="bottomLeft" state="frozen"/>`,
		`<autoFilter ref="A1:B3"/>`,
		`<col min="1" max="1" width="20" customWidth="1"/>`,
		`<c r="A2" t="inlineStr"><is><t xml:space="preserve">a &amp; &lt;b&gt;</t></is></c>`,
		`<c r="B2"><v>3</v></c>`,
		`<c r="A3" t="inlineStr"><is><t xml:space="preserve">=1+1</t></is></c>`,
	} {
		if !strings.Contains(sh, want) {
			t.Errorf("sheet1 lacks %s\n%s", want, sh)
		}
	}
	if strings.Contains(sh, "<f>") || strings.Contains(sh, "<f ") {
		t.Error("a text cell must never become a formula")
	}
	// Schema order: sheetViews, sheetFormatPr, cols, sheetData, autoFilter.
	last := -1
	for _, el := range []string{"<dimension", "<sheetViews", "<sheetFormatPr", "<cols", "<sheetData", "<autoFilter"} {
		i := strings.Index(sh, el)
		if i < 0 || i < last {
			t.Errorf("element %s missing or out of order", el)
		}
		last = i
	}
	if !strings.Contains(parts["xl/worksheets/sheet1.xml"], `tabSelected="1"`) || strings.Contains(parts["xl/worksheets/sheet2.xml"], `tabSelected="1"`) {
		t.Error("only the first sheet is selected")
	}
}

func TestInvalidXMLCharsStripped(t *testing.T) {
	wb := &Workbook{}
	wb.AddSheet("S").AddRow(Text("a\x00b\x01c\x0bd￾e​f\tg\nh"))
	data, err := wb.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	sh := readZip(t, data)["xl/worksheets/sheet1.xml"]
	wellFormed(t, "sheet1", sh)
	if strings.ContainsAny(sh, "\x00\x01\x0b￾") {
		t.Error("illegal characters survived")
	}
	if !strings.Contains(sh, "abcd") || !strings.Contains(sh, "​f\tg\nh") {
		t.Errorf("legal characters were lost: %q", sh)
	}
}

func TestLongTextTruncated(t *testing.T) {
	wb := &Workbook{}
	wb.AddSheet("S").AddRow(Text(strings.Repeat("x", MaxCellChars+500)))
	data, _ := wb.Bytes()
	sh := readZip(t, data)["xl/worksheets/sheet1.xml"]
	wellFormed(t, "sheet1", sh)
	i := strings.Index(sh, "<t xml:space=\"preserve\">")
	j := strings.Index(sh, "</t>")
	if n := len([]rune(sh[i+len("<t xml:space=\"preserve\">") : j])); n > MaxCellChars {
		t.Errorf("cell has %d characters, Excel allows %d", n, MaxCellChars)
	}
}

func TestSafeSheetName(t *testing.T) {
	cases := map[string]string{
		"Alert conditions":                 "Alert conditions",
		"Policies & workflows":             "Policies & workflows",
		"a[b]c:d*e?f/g\\h":                 "a b c d e f g h",
		"":                                 "Sheet",
		"'quoted'":                         "quoted",
		strings.Repeat("n", 40):            strings.Repeat("n", 31),
		"x\x00y":                           "xy",
		strings.Repeat("é", 40):            strings.Repeat("é", 31),
		"  padded  ":                       "padded",
		"[]:*?/\\":                         "Sheet",
		"Policies & workflows long name!!": "Policies & workflows long name!",
	}
	for in, want := range cases {
		got := SafeSheetName(in)
		if got != want {
			t.Errorf("SafeSheetName(%q) = %q, want %q", in, got, want)
		}
		if len([]rune(got)) > 31 || strings.ContainsAny(got, `[]:*?/\`) {
			t.Errorf("SafeSheetName(%q) = %q is not a valid sheet name", in, got)
		}
	}
}

func TestUniqueSheetNames(t *testing.T) {
	wb := &Workbook{}
	a := wb.AddSheet("Data")
	b := wb.AddSheet("DATA")
	c := wb.AddSheet(strings.Repeat("n", 40))
	d := wb.AddSheet(strings.Repeat("n", 40))
	names := map[string]bool{}
	for _, s := range []*Sheet{a, b, c, d} {
		if names[strings.ToLower(s.Name)] || len([]rune(s.Name)) > 31 {
			t.Errorf("sheet name %q is duplicate or too long", s.Name)
		}
		names[strings.ToLower(s.Name)] = true
	}
	data, _ := wb.Bytes()
	wellFormed(t, "workbook", readZip(t, data)["xl/workbook.xml"])
}

func TestSheetNameEscapedInWorkbook(t *testing.T) {
	wb := &Workbook{}
	wb.AddSheet("Policies & workflows")
	data, _ := wb.Bytes()
	wbx := readZip(t, data)["xl/workbook.xml"]
	if !strings.Contains(wbx, `name="Policies &amp; workflows"`) {
		t.Errorf("sheet name not escaped: %s", wbx)
	}
}

func TestColName(t *testing.T) {
	for n, want := range map[int]string{1: "A", 26: "Z", 27: "AA", 52: "AZ", 53: "BA", 702: "ZZ", 703: "AAA"} {
		if got := ColName(n); got != want {
			t.Errorf("ColName(%d) = %s, want %s", n, got, want)
		}
	}
}

func TestEmptyWorkbookIsAnError(t *testing.T) {
	if _, err := (&Workbook{}).Bytes(); err == nil {
		t.Fatal("a workbook without sheets must not be written")
	}
}

func TestReproducible(t *testing.T) {
	mk := func() []byte {
		wb := &Workbook{}
		wb.AddSheet("S").AddRow(Text("x"), Int(1))
		b, _ := wb.Bytes()
		return b
	}
	if !bytes.Equal(mk(), mk()) {
		t.Error("the same workbook produced different bytes")
	}
}
