// Hal-hal yang di aplikasi lama dikerjakan diam-diam oleh init_database,
// keep_alive.py, dan migrate_db.py: membuat tabel, membuat admin pertama,
// menjaga Supabase tetap aktif, dan merapikan masa berlaku lama.
package main

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base32"
	"log"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"golang.org/x/crypto/bcrypt"
)

/* ---------- Tabel ---------- */

// Sama dengan init_database di aplikasi lama. Semuanya IF NOT EXISTS, jadi
// aman dijalankan di database yang sudah terisi.
var schemaSQL = []string{
	`CREATE TABLE IF NOT EXISTS perizinan (
		id SERIAL PRIMARY KEY,
		sektor TEXT NOT NULL,
		kategori_perizinan TEXT NOT NULL,
		nama_pengguna_layanan TEXT,
		nib TEXT,
		alamat TEXT,
		pemilik_pengurus TEXT,
		lokasi_usaha TEXT,
		luas_lahan_usaha TEXT,
		kbli TEXT,
		jenis_usaha TEXT,
		resiko TEXT,
		kapasitas TEXT,
		jenis_permohonan TEXT,
		nomor_permohonan TEXT,
		tanggal_permohonan TEXT,
		nomor_tanggal_permohonan_rekomendasi TEXT,
		nomor_tanggal_rekomendasi TEXT,
		nomor_izin TEXT,
		tanggal_izin TEXT,
		masa_berlaku TEXT,
		npwp TEXT,
		telepon TEXT,
		email TEXT,
		keterangan TEXT,
		jenis_dokumen TEXT,
		rencana_investasi TEXT,
		created_by TEXT DEFAULT '',
		updated_by TEXT DEFAULT '',
		created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
		updated_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP
	)`,
	`ALTER TABLE perizinan ADD COLUMN IF NOT EXISTS rencana_investasi TEXT DEFAULT ''`,
	`ALTER TABLE perizinan ADD COLUMN IF NOT EXISTS created_by TEXT DEFAULT ''`,
	`ALTER TABLE perizinan ADD COLUMN IF NOT EXISTS updated_by TEXT DEFAULT ''`,
	`CREATE TABLE IF NOT EXISTS users (
		id SERIAL PRIMARY KEY,
		username TEXT UNIQUE NOT NULL,
		password_hash TEXT NOT NULL,
		nama_lengkap TEXT NOT NULL,
		role TEXT NOT NULL DEFAULT 'petugas',
		created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP
	)`,
}

// schemaReady memeriksa semua tabel dan kolom sekaligus, supaya instans yang baru
// menyala tidak mengirim belasan perintah untuk tabel yang sudah ada.
func (s *store) schemaReady(ctx context.Context) (ready bool, err error) {
	err = s.pool.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM information_schema.tables WHERE table_schema = current_schema()
			AND table_name IN ('perizinan', 'users', 'perizinan_riwayat', 'perizinan_terhapus', 'percobaan_login')) = 5
		AND (SELECT count(*) FROM information_schema.columns WHERE table_schema = current_schema()
			AND table_name = 'perizinan' AND column_name IN ('rencana_investasi', 'created_by', 'updated_by')) = 3`).Scan(&ready)
	return ready, err
}

func (s *store) ensureSchema(ctx context.Context) error {
	if ready, err := s.schemaReady(ctx); err != nil || ready {
		return err
	}
	// Satu transaksi: dua instans yang menyala bersamaan tidak meninggalkan tabel setengah jadi.
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(7421901)`); err != nil {
			return err
		}
		for _, statement := range slices.Concat(schemaSQL, historySchemaSQL) {
			if _, err := tx.Exec(ctx, statement); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *store) userCount(ctx context.Context) (n int, err error) {
	err = s.pool.QueryRow(ctx, `SELECT count(*) FROM users`).Scan(&n)
	return n, err
}

