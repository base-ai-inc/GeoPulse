package agent

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"geopulse/internal/agentproto"
)

// fakeGeo is an IP-geo service whose answer the test changes, like a VPN
// app switching country.
type fakeGeo struct {
	mu      sync.Mutex
	country string
	ip      string
	fail    bool
	calls   atomic.Int32
}

func (g *fakeGeo) set(country, ip string, fail bool) {
	g.mu.Lock()
	g.country, g.ip, g.fail = country, ip, fail
	g.mu.Unlock()
}

func (g *fakeGeo) server(t *testing.T) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		g.calls.Add(1)
		g.mu.Lock()
		defer g.mu.Unlock()
		if g.fail {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		json.NewEncoder(w).Encode(map[string]string{"ip": g.ip, "country": g.country, "city": "City " + g.country, "region": "State " + g.country})
	}))
	t.Cleanup(srv.Close)
	return srv
}

func signedDo(t *testing.T, method, url string) agentproto.Health {
	t.Helper()
	var body []byte
	if method == http.MethodPost {
		body = []byte("{}")
	}
	r, _ := http.NewRequest(method, url, bytes.NewReader(body))
	agentproto.SignRequest(r, secret, body, time.Now())
	res, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("%s %s: %d", method, url, res.StatusCode)
	}
	var h agentproto.Health
	json.NewDecoder(res.Body).Decode(&h)
	return h
}

func TestAgentFollowsLocation(t *testing.T) {
	geo := &fakeGeo{}
	geo.set("US", "198.51.100.1", false)
	gs := geo.server(t)
	a := New(Config{Secret: secret, Region: agentproto.RegionFollowing, Version: "t", GeoIPURL: gs.URL, FollowLocation: true,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	a.allowAny = true
	a.http = newHTTPClient(true)
	srv := httptest.NewServer(a.Handler())
	t.Cleanup(srv.Close)

	h := signedDo(t, http.MethodGet, srv.URL+"/health")
	if h.Region != "local-us" || h.Country != "US" || !h.FollowsLocation {
		t.Fatalf("health: %+v", h)
	}
	// A second ping within two minutes doesn't look again.
	signedDo(t, http.MethodGet, srv.URL+"/health")
	if n := geo.calls.Load(); n != 1 {
		t.Fatalf("geo lookups = %d, want 1", n)
	}

	// The VPN app switches to Germany; "Detect location" sees it at once.
	geo.set("DE", "203.0.113.9", false)
	h = signedDo(t, http.MethodPost, srv.URL+"/locate")
	if h.Region != "local-de" || h.PublicIP != "203.0.113.9" || h.City != "City DE" || h.State != "State DE" {
		t.Fatalf("after switch: %+v", h)
	}

	// Checks report the country they ran from.
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "ok") }))
	t.Cleanup(target.Close)
	_, resp := call(t, srv.URL, agentproto.CheckRequest{URL: target.URL, Platform: "youtube", CheckTypes: []string{agentproto.CheckReachability}})
	if resp.Region != "local-de" || resp.Country != "DE" || len(resp.Results) != 1 || resp.Results[0].Status == "error" {
		t.Fatalf("check: %+v", resp)
	}

	// If the location can't be confirmed, checks refuse rather than mislabel.
	geo.set("FR", "192.0.2.1", true)
	signedDo(t, http.MethodPost, srv.URL+"/locate")
	_, resp = call(t, srv.URL, agentproto.CheckRequest{URL: target.URL, Platform: "youtube", CheckTypes: []string{agentproto.CheckReachability}})
	if resp.Region != "local" || len(resp.Results) != 1 || resp.Results[0].Status != "error" {
		t.Fatalf("unknown location: %+v", resp)
	}
}

func TestFixedRegionIgnoresLocation(t *testing.T) {
	geo := &fakeGeo{}
	geo.set("DE", "203.0.113.9", false)
	gs := geo.server(t)
	a := New(Config{Secret: secret, Region: "lhr", GeoIPURL: gs.URL, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	srv := httptest.NewServer(a.Handler())
	t.Cleanup(srv.Close)
	if h := signedDo(t, http.MethodGet, srv.URL+"/health"); h.Region != "lhr" || h.FollowsLocation || geo.calls.Load() != 0 {
		t.Fatalf("fixed region: %+v (lookups %d)", h, geo.calls.Load())
	}
}

func TestFollowRegionName(t *testing.T) {
	if agentproto.FollowRegion("DE") != "local-de" || agentproto.FollowRegion("") != "local" {
		t.Fatal("FollowRegion")
	}
}
