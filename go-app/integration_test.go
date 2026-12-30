package main

import (
	"bytes"
	"context"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"
)

// Uji seluruh alur HTTP terhadap Postgres sungguhan. Jalankan hanya pada
// database uji (lihat testdata/seed.sql), tidak pernah pada data asli:
//
//	TEST_DATABASE_URL=postgres://postgres@127.0.0.1:55432/uji?sslmode=disable go test ./...
func TestEndToEnd(t *testing.T) {
	dbURL := os.Getenv("TEST_DATABASE_URL")
	if dbURL == "" {
		t.Skip("TEST_DATABASE_URL belum diisi")
	}
	if u, err := url.Parse(dbURL); err != nil || u.Hostname() != "127.0.0.1" && u.Hostname() != "localhost" {
		t.Fatal("TEST_DATABASE_URL harus menunjuk ke database lokal")
	}
	ctx := context.Background()
	st, err := openStore(ctx, dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer st.pool.Close()

	if err := st.ensureSchema(ctx); err != nil {
		t.Fatal(err)
	}

	stamp := strconv.FormatInt(time.Now().UnixNano(), 36)
	company := "PT Uji Otomatis " + stamp
	admin, password := "uji_"+stamp, "kata-"+stamp
	hash, _ := bcrypt.GenerateFromPassword([]byte(password), bcrypt.MinCost)
	if err := st.createUser(ctx, admin, string(hash), "Admin Uji", "admin"); err != nil {
		t.Fatal(err)
	}
	defer st.pool.Exec(ctx, `DELETE FROM users WHERE username LIKE '%' || $1`, stamp)
	defer st.pool.Exec(ctx, `DELETE FROM perizinan WHERE nama_pengguna_layanan LIKE '%' || $1`, stamp)

	app := newServer(st, []byte("kunci-uji-kunci-uji-kunci-uji-kunci"))
	ts := httptest.NewServer(app.routes())
	defer ts.Close()

	newClient := func() *http.Client {
		jar, _ := cookiejar.New(nil)
		return &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	}
	client := newClient()
	do := func(c *http.Client, method, path, contentType string, body []byte, wantStatus int) (string, http.Header) {
		t.Helper()
		req, _ := http.NewRequest(method, ts.URL+path, bytes.NewReader(body))
		if contentType != "" {
			req.Header.Set("Content-Type", contentType)
		}
		res, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		out, _ := io.ReadAll(res.Body)
		if res.StatusCode != wantStatus {
			t.Fatalf("%s %s = %d, seharusnya %d: %.300s", method, path, res.StatusCode, wantStatus, out)
		}
		return string(out), res.Header
	}
	form := func(c *http.Client, path string, values url.Values, status int) http.Header {
		t.Helper()
		_, h := do(c, "POST", path, "application/x-www-form-urlencoded", []byte(values.Encode()), status)
		return h
	}
	page := func(path string, contains ...string) string {
		t.Helper()
		body, _ := do(client, "GET", path, "", nil, 200)
		if !strings.Contains(body, "</html>") {
			t.Fatalf("%s: halaman terpotong", path)
		}
		for _, want := range contains {
			if !strings.Contains(body, want) {
				t.Errorf("%s: tidak memuat %q", path, want)
			}
		}
		return body
	}

	do(client, "GET", "/data", "", nil, 303)
	do(client, "POST", "/api/perizinan", "application/json", []byte("{}"), 401)
	form(client, "/login", url.Values{"username": {admin}, "password": {"salah"}}, 401)
	form(client, "/login", url.Values{"username": {admin}, "password": {password}}, 303)

	// Simpan, lihat, ubah.
	sektor := app.sektor[0]
	created, _ := do(client, "POST", "/api/perizinan", "application/json", []byte(`{"sektor":"`+sektor+
		`","kategori_perizinan":"Perizinan","nama_pengguna_layanan":"`+company+`","nib":"0012","tanggal_permohonan":"2026-03-01","tanggal_izin":"2026-03-05","masa_berlaku":"2000-01-01","rencana_investasi":"Rp 5.000"}`), 201)
	id := strings.Trim(created, "{}\"id:\n")
	page("/", "Input pendaftaran", `name="sektor"`)
	page("/data?nama="+url.QueryEscape(company), company, "1–1 dari 1 data", "05/03/2026")
	page("/data?nama=%25"+stamp+"%25", "Tidak ada data yang cocok")
	page("/data/"+id, "Simpan perubahan", company, "Dibuat oleh "+admin)
	do(client, "PUT", "/api/perizinan/"+id, "application/json", []byte(`{"sektor":"`+sektor+
		`","kategori_perizinan":"Perizinan","nama_pengguna_layanan":"`+company+`","nib":"0012","alamat":"Jalan Uji 1","tanggal_permohonan":"2026-03-01","tanggal_izin":"2026-03-05","masa_berlaku":"2000-01-01"}`), 200)
	page("/data/"+id, "Jalan Uji 1", "Diubah oleh "+admin)
	do(client, "PUT", "/api/perizinan/2000000000", "application/json", []byte(`{}`), 404)

	// Edit cepat di tabel semua kolom, dan filter NIB terpisah.
	page("/data?nib=0012&nama="+url.QueryEscape(company)+"&kolom=lengkap", "Klik dua kali", `data-col="updated_by"`, `data-value="0012"`)
	page("/data?nib=99999999&nama="+url.QueryEscape(company), "Tidak ada data yang cocok")
	patch := func(field, value string, status int) string {
		body, _ := do(client, "PATCH", "/api/perizinan/"+id, "application/json",
			[]byte(`{"field":"`+field+`","value":"`+value+`"}`), status)
		return body
	}
	if body := patch("tanggal_izin", "17/08/2026", 200); !strings.Contains(body, `"value":"2026-08-17"`) || !strings.Contains(body, `"display":"17/08/2026"`) {
		t.Errorf("patch tanggal: %s", body)
	}
	if body := patch("rencana_investasi", "Rp 1.500.000", 200); !strings.Contains(body, `"value":"1500000"`) {
		t.Errorf("patch investasi: %s", body)
	}
	patch("nama_pengguna_layanan", "  ", 422)
	patch("tanggal_izin", "kemarin", 422)
	patch("resiko", "SANGAT TINGGI", 422)
	patch("created_by", "orang lain", 400)
	patch("id", "1", 400)
	page("/data/"+id, "2026-08-17")
	page("/", "Input pendaftaran")
	page("/beranda", "Selamat datang", "Input hari ini")

	page("/masa-berlaku?status=habis", "Lewat")
	page("/sla?urut=terlama", "Rata-rata")
	page("/dashboard", "Permohonan per bulan")
	page("/dashboard?tipe=semua", "Kategori perizinan")
	page("/dashboard?tipe=bulanan&tahun=2026&bulan=3", "10 lokasi usaha teratas")
	page("/import", "Berkas Excel")

	export, headers := do(client, "GET", "/data/export.xlsx?nama="+url.QueryEscape(company), "", nil, 200)
	if !strings.Contains(headers.Get("Content-Disposition"), ".xlsx") {
		t.Error("export harus berupa unduhan .xlsx")
	}
	book, err := openWorkbook([]byte(export))
	if err != nil {
		t.Fatal(err)
	}
	rows, _ := book.rows("Data Perizinan")
	if len(rows) != 6 || rows[5][4] != company {
		t.Fatalf("export: %q", rows)
	}

	// Import dua baris lewat pratinjau lalu simpan.
	sheet, _ := writeXLSX("PKL 2026", [][]string{{"DATA"}, {}, {}, {},
		{"NO", "NAMA PENGGUNA LAYANAN", "NIB", "NOMOR DAN TANGGAL PERMOHONAN", "TANGGAL IZIN"},
		{"1", "CV Satu " + stamp, "NIB. 12345", "Nomor Permohonan : I-9 (5 Maret 2026)", "9 Maret 2026"},
		{"2", "CV Dua " + stamp, "-", "", ""},
		{"", "baris tanpa nomor diabaikan"}}, 5)
	upload := func(path string, status int) string {
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		mw.WriteField("sektor", sektor)
		mw.WriteField("kategori", "Perizinan")
		file, _ := mw.CreateFormFile("file", "uji.xlsx")
		file.Write(sheet)
		mw.Close()
		body, _ := do(client, "POST", path, mw.FormDataContentType(), buf.Bytes(), status)
		return body
	}
	if body := upload("/api/import/pratinjau", 200); !strings.Contains(body, `"total":2`) || !strings.Contains(body, `"nib":"12345"`) {
		t.Fatalf("pratinjau: %s", body)
	}
	upload("/api/import", 201)
	page("/data?nama="+stamp, "1–3 dari 3 data", "CV Satu", "09/03/2026")

	// Hapus.
	h := form(client, "/data/hapus", url.Values{"id": {id}, "kembali": {"/data?nama=" + stamp}}, 303)
	if loc := h.Get("Location"); loc != "/data?nama="+stamp+"&pesan=dihapus" {
		t.Errorf("kembali ke %q", loc)
	}
	page("/data?nama="+stamp, "1–2 dari 2 data")

	// Pengguna: buat, ganti password, hapus; petugas tidak boleh masuk halaman admin.
	officer := "petugas." + stamp
	page("/pengguna", "Tambah akun", admin)
	form(client, "/pengguna", url.Values{"username": {officer}, "nama": {"Petugas"}, "password": {"rahasia1"}, "role": {"petugas"}}, 303)
	if h := form(client, "/pengguna", url.Values{"username": {officer}, "nama": {"Petugas"}, "password": {"rahasia1"}}, 303); h.Get("Location") != "/pengguna?galat=duplikat" {
		t.Errorf("duplikat: %q", h.Get("Location"))
	}
	other := newClient()
	form(other, "/login", url.Values{"username": {officer}, "password": {"rahasia1"}}, 303)
	do(other, "GET", "/pengguna", "", nil, 403)
	do(other, "GET", "/data", "", nil, 200)

	u, _, err := st.userByUsername(ctx, officer)
	if err != nil {
		t.Fatal(err)
	}
	uid := strconv.Itoa(u.ID)
	form(client, "/pengguna/"+uid+"/password", url.Values{"password": {"rahasia2"}, "konfirmasi": {"rahasia2"}}, 303)
	form(newClient(), "/login", url.Values{"username": {officer}, "password": {"rahasia2"}}, 303)
	form(client, "/pengguna/"+uid+"/hapus", nil, 303)
	do(other, "GET", "/data", "", nil, 303) // sesi akun yang dihapus langsung mati

	// Pemantau luar, halaman perawatan, dan pembersihan tulisan masa berlaku lama.
	if body, _ := do(newClient(), "GET", "/healthz", "", nil, 200); strings.TrimSpace(body) != "ok" {
		t.Errorf("healthz: %q", body)
	}
	do(newClient(), "GET", "/perawatan", "", nil, 303)
	do(other, "GET", "/perawatan", "", nil, 303) // petugas yang sudah dihapus
	legacy, _ := do(client, "POST", "/api/perizinan", "application/json", []byte(`{"sektor":"`+sektor+
		`","kategori_perizinan":"Perizinan","nama_pengguna_layanan":"Lama `+stamp+`","masa_berlaku":"Seumur Hidup"}`), 201)
	legacyID := strings.Trim(legacy, "{}\"id:\n")
	page("/perawatan", "Status database", "Rapikan", "Seumur Hidup")
	form(client, "/perawatan/masa-berlaku", nil, 303)
	page("/perawatan?rapi=1", "data sudah dirapikan", "Tidak ada data yang memakai tulisan lama")
	if rec, err := st.permitByID(ctx, mustAtoi(t, legacyID)); err != nil || rec.MasaBerlaku != lifetimeLabel {
		t.Errorf("masa berlaku setelah dirapikan: %q %v", rec.MasaBerlaku, err)
	}

	// Import sebagian: baris yang ditolak database dilaporkan, sisanya tetap tersimpan.
	poisoned := &importResult{Total: 3, rows: []int{6, 7, 8}, permits: []permit{
		{Sektor: sektor, Kategori: "Perizinan", Nama: "Baik Satu " + stamp},
		{Sektor: sektor, Kategori: "Perizinan", Nama: "Rusak \x00 " + stamp},
		{Sektor: sektor, Kategori: "Perizinan", Nama: "Baik Dua " + stamp},
	}}
	imported, failures := app.saveImport(ctx, poisoned, admin)
	if imported != 2 || len(failures) != 1 || !strings.HasPrefix(failures[0], "Baris 7: ") {
		t.Errorf("import sebagian: %d %q", imported, failures)
	}

	self, _, _ := st.userByUsername(ctx, admin)
	if h := form(client, "/pengguna/"+strconv.Itoa(self.ID)+"/hapus", nil, 303); h.Get("Location") != "/pengguna?galat=diri-sendiri" {
		t.Errorf("hapus diri sendiri: %q", h.Get("Location"))
	}
}

func mustAtoi(t *testing.T, text string) int {
	t.Helper()
	n, err := strconv.Atoi(text)
	if err != nil {
		t.Fatalf("%q bukan angka", text)
	}
	return n
}

// Database kosong: tabel dibuat otomatis, admin pertama dibuat lewat /setup dengan
// kode dari log, dan setelah itu /setup tertutup.
func TestSetupFlow(t *testing.T) {
	base := os.Getenv("TEST_DATABASE_URL")
	if base == "" {
		t.Skip("TEST_DATABASE_URL belum diisi")
	}
	u, err := url.Parse(base)
	if err != nil || u.Hostname() != "127.0.0.1" && u.Hostname() != "localhost" {
		t.Fatal("TEST_DATABASE_URL harus menunjuk ke database lokal")
	}
	ctx := context.Background()
	admin, err := openStore(ctx, base)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.pool.Close()

	name := "uji_setup_" + strconv.FormatInt(time.Now().UnixNano(), 36)
	if _, err := admin.pool.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		t.Skipf("tidak bisa membuat database sementara: %v", err)
	}
	defer admin.pool.Exec(ctx, "DROP DATABASE IF EXISTS "+name+" WITH (FORCE)")

	u.Path = "/" + name
	st, err := openStore(ctx, u.String())
	if err != nil {
		t.Fatal(err)
	}
	defer st.pool.Close()
	if err := st.ensureSchema(ctx); err != nil {
		t.Fatal(err)
	}
	if err := st.ensureSchema(ctx); err != nil { // aman dijalankan berulang
		t.Fatal(err)
	}

	app := newServer(st, []byte("kunci-uji-kunci-uji-kunci-uji-kunci"))
	app.setupCode = "ABCDE12345"
	ts := httptest.NewServer(app.routes())
	defer ts.Close()
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

	send := func(method, path string, values url.Values) (*http.Response, string) {
		t.Helper()
		var body io.Reader
		if values != nil {
			body = strings.NewReader(values.Encode())
		}
		req, _ := http.NewRequest(method, ts.URL+path, body)
		if values != nil {
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		out, _ := io.ReadAll(res.Body)
		return res, string(out)
	}

	if res, _ := send("GET", "/login", nil); res.StatusCode != 303 || res.Header.Get("Location") != "/setup" {
		t.Errorf("login sebelum setup: %d %q", res.StatusCode, res.Header.Get("Location"))
	}
	if res, body := send("GET", "/setup", nil); res.StatusCode != 200 || !strings.Contains(body, "Kode setup") {
		t.Errorf("halaman setup: %d", res.StatusCode)
	}
	good := url.Values{"kode": {"abcde12345"}, "nama": {"Admin Satu"}, "username": {"Admin.Satu"}, "password": {"rahasia1"}, "konfirmasi": {"rahasia1"}}
	for label, change := range map[string]func(url.Values){
		"kode salah":      func(v url.Values) { v.Set("kode", "SALAH") },
		"password pendek": func(v url.Values) { v.Set("password", "abc"); v.Set("konfirmasi", "abc") },
		"konfirmasi beda": func(v url.Values) { v.Set("konfirmasi", "lain-lain") },
		"username buruk":  func(v url.Values) { v.Set("username", "ada spasi") },
	} {
		bad := url.Values{}
		for k, v := range good {
			bad[k] = v
		}
		change(bad)
		if res, _ := send("POST", "/setup", bad); res.StatusCode != 422 {
			t.Errorf("%s: status %d", label, res.StatusCode)
		}
	}
	if n, _ := st.userCount(ctx); n != 0 {
		t.Fatalf("akun terbuat dari isian yang salah: %d", n)
	}
	if res, _ := send("POST", "/setup", good); res.StatusCode != 303 || res.Header.Get("Location") != "/login?pesan=setup" {
		t.Fatalf("setup: %d %q", res.StatusCode, res.Header.Get("Location"))
	}
	// Sesudahnya setup tertutup, dan admin bisa masuk ke Beranda.
	if res, _ := send("GET", "/setup", nil); res.Header.Get("Location") != "/login" {
		t.Errorf("setup masih terbuka: %q", res.Header.Get("Location"))
	}
	if res, _ := send("POST", "/setup", good); res.Header.Get("Location") != "/login" {
		t.Errorf("setup kedua diterima: %d", res.StatusCode)
	}
	if n, _ := st.userCount(ctx); n != 1 {
		t.Errorf("jumlah akun %d", n)
	}
	if _, body := send("GET", "/login?pesan=setup", nil); !strings.Contains(body, "Admin pertama sudah dibuat") {
		t.Error("pesan setup tidak tampil")
	}
	if res, _ := send("POST", "/login", url.Values{"username": {"admin.satu"}, "password": {"rahasia1"}}); res.Header.Get("Location") != "/beranda" {
		t.Errorf("masuk: %d %q", res.StatusCode, res.Header.Get("Location"))
	}
	if _, body := send("GET", "/beranda", nil); !strings.Contains(body, "Selamat datang, Admin Satu") {
		t.Error("beranda")
	}
}