// createFirstAdmin hanya berhasil selagi tabel akun masih kosong.
func (s *store) createFirstAdmin(ctx context.Context, username, hash, name string) (bool, error) {
	tag, err := s.pool.Exec(ctx, `INSERT INTO users (username, password_hash, nama_lengkap, role)
		SELECT $1::text, $2::text, $3::text, 'admin' WHERE NOT EXISTS (SELECT 1 FROM users)`,
		username, hash, name)
	return err == nil && tag.RowsAffected() == 1, err
}

// newSetupCode membuat kode sekali pakai yang hanya muncul di log server,
// supaya orang lain tidak bisa mendaftar sebagai admin pertama.
func newSetupCode() string {
	raw := make([]byte, 8)
	rand.Read(raw)
	return base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(raw)[:10]
}

type setupView struct {
	Username, Name, Error string
}

func (s *server) setupAllowed(r *http.Request) bool {
	n, err := s.store.userCount(r.Context())
	return err == nil && n == 0 && s.setupCode != ""
}

func (s *server) setupPage(w http.ResponseWriter, r *http.Request) {
	if !s.setupAllowed(r) {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	s.render(w, http.StatusOK, "setup.html", setupView{})
}

func (s *server) setup(w http.ResponseWriter, r *http.Request) {
	if !s.setupAllowed(r) {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
	view := setupView{
		Username: strings.ToLower(strings.TrimSpace(r.PostFormValue("username"))),
		Name:     strings.TrimSpace(r.PostFormValue("nama")),
	}
	password := r.PostFormValue("password")
	code := strings.ToUpper(strings.TrimSpace(r.PostFormValue("kode")))

	switch {
	case subtle.ConstantTimeCompare([]byte(code), []byte(strings.ToUpper(s.setupCode))) != 1:
		view.Error = "Kode setup salah. Kodenya ada di log server saat aplikasi dinyalakan."
	case view.Name == "" || view.Username == "" || password == "":
		view.Error = errorMessages["kosong"]
	case !validUsername(view.Username):
		view.Error = errorMessages["username"]
	case passwordProblem(password) != "":
		view.Error = errorMessages[passwordProblem(password)]
	case password != r.PostFormValue("konfirmasi"):
		view.Error = errorMessages["beda"]
	}
	if view.Error != "" {
		s.render(w, http.StatusUnprocessableEntity, "setup.html", view)
		return
	}

	hash, err := bcrypt.GenerateFromPassword([]byte(password), passwordCost)
	created := false
	if err == nil {
		created, err = s.store.createFirstAdmin(r.Context(), view.Username, string(hash), view.Name)
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if created {
		log.Printf("Admin pertama dibuat: %s", view.Username)
	}
	http.Redirect(w, r, "/login?pesan=setup", http.StatusSeeOther)
}

/* ---------- Penjaga koneksi ---------- */

// healthz dipakai pemantau luar (UptimeRobot, GitHub Actions) untuk memastikan
// aplikasi dan database sama-sama hidup.
func (s *server) healthz(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	if _, err := s.store.ping(ctx); err != nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		w.Write([]byte("database tidak merespons\n"))
		return
	}
	w.Write([]byte("ok\n"))
}

func (s *store) ping(ctx context.Context) (permits int, err error) {
	err = s.pool.QueryRow(ctx, `SELECT count(*) FROM perizinan`).Scan(&permits)
	return permits, err
}

// keepAlive menggantikan scripts/keep_alive.py: Supabase gratis menjeda proyek
// yang tidak tersentuh seminggu. Selama aplikasi ini hidup, database ikut terjaga.
func keepAlive(ctx context.Context, st *store, every time.Duration) {
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			ping, cancel := context.WithTimeout(ctx, 15*time.Second)
			total, err := st.ping(ping)
			cancel()
			if err != nil {
				log.Printf("keep-alive gagal: %v", err)
			} else {
				log.Printf("keep-alive: database aktif, %d data perizinan", total)
			}
		}
	}
}

/* ---------- Beranda ---------- */

