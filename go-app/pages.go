// Halaman daftar: tabel data, masa berlaku, SLA, dashboard, dan pengguna.
package main

import (
	"bytes"
	"cmp"
	"errors"
	"html/template"
	"log"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"
)

const pageSize = 50

// Page adalah data yang dipakai kerangka semua halaman.
type Page struct {
	Title  string
	Active string
	User   user
	Flash  string
	Error  string
}

// Pesan diambil dari daftar tetap, bukan dari isi alamat.
var flashMessages = map[string]string{
	"dihapus":          "Data terpilih dipindahkan ke Sampah. Kamu masih bisa mengembalikannya dari sana.",
	"dipulihkan":       "Data terpilih sudah dikembalikan ke tabel data.",
	"dihapus-permanen": "Data terpilih sudah dihapus permanen.",
	"tersimpan":        "Perubahan sudah disimpan.",
	"pengguna-baru":    "Akun baru sudah dibuat.",
	"pengguna-hapus":   "Akun sudah dihapus.",
	"password-diganti": "Password sudah diperbarui.",
}

var errorMessages = map[string]string{
	"kosong":       "Semua kolom wajib diisi.",
	"username":     "Username hanya boleh huruf kecil, angka, titik, strip, atau garis bawah.",
	"pendek":       "Password minimal 6 karakter.",
	"panjang":      "Password maksimal 72 karakter.",
	"beda":         "Konfirmasi password tidak sama.",
	"duplikat":     "Username itu sudah dipakai.",
	"diri-sendiri": "Akun yang sedang kamu pakai tidak bisa dihapus.",
	"pilih-data":   "Belum ada data yang dicentang.",
	"lama-salah":   "Password saat ini salah.",
}

func newPage(r *http.Request, title, active string) Page {
	q := r.URL.Query()
	return Page{
		Title: title, Active: active, User: currentUser(r),
		Flash: flashMessages[q.Get("pesan")], Error: errorMessages[q.Get("galat")],
	}
}

var templateFuncs = template.FuncMap{
	"tanggal": shortDate,
	"asset":   asset,
	"waktu": func(t time.Time) string {
		return t.In(wib).Format("02/01/2006 15:04")
	},
	"desimal": func(n float64) string {
		return strings.Replace(strconv.FormatFloat(n, 'f', 1, 64), ".", ",", 1)
	},
	"angka": thousands,
	"sum": func(bars []bar) int {
		total := 0
		for _, b := range bars {
			total += b.Count
		}
		return total
	},
	"add": func(a, b int) int { return a + b },
	"abs": func(n int) int {
		return max(n, -n)
	},
	"dict": func(pairs ...any) map[string]any {
		m := map[string]any{}
		for i := 0; i+1 < len(pairs); i += 2 {
			m[pairs[i].(string)] = pairs[i+1]
		}
		return m
	},
}

// thousands menulis 2415 sebagai 2.415.
func thousands(n int) string {
	text := strconv.Itoa(n)
	for i := len(text) - 3; i > 0 && text[i-1] != '-'; i -= 3 {
		text = text[:i] + "." + text[i:]
	}
	return text
}

