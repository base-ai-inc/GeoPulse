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
	"sync/atomic"
	"testing"

	"geopulse/internal/agentproto"
)

const testAgentSecret = "agent-secret-agent-secret-agent-secret!!"

// fakeAgent verifies signatures like a real agent and returns canned results.
func fakeAgent(t *testing.T) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	v := agentproto.NewVerifier([]byte(testAgentSecret))
	var checks atomic.Int32
	mux := http.NewServeMux()
	verify := func(w http.ResponseWriter, r *http.Request) ([]byte, bool) {
		body, _ := io.ReadAll(r.Body)
		if err := v.Verify(r.Header, body); err != nil {
			http.Error(w, `{"error":"`+err.Error()+`"}`, http.StatusUnauthorized)
			return nil, false
		}
		return body, true
	}
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		if _, ok := verify(w, r); !ok {
			return
		}
		json.NewEncoder(w).Encode(agentproto.Health{Region: "lhr", PublicIP: "203.0.113.7", Country: "GB", City: "London", Version: "t", Render: true})
	})
	mux.HandleFunc("POST /check", func(w http.ResponseWriter, r *http.Request) {
		body, ok := verify(w, r)
		if !ok {
			return
		}
		checks.Add(1)
		var req agentproto.CheckRequest
		json.Unmarshal(body, &req)
		if !strings.HasPrefix(req.URL, "https://www.youtube.com/watch?v=") {
			t.Errorf("agent asked to load %q", req.URL)
		}
		res := agentproto.CheckResult{CheckType: req.CheckTypes[0], Status: "ok", Summary: "Reachable (HTTP 200, 120 ms)", HTTPCode: 200, LatencyMS: 120,
			Details: map[string]any{"final_url": req.URL}}
		if req.CheckTypes[0] == "render" {
			res.Summary = "Rendered in 900 ms"
			res.Details["blocked_media_requests"] = 12
			res.ScreenshotJPG = []byte{0xFF, 0xD8, 0xFF, 0xE0, 0, 0x10, 'J', 'F', 'I', 'F'}
		}
		json.NewEncoder(w).Encode(agentproto.CheckResponse{Region: "lhr", PublicIP: "203.0.113.7", Results: []agentproto.CheckResult{res}})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv, &checks
}

func TestRegionalRunThroughAgent(t *testing.T) {
	e := newTestEnv(t)
	c := e.client(t)
	login(t, e, c, "admin")
	csrf := sessionCSRF(t, e, c)
	ag, calls := fakeAgent(t)

	// Register: http is fine for loopback; the first ping fills in region and location.
	res := postForm(t, c, e.srv.URL+"/admin/agents", csrf, url.Values{"base_url": {ag.URL}, "name": {"Test London"}})
	res.Body.Close()
	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("add agent: %d", res.StatusCode)
	}
	res, _ = c.Get(e.srv.URL + "/admin")
	html := body(t, res)
	for _, want := range []string{"Test London", "<code>lhr</code>", "London, GB", "203.0.113.7", ">online<"} {
		if !strings.Contains(html, want) {
			t.Errorf("admin agents tab missing %q", want)
		}
	}
	// Remote plain-http agents are refused.
	res = postForm(t, c, e.srv.URL+"/admin/agents", csrf, url.Values{"base_url": {"http://agents.example.com"}})
	if b := body(t, res); res.StatusCode != http.StatusBadRequest || !strings.Contains(b, "Use https for agents outside this machine") {
		t.Errorf("remote http agent: %d", res.StatusCode)
	}

	run := func() jobSnap {
		res := postJSON(t, c, e.srv.URL+"/api/jobs", csrf, `{"lines":"https://youtu.be/AAAAAAAAAA1","check_types":["reachability","render"]}`)
		var out struct {
			JobID int64 `json:"job_id"`
			Error string
		}
		json.Unmarshal([]byte(body(t, res)), &out)
		return waitJob(t, c, e.srv.URL, out.JobID)
	}
	snap := run()
	if snap.Job.Counts.OK != 2 || snap.Job.Counts.Total != 2 {
		t.Fatalf("regional run: %+v %+v", snap.Job.Counts, snap.Tasks)
	}
	for _, tk := range snap.Tasks {
		if tk.Region != "lhr" {
			t.Errorf("task region %q", tk.Region)
		}
	}
	if calls.Load() != 2 {
		t.Errorf("agent got %d checks", calls.Load())
	}

	// Detail page shows the regional results and the screenshot.
	targetID := snap.Tasks[0].TargetID
	res, _ = c.Get(e.srv.URL + "/targets/" + strconv.FormatInt(targetID, 10))
	html = body(t, res)
	if !strings.Contains(html, "Rendered in 900 ms") || !strings.Contains(html, "12 media requests blocked") {
		t.Error("detail page missing regional results")
	}
	i := strings.Index(html, `src="/screenshots/`)
	if i < 0 {
		t.Fatal("no screenshot on detail page")
	}
	shot := html[i+5 : i+5+strings.Index(html[i+5:], `"`)]
	res, _ = c.Get(e.srv.URL + shot)
	b := body(t, res)
	if res.StatusCode != 200 || res.Header.Get("Content-Type") != "image/jpeg" || !strings.HasPrefix(b, "\xFF\xD8") {
		t.Errorf("screenshot: %d %s", res.StatusCode, res.Header.Get("Content-Type"))
	}

	// Within the re-check interval both regional tasks are skipped without calling the agent.
	snap = run()
	if snap.Job.Counts.Skipped != 2 || calls.Load() != 2 {
		t.Errorf("second run: %+v, agent calls %d", snap.Job.Counts, calls.Load())
	}

	// Viewers can't see Admin but can see screenshots.
	v := e.client(t)
	login(t, e, v, "viewer")
	if got := status(t, v, e.srv.URL+shot); got != http.StatusOK {
		t.Errorf("viewer screenshot: %d", got)
	}
	if got := status(t, v, e.srv.URL+"/screenshots/999999"); got != http.StatusNotFound {
		t.Errorf("missing screenshot: %d", got)
	}
}

