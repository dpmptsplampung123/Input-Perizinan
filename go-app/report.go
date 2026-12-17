// Perhitungan murni untuk masa berlaku, SLA, dashboard, dan export.
package main

import (
	"cmp"
	"slices"
	"strconv"
	"strings"
	"time"
)

var monthNames = [...]string{"Januari", "Februari", "Maret", "April", "Mei", "Juni",
	"Juli", "Agustus", "September", "Oktober", "November", "Desember"}

// parseDate membaca tanggal ISO. Nilai lama kadang membawa jam di belakangnya.
func parseDate(value string) (time.Time, bool) {
	value, _, _ = strings.Cut(strings.TrimSpace(value), " ")
	t, err := time.Parse(time.DateOnly, value)
	return t, err == nil
}

func shortDate(value string) string {
	if t, ok := parseDate(value); ok {
		return t.Format("02/01/2006")
	}
	if value == "" {
		return "-"
	}
	return value
}

func longDate(value string) string {
	if t, ok := parseDate(value); ok {
		return strconv.Itoa(t.Day()) + " " + monthNames[t.Month()-1] + " " + strconv.Itoa(t.Year())
	}
	return value
}

/* ---------- Masa berlaku ---------- */

const (
	expiryCritical = "kritis"
	expiryWarning  = "perhatian"
	expiryExpired  = "habis"
	expirySafe     = "aman"
	expiryLifetime = "selamanya"
	expiryUnknown  = ""
)

func isLifetime(value string) bool {
	v := strings.ToLower(strings.TrimSpace(value))
	return v == "seumur hidup" || v == strings.ToLower(lifetimeLabel)
}

// expiryStatus mengelompokkan masa berlaku terhadap tanggal hari ini.
// days bernilai negatif bila sudah lewat.
func expiryStatus(value string, today time.Time) (status string, days int) {
	if isLifetime(value) {
		return expiryLifetime, 0
	}
	end, ok := parseDate(value)
	if !ok {
		return expiryUnknown, 0
	}
	y, m, d := today.Date()
	days = int(end.Sub(time.Date(y, m, d, 0, 0, 0, 0, time.UTC)).Hours() / 24)
	switch {
	case days < 0:
		return expiryExpired, days
	case days <= 30:
		return expiryCritical, days
	case days <= 90:
		return expiryWarning, days
	}
	return expirySafe, days
}

/* ---------- SLA ---------- */

// slaDays adalah jarak tanggal permohonan ke tanggal izin.
func slaDays(requested, issued string) (int, bool) {
	from, ok1 := parseDate(requested)
	to, ok2 := parseDate(issued)
	if !ok1 || !ok2 {
		return 0, false
	}
	return int(to.Sub(from).Hours() / 24), true
}

type slaSummary struct {
	Done    int
	Pending int
	Average float64
	Median  float64
}

func summarizeSLA(records []record) slaSummary {
	var days []int
	var s slaSummary
	total := 0
	for _, r := range records {
		if d, ok := slaDays(r.TanggalPermohonan, r.TanggalIzin); ok {
			days = append(days, d)
			total += d
		} else {
			s.Pending++
		}
	}
	s.Done = len(days)
	if s.Done == 0 {
		return s
	}
	slices.Sort(days)
	s.Average = float64(total) / float64(s.Done)
	s.Median = float64(days[(s.Done-1)/2]+days[s.Done/2]) / 2
	return s
}

/* ---------- Dashboard ---------- */

type period struct {
	Type    string // "semua", "tahunan", "triwulan", "bulanan"
	Year    int
	Quarter int
	Month   int
}

func (p period) months() (first, last int) {
	switch p.Type {
	case "triwulan":
		return p.Quarter*3 - 2, p.Quarter * 3
	case "bulanan":
		return p.Month, p.Month
	}
	return 1, 12
}

func (p period) includes(date string) bool {
	if p.Type == "semua" {
		return true
	}
	t, ok := parseDate(date)
	if !ok || t.Year() != p.Year {
		return false
	}
	first, last := p.months()
	return int(t.Month()) >= first && int(t.Month()) <= last
}

type bar struct {
	Label   string
	Count   int
	Percent int // bagian dari total, untuk teks
	Width   int // panjang batang terhadap nilai terbesar
	Active  bool
	X, Y    int // posisi batang pada grafik tren
}

type dashboardData struct {
	Total, Companies, NIBs int
	SLA                    slaSummary
	Risk, Category         []bar
	Document, Request      []bar
	Location               []bar
	Trend                  []bar
	Years                  []int
}

