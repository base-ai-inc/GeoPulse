package agent

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"geopulse/internal/agentproto"
)

var secret = []byte("test-secret-test-secret-test-secret!")

func newTestAgent(t *testing.T, render []string) *httptest.Server {
	t.Helper()
	a := New(Config{Secret: secret, Region: "test", Version: "t", RenderCmd: render,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	a.allowAny = true
	a.http = newHTTPClient(true)
	srv := httptest.NewServer(a.Handler())
	t.Cleanup(srv.Close)
	return srv
}

func call(t *testing.T, base string, req agentproto.CheckRequest) (int, agentproto.CheckResponse) {
	t.Helper()
	body, _ := json.Marshal(req)
	r, _ := http.NewRequest(http.MethodPost, base+"/check", bytes.NewReader(body))
	agentproto.SignRequest(r, secret, body, time.Now())
	res, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var out agentproto.CheckResponse
	json.NewDecoder(res.Body).Decode(&out)
	return res.StatusCode, out
}

func TestCheckURLAllowlist(t *testing.T) {
	ok := []string{"https://www.youtube.com/watch?v=x", "https://youtu.be/x", "https://m.facebook.com/page", "https://www.twitch.tv/x"}
	bad := []string{"http://www.youtube.com/", "https://evil.com/", "https://youtube.com.evil.com/", "https://notyoutube.com/",
		"https://127.0.0.1/", "https://[::1]/", "https://user:pw@youtube.com/", "https://youtube.com:8443/", "file:///etc/passwd", "gopher://x"}
	for _, u := range ok {
		if _, err := checkURL(u); err != nil {
			t.Errorf("%s rejected: %v", u, err)
		}
	}
	for _, u := range bad {
		if _, err := checkURL(u); err == nil {
			t.Errorf("%s accepted", u)
		}
	}
}

func TestPublicOnlyDialer(t *testing.T) {
	for _, a := range []string{"127.0.0.1:443", "10.1.2.3:443", "192.168.1.1:443", "169.254.169.254:80", "[::1]:443", "100.64.0.1:443", "0.0.0.0:443"} {
		if err := publicOnly("tcp", a, nil); err == nil {
			t.Errorf("%s allowed", a)
		}
	}
	if err := publicOnly("tcp", "142.250.80.14:443", nil); err != nil {
		t.Errorf("public refused: %v", err)
	}
}

func TestUnsignedAndBadRequestsRejected(t *testing.T) {
	srv := newTestAgent(t, nil)
	res, _ := http.Post(srv.URL+"/check", "application/json", strings.NewReader(`{}`))
	if res.StatusCode != http.StatusUnauthorized {
		t.Errorf("unsigned: %d", res.StatusCode)
	}
	res, _ = http.Get(srv.URL + "/health")
	if res.StatusCode != http.StatusUnauthorized {
		t.Errorf("unsigned health: %d", res.StatusCode)
	}
	res, _ = http.Get(srv.URL + "/healthz")
	if res.StatusCode != http.StatusOK {
		t.Errorf("healthz: %d", res.StatusCode)
	}
	// The real allowlist applies when allowAny is off.
	a := New(Config{Secret: secret, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	s2 := httptest.NewServer(a.Handler())
	defer s2.Close()
	code, _ := call(t, s2.URL, agentproto.CheckRequest{URL: "https://evil.example/", CheckTypes: []string{"reachability"}})
	if code != http.StatusBadRequest {
		t.Errorf("non-platform URL: %d", code)
	}
}

func TestReachability(t *testing.T) {
	site := http.NewServeMux()
	site.HandleFunc("/ok", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `<html>"playabilityStatus":{"status":"OK"}</html>`)
	})
	site.HandleFunc("/gone", func(w http.ResponseWriter, r *http.Request) { http.Error(w, "nope", 404) })
	site.HandleFunc("/blocked", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"status":"UNPLAYABLE","reason":"The uploader has not made this video available in your country"}`)
	})
	site.HandleFunc("/redir", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/ok", http.StatusFound) })
	target := httptest.NewServer(site)
	defer target.Close()
	srv := newTestAgent(t, nil)

	cases := map[string]struct{ status, summary string }{
		"/ok":      {"ok", "Reachable"},
		"/gone":    {"fail", "Not found"},
		"/blocked": {"fail", "Not available in this country"},
		"/redir":   {"ok", "Reachable"},
	}
	for path, want := range cases {
		code, out := call(t, srv.URL, agentproto.CheckRequest{URL: target.URL + path, Platform: "youtube", CheckTypes: []string{"reachability"}})
		if code != 200 || len(out.Results) != 1 {
			t.Fatalf("%s: %d %+v", path, code, out)
		}
		r := out.Results[0]
		if r.Status != want.status || !strings.HasPrefix(r.Summary, want.summary) {
			t.Errorf("%s: got %s %q", path, r.Status, r.Summary)
		}
	}
}

// TestHelperRender stands in for the Node worker when run as a subprocess.
func TestHelperRender(t *testing.T) {
	if os.Getenv("GEOPULSE_RENDER_HELPER") == "" {
		t.Skip("helper process")
	}
	var in renderInput
	json.NewDecoder(os.Stdin).Decode(&in)
	out := map[string]any{"ok": true, "http_status": 200, "final_url": in.URL, "load_ms": 1234, "blocked_media": 7,
		"screenshot": "/9j/4AAQ", "headed": in.Headed, "console_errors": []string{}}
	if strings.Contains(in.URL, "private") {
		out["playability"] = map[string]string{"status": "LOGIN_REQUIRED", "reason": "This video is private"}
	}
	fmt.Println("some library noise")
	json.NewEncoder(os.Stdout).Encode(out)
	os.Exit(0)
}

func TestRender(t *testing.T) {
	t.Setenv("GEOPULSE_RENDER_HELPER", "1")
	srv := newTestAgent(t, []string{os.Args[0], "-test.run=TestHelperRender"})
	code, out := call(t, srv.URL, agentproto.CheckRequest{URL: "https://www.youtube.com/watch?v=abc", Platform: "youtube",
		CheckTypes: []string{"render"}, Headed: true})
	if code != 200 || len(out.Results) != 1 {
		t.Fatalf("%d %+v", code, out)
	}
	r := out.Results[0]
	if r.Status != "ok" || r.LatencyMS != 1234 || len(r.ScreenshotJPG) == 0 {
		t.Errorf("render: %+v", r)
	}
	if r.Details["headed"] != false || r.Details["headed_refused"] == nil {
		t.Errorf("headed should be refused by default: %+v", r.Details)
	}
	_, out = call(t, srv.URL, agentproto.CheckRequest{URL: "https://www.youtube.com/watch?v=private", Platform: "youtube", CheckTypes: []string{"render"}})
	if r := out.Results[0]; r.Status != "warn" || !strings.Contains(r.Summary, "private") {
		t.Errorf("playability: %s %q", r.Status, r.Summary)
	}
}
