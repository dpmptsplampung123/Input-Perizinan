package main

import (
	"os"
	"strings"
	"testing"
)

// testdata/contoh.xls dibuat dengan Microsoft Excel (Simpan Sebagai: Excel 97-2003):
// 400 baris di sheet "PKL 2026" dan satu sheet kedua. Isinya sengaja memuat tanggal
// asli, NIB berupa angka, rumus, teks Unicode, dan tabel string yang lebih besar
// dari satu rekaman BIFF (supaya rekaman CONTINUE ikut teruji).
func TestReadRealXLS(t *testing.T) {
	data, err := os.ReadFile("testdata/contoh.xls")
	if err != nil {
		t.Skip("testdata/contoh.xls tidak ada")
	}
	book, err := openWorkbook(data)
	if err != nil {
		t.Fatal(err)
	}
	if len(book.Sheets) != 2 || book.Sheets[0] != "PKL 2026" || book.Sheets[1] != "Sheet Kedua" {
		t.Fatalf("sheet: %q", book.Sheets)
	}
	rows, err := book.rows("PKL 2026")
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 405 {
		t.Fatalf("jumlah baris %d", len(rows))
	}
	if rows[0][0] != "DATA PENGGUNA LAYANAN PERIZINAN" || rows[4][1] != "NAMA PENGGUNA LAYANAN" {
		t.Errorf("judul: %q %q", rows[0], rows[4])
	}

	first := rows[5] // baris data pertama (i = 1)
	want := []string{"1", "PT Contoh Maju Bersama Nomor 1 dengan nama yang cukup panjang supaya tabel string besar",
		"9120101234001", "2026-03-06", "2031-03-06", "Nomor Permohonan : I-1 (2 Maret 2026)", "10", "3",
		"PT Contoh Maju Bersama Nomor 1 dengan nama yang cukup panjang supaya tabel string besar!", "2"}
	for i, w := range want {
		if i >= len(first) || first[i] != w {
			t.Errorf("sel 1.%d = %q, seharusnya %q", i, first[i], w)
		}
	}

	// Baris ke-7 berisi teks Unicode (string 16-bit), baris ke-5 teks masa berlaku.
	if got := rows[11][1]; !strings.Contains(got, "Ünïcode Ké 7 ✓ Sejahtera") {
		t.Errorf("unicode: %q", got)
	}
	if rows[9][4] != "Selama Perusahaan Berdiri" {
		t.Errorf("masa berlaku teks: %q", rows[9][4])
	}
	// String terakhir ada jauh di dalam tabel string, melewati batas rekaman CONTINUE.
	last := rows[404]
	if last[0] != "400" || !strings.HasPrefix(last[1], "PT Contoh Maju Bersama Nomor 400 ") || last[9] != "800" {
		t.Errorf("baris terakhir: %q", last)
	}

	second, err := book.rows("Sheet Kedua")
	if err != nil || len(second) != 2 || second[0][0] != "halo" || second[1][0] != "TRUE" {
		t.Errorf("sheet kedua: %q %v", second, err)
	}
}

func TestImportXLS(t *testing.T) {
	data, err := os.ReadFile("testdata/contoh.xls")
	if err != nil {
		t.Skip("testdata/contoh.xls tidak ada")
	}
	res, err := parseImport(data, func(string) string { return "" }, "Dinas Uji", "Perizinan")
	if err != nil {
		t.Fatal(err)
	}
	if res.Sheet != "PKL 2026" || res.Total != 400 {
		t.Fatalf("sheet %q, total %d", res.Sheet, res.Total)
	}
	p := res.permits[0]
	if p.NIB != "9120101234001" || p.TanggalIzin != "2026-03-06" || p.MasaBerlaku != "2031-03-06" ||
		p.NomorPermohonan != "I-1" || p.TanggalPermohonan != "2026-03-02" {
		t.Errorf("baris pertama: %+v", p)
	}
	if res.permits[4].MasaBerlaku != lifetimeLabel {
		t.Errorf("masa berlaku selamanya: %q", res.permits[4].MasaBerlaku)
	}
}

func TestBrokenXLS(t *testing.T) {
	for name, data := range map[string][]byte{
		"terpotong": []byte(oleMagic + "tidak lengkap"),
		"acak":      append([]byte(oleMagic), make([]byte, 600)...),
	} {
		if _, err := openWorkbook(data); err == nil {
			t.Errorf("%s: seharusnya ditolak", name)
		}
	}
}
