// Laporan Excel per periode: rekap per sektor, per bulan, per jenis, dan rinciannya.
package main

import (
	"cmp"
	"log"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

func (p period) label() string {
	switch p.Type {
	case "triwulan":
		return "Triwulan " + strconv.Itoa(p.Quarter) + " Tahun " + strconv.Itoa(p.Year)
	case "bulanan":
		return monthNames[p.Month-1] + " " + strconv.Itoa(p.Year)
	case "tahunan":
		return "Tahun " + strconv.Itoa(p.Year)
	}
	return "Semua Waktu"
}

// slug dipakai sebagai nama berkas.
func (p period) slug() string {
	return strings.ToLower(strings.ReplaceAll(p.label(), " ", "-"))
}

func averageText(s slaSummary) string {
	if s.Done == 0 {
		return "-"
	}
	return strconv.FormatFloat(s.Average, 'f', 1, 64)
}

func issued(r record) bool {
	_, ok := parseDate(r.TanggalIzin)
	return ok
}

// recapSheets menyusun laporan. Data masuk ke sebuah periode menurut tanggal
// permohonannya, sama seperti dashboard.
func recapSheets(records []record, sektor []string, p period) []sheetData {
	var selected []record
	for _, r := range records {
		if p.includes(r.TanggalPermohonan) {
			selected = append(selected, r)
		}
	}
	title := func(text string) [][]string {
		return [][]string{
			{text}, {"DINAS PENANAMAN MODAL DAN PELAYANAN TERPADU SATU PINTU PROVINSI LAMPUNG"},
			{strings.ToUpper(p.label())}, {},
		}
	}

	bySector := map[string][]record{}
	for _, r := range selected {
		bySector[r.Sektor] = append(bySector[r.Sektor], r)
	}
	names := slices.Clone(sektor)
	for name := range bySector { // nilai lama di luar daftar tetap ikut dihitung
		if !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	slices.Sort(names[len(sektor):])

	header := slices.Concat([]string{"No", "Sektor"}, categories, []string{"Lainnya", "Jumlah", "Sudah terbit", "Rata-rata SLA (hari)"})
	perSector := append(title("REKAPITULASI PERMOHONAN PERIZINAN PER SEKTOR"), header)
	recapRow := func(no, name string, group []record) []string {
		counts := make([]int, len(categories)+1)
		done := 0
		for _, r := range group {
			i := slices.Index(categories, r.Kategori)
			if i < 0 {
				i = len(categories)
			}
			counts[i]++
			if issued(r) {
				done++
			}
		}
		row := []string{no, name}
		for _, n := range counts {
			row = append(row, strconv.Itoa(n))
		}
		return append(row, strconv.Itoa(len(group)), strconv.Itoa(done), averageText(summarizeSLA(group)))
	}
	for i, name := range names {
		perSector = append(perSector, recapRow(strconv.Itoa(i+1), cmp.Or(name, "(tanpa sektor)"), bySector[name]))
	}
	perSector = append(perSector, recapRow("", "JUMLAH", selected))

	byMonth := map[string][]record{}
	undated := 0
	for _, r := range selected {
		if t, ok := parseDate(r.TanggalPermohonan); ok {
			key := t.Format("2006-01")
			byMonth[key] = append(byMonth[key], r)
		} else {
			undated++
		}
	}
	var months []string
	if p.Type == "semua" {
		for key := range byMonth {
			months = append(months, key)
		}
		slices.Sort(months)
	} else {
		first, last := p.months()
		for m := first; m <= last; m++ {
			months = append(months, pad(p.Year, 4)+"-"+pad(m, 2))
		}
	}
	perMonth := append(title("REKAPITULASI PERMOHONAN PERIZINAN PER BULAN"),
		slices.Concat([]string{"No", "Bulan"}, header[2:]))
	for i, key := range months {
		t, _ := time.Parse("2006-01", key)
		perMonth = append(perMonth, recapRow(strconv.Itoa(i+1), monthNames[t.Month()-1]+" "+strconv.Itoa(t.Year()), byMonth[key]))
	}
	if undated > 0 {
		perMonth = append(perMonth, []string{"", "Tanpa tanggal permohonan", "", "", "", "", strconv.Itoa(undated)})
	}
	perMonth = append(perMonth, recapRow("", "JUMLAH", selected))

	kinds := append(title("REKAPITULASI MENURUT JENIS"), []string{"Kelompok", "Isian", "Jumlah"})
	for _, group := range []struct {
		label string
		value func(record) string
	}{
		{"Tingkat risiko", func(r record) string { return r.Resiko }},
		{"Jenis dokumen", func(r record) string { return r.JenisDokumen }},
		{"Jenis permohonan", func(r record) string { return r.JenisPermohonan }},
	} {
		counts := map[string]int{}
		for _, r := range selected {
			counts[cmp.Or(strings.TrimSpace(group.value(r)), "(belum diisi)")]++
		}
		for _, b := range distribution(counts, 0) {
			kinds = append(kinds, []string{group.label, b.Label, strconv.Itoa(b.Count)})
		}
	}

	detail := exportRows(selected, p.Year)
	detail[2] = []string{strings.ToUpper(p.label())}
	return []sheetData{
		{Name: "Rekap Sektor", Rows: perSector, HeaderRow: 5, Numbers: true, Widths: []int{6, 74, 14, 20, 16, 10, 10, 14, 20}},
		{Name: "Rekap Bulan", Rows: perMonth, HeaderRow: 5, Numbers: true, Widths: []int{6, 28, 14, 20, 16, 10, 10, 14, 20}},
		{Name: "Rekap Jenis", Rows: kinds, HeaderRow: 5, Numbers: true, Widths: []int{20, 30, 10}},
		{Name: "Rincian Data", Rows: detail, HeaderRow: 5, Widths: exportWidths},
	}
}

func sendWorkbook(w http.ResponseWriter, name string, sheets []sheetData) {
	body, err := writeWorkbook(sheets)
	if err != nil {
		log.Printf("excel %s: %v", name, err)
		http.Error(w, "Berkas Excel tidak bisa dibuat.", http.StatusInternalServerError)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet")
	h.Set("Content-Disposition", `attachment; filename="`+name+`.xlsx"`)
	w.Write(body)
}

func (s *server) exportReport(w http.ResponseWriter, r *http.Request) {
	records, err := s.store.permits(r.Context(), listFilter{}, 0, 0)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	years := buildDashboard(records, period{Type: "semua"}).Years
	p := requestPeriod(r.URL.Query(), years, time.Now().In(wib))
	sendWorkbook(w, "laporan-perizinan-"+p.slug(), recapSheets(records, s.sektor, p))
}

func (s *server) exportExpiry(w http.ResponseWriter, r *http.Request) {
	view, rows, err := s.expiry(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	label := ""
	for _, t := range view.Tabs {
		if t.Active {
			label = t.Label + " (" + t.Hint + ")"
		}
	}
	now := time.Now().In(wib)
	out := [][]string{
		{"DAFTAR MASA BERLAKU IZIN: " + strings.ToUpper(label)},
		{cmp.Or(view.Filter.Sektor, "SEMUA SEKTOR")},
		{"Per tanggal " + longDate(now.Format(time.DateOnly))},
		{},
		{"No", "ID", "Nama Pengguna Layanan", "Sektor", "Nomor Izin", "Tanggal Izin", "Berlaku Hingga", "Sisa Hari", "Telepon", "Email", "Alamat"},
	}
	for i, e := range rows {
		days := strconv.Itoa(e.Days)
		if view.Status == expiryLifetime {
			days = "-"
		}
		out = append(out, []string{strconv.Itoa(i + 1), strconv.Itoa(e.ID), dash(e.Nama), dash(e.Sektor), dash(e.NomorIzin),
			shortDate(e.TanggalIzin), shortDate(e.MasaBerlaku), days, dash(e.Telepon), dash(e.Email), dash(e.Alamat)})
	}
	sendWorkbook(w, "masa-berlaku-"+view.Status+"-"+now.Format(time.DateOnly), []sheetData{
		{Name: "Masa Berlaku", Rows: out, HeaderRow: 5, Widths: []int{7, 7, 34, 50, 28, 14, 16, 11, 18, 28, 40}},
	})
}
