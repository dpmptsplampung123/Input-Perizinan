// Kolom tabel data mode "semua kolom": sama dengan 31 kolom di aplikasi lama,
// dan sel-selnya bisa diubah langsung.
package main

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type column struct {
	Key   string // nama kolom database; juga nama bidang untuk PATCH
	Label string
	Kind  string // "text", "select", "date", "masa", "number"; kosong berarti hanya dibaca
	Value func(record) string
	Show  func(record) string
}

func (c column) Display(r record) string {
	if c.Show != nil {
		return c.Show(r)
	}
	if v := c.Value(r); v != "" {
		return v
	}
	return "-"
}

func stamp(t *time.Time) string {
	if t == nil {
		return "-"
	}
	return t.In(wib).Format("02/01/2006 15:04")
}

func text(key, label string, get func(*permit) *string) column {
	return column{Key: key, Label: label, Kind: "text", Value: func(r record) string {
		p := r.permit
		return *get(&p)
	}}
}

var fullColumns = []column{
	{Key: "id", Label: "ID", Value: func(r record) string { return strconv.Itoa(r.ID) }},
	{Key: "sektor", Label: "Sektor", Kind: "select", Value: func(r record) string { return r.Sektor }},
	{Key: "kategori_perizinan", Label: "Kategori", Kind: "select", Value: func(r record) string { return r.Kategori }},
	text("nama_pengguna_layanan", "Nama pengguna", func(p *permit) *string { return &p.Nama }),
	text("nib", "NIB", func(p *permit) *string { return &p.NIB }),
	text("alamat", "Alamat", func(p *permit) *string { return &p.Alamat }),
	text("pemilik_pengurus", "Pemilik/pengurus", func(p *permit) *string { return &p.Pemilik }),
	text("lokasi_usaha", "Lokasi usaha", func(p *permit) *string { return &p.LokasiUsaha }),
	text("luas_lahan_usaha", "Luas lahan", func(p *permit) *string { return &p.LuasLahan }),
	text("kbli", "KBLI", func(p *permit) *string { return &p.KBLI }),
	text("jenis_usaha", "Jenis usaha", func(p *permit) *string { return &p.JenisUsaha }),
	{Key: "resiko", Label: "Risiko", Kind: "select", Value: func(r record) string { return r.Resiko }},
	text("kapasitas", "Kapasitas", func(p *permit) *string { return &p.Kapasitas }),
	{Key: "rencana_investasi", Label: "Rencana investasi", Kind: "number", Value: func(r record) string { return r.RencanaInvestasi }},
	{Key: "jenis_permohonan", Label: "Jenis permohonan", Kind: "select", Value: func(r record) string { return r.JenisPermohonan }},
	text("nomor_permohonan", "No. permohonan", func(p *permit) *string { return &p.NomorPermohonan }),
	{Key: "tanggal_permohonan", Label: "Tgl. permohonan", Kind: "date", Value: func(r record) string { return r.TanggalPermohonan },
		Show: func(r record) string { return shortDate(r.TanggalPermohonan) }},
	text("nomor_tanggal_permohonan_rekomendasi", "No. & tgl. permohonan rekom", func(p *permit) *string { return &p.NomorPermohonanRekom }),
	text("nomor_tanggal_rekomendasi", "No. & tgl. rekomendasi", func(p *permit) *string { return &p.NomorRekom }),
	text("nomor_izin", "No. izin", func(p *permit) *string { return &p.NomorIzin }),
	{Key: "tanggal_izin", Label: "Tgl. izin", Kind: "date", Value: func(r record) string { return r.TanggalIzin },
		Show: func(r record) string { return shortDate(r.TanggalIzin) }},
	{Key: "masa_berlaku", Label: "Masa berlaku", Kind: "masa", Value: func(r record) string { return r.MasaBerlaku },
		Show: func(r record) string { return shortDate(r.MasaBerlaku) }},
	text("npwp", "NPWP", func(p *permit) *string { return &p.NPWP }),
	text("telepon", "Telepon", func(p *permit) *string { return &p.Telepon }),
	text("email", "Email", func(p *permit) *string { return &p.Email }),
	text("keterangan", "Keterangan", func(p *permit) *string { return &p.Keterangan }),
	{Key: "jenis_dokumen", Label: "Jenis dokumen", Kind: "select", Value: func(r record) string { return r.JenisDokumen }},
	{Key: "created_by", Label: "Dibuat oleh", Value: func(r record) string { return r.CreatedBy }},
	{Key: "updated_by", Label: "Diubah oleh", Value: func(r record) string { return r.UpdatedBy }},
	{Key: "created_at", Label: "Dibuat pada", Value: func(r record) string { return stamp(r.CreatedAt) }},
	{Key: "updated_at", Label: "Diubah pada", Value: func(r record) string { return stamp(r.UpdatedAt) }},
}

