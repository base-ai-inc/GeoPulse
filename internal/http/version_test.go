package server

import (
	"strings"
	"testing"
	"time"
)

// The test server is built with version 9.9.9, commit abc1234 (server_test.go).
func TestVersionShown(t *testing.T) {
	e := newTestEnv(t)
	c := e.client(t)

	res, _ := c.Get(e.srv.URL + "/healthz")
	if h := body(t, res); !strings.Contains(h, `"version":"9.9.9"`) || strings.Contains(h, "abc1234") {
		t.Errorf("healthz = %s; want the version without the commit", h)
	}
	res, _ = c.Get(e.srv.URL + "/login")
	if p := body(t, res); !strings.Contains(p, "GeoView v9.9.9") || strings.Contains(p, "abc1234") {
		t.Error("login footer should show v9.9.9 and no commit")
	}

	login(t, e, c, "admin")
	res, _ = c.Get(e.srv.URL + "/admin")
	want := "Version 9.9.9 · build abc1234 · " + testBuilt.Local().Format("2006-01-02 15:04") + "</span>"
	if p := body(t, res); !strings.Contains(p, want) {
		t.Errorf("admin heading lacks the version badge %q", want)
	}
}

// testBuilt is the build time the test server reports.
var testBuilt = time.Date(2026, 12, 18, 8, 30, 0, 0, time.UTC)
