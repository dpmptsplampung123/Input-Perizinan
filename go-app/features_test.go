package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"
)

type tester struct {
	*testing.T
	st     *store
	app    *server
	url    string
	stamp  string
	client *http.Client
}

// newTester membuat server uji pada database lokal dan masuk sebagai role yang diminta.
func newTester(t *testing.T, role string) *tester {
	t.Helper()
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
	if err := st.ensureSchema(ctx); err != nil {
		t.Fatal(err)
	}
	// Diawali angka: basis 36 kadang huruf semua, dan teks tanpa angka bukan nomor izin.
	stamp := "1" + strconv.FormatInt(time.Now().UnixNano(), 36)
	x := &tester{T: t, st: st, stamp: stamp, app: newServer(st, []byte("rahasia-uji-"+stamp+"-rahasia-uji-rahasia"))}
	ts := httptest.NewServer(x.app.routes())
	x.url = ts.URL
	t.Cleanup(func() {
		ts.Close()
		for _, q := range []string{
			`DELETE FROM perizinan_riwayat WHERE oleh LIKE '%' || $1`,
			`DELETE FROM perizinan_terhapus WHERE dihapus_oleh LIKE '%' || $1`,
			`DELETE FROM perizinan WHERE created_by LIKE '%' || $1`,
			`DELETE FROM users WHERE username LIKE '%' || $1`,
		} {
			if _, err := st.pool.Exec(ctx, q, stamp); err != nil {
				t.Error(err)
			}
		}
		st.pool.Close()
	})
	x.client = x.newClient()
	x.addUser(role, role)
	x.login(x.client, role, 303)
	return x
}