// field mengembalikan penunjuk ke isian permit menurut nama kolomnya.
func (p *permit) field(key string) *string {
	switch key {
	case "sektor":
		return &p.Sektor
	case "kategori_perizinan":
		return &p.Kategori
	case "nama_pengguna_layanan":
		return &p.Nama
	case "nib":
		return &p.NIB
	case "alamat":
		return &p.Alamat
	case "pemilik_pengurus":
		return &p.Pemilik
	case "lokasi_usaha":
		return &p.LokasiUsaha
	case "luas_lahan_usaha":
		return &p.LuasLahan
	case "kbli":
		return &p.KBLI
	case "jenis_usaha":
		return &p.JenisUsaha
	case "resiko":
		return &p.Resiko
	case "kapasitas":
		return &p.Kapasitas
	case "jenis_permohonan":
		return &p.JenisPermohonan
	case "nomor_permohonan":
		return &p.NomorPermohonan
	case "tanggal_permohonan":
		return &p.TanggalPermohonan
	case "nomor_tanggal_permohonan_rekomendasi":
		return &p.NomorPermohonanRekom
	case "nomor_tanggal_rekomendasi":
		return &p.NomorRekom
	case "nomor_izin":
		return &p.NomorIzin
	case "tanggal_izin":
		return &p.TanggalIzin
	case "masa_berlaku":
		return &p.MasaBerlaku
	case "npwp":
		return &p.NPWP
	case "telepon":
		return &p.Telepon
	case "email":
		return &p.Email
	case "keterangan":
		return &p.Keterangan
	case "jenis_dokumen":
		return &p.JenisDokumen
	case "rencana_investasi":
		return &p.RencanaInvestasi
	}
	return nil
}

var (
	slashDate  = regexp.MustCompile(`^(\d{1,2})[/.\-](\d{1,2})[/.\-](\d{4})$`)
	packedDate = regexp.MustCompile(`^(\d{2})(\d{2})(\d{4})$`)
)

// lenientDate menerima 17/08/2026, 17-8-2026, atau 17082026 dan mengembalikan
// 2026-08-17. Isian lain dikembalikan apa adanya.
func lenientDate(value string) string {
	value = strings.TrimSpace(value)
	m := slashDate.FindStringSubmatch(value)
	if m == nil {
		m = packedDate.FindStringSubmatch(value)
	}
	if m != nil {
		day, _ := strconv.Atoi(m[1])
		month, _ := strconv.Atoi(m[2])
		year, _ := strconv.Atoi(m[3])
		if iso := pad(year, 4) + "-" + pad(month, 2) + "-" + pad(day, 2); validDate(iso) {
			return iso
		}
	}
	return value
}

// editOptions adalah pilihan untuk sel berjenis select, dibaca oleh table.js.
func editOptions(sektor []string) string {
	body, _ := json.Marshal(map[string]any{
		"sektor":             sektor,
		"kategori_perizinan": categories,
		"resiko":             riskLevels,
		"jenis_permohonan":   requestTypes,
		"jenis_dokumen":      documents,
		"lifetime":           lifetimeLabel,
	})
	return string(body)
}

type patchRequest struct {
	Field string `json:"field"`
	Value string `json:"value"`
}

type patchResult struct {
	Value     string `json:"value"`   // nilai tersimpan
	Display   string `json:"display"` // tampilan di sel
	UpdatedBy string `json:"updated_by"`
	UpdatedAt string `json:"updated_at"`
}

func cleanField(kind, value string) string {
	value = strings.TrimSpace(value)
	switch kind {
	case "date", "masa":
		return lenientDate(value)
	}
	return value
}
