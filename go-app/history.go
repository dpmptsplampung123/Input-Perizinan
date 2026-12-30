// Riwayat perubahan dan sampah: siapa mengubah apa dan kapan, dan data yang
// dihapus masih bisa dikembalikan.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
)

// Tabel tambahan versi Go. Aplikasi Streamlit tidak membacanya, dan tabel lama
// tidak diubah. RLS dinyalakan supaya tabel ini tidak terbuka lewat API Supabase;
// aplikasi memakai pemilik tabel, yang tidak terkena RLS.
var historySchemaSQL = []string{
	`CREATE TABLE IF NOT EXISTS perizinan_riwayat (
		id BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
		perizinan_id INTEGER NOT NULL,
		aksi TEXT NOT NULL,
		oleh TEXT NOT NULL DEFAULT '',
		pada TIMESTAMPTZ NOT NULL DEFAULT now(),
		perubahan JSONB NOT NULL DEFAULT '{}'
	)`,
	`CREATE INDEX IF NOT EXISTS perizinan_riwayat_perizinan_idx ON perizinan_riwayat (perizinan_id, id DESC)`,
	`ALTER TABLE perizinan_riwayat ENABLE ROW LEVEL SECURITY`,
	`CREATE TABLE IF NOT EXISTS perizinan_terhapus (
		id INTEGER PRIMARY KEY,
		data JSONB NOT NULL,
		dihapus_oleh TEXT NOT NULL DEFAULT '',
		dihapus_pada TIMESTAMPTZ NOT NULL DEFAULT now()
	)`,
	`ALTER TABLE perizinan_terhapus ENABLE ROW LEVEL SECURITY`,
	`CREATE TABLE IF NOT EXISTS percobaan_login (
		kunci TEXT NOT NULL,
		pada TIMESTAMPTZ NOT NULL DEFAULT now()
	)`,
	`CREATE INDEX IF NOT EXISTS percobaan_login_kunci_idx ON percobaan_login (kunci, pada)`,
	`ALTER TABLE percobaan_login ENABLE ROW LEVEL SECURITY`,
}

/* ---------- Sampah ---------- */

// deletePermits memindahkan data ke tabel sampah dalam satu perintah, jadi tidak
// mungkin terhapus tanpa tersalin.
func (s *store) deletePermits(ctx context.Context, ids []int32, username string) (n int64, err error) {
	err = s.pool.QueryRow(ctx, `
		WITH hapus AS (
			DELETE FROM perizinan WHERE id = ANY($1::int[]) RETURNING *
		), simpan AS (
			INSERT INTO perizinan_terhapus (id, data, dihapus_oleh)
			SELECT hapus.id, to_jsonb(hapus), $2::text FROM hapus
			ON CONFLICT (id) DO UPDATE
				SET data = EXCLUDED.data, dihapus_oleh = EXCLUDED.dihapus_oleh, dihapus_pada = now()
			RETURNING id
		), catat AS (
			INSERT INTO perizinan_riwayat (perizinan_id, aksi, oleh)
			SELECT id, 'hapus', $2::text FROM simpan
		)
		SELECT count(*) FROM simpan`, ids, username).Scan(&n)
	if err == nil {
		s.dataChanged()
	}
	return n, err
}

// restorePermits mengembalikan data dengan ID dan catatan waktu semula.
func (s *store) restorePermits(ctx context.Context, ids []int32, username string) (n int64, err error) {
	err = s.pool.QueryRow(ctx, `
		WITH ambil AS (
			DELETE FROM perizinan_terhapus WHERE id = ANY($1::int[]) RETURNING data
		), kembali AS (
			INSERT INTO perizinan
			SELECT isi.* FROM ambil, jsonb_populate_record(NULL::perizinan, ambil.data) AS isi
			RETURNING id
		), catat AS (
			INSERT INTO perizinan_riwayat (perizinan_id, aksi, oleh)
			SELECT id, 'pulihkan', $2::text FROM kembali
		)
		SELECT count(*) FROM kembali`, ids, username).Scan(&n)
	if err == nil {
		s.dataChanged()
	}
	return n, err
}

func (s *store) purgePermits(ctx context.Context, ids []int32) (int64, error) {
	tag, err := s.pool.Exec(ctx, `DELETE FROM perizinan_terhapus WHERE id = ANY($1::int[])`, ids)
	return tag.RowsAffected(), err
}

type trashRow struct {
	ID                                 int
	Nama, NIB, Sektor, NomorIzin, Oleh string
	Pada                               time.Time
}

func (s *store) trashCount(ctx context.Context) (n int, err error) {
	err = s.pool.QueryRow(ctx, `SELECT count(*) FROM perizinan_terhapus`).Scan(&n)
	return n, err
}

