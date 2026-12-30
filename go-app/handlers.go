// Halaman form (input dan edit) serta API yang dipakainya.
package main

import (
	"compress/gzip"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

const lifetimeLabel = "Selama Pelaku Usaha Menjalankan Kegiatan Usaha"

var (
	riskLevels   = []string{"RENDAH", "MENENGAH RENDAH", "MENENGAH TINGGI", "TINGGI", "UMKU"}
	requestTypes = []string{"Baru", "Perpanjangan", "Perubahan"}
	categories   = []string{"Perizinan", "Perizinan Berusaha", "Non-Perizinan"}
	documents    = map[string][]string{
		"Perizinan":          {"Izin", "Persetujuan"},
		"Perizinan Berusaha": {"UMKU", "Sertifikat Standar", "Izin"},
		"Non-Perizinan":      {"Surat Keterangan", "Laporan", "Rekomendasi"},
	}
)

type permit struct {
	Sektor               string `json:"sektor"`
	Kategori             string `json:"kategori_perizinan"`
	Nama                 string `json:"nama_pengguna_layanan"`
	NIB                  string `json:"nib"`
	Alamat               string `json:"alamat"`
	Pemilik              string `json:"pemilik_pengurus"`
	LokasiUsaha          string `json:"lokasi_usaha"`
	LuasLahan            string `json:"luas_lahan_usaha"`
	KBLI                 string `json:"kbli"`
	JenisUsaha           string `json:"jenis_usaha"`
	Resiko               string `json:"resiko"`
	Kapasitas            string `json:"kapasitas"`
	JenisPermohonan      string `json:"jenis_permohonan"`
	NomorPermohonan      string `json:"nomor_permohonan"`
	TanggalPermohonan    string `json:"tanggal_permohonan"`
	NomorPermohonanRekom string `json:"nomor_tanggal_permohonan_rekomendasi"`
	NomorRekom           string `json:"nomor_tanggal_rekomendasi"`
	NomorIzin            string `json:"nomor_izin"`
	TanggalIzin          string `json:"tanggal_izin"`
	MasaBerlaku          string `json:"masa_berlaku"`
	NPWP                 string `json:"npwp"`
	Telepon              string `json:"telepon"`
	Email                string `json:"email"`
	Keterangan           string `json:"keterangan"`
	JenisDokumen         string `json:"jenis_dokumen"`
	RencanaInvestasi     string `json:"rencana_investasi"`
}

func digitsOnly(value string) string {
	return strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, value)
}

func validDate(value string) bool {
	if value == "" {
		return true
	}
	_, err := time.Parse(time.DateOnly, value)
	return err == nil
}

func optionalOneOf(value string, allowed []string) bool {
	return value == "" || slices.Contains(allowed, value)
}

// normalize merapikan isian dan mengembalikan pesan kesalahan untuk petugas,
// atau string kosong bila data boleh disimpan. old adalah isi tersimpan saat
// mengedit: nilai lama yang tidak diubah tetap diterima, supaya data hasil
// import atau versi sebelumnya masih bisa diperbaiki.
func (p *permit) normalize(sektor []string, old *permit) string {
	p.Nama = strings.TrimSpace(p.Nama)
	p.RencanaInvestasi = digitsOnly(p.RencanaInvestasi)
	p.TanggalPermohonan, p.TanggalIzin, p.MasaBerlaku =
		lenientDate(p.TanggalPermohonan), lenientDate(p.TanggalIzin), lenientDate(p.MasaBerlaku)
	if old == nil {
		old = &permit{}
	}
	kept := func(value, previous string) bool { return previous != "" && value == previous }

	switch {
	case !slices.Contains(sektor, p.Sektor) && !kept(p.Sektor, old.Sektor):
		return "Sektor harus dipilih."
	case !slices.Contains(categories, p.Kategori) && !kept(p.Kategori, old.Kategori):
		return "Kategori perizinan harus dipilih."
	case p.Nama == "":
		return "Nama pengguna layanan harus diisi."
	case !optionalOneOf(p.Resiko, riskLevels) && !kept(p.Resiko, old.Resiko):
		return "Pilihan risiko tidak dikenal."
	case !optionalOneOf(p.JenisPermohonan, requestTypes) && !kept(p.JenisPermohonan, old.JenisPermohonan):
		return "Pilihan jenis permohonan tidak dikenal."
	case !optionalOneOf(p.JenisDokumen, documents[p.Kategori]) && !kept(p.JenisDokumen, old.JenisDokumen):
		return "Jenis dokumen tidak sesuai dengan kategori."
	case !validDate(p.TanggalPermohonan) && !kept(p.TanggalPermohonan, old.TanggalPermohonan):
		return "Tanggal permohonan tidak valid."
	case !validDate(p.TanggalIzin) && !kept(p.TanggalIzin, old.TanggalIzin):
		return "Tanggal izin tidak valid."
	}
	return ""
}

type formView struct {
	Page
	ID            int // 0 untuk input baru
	Record        string
	Version       string // penanda isi saat form edit dibuka
	Copied        string // keterangan bila isian disalin dari data lain
	Audit         string
	Events        []event
	Sektor        []string
	RiskLevels    []string
	RequestTypes  []string
	Categories    []string
	Documents     string
	LifetimeLabel string
	Validity      []int // pilihan cepat masa berlaku, dalam tahun
}

func (s *server) formView(r *http.Request, title, active string) formView {
	docs, _ := json.Marshal(documents)
	return formView{
		Page:          newPage(r, title, active),
		Sektor:        s.sektor,
		RiskLevels:    riskLevels,
		RequestTypes:  requestTypes,
		Categories:    categories,
		Documents:     string(docs),
		LifetimeLabel: lifetimeLabel,
		Validity:      []int{1, 2, 3, 5, 10},
	}
}

