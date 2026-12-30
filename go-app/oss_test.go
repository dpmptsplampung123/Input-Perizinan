package main

import (
	"bytes"
	"context"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var (
	nibHeader  = []string{"No.", "nib", "Day of tanggal_terbit_oss", "nama_perusahaan", "status_penanaman_modal", "uraian_skala_usaha", "uraian_jenis_perusahaan", "alamat_perusahaan", "kab_kota", "email", "nomor_telp"}
	pbbrHeader = []string{"No.", "id_permohonan_izin", "nib", "id_proyek", "Status PM", "kab_kota", "kbli", "Status Perizinan", "kewenangan", "Day of tgl_izin"}
)

// ossTestFile menulis berkas dengan sheet rekap di depan, seperti berkas aslinya.
func ossTestFile(t *testing.T, name string, rows ...[]string) string {
	t.Helper()
	data, err := writeWorkbook([]sheetData{
		{Name: "REKAP", Rows: [][]string{{"Skala", "Jumlah"}, {"Usaha Mikro", "2"}}, Numbers: true},
		{Name: "Sheet 1", Rows: rows, HeaderRow: 1},
	})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestOSSCleaning(t *testing.T) {
	for in, want := range map[string]string{"7/31/2026": "2026-07-31", "31 July 2026": "2026-07-31", "2026-07-31": "2026-07-31", "": ""} {
		if got, err := cleanDate(in); err != nil || got != want {
			t.Errorf("cleanDate(%q) = %q, %v", in, got, err)
		}
	}
	if _, err := cleanDate("31/7/2026"); err == nil {
		t.Error("tanggal hari/bulan/tahun harus ditolak, bukan ditebak")
	}
	for in, want := range map[string][2]string{"49231v2025": {"49231", "2025"}, "1111": {"01111", ""}, "": {}} {
		if code, version, err := splitKBLI(in); err != nil || code != want[0] || version != want[1] {
			t.Errorf("splitKBLI(%q) = %q, %q, %v", in, code, version, err)
		}
	}
	if got, _ := cleanRegion("Kab.Tulang Bawang Barat"); got != "Kab. Tulang Bawang Barat" {
		t.Errorf("cleanRegion: %q", got)
	}
	for in, want := range map[string]string{"Bupati Kab.Tulang Bawang Barat-Kepala Dinas": "Bupati Tulang Bawang Barat-Kepala Dinas", "Bupati Mesuji": "Bupati Mesuji"} {
		if got, _ := cleanAuthority(in); got != want {
			t.Errorf("cleanAuthority(%q) = %q", in, got)
		}
	}
	if cleanBlank("-") != "" || cleanBlank("NULL") != "" || cleanBlank("0") != "0" {
		t.Error("cleanBlank")
	}
	for in, want := range map[string]string{"Day of tgl_izin": "tgl_izin", "Status PM": "status_pm", "No.": "no", "uraian_status_respon": "status_perizinan", " Kab Kota Usaha": "kab_kota_usaha"} {
		if got := ossHeader(in); got != want {
			t.Errorf("ossHeader(%q) = %q", in, got)
		}
	}
}

func TestReadOSS(t *testing.T) {
	file, err := readOSS(ossTestFile(t, "PBBR.xlsx", pbbrHeader,
		[]string{"1", "I-1", "0000000000001", "P-1", "PMDN", "Kota Metro", "49231v2025", "Terbit Otomatis", "Gubernur Lampung", "2 July 2026"},
		[]string{"2", "", "0000000000002", "P-2", "PMDN", "Kota Metro", "1111", "Izin terbit/SS terverifikasi", "Bupati", "3 July 2026"}))
	if err != nil {
		t.Fatal(err)
	}
	if file.Table.Name != "pbbr" || len(file.Rows) != 1 || file.Skipped != 1 || file.First != "2026-07-02" {
		t.Errorf("berkas: %s %d baris, %d tanpa kunci, mulai %s", file.Table.Name, len(file.Rows), file.Skipped, file.First)
	}
	_, err = readOSS(ossTestFile(t, "salah.xlsx", nibHeader, []string{"1", "123", "7/1/2026", "PT A"}))
	if err == nil || !strings.Contains(err.Error(), "baris 2, kolom nib") {
		t.Errorf("NIB salah harus menyebut letaknya: %v", err)
	}
	if _, err = readOSS(ossTestFile(t, "lain.xlsx", []string{"a", "b"}, []string{"1", "2"})); err == nil {
		t.Error("berkas lain harus ditolak")
	}
}

func TestOSSGapWarning(t *testing.T) {
	// Satu hari pendaftaran massal tidak membuat hari lain tampak kosong.
	spike := &ossFile{Table: ossTables[2], Columns: []string{"tanggal_terbit_oss"}, First: "2024-02-01", Last: "2024-02-29"}
	for day := 1; day <= 29; day++ {
		for range map[bool]int{true: 5000, false: 20}[day == 20] {
			spike.Rows = append(spike.Rows, []string{time.Date(2024, 2, day, 0, 0, 0, 0, time.UTC).Format(time.DateOnly)})
		}
	}
	if spike.checkGaps(); len(spike.Warnings) != 0 {
		t.Errorf("peringatan palsu: %v", spike.Warnings)
	}

	rows := [][]string{nibHeader}
	for day := 1; day <= 30; day++ {
		if day > 9 && day < 30 {
			continue
		}
		for range 3 {
			rows = append(rows, []string{"", "0000000000001", time.Date(2025, 11, day, 0, 0, 0, 0, time.UTC).Format("1/2/2006"), "PT A"})
		}
	}
	file, err := readOSS(ossTestFile(t, "NIB.xlsx", rows...))
	if err != nil {
		t.Fatal(err)
	}
	if len(file.Warnings) != 1 || !strings.Contains(file.Warnings[0], "20 hari sejak 2025-11-10") {
		t.Errorf("peringatan: %v", file.Warnings)
	}
}

// Tarikan ulang memperbarui baris lama, menandai yang hilang, dan tidak pernah mundur
// ke tarikan yang lebih tua.
func TestLoadOSS(t *testing.T) {
	x := newTester(t, "admin")
	ctx := context.Background()
	name := "uji_oss_" + x.stamp
	if _, err := x.st.pool.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		t.Skipf("tidak bisa membuat database sementara: %v", err)
	}
	defer x.st.pool.Exec(ctx, "DROP DATABASE IF EXISTS "+name+" WITH (FORCE)")
	u, _ := url.Parse(os.Getenv("TEST_DATABASE_URL"))
	u.Path = "/" + name
	st, err := openStore(ctx, u.String())
	if err != nil {
		t.Fatal(err)
	}
	defer st.pool.Close()
	for range 2 {
		if err := st.ensureCombinedSchema(ctx); err != nil {
			t.Fatal(err)
		}
	}
	var types int
	if err := st.pool.QueryRow(ctx, `SELECT count(*) FROM jenis_perizinan`).Scan(&types); err != nil || types != 146 {
		t.Errorf("%d jenis perizinan, %v", types, err)
	}

	load := func(pulled string, force bool, path string) (string, error) {
		var out bytes.Buffer
		err := loadFiles(ctx, st.pool, []string{path}, pulled, force, &out)
		return out.String(), err
	}
	row := func(nib, day, company, email string) []string {
		return []string{"", nib, day, company, "PMDN", "Usaha Mikro", "Perorangan", "Jalan", "Kab.Mesuji", email, ""}
	}
	see := func(nib string) (company, email string, missing bool) {
		t.Helper()
		if err := st.pool.QueryRow(ctx, `SELECT nama_perusahaan, coalesce(email, ''), hilang_di_berkas_id IS NOT NULL FROM oss.nib WHERE nib = $1`, nib).Scan(&company, &email, &missing); err != nil {
			t.Fatal(err)
		}
		return
	}
	const a, b, c, d = "0000000000001", "0000000000002", "0000000000003", "0000000000004"

	first := ossTestFile(t, "bulanan.xlsx", nibHeader, row(a, "7/1/2026", "Lama", "a@contoh.id"), row(b, "7/2/2026", "Hilang", ""), row(d, "7/9/2026", "Akhir", ""))
	if out, err := load("2026-08-01", false, first); err != nil || !strings.Contains(out, "3 baris, 3 baru") {
		t.Fatalf("muat pertama: %s %v", out, err)
	}
	if out, err := load("2026-08-01", false, first); err != nil || !strings.Contains(out, "dilewati") {
		t.Errorf("berkas yang sama: %s %v", out, err)
	}
	// Berkas baru tidak punya kolom email: isi lama tetap ada.
	second := ossTestFile(t, "triwulan.xlsx", nibHeader[:9], row(a, "7/1/2026", "Baru", "")[:9], row(c, "7/3/2026", "Tambahan", "")[:9], row(d, "7/9/2026", "Akhir", "")[:9])
	if out, err := load("2026-10-05", false, second); err != nil || !strings.Contains(out, "1 baru, 1 berubah, 1 tidak muncul lagi") {
		t.Errorf("tarikan ulang: %s %v", out, err)
	}
	if company, email, missing := see(a); company != "Baru" || email != "a@contoh.id" || missing {
		t.Errorf("baris a: %q %q %v", company, email, missing)
	}
	if _, _, missing := see(b); !missing {
		t.Error("baris b harus ditandai hilang")
	}
	// Tarikan yang lebih tua dimuat belakangan.
	older := ossTestFile(t, "susulan.xlsx", nibHeader, row(a, "7/1/2026", "Paling lama", ""), row("0000000000005", "7/4/2026", "Usang", ""))
	if _, err := load("2026-07-20", false, older); err != nil {
		t.Fatal(err)
	}
	if company, _, missing := see(a); company != "Baru" || missing {
		t.Errorf("tarikan tua menimpa yang baru: %q %v", company, missing)
	}
	if _, _, missing := see("0000000000005"); !missing {
		t.Error("baris yang tidak ada di tarikan terbaru harus ditandai hilang")
	}

	// Ditarik di hari yang sama: berkas triwulan menang atas berkas bulanan.
	monthly := ossTestFile(t, "bulanan2.xlsx", nibHeader, row(a, "7/1/2026", "Bulanan", ""), row("0000000000006", "7/2/2026", "Hanya bulanan", ""))
	if _, err := load("2026-10-05", false, monthly); err != nil {
		t.Fatal(err)
	}
	if company, _, missing := see(a); company != "Baru" || missing {
		t.Errorf("bulanan menimpa triwulan: %q %v", company, missing)
	}
	if _, _, missing := see(c); missing {
		t.Error("baris triwulan ditandai hilang oleh berkas bulanan")
	}
	if _, _, missing := see("0000000000006"); !missing {
		t.Error("baris yang hanya ada di berkas bulanan harus ditandai hilang")
	}

	// Tarikan yang tiba-tiba menyusut ditolak dan tidak mengubah apa pun.
	many := [][]string{nibHeader}
	for i := range 300 {
		many = append(many, row("1"+strings.Repeat("0", 9)+string([]byte{byte('0' + i/100), byte('0' + i/10%10), byte('0' + i%10)}), "9/1/2026", "PT", ""))
	}
	if _, err := load("2026-10-01", false, ossTestFile(t, "penuh.xlsx", many...)); err != nil {
		t.Fatal(err)
	}
	short := ossTestFile(t, "kurang.xlsx", many[:101]...)
	if _, err := load("2026-10-02", false, short); err == nil || !strings.Contains(err.Error(), "200 dari 300") {
		t.Errorf("tarikan menyusut: %v", err)
	}
	var files, missing int
	st.pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM oss.berkas_masuk), (SELECT count(*) FROM oss.nib WHERE hilang_di_berkas_id IS NOT NULL)`).Scan(&files, &missing)
	if files != 5 || missing != 3 {
		t.Errorf("setelah ditolak: %d berkas, %d hilang", files, missing)
	}
	if out, err := load("2026-10-02", true, short); err != nil || !strings.Contains(out, "200 tidak muncul lagi") {
		t.Errorf("dipaksa: %s %v", out, err)
	}
}

func TestOSSAnomalies(t *testing.T) {
	x := newTester(t, "admin")
	ctx := context.Background()
	name := "uji_anomali_" + x.stamp
	if _, err := x.st.pool.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		t.Skipf("tidak bisa membuat database sementara: %v", err)
	}
	defer x.st.pool.Exec(ctx, "DROP DATABASE IF EXISTS "+name+" WITH (FORCE)")
	u, _ := url.Parse(os.Getenv("TEST_DATABASE_URL"))
	u.Path = "/" + name
	st, err := openStore(ctx, u.String())
	if err != nil {
		t.Fatal(err)
	}
	defer st.pool.Close()
	if err := st.ensureCombinedSchema(ctx); err != nil {
		t.Fatal(err)
	}
	header := []string{"Id Proyek", "nib", "Nama Perusahaan", "uraian_skala_usaha", "Kab Kota Usaha", "alamat_usaha", "Kbli", "tanggal_pengajuan_proyek", "Jumlah Investasi", "TKI", "TKA"}
	project := func(id, scale, region, address, investment, workers string) []string {
		return []string{id, "0000000000001", "PT A", scale, region, address, "10799", "6/3/2026", investment, workers, "0"}
	}
	path := ossTestFile(t, "PROYEK.xlsx", header,
		project("wajar", "Usaha Mikro", "Kota Metro", "Jalan 1", "5000000", "50"),
		project("ekstrem", "Usaha Mikro", "Kota Metro", "Jalan 2", "5000000", "1828282"),
		project("ramai", "Usaha Mikro", "Kota Metro", "Jalan 3", "5000000", "51"),
		project("kosong", "Usaha Kecil", "", "Jalan 4", "5000000", "1"),
		project("besar", "Usaha Besar", "Kota Metro", "Jalan 5", "10000000000001", "1"),
		project("mikro-kaya", "Usaha Mikro", "Kota Metro", "Jalan 6", "1000000001", "1"),
		project("kembar-1", "Usaha Kecil", "Kota Metro", "Jalan 7", "7000000", "2"),
		project("kembar-2", "Usaha Kecil", "Kota Metro", "Jalan 7", "7000000", "2"))
	permits := ossTestFile(t, "PBBR.xlsx", pbbrHeader,
		[]string{"1", "I-1", "0000000000001", "P-1", "PMDN", "Kota Metro", "10799", "Terbit otomatis", "Bupati Kab.Tulang Bawang Barat-Kepala DPMPTSP", "2 July 2026"},
		[]string{"2", "I-2", "0000000000001", "P-2", "PMDN", "Kota Metro", "10799", "Terbit otomatis", "Gubernur DKI Jakarta-Kepala DPMPTSP", "2 July 2026"},
		[]string{"3", "I-3", "0000000000001", "P-3", "PMDN", "Kota Metro", "10799", "Terbit otomatis", "NULL", "2 July 2026"})
	if err := loadFiles(ctx, st.pool, []string{path, permits}, "2026-10-05", false, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	var got string
	if err := st.pool.QueryRow(ctx, `SELECT string_agg(id || ':' || tingkat || ':' || temuan, '|' ORDER BY id COLLATE "C") FROM oss.anomali`).Scan(&got); err != nil {
		t.Fatal(err)
	}
	want := strings.Join([]string{
		"I-2:Tinjau:Kewenangan di luar Lampung", "besar:Tinjau:Investasi di atas Rp10 triliun", "ekstrem:Kritis:Tenaga kerja di atas 50.000",
		"kembar-1:Tinjau:Proyek kembar dengan ID berbeda", "kembar-2:Tinjau:Proyek kembar dengan ID berbeda",
		"kosong:Tinjau:Lokasi usaha kosong", "mikro-kaya:Tinjau:Investasi di atas Rp1 miliar untuk usaha mikro",
		"ramai:Tinjau:TKI di atas 50 untuk usaha mikro"}, "|")
	if got != want {
		t.Errorf("anomali:\n%s\nseharusnya:\n%s", got, want)
	}
}

func TestDatabaseCommandRefusesRemote(t *testing.T) {
	t.Setenv("BASISDATA_URL", "postgres://siapa@192.0.2.1:5432/apa")
	if err := databaseCommand(context.Background(), []string{"siapkan"}, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "bukan database di komputer ini") {
		t.Errorf("database luar harus ditolak: %v", err)
	}
	t.Setenv("BASISDATA_URL", "")
	if err := databaseCommand(context.Background(), []string{"siapkan"}, &bytes.Buffer{}); err == nil {
		t.Error("tanpa BASISDATA_URL harus ditolak")
	}
}
