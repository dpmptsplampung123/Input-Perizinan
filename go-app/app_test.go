package main

import (
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"
)

func TestSessionRoundTrip(t *testing.T) {
	s := sessions{secret: []byte("rahasia-uji-rahasia-uji-rahasia-uji")}
	now := time.Now()
	want := user{ID: 7, Username: "budi", Name: "Budi", Role: "petugas"}
	token := s.encode(want, now)

	if got, ok := s.decode(token, now); !ok || got != want {
		t.Fatalf("decode = %+v, %v", got, ok)
	}
	if _, ok := s.decode(token+"x", now); ok {
		t.Fatal("tanda tangan yang diubah harus ditolak")
	}
	if _, ok := s.decode(token, now.Add(sessionTTL+time.Second)); ok {
		t.Fatal("sesi kedaluwarsa harus ditolak")
	}
	if _, ok := (sessions{secret: []byte("kunci-lain")}).decode(token, now); ok {
		t.Fatal("kunci lain harus ditolak")
	}
}

// Akun lama dibuat oleh bcrypt Python (awalan $2b$) dan harus tetap bisa masuk.
func TestPythonPasswordHash(t *testing.T) {
	hash := []byte("$2b$04$LC8oJ8JwL4Vra26XkP7K0OIGTZ6NKYwEPbkENtZnnfhg3BZ/jtXmm")
	if err := bcrypt.CompareHashAndPassword(hash, []byte("uji-lokal-123")); err != nil {
		t.Fatal(err)
	}
}

func TestPermitNormalize(t *testing.T) {
	sektor := []string{"DINAS A"}
	valid := permit{Sektor: "DINAS A", Kategori: "Perizinan", Nama: "  PT Uji  ", RencanaInvestasi: "Rp 1.500.000"}

	p := valid
	if msg := p.normalize(sektor, nil); msg != "" {
		t.Fatalf("data sah ditolak: %s", msg)
	}
	if p.Nama != "PT Uji" || p.RencanaInvestasi != "1500000" {
		t.Fatalf("tidak dirapikan: %q %q", p.Nama, p.RencanaInvestasi)
	}

	// Tanggal cepat dirapikan menjadi bentuk baku.
	p = valid
	p.TanggalPermohonan, p.TanggalIzin, p.MasaBerlaku = "17082026", "31/12/2026", "31-12-2031"
	if msg := p.normalize(sektor, nil); msg != "" || p.TanggalPermohonan != "2026-08-17" ||
		p.TanggalIzin != "2026-12-31" || p.MasaBerlaku != "2031-12-31" {
		t.Errorf("tanggal cepat: %q %q %q %q", msg, p.TanggalPermohonan, p.TanggalIzin, p.MasaBerlaku)
	}

	for name, change := range map[string]func(*permit){
		"sektor asing":     func(p *permit) { p.Sektor = "DINAS B" },
		"tanpa kategori":   func(p *permit) { p.Kategori = "" },
		"tanpa nama":       func(p *permit) { p.Nama = "   " },
		"dokumen salah":    func(p *permit) { p.JenisDokumen = "Laporan" },
		"tanggal rusak":    func(p *permit) { p.TanggalIzin = "31/02/2026" },
		"risiko tak sah":   func(p *permit) { p.Resiko = "SEDANG" },
		"permohonan asing": func(p *permit) { p.JenisPermohonan = "Lain" },
	} {
		p := valid
		change(&p)
		if p.normalize(sektor, nil) == "" {
			t.Errorf("%s: seharusnya ditolak", name)
		}
	}
}

// Saat mengedit, nilai lama yang tidak baku tidak boleh menghalangi perbaikan
// kolom lain, tetapi nilai baru tetap diperiksa.
func TestPermitNormalizeEdit(t *testing.T) {
	sektor := []string{"DINAS A"}
	old := permit{Sektor: "DINAS LAMA", Kategori: "Perizinan", Nama: "PT Uji", Resiko: "Sedang", TanggalIzin: "31 Desember"}

	p := old
	p.Alamat = "Jalan Baru"
	if msg := p.normalize(sektor, &old); msg != "" {
		t.Fatalf("data lama ditolak: %s", msg)
	}
	p.Resiko = "Tidak ada"
	if p.normalize(sektor, &old) == "" {
		t.Error("nilai baru yang tidak dikenal harus ditolak")
	}
}

func TestDatabaseConfig(t *testing.T) {
	cfg, err := databaseConfig("postgresql://u:p@aws-0-ap-southeast-1.pooler.supabase.com:6543/postgres?pgbouncer=true")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ConnConfig.TLSConfig == nil {
		t.Error("Supabase harus memakai TLS")
	}
	if _, ok := cfg.ConnConfig.RuntimeParams["pgbouncer"]; ok {
		t.Error("parameter pgbouncer harus dibuang")
	}
}
