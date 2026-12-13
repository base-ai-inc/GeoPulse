// Package auth handles admin/viewer login, server-side sessions, CSRF
// protection and login rate limiting.
package auth

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/crypto/bcrypt"

	"geopulse/internal/crypto"
	"geopulse/internal/store"
)

const (
	SessionCookie  = "geopulse_session"
	csrfCookie     = "geopulse_csrf"
	bcryptCost     = 12
	MinPasswordLen = 10
	touchInterval  = 5 * time.Minute
)

func HashPassword(pw string) (string, error) {
	b, err := bcrypt.GenerateFromPassword([]byte(pw), bcryptCost)
	return string(b), err
}

func CheckPassword(hash, pw string) bool {
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(pw)) == nil
}

// PasswordRule describes ValidatePassword for forms and messages.
const PasswordRule = "at least 10 characters, with at least one number and one special character (like ! @ # - _)"

// ValidatePassword enforces a minimum length, at least one digit and at
// least one special character (bcrypt truncates past 72 bytes).
func ValidatePassword(pw string) error {
	if utf8.RuneCountInString(pw) < MinPasswordLen {
		return errors.New("password must be " + PasswordRule)
	}
	if len(pw) > 72 {
		return errors.New("password must be at most 72 bytes")
	}
	var digit, special bool
	for _, r := range pw {
		switch {
		case unicode.IsDigit(r):
			digit = true
		case !unicode.IsLetter(r) && !unicode.IsSpace(r):
			special = true
		}
	}
	if !digit || !special {
		return errors.New("password must be " + PasswordRule)
	}
	return nil
}

// dummyHash lets failed lookups spend the same bcrypt time as real ones.
var dummyHash, _ = bcrypt.GenerateFromPassword([]byte("geopulse-timing-equaliser"), bcryptCost)

func hashToken(tok string) string {
	sum := sha256.Sum256([]byte(tok))
	return hex.EncodeToString(sum[:])
}

type ctxKey struct{}

func FromContext(ctx context.Context) *store.Session {
	s, _ := ctx.Value(ctxKey{}).(*store.Session)
	return s
}

type Manager struct {
	st     *store.Store
	secure bool
	ttl    time.Duration
	log    *slog.Logger
}

func NewManager(st *store.Store, secureCookies bool, ttl time.Duration, log *slog.Logger) *Manager {
	return &Manager{st: st, secure: secureCookies, ttl: ttl, log: log}
}

// Authenticate checks username/password in constant-ish time.
func (m *Manager) Authenticate(ctx context.Context, username, password string) (*store.User, error) {
	u, err := m.st.UserByUsername(ctx, strings.TrimSpace(username))
	if errors.Is(err, store.ErrNotFound) {
		bcrypt.CompareHashAndPassword(dummyHash, []byte(password))
		return nil, errors.New("invalid username or password")
	}
	if err != nil {
		return nil, err
	}
	if !CheckPassword(u.PasswordHash, password) {
		return nil, errors.New("invalid username or password")
	}
	return u, nil
}

// Login starts a new session (fresh token, so no session fixation) and sets the cookie.
func (m *Manager) Login(w http.ResponseWriter, r *http.Request, u *store.User) (*store.Session, error) {
	tok, err := crypto.RandomToken(32)
	if err != nil {
		return nil, err
	}
	csrf, err := crypto.RandomToken(32)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	sess := &store.Session{
		IDHash: hashToken(tok), UserID: u.ID, Username: u.Username, Role: u.Role, CSRF: csrf,
		CreatedAt: now.Unix(), LastSeenAt: now.Unix(), ExpiresAt: now.Add(m.ttl).Unix(),
	}
	if err := m.st.CreateSession(r.Context(), *sess, ClientIP(r), r.UserAgent()); err != nil {
		return nil, err
	}
	http.SetCookie(w, &http.Cookie{
		Name: SessionCookie, Value: tok, Path: "/", HttpOnly: true, Secure: m.secure,
		SameSite: http.SameSiteLaxMode, Expires: now.Add(m.ttl),
	})
	return sess, nil
}

func (m *Manager) Logout(w http.ResponseWriter, r *http.Request) {
	if s := FromContext(r.Context()); s != nil {
		if err := m.st.DeleteSession(r.Context(), s.IDHash); err != nil {
			m.log.Error("delete session", "err", err)
		}
	}
	http.SetCookie(w, &http.Cookie{Name: SessionCookie, Value: "", Path: "/", HttpOnly: true, Secure: m.secure, SameSite: http.SameSiteLaxMode, MaxAge: -1})
}

// LoadSession attaches the current session (if any) to the request context.
func (m *Manager) LoadSession(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := r.Cookie(SessionCookie)
		if err != nil || c.Value == "" {
			next.ServeHTTP(w, r)
			return
		}
		h := hashToken(c.Value)
		sess, err := m.st.SessionByHash(r.Context(), h)
		if err != nil {
			if !errors.Is(err, store.ErrNotFound) {
				m.log.Error("load session", "err", err)
			}
			next.ServeHTTP(w, r)
			return
		}
		now := time.Now().Unix()
		if sess.ExpiresAt < now {
			_ = m.st.DeleteSession(r.Context(), h)
			next.ServeHTTP(w, r)
			return
		}
		if now-sess.LastSeenAt > int64(touchInterval/time.Second) {
			_ = m.st.TouchSession(r.Context(), h, now)
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, sess)))
	})
}

// RequireUser blocks anonymous requests: 401 for /api, HX-Redirect for HTMX,
// and a redirect to /login otherwise.
func RequireUser(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if FromContext(r.Context()) == nil {
			denyAnonymous(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func RequireAdmin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s := FromContext(r.Context())
		if s == nil {
			denyAnonymous(w, r)
			return
		}
		if !s.IsAdmin() {
			http.Error(w, "admin access required", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func denyAnonymous(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/api/") {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		w.Write([]byte(`{"error":"login required"}`))
		return
	}
	loc := "/login?next=" + url.QueryEscape(r.URL.RequestURI())
	if r.Header.Get("HX-Request") == "true" {
		w.Header().Set("HX-Redirect", loc)
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	http.Redirect(w, r, loc, http.StatusSeeOther)
}

// SafeNext returns next if it is a same-site relative path, else "/".
func SafeNext(next string) string {
	if next == "" || !strings.HasPrefix(next, "/") || strings.HasPrefix(next, "//") || strings.HasPrefix(next, "/\\") {
		return "/"
	}
	return next
}

// ClientIP uses the TCP peer address. Forwarded headers are ignored on purpose:
// they are client-controlled and would let anyone dodge the login limiter.
func ClientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// constantEq compares two tokens without leaking timing.
func constantEq(a, b string) bool {
	return a != "" && b != "" && subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

// GeneratePassword returns a random password that satisfies ValidatePassword.
func GeneratePassword() (string, error) {
	for {
		tok, err := crypto.RandomToken(15) // 20 URL-safe characters
		if err != nil {
			return "", err
		}
		if pw := tok + "!"; ValidatePassword(pw) == nil {
			return pw, nil
		}
	}
}
