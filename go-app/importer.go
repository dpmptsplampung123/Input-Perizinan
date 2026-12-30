// Import Excel format PKL.
package main

import (
	"context"
	"errors"
	"io"
	"log"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

const maxUpload = 10 << 20

type importField struct {
	Key     string   `json:"key"`
	Label   string   `json:"label"`
	aliases []string // judul kolom yang dikenali, huruf besar
}

var importFields = []importField{
	{"nama_pengguna_layanan", "Nama pengguna layanan", []string{"NAMA PENGGUNA LAYANAN"}},
	{"nib", "NIB", []string{"NIB"}},
	{"alamat", "Alamat perusahaan", []string{"ALAMAT PERUSAHAAN", "ALAMAT"}},
	{"pemilik_pengurus", "Pemilik/pengurus", []string{"PEMILIK / PENGURUS", "PEMILIK/PENGURUS"}},
	{"lokasi_usaha", "Lokasi usaha", []string{"LOKASI USAHA"}},
	{"luas_lahan_usaha", "Luas lahan usaha", []string{"LUAS LAHAN USAHA", "LUAS LAHAN"}},
	{"kbli", "KBLI", []string{"KBLI"}},
	{"jenis_usaha", "Jenis usaha", []string{"JENIS USAHA"}},
	{"resiko", "Risiko", []string{"RESIKO", "RISIKO"}},
	{"kapasitas", "Kapasitas", []string{"KAPASITAS"}},
	{"jenis_permohonan", "Jenis permohonan", []string{"JENIS PERMOHONAN"}},
	{"nomor_tanggal_permohonan", "Nomor dan tanggal permohonan", []string{"NOMOR DAN TANGGAL PERMOHONAN", "NOMOR & TANGGAL PERMOHONAN"}},
	{"nomor_tanggal_permohonan_rekomendasi", "Nomor dan tanggal permohonan rekomendasi", []string{"NOMOR DAN TANGGAL PERMOHONAN REKOMENDASI", "NOMOR & TANGGAL PERMOHONAN REKOM"}},
	{"nomor_tanggal_rekomendasi", "Nomor dan tanggal rekomendasi", []string{"NOMOR DAN TANGGAL REKOMENDASI", "NOMOR & TANGGAL REKOMENDASI"}},
	{"nomor_izin", "Nomor izin", []string{"NOMOR IZIN"}},
	{"tanggal_izin", "Tanggal izin", []string{"TANGGAL IZIN"}},
	{"masa_berlaku", "Masa berlaku", []string{"MASA BERLAKU"}},
	{"npwp", "NPWP", []string{"NPWP"}},
	{"telepon", "Telepon", []string{"TELPON", "TELEPON"}},
	{"email", "Email", []string{"EMAIL"}},
	{"keterangan", "Keterangan", []string{"KETERANGAN"}},
	{"jenis_dokumen", "Jenis dokumen", []string{"JENIS DOKUMEN"}},
	{"rencana_investasi", "Rencana nilai investasi", []string{"RENCANA NILAI INVESTASI"}},
}

var (
	nibPrefix   = regexp.MustCompile(`(?i)^NIB\.?\s*:?\s*`)
	requestHead = regexp.MustCompile(`(?i)^\s*Nomor\s*Permohonan\s*:\s*`)
	dateInside  = regexp.MustCompile(`\((\d{1,2}\s+\p{L}+\s+\d{4})\)`)
	longForm    = regexp.MustCompile(`(\d{1,2})\s+(\p{L}+)\s+(\d{4})`)
	lifetimes   = []string{"seumur hidup", "selamanya", "selama perusahaan berdiri", "selama beroperasi", "selama pelaku usaha"}
)

func cleanCell(value string) string {
	value = strings.TrimSpace(value)
	if value == "-" || strings.EqualFold(value, "nan") {
		return ""
	}
	return value
}

// indonesianDate mengubah "5 Maret 2026" menjadi 2026-03-05. Teks yang tidak
// dikenali dibiarkan apa adanya.
func indonesianDate(value string) string {
	value = cleanCell(value)
	lower := strings.ToLower(value)
	for _, term := range lifetimes {
		if strings.Contains(lower, term) {
			return lifetimeLabel
		}
	}
	if m := longForm.FindStringSubmatch(value); m != nil {
		month := slices.IndexFunc(monthNames[:], func(name string) bool { return strings.EqualFold(name, m[2]) })
		day, _ := strconv.Atoi(m[1])
		year, _ := strconv.Atoi(m[3])
		iso := pad(year, 4) + "-" + pad(month+1, 2) + "-" + pad(day, 2)
		if month >= 0 && validDate(iso) {
			return iso
		}
		return value
	}
	if t, ok := parseDate(value); ok {
		return t.Format("2006-01-02")
	}
	return value
}

func pad(n, width int) string {
	s := strconv.Itoa(n)
	return strings.Repeat("0", max(0, width-len(s))) + s
}

// splitRequest memisahkan "Nomor Permohonan : X (5 Maret 2026)".
func splitRequest(value string) (number, date string) {
	value = cleanCell(value)
	if m := dateInside.FindStringSubmatch(value); m != nil {
		date = indonesianDate(m[1])
		value = strings.Replace(value, m[0], "", 1)
	}
	return strings.TrimSpace(requestHead.ReplaceAllString(value, "")), date
}

func headerKey(text string) string {
	return strings.ToUpper(strings.Join(strings.Fields(text), " "))
}

// autoMapping memasangkan tiap kolom database dengan nomor kolom Excel:
// judul yang persis sama didahulukan, lalu yang memuat judulnya.
func autoMapping(headers []string) map[string]int {
	mapping := map[string]int{}
	used := map[int]bool{}
	for _, exact := range []bool{true, false} {
		for _, field := range importFields {
			if _, done := mapping[field.Key]; done {
				continue
			}
			for i, header := range headers {
				h := headerKey(header)
				match := slices.ContainsFunc(field.aliases, func(alias string) bool {
					if exact {
						return h == alias
					}
					return h != "" && strings.Contains(h, alias)
				})
				if match && !used[i] {
					mapping[field.Key], used[i] = i, true
					break
				}
			}
		}
	}
	return mapping
}

func importedPermit(row []string, mapping map[string]int, sektor, category string) permit {
	p := permit{Sektor: sektor, Kategori: category}
	cell := func(key string) string {
		if i, ok := mapping[key]; ok && i >= 0 && i < len(row) {
			return cleanCell(row[i])
		}
		return ""
	}
	p.Nama = cell("nama_pengguna_layanan")
	p.NIB = nibPrefix.ReplaceAllString(cell("nib"), "")
	p.Alamat = cell("alamat")
	p.Pemilik = cell("pemilik_pengurus")
	p.LokasiUsaha = cell("lokasi_usaha")
	p.LuasLahan = cell("luas_lahan_usaha")
	p.KBLI = cell("kbli")
	p.JenisUsaha = cell("jenis_usaha")
	p.Resiko = cell("resiko")
	p.Kapasitas = cell("kapasitas")
	p.JenisPermohonan = cell("jenis_permohonan")
	p.NomorPermohonan, p.TanggalPermohonan = splitRequest(cell("nomor_tanggal_permohonan"))
	p.NomorPermohonanRekom = cell("nomor_tanggal_permohonan_rekomendasi")
	p.NomorRekom = cell("nomor_tanggal_rekomendasi")
	p.NomorIzin = cell("nomor_izin")
	p.TanggalIzin = indonesianDate(cell("tanggal_izin"))
	p.MasaBerlaku = indonesianDate(cell("masa_berlaku"))
	p.NPWP = cell("npwp")
	p.Telepon = cell("telepon")
	p.Email = cell("email")
	p.Keterangan = cell("keterangan")
	p.JenisDokumen = cell("jenis_dokumen")
	p.RencanaInvestasi = digitsOnly(cell("rencana_investasi"))
	return p
}

type importResult struct {
	Sheets      []string       `json:"sheets"`
	Sheet       string         `json:"sheet"`
	Headers     []string       `json:"headers"`
	Mapping     map[string]int `json:"mapping"`
	Fields      []importField  `json:"fields"`
	HeaderRow   int            `json:"headerRow"` // mulai dari 1
	DataRow     int            `json:"dataRow"`
	Total       int            `json:"total"`
	WithoutName int            `json:"withoutName"`
	Preview     []permit       `json:"preview"`
	// Baris yang nomor izinnya sudah tercatat; biasanya berkas yang sama diimport dua kali.
	Duplicates int  `json:"duplicates"`
	Skipping   bool `json:"skipping"`
	permits    []permit
	rows       []int // nomor baris di Excel untuk tiap isi permits (mulai dari 1)
}

// parseImport membaca berkas sesuai pilihan petugas. option mengembalikan nilai
// isian form, atau "" bila tidak diisi.
func parseImport(data []byte, option func(string) string, sektor, category string) (*importResult, error) {
	book, err := openWorkbook(data)
	if err != nil {
		return nil, err
	}
	sheet := option("sheet")
	if !slices.Contains(book.Sheets, sheet) {
		sheet = book.Sheets[0]
		if i := slices.IndexFunc(book.Sheets, func(s string) bool { return strings.Contains(strings.ToUpper(s), "PKL") }); i >= 0 {
			sheet = book.Sheets[i]
		}
	}
	rows, err := book.rows(sheet)
	if err != nil {
		return nil, err
	}
	number := func(key string, fallback int) int {
		if n, err := strconv.Atoi(option(key)); err == nil && n > 0 {
			return n
		}
		return fallback
	}
	// Bawaan format PKL: judul kolom di baris 5, data mulai baris 6.
	res := &importResult{Sheets: book.Sheets, Sheet: sheet, Fields: importFields, Headers: []string{},
		Preview: []permit{}, HeaderRow: number("headerRow", 5)}
	res.DataRow = number("dataRow", res.HeaderRow+1)
	if res.HeaderRow > len(rows) {
		return res, nil
	}
	res.Headers = append(res.Headers, rows[res.HeaderRow-1]...)

	res.Mapping = autoMapping(res.Headers)
	for _, field := range importFields {
		// Pilihan petugas menggantikan tebakan; -1 berarti tidak diambil.
		if raw := option("map." + field.Key); raw != "" {
			if i, err := strconv.Atoi(raw); err == nil && i >= 0 && i < len(res.Headers) {
				res.Mapping[field.Key] = i
			} else {
				delete(res.Mapping, field.Key)
			}
		}
	}

	for i := max(res.DataRow-1, res.HeaderRow); i < len(rows); i++ {
		// Kolom pertama (NO) kosong berarti bukan baris data.
		if len(rows[i]) == 0 || strings.TrimSpace(rows[i][0]) == "" {
			continue
		}
		p := importedPermit(rows[i], res.Mapping, sektor, category)
		if p.Nama == "" {
			res.WithoutName++
		}
		res.permits = append(res.permits, p)
		res.rows = append(res.rows, i+1)
	}
	res.Total = len(res.permits)
	res.Preview = append(res.Preview, res.permits[:min(20, res.Total)]...)
	return res, nil
}

type importView struct {
	Page
	Sektor     []string
	Categories []string
}

func (s *server) importPage(w http.ResponseWriter, r *http.Request) {
	s.render(w, http.StatusOK, "import.html", importView{newPage(r, "Import Excel", "import"), s.sektor, categories})
}

func (s *server) readImport(w http.ResponseWriter, r *http.Request) (*importResult, bool) {
	refuse := func(message string) (*importResult, bool) {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": message})
		return nil, false
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxUpload+64<<10)
	if err := r.ParseMultipartForm(maxUpload); err != nil {
		return refuse("Berkas tidak bisa dibaca. Ukuran maksimal 10 MB.")
	}
	file, _, err := r.FormFile("file")
	if err != nil {
		return refuse("Pilih berkas Excel dulu.")
	}
	defer file.Close()
	data, err := io.ReadAll(file)
	if err != nil {
		return refuse("Berkas tidak bisa dibaca.")
	}
	sektor, category := r.FormValue("sektor"), r.FormValue("kategori")
	if !slices.Contains(s.sektor, sektor) || !slices.Contains(categories, category) {
		return refuse("Pilih sektor dan kategori dulu.")
	}
	res, err := parseImport(data, r.FormValue, sektor, category)
	if err != nil {
		log.Printf("import: %v", err)
		if errors.Is(err, errBadWorkbook) {
			return refuse("Berkas bukan .xlsx atau .xls yang bisa dibaca. Simpan ulang dari Excel sebagai \"Excel Workbook (.xlsx)\".")
		}
		return refuse("Berkas tidak bisa dibaca: " + err.Error())
	}
	res.Skipping = r.FormValue("lewati") != "tidak"
	if err := s.markDuplicates(r.Context(), res); err != nil {
		log.Printf("import: %v", err)
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "Database tidak bisa dihubungi. Coba lagi."})
		return nil, false
	}
	return res, true
}