func (s *server) render(w http.ResponseWriter, status int, name string, data any) {
	var buf bytes.Buffer
	if err := s.tmpl.ExecuteTemplate(&buf, name, data); err != nil {
		log.Printf("template %s: %v", name, err)
		http.Error(w, "Halaman tidak bisa ditampilkan.", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	w.Write(buf.Bytes())
}

func (s *server) fail(w http.ResponseWriter, r *http.Request, err error) {
	log.Printf("%s %s: %v", r.Method, r.URL.Path, err)
	http.Error(w, "Database sedang tidak bisa dihubungi. Muat ulang halaman sebentar lagi.", http.StatusServiceUnavailable)
}

/* ---------- Penomoran halaman ---------- */

type pager struct {
	Total, From, To, Current, Pages int
	Prev, Next                      string
}

func pageNumber(r *http.Request) int {
	n, _ := strconv.Atoi(r.URL.Query().Get("hal"))
	return max(1, n)
}

func paginate(r *http.Request, total int) pager {
	pages := max(1, (total+pageSize-1)/pageSize)
	p := pager{Total: total, Pages: pages, Current: min(pageNumber(r), pages)}
	if total > 0 {
		p.From = (p.Current-1)*pageSize + 1
		p.To = min(p.Current*pageSize, total)
	}
	if p.Current > 1 {
		p.Prev = withParam(r, "hal", strconv.Itoa(p.Current-1))
	}
	if p.Current < pages {
		p.Next = withParam(r, "hal", strconv.Itoa(p.Current+1))
	}
	return p
}

func (p pager) slice(records []record) []record {
	if p.Total == 0 {
		return nil
	}
	return records[p.From-1 : p.To]
}

// withParam menyalin alamat sekarang dengan satu parameter diganti.
func withParam(r *http.Request, key, value string) string {
	q := r.URL.Query()
	q.Del("pesan")
	q.Del("galat")
	q.Set(key, value)
	return r.URL.Path + "?" + q.Encode()
}

/* ---------- Tabel data ---------- */

type dataView struct {
	Page
	Filter     listFilter
	Sektor     []string
	Categories []string
	Rows       []record
	Pager      pager
	Here       string
	ExportURL  string

	// Mode semua kolom: 31 kolom seperti aplikasi lama, sel bisa diubah langsung.
	Full      bool
	Columns   []column
	Options   string
	ModeURL   string
	ClearURL  string
	Filtering bool
	Orders    []tab
}

func requestFilter(r *http.Request) listFilter {
	q := r.URL.Query()
	return listFilter{
		Sektor: q.Get("sektor"), Kategori: q.Get("kategori"),
		Nama: strings.TrimSpace(q.Get("nama")), NIB: strings.TrimSpace(q.Get("nib")),
		Izin: strings.TrimSpace(q.Get("izin")),
		Cari: strings.TrimSpace(q.Get("cari")), Urut: q.Get("urut"),
	}
}

func (s *server) dataPage(w http.ResponseWriter, r *http.Request) {
	filter := requestFilter(r)
	total, err := s.store.countPermits(r.Context(), filter)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	view := dataView{
		Page: newPage(r, "Tabel data", "data"), Filter: filter,
		Sektor: s.sektor, Categories: categories, Pager: paginate(r, total),
	}
	view.Rows, err = s.store.permits(r.Context(), filter, pageSize, (view.Pager.Current-1)*pageSize)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	q := url.Values{
		"sektor": {filter.Sektor}, "kategori": {filter.Kategori},
		"nama": {filter.Nama}, "nib": {filter.NIB}, "izin": {filter.Izin}, "cari": {filter.Cari}, "urut": {filter.Urut},
	}
	for key, value := range q {
		if value[0] == "" {
			delete(q, key)
		}
	}
	view.ExportURL = "/data/export.xlsx?" + q.Encode()
	view.Filtering = filter != listFilter{Urut: filter.Urut}
	view.Orders = []tab{
		{Key: "", Label: "Input terbaru"}, {Key: "lama", Label: "Input terlama"},
		{Key: "diubah", Label: "Terakhir diubah"}, {Key: "nama", Label: "Nama A sampai Z"},
		{Key: "permohonan", Label: "Tanggal permohonan terbaru"}, {Key: "izin", Label: "Tanggal izin terbaru"},
	}

	view.Full = r.URL.Query().Get("kolom") == "lengkap"
	if view.Full {
		view.Columns = fullColumns
		view.Options = editOptions(s.sektor)
		q.Set("kolom", "lengkap")
		view.ModeURL = withParam(r, "kolom", "")
	} else {
		view.ModeURL = withParam(r, "kolom", "lengkap")
	}
	view.ClearURL = "/data"
	if view.Full {
		view.ClearURL = "/data?kolom=lengkap"
	}
	q.Set("hal", strconv.Itoa(view.Pager.Current))
	view.Here = "/data?" + q.Encode()
	s.render(w, http.StatusOK, "data.html", view)
}

func (s *server) exportData(w http.ResponseWriter, r *http.Request) {
	records, err := s.store.permits(r.Context(), requestFilter(r), 0, 0)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	now := time.Now().In(wib)
	sendWorkbook(w, "export_perizinan_"+now.Format("2006-01-02_15-04"), []sheetData{
		{Name: "Data Perizinan", Rows: exportRows(records, now.Year()), HeaderRow: 5, Widths: exportWidths},
	})
}

// returnPath hanya menerima alamat tabel data, supaya tidak bisa diarahkan ke luar.
func returnPath(raw, message string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host != "" || u.Scheme != "" || u.Path != "/data" {
		u = &url.URL{Path: "/data"}
	}
	q := u.Query()
	q.Del("pesan")
	q.Del("galat")
	key, value, _ := strings.Cut(message, "=")
	q.Set(key, value)
	u.RawQuery = q.Encode()
	return u.String()
}

func (s *server) deletePermits(w http.ResponseWriter, r *http.Request) {
	ids, ok := formIDs(w, r)
	if !ok {
		return
	}
	back := r.PostFormValue("kembali")
	if len(ids) == 0 {
		http.Redirect(w, r, returnPath(back, "galat=pilih-data"), http.StatusSeeOther)
		return
	}
	n, err := s.store.deletePermits(r.Context(), ids, currentUser(r).Username)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	log.Printf("%s menghapus %d data: %v", currentUser(r).Username, n, ids)
	http.Redirect(w, r, returnPath(back, "pesan=dihapus"), http.StatusSeeOther)
}

/* ---------- Masa berlaku ---------- */

type expiryRow struct {
	record
	Days int
}

type tab struct {
	Key, Label, Hint, URL string
	Count                 int
	Active                bool
}

type expiryView struct {
	Page
	Filter    listFilter
	Sektor    []string
	Tabs      []tab
	Status    string
	Rows      []expiryRow
	Pager     pager
	Unknown   int
	Order     string
	FlipURL   string
	ExportURL string
}

// expiry menyusun halaman masa berlaku; rows adalah seluruh isi kelompok terpilih.
func (s *server) expiry(r *http.Request) (view expiryView, rows []expiryRow, err error) {
	filter := listFilter{Sektor: r.URL.Query().Get("sektor")}
	records, err := s.store.permits(r.Context(), filter, 0, 0)
	if err != nil {
		return view, nil, err
	}
	today := time.Now().In(wib)
	groups := map[string][]expiryRow{}
	for _, rec := range records {
		status, days := expiryStatus(rec.MasaBerlaku, today)
		groups[status] = append(groups[status], expiryRow{rec, days})
	}

	view = expiryView{Page: newPage(r, "Masa berlaku", "masa"), Filter: filter, Sektor: s.sektor, Unknown: len(groups[expiryUnknown])}
	view.Status = r.URL.Query().Get("status")
	tabs := []tab{
		{Key: expiryCritical, Label: "Kritis", Hint: "30 hari atau kurang"},
		{Key: expiryWarning, Label: "Perhatian", Hint: "31 sampai 90 hari"},
		{Key: expiryExpired, Label: "Habis", Hint: "sudah lewat"},
		{Key: expirySafe, Label: "Aman", Hint: "lebih dari 90 hari"},
		{Key: expiryLifetime, Label: "Selamanya", Hint: "selama usaha berjalan"},
	}
	if !slices.ContainsFunc(tabs, func(t tab) bool { return t.Key == view.Status }) {
		view.Status = expiryCritical
	}
	for i := range tabs {
		tabs[i].Count = len(groups[tabs[i].Key])
		tabs[i].Active = tabs[i].Key == view.Status
		q := url.Values{"status": {tabs[i].Key}}
		if filter.Sektor != "" {
			q.Set("sektor", filter.Sektor)
		}
		tabs[i].URL = "/masa-berlaku?" + q.Encode()
	}
	view.Tabs = tabs
	view.ExportURL = "/masa-berlaku/export.xlsx?" + url.Values{"status": {view.Status}, "sektor": {filter.Sektor}}.Encode()

	// Bawaan: yang paling mendesak di atas. Untuk yang habis, yang baru saja habis.
	ascending := view.Status != expiryExpired
	view.Order = r.URL.Query().Get("urut")
	if view.Order == "terbalik" {
		ascending = !ascending
		view.FlipURL = withParam(r, "urut", "")
	} else {
		view.FlipURL = withParam(r, "urut", "terbalik")
	}
	rows = groups[view.Status]
	slices.SortStableFunc(rows, func(a, b expiryRow) int {
		if ascending {
			return cmp.Compare(a.Days, b.Days)
		}
		return cmp.Compare(b.Days, a.Days)
	})
	return view, rows, nil
}

func (s *server) expiryPage(w http.ResponseWriter, r *http.Request) {
	view, rows, err := s.expiry(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	view.Pager = paginate(r, len(rows))
	if view.Pager.Total > 0 {
		view.Rows = rows[view.Pager.From-1 : view.Pager.To]
	}
	s.render(w, http.StatusOK, "expiry.html", view)
}

/* ---------- SLA ---------- */

type slaRow struct {
	record
	Days int
	Done bool
}

type slaView struct {
	Page
	Filter     listFilter
	Sektor     []string
	Categories []string
	Order      string
	Summary    slaSummary
	Rows       []slaRow
	Pager      pager
}

func (s *server) slaPage(w http.ResponseWriter, r *http.Request) {
	filter := requestFilter(r)
	records, err := s.store.permits(r.Context(), filter, 0, 0)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	view := slaView{
		Page: newPage(r, "Pemantauan SLA", "sla"), Filter: filter,
		Sektor: s.sektor, Categories: categories,
		Order: r.URL.Query().Get("urut"), Summary: summarizeSLA(records),
	}
	if view.Order == "terlama" {
		slices.SortStableFunc(records, func(a, b record) int {
			x, ok := slaDays(a.TanggalPermohonan, a.TanggalIzin)
			y, ok2 := slaDays(b.TanggalPermohonan, b.TanggalIzin)
			if ok != ok2 {
				if ok {
					return -1
				}
				return 1
			}
			return cmp.Compare(y, x)
		})
	}
	view.Pager = paginate(r, len(records))
	for _, rec := range view.Pager.slice(records) {
		days, done := slaDays(rec.TanggalPermohonan, rec.TanggalIzin)
		view.Rows = append(view.Rows, slaRow{rec, days, done})
	}
	s.render(w, http.StatusOK, "sla.html", view)
}

/* ---------- Dashboard ---------- */

type option struct {
	Value int
	Label string
}

type dashboardView struct {
	Page
	Period    period
	Months    []option
	Data      dashboardData
	ReportURL string
}

func requestPeriod(q url.Values, years []int, now time.Time) period {
	number := func(key string, fallback, low, high int) int {
		n, err := strconv.Atoi(q.Get(key))
		if err != nil || n < low || n > high {
			return fallback
		}
		return n
	}
	latest := now.Year()
	if len(years) > 0 && !slices.Contains(years, latest) {
		latest = years[0]
	}
	p := period{
		Type:    q.Get("tipe"),
		Year:    number("tahun", latest, 1900, 3000),
		Quarter: number("triwulan", (int(now.Month())+2)/3, 1, 4),
		Month:   number("bulan", int(now.Month()), 1, 12),
	}
	if !slices.Contains([]string{"semua", "tahunan", "triwulan", "bulanan"}, p.Type) {
		p.Type = "tahunan"
	}
	return p
}

func (s *server) dashboardPage(w http.ResponseWriter, r *http.Request) {
	records, err := s.store.permits(r.Context(), listFilter{}, 0, 0)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	years := buildDashboard(records, period{Type: "semua"}).Years
	p := requestPeriod(r.URL.Query(), years, time.Now().In(wib))
	view := dashboardView{Page: newPage(r, "Dashboard", "dashboard"), Period: p, Data: buildDashboard(records, p)}
	view.ReportURL = "/dashboard/laporan.xlsx?" + url.Values{"tipe": {p.Type}, "tahun": {strconv.Itoa(p.Year)},
		"triwulan": {strconv.Itoa(p.Quarter)}, "bulan": {strconv.Itoa(p.Month)}}.Encode()
	if len(view.Data.Years) == 0 {
		view.Data.Years = []int{p.Year}
	}
	for i, name := range monthNames {
		view.Months = append(view.Months, option{i + 1, name})
	}
	s.render(w, http.StatusOK, "dashboard.html", view)
}

/* ---------- Pengguna ---------- */

type usersView struct {
	Page
	Accounts []account
}

func (s *server) usersPage(w http.ResponseWriter, r *http.Request) {
	accounts, err := s.store.accounts(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.render(w, http.StatusOK, "users.html", usersView{newPage(r, "Pengguna", "pengguna"), accounts})
}

func passwordProblem(password string) string {
	switch {
	case len(password) < 6:
		return "pendek"
	case len(password) > 72: // batas bcrypt
		return "panjang"
	}
	return ""
}

func validUsername(name string) bool {
	return name != "" && len(name) <= 40 && strings.Trim(name, "abcdefghijklmnopqrstuvwxyz0123456789._-") == ""
}

func usersRedirect(w http.ResponseWriter, r *http.Request, key, value string) {
	http.Redirect(w, r, "/pengguna?"+url.Values{key: {value}}.Encode(), http.StatusSeeOther)
}

func (s *server) createUser(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
	username := strings.ToLower(strings.TrimSpace(r.PostFormValue("username")))
	name := strings.TrimSpace(r.PostFormValue("nama"))
	password := r.PostFormValue("password")
	role := r.PostFormValue("role")
	if role != "admin" {
		role = "petugas"
	}

	problem := ""
	switch {
	case username == "" || name == "" || password == "":
		problem = "kosong"
	case !validUsername(username):
		problem = "username"
	default:
		problem = passwordProblem(password)
	}
	if problem != "" {
		usersRedirect(w, r, "galat", problem)
		return
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), passwordCost)
	if err == nil {
		err = s.store.createUser(r.Context(), username, string(hash), name, role)
	}
	switch {
	case errors.Is(err, errDuplicateUsername):
		usersRedirect(w, r, "galat", "duplikat")
	case err != nil:
		s.fail(w, r, err)
	default:
		usersRedirect(w, r, "pesan", "pengguna-baru")
	}
}

func (s *server) deleteUser(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	if id == currentUser(r).ID {
		usersRedirect(w, r, "galat", "diri-sendiri")
		return
	}
	if err := s.store.deleteUser(r.Context(), id); err != nil {
		s.fail(w, r, err)
		return
	}
	usersRedirect(w, r, "pesan", "pengguna-hapus")
}

func (s *server) changePassword(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
	password := r.PostFormValue("password")
	problem := passwordProblem(password)
	if password != r.PostFormValue("konfirmasi") {
		problem = "beda"
	}
	if problem != "" {
		usersRedirect(w, r, "galat", problem)
		return
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), passwordCost)
	if err == nil {
		err = s.store.setPassword(r.Context(), id, string(hash))
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	usersRedirect(w, r, "pesan", "password-diganti")
}

/* ---------- Akun sendiri ---------- */

func (s *server) accountPage(w http.ResponseWriter, r *http.Request) {
	s.render(w, http.StatusOK, "account.html", newPage(r, "Akun saya", "akun"))
}

// changeOwnPassword mewajibkan password lama, supaya komputer yang ditinggal
// terbuka tidak bisa dipakai mengambil alih akun.
func (s *server) changeOwnPassword(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
	back := func(key, value string) {
		http.Redirect(w, r, "/akun?"+url.Values{key: {value}}.Encode(), http.StatusSeeOther)
	}
	me := currentUser(r)
	password := r.PostFormValue("password")
	problem := passwordProblem(password)
	if password != r.PostFormValue("konfirmasi") {
		problem = "beda"
	}
	if problem != "" {
		back("galat", problem)
		return
	}
	_, current, err := s.store.userByUsername(r.Context(), me.Username)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if bcrypt.CompareHashAndPassword([]byte(current), []byte(r.PostFormValue("lama"))) != nil {
		back("galat", "lama-salah")
		return
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), passwordCost)
	if err == nil {
		err = s.store.setPassword(r.Context(), me.ID, string(hash))
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	back("pesan", "password-diganti")
}
