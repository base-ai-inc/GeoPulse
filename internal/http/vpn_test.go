package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"

	"geopulse/internal/agentproto"
)

// vpnAgent is a local agent whose country changes when the test "switches the VPN".
type vpnAgent struct {
	mu      sync.Mutex
	country string
}

func (a *vpnAgent) set(cc string) { a.mu.Lock(); a.country = cc; a.mu.Unlock() }

func (a *vpnAgent) health() agentproto.Health {
	a.mu.Lock()
	defer a.mu.Unlock()
	return agentproto.Health{Region: agentproto.FollowRegion(a.country), Country: a.country, City: "City " + a.country,
		PublicIP: "203.0.113.50", Version: "t", FollowsLocation: true}
}

func (a *vpnAgent) server(t *testing.T) *httptest.Server {
	v := agentproto.NewVerifier([]byte(testAgentSecret))
	mux := http.NewServeMux()
	ok := func(w http.ResponseWriter, r *http.Request) bool {
		body, _ := io.ReadAll(r.Body)
		if err := v.Verify(r.Header, body); err != nil {
			http.Error(w, "bad signature", http.StatusUnauthorized)
			return false
		}
		return true
	}
	hf := func(w http.ResponseWriter, r *http.Request) {
		if ok(w, r) {
			json.NewEncoder(w).Encode(a.health())
		}
	}
	mux.HandleFunc("GET /health", hf)
	mux.HandleFunc("POST /locate", hf)
	mux.HandleFunc("POST /check", func(w http.ResponseWriter, r *http.Request) {
		if !ok(w, r) {
			return
		}
		h := a.health()
		json.NewEncoder(w).Encode(agentproto.CheckResponse{Region: h.Region, PublicIP: h.PublicIP, Country: h.Country, City: h.City,
			Results: []agentproto.CheckResult{{CheckType: "reachability", Status: "ok", Summary: "Reachable (HTTP 200)", HTTPCode: 200, LatencyMS: 50}}})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func TestAgentFollowingVPN(t *testing.T) {
	e := newTestEnv(t)
	c := e.client(t)
	login(t, e, c, "admin")
	csrf := sessionCSRF(t, e, c)
	ag := &vpnAgent{}
	ag.set("US")
	srv := ag.server(t)

	res := postForm(t, c, e.srv.URL+"/admin/agents", csrf, url.Values{"base_url": {srv.URL}, "name": {"This PC"}})
	res.Body.Close()
	res, _ = c.Get(e.srv.URL + "/admin")
	if b := body(t, res); !strings.Contains(b, "<code>local-us</code>") || !strings.Contains(b, "follows this PC") || !strings.Contains(b, "Detect location") {
		t.Fatal("admin doesn't show the location-following agent")
	}

	run := func() jobSnap {
		res := postJSON(t, c, e.srv.URL+"/api/jobs", csrf, `{"lines":"https://youtu.be/AAAAAAAAAA1","check_types":["reachability"]}`)
		var out struct {
			JobID int64 `json:"job_id"`
		}
		json.Unmarshal([]byte(body(t, res)), &out)
		return waitJob(t, c, e.srv.URL, out.JobID)
	}

	// The VPN switches to Germany before GeoPulse notices: the task queued
	// for local-us is refused rather than filed under the wrong country.
	ag.set("DE")
	snap := run()
	if snap.Job.Counts.Failed != 1 || !strings.Contains(snap.Tasks[0].Error, "now in region local-de") {
		t.Fatalf("moved agent: %+v %+v", snap.Job.Counts, snap.Tasks)
	}
	list, _ := e.st.ListAgents(context.Background())
	if len(list) != 1 || list[0].Region != "local-de" || list[0].Country != "DE" {
		t.Fatalf("agent not moved: %+v", list)
	}

	// Run again: it's checked from Germany and the result says so.
	snap = run()
	if snap.Job.Counts.OK != 1 || snap.Tasks[0].Region != "local-de" {
		t.Fatalf("second run: %+v %+v", snap.Job.Counts, snap.Tasks)
	}
	res, _ = c.Get(e.srv.URL + "/targets/" + strconv.FormatInt(snap.Tasks[0].TargetID, 10))
	if b := body(t, res); !strings.Contains(b, "<code>local-de</code> <span class=\"small\">City DE, DE</span>") {
		t.Error("detail page doesn't show where the check ran")
	}

	// "Detect location" after switching to France.
	ag.set("FR")
	res = postForm(t, c, e.srv.URL+"/admin/agents/"+strconv.FormatInt(list[0].ID, 10)+"/locate", csrf, url.Values{})
	res.Body.Close()
	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("locate: %d", res.StatusCode)
	}
	list, _ = e.st.ListAgents(context.Background())
	if list[0].Region != "local-fr" {
		t.Fatalf("after locate: %+v", list[0])
	}
}
