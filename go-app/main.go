// Aplikasi perizinan DPMPTSP versi Go. Memakai database yang sama dengan
// aplikasi Streamlit. Tabel lama tidak diubah; riwayat, sampah, dan pembatas
// login disimpan di tabel tambahan (lihat history.go).
package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"embed"
	"errors"
	"html/template"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
)

//go:embed web
var webFiles embed.FS

//go:embed sektor.txt
var sektorText string

// Semua perhitungan tanggal memakai waktu Lampung (WIB).
var wib = time.FixedZone("WIB", 7*60*60)

type server struct {
	store   *store
	session sessions
	tmpl    *template.Template
	sektor  []string

	// Kode untuk membuat admin pertama; kosong bila akun sudah ada.
	setupCode string
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "basisdata" {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		if err := databaseCommand(ctx, os.Args[2:], os.Stdout); err != nil {
			log.Fatal(err)
		}
		return
	}

	loadDotEnv(".env")

	dbURL := os.Getenv("DATABASE_URL")
	if dbURL == "" {
		log.Fatal("DATABASE_URL belum diisi. Salin .env.example menjadi .env lalu isi.")
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	st, err := openStore(ctx, dbURL)
	if err != nil {
		log.Fatalf("Gagal menghubungkan ke database: %v", err)
	}
	defer st.pool.Close()

	// Sama seperti init_database di aplikasi lama: tabel dibuat bila belum ada.
	if err := st.ensureSchema(ctx); err != nil {
		log.Fatalf("Tabel tidak bisa disiapkan: %v", err)
	}
	go keepAlive(ctx, st, 6*time.Hour)

	secret := []byte(os.Getenv("SESSION_SECRET"))
	if len(secret) < 32 {
		secret = make([]byte, 32)
		rand.Read(secret)
		log.Print("SESSION_SECRET kosong atau terlalu pendek: semua sesi berakhir saat server dimulai ulang.")
	}

	addr := os.Getenv("ADDR")
	if addr == "" {
		addr = "127.0.0.1:8080"
		if port := os.Getenv("PORT"); port != "" {
			addr = ":" + port
		}
	}

	app := newServer(st, secret)
	if n, err := st.userCount(ctx); err == nil && n == 0 {
		app.setupCode = os.Getenv("SETUP_CODE")
		if app.setupCode == "" {
			app.setupCode = newSetupCode()
		}
		log.Printf("Belum ada akun. Buka /setup untuk membuat admin pertama. Kode setup: %s", app.setupCode)
	}

	srv := &http.Server{
		Addr:              addr,
		Handler:           app.routes(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       60 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       90 * time.Second,
	}

	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		srv.Shutdown(shutdown)
	}()

	log.Printf("Berjalan di http://%s", addr)
	if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
}

func newServer(st *store, secret []byte) *server {
	return &server{
		store:   st,
		session: sessions{secret: secret},
		tmpl:    template.Must(template.New("").Funcs(templateFuncs).ParseFS(webFiles, "web/templates/*.html")),
		sektor:  nonEmptyLines(sektorText),
	}
}

func (s *server) routes() http.Handler {
	mux := http.NewServeMux()

	mux.Handle("GET /static/", http.StripPrefix("/static/", staticFiles()))

	mux.HandleFunc("GET /healthz", s.healthz)
	mux.HandleFunc("GET /setup", s.setupPage)
	mux.HandleFunc("POST /setup", s.setup)

	mux.HandleFunc("GET /login", s.loginPage)
	mux.HandleFunc("POST /login", s.login)
	mux.HandleFunc("POST /logout", s.logout)

	mux.HandleFunc("GET /akun", s.requireUser(s.accountPage))
	mux.HandleFunc("POST /akun/password", s.requireUser(s.changeOwnPassword))

	mux.HandleFunc("GET /beranda", s.requireUser(s.homePage))
	mux.HandleFunc("GET /{$}", s.requireUser(s.inputPage))
	mux.HandleFunc("GET /api/saran", s.requireUser(s.suggestions))
	mux.HandleFunc("GET /api/serupa", s.requireUser(s.similarPermits))
	mux.HandleFunc("POST /api/perizinan", s.requireUser(s.createPermit))
	mux.HandleFunc("PUT /api/perizinan/{id}", s.requireUser(s.updatePermit))
	mux.HandleFunc("PATCH /api/perizinan/{id}", s.requireUser(s.patchPermit))

	mux.HandleFunc("GET /data", s.requireUser(s.dataPage))
	mux.HandleFunc("GET /data/export.xlsx", s.requireUser(s.exportData))
	mux.HandleFunc("GET /data/{id}", s.requireUser(s.editPage))
	mux.HandleFunc("POST /data/hapus", s.requireUser(s.deletePermits))

	mux.HandleFunc("GET /sampah", s.requireUser(s.trashPage))
	mux.HandleFunc("POST /sampah/pulihkan", s.requireUser(s.restorePermits))
	mux.HandleFunc("POST /sampah/hapus", s.requireAdmin(s.purgePermits))
	mux.HandleFunc("GET /riwayat", s.requireAdmin(s.historyPage))

	mux.HandleFunc("GET /masa-berlaku", s.requireUser(s.expiryPage))
	mux.HandleFunc("GET /masa-berlaku/export.xlsx", s.requireUser(s.exportExpiry))
	mux.HandleFunc("GET /sla", s.requireUser(s.slaPage))
	mux.HandleFunc("GET /dashboard", s.requireUser(s.dashboardPage))
	mux.HandleFunc("GET /dashboard/laporan.xlsx", s.requireUser(s.exportReport))

	mux.HandleFunc("GET /import", s.requireUser(s.importPage))
	mux.HandleFunc("POST /api/import/pratinjau", s.requireUser(s.importPreview))
	mux.HandleFunc("POST /api/import", s.requireUser(s.importCommit))

	mux.HandleFunc("GET /pengguna", s.requireAdmin(s.usersPage))
	mux.HandleFunc("POST /pengguna", s.requireAdmin(s.createUser))
	mux.HandleFunc("POST /pengguna/{id}/hapus", s.requireAdmin(s.deleteUser))
	mux.HandleFunc("POST /pengguna/{id}/password", s.requireAdmin(s.changePassword))

	mux.HandleFunc("GET /perawatan", s.requireAdmin(s.maintenancePage))
	mux.HandleFunc("POST /perawatan/masa-berlaku", s.requireAdmin(s.fixLifetime))

	// Menolak POST lintas situs (CSRF).
	return securityHeaders(logDuration(http.NewCrossOriginProtection().Handler(mux)))
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "same-origin")
		next.ServeHTTP(w, r)
	})
}

func logDuration(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		next.ServeHTTP(w, r)
		log.Printf("%s %s %s", r.Method, r.URL.Path, time.Since(start).Round(time.Microsecond*100))
	})
}

// loadDotEnv membaca KEY=VALUE tanpa menimpa variabel yang sudah ada.
func loadDotEnv(path string) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()

	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		key, value, ok := strings.Cut(line, "=")
		if !ok || strings.HasPrefix(line, "#") {
			continue
		}
		key = strings.TrimSpace(key)
		if _, set := os.LookupEnv(key); !set {
			os.Setenv(key, strings.Trim(strings.TrimSpace(value), `"'`))
		}
	}
}

func nonEmptyLines(text string) []string {
	var out []string
	for line := range strings.Lines(text) {
		if line = strings.TrimSpace(line); line != "" {
			out = append(out, line)
		}
	}
	return out
}
