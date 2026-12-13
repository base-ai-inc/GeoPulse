package server

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestAdminFacebookForms(t *testing.T) {
	e := newTestEnv(t)
	c := e.client(t)
	login(t, e, c, "admin")
	csrf := sessionCSRF(t, e, c)

	res, _ := c.Get(e.srv.URL + "/admin")
	page := body(t, res)
	for _, want := range []string{"Meta app (Facebook)", "Facebook Pages", "How to get the token", "Meta calls this hour"} {
		if !strings.Contains(page, want) {
			t.Errorf("admin page lacks %q", want)
		}
	}
	// The token form stays disabled until a Meta app exists.
	if !strings.Contains(page, `placeholder="EAA…" required disabled`) {
		t.Error("token input should be disabled without a Meta app")
	}

	res = postForm(t, c, e.srv.URL+"/admin/credentials/meta-app", csrf, url.Values{"app_id": {"abc"}, "app_secret": {"x"}})
	if b := body(t, res); res.StatusCode != http.StatusBadRequest || !strings.Contains(b, "App ID is the number") {
		t.Errorf("bad app id: %d", res.StatusCode)
	}
	res = postForm(t, c, e.srv.URL+"/admin/credentials/facebook", csrf, url.Values{"token": {"EAA0123456789012345678901"}})
	if b := body(t, res); res.StatusCode != http.StatusBadRequest || !strings.Contains(b, "no Meta app configured") {
		t.Errorf("token without app: %d", res.StatusCode)
	}

	res, _ = c.Get(e.srv.URL + "/dashboard")
	if b := body(t, res); !strings.Contains(b, "Meta calls this hour") || strings.Contains(b, "Meta calls this hour</span><span class=\"kpi-value\">—") {
		t.Error("dashboard Meta KPI not filled in")
	}
}