func TestAgentWithWrongSecretIsDown(t *testing.T) {
	e := newTestEnv(t)
	c := e.client(t)
	login(t, e, c, "admin")
	csrf := sessionCSRF(t, e, c)
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"error":"bad signature"}`, http.StatusUnauthorized)
	}))
	defer bad.Close()
	res := postForm(t, c, e.srv.URL+"/admin/agents", csrf, url.Values{"base_url": {bad.URL}})
	res.Body.Close()
	res, _ = c.Get(e.srv.URL + "/admin")
	html := body(t, res)
	if !strings.Contains(html, ">down<") || !strings.Contains(html, "GEOPULSE_AGENT_SECRET must match") {
		t.Error("agent with wrong secret should show as down with a hint")
	}
}

func TestVideoWithoutAPIKeyRunsRegionally(t *testing.T) {
	e := newTestEnv(t)
	if _, err := e.st.DB.Exec(`DELETE FROM credentials`); err != nil {
		t.Fatal(err)
	}
	c := e.client(t)
	login(t, e, c, "admin")
	csrf := sessionCSRF(t, e, c)
	ag, calls := fakeAgent(t)
	res := postForm(t, c, e.srv.URL+"/admin/agents", csrf, url.Values{"base_url": {ag.URL}})
	res.Body.Close()

	res = postJSON(t, c, e.srv.URL+"/api/jobs", csrf, `{"lines":"https://youtu.be/AAAAAAAAAA1","check_types":["reachability"]}`)
	var out struct {
		JobID int64 `json:"job_id"`
	}
	b := body(t, res)
	json.Unmarshal([]byte(b), &out)
	if out.JobID == 0 {
		t.Fatalf("no job without an API key: %s", b)
	}
	snap := waitJob(t, c, e.srv.URL, out.JobID)
	if snap.Job.Counts.OK != 1 || calls.Load() != 1 {
		t.Errorf("counts %+v, agent calls %d", snap.Job.Counts, calls.Load())
	}

	// GET /admin/agents lands on the agents tab instead of a 405.
	res, _ = c.Get(e.srv.URL + "/admin/agents")
	res.Body.Close()
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/admin#agents" {
		t.Errorf("GET /admin/agents: %d %s", res.StatusCode, res.Header.Get("Location"))
	}
}

// fakeFly answers like one Fly app with Machines in several regions: the
// region is whatever Fly-Prefer-Region asks for, except regions without a
// Machine, which Fly serves from the nearest one ("iad").
func fakeFly(t *testing.T, noMachine string) *httptest.Server {
	t.Helper()
	v := agentproto.NewVerifier([]byte(testAgentSecret))
	region := func(r *http.Request) string {
		got := r.Header.Get("Fly-Prefer-Region")
		if got == "" || got == noMachine {
			return "iad"
		}
		return got
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		if err := v.Verify(r.Header, nil); err != nil {
			http.Error(w, "{}", http.StatusUnauthorized)
			return
		}
		json.NewEncoder(w).Encode(agentproto.Health{Region: region(r), PublicIP: "198.51.100.9", Version: "t", Render: true})
	})
	mux.HandleFunc("POST /check", func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if err := v.Verify(r.Header, b); err != nil {
			http.Error(w, "{}", http.StatusUnauthorized)
			return
		}
		var req agentproto.CheckRequest
		json.Unmarshal(b, &req)
		json.NewEncoder(w).Encode(agentproto.CheckResponse{Region: region(r), PublicIP: "198.51.100.9",
			Results: []agentproto.CheckResult{{CheckType: req.CheckTypes[0], Status: "ok", Summary: "Reachable from " + region(r), HTTPCode: 200}}})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func TestFlyRoutedAgents(t *testing.T) {
	e := newTestEnv(t)
	c := e.client(t)
	login(t, e, c, "admin")
	csrf := sessionCSRF(t, e, c)
	fly := fakeFly(t, "syd")
	ctx := context.Background()
	ids := map[string]int64{}
	for _, r := range []string{"lhr", "syd"} {
		id, err := e.st.CreateRoutedAgent(ctx, "Fly "+r, fly.URL, r)
		if err != nil {
			t.Fatal(err)
		}
		ids[r] = id
	}
	// Pinging the syd agent gets an answer from iad: it's marked down with a hint.
	for _, r := range []string{"lhr", "syd"} {
		res := postForm(t, c, e.srv.URL+"/admin/agents/"+strconv.FormatInt(ids[r], 10)+"/ping", csrf, url.Values{})
		res.Body.Close()
	}
	lhr, _ := e.st.AgentByID(ctx, ids["lhr"])
	syd, _ := e.st.AgentByID(ctx, ids["syd"])
	if lhr.Status != "online" || lhr.Region != "lhr" {
		t.Errorf("lhr: %+v", lhr)
	}
	if syd.Status != "down" || syd.Region != "syd" || !strings.Contains(syd.LastError, "Machine in syd") {
		t.Errorf("syd: %+v", syd)
	}
	res, _ := c.Get(e.srv.URL + "/admin")
	if html := body(t, res); !strings.Contains(html, "routed to Fly region <code>lhr</code>") || !strings.Contains(html, "Fly.io agents") {
		t.Error("admin page missing Fly routing info")
	}

	// A run in both regions: lhr is checked from lhr; syd's answer from iad is refused, not saved.
	res = postJSON(t, c, e.srv.URL+"/api/jobs", csrf, `{"lines":"https://youtu.be/AAAAAAAAAA1","check_types":["reachability"],"regions":["lhr","syd"]}`)
	var out struct {
		JobID int64 `json:"job_id"`
	}
	json.Unmarshal([]byte(body(t, res)), &out)
	snap := waitJob(t, c, e.srv.URL, out.JobID)
	for _, tk := range snap.Tasks {
		switch tk.Region {
		case "lhr":
			if tk.ResultStatus != "ok" || tk.Summary != "Reachable from lhr" {
				t.Errorf("lhr task: %+v", tk)
			}
		case "syd":
			if tk.ResultStatus == "ok" || !strings.Contains(tk.Summary+tk.Error, "Machine in syd") {
				t.Errorf("syd task should be refused: %+v", tk)
			}
		}
	}
	var n int
	e.st.DB.QueryRow(`SELECT COUNT(*) FROM check_results WHERE region = 'syd'`).Scan(&n)
	if n != 0 {
		t.Errorf("%d results saved under syd from another region", n)
	}

	// The Fly form validates its input.
	for _, f := range []url.Values{{"app": {"Bad_Name"}, "region": {"lhr"}}, {"app": {"geopulse-agents"}, "region": {"xyz"}}, {"app": {"geopulse-agents"}}} {
		res := postForm(t, c, e.srv.URL+"/admin/agents/fly", csrf, f)
		res.Body.Close()
		if res.StatusCode != http.StatusBadRequest {
			t.Errorf("fly form %v: %d", f, res.StatusCode)
		}
	}
}
