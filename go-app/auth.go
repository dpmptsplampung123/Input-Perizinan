package main

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log"
	"net/http"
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

func (s *server) login(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
	username := strings.ToLower(strings.TrimSpace(r.PostFormValue("username")))
	password := r.PostFormValue("password")

	u, hash, err := s.store.userByUsername(r.Context(), username)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		bcrypt.CompareHashAndPassword(dummyHash, []byte(password))
	case err != nil:
		log.Printf("login: %v", err)
		s.render(w, http.StatusServiceUnavailable, "login.html", loginView{Username: username, Error: "Database tidak bisa dihubungi. Coba lagi."})
		return
	case bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) == nil:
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
