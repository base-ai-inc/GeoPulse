package server

import (
	"context"
	"geopulse"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"geopulse/internal/auth"
	"geopulse/internal/checker"
	"geopulse/internal/config"
	"geopulse/internal/crypto"
	"geopulse/internal/store"
)

type testEnv struct {
	srv     *httptest.Server
	st      *store.Store
	box     *crypto.Box
	dataDir string
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	k, _ := crypto.GenerateKey()
	key, _ := crypto.ParseKey(k)
	box, _ := crypto.NewBox(key)

	for _, u := range []struct{ name, role string }{{"admin", store.RoleAdmin}, {"viewer", store.RoleViewer}} {
		h, _ := auth.HashPassword("test-password-123")
		if _, err := st.CreateUser(ctx, u.name, h, u.role); err != nil {
			t.Fatal(err)
		}
	}

	if _, err := st.ReplaceCredential(ctx, box, "youtube", "default", "AIzaTEST", nil, nil); err != nil {
		t.Fatal(err)
	}
	fake := httptest.NewServer(http.HandlerFunc(fakeCheckerHandler))
	t.Cleanup(fake.Close)

	cfg := &config.Config{SessionTTL: time.Hour, APICheckerURL: fake.URL, AgentSecret: testAgentSecret, DataDir: t.TempDir(), DisableAgentPings: true}
	s, err := New(Options{Config: cfg, Store: st, Box: box, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), Build: geopulse.Build{Version: "9.9.9", Commit: "abc1234", Built: testBuilt},
		Checker: checker.New(fake.URL, "test-token-0123456789")})
	if err != nil {
		t.Fatal(err)
	}
	jctx, stop := context.WithCancel(context.Background())
	if err := s.Start(jctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stop(); s.Wait() })
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(ts.Close)
	return &testEnv{srv: ts, st: st, box: box, dataDir: cfg.DataDir}
}

func (e *testEnv) client(t *testing.T) *http.Client {
	jar, _ := cookiejar.New(nil)
	return &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func csrfFromJar(t *testing.T, c *http.Client, base string) string {
	u, _ := url.Parse(base)
	for _, ck := range c.Jar.Cookies(u) {
		if ck.Name == "geopulse_csrf" {
			return ck.Value
		}
	}
	t.Fatal("no csrf cookie")
	return ""
}

func login(t *testing.T, e *testEnv, c *http.Client, user string) {
	t.Helper()
	res, err := c.Get(e.srv.URL + "/login")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	form := url.Values{"username": {user}, "password": {"test-password-123"}, "csrf_token": {csrfFromJar(t, c, e.srv.URL)}}
	res, err = c.PostForm(e.srv.URL+"/login", form)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("login %s: status %d", user, res.StatusCode)
	}
}

func status(t *testing.T, c *http.Client, u string) int {
	t.Helper()
	res, err := c.Get(u)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	return res.StatusCode
}

func TestAnonymousRedirectsToLogin(t *testing.T) {
	e := newTestEnv(t)
	c := e.client(t)
	res, err := c.Get(e.srv.URL + "/admin")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusSeeOther || !strings.HasPrefix(res.Header.Get("Location"), "/login?next=") {
		t.Fatalf("got %d %s", res.StatusCode, res.Header.Get("Location"))
	}
	if got := status(t, c, e.srv.URL+"/api/status"); got != http.StatusUnauthorized {
		t.Fatalf("api: got %d", got)
	}
	if got := status(t, c, e.srv.URL+"/healthz"); got != http.StatusOK {
		t.Fatalf("healthz: got %d", got)
	}
}

func TestLoginRequiresCSRF(t *testing.T) {
	e := newTestEnv(t)
	c := e.client(t)
	res, err := c.PostForm(e.srv.URL+"/login", url.Values{"username": {"admin"}, "password": {"test-password-123"}})
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 without CSRF token, got %d", res.StatusCode)
	}
}

func TestAdminFlow(t *testing.T) {
	e := newTestEnv(t)
	c := e.client(t)
	login(t, e, c, "admin")
	for _, p := range []string{"/", "/run", "/targets", "/admin", "/api/status", "/api/targets", "/api/regions", "/api/me"} {
		if got := status(t, c, e.srv.URL+p); got != http.StatusOK {
			t.Errorf("%s: got %d", p, got)
		}
	}
}

func TestViewerCannotOpenAdmin(t *testing.T) {
	e := newTestEnv(t)
	c := e.client(t)
	login(t, e, c, "viewer")
	if got := status(t, c, e.srv.URL+"/"); got != http.StatusOK {
		t.Fatalf("dashboard: got %d", got)
	}
	if got := status(t, c, e.srv.URL+"/admin"); got != http.StatusForbidden {
		t.Fatalf("admin as viewer: got %d", got)
	}
}

func TestWrongPasswordRejected(t *testing.T) {
	e := newTestEnv(t)
	c := e.client(t)
	c.Get(e.srv.URL + "/login")
	form := url.Values{"username": {"admin"}, "password": {"nope-nope-nope"}, "csrf_token": {csrfFromJar(t, c, e.srv.URL)}}
	res, err := c.PostForm(e.srv.URL+"/login", form)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("got %d", res.StatusCode)
	}
}

func TestCrossOriginPostRejected(t *testing.T) {
	e := newTestEnv(t)
	c := e.client(t)
	login(t, e, c, "admin")
	req, _ := http.NewRequest(http.MethodPost, e.srv.URL+"/logout", strings.NewReader(""))
	req.Header.Set("Origin", "https://evil.example")
	res, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("got %d", res.StatusCode)
	}
}
