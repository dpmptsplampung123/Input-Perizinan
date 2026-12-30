// Satu database untuk data DPMPTSP dan data OSS (lihat skema.sql), beserta
// pemuat berkas Excel OSS:
//
//	perizinan basisdata siapkan
//	perizinan basisdata muat [-tarik 2026-10-05] [-paksa] berkas.xlsx ...
package main

import (
	"cmp"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/csv"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed skema.sql
var combinedSchemaSQL string

//go:embed jenis_perizinan.txt
var permitTypesCSV string

// Berkas tahunan OSS mencapai ratusan MB setelah diekstrak.
const ossPartSize = 2 << 30

type ossColumn struct {
	Name  string
	Clean func(string) (string, error) // nil berarti teks biasa
}

type ossTable struct {
	Name    string // nama tabel di skema oss
	Key     string
	Date    string
	Columns []ossColumn
}

func texts(names ...string) []ossColumn {
	var out []ossColumn
	for _, name := range names {
		out = append(out, ossColumn{Name: name})
	}
	return out
}

// Nama kolom sama dengan header Excel, dalam huruf kecil dan garis bawah.
var ossTables = []ossTable{
	{Name: "pbbr", Key: "id_permohonan_izin", Date: "tgl_izin", Columns: slices.Concat(
		texts("id_permohonan_izin"), []ossColumn{{"nib", cleanNIB}},
		texts("id_proyek", "uraian_jenis_nib", "nama_perusahaan", "status_pm", "propinsi"),
		[]ossColumn{{"kab_kota", cleanRegion}, {"kbli", nil}},
		texts("kd_resiko", "sektor", "uraian_jenis_perizinan", "nama_dokumen"),
		[]ossColumn{{"status_perizinan", cleanStatus}},
		texts("uraian_kewenangan"), []ossColumn{{"kewenangan", cleanAuthority}},
		texts("nama_kawasan"), []ossColumn{{"tgl_izin", cleanDate}})},
	{Name: "proyek", Key: "id_proyek", Date: "tanggal_pengajuan_proyek", Columns: slices.Concat(
		texts("id_proyek"), []ossColumn{{"nib", cleanNIB}, {"tanggal_terbit_oss", cleanDate}},
		texts("nama_perusahaan", "uraian_jenis_perusahaan", "alamat_perusahaan", "provinsi_perusahaan", "status_pm", "negara",
			"nama_proyek", "uraian_jenis_proyek", "uraian_skala_usaha", "provinsi_usaha"),
		[]ossColumn{{"kab_kota_usaha", cleanRegion}},
		texts("kecamatan_usaha", "kelurahan_usaha", "alamat_usaha", "kbli", "judul_kbli", "uraian_risiko_proyek", "email"),
		[]ossColumn{{"tanggal_pengajuan_proyek", cleanDate}, {"jumlah_investasi", cleanNumber}, {"tki", cleanNumber}, {"tka", cleanNumber}})},
	{Name: "nib", Key: "nib", Date: "tanggal_terbit_oss", Columns: slices.Concat(
		[]ossColumn{{"nib", cleanNIB}, {"tanggal_terbit_oss", cleanDate}},
		texts("nama_perusahaan", "status_penanaman_modal", "uraian_skala_usaha", "uraian_jenis_perusahaan", "alamat_perusahaan"),
		[]ossColumn{{"kab_kota", cleanRegion}}, texts("email", "nomor_telp"))},
}

// Header yang ditulis berbeda di sebagian berkas lama.
var ossAliases = map[string]string{"uraian_status_respon": "status_perizinan"}

/* ---------- Merapikan isi ---------- */

var (
	nonWord    = regexp.MustCompile(`\W+`)
	nibFormat  = regexp.MustCompile(`^\d{13}$`)
	kbliFormat = regexp.MustCompile(`^(\d{1,5})(?:v(\d{4}))?$`)
	numFormat  = regexp.MustCompile(`^-?\d+(\.\d+)?$`)
	// "Bupati Kabupaten X" dan "Bupati Kab.X" adalah pejabat yang sama.
	bupatiFormat = regexp.MustCompile(`(?i)^bupati kab(upaten)?[. ]\s*`)
	kabFormat    = regexp.MustCompile(`(?i)^kab(upaten)?[. ]\s*`)
)

// ossHeader mengubah "Day of Tgl Izin" menjadi "tgl_izin".
func ossHeader(raw string) string {
	name := strings.ToLower(strings.Trim(nonWord.ReplaceAllString(strings.TrimPrefix(strings.TrimSpace(raw), "Day of "), "_"), "_"))
	return cmp.Or(ossAliases[name], name)
}

// cleanDate membaca bentuk tanggal di berkas OSS. NIB dan proyek memakai urutan
// bulan/tanggal/tahun, sedangkan PBBR memakai nama bulan bahasa Inggris.
func cleanDate(value string) (string, error) {
	if value == "" {
		return "", nil
	}
	for _, layout := range []string{"1/2/2006", "2 January 2006", time.DateOnly} {
		if t, err := time.Parse(layout, value); err == nil {
			return t.Format(time.DateOnly), nil
		}
	}
	return "", fmt.Errorf("tanggal %q tidak dikenali", value)
}

func cleanNIB(value string) (string, error) {
	if value != "" && !nibFormat.MatchString(value) {
		return "", errors.New("NIB bukan 13 angka")
	}
	return value, nil
}

func cleanNumber(value string) (string, error) {
	if value != "" && !numFormat.MatchString(value) {
		return "", fmt.Errorf("%q bukan angka", value)
	}
	return value, nil
}

func cleanRegion(value string) (string, error) {
	return kabFormat.ReplaceAllString(value, "Kab. "), nil
}

// cleanAuthority menyamakan "Bupati Kab.Tulang Bawang Barat" dengan "Bupati Tulang Bawang Barat".
func cleanAuthority(value string) (string, error) {
	return bupatiFormat.ReplaceAllString(value, "Bupati "), nil
}

// cleanBlank mengosongkan isian yang hanya menandakan tidak ada data.
func cleanBlank(value string) string {
	switch strings.ToLower(value) {
	case "-", "--", "null":
		return ""
	}
	return value
}

// cleanStatus menyamakan ejaan status yang berubah antartarikan.
func cleanStatus(value string) (string, error) {
	switch lower := strings.ToLower(value); {
	case strings.HasPrefix(lower, "izin terbit"):
		return "Izin terbit / SS terverifikasi", nil
	case lower == "terbit otomatis":
		return "Terbit otomatis", nil
	case strings.HasPrefix(lower, "menunggu verifikasi"):
		return "Menunggu Verifikasi", nil
	}
	return value, nil
}

// splitKBLI memisahkan "49231v2025" menjadi kode dan versinya.
func splitKBLI(value string) (code, version string, err error) {
	if value == "" {
		return "", "", nil
	}
	m := kbliFormat.FindStringSubmatch(value)
	if m == nil {
		return "", "", fmt.Errorf("KBLI %q tidak dikenali", value)
	}
	return strings.Repeat("0", 5-len(m[1])) + m[1], m[2], nil
}

/* ---------- Membaca berkas ---------- */

type ossFile struct {
	Name, Hash  string
	Table       ossTable
	Columns     []string // kolom yang ada di berkas, termasuk kbli_versi
	Rows        [][]string
	Skipped     int // baris tanpa kunci
	First, Last string
	Pulled      time.Time
	Warnings    []string
}

// scanRows membaca sheet baris demi baris. keep mengembalikan false untuk berhenti.
func (w *workbook) scanRows(sheet string, keep func(number int, cells []string) (bool, error)) error {
	f, ok := w.files[w.paths[sheet]]
	if !ok {
		return fmt.Errorf("sheet %q tidak ada", sheet)
	}
	rc, err := f.Open()
	if err != nil {
		return err
	}
	defer rc.Close()
	decoder, number := xml.NewDecoder(io.LimitReader(rc, w.limit)), 0
	for {
		token, err := decoder.Token()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		start, ok := token.(xml.StartElement)
		if !ok || start.Name.Local != "row" {
			continue
		}
		var row xmlRow
		if err := decoder.DecodeElement(&row, &start); err != nil {
			return err
		}
		if number++; row.Number > 0 {
			number = row.Number
		}
		if more, err := keep(number, w.cells(row)); err != nil || !more {
			return err
		}
	}
}

// matchTable mengenali jenis berkas dari headernya. Urutan ossTables penting:
// PBBR juga memuat id_proyek, dan proyek juga memuat nib.
func matchTable(cells []string) (ossTable, map[string]int, bool) {
	index := map[string]int{}
	for i, cell := range cells {
		if name := ossHeader(cell); name != "" {
			if _, seen := index[name]; !seen {
				index[name] = i
			}
		}
	}
	for _, table := range ossTables {
		_, key := index[table.Key]
		_, date := index[table.Date]
		if key && date {
			return table, index, true
		}
	}
	return ossTable{}, nil, false
}

// readOSS mengambil sheet mentah, yaitu sheet dengan baris data terbanyak.
func readOSS(path string) (*ossFile, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	book, err := openWorkbookLimit(data, ossPartSize)
	if err != nil {
		return nil, err
	}
	if book.legacy != nil {
		return nil, errors.New("simpan dulu berkas .xls ini sebagai .xlsx")
	}
	sum := sha256.Sum256(data)
	var best *ossFile
	for _, sheet := range book.Sheets {
		file := &ossFile{Name: filepath.Base(path), Hash: hex.EncodeToString(sum[:]), Pulled: info.ModTime()}
		if err := file.read(book, sheet); err != nil {
			return nil, fmt.Errorf("sheet %s: %w", sheet, err)
		}
		if len(file.Rows) > 0 && (best == nil || len(file.Rows) > len(best.Rows)) {
			best = file
		}
	}
	if best == nil {
		return nil, errors.New("tidak ada sheet berisi data NIB, PBBR, atau proyek")
	}
	best.checkGaps()
	return best, nil
}

func (f *ossFile) read(book *workbook, sheet string) error {
	var source []int // letak kolom di berkas
	var columns []ossColumn
	return book.scanRows(sheet, func(number int, cells []string) (bool, error) {
		if columns == nil {
			table, index, ok := matchTable(cells)
			if !ok {
				return number < 15, nil
			}
			f.Table = table
			for _, column := range table.Columns {
				if at, ok := index[column.Name]; ok {
					columns, source = append(columns, column), append(source, at)
					f.Columns = append(f.Columns, column.Name)
				}
			}
			if slices.Contains(f.Columns, "kbli") {
				f.Columns = append(f.Columns, "kbli_versi")
			}
			return true, nil
		}
		row, filled, version := make([]string, 0, len(f.Columns)), 0, ""
		for i, column := range columns {
			value := ""
			if source[i] < len(cells) {
				value = cleanBlank(strings.TrimSpace(strings.ReplaceAll(cells[source[i]], "\x00", "")))
			}
			if value != "" {
				filled++
			}
			var err error
			if column.Name == "kbli" {
				value, version, err = splitKBLI(value)
			} else if column.Clean != nil {
				value, err = column.Clean(value)
			}
			if err != nil {
				return false, fmt.Errorf("baris %d, kolom %s: %w", number, column.Name, err)
			}
			row = append(row, value)
		}
		if filled == 0 {
			return true, nil
		}
		if len(f.Columns) > len(columns) {
			row = append(row, version)
		}
		if row[slices.Index(f.Columns, f.Table.Key)] == "" {
			f.Skipped++
			return true, nil
		}
		date := row[slices.Index(f.Columns, f.Table.Date)]
		if date == "" {
			return false, fmt.Errorf("baris %d: %s kosong", number, f.Table.Date)
		}
		if f.First == "" || date < f.First {
			f.First = date
		}
		f.Last = max(f.Last, date)
		f.Rows = append(f.Rows, row)
		return true, nil
	})
}

// checkGaps memperingatkan bila sepekan atau lebih hampir kosong, seperti berkas
// PBBR November 2025 yang ditarik sebelum datanya lengkap di OSS.
func (f *ossFile) checkGaps() {
	const minimumDays, share = 7, 10
	perDay, at := map[string]int{}, slices.Index(f.Columns, f.Table.Date)
	for _, row := range f.Rows {
		perDay[row[at]]++
	}
	first, _ := time.Parse(time.DateOnly, f.First)
	last, _ := time.Parse(time.DateOnly, f.Last)
	// Pembandingnya hari yang cukup ramai di bulan itu, bukan yang paling ramai:
	// pendaftaran massal bisa mencapai 17 ribu NIB dalam sehari.
	months, usual := map[string][]int{}, map[string]int{}
	for day := first; !day.After(last); day = day.AddDate(0, 0, 1) {
		key := day.Format(time.DateOnly)
		months[key[:7]] = append(months[key[:7]], perDay[key])
	}
	for month, counts := range months {
		slices.Sort(counts)
		usual[month] = counts[len(counts)*4/5]
	}
	start, length := time.Time{}, 0
	report := func() {
		if length >= minimumDays {
			f.Warnings = append(f.Warnings, fmt.Sprintf("hampir kosong selama %d hari sejak %s; kalau bukan libur panjang, tarikannya mungkin belum lengkap",
				length, start.Format(time.DateOnly)))
		}
		length = 0
	}
	for day := first; !day.After(last); day = day.AddDate(0, 0, 1) {
		key := day.Format(time.DateOnly)
		if perDay[key]*share < usual[key[:7]] {
			if length == 0 {
				start = day
			}
			length++
			continue
		}
		report()
	}
	report()
}

/* ---------- Memuat ke database ---------- */

type loadResult struct {
	New, Changed, Missing, Duplicate int
	AlreadyLoaded                    bool
}

// loadOSS memuat satu berkas dalam satu transaksi. Baris dicocokkan lewat ID, dan
// tarikan yang lebih baru menang. Baris yang tidak muncul lagi ditandai, tidak dihapus.
func loadOSS(ctx context.Context, pool *pgxpool.Pool, f *ossFile, force bool) (res loadResult, err error) {
	table := "oss." + f.Table.Name
	pulled := f.Pulled.Format(time.DateOnly)
	first, _ := time.Parse(time.DateOnly, f.First)
	last, _ := time.Parse(time.DateOnly, f.Last)
	days := int(last.Sub(first).Hours() / 24)
	// Bila tanggal tariknya sama, berkas dengan periode lebih panjang yang menang:
	// isi berkas triwulan terbukti lebih mutakhir daripada berkas bulanannya.
	notNewer := func(date, days string) string {
		return `(` + date + `::date, ` + days + `::integer) >= (SELECT tanggal_tarik, periode_akhir - periode_awal FROM oss.berkas_masuk WHERE id = t.berkas_id)`
	}
	err = pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(7421902)`); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM oss.berkas_masuk WHERE sidik_berkas = $1)`, f.Hash).Scan(&res.AlreadyLoaded); err != nil || res.AlreadyLoaded {
			return err
		}
		if _, err := tx.Exec(ctx, `CREATE TEMP TABLE masuk (urut integer, `+strings.Join(f.Columns, " text, ")+` text) ON COMMIT DROP`); err != nil {
			return err
		}
		if _, err := tx.CopyFrom(ctx, pgx.Identifier{"masuk"}, append([]string{"urut"}, f.Columns...),
			pgx.CopyFromSlice(len(f.Rows), func(i int) ([]any, error) {
				values := []any{i}
				for _, v := range f.Rows[i] {
					values = append(values, v)
				}
				return values, nil
			})); err != nil {
			return err
		}
		key, date := f.Table.Key, f.Table.Date
		tag, err := tx.Exec(ctx, `DELETE FROM masuk a USING (SELECT `+key+` AS k, max(urut) AS akhir FROM masuk GROUP BY 1 HAVING count(*) > 1) b
			WHERE a.`+key+` = b.k AND a.urut < b.akhir`)
		if err != nil {
			return err
		}
		res.Duplicate = int(tag.RowsAffected())
		if _, err := tx.Exec(ctx, `CREATE UNIQUE INDEX ON masuk (`+key+`)`); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `ANALYZE masuk`); err != nil {
			return err
		}

		// Baris aktif dari tarikan yang tidak lebih baru, dalam rentang tanggal berkas ini.
		older := ` AND t.hilang_di_berkas_id IS NULL AND t.` + date + ` BETWEEN $1::date AND $2::date
			AND ` + notNewer("$3", "$4")
		absent := ` WHERE NOT EXISTS (SELECT 1 FROM masuk m WHERE m.` + key + ` = t.` + key + `)` + older
		var active int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM `+table+` t WHERE true`+older, f.First, f.Last, pulled, days).Scan(&active); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM `+table+` t`+absent, f.First, f.Last, pulled, days).Scan(&res.Missing); err != nil {
			return err
		}
		if !force && res.Missing > 100 && res.Missing*5 > active {
			return fmt.Errorf("%d dari %d baris yang sudah ada tidak muncul di berkas ini; tarikannya mungkin belum lengkap (pakai -paksa bila memang benar)", res.Missing, active)
		}

		var id int
		if err := tx.QueryRow(ctx, `INSERT INTO oss.berkas_masuk (jenis, nama_berkas, sidik_berkas, tanggal_tarik, periode_awal, periode_akhir, jumlah_baris)
			VALUES ($1, $2, $3, $4::date, $5::date, $6::date, $7) RETURNING id`,
			f.Table.Name, f.Name, f.Hash, pulled, f.First, f.Last, len(f.Rows)).Scan(&id); err != nil {
			return err
		}

		typed, err := typedColumns(ctx, tx, f)
		if err != nil {
			return err
		}
		var values, updates, old, fresh []string
		for i, column := range f.Columns {
			values = append(values, typed[i])
			if column != key {
				updates = append(updates, column+" = excluded."+column)
				old, fresh = append(old, "t."+column), append(fresh, typed[i])
			}
		}
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM masuk m JOIN `+table+` t USING (`+key+`)
			WHERE (`+strings.Join(old, ", ")+`) IS DISTINCT FROM (`+strings.Join(fresh, ", ")+`)
			AND `+notNewer("$1", "$2"), pulled, days).Scan(&res.Changed); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM masuk m WHERE NOT EXISTS (SELECT 1 FROM `+table+` t WHERE t.`+key+` = m.`+key+`)`).Scan(&res.New); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE `+table+` t SET hilang_di_berkas_id = $5`+absent, f.First, f.Last, pulled, days, id); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO `+table+` AS t (`+strings.Join(f.Columns, ", ")+`, berkas_id)
			SELECT `+strings.Join(values, ", ")+`, $1 FROM masuk m
			ON CONFLICT (`+key+`) DO UPDATE SET `+strings.Join(updates, ", ")+`, berkas_id = excluded.berkas_id, hilang_di_berkas_id = NULL
			WHERE `+notNewer("$2", "$3"), id, pulled, days); err != nil {
			return err
		}
		// Berkas lama yang dimuat belakangan: baris yang sudah tidak ada di tarikan lebih baru.
		tag, err = tx.Exec(ctx, `UPDATE `+table+` t SET hilang_di_berkas_id = b.id FROM (
				SELECT DISTINCT ON (periode_awal, periode_akhir) * FROM oss.berkas_masuk
				WHERE jenis = $2 AND (tanggal_tarik, periode_akhir - periode_awal) > ($3::date, $4::integer)
				ORDER BY periode_awal, periode_akhir, tanggal_tarik DESC, id DESC) b
			WHERE t.berkas_id = $1 AND t.`+date+` BETWEEN b.periode_awal AND b.periode_akhir`, id, f.Table.Name, pulled, days)
		if err != nil {
			return err
		}
		res.Missing += int(tag.RowsAffected())
		_, err = tx.Exec(ctx, `UPDATE oss.berkas_masuk SET baris_baru = $2, baris_berubah = $3, baris_hilang = $4 WHERE id = $1`,
			id, res.New, res.Changed, res.Missing)
		return err
	})
	return res, err
}

