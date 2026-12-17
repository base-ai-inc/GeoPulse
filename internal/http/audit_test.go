package server

import (
	"context"
	"strings"
	"testing"

	"geopulse/internal/store"
)

func TestAuditFilter(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	c := e.client(t)
	login(t, e, c, "admin")
	_ = e.st.Audit(ctx, 0, store.ActionLocationChanged, map[string]any{"to": "Denver, US", "from": "London, GB"})
	_ = e.st.Audit(ctx, 0, store.ActionLocationChanged, map[string]any{"to": "London, GB"})
	_ = e.st.Audit(ctx, 0, "limits_saved", map[string]any{"marker": "LIMITS-ROW"})

	auditCard := func(url string) string {
		t.Helper()
		res, _ := c.Get(e.srv.URL + url)
		p := body(t, res)
		i := strings.Index(p, "<h2>Audit log</h2>")
		if i < 0 {
			t.Fatalf("%s: no audit log", url)
		}
		return p[i:]
	}

	all := auditCard("/admin")
	if !strings.Contains(all, "LIMITS-ROW") || !strings.Contains(all, "Denver, US") {
		t.Error("unfiltered log lacks entries")
	}
	if !strings.Contains(all, `<option value="agent_location_changed" >VPN connections (moves and reconnects) (2)</option>`) {
		t.Error("filter lacks the VPN option with its count")
	}

	vpn := auditCard("/admin?audit=agent_location_changed")
	if strings.Contains(vpn, "LIMITS-ROW") || !strings.Contains(vpn, "Denver, US") || !strings.Contains(vpn, "Clear filter") {
		t.Error("VPN filter shows other entries or lacks its own")
	}
	if !strings.Contains(vpn, `value="agent_location_changed" selected`) || !strings.Contains(vpn, "2 entries") {
		t.Error("VPN filter not selected or count wrong")
	}
	res, _ := c.Get(e.srv.URL + "/admin?audit=agent_location_changed")
	if !strings.Contains(body(t, res), `data-tab="audit"`) {
		t.Error("filtered page should open the audit tab")
	}

	// An unknown action falls back to everything.
	if other := auditCard("/admin?audit=nope"); !strings.Contains(other, "LIMITS-ROW") {
		t.Error("unknown filter hid entries")
	}

	// Viewers can't see the audit log at all.
	v := e.client(t)
	login(t, e, v, "viewer")
	res, _ = v.Get(e.srv.URL + "/admin?audit=agent_location_changed")
	if b := body(t, res); strings.Contains(b, "Denver, US") {
		t.Error("viewer saw audit entries")
	}
}