func (s *store) trash(ctx context.Context, limit, offset int) ([]trashRow, error) {
	rows, err := s.pool.Query(ctx, `SELECT id, coalesce(data->>'nama_pengguna_layanan', ''), coalesce(data->>'nib', ''),
			coalesce(data->>'sektor', ''), coalesce(data->>'nomor_izin', ''), dihapus_oleh, dihapus_pada
		FROM perizinan_terhapus ORDER BY dihapus_pada DESC, id DESC LIMIT $1 OFFSET $2`, limit, offset)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[trashRow])
}

type trashView struct {
	Page
	Rows  []trashRow
	Pager pager
}

func (s *server) trashPage(w http.ResponseWriter, r *http.Request) {
	total, err := s.store.trashCount(r.Context())
	view := trashView{Page: newPage(r, "Sampah", "sampah"), Pager: paginate(r, total)}
	if err == nil {
		view.Rows, err = s.store.trash(r.Context(), pageSize, (view.Pager.Current-1)*pageSize)
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.render(w, http.StatusOK, "trash.html", view)
}

func formIDs(w http.ResponseWriter, r *http.Request) (ids []int32, ok bool) {
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Permintaan tidak bisa dibaca.", http.StatusBadRequest)
		return nil, false
	}
	for _, raw := range r.PostForm["id"] {
		if id, err := strconv.ParseInt(raw, 10, 32); err == nil {
			ids = append(ids, int32(id))
		}
	}
	return ids, true
}

func trashRedirect(w http.ResponseWriter, r *http.Request, key, value string) {
	http.Redirect(w, r, "/sampah?"+url.Values{key: {value}}.Encode(), http.StatusSeeOther)
}

func (s *server) restorePermits(w http.ResponseWriter, r *http.Request) {
	ids, ok := formIDs(w, r)
	if !ok {
		return
	}
	if len(ids) == 0 {
		trashRedirect(w, r, "galat", "pilih-data")
		return
	}
	n, err := s.store.restorePermits(r.Context(), ids, currentUser(r).Username)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	log.Printf("%s mengembalikan %d data: %v", currentUser(r).Username, n, ids)
	trashRedirect(w, r, "pesan", "dipulihkan")
}

func (s *server) purgePermits(w http.ResponseWriter, r *http.Request) {
	ids, ok := formIDs(w, r)
	if !ok {
		return
	}
	if len(ids) == 0 {
		trashRedirect(w, r, "galat", "pilih-data")
		return
	}
	n, err := s.store.purgePermits(r.Context(), ids)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	log.Printf("%s menghapus permanen %d data: %v", currentUser(r).Username, n, ids)
	trashRedirect(w, r, "pesan", "dihapus-permanen")
}

/* ---------- Riwayat ---------- */

type fieldChange struct {
	Label, Before, After string
}

type event struct {
	PermitID int
	Nama     string
	Exists   bool // datanya masih ada di tabel
	Aksi     string
	Oleh     string
	Pada     time.Time
	Changes  []fieldChange
}

func (e event) Verb() string {
	switch e.Aksi {
	case "hapus":
		return "Dihapus"
	case "pulihkan":
		return "Dikembalikan"
	}
	return "Diubah"
}

// changeList mengurutkan perubahan menurut urutan kolom di tabel data.
func changeList(raw []byte) []fieldChange {
	var changed map[string][2]*string
	if json.Unmarshal(raw, &changed) != nil {
		return nil
	}
	text := func(c column, value *string) string {
		if value == nil || *value == "" {
			return "(kosong)"
		}
		if c.Kind == "date" || c.Kind == "masa" {
			return shortDate(*value)
		}
		return *value
	}
	var out []fieldChange
	for _, c := range fullColumns {
		if pair, ok := changed[c.Key]; ok {
			out = append(out, fieldChange{c.Label, text(c, pair[0]), text(c, pair[1])})
		}
	}
	return out
}

// events mengambil riwayat terbaru lebih dulu. permitID 0 berarti semua data.
func (s *store) events(ctx context.Context, permitID, limit, offset int) ([]event, error) {
	rows, err := s.pool.Query(ctx, `SELECT r.perizinan_id,
			coalesce(p.nama_pengguna_layanan, t.data->>'nama_pengguna_layanan', ''), p.id IS NOT NULL,
			r.aksi, r.oleh, r.pada, r.perubahan
		FROM perizinan_riwayat r
		LEFT JOIN perizinan p ON p.id = r.perizinan_id
		LEFT JOIN perizinan_terhapus t ON t.id = r.perizinan_id
		WHERE $1::int = 0 OR r.perizinan_id = $1::int
		ORDER BY r.id DESC LIMIT $2 OFFSET $3`, permitID, limit, offset)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (e event, err error) {
		var raw []byte
		err = row.Scan(&e.PermitID, &e.Nama, &e.Exists, &e.Aksi, &e.Oleh, &e.Pada, &raw)
		e.Changes = changeList(raw)
		return e, err
	})
}

