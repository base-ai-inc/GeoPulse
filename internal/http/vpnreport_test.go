package server

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"geopulse/internal/store"
)

func TestBuildVPNReport(t *testing.T) {
	const h = 3600
	ch := []store.LocationChange{ // newest first, as LocationHistory returns them
		{At: 10 * h, Agent: "Local agent", To: "New York City, US", Region: "local-us", IP: "c", Reconnect: true},
		{At: 4 * h, Agent: "Local agent", To: "New York City, US", Region: "local-us", IP: "b"},
		{At: 3 * h, Agent: "Local agent", To: "Atlanta, US", Region: "local-us"},
		{At: 1 * h, Agent: "Local agent", To: "London, GB", Region: "local-gb", IP: "a"},
	}
	r := buildVPNReport(ch, 0, 12*h, nil)
	if len(r.Sessions) != 4 || r.Sessions[0].Start != 10*h || !r.Sessions[0].Open || r.Sessions[1].Open {
		t.Fatalf("sessions = %+v", r.Sessions)
	}
	if r.Current == nil || r.Current.Location != "New York City, US" || r.Current.Seconds != 2*h {
		t.Errorf("current = %+v", r.Current)
	}
	if r.Tracked != "11 h" || r.Countries != 2 || r.Reconnects != 1 || r.FirstAt != h {
		t.Errorf("totals: tracked %s, countries %d, reconnects %d, first %d", r.Tracked, r.Countries, r.Reconnects, r.FirstAt)
	}
	ny := r.Locations[0]
	if ny.Location != "New York City, US" || ny.Sessions != 2 || ny.Reconnects != 1 || ny.Seconds != 8*h || ny.Longest != 6*h || ny.Share != 73 {
		t.Errorf("New York total = %+v", ny)
	}
	if len(r.Locations) != 3 || r.Locations[1].Location != "London, GB" || r.Locations[2].Seconds != h {
		t.Errorf("locations = %+v", r.Locations)
	}

	// A period starting mid-connection counts only the part inside it.
	r = buildVPNReport(ch, 9*h, 12*h, nil)
	if len(r.Sessions) != 2 || r.Sessions[1].Seconds != h || r.Tracked != "3 h" {
		t.Errorf("clipped = %+v, %s", r.Sessions, r.Tracked)
	}

	// Agent offline since 11 h: the last connection ended then, none is current.
	r = buildVPNReport(ch, 0, 12*h, map[string]int64{"Local agent": 11 * h})
	if r.Current != nil || r.Sessions[0].Open || r.Sessions[0].Seconds != h {
		t.Errorf("offline: current %+v, latest %+v", r.Current, r.Sessions[0])
	}

	if r := buildVPNReport(nil, 0, 12*h, nil); len(r.Sessions) != 0 || r.Current != nil || r.Tracked != "0 s" {
		t.Errorf("empty = %+v", r)
	}
}

func TestVPNReportPage(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	admin := e.client(t)
	login(t, e, admin, "admin")

	id, _ := e.st.CreateAgent(ctx, "Local agent", "http://127.0.0.1:1", "local", false)
	_ = e.st.MarkAgentSeen(ctx, id, &store.AgentHealth{Region: "local-gb", PublicIP: "203.0.113.1", Country: "GB", City: "London"})
	_ = e.st.MarkAgentSeen(ctx, id, &store.AgentHealth{Region: "local-us", PublicIP: "203.0.113.2", Country: "US", City: "Denver"})

	res, _ := admin.Get(e.srv.URL + "/admin/vpn")
	p := body(t, res)
	for _, want := range []string{"<h1>VPN connections</h1>", "Totals by location", "Denver, US", "London, GB", "203.0.113.2",
		`<option value="all" selected>`, "in 2 countries", "Download CSV"} {
		if !strings.Contains(p, want) {
			t.Errorf("page lacks %q", want)
		}
	}

	res, _ = admin.Get(e.srv.URL + "/admin/vpn?days=7&format=csv")
	csv := body(t, res)
	if !strings.HasPrefix(res.Header.Get("Content-Type"), "text/csv") || !strings.HasPrefix(csv, "connected,ended,location") ||
		!strings.Contains(csv, "Denver, US") || strings.Count(csv, "\n") != 3 {
		t.Errorf("csv: %s", csv)
	}

	// The top-bar badge links admins here.
	res, _ = admin.Get(e.srv.URL + "/targets")
	if !strings.Contains(body(t, res), `<a href="/admin/vpn" id="location-badge"`) {
		t.Error("badge doesn't link to the report")
	}

	// Viewers can't open it.
	v := e.client(t)
	login(t, e, v, "viewer")
	res, _ = v.Get(e.srv.URL + "/admin/vpn")
	if b := body(t, res); res.StatusCode == http.StatusOK && strings.Contains(b, "Denver") {
		t.Error("viewer saw the VPN report")
	}
}
