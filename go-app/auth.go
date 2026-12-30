package main

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"golang.org/x/crypto/bcrypt"
)

const (
	cookieName = "sesi"
	sessionTTL = 12 * time.Hour
	// Sama dengan bawaan bcrypt di aplikasi lama.
	passwordCost = 12
)

// sessions menandatangani data pengguna di cookie.
type sessions struct{ secret []byte }

type claims struct {
	user
	Expires int64 `json:"exp"`
}

func (s sessions) sign(payload string) string {
	mac := hmac.New(sha256.New, s.secret)
	mac.Write([]byte(payload))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func (s sessions) encode(u user, now time.Time) string {
	body, _ := json.Marshal(claims{u, now.Add(sessionTTL).Unix()})
	payload := base64.RawURLEncoding.EncodeToString(body)
	return payload + "." + s.sign(payload)
}

func (s sessions) decode(token string, now time.Time) (user, bool) {
	payload, signature, ok := strings.Cut(token, ".")
	if !ok || !hmac.Equal([]byte(signature), []byte(s.sign(payload))) {
		return user{}, false
	}
	body, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil {
		return user{}, false
	}
	var c claims
	if json.Unmarshal(body, &c) != nil || now.Unix() >= c.Expires {
		return user{}, false
	}
	return c.user, true
}

func sessionCookie(r *http.Request, value string, maxAge int) *http.Cookie {
	return &http.Cookie{
		Name:     cookieName,
		Value:    value,
		Path:     "/",
		MaxAge:   maxAge,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https",
	}
}

type userKey struct{}

func (s *server) requireUser(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		isAPI := strings.HasPrefix(r.URL.Path, "/api/")
		if cookie, err := r.Cookie(cookieName); err == nil {
			if claimed, ok := s.session.decode(cookie.Value, time.Now()); ok {
				// Akun yang dihapus atau diturunkan haknya langsung berlaku.
				u, err := s.store.activeUser(r.Context(), claimed.ID)
				if err == nil {
					w.Header().Set("Cache-Control", "no-store")
					next(w, r.WithContext(context.WithValue(r.Context(), userKey{}, u)))
					return
				}
				if !errors.Is(err, pgx.ErrNoRows) {
					s.fail(w, r, err)
					return
				}
				http.SetCookie(w, sessionCookie(r, "", -1))
			}
		}
		if isAPI {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "Sesi berakhir. Silakan masuk lagi."})
			return
		}
		http.Redirect(w, r, "/login", http.StatusSeeOther)
	}
}

func (s *server) requireAdmin(next http.HandlerFunc) http.HandlerFunc {
	return s.requireUser(func(w http.ResponseWriter, r *http.Request) {
		if !currentUser(r).IsAdmin() {
			http.Error(w, "Halaman ini hanya untuk administrator.", http.StatusForbidden)
			return
		}
		next(w, r)
	})
}

func currentUser(r *http.Request) user {
	u, _ := r.Context().Value(userKey{}).(user)
	return u
}

func (u user) IsAdmin() bool { return u.Role == "admin" }

type loginView struct {
	Username string
	Error    string
	Notice   string
}

func (s *server) loginPage(w http.ResponseWriter, r *http.Request) {
	if s.setupAllowed(r) {
		http.Redirect(w, r, "/setup", http.StatusSeeOther)
		return
	}
	view := loginView{}
	if r.URL.Query().Get("pesan") == "setup" {
		view.Notice = "Admin pertama sudah dibuat. Silakan masuk."
	}
	s.render(w, http.StatusOK, "login.html", view)
}

// Dipakai saat akun tidak ditemukan supaya lama responsnya tidak membocorkan
// username mana yang terdaftar.
var dummyHash, _ = bcrypt.GenerateFromPassword([]byte("tidak-dipakai"), passwordCost)

/* Pembatas percobaan masuk. Hitungannya di database karena di Vercel aplikasi bisa
   berjalan di beberapa instans sekaligus. Yang disimpan hanya sidik HMAC, bukan
   username atau alamat IP. */