type historyView struct {
	Page
	Events []event
	Pager  pager
}

func (s *server) historyPage(w http.ResponseWriter, r *http.Request) {
	var total int
	err := s.store.pool.QueryRow(r.Context(), `SELECT count(*) FROM perizinan_riwayat`).Scan(&total)
	view := historyView{Page: newPage(r, "Riwayat perubahan", "riwayat"), Pager: paginate(r, total)}
	if err == nil {
		view.Events, err = s.store.events(r.Context(), 0, pageSize, (view.Pager.Current-1)*pageSize)
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.render(w, http.StatusOK, "history.html", view)
}

/* ---------- Data serupa ---------- */

type similarPermit struct {
	ID     int    `json:"id"`
	Nama   string `json:"nama"`
	Alasan string `json:"alasan"`
}

// similar mencari data lain dengan nomor izin atau nomor permohonan yang sama.
// Isian tanpa angka (misalnya "-") diabaikan karena bukan nomor sungguhan.
func (s *store) similar(ctx context.Context, id int, permitNumber, requestNumber string) ([]similarPermit, error) {
	rows, err := s.pool.Query(ctx, `SELECT id, coalesce(nama_pengguna_layanan, ''),
			CASE WHEN $2::text ~ '[0-9]' AND lower(btrim(nomor_izin)) = lower(btrim($2::text))
				THEN 'nomor izin' ELSE 'nomor permohonan' END
		FROM perizinan
		WHERE id <> $1::int AND (
			$2::text ~ '[0-9]' AND lower(btrim(nomor_izin)) = lower(btrim($2::text)) OR
			$3::text ~ '[0-9]' AND lower(btrim(nomor_permohonan)) = lower(btrim($3::text)))
		ORDER BY id DESC LIMIT 3`, id, permitNumber, requestNumber)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[similarPermit])
}

func (s *server) similarPermits(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	id, _ := strconv.Atoi(q.Get("id"))
	found, err := s.store.similar(r.Context(), id, q.Get("nomor_izin"), q.Get("nomor_permohonan"))
	if err != nil {
		log.Printf("data serupa: %v", err)
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "Pemeriksaan data serupa gagal."})
		return
	}
	if found == nil {
		found = []similarPermit{}
	}
	writeJSON(w, http.StatusOK, found)
}

/* ---------- Salin dan perpanjang ---------- */

// copiedPermit menyiapkan input baru dari data yang sudah ada. Nomor dan tanggal
// selalu milik izin lama, jadi dikosongkan.
func copiedPermit(p permit, renewal bool) permit {
	old := p.NomorIzin
	p.NomorPermohonan, p.TanggalPermohonan, p.NomorPermohonanRekom, p.NomorRekom = "", "", "", ""
	p.NomorIzin, p.TanggalIzin, p.MasaBerlaku = "", "", ""
	if renewal {
		p.JenisPermohonan = "Perpanjangan"
		p.Keterangan = ""
		if old != "" {
			p.Keterangan = "Perpanjangan dari izin nomor " + old
		}
	}
	return p
}

// prefill membaca /?salin=ID atau /?perpanjang=ID.
func (s *server) prefill(r *http.Request, view *formView) error {
	q := r.URL.Query()
	renewal := q.Has("perpanjang")
	raw := q.Get("salin")
	if renewal {
		raw = q.Get("perpanjang")
	}
	id, err := strconv.ParseInt(raw, 10, 32)
	if err != nil || id <= 0 {
		return nil
	}
	rec, err := s.store.permitByID(r.Context(), int(id))
	if errors.Is(err, pgx.ErrNoRows) {
		view.Error = "Data yang mau disalin sudah tidak ada."
		return nil
	}
	if err != nil {
		return err
	}
	body, _ := json.Marshal(copiedPermit(rec.permit, renewal))
	view.Record = string(body)
	view.Copied = "Disalin dari " + rec.Nama + " (ID " + strconv.Itoa(rec.ID) + "). Nomor dan tanggal dikosongkan."
	if renewal {
		view.Title = "Perpanjang izin"
		view.Copied = "Perpanjangan untuk " + rec.Nama + " (ID " + strconv.Itoa(rec.ID) + "). Tinggal isi nomor dan tanggal yang baru."
	}
	return nil
}
