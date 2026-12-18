package server

import (
	"context"
	"strings"
	"testing"

	"geopulse/internal/store"
)

func TestLocationBadge(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	admin := e.client(t)
	login(t, e, admin, "admin")

	// No local agent: no badge, and the poll returns nothing.
	res, _ := admin.Get(e.srv.URL + "/targets")
	if strings.Contains(body(t, res), "location-badge") {
		t.Fatal("badge shown without a local agent")
	}

	id, err := e.st.CreateAgent(ctx, "Local agent", "http://127.0.0.1:1", "local", false)
	if err != nil {
		t.Fatal(err)
	}
	// Created but never reached: location unknown.
	res, _ = admin.Get(e.srv.URL + "/partials/location")
	if p := body(t, res); !strings.Contains(p, "loc-badge unknown") {
		t.Errorf("unreached agent: %s", p)
	}

	_ = e.st.MarkAgentSeen(ctx, id, &store.AgentHealth{Region: "local-gb", PublicIP: "203.0.113.9", Country: "GB", City: "London", State: "England"})
	res, _ = admin.Get(e.srv.URL + "/targets")
	p := body(t, res)
	if !strings.Contains(p, "VPN: London, England, GB") || !strings.Contains(p, `<a href="/admin/vpn" id="location-badge" class="loc-badge"`) {
		t.Error("admin top bar lacks the linked location")
	}
	if strings.Contains(p, "&lt;a href") || strings.Contains(p, "&lt;span") {
		t.Error("badge markup was escaped into text")
	}
	if strings.Contains(p, "203.0.113.9") {
		t.Error("top bar must not show the public IP")
	}

	// The VPN moves: the poll picks it up.
	_ = e.st.MarkAgentSeen(ctx, id, &store.AgentHealth{Region: "local-us", Country: "US", City: "Denver"})
	_ = e.st.MarkAgentSeen(ctx, id, &store.AgentHealth{Region: "local-us", Country: "US", City: "Denver", PublicIP: "203.0.113.5"})
	_ = e.st.MarkAgentSeen(ctx, id, &store.AgentHealth{Region: "local-us", Country: "US", City: "Denver", PublicIP: "203.0.113.6"}) // reconnect
	res, _ = admin.Get(e.srv.URL + "/partials/location")
	if p := body(t, res); !strings.Contains(p, "VPN: Denver, US") || !strings.Contains(p, `hx-trigger="every 60s"`) {
		t.Errorf("poll after move: %s", p)
	}

	// Viewers see it too, but not as a link to Admin.
	viewer := e.client(t)
	login(t, e, viewer, "viewer")
	res, _ = viewer.Get(e.srv.URL + "/dashboard")
	if p := body(t, res); !strings.Contains(p, `<span id="location-badge" class="loc-badge"`) || !strings.Contains(p, "VPN: Denver, US") || strings.Contains(p, `href="/admin/vpn"`) {
		t.Error("viewer: want the location without the Admin link")
	}

	// Admin → Region agents lists the moves, newest first.
	res, _ = admin.Get(e.srv.URL + "/admin")
	p = body(t, res)
	i, j := strings.Index(p, "Location history"), strings.Index(p, "Test from another country")
	if i < 0 || j < i {
		t.Fatal("no Location history card")
	}
	card := p[i:j]
	if d, l := strings.Index(card, "Denver, US"), strings.Index(card, "from London, England, GB"); d < 0 || l < d || !strings.Contains(card, ">now<") {
		t.Errorf("location history card: %s", card)
	}
	if !strings.Contains(card, `<table class="table" data-sortable>`) || !strings.Contains(card, `<th data-sort="num" aria-sort="descending">Connected</th>`) ||
		!strings.Contains(card, `<td data-value="`) {
		t.Errorf("location history not sortable: %s", card)
	}
	if !strings.Contains(card, "reconnected · new IP (was 203.0.113.5)") {
		t.Errorf("no reconnect row: %s", card)
	}

	// Offline agent.
	_ = e.st.SetAgentStatus(ctx, id, "offline", "connection refused")
	res, _ = admin.Get(e.srv.URL + "/partials/location")
	if p := body(t, res); !strings.Contains(p, "VPN: local agent offline") {
		t.Errorf("offline: %s", p)
	}

	// Signed out: the poll is refused.
	anon := e.client(t)
	res, _ = anon.Get(e.srv.URL + "/partials/location")
	if p := body(t, res); strings.Contains(p, "Denver") {
		t.Error("signed-out request got the location")
	}
}

func TestHumanDuration(t *testing.T) {
	for sec, want := range map[int64]string{-5: "0 s", 45: "45 s", 720: "12 min", 3600: "1 h", 11520: "3 h 12 min", 86400: "1 d", 187200: "2 d 4 h"} {
		if got := humanDuration(sec); got != want {
			t.Errorf("humanDuration(%d) = %q, want %q", sec, got, want)
		}
	}
}

func TestSortAgentsBySeen(t *testing.T) {
	at := func(v int64) *int64 { return &v }
	a := []store.Agent{
		{Name: "never"}, {Name: "old", LastSeenAt: at(100)},
		{Name: "new", LastSeenAt: at(300)}, {Name: "mid", LastSeenAt: at(200)},
	}
	sortAgentsBySeen(a)
	var got []string
	for _, x := range a {
		got = append(got, x.Name)
	}
	if strings.Join(got, ",") != "new,mid,old,never" {
		t.Fatalf("order = %v", got)
	}
}
