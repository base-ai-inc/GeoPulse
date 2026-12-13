package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"geopulse/internal/store"
)

// fakeCheckerHandler stands in for the Python api-checker.
func fakeCheckerHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	switch r.URL.Path {
	case "/health":
		w.Write([]byte(`{"ok":true}`))
	case "/youtube/videos":
		w.Write([]byte(`{"quota_units":1,"videos":[{"id":"AAAAAAAAAA1","found":true,"title":"Côte d'Ivoire <test>","privacy_status":"public",
			"upload_status":"processed","embeddable":true,"region_restriction":{"allowed":null,"blocked":["CI","DE"]}}]}`))
	case "/youtube/search-channels":
		w.Write([]byte(`{"quota_units":101,"channels":[{"id":"UCaaaaaaaaaaaaaaaaaaaaaa","found":true,"title":"Example Channel","handle":"@example"}]}`))
	case "/youtube/resolve-channel":
		w.Write([]byte(`{"quota_units":1,"channel":{"id":"UCaaaaaaaaaaaaaaaaaaaaaa","found":true,"title":"Example Channel","handle":"@example"}}`))
	case "/twitch/test":
		if r.Header.Get("X-Twitch-Client-Secret") == "badsecret0123" {
			w.WriteHeader(http.StatusBadGateway)
			w.Write([]byte(`{"quota_units":1,"error":{"upstream_status":403,"reason":"twitch_auth","message":"Twitch rejected the client ID or secret"}}`))
			return
		}
		w.Write([]byte(`{"ok":true,"sample_found":true,"quota_units":2}`))
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func body(t *testing.T, res *http.Response) string {
	t.Helper()
	b, _ := io.ReadAll(res.Body)
	res.Body.Close()
	return string(b)
}

func sessionCSRF(t *testing.T, e *testEnv, c *http.Client) string {
	t.Helper()
	res, err := c.Get(e.srv.URL + "/targets")
	if err != nil {
		t.Fatal(err)
	}
	html := body(t, res)
	i := strings.Index(html, `name="csrf-token" content="`)
	if i < 0 {
		t.Fatal("no csrf meta")
	}
	rest := html[i+len(`name="csrf-token" content="`):]
	return rest[:strings.Index(rest, `"`)]
}

func postForm(t *testing.T, c *http.Client, u, csrf string, v url.Values) *http.Response {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, u, strings.NewReader(v.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("X-CSRF-Token", csrf)
	req.Header.Set("HX-Request", "true")
	res, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func TestAddCheckAndDetailFlow(t *testing.T) {
	e := newTestEnv(t)
	c := e.client(t)
	login(t, e, c, "admin")
	csrf := sessionCSRF(t, e, c)

	// Live detection badges.
	html := body(t, postForm(t, c, e.srv.URL+"/targets/detect", csrf, url.Values{"lines": {"youtu.be/AAAAAAAAAA1\nMammoth Club\nhttps://example.com/x"}}))
	for _, want := range []string{"YouTube · video", "YouTube · channel name → search", "Not recognised"} {
		if !strings.Contains(html, want) {
			t.Fatalf("detect output missing %q:\n%s", want, html)
		}
	}

	// Add: the video is added, the channel name needs a choice.
	res := postForm(t, c, e.srv.URL+"/targets/add", csrf, url.Values{"lines": {"youtu.be/AAAAAAAAAA1\nExample Channel"}, "tags": {"launch"}})
	if res.Header.Get("HX-Trigger") != "targets-changed" {
		t.Fatal("missing HX-Trigger")
	}
	html = body(t, res)
	if !strings.Contains(html, "add-added") || !strings.Contains(html, "This one") {
		t.Fatalf("add output:\n%s", html)
	}
	// The video title is escaped in the HTML.
	if strings.Contains(html, "<test>") {
		t.Fatal("unescaped title in output")
	}

	html = body(t, postForm(t, c, e.srv.URL+"/targets/confirm-channel", csrf, url.Values{"channel_id": {"UCaaaaaaaaaaaaaaaaaaaaaa"}, "input": {"Example Channel"}}))
	if !strings.Contains(html, "add-added") {
		t.Fatalf("confirm output:\n%s", html)
	}

	rows, _ := e.st.ListTargets(context.Background(), false)
	if len(rows) != 2 {
		t.Fatalf("expected 2 targets, got %d", len(rows))
	}
	var videoID int64
	for _, r := range rows {
		if r.Kind == "video" {
			videoID = r.ID
		}
	}

	// Check via the JSON API (queued as a job), then again: second time is skipped – too soon.
	for i, want := range []string{"warn", "skipped"} {
		res := postJSON(t, c, e.srv.URL+"/api/targets/check", csrf, `{"ids":[`+strconv.FormatInt(videoID, 10)+`]}`)
		var out struct {
			JobID int64 `json:"job_id"`
		}
		json.Unmarshal([]byte(body(t, res)), &out)
		snap := waitJob(t, c, e.srv.URL, out.JobID)
		if len(snap.Tasks) != 1 {
			t.Fatalf("check #%d: %+v", i, snap)
		}
		tk := snap.Tasks[0]
		got := tk.ResultStatus
		if tk.Status == "skipped" {
			got = "skipped"
		}
		if got != want {
			t.Fatalf("check #%d: want %s, got %+v", i, want, tk)
		}
		if want == "skipped" && !strings.Contains(tk.Summary, "too soon") {
			t.Fatalf("skip reason: %q", tk.Summary)
		}
	}

	// Detail page shows the geo matrix with blocked countries.
	res, _ = c.Get(e.srv.URL + "/targets/" + strconv.FormatInt(videoID, 10))
	html = body(t, res)
	if res.StatusCode != 200 || !strings.Contains(html, "Available in <strong>247</strong> of 249") || !strings.Contains(html, "DE · Germany") {
		t.Fatalf("detail page (%d) missing geo data", res.StatusCode)
	}

	// Admin page renders credentials and quota (1 + 101 + 1 + 1 = 104 units).
	res, _ = c.Get(e.srv.URL + "/admin")
	html = body(t, res)
	if !strings.Contains(html, "••••TEST") || !strings.Contains(html, "<strong>104</strong>") || !strings.Contains(html, "api-checker reachable") {
		t.Fatal("admin page missing credential hint, quota or checker status")
	}
}

func TestViewerCannotAddTargets(t *testing.T) {
	e := newTestEnv(t)
	c := e.client(t)
	login(t, e, c, "viewer")
	csrf := sessionCSRF(t, e, c)
	res := postForm(t, c, e.srv.URL+"/targets/add", csrf, url.Values{"lines": {"youtu.be/AAAAAAAAAA1"}})
	res.Body.Close()
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("viewer add: got %d", res.StatusCode)
	}
}

func TestLimitsFloorEnforced(t *testing.T) {
	e := newTestEnv(t)
	c := e.client(t)
	login(t, e, c, "admin")
	csrf := sessionCSRF(t, e, c)
	res := postForm(t, c, e.srv.URL+"/admin/limits", csrf, url.Values{
		"min_recheck_minutes": {"1"}, "sweep_count": {"25"}, "youtube_quota_daily": {"10000"}, "quota_alarm_pct": {"80"},
	})
	html := body(t, res)
	if res.StatusCode != http.StatusBadRequest || !strings.Contains(html, "between 5 and 1440") {
		t.Fatalf("expected floor validation error, got %d", res.StatusCode)
	}
}

func postJSON(t *testing.T, c *http.Client, u, csrf, payload string) *http.Response {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, u, strings.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-CSRF-Token", csrf)
	res, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

type jobSnap struct {
	Job struct {
		ID         int64            `json:"id"`
		Status     string           `json:"status"`
		FinishedAt *int64           `json:"finished_at"`
		Counts     store.TaskCounts `json:"counts"`
	} `json:"job"`
	Tasks []store.TaskView `json:"tasks"`
}

// waitJob polls the job API until the job has finished.
func waitJob(t *testing.T, c *http.Client, base string, id int64) jobSnap {
	t.Helper()
	if id == 0 {
		t.Fatal("no job id")
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		res, err := c.Get(base + "/api/jobs/" + strconv.FormatInt(id, 10))
		if err != nil {
			t.Fatal(err)
		}
		var snap jobSnap
		json.Unmarshal([]byte(body(t, res)), &snap)
		if snap.Job.FinishedAt != nil {
			return snap
		}
		if time.Now().After(deadline) {
			t.Fatalf("job %d did not finish: %+v", id, snap)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
