// Pembaca dan penulis .xlsx secukupnya untuk import dan export, hanya memakai
// pustaka standar. Berkas .xlsx adalah zip berisi XML.
package main

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"math"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	maxPartSize = 40 << 20 // batas isi satu bagian setelah diekstrak
	maxRows     = 20000
	maxColumns  = 200
)

var errBadWorkbook = errors.New("berkas bukan .xlsx yang bisa dibaca")

type workbook struct {
	Sheets []string
	files  map[string]*zip.File
	paths  map[string]string // nama sheet -> lokasi XML
	shared []string
	dates  []bool // per indeks gaya: apakah formatnya tanggal

	limit  int64       // batas isi satu bagian setelah diekstrak
	legacy *legacyBook // terisi bila berkasnya .xls
}

func (w *workbook) decode(name string, into any) error {
	f, ok := w.files[name]
	if !ok {
		return fmt.Errorf("%w: %s tidak ada", errBadWorkbook, name)
	}
	rc, err := f.Open()
	if err != nil {
		return err
	}
	defer rc.Close()
	data, err := io.ReadAll(io.LimitReader(rc, w.limit+1))
	if err != nil {
		return err
	}
	if int64(len(data)) > w.limit {
		return errors.New("berkas terlalu besar")
	}
	return xml.Unmarshal(data, into)
}

// richText mencakup teks biasa (<t>) dan teks berformat (<r><t>).
type richText struct {
	T    string   `xml:"t"`
	Runs []string `xml:"r>t"`
}

func (r richText) String() string { return r.T + strings.Join(r.Runs, "") }

func openWorkbook(data []byte) (*workbook, error) { return openWorkbookLimit(data, maxPartSize) }

func openWorkbookLimit(data []byte, limit int64) (*workbook, error) {
	if bytes.HasPrefix(data, []byte(oleMagic)) {
		return openXLS(data)
	}
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, errBadWorkbook
	}
	w := &workbook{limit: limit, files: map[string]*zip.File{}, paths: map[string]string{}}
	for _, f := range zr.File {
		w.files[f.Name] = f
	}

	var book struct {
		Sheets []struct {
			Name string     `xml:"name,attr"`
			Attr []xml.Attr `xml:",any,attr"`
		} `xml:"sheets>sheet"`
	}
	var rels struct {
		Items []struct {
			ID     string `xml:"Id,attr"`
			Target string `xml:"Target,attr"`
		} `xml:"Relationship"`
	}
	if err := w.decode("xl/workbook.xml", &book); err != nil {
		return nil, err
	}
	if err := w.decode("xl/_rels/workbook.xml.rels", &rels); err != nil {
		return nil, err
	}
	targets := map[string]string{}
	for _, rel := range rels.Items {
		target := strings.TrimPrefix(rel.Target, "/")
		if !strings.HasPrefix(target, "xl/") {
			target = path.Join("xl", target)
		}
		targets[rel.ID] = target
	}
	for _, sheet := range book.Sheets {
		for _, attr := range sheet.Attr {
			if attr.Name.Local == "id" {
				w.Sheets = append(w.Sheets, sheet.Name)
				w.paths[sheet.Name] = targets[attr.Value]
			}
		}
	}
	if len(w.Sheets) == 0 {
		return nil, errBadWorkbook
	}

	if _, ok := w.files["xl/sharedStrings.xml"]; ok {
		var sst struct {
			Items []richText `xml:"si"`
		}
		if err := w.decode("xl/sharedStrings.xml", &sst); err != nil {
			return nil, err
		}
		for _, item := range sst.Items {
			w.shared = append(w.shared, item.String())
		}
	}

	if _, ok := w.files["xl/styles.xml"]; ok {
		var styles struct {
			Formats []struct {
				ID   int    `xml:"numFmtId,attr"`
				Code string `xml:"formatCode,attr"`
			} `xml:"numFmts>numFmt"`
			Cells []struct {
				Format int `xml:"numFmtId,attr"`
			} `xml:"cellXfs>xf"`
		}
		if err := w.decode("xl/styles.xml", &styles); err != nil {
			return nil, err
		}
		custom := map[int]bool{}
		for _, f := range styles.Formats {
			custom[f.ID] = isDateFormat(f.Code)
		}
		for _, cell := range styles.Cells {
			id := cell.Format
			w.dates = append(w.dates, isBuiltinDateFormat(id) || custom[id])
		}
	}
	return w, nil
}

func isBuiltinDateFormat(id int) bool {
	return id >= 14 && id <= 17 || id == 22 || id >= 27 && id <= 36 || id >= 50 && id <= 58
}