type homeStats struct {
	Total, Today, Mine, Critical, Expired int
}

func (s *store) homeStats(ctx context.Context, username string, now time.Time) (h homeStats, err error) {
	y, m, d := now.In(wib).Date()
	// Kolom created_at disimpan dalam UTC; hari baru dimulai pukul 00.00 WIB.
	start := time.Date(y, m, d, 0, 0, 0, 0, wib).UTC().Format("2006-01-02 15:04:05")
	err = s.pool.QueryRow(ctx, `SELECT count(*),
			count(*) FILTER (WHERE created_at >= $1::timestamp),
			count(*) FILTER (WHERE created_at >= $1::timestamp AND created_by = $2::text)
		FROM perizinan`, start, username).Scan(&h.Total, &h.Today, &h.Mine)
	if err != nil {
		return h, err
	}
	rows, err := s.pool.Query(ctx, `SELECT masa_berlaku FROM perizinan WHERE coalesce(masa_berlaku, '') <> ''`)
	if err != nil {
		return h, err
	}
	defer rows.Close()
	for rows.Next() {
		var value string
		if err := rows.Scan(&value); err != nil {
			return h, err
		}
		switch status, _ := expiryStatus(value, now.In(wib)); status {
		case expiryCritical:
			h.Critical++
		case expiryExpired:
			h.Expired++
		}
	}
	return h, rows.Err()
}

type homeView struct {
	Page
	Stats  homeStats
	Sektor []string
}

func (s *server) homePage(w http.ResponseWriter, r *http.Request) {
	stats, err := s.store.homeStats(r.Context(), currentUser(r).Username, time.Now())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.render(w, http.StatusOK, "home.html", homeView{newPage(r, "Beranda", "beranda"), stats, s.sektor})
}

/* ---------- Perawatan data ---------- */

func (s *store) legacyLifetimeCount(ctx context.Context) (n int, err error) {
	err = s.pool.QueryRow(ctx, legacyLifetimeSQL).Scan(&n)
	return n, err
}

const legacyLifetimeSQL = `SELECT count(*) FROM perizinan WHERE lower(btrim(masa_berlaku)) = 'seumur hidup'`

// fixLegacyLifetime sama dengan migrate_db.py: tulisan lama "Seumur Hidup"
// diganti dengan tulisan yang dipakai sekarang.
func (s *store) fixLegacyLifetime(ctx context.Context) (int64, error) {
	tag, err := s.pool.Exec(ctx,
		`UPDATE perizinan SET masa_berlaku = $1 WHERE lower(btrim(masa_berlaku)) = 'seumur hidup'`, lifetimeLabel)
	if err == nil {
		s.dataChanged()
	}
	return tag.RowsAffected(), err
}

type maintenanceView struct {
	Page
	Permits, Users, Legacy int
	Latency                time.Duration
	Fixed                  string
}

func (s *server) maintenancePage(w http.ResponseWriter, r *http.Request) {
	view := maintenanceView{Page: newPage(r, "Perawatan data", "perawatan"), Fixed: r.URL.Query().Get("rapi")}
	if _, err := strconv.Atoi(view.Fixed); err != nil {
		view.Fixed = ""
	}
	start := time.Now()
	var err error
	if view.Permits, err = s.store.ping(r.Context()); err == nil {
		view.Latency = time.Since(start).Round(time.Millisecond)
		view.Users, err = s.store.userCount(r.Context())
	}
	if err == nil {
		view.Legacy, err = s.store.legacyLifetimeCount(r.Context())
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.render(w, http.StatusOK, "maintenance.html", view)
}

func (s *server) fixLifetime(w http.ResponseWriter, r *http.Request) {
	n, err := s.store.fixLegacyLifetime(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	log.Printf("%s merapikan %d masa berlaku lama", currentUser(r).Username, n)
	http.Redirect(w, r, "/perawatan?"+url.Values{"rapi": {strconv.FormatInt(n, 10)}}.Encode(), http.StatusSeeOther)
}