func (x *tester) newClient() *http.Client {
	jar, _ := cookiejar.New(nil)
	return &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func (x *tester) addUser(name, role string) {
	x.Helper()
	hash, _ := bcrypt.GenerateFromPassword([]byte("kata-"+name), bcrypt.MinCost)
	if err := x.st.createUser(context.Background(), name+"_"+x.stamp, string(hash), name, role); err != nil {
		x.Fatal(err)
	}
}

func (x *tester) send(c *http.Client, method, path, body string, status int) (string, http.Header) {
	x.Helper()
	req, _ := http.NewRequest(method, x.url+path, strings.NewReader(body))
	kind := "application/x-www-form-urlencoded"
	if strings.HasPrefix(body, "{") {
		kind = "application/json"
	}
	req.Header.Set("Content-Type", kind)
	res, err := c.Do(req)
	if err != nil {
		x.Fatal(err)
	}
	defer res.Body.Close()
	out, _ := io.ReadAll(res.Body)
	if res.StatusCode != status {
		x.Fatalf("%s %s = %d, seharusnya %d: %.300s", method, path, res.StatusCode, status, out)
	}
	return string(out), res.Header
}

func (x *tester) login(c *http.Client, name string, status int) {
	x.Helper()
	x.send(c, "POST", "/login", url.Values{"username": {name + "_" + x.stamp}, "password": {"kata-" + name}}.Encode(), status)
}

func (x *tester) create(p permit) int {
	x.Helper()
	p.Sektor, p.Kategori = x.app.sektor[0], "Perizinan"
	body, _ := json.Marshal(p)
	out, _ := x.send(x.client, "POST", "/api/perizinan", string(body), 201)
	var made struct{ ID int }
	json.Unmarshal([]byte(out), &made)
	return made.ID
}

func (x *tester) contains(path string, want ...string) string {
	x.Helper()
	body, _ := x.send(x.client, "GET", path, "", 200)
	for _, w := range want {
		if !strings.Contains(body, w) {
			x.Errorf("%s: tidak memuat %q", path, w)
		}
	}
	return body
}

func TestHistoryAndTrash(t *testing.T) {
	x := newTester(t, "admin")
	ctx := context.Background()
	id := x.create(permit{Nama: "PT Riwayat " + x.stamp, NIB: "111", TanggalIzin: "2026-01-05"})
	path := "/api/perizinan/" + strconv.Itoa(id)
	page := "/data/" + strconv.Itoa(id)

	x.send(x.client, "PATCH", path, `{"field":"nib","value":"222"}`, 200)
	x.send(x.client, "PATCH", path, `{"field":"nib","value":"222"}`, 200) // tanpa perubahan, tidak dicatat
	x.send(x.client, "PATCH", path, `{"field":"tanggal_izin","value":"17082026"}`, 200)
	x.contains(page, "Riwayat perubahan (2)", "<del>111</del>", "<ins>222</ins>", "<del>05/01/2026</del>", "<ins>17/08/2026</ins>")
	x.contains("/riwayat", "PT Riwayat "+x.stamp)

	before, err := x.st.permitByID(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	ids := url.Values{"id": {strconv.Itoa(id)}}.Encode()
	x.send(x.client, "POST", "/data/hapus", ids, 303)
	x.send(x.client, "GET", page, "", 404)
	x.contains("/sampah", "PT Riwayat "+x.stamp, "NIB 222")

	x.send(x.client, "POST", "/sampah/pulihkan", ids, 303)
	after, err := x.st.permitByID(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if after.permit != before.permit || after.CreatedBy != before.CreatedBy || !after.CreatedAt.Equal(*before.CreatedAt) || !after.UpdatedAt.Equal(*before.UpdatedAt) {
		t.Errorf("setelah dikembalikan berbeda:\n%+v\n%+v", before, after)
	}
	x.contains(page, "Dihapus", "Dikembalikan")

	// Hapus permanen hanya untuk administrator.
	x.send(x.client, "POST", "/data/hapus", ids, 303)
	x.addUser("petugas", "petugas")
	officer := x.newClient()
	x.login(officer, "petugas", 303)
	x.send(officer, "GET", "/sampah", "", 200)
	x.send(officer, "POST", "/sampah/hapus", ids, 403)
	x.send(officer, "GET", "/riwayat", "", 403)
	x.send(x.client, "POST", "/sampah/hapus", ids, 303)
	if body := x.contains("/sampah"); strings.Contains(body, "PT Riwayat "+x.stamp) {
		t.Error("data yang dihapus permanen masih ada di sampah")
	}
	if _, h := x.send(x.client, "POST", "/sampah/pulihkan", "", 303); h.Get("Location") != "/sampah?galat=pilih-data" {
		t.Errorf("tanpa pilihan: %q", h.Get("Location"))
	}
}

// Dua petugas membuka data yang sama; yang menyimpan belakangan tidak boleh menimpa.
func TestEditConflict(t *testing.T) {
	x := newTester(t, "admin")
	id := x.create(permit{Nama: "PT Bentrok " + x.stamp})
	rec, err := x.st.permitByID(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	put := func(version, nib string, status int) string {
		p := rec.permit
		p.NIB = nib
		body, _ := json.Marshal(p)
		out, _ := x.send(x.client, "PUT", "/api/perizinan/"+strconv.Itoa(id)+"?versi="+url.QueryEscape(version), string(body), status)
		return out
	}
	x.contains("/data/"+strconv.Itoa(id), `data-version="`+rec.version()+`"`)
	put(rec.version(), "pertama", 200)
	if out := put(rec.version(), "kedua", 409); !strings.Contains(out, "admin_"+x.stamp) {
		t.Errorf("pesan bentrok: %s", out)
	}
	if now, _ := x.st.permitByID(context.Background(), id); now.NIB != "pertama" {
		t.Errorf("tertimpa: %q", now.NIB)
	}
}

func TestLoginLimit(t *testing.T) {
	x := newTester(t, "admin")
	wrong := func(status int) {
		t.Helper()
		x.send(x.newClient(), "POST", "/login", url.Values{"username": {"admin_" + x.stamp}, "password": {"salah"}}.Encode(), status)
	}
	wrong(401)
	x.login(x.newClient(), "admin", 303) // berhasil masuk menghapus hitungan
	for range maxPerAccount {
		wrong(401)
	}
	wrong(429)
	x.login(x.newClient(), "admin", 429) // password benar pun menunggu
	x.addUser("lain", "petugas")
	x.login(x.newClient(), "lain", 303) // akun lain dari kantor yang sama tetap bisa masuk

	// Login yang berhasil tidak menghabiskan jatah alamat.
	var used int
	key := x.app.session.sign("alamat|127.0.0.1")
	if err := x.st.pool.QueryRow(context.Background(), `SELECT count(*) FROM percobaan_login WHERE kunci = $1`, key).Scan(&used); err != nil || used != maxPerAccount+1 {
		t.Errorf("percobaan per alamat = %d (%v)", used, err)
	}
	if _, err := x.st.pool.Exec(context.Background(), `DELETE FROM percobaan_login WHERE kunci IN ($1, $2)`, key,
		x.app.session.sign("akun|admin_"+x.stamp+"|127.0.0.1")); err != nil {
		t.Error(err)
	}
}

func TestOwnPassword(t *testing.T) {
	x := newTester(t, "petugas")
	change := func(old, fresh, repeat, want string) {
		t.Helper()
		_, h := x.send(x.client, "POST", "/akun/password", url.Values{"lama": {old}, "password": {fresh}, "konfirmasi": {repeat}}.Encode(), 303)
		if h.Get("Location") != "/akun?"+want {
			t.Errorf("%s: %q", want, h.Get("Location"))
		}
	}
	x.contains("/akun", "Password saat ini")
	change("bukan-ini", "kata-baru", "kata-baru", "galat=lama-salah")
	change("kata-petugas", "kata-baru", "beda", "galat=beda")
	change("kata-petugas", "abc", "abc", "galat=pendek")
	change("kata-petugas", "kata-baru", "kata-baru", "pesan=password-diganti")
	x.send(x.newClient(), "POST", "/login", url.Values{"username": {"petugas_" + x.stamp}, "password": {"kata-baru"}}.Encode(), 303)
}

func TestCopySearchAndSimilar(t *testing.T) {
	x := newTester(t, "admin")
	id := x.create(permit{Nama: "PT Salin " + x.stamp, NIB: "987", NomorIzin: "IZN-" + x.stamp, NomorPermohonan: "I-" + x.stamp,
		TanggalIzin: "2026-02-01", MasaBerlaku: "2027-02-01", Alamat: "Jalan Mawar " + x.stamp, JenisPermohonan: "Baru"})
	n := strconv.Itoa(id)

	copied := copiedPermit(permit{Nama: "A", NomorIzin: "9", TanggalIzin: "2026-01-01", MasaBerlaku: "2027-01-01", Keterangan: "lama"}, false)
	if (copied != permit{Nama: "A", Keterangan: "lama"}) {
		t.Errorf("salin: %+v", copied)
	}
	body := x.contains("/?perpanjang="+n, "Perpanjang izin", "Perpanjangan dari izin nomor IZN-"+x.stamp, "&#34;jenis_permohonan&#34;:&#34;Perpanjangan&#34;")
	if strings.Contains(body, "2027-02-01") {
		t.Error("masa berlaku lama ikut tersalin")
	}
	x.contains("/?salin="+n, "Disalin dari PT Salin", "Jalan Mawar")
	x.contains("/?salin=2000000000", "sudah tidak ada")

	for _, q := range []string{"IZN-" + x.stamp, "Mawar " + x.stamp, "i-" + x.stamp} {
		x.contains("/data?cari="+url.QueryEscape(q), "PT Salin "+x.stamp, "dari 1 data")
	}
	for key := range sortOrders {
		x.contains("/data?urut="+key+"&cari="+x.stamp, "PT Salin "+x.stamp)
	}
	x.contains("/data?urut=id;drop&cari="+x.stamp, "PT Salin "+x.stamp) // kunci asing diabaikan

	if out := x.contains("/api/serupa?nomor_izin=" + url.QueryEscape(" izn-"+x.stamp+" ")); !strings.Contains(out, `"alasan":"nomor izin"`) {
		t.Errorf("serupa: %s", out)
	}
	if out := x.contains("/api/serupa?id=" + n + "&nomor_izin=IZN-" + x.stamp); strings.TrimSpace(out) != "[]" {
		t.Errorf("data itu sendiri tidak boleh dianggap kembar: %s", out)
	}
	if out := x.contains("/api/serupa?nomor_izin=-&nomor_permohonan="); strings.TrimSpace(out) != "[]" {
		t.Errorf("tanda strip bukan nomor: %s", out)
	}
}

func TestImportSkipsKnownNumbers(t *testing.T) {
	x := newTester(t, "admin")
	x.create(permit{Nama: "Sudah Ada " + x.stamp, NomorIzin: "NO-" + x.stamp})
	build := func(skip bool) *importResult {
		res := &importResult{Skipping: skip, permits: []permit{
			{Nama: "Kembar", NomorIzin: " no-" + x.stamp}, {Nama: "Baru", NomorIzin: "BARU-1-" + x.stamp}, {Nama: "Tanpa nomor", NomorIzin: "-"},
		}, rows: []int{6, 7, 8}}
		if err := x.app.markDuplicates(context.Background(), res); err != nil {
			t.Fatal(err)
		}
		return res
	}
	if res := build(true); res.Duplicates != 1 || res.Total != 2 || res.permits[0].Nama != "Baru" || res.rows[0] != 7 {
		t.Errorf("dilewati: %+v", res)
	}
	if res := build(false); res.Duplicates != 1 || res.Total != 3 {
		t.Errorf("tidak dilewati: %+v", res)
	}
}

func TestReports(t *testing.T) {
	sektor := []string{"DINAS A", "DINAS B"}
	records := []record{
		{ID: 1, permit: permit{Sektor: "DINAS A", Kategori: "Perizinan", TanggalPermohonan: "2026-01-10", TanggalIzin: "2026-01-12", Resiko: "TINGGI"}},
		{ID: 2, permit: permit{Sektor: "DINAS A", Kategori: "Non-Perizinan", TanggalPermohonan: "2026-02-10"}},
		{ID: 3, permit: permit{Sektor: "DINAS LAMA", Kategori: "Lain", TanggalPermohonan: "2026-03-10"}},
		{ID: 4, permit: permit{Sektor: "DINAS B", Kategori: "Perizinan", TanggalPermohonan: "2026-05-10"}},
	}
	p := period{Type: "triwulan", Year: 2026, Quarter: 1}
	data, err := writeWorkbook(recapSheets(records, sektor, p))
	if err != nil {
		t.Fatal(err)
	}
	book, err := openWorkbook(data)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(book.Sheets, "|"); got != "Rekap Sektor|Rekap Bulan|Rekap Jenis|Rincian Data" {
		t.Fatalf("sheet: %s", got)
	}
	lines := func(sheet string) []string {
		rows, err := book.rows(sheet)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, row := range rows {
			out = append(out, strings.Join(row, "|"))
		}
		return out
	}
	sector := lines("Rekap Sektor")
	want := []string{"1|DINAS A|1|0|1|0|2|1|2", "2|DINAS B|0|0|0|0|0|0|-", "3|DINAS LAMA|0|0|0|1|1|0|-", "|JUMLAH|1|0|1|1|3|1|2"}
	if strings.Join(sector[5:], "\n") != strings.Join(want, "\n") {
		t.Errorf("rekap sektor:\n%s", strings.Join(sector, "\n"))
	}
	if month := lines("Rekap Bulan"); len(month) != 9 || !strings.HasPrefix(month[5], "1|Januari 2026|1|") || !strings.HasPrefix(month[7], "3|Maret 2026|") {
		t.Errorf("rekap bulan: %q", month)
	}
	if detail := lines("Rincian Data"); len(detail) != 8 || detail[2] != "TRIWULAN 1 TAHUN 2026" {
		t.Errorf("rincian: %q", detail)
	}
}

func TestReportDownloads(t *testing.T) {
	x := newTester(t, "admin")
	x.create(permit{Nama: "PT Habis " + x.stamp, MasaBerlaku: "2001-01-01", Telepon: "0812"})
	for path, name := range map[string]string{
		"/dashboard/laporan.xlsx?tipe=triwulan&tahun=2026&triwulan=2": "laporan-perizinan-triwulan-2-tahun-2026.xlsx",
		"/dashboard/laporan.xlsx?tipe=semua":                          "laporan-perizinan-semua-waktu.xlsx",
	} {
		out, h := x.send(x.client, "GET", path, "", 200)
		if !strings.Contains(h.Get("Content-Disposition"), name) {
			t.Errorf("%s: %q", path, h.Get("Content-Disposition"))
		}
		if _, err := openWorkbook([]byte(out)); err != nil {
			t.Errorf("%s: %v", path, err)
		}
	}
	out, _ := x.send(x.client, "GET", "/masa-berlaku/export.xlsx?status=habis&sektor="+url.QueryEscape(x.app.sektor[0]), "", 200)
	book, err := openWorkbook([]byte(out))
	if err != nil {
		t.Fatal(err)
	}
	rows, _ := book.rows("Masa Berlaku")
	found := false
	for _, row := range rows {
		found = found || len(row) > 8 && row[2] == "PT Habis "+x.stamp && row[6] == "01/01/2001" && row[8] == "0812"
	}
	if !found {
		t.Errorf("izin habis tidak ada di unduhan (%d baris)", len(rows))
	}
}

func TestStaticAssets(t *testing.T) {
	get := func(target string, header ...string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("GET", target, nil)
		for i := 0; i < len(header); i += 2 {
			req.Header.Set(header[i], header[i+1])
		}
		rec := httptest.NewRecorder()
		http.StripPrefix("/static/", staticFiles()).ServeHTTP(rec, req)
		return rec
	}
	if r := get(asset("app.css"), "Accept-Encoding", "gzip"); !strings.Contains(r.Header().Get("Cache-Control"), "immutable") ||
		r.Header().Get("Content-Encoding") != "gzip" || r.Header().Get("Content-Type") != "text/css; charset=utf-8" {
		t.Errorf("berversi: %v", r.Header())
	}
	if r := get("/static/app.css?v=lama"); r.Header().Get("Cache-Control") != "no-cache" {
		t.Errorf("versi lama tidak boleh disimpan lama: %v", r.Header())
	}
	if r := get("/static/app.css", "If-None-Match", `"`+staticIndex["app.css"].hash+`"`); r.Code != 304 {
		t.Errorf("ETag: %d", r.Code)
	}
	if r := get("/static/../main.go"); r.Code != 404 {
		t.Errorf("berkas lain: %d", r.Code)
	}
}

// Beberapa instans yang menyala bersamaan di database kosong tidak saling mengganggu.
func TestSchemaConcurrently(t *testing.T) {
	x := newTester(t, "admin")
	ctx := context.Background()
	name := "uji_skema_" + x.stamp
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
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			if err := st.ensureSchema(ctx); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if ready, err := st.schemaReady(ctx); err != nil || !ready {
		t.Errorf("tabel belum siap: %v %v", ready, err)
	}
	var open int
	st.pool.QueryRow(ctx, `SELECT count(*) FROM pg_class WHERE relname IN ('perizinan_riwayat', 'perizinan_terhapus', 'percobaan_login') AND NOT relrowsecurity`).Scan(&open)
	if open != 0 {
		t.Errorf("%d tabel baru tanpa RLS", open)
	}
}