func permitNumberKey(number string) string {
	number = strings.ToLower(strings.TrimSpace(number))
	if !strings.ContainsAny(number, "0123456789") {
		return "" // "-" dan sejenisnya bukan nomor
	}
	return number
}

// knownPermitNumbers mengembalikan nomor izin yang sudah ada di database.
func (s *store) knownPermitNumbers(ctx context.Context, keys []string) (map[string]bool, error) {
	known := map[string]bool{}
	if len(keys) == 0 {
		return known, nil
	}
	rows, err := s.pool.Query(ctx, `SELECT DISTINCT lower(btrim(nomor_izin)) FROM perizinan
		WHERE lower(btrim(nomor_izin)) = ANY($1::text[])`, keys)
	if err != nil {
		return nil, err
	}
	found, err := pgx.CollectRows(rows, pgx.RowTo[string])
	for _, key := range found {
		known[key] = true
	}
	return known, err
}

// markDuplicates menghitung baris yang nomor izinnya sudah ada di database, dan
// membuangnya dari daftar simpan bila petugas memilih melewatinya. Nomor yang
// berulang di dalam berkas yang sama tidak dianggap kembar.
func (s *server) markDuplicates(ctx context.Context, res *importResult) error {
	var keys []string
	for _, p := range res.permits {
		if key := permitNumberKey(p.NomorIzin); key != "" {
			keys = append(keys, key)
		}
	}
	known, err := s.store.knownPermitNumbers(ctx, keys)
	if err != nil {
		return err
	}
	var permits []permit
	var rows []int
	for i, p := range res.permits {
		if known[permitNumberKey(p.NomorIzin)] {
			res.Duplicates++
			if res.Skipping {
				continue
			}
		}
		permits, rows = append(permits, p), append(rows, res.rows[i])
	}
	res.permits, res.rows = permits, rows
	res.Total = len(permits)
	res.Preview = append([]permit{}, permits[:min(20, len(permits))]...)
	return nil
}