// typedColumns menyusun nullif(m.kolom, kosong)::tipe sesuai tipe kolom di tabel.
func typedColumns(ctx context.Context, tx pgx.Tx, f *ossFile) ([]string, error) {
	rows, err := tx.Query(ctx, `SELECT column_name, data_type FROM information_schema.columns WHERE table_schema = 'oss' AND table_name = $1`, f.Table.Name)
	if err != nil {
		return nil, err
	}
	types := map[string]string{}
	var name, kind string
	if _, err := pgx.ForEachRow(rows, []any{&name, &kind}, func() error { types[name] = kind; return nil }); err != nil {
		return nil, err
	}
	var out []string
	for _, column := range f.Columns {
		if types[column] == "" {
			return nil, fmt.Errorf("kolom %s belum ada di tabel oss.%s", column, f.Table.Name)
		}
		out = append(out, "nullif(m."+column+", '')::"+types[column])
	}
	return out, nil
}

/* ---------- Menyiapkan tabel ---------- */

func (s *store) ensureCombinedSchema(ctx context.Context) error {
	if err := s.ensureSchema(ctx); err != nil {
		return err
	}
	types, err := csv.NewReader(strings.NewReader(permitTypesCSV)).ReadAll()
	if err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, combinedSchemaSQL); err != nil {
			return err
		}
		for _, t := range types[1:] {
			order, err := strconv.Atoi(t[0])
			if err != nil {
				return err
			}
			// Yang sudah ada dibiarkan, karena mungkin sudah diubah petugas.
			if _, err := tx.Exec(ctx, `INSERT INTO public.jenis_perizinan (urutan, sektor, kategori_perizinan, jenis_perizinan, kbli, ket)
				VALUES ($1, $2, $3, $4, $5::text::text[], nullif($6, '')) ON CONFLICT DO NOTHING`,
				order, t[1], t[2], t[3], t[4], t[5]); err != nil {
				return err
			}
		}
		return nil
	})
}

