package main

import (
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestExpiryStatus(t *testing.T) {
	// Sore hari di Lampung: selisihnya tetap dihitung per tanggal kalender.
	today := time.Date(2026, 12, 17, 23, 30, 0, 0, wib)
	for value, want := range map[string]struct {
		status string
		days   int
	}{
		"2026-12-16":   {expiryExpired, -1},
		"2026-12-17":   {expiryCritical, 0},
		"2027-01-16":   {expiryCritical, 30},
		"2027-01-17":   {expiryWarning, 31},
		"2027-03-17":   {expiryWarning, 90},
		"2027-03-18":   {expirySafe, 91},
		"Seumur Hidup": {expiryLifetime, 0},
		lifetimeLabel:  {expiryLifetime, 0},
		"lima tahun":   {expiryUnknown, 0},
		"":             {expiryUnknown, 0},
	} {
		if status, days := expiryStatus(value, today); status != want.status || days != want.days {
			t.Errorf("%q = %s %d, seharusnya %s %d", value, status, days, want.status, want.days)
		}
	}
}

func sample(name, requested, issued string) record {
	return record{permit: permit{Nama: name, NIB: "1", Kategori: "Perizinan", Resiko: "RENDAH",
		TanggalPermohonan: requested, TanggalIzin: issued}}
}

func TestDashboardAndSLA(t *testing.T) {
	records := []record{
		sample("PT A", "2026-01-10", "2026-01-12"),
		sample("pt a ", "2026-04-01", "2026-04-11"),
		sample("PT B", "2025-02-01", ""),
		sample("PT C", "", "2026-01-01"),
	}

	year := buildDashboard(records, period{Type: "tahunan", Year: 2026})
	if year.Total != 2 || year.Companies != 1 || year.SLA.Done != 2 || year.SLA.Average != 6 || year.SLA.Median != 6 {
		t.Fatalf("tahunan: %+v", year)
	}
	if !reflect.DeepEqual(year.Years, []int{2026, 2025}) || len(year.Trend.Dots) != 12 || year.Trend.Dots[3].Count != 1 || year.Trend.Dots[0].Label != "Jan" {
		t.Fatalf("tren: %+v %v", year.Trend, year.Years)
	}
	if got := buildDashboard(records, period{Type: "triwulan", Year: 2026, Quarter: 2}).Total; got != 1 {
		t.Errorf("triwulan 2 = %d", got)
	}
	if got := buildDashboard(records, period{Type: "bulanan", Year: 2026, Month: 1}).Total; got != 1 {
		t.Errorf("Januari = %d", got)
	}
	all := buildDashboard(records, period{Type: "semua"})
	if all.Total != 4 || all.SLA.Pending != 2 {
		t.Errorf("semua: %+v", all)
	}
	// Semua waktu: dari Februari 2025 sampai April 2026, bulan kosong ikut tergambar.
	if n := len(all.Trend.Dots); n != 15 || all.Trend.Dots[0].Label != "Feb 25" || all.Trend.Dots[14].Count != 1 || all.Trend.Top != 1 {
		t.Errorf("tren semua waktu: %d titik, %+v", len(all.Trend.Dots), all.Trend)
	}
}

func TestDonut(t *testing.T) {
	arcs := donut([]bar{{Label: "A", Count: 3}, {Label: "B", Count: 1}})
	if arcs[0].Slot != 1 || arcs[1].Slot != 2 {
		t.Errorf("warna: %+v", arcs)
	}
	// 75% dan 25% dari lingkaran berkeliling 100, dikurangi jarak 0,8 di antaranya.
	if arcs[0].Dash != "74.20 25.80" || arcs[0].Offset != "-0.40" || arcs[1].Dash != "24.20 75.80" || arcs[1].Offset != "-75.40" {
		t.Errorf("busur: %+v", arcs)
	}
	if got := donut(nil); got != nil {
		t.Errorf("kosong: %v", got)
	}
}

func TestExportRows(t *testing.T) {
	r := sample("PT A", "2026-03-05", "2026-03-09")
	r.NomorPermohonan = "I-1"
	r.MasaBerlaku = lifetimeLabel
	row := exportRows([]record{r}, 2026)[5]
	for i, want := range map[int]string{17: "I-1 (5 Maret 2026)", 21: "09/03/2026", 22: lifetimeLabel, 6: "-"} {
		if row[i] != want {
			t.Errorf("kolom %s = %q, seharusnya %q", exportHeader[i], row[i], want)
		}
	}
}

func TestReturnPath(t *testing.T) {
	for raw, want := range map[string]string{
		"/data?q=a&hal=2&pesan=x": "/data?hal=2&pesan=dihapus&q=a",
		"https://jahat.example/x": "/data?pesan=dihapus",
		"//jahat.example/data":    "/data?pesan=dihapus",
		"/pengguna":               "/data?pesan=dihapus",
	} {
		if got := returnPath(raw, "pesan=dihapus"); got != want {
			t.Errorf("%q = %q", raw, got)
		}
	}
}

func TestXLSXRoundTrip(t *testing.T) {
	rows := [][]string{{"Judul"}, {}, {"NIB", "Nama"}, {"0912000123", "PT <A> & B =1+1"}}
	data, err := writeXLSX("Data", rows, 3)
	if err != nil {
		t.Fatal(err)
	}
	book, err := openWorkbook(data)
	if err != nil {
		t.Fatal(err)
	}
	got, err := book.rows("Data")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 4 || got[3][0] != "0912000123" || got[3][1] != "PT <A> & B =1+1" || got[1] != nil && len(got[1]) != 0 {
		t.Fatalf("isi berubah: %q", got)
	}
	if _, err := openWorkbook([]byte("bukan zip")); err == nil {
		t.Error("berkas rusak harus ditolak")
	}
}

func TestImportParsing(t *testing.T) {
	for raw, want := range map[string]string{
		"5 Maret 2026":                    "2026-03-05",
		"Bandar Lampung, 05 januari 2026": "2026-01-05",
		"2026-03-05 00:00:00":             "2026-03-05",
		"Selama Perusahaan Berdiri":       lifetimeLabel,
		"31 Februari 2026":                "31 Februari 2026",
		"-":                               "",
		"nan":                             "",
		"5 tahun":                         "5 tahun",
	} {
		if got := indonesianDate(raw); got != want {
			t.Errorf("indonesianDate(%q) = %q, seharusnya %q", raw, got, want)
		}
	}
	number, date := splitRequest("Nomor Permohonan : I-2026/ABC.1 (5 Maret 2026)")
	if number != "I-2026/ABC.1" || date != "2026-03-05" {
		t.Errorf("permohonan = %q %q", number, date)
	}

	headers := strings.Split("NO|NAMA PENGGUNA\nLAYANAN|NIB|NOMOR DAN TANGGAL PERMOHONAN REKOMENDASI|NOMOR DAN TANGGAL PERMOHONAN|PEMILIK / PENGURUS", "|")
	mapping := autoMapping(headers)
	for key, column := range map[string]int{
		"nama_pengguna_layanan": 1, "nib": 2, "nomor_tanggal_permohonan_rekomendasi": 3,
		"nomor_tanggal_permohonan": 4, "pemilik_pengurus": 5,
	} {
		if mapping[key] != column {
			t.Errorf("%s -> %d, seharusnya %d", key, mapping[key], column)
		}
	}
}

func TestThousands(t *testing.T) {
	for n, want := range map[int]string{0: "0", 999: "999", 1000: "1.000", 1234567: "1.234.567", -1500: "-1.500"} {
		if got := thousands(n); got != want {
			t.Errorf("%d = %q", n, got)
		}
	}
}