func (s *server) importPreview(w http.ResponseWriter, r *http.Request) {
	if res, ok := s.readImport(w, r); ok {
		writeJSON(w, http.StatusOK, res)
	}
}

func (s *server) importCommit(w http.ResponseWriter, r *http.Request) {
	res, ok := s.readImport(w, r)
	if !ok {
		return
	}
	if res.Total == 0 {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": "Tidak ada baris data untuk disimpan."})
		return
	}
	imported, failures := s.saveImport(r.Context(), res, currentUser(r).Username)
	if imported == 0 {
		log.Printf("import: semua baris gagal: %v", failures)
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{
			"error": "Tidak ada data yang tersimpan. " + strings.Join(failures[:min(3, len(failures))], " "),
		})
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"imported": imported, "failed": res.Total - imported, "errors": failures})
}

const maxImportErrors = 20

// saveImport menyimpan semua baris sekaligus dalam satu transaksi. Bila ada yang
// ditolak database, baris yang benar tetap disimpan satu per satu dan baris yang
// gagal dilaporkan, seperti import di aplikasi lama.
func (s *server) saveImport(ctx context.Context, res *importResult, username string) (imported int, failures []string) {
	err := s.store.insertMany(ctx, res.permits, username)
	if err == nil {
		return res.Total, nil
	}
	log.Printf("import: simpan sekaligus gagal, dicoba satu per satu: %v", err)
	for i, p := range res.permits {
		if _, err := s.store.insertPermit(ctx, p, username); err != nil {
			log.Printf("import baris %d: %v", res.rows[i], err)
			if len(failures) < maxImportErrors {
				failures = append(failures, "Baris "+strconv.Itoa(res.rows[i])+": "+importReason(err))
			}
			continue
		}
		imported++
	}
	return imported, failures
}

// importReason menjelaskan galat database tanpa membocorkan isi query.
func importReason(err error) string {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return "ditolak database (" + pgErr.Message + ")"
	}
	return "database tidak bisa dihubungi"
}