/* ---------- Perintah ---------- */

func databaseCommand(ctx context.Context, args []string, out io.Writer) error {
	usage := errors.New("pakai: perizinan basisdata siapkan | muat [-tarik TANGGAL] [-paksa] berkas.xlsx ...")
	if len(args) == 0 {
		return usage
	}
	flags := flag.NewFlagSet(args[0], flag.ContinueOnError)
	pulled := flags.String("tarik", "", "tanggal tarik data (YYYY-MM-DD); bawaannya tanggal berkas disimpan")
	force := flags.Bool("paksa", false, "tetap muat walau banyak baris lama tidak muncul")
	remote := flags.Bool("izinkan-server", false, "izinkan database di luar komputer ini")
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}

	// Sengaja bukan DATABASE_URL, supaya tidak pernah mengenai database aplikasi yang sedang dipakai.
	dbURL := os.Getenv("BASISDATA_URL")
	config, err := pgxpool.ParseConfig(dbURL)
	if dbURL == "" || err != nil {
		return errors.New("BASISDATA_URL belum diisi dengan benar")
	}
	if ip := net.ParseIP(config.ConnConfig.Host); !*remote && config.ConnConfig.Host != "localhost" && !ip.IsLoopback() {
		return errors.New("BASISDATA_URL bukan database di komputer ini; tambahkan -izinkan-server bila memang disengaja")
	}
	st, err := openStore(ctx, dbURL)
	if err != nil {
		return err
	}
	defer st.pool.Close()

	switch {
	case args[0] == "siapkan" && flags.NArg() == 0:
		if err := st.ensureCombinedSchema(ctx); err != nil {
			return err
		}
		fmt.Fprintln(out, "Tabel siap.")
		return nil
	case args[0] == "muat" && flags.NArg() > 0:
		return loadFiles(ctx, st.pool, flags.Args(), *pulled, *force, out)
	}
	return usage
}

