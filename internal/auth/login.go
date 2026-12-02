package auth

import (
	"errors"
	"html/template"
	"log"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	invalidLoginMessage     = "Username atau password yang anda masukkan salah!"
	rateLimitedLoginMessage = "Terlalu banyak percobaan masuk gagal. Coba lagi beberapa menit lagi."
	loginWindow             = 5 * time.Minute
	maxFailuresPerAccount   = 8
	maxFailuresPerIP        = 20
	maxLimiterEntries       = 512
)

type failureWindow struct {
	count   int
	resetAt time.Time
}

type loginLimiter struct {
	mu      sync.Mutex
	entries map[string]failureWindow
	now     func() time.Time
}

func newLoginLimiter() *loginLimiter {
	return &loginLimiter{
		entries: make(map[string]failureWindow),
		now:     time.Now,
	}
}

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(strings.TrimSpace(r.RemoteAddr))
	if err == nil && host != "" {
		return host
	}
	return strings.TrimSpace(r.RemoteAddr)
}

func (l *loginLimiter) check(ip, username string) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	if wait := l.remainingLocked("ip:"+ip, maxFailuresPerIP, now); wait > 0 {
		return wait
	}
	if username != "" {
		key := "acct:" + ip + "|" + strings.ToLower(username)
		if wait := l.remainingLocked(key, maxFailuresPerAccount, now); wait > 0 {
			return wait
		}
	}
	return 0
}

func (l *loginLimiter) remainingLocked(key string, limit int, now time.Time) time.Duration {
	entry, ok := l.entries[key]
	if !ok {
		return 0
	}
	if !now.Before(entry.resetAt) {
		delete(l.entries, key)
		return 0
	}
	if entry.count >= limit {
		return entry.resetAt.Sub(now)
	}
	return 0
}

func (l *loginLimiter) recordFailure(ip, username string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	if len(l.entries) >= maxLimiterEntries {
		for k, v := range l.entries {
			if !now.Before(v.resetAt) {
				delete(l.entries, k)
			}
		}
		if len(l.entries) >= maxLimiterEntries {
			l.entries = make(map[string]failureWindow)
		}
	}
	l.bumpLocked("ip:"+ip, now)
	if username != "" {
		l.bumpLocked("acct:"+ip+"|"+strings.ToLower(username), now)
	}
}

func (l *loginLimiter) bumpLocked(key string, now time.Time) {
	entry, ok := l.entries[key]
	if !ok || !now.Before(entry.resetAt) {
		l.entries[key] = failureWindow{count: 1, resetAt: now.Add(loginWindow)}
		return
	}
	entry.count++
	l.entries[key] = entry
}

func (l *loginLimiter) reset(ip, username string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if username != "" {
		delete(l.entries, "acct:"+ip+"|"+strings.ToLower(username))
	}
}

type Service struct {
	pool          *pgxpool.Pool
	loginTemplate *template.Template
	secureCookies bool
	sessionSecret []byte
	limiter       *loginLimiter
}

func New(pool *pgxpool.Pool, loginTemplate *template.Template, secureCookies bool, sessionSecret ...string) *Service {
	var secret []byte
	if len(sessionSecret) > 0 && sessionSecret[0] != "" {
		secret = []byte(sessionSecret[0])
	}
	return &Service{
		pool:          pool,
		loginTemplate: loginTemplate,
		secureCookies: secureCookies,
		sessionSecret: secret,
		limiter:       newLoginLimiter(),
	}
}

type loginData struct {
	Username string
	Error    string
	Invalid  bool
}

func (s *Service) LoginPage(w http.ResponseWriter, r *http.Request) {
	if s.redirectSignedIn(w, r) {
		return
	}
	s.renderLogin(w, http.StatusOK, loginData{})
}

func (s *Service) SubmitLogin(w http.ResponseWriter, r *http.Request) {
	if s.redirectSignedIn(w, r) {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 8<<10)
	if err := r.ParseForm(); err != nil {
		s.renderLogin(w, http.StatusBadRequest, loginData{Error: "Formulir tidak dapat dibaca. Isi kembali lalu coba lagi."})
		return
	}

	username := strings.TrimSpace(r.PostForm.Get("username"))
	ip := clientIP(r)
	if s.limiter != nil {
		if wait := s.limiter.check(ip, username); wait > 0 {
			seconds := max(1, int(wait.Seconds())+1)
			w.Header().Set("Retry-After", strconv.Itoa(seconds))
			s.renderLogin(w, http.StatusTooManyRequests, loginData{Username: username, Error: rateLimitedLoginMessage})
			return
		}
	}

	token, expiresAt, err := s.signIn(r.Context(), username, r.PostForm.Get("password"))
	if errors.Is(err, errInvalidCredentials) {
		if s.limiter != nil {
			s.limiter.recordFailure(ip, username)
		}
		s.renderLogin(w, http.StatusUnauthorized, loginData{Username: username, Error: invalidLoginMessage, Invalid: true})
		return
	}
	if err != nil {
		log.Printf("login: %v", err)
		s.renderLogin(w, http.StatusInternalServerError, loginData{Username: username, Error: "Tidak dapat masuk saat ini. Coba lagi."})
		return
	}
	if s.limiter != nil {
		s.limiter.reset(ip, username)
	}

	s.setSessionCookie(w, r, token, expiresAt)
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Service) Logout(w http.ResponseWriter, r *http.Request) {
	cookie, err := r.Cookie(sessionCookie)
	if err == nil {
		if _, err := s.pool.Exec(r.Context(), `DELETE FROM sessions WHERE token_hash = $1`, s.tokenHash(cookie.Value)); err != nil {
			log.Printf("logout: %v", err)
			http.Error(w, "Tidak dapat keluar saat ini. Coba lagi.", http.StatusInternalServerError)
			return
		}
	}

	s.setSessionCookie(w, r, "", time.Unix(1, 0))
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

func (s *Service) setSessionCookie(w http.ResponseWriter, r *http.Request, token string, expiresAt time.Time) {
	cookie := http.Cookie{
		Name:     sessionCookie,
		Value:    token,
		Path:     "/",
		Expires:  expiresAt,
		HttpOnly: true,
		Secure:   s.secureCookies || r.TLS != nil,
		SameSite: http.SameSiteLaxMode,
	}
	if token == "" {
		cookie.MaxAge = -1
	}
	http.SetCookie(w, &cookie)
}

func (s *Service) redirectSignedIn(w http.ResponseWriter, r *http.Request) bool {
	_, err := s.SessionUser(r)
	switch {
	case err == nil:
		w.Header().Set("Cache-Control", "no-store")
		http.Redirect(w, r, "/", http.StatusSeeOther)
	case errors.Is(err, ErrNoSession):
		return false
	default:
		log.Printf("login session: %v", err)
		s.renderLogin(w, http.StatusInternalServerError, loginData{Error: "Tidak dapat memeriksa sesi. Coba lagi."})
	}
	return true
}

func (s *Service) renderLogin(w http.ResponseWriter, status int, data loginData) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if err := s.loginTemplate.Execute(w, data); err != nil {
		log.Printf("render login: %v", err)
	}
}