const (
	loginWindow    = 15 * time.Minute
	maxPerAccount  = 5  // gagal untuk satu username dari satu alamat
	maxPerAddress  = 40 // gagal dari satu alamat; kantor biasanya berbagi satu alamat
	tooManyMessage = "Terlalu banyak percobaan masuk. Coba lagi 15 menit lagi, atau minta administrator mengganti password kamu."
)

// clientAddress memakai alamat dari Vercel, yang selalu menimpa header ini.
// Di luar Vercel header itu bisa dipalsukan, jadi alamat koneksinya yang dipakai.
func clientAddress(r *http.Request) string {
	if os.Getenv("VERCEL") != "" {
		return r.Header.Get("X-Forwarded-For")
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func (s *store) loginBlocked(ctx context.Context, account, address string) (blocked bool, err error) {
	err = s.pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE kunci = $1::text) >= $3::int
			OR count(*) FILTER (WHERE kunci = $2::text) >= $4::int
		FROM percobaan_login
		WHERE kunci IN ($1::text, $2::text) AND pada > now() - make_interval(secs => $5::int)`,
		account, address, maxPerAccount, maxPerAddress, int(loginWindow.Seconds())).Scan(&blocked)
	return blocked, err
}

func (s *store) recordLoginAttempt(ctx context.Context, account, address string) error {
	_, err := s.pool.Exec(ctx, `WITH bersih AS (DELETE FROM percobaan_login WHERE pada < now() - interval '1 day')
		INSERT INTO percobaan_login (kunci) VALUES ($1::text), ($2::text)`, account, address)
	return err
}

// forgetLoginAttempts dipanggil setelah berhasil masuk: hitungan akun dihapus, dan
// catatan percobaan yang barusan berhasil ditarik dari hitungan alamat.
func (s *store) forgetLoginAttempts(ctx context.Context, account, address string) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM percobaan_login WHERE kunci = $1::text OR ctid = (
		SELECT ctid FROM percobaan_login WHERE kunci = $2::text ORDER BY pada DESC LIMIT 1)`, account, address)
	return err
}

func (s *server) login(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
	username := strings.ToLower(strings.TrimSpace(r.PostFormValue("username")))
	password := r.PostFormValue("password")

	address := clientAddress(r)
	accountKey, addressKey := s.session.sign("akun|"+username+"|"+address), s.session.sign("alamat|"+address)
	blocked, err := s.store.loginBlocked(r.Context(), accountKey, addressKey)
	if err == nil && blocked {
		log.Print("login: percobaan ditolak karena terlalu sering")
		w.Header().Set("Retry-After", strconv.Itoa(int(loginWindow.Seconds())))
		s.render(w, http.StatusTooManyRequests, "login.html", loginView{Username: username, Error: tooManyMessage})
		return
	}
	// Dicatat sebelum password diperiksa, supaya percobaan serentak ikut terhitung.
	if err == nil {
		err = s.store.recordLoginAttempt(r.Context(), accountKey, addressKey)
	}
	if err != nil {
		log.Printf("login: pembatas percobaan: %v", err)
		s.render(w, http.StatusServiceUnavailable, "login.html", loginView{Username: username, Error: "Database tidak bisa dihubungi. Coba lagi."})
		return
	}

	u, hash, err := s.store.userByUsername(r.Context(), username)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		bcrypt.CompareHashAndPassword(dummyHash, []byte(password))
	case err != nil:
		log.Printf("login: %v", err)
		s.render(w, http.StatusServiceUnavailable, "login.html", loginView{Username: username, Error: "Database tidak bisa dihubungi. Coba lagi."})
		return
	case bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) == nil:
		if err := s.store.forgetLoginAttempts(r.Context(), accountKey, addressKey); err != nil {
			log.Printf("login: %v", err)
		}
		http.SetCookie(w, sessionCookie(r, s.session.encode(u, time.Now()), int(sessionTTL.Seconds())))
		http.Redirect(w, r, "/beranda", http.StatusSeeOther)
		return
	}
	s.render(w, http.StatusUnauthorized, "login.html", loginView{Username: username, Error: "Username atau password salah."})
}

func (s *server) logout(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, sessionCookie(r, "", -1))
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}