func (s *server) inputPage(w http.ResponseWriter, r *http.Request) {
	view := s.formView(r, "Input pendaftaran", "input")
	if err := s.prefill(r, &view); err != nil {
		s.fail(w, r, err)
		return
	}
	s.render(w, http.StatusOK, "form.html", view)
}

func pathID(r *http.Request) (int, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 32)
	return int(id), err == nil && id > 0
}

func (s *server) editPage(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	rec, err := s.store.permitByID(r.Context(), id)
	if errors.Is(err, pgx.ErrNoRows) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	view := s.formView(r, "Ubah data", "data")
	view.ID = rec.ID
	body, _ := json.Marshal(rec.permit)
	view.Record = string(body)
	view.Version = rec.version()
	view.Audit = auditLine(rec)
	if view.Events, err = s.store.events(r.Context(), id, 50, 0); err != nil {
		s.fail(w, r, err)
		return
	}
	s.render(w, http.StatusOK, "form.html", view)
}

func auditLine(r record) string {
	line := func(verb, by string, at *time.Time) string {
		if by == "" && at == nil {
			return ""
		}
		text := verb
		if by != "" {
			text += " oleh " + by
		}
		if at != nil {
			// Kolom timestamp disimpan dalam UTC oleh Supabase.
			text += " pada " + at.In(wib).Format("02/01/2006 15:04") + " WIB"
		}
		return text + ". "
	}
	return strings.TrimSpace(line("Dibuat", r.CreatedBy, r.CreatedAt) + line("Diubah", r.UpdatedBy, r.UpdatedAt))
}

func (s *server) suggestions(w http.ResponseWriter, r *http.Request) {
	data, err := s.store.suggestions(r.Context())
	if err != nil {
		log.Printf("saran: %v", err)
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "Saran tidak bisa dimuat."})
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if !strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
		json.NewEncoder(w).Encode(data)
		return
	}
	w.Header().Set("Content-Encoding", "gzip")
	gz := gzip.NewWriter(w)
	defer gz.Close()
	json.NewEncoder(gz).Encode(data)
}

func decodePermit(w http.ResponseWriter, r *http.Request) (p permit, ok bool) {
	body := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	if err := body.Decode(&p); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Data tidak bisa dibaca."})
		return p, false
	}
	return p, true
}

func saveFailed(w http.ResponseWriter, err error) {
	log.Printf("simpan: %v", err)
	writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "Data belum tersimpan. Coba lagi."})
}

func (s *server) createPermit(w http.ResponseWriter, r *http.Request) {
	p, ok := decodePermit(w, r)
	if !ok {
		return
	}
	if message := p.normalize(s.sektor, nil); message != "" {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": message})
		return
	}
	id, err := s.store.insertPermit(r.Context(), p, currentUser(r).Username)
	if err != nil {
		saveFailed(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]int{"id": id})
}

func (s *server) updatePermit(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "Data tidak ditemukan."})
		return
	}
	p, ok := decodePermit(w, r)
	if !ok {
		return
	}
	old, err := s.store.permitByID(r.Context(), id)
	if err == nil {
		if message := p.normalize(s.sektor, &old.permit); message != "" {
			writeJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": message})
			return
		}
		err = s.store.updatePermit(r.Context(), id, p, currentUser(r).Username, r.URL.Query().Get("versi"))
	}
	switch {
	case errors.Is(err, errChanged):
		by := old.UpdatedBy
		if by == "" {
			by = "orang lain"
		}
		writeJSON(w, http.StatusConflict, map[string]string{
			"error": "Data ini baru saja diubah oleh " + by + ", jadi belum disimpan supaya tidak saling menimpa. Buka ulang datanya di tab baru untuk membandingkan."})
	case errors.Is(err, pgx.ErrNoRows):
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "Data ini sudah dihapus."})
	case err != nil:
		saveFailed(w, err)
	default:
		writeJSON(w, http.StatusOK, map[string]int{"id": id})
	}
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(value)
}

// patchPermit mengubah satu isian dari tabel data tanpa membuka form.
func (s *server) patchPermit(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "Data tidak ditemukan."})
		return
	}
	var req patchRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Data tidak bisa dibaca."})
		return
	}
	i := slices.IndexFunc(fullColumns, func(c column) bool { return c.Key == req.Field && c.Kind != "" })
	if i < 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Kolom ini tidak bisa diubah."})
		return
	}
	col := fullColumns[i]

	old, err := s.store.permitByID(r.Context(), id)
	if errors.Is(err, pgx.ErrNoRows) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "Data ini sudah dihapus."})
		return
	}
	if err != nil {
		saveFailed(w, err)
		return
	}
	updated := old.permit
	target := updated.field(col.Key)
	*target = cleanField(col.Kind, req.Value)
	if message := updated.normalize(s.sektor, &old.permit); message != "" {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": message})
		return
	}

	user := currentUser(r).Username
	if err := s.store.updatePermit(r.Context(), id, updated, user, old.version()); err != nil {
		if errors.Is(err, errChanged) {
			writeJSON(w, http.StatusConflict, map[string]string{"error": "Data ini sedang disimpan orang lain. Coba sekali lagi."})
			return
		}
		if errors.Is(err, pgx.ErrNoRows) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "Data ini sudah dihapus."})
			return
		}
		saveFailed(w, err)
		return
	}
	now := time.Now()
	writeJSON(w, http.StatusOK, patchResult{
		Value:     *updated.field(col.Key),
		Display:   col.Display(record{ID: id, permit: updated}),
		UpdatedBy: user,
		UpdatedAt: stamp(&now),
	})
}