func distribution(counts map[string]int, limit int) []bar {
	var out []bar
	total, largest := 0, 0
	for label, n := range counts {
		out = append(out, bar{Label: label, Count: n})
		total += n
		largest = max(largest, n)
	}
	slices.SortFunc(out, func(a, b bar) int {
		return cmp.Or(cmp.Compare(b.Count, a.Count), cmp.Compare(a.Label, b.Label))
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	for i := range out {
		out[i].Percent = (out[i].Count*100 + total/2) / total
		out[i].Width = max(1, out[i].Count*100/largest)
	}
	return out
}

func buildDashboard(records []record, p period) dashboardData {
	companies, nibs := map[string]bool{}, map[string]bool{}
	years := map[int]bool{}
	counts := [5]map[string]int{{}, {}, {}, {}, {}}
	var trend [12]int
	var selected []record

	add := func(index int, value string) {
		if value = strings.TrimSpace(value); value != "" {
			counts[index][value]++
		}
	}

	for _, r := range records {
		if t, ok := parseDate(r.TanggalPermohonan); ok {
			years[t.Year()] = true
			if t.Year() == p.Year {
				trend[t.Month()-1]++
			}
		}
		if !p.includes(r.TanggalPermohonan) {
			continue
		}
		selected = append(selected, r)
		if name := strings.ToLower(strings.TrimSpace(r.Nama)); name != "" {
			companies[name] = true
		}
		if nib := strings.TrimSpace(r.NIB); nib != "" {
			nibs[nib] = true
		}
		add(0, r.Resiko)
		add(1, r.Kategori)
		add(2, r.JenisDokumen)
		add(3, r.JenisPermohonan)
		add(4, r.LokasiUsaha)
	}

	d := dashboardData{
		Total:     len(selected),
		Companies: len(companies),
		NIBs:      len(nibs),
		SLA:       summarizeSLA(selected),
		Risk:      distribution(counts[0], 0),
		Category:  distribution(counts[1], 0),
		Document:  distribution(counts[2], 0),
		Request:   distribution(counts[3], 0),
		Location:  distribution(counts[4], 10),
	}

	for y := range years {
		d.Years = append(d.Years, y)
	}
	slices.SortFunc(d.Years, func(a, b int) int { return b - a })

	if p.Type != "semua" {
		largest := max(1, slices.Max(trend[:]))
		first, last := p.months()
		for i, n := range trend {
			height := 0
			if n > 0 {
				height = max(2, n*150/largest)
			}
			d.Trend = append(d.Trend, bar{
				Label: monthNames[i][:3], Count: n, Width: height,
				Active: i+1 >= first && i+1 <= last,
				X:      i*50 + 13, Y: 170 - height,
			})
		}
	}
	return d
}

/* ---------- Export ---------- */

var exportHeader = []string{"No", "ID", "Sektor", "Jenis Perizinan", "Nama Pengguna Layanan", "NIB",
	"Alamat", "Pemilik/Pengurus", "Gender", "Lokasi Usaha", "Luas Lahan", "KBLI", "Jenis Usaha",
	"Risiko", "Rencana Nilai Investasi", "Kapasitas", "Jenis Permohonan", "Nomor & Tanggal Permohonan",
	"Nomor & Tanggal Permohonan Rekom", "Nomor & Tanggal Rekomendasi", "Nomor Izin", "Tanggal Izin",
	"Masa Berlaku", "NPWP", "Telepon", "Email", "Jenis Dokumen", "Keterangan"}

func dash(value string) string {
	return cmp.Or(value, "-")
}

// exportRows mengikuti susunan export aplikasi lama, termasuk tiga baris judul.
func exportRows(records []record, year int) [][]string {
	rows := [][]string{
		{"DATA PENGGUNA LAYANAN PERIZINAN, PERIZINAN BERUSAHA, DAN NONPERIZINAN"},
		{"YANG DITERBITKAN DINAS PENANAMAN MODAL DAN PELAYANAN TERPADU SATU PINTU PROVINSI LAMPUNG"},
		{"TAHUN " + strconv.Itoa(year)},
		{},
		exportHeader,
	}
	for i, r := range records {
		request := r.NomorPermohonan
		if date := longDate(r.TanggalPermohonan); request != "" && date != "" {
			request += " (" + date + ")"
		}
		validity := shortDate(r.MasaBerlaku)
		rows = append(rows, []string{
			strconv.Itoa(i + 1), strconv.Itoa(r.ID), dash(r.Sektor), dash(r.Kategori), dash(r.Nama), dash(r.NIB),
			dash(r.Alamat), dash(r.Pemilik), "-", dash(r.LokasiUsaha), dash(r.LuasLahan), dash(r.KBLI), dash(r.JenisUsaha),
			dash(r.Resiko), dash(r.RencanaInvestasi), dash(r.Kapasitas), dash(r.JenisPermohonan), dash(request),
			dash(r.NomorPermohonanRekom), dash(r.NomorRekom), dash(r.NomorIzin), shortDate(r.TanggalIzin),
			validity, dash(r.NPWP), dash(r.Telepon), dash(r.Email), dash(r.JenisDokumen), dash(r.Keterangan),
		})
	}
	return rows
}
