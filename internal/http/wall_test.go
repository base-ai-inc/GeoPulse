package server

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestWallSaveAndView(t *testing.T) {
	e := newTestEnv(t)
	c := e.client(t)
	login(t, e, c, "admin")
	csrf := sessionCSRF(t, e, c)

	form := url.Values{
		"cols":  {"2"},
		"rows":  {"1"},
		"title": {"News <live>", "Streamer"},
		"url":   {"https://www.youtube.com/watch?v=dQw4w9WgXcQ", "https://www.twitch.tv/SomeStreamer"},
	}
	res := postForm(t, c, e.srv.URL+"/admin/wall", csrf, form)
	res.Body.Close()
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/admin?ok=wall_saved#wall" {
		t.Fatalf("save: %d %s", res.StatusCode, res.Header.Get("Location"))
	}

	res, err := c.Get(e.srv.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	if got := res.Header.Get("Content-Security-Policy"); !strings.Contains(got, "frame-src https:") {
		t.Errorf("wall CSP lacks frame-src: %s", got)
	}
	html := body(t, res)
	host := strings.TrimPrefix(e.srv.URL, "http://")
	host = host[:strings.LastIndexByte(host, ':')]
	for _, want := range []string{
		`src="https://www.youtube.com/embed/dQw4w9WgXcQ?autoplay=1&amp;mute=1`,
		`parent=` + host,
		`News &lt;live&gt;`,
		`--cols: 2; --rows: 1`,
		`referrerpolicy="strict-origin-when-cross-origin"`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("wall page missing %q", want)
		}
	}
	// Other pages keep the strict policy (no frames).
	res, _ = c.Get(e.srv.URL + "/dashboard")
	res.Body.Close()
	if strings.Contains(res.Header.Get("Content-Security-Policy"), "frame-src") {
		t.Error("dashboard CSP allows frames")
	}
}

func TestWallRejectsBadLinks(t *testing.T) {
	e := newTestEnv(t)
	c := e.client(t)
	login(t, e, c, "admin")
	csrf := sessionCSRF(t, e, c)
	form := url.Values{
		"cols": {"1"}, "rows": {"3"},
		"title": {"a", "b", "c"},
		"url":   {"javascript:alert(1)", "@SomeNews", "https://example.com/ok"},
	}
	res := postForm(t, c, e.srv.URL+"/admin/wall", csrf, form)
	html := body(t, res)
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("got %d", res.StatusCode)
	}
	for _, want := range []string{"Panel 1: not a valid link", "https://example.com/ok"} {
		if !strings.Contains(html, want) {
			t.Errorf("missing %q", want)
		}
	}
	if strings.Contains(html, "Panel 2:") || strings.Contains(html, "Panel 3:") {
		t.Error("valid panel reported as a problem")
	}
	// Nothing was saved.
	res, _ = c.Get(e.srv.URL + "/view")
	if strings.Contains(body(t, res), "example.com") {
		t.Error("invalid wall was saved")
	}
}

func TestViewerSeesWallButCannotEdit(t *testing.T) {
	e := newTestEnv(t)
	c := e.client(t)
	login(t, e, c, "viewer")
	if got := status(t, c, e.srv.URL+"/view"); got != http.StatusOK {
		t.Fatalf("wall: %d", got)
	}
	csrf := sessionCSRF(t, e, c)
	res := postForm(t, c, e.srv.URL+"/admin/wall", csrf, url.Values{"cols": {"1"}, "rows": {"1"}, "url": {"https://example.com"}})
	res.Body.Close()
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("viewer save: %d", res.StatusCode)
	}
}

func TestWallHandleResolution(t *testing.T) {
	e := newTestEnv(t)
	c := e.client(t)
	login(t, e, c, "admin")
	csrf := sessionCSRF(t, e, c)
	form := url.Values{"cols": {"1"}, "rows": {"1"}, "title": {""}, "url": {"https://www.youtube.com/@example/live"}}
	res := postForm(t, c, e.srv.URL+"/admin/wall", csrf, form)
	res.Body.Close()
	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("save: %d", res.StatusCode)
	}
	res, _ = c.Get(e.srv.URL + "/view")
	html := body(t, res)
	for _, want := range []string{"embed/live_stream?channel=UCaaaaaaaaaaaaaaaaaaaaaa", "Example Channel"} {
		if !strings.Contains(html, want) {
			t.Errorf("missing %q", want)
		}
	}

	// Without a key the handle is refused with a way forward.
	if _, err := e.st.DB.Exec(`DELETE FROM credentials`); err != nil {
		t.Fatal(err)
	}
	res = postForm(t, c, e.srv.URL+"/admin/wall", csrf, form)
	if html := body(t, res); !strings.Contains(html, "@example needs a YouTube API key") {
		t.Errorf("no-key message missing (status %d)", res.StatusCode)
	}
}

func TestWallLoop(t *testing.T) {
	e := newTestEnv(t)
	c := e.client(t)
	login(t, e, c, "admin")
	csrf := sessionCSRF(t, e, c)
	// Panel 1 loops, panel 2 doesn't, panel 3 asks to but is live (ignored).
	form := url.Values{"cols": {"3"}, "rows": {"1"},
		"title": {"a", "b", "c"},
		"url":   {"https://youtu.be/dQw4w9WgXcQ", "https://youtu.be/AAAAAAAAAA1", "https://www.youtube.com/channel/UCaaaaaaaaaaaaaaaaaaaaaa"},
		"loop":  {"1", "", "1"}}
	res := postForm(t, c, e.srv.URL+"/admin/wall", csrf, form)
	res.Body.Close()
	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("save: %d", res.StatusCode)
	}
	res, _ = c.Get(e.srv.URL + "/view")
	html := body(t, res)
	if !strings.Contains(html, "dQw4w9WgXcQ?autoplay=1") || !strings.Contains(html, "loop=1&amp;playlist=dQw4w9WgXcQ") {
		t.Error("panel 1 should loop")
	}
	if strings.Contains(html, "playlist=AAAAAAAAAA1") || strings.Count(html, "loop=1") != 1 {
		t.Errorf("only panel 1 should loop (found %d)", strings.Count(html, "loop=1"))
	}
	// The admin form gets the saved loop flags back.
	res, _ = c.Get(e.srv.URL + "/admin")
	if !strings.Contains(body(t, res), "&#34;loop&#34;:true") {
		t.Error("admin form missing saved loop flag")
	}
}
