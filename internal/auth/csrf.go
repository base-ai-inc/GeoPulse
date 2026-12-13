package auth

import (
	"net/http"
	"net/url"
	"strings"

	"geopulse/internal/crypto"
)

// CSRFToken returns the token forms and HTMX requests must send back:
// the session's token when logged in, otherwise a double-submit cookie token.
func (m *Manager) CSRFToken(r *http.Request) string {
	if s := FromContext(r.Context()); s != nil {
		return s.CSRF
	}
	if c, err := r.Cookie(csrfCookie); err == nil {
		return c.Value
	}
	return ""
}

// CSRF must run after LoadSession. For unsafe methods it requires a matching
// token in the X-CSRF-Token header or the csrf_token form field, and rejects
// cross-origin requests by Origin / Sec-Fetch-Site.
func (m *Manager) CSRF(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if FromContext(r.Context()) == nil {
			if c, err := r.Cookie(csrfCookie); err != nil || len(c.Value) < 32 {
				tok, err := crypto.RandomToken(32)
				if err != nil {
					http.Error(w, "internal error", http.StatusInternalServerError)
					return
				}
				http.SetCookie(w, &http.Cookie{Name: csrfCookie, Value: tok, Path: "/", HttpOnly: true, Secure: m.secure, SameSite: http.SameSiteStrictMode})
				r.AddCookie(&http.Cookie{Name: csrfCookie, Value: tok}) // visible to this request's templates
			}
		}

		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
			next.ServeHTTP(w, r)
			return
		}

		if !sameOrigin(r) {
			http.Error(w, "cross-origin request rejected", http.StatusForbidden)
			return
		}
		got := r.Header.Get("X-CSRF-Token")
		if got == "" {
			got = r.PostFormValue("csrf_token")
		}
		if !constantEq(got, m.CSRFToken(r)) {
			http.Error(w, "invalid or missing CSRF token — reload the page and try again", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func sameOrigin(r *http.Request) bool {
	if o := r.Header.Get("Origin"); o != "" && o != "null" {
		u, err := url.Parse(o)
		if err != nil || !strings.EqualFold(u.Host, r.Host) {
			return false
		}
		return true
	}
	return r.Header.Get("Sec-Fetch-Site") != "cross-site"
}