// loadFiles membaca beberapa berkas sekaligus, tetapi memuatnya sesuai urutan.
func loadFiles(ctx context.Context, pool *pgxpool.Pool, paths []string, pulled string, force bool, out io.Writer) error {
	var date time.Time
	if pulled != "" {
		var err error
		if date, err = time.Parse(time.DateOnly, pulled); err != nil {
			return errors.New("-tarik harus berbentuk YYYY-MM-DD")
		}
	}
	type parsed struct {
		file *ossFile
		err  error
	}
	const readers = 3 // berkas besar memakan memori
	slots, results := make(chan struct{}, readers), make([]chan parsed, len(paths))
	for i := range paths {
		results[i] = make(chan parsed, 1)
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		for i, path := range paths {
			select {
			case slots <- struct{}{}:
			case <-ctx.Done():
				return
			}
			go func() {
				file, err := readOSS(path)
				results[i] <- parsed{file, err}
			}()
		}
	}()
	for i, path := range paths {
		p := <-results[i]
		if p.err != nil {
			return fmt.Errorf("%s: %w", path, p.err)
		}
		if !date.IsZero() {
			p.file.Pulled = date
		}
		res, err := loadOSS(ctx, pool, p.file, force)
		<-slots
		if err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		if res.AlreadyLoaded {
			fmt.Fprintf(out, "%-7s %s: sudah pernah dimuat, dilewati\n", p.file.Table.Name, p.file.Name)
			continue
		}
		fmt.Fprintf(out, "%-7s %s (tarik %s, %s s.d. %s): %d baris, %d baru, %d berubah, %d tidak muncul lagi, %d ganda, %d tanpa kunci\n",
			p.file.Table.Name, p.file.Name, p.file.Pulled.Format(time.DateOnly), p.file.First, p.file.Last,
			len(p.file.Rows), res.New, res.Changed, res.Missing, res.Duplicate, p.file.Skipped)
		for _, warning := range p.file.Warnings {
			fmt.Fprintf(out, "        PERINGATAN: %s\n", warning)
		}
	}
	return nil
}