// isDateFormat mengenali kode format yang memuat tahun atau hari.
func isDateFormat(code string) bool {
	quoted, bracket, escaped := false, false, false
	for _, c := range strings.ToLower(code) {
		switch {
		case escaped:
			escaped = false
		case c == '\\':
			escaped = true
		case c == '"':
			quoted = !quoted
		case quoted:
		case c == '[':
			bracket = true
		case c == ']':
			bracket = false
		case bracket:
		case c == 'y' || c == 'd':
			return true
		}
	}
	return false
}

// columnIndex mengubah "C7" menjadi 2.
func columnIndex(ref string) int {
	n := 0
	for _, c := range ref {
		if c < 'A' || c > 'Z' {
			break
		}
		n = n*26 + int(c-'A'+1)
		if n > maxColumns {
			break
		}
	}
	return n - 1
}

type xmlRow struct {
	Number int `xml:"r,attr"`
	Cells  []struct {
		Ref    string   `xml:"r,attr"`
		Type   string   `xml:"t,attr"`
		Style  int      `xml:"s,attr"`
		Value  string   `xml:"v"`
		Inline richText `xml:"is"`
	} `xml:"c"`
}

// cells mengubah satu baris XML menjadi teks per kolom.
func (w *workbook) cells(row xmlRow) []string {
	var cells []string
	for _, c := range row.Cells {
		col := len(cells)
		if c.Ref != "" {
			col = columnIndex(c.Ref)
		}
		if col < 0 || col >= maxColumns {
			continue
		}
		for len(cells) <= col {
			cells = append(cells, "")
		}
		switch c.Type {
		case "s":
			if i, err := strconv.Atoi(c.Value); err == nil && i >= 0 && i < len(w.shared) {
				cells[col] = w.shared[i]
			}
		case "inlineStr":
			cells[col] = c.Inline.String()
		case "str", "e", "b", "d":
			cells[col] = c.Value
		default:
			cells[col] = w.number(c.Value, c.Style)
		}
	}
	return cells
}

// rows mengembalikan isi sheet sebagai teks. Sel bertanggal menjadi YYYY-MM-DD.
func (w *workbook) rows(sheet string) ([][]string, error) {
	if w.legacy != nil {
		return w.legacy.rows(sheet)
	}
	location, ok := w.paths[sheet]
	if !ok {
		return nil, fmt.Errorf("sheet %q tidak ada", sheet)
	}
	var doc struct {
		Rows []xmlRow `xml:"sheetData>row"`
	}
	if err := w.decode(location, &doc); err != nil {
		return nil, err
	}

	var out [][]string
	for _, row := range doc.Rows {
		number := row.Number
		if number == 0 {
			number = len(out) + 1
		}
		if number > maxRows {
			return nil, fmt.Errorf("sheet lebih dari %d baris", maxRows)
		}
		for len(out) < number {
			out = append(out, nil)
		}
		out[number-1] = w.cells(row)
	}
	return out, nil
}

func (w *workbook) number(raw string, style int) string {
	n, err := strconv.ParseFloat(raw, 64)
	if err != nil || math.IsInf(n, 0) || math.IsNaN(n) {
		return raw
	}
	if style >= 0 && style < len(w.dates) && w.dates[style] && n > 0 && n < 3_000_000 {
		// Hari ke-n sejak 30 Desember 1899.
		return time.Date(1899, 12, 30, 0, 0, 0, 0, time.UTC).AddDate(0, 0, int(n)).Format(time.DateOnly)
	}
	// Angka panjang seperti NIB bisa tersimpan sebagai 9.12E+12.
	return strconv.FormatFloat(n, 'f', -1, 64)
}

/* ---------- Penulis ---------- */

var xlsxParts = map[string]string{
	"[Content_Types].xml": `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">` +
		`<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>` +
		`<Default Extension="xml" ContentType="application/xml"/>` +
		`<Override PartName="/xl/workbook.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/>` +
		`<!--sheets-->` +
		`<Override PartName="/xl/styles.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.styles+xml"/>` +
		`</Types>`,
	"_rels/.rels": `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
		`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="xl/workbook.xml"/>` +
		`</Relationships>`,
	// Gaya 0 biasa, gaya 1 tebal.
	"xl/styles.xml": `<styleSheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main">` +
		`<fonts count="2"><font><sz val="11"/><name val="Calibri"/></font><font><b/><sz val="11"/><name val="Calibri"/></font></fonts>` +
		`<fills count="2"><fill><patternFill patternType="none"/></fill><fill><patternFill patternType="gray125"/></fill></fills>` +
		`<borders count="1"><border/></borders>` +
		`<cellStyleXfs count="1"><xf/></cellStyleXfs>` +
		`<cellXfs count="2"><xf xfId="0"/><xf xfId="0" fontId="1" applyFont="1"/></cellXfs>` +
		`<cellStyles count="1"><cellStyle name="Normal" xfId="0" builtinId="0"/></cellStyles>` +
		`</styleSheet>`,
}

