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
	page("/data?q="+url.QueryEscape(company), company, "1–1 dari 1 data", "05/03/2026")
	page("/data?q=%25"+stamp+"%25", "Tidak ada data yang cocok")
	page("/data/"+id, "Simpan perubahan", company, "Dibuat oleh "+admin)
	do(client, "PUT", "/api/perizinan/"+id, "application/json", []byte(`{"sektor":"`+sektor+
		`","kategori_perizinan":"Perizinan","nama_pengguna_layanan":"`+company+`","alamat":"Jalan Uji 1","tanggal_permohonan":"2026-03-01","tanggal_izin":"2026-03-05","masa_berlaku":"2000-01-01"}`), 200)
	page("/data/"+id, "Jalan Uji 1", "Diubah oleh "+admin)
	do(client, "PUT", "/api/perizinan/2000000000", "application/json", []byte(`{}`), 404)

	page("/masa-berlaku?status=habis", "Lewat")
	page("/sla?urut=terlama", "Rata-rata")
	page("/dashboard", "Permohonan per bulan")
	page("/dashboard?tipe=semua", "Kategori perizinan")
	page("/dashboard?tipe=bulanan&tahun=2026&bulan=3", "10 lokasi usaha teratas")
	page("/import", "Berkas Excel")

	export, headers := do(client, "GET", "/data/export.xlsx?q="+url.QueryEscape(company), "", nil, 200)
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
	page("/data?q="+stamp, "1–3 dari 3 data", "CV Satu", "09/03/2026")

	// Hapus.
	h := form(client, "/data/hapus", url.Values{"id": {id}, "kembali": {"/data?q=" + stamp}}, 303)
	if loc := h.Get("Location"); loc != "/data?pesan=dihapus&q="+stamp {
		t.Errorf("kembali ke %q", loc)
	}
	page("/data?q="+stamp, "1–2 dari 2 data")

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

	self, _, _ := st.userByUsername(ctx, admin)
	if h := form(client, "/pengguna/"+strconv.Itoa(self.ID)+"/hapus", nil, 303); h.Get("Location") != "/pengguna?galat=diri-sendiri" {
		t.Errorf("hapus diri sendiri: %q", h.Get("Location"))
	}
}