func columnName(index int) string {
	name := ""
	for index >= 0 {
		name = string(rune('A'+index%26)) + name
		index = index/26 - 1
	}
	return name
}

func escapeXML(value string) string {
	var b strings.Builder
	xml.EscapeText(&b, []byte(value))
	return b.String()
}

type sheetData struct {
	Name      string
	Rows      [][]string
	HeaderRow int   // baris 1 sampai ini ditebalkan
	Widths    []int // lebar kolom; kolom selebihnya memakai lebar terakhir
	Numbers   bool  // isi berupa angka ditulis sebagai angka, bukan teks
}

var (
	exportWidths = []int{7, 7, 24}
	plainNumber  = regexp.MustCompile(`^-?(0|[1-9]\d{0,14})(\.\d+)?$`)
)

func writeXLSX(name string, rows [][]string, headerRow int) ([]byte, error) {
	return writeWorkbook([]sheetData{{Name: name, Rows: rows, HeaderRow: headerRow, Widths: exportWidths}})
}

func (s sheetData) xml() string {
	var data strings.Builder
	data.WriteString(`<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main">`)
	if s.HeaderRow > 0 {
		// Baris judul tetap terlihat saat digulir.
		fmt.Fprintf(&data, `<sheetViews><sheetView workbookViewId="0"><pane ySplit="%d" topLeftCell="A%d" activePane="bottomLeft" state="frozen"/></sheetView></sheetViews>`,
			s.HeaderRow, s.HeaderRow+1)
	}
	if len(s.Widths) > 0 {
		data.WriteString(`<cols>`)
		for i, width := range s.Widths {
			last := i + 1
			if i == len(s.Widths)-1 {
				last = 40
			}
			fmt.Fprintf(&data, `<col min="%d" max="%d" width="%d" customWidth="1"/>`, i+1, last, width)
		}
		data.WriteString(`</cols>`)
	}
	data.WriteString(`<sheetData>`)
	for i, row := range s.Rows {
		fmt.Fprintf(&data, `<row r="%d">`, i+1)
		style := 0
		if i < s.HeaderRow {
			style = 1
		}
		for j, value := range row {
			if s.Numbers && plainNumber.MatchString(value) {
				fmt.Fprintf(&data, `<c r="%s%d" s="%d"><v>%s</v></c>`, columnName(j), i+1, style, value)
				continue
			}
			fmt.Fprintf(&data, `<c r="%s%d" s="%d" t="inlineStr"><is><t xml:space="preserve">%s</t></is></c>`,
				columnName(j), i+1, style, escapeXML(value))
		}
		data.WriteString(`</row>`)
	}
	data.WriteString(`</sheetData></worksheet>`)
	return data.String()
}

// writeWorkbook membuat berkas Excel. Teks ditulis sebagai string, jadi isi seperti
// "=1+1" tidak pernah dijalankan sebagai rumus.
func writeWorkbook(sheets []sheetData) ([]byte, error) {
	const relations = `http://schemas.openxmlformats.org/officeDocument/2006/relationships`
	var list, links, types strings.Builder
	parts := map[string]string{}
	for i, sheet := range sheets {
		n := i + 1
		fmt.Fprintf(&list, `<sheet name="%s" sheetId="%d" r:id="rId%d"/>`, escapeXML(sheet.Name), n, n)
		fmt.Fprintf(&links, `<Relationship Id="rId%d" Type="%s/worksheet" Target="worksheets/sheet%d.xml"/>`, n, relations, n)
		fmt.Fprintf(&types, `<Override PartName="/xl/worksheets/sheet%d.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/>`, n)
		parts[fmt.Sprintf("xl/worksheets/sheet%d.xml", n)] = sheet.xml()
	}
	fmt.Fprintf(&links, `<Relationship Id="rId%d" Type="%s/styles" Target="styles.xml"/>`, len(sheets)+1, relations)
	parts["xl/workbook.xml"] = `<workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="` + relations + `">` +
		`<sheets>` + list.String() + `</sheets></workbook>`
	parts["xl/_rels/workbook.xml.rels"] = `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` + links.String() + `</Relationships>`
	parts["[Content_Types].xml"] = strings.Replace(xlsxParts["[Content_Types].xml"], "<!--sheets-->", types.String(), 1)
	for name, body := range xlsxParts {
		if _, set := parts[name]; !set {
			parts[name] = body
		}
	}

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range parts {
		f, err := zw.Create(name)
		if err != nil {
			return nil, err
		}
		if _, err := io.WriteString(f, xml.Header+body); err != nil {
			return nil, err
		}
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
