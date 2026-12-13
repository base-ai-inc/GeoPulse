package checks

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"geopulse/internal/checker"
	"geopulse/internal/crypto"
	"geopulse/internal/parse"
	"geopulse/internal/store"
)

// platformChecker serves recorded api-checker answers for phase 9 platforms.
func platformChecker(t *testing.T, seen *[]string) *httptest.Server {
	t.Helper()
	reply := func(w http.ResponseWriter, code int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		json.NewEncoder(w).Encode(v)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-token-0123456789" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		body, _ := io.ReadAll(r.Body)
		b := string(body)
		*seen = append(*seen, r.URL.Path)
		switch r.URL.Path {
		case "/oembed":
			switch {
			case strings.Contains(b, "tiktok"):
				reply(w, 200, map[string]any{"oembed": map[string]any{"found": true, "title": "Big news", "author_name": "Mammoth Club",
					"thumbnail_url": "https://p16.tiktokcdn.com/x.jpg", "resolved_url": "https://www.tiktok.com/@mammothclub/video/7234567890123456789"}, "quota_units": 2})
			case strings.Contains(b, "/status/111"):
				reply(w, 200, map[string]any{"oembed": map[string]any{"found": false, "code": 403}, "quota_units": 1})
			case strings.Contains(b, "/status/222"):
				reply(w, 200, map[string]any{"oembed": map[string]any{"found": true, "author_name": "Mammoth Club"}, "quota_units": 1})
			case strings.Contains(b, "/status/333"):
				reply(w, 502, map[string]any{"error": map[string]any{"upstream_status": 429, "reason": "x_rate_limited", "message": "rate limit reached"}, "quota_units": 1})
			default:
				reply(w, 200, map[string]any{"oembed": map[string]any{"found": false, "code": 404}, "quota_units": 1})
			}
		case "/instagram/oembed":
			if r.Header.Get("X-Meta-Token") != "1234567890|0123456789abcdef0123456789abcdef" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			reply(w, 200, map[string]any{"oembed": map[string]any{"found": true, "author_name": "mammothclub"}, "quota_units": 1})
		case "/twitch/check":
			if r.Header.Get("X-Twitch-Client-Id") != "clientid0123456789" || r.Header.Get("X-Twitch-Client-Secret") != "secret0123456789" {
				reply(w, 502, map[string]any{"error": map[string]any{"upstream_status": 403, "reason": "twitch_auth", "message": "Twitch rejected the client ID or secret"}, "quota_units": 1})
				return
			}
			switch {
			case strings.Contains(b, `"channel"`):
				reply(w, 200, map[string]any{"channel": map[string]any{"found": true, "login": "mammothclub", "display_name": "MammothClub", "live": true, "stream_title": "Launch party"}, "quota_units": 3})
			case strings.Contains(b, `"video"`):
				reply(w, 200, map[string]any{"video": map[string]any{"found": true, "id": "2012345678", "title": "Old VOD", "viewable": "private"}, "quota_units": 2})
			default:
				reply(w, 200, map[string]any{"clip": map[string]any{"found": false, "id": "Slug"}, "quota_units": 2})
			}
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func newPlatformService(t *testing.T) (*Service, *store.Store, *crypto.Box, *[]string) {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "p.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	k, _ := crypto.GenerateKey()
	key, _ := crypto.ParseKey(k)
	box, _ := crypto.NewBox(key)
	var seen []string
	srv := platformChecker(t, &seen)
	return NewService(st, box, checker.New(srv.URL, "test-token-0123456789"), slog.New(slog.NewTextHandler(io.Discard, nil))), st, box, &seen
}

func addTarget(t *testing.T, st *store.Store, line string) int64 {
	t.Helper()
	d := parse.Detect(line)
	if !d.OK() {
		t.Fatalf("detect %s: %s", line, d.Error)
	}
	id, _, err := st.UpsertTarget(context.Background(), store.Target{Platform: d.Platform, Kind: d.TargetKind(), ExternalID: d.ID, URL: d.URL, DisplayName: d.Label()})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestAPICheckable(t *testing.T) {
	cases := []struct {
		line string
		want bool
	}{
		{"https://www.tiktok.com/@mammothclub/video/7234567890123456789", true},
		{"https://www.tiktok.com/@mammothclub", true},
		{"https://vm.tiktok.com/ZMabc123/", true},
		{"https://vimeo.com/76979871", true},
		{"https://vimeo.com/showcase/1234567", false},
		{"https://x.com/mammothclub/status/1790000000000000000", true},
		{"https://x.com/mammothclub", false},
		{"https://www.instagram.com/reel/C1a2B3c4D5e/", true},
		{"https://www.instagram.com/mammothclub/", false},
		{"https://www.twitch.tv/mammothclub", true},
		{"https://clips.twitch.tv/FunnyClipSlug-abc123", true},
		{"https://www.youtube.com/watch?v=dQw4w9WgXcQ", true},
	}
	for _, c := range cases {
		d := parse.Detect(c.line)
		ok, why := APICheckable(d.Platform, d.TargetKind())
		if ok != c.want {
			t.Errorf("%s: checkable=%v (%s), want %v", c.line, ok, why, c.want)
		}
		if !ok && !strings.Contains(why, "reachability and render") {
			t.Errorf("%s: reason should point at the regional checks: %q", c.line, why)
		}
	}
}

func TestPlatformChecks(t *testing.T) {
	ctx := context.Background()
	svc, st, box, seen := newPlatformService(t)

	tiktok := addTarget(t, st, "https://vm.tiktok.com/ZMabc123/")
	protected := addTarget(t, st, "https://x.com/someone/status/111")
	xok := addTarget(t, st, "https://x.com/mammothclub/status/222")
	xlimit := addTarget(t, st, "https://x.com/mammothclub/status/333")
	vimeoGone := addTarget(t, st, "https://vimeo.com/1")
	xprofile := addTarget(t, st, "https://x.com/mammothclub")
	insta := addTarget(t, st, "https://www.instagram.com/p/C1a2B3c4D5e/")
	twitch := addTarget(t, st, "https://www.twitch.tv/MammothClub")

	// Without the Meta and Twitch apps, Instagram and Twitch are skipped.
	out, err := svc.CheckTargets(ctx, []int64{insta, twitch})
	if err != nil {
		t.Fatal(err)
	}
	for _, o := range out {
		if o.Status != StatusSkipped || !strings.Contains(o.Summary, "Admin → Credentials") {
			t.Fatalf("expected skipped for missing app: %+v", o)
		}
	}

	out, err = svc.CheckTargets(ctx, []int64{tiktok, protected, xok, xlimit, vimeoGone, xprofile})
	if err != nil {
		t.Fatal(err)
	}
	got := map[int64]Outcome{}
	for _, o := range out {
		got[o.TargetID] = o
	}
	if o := got[tiktok]; o.Status != StatusOK || o.Name != "Big news" {
		t.Errorf("tiktok: %+v", o)
	}
	if o := got[protected]; o.Status != StatusFail || !strings.Contains(o.Summary, "protected") {
		t.Errorf("protected X post: %+v", o)
	}
	if o := got[xok]; o.Status != StatusOK || o.Name != "X post by Mammoth Club" {
		t.Errorf("x ok: %+v", o)
	}
	if o := got[xlimit]; o.Status != StatusError || !strings.Contains(o.Summary, "X rate limit") {
		t.Errorf("x rate limit: %+v", o)
	}
	if o := got[vimeoGone]; o.Status != StatusFail || !strings.Contains(o.Summary, "Vimeo video not found") {
		t.Errorf("vimeo gone: %+v", o)
	}
	if o := got[xprofile]; o.Status != StatusSkipped {
		t.Errorf("x profile should have no API check: %+v", o)
	}
	for _, p := range *seen {
		if p != "/oembed" {
			t.Errorf("unexpected api-checker call %s", p)
		}
	}
	if len(*seen) != 5 {
		t.Errorf("api-checker calls = %d, want 5 (the profile makes none)", len(*seen))
	}

	// Stored results carry the issue codes the alert rules match on.
	r, err := st.LatestResult(ctx, protected, CheckTypeAPI)
	if err != nil || !strings.Contains(r.DetailsJSON, `"code":"private"`) {
		t.Fatalf("protected details: %v %+v", err, r)
	}
	tt, _ := st.TargetsByIDs(ctx, []int64{tiktok})
	if !strings.Contains(tt[0].MetaJSON, "resolved_url") {
		t.Errorf("tiktok meta should keep the resolved short link: %s", tt[0].MetaJSON)
	}

	// With the apps configured, Instagram and Twitch run.
	if _, err := st.ReplaceCredential(ctx, box, PlatformMeta, metaAppLabel, "0123456789abcdef0123456789abcdef", map[string]any{"app_id": "1234567890"}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SaveTwitchApp(ctx, checker.TwitchApp{ClientID: "clientid0123456789", Secret: "secret0123456789"}); err != nil {
		t.Fatal(err)
	}
	vod := addTarget(t, st, "https://www.twitch.tv/videos/2012345678")
	clip := addTarget(t, st, "https://clips.twitch.tv/Slug")
	out, err = svc.CheckTargets(ctx, []int64{insta, twitch, vod, clip})
	if err != nil {
		t.Fatal(err)
	}
	got = map[int64]Outcome{}
	for _, o := range out {
		got[o.TargetID] = o
	}
	if o := got[insta]; o.Status != StatusOK || o.Name != "Instagram post by mammothclub" {
		t.Errorf("instagram: %+v", o)
	}
	if o := got[twitch]; o.Status != StatusOK || !strings.Contains(o.Summary, "Live now: Launch party") || o.Name != "MammothClub" {
		t.Errorf("twitch channel: %+v", o)
	}
	if o := got[vod]; o.Status != StatusFail || !strings.Contains(o.Summary, "private") {
		t.Errorf("twitch vod: %+v", o)
	}
	if o := got[clip]; o.Status != StatusFail || !strings.Contains(o.Summary, "clip not found") {
		t.Errorf("twitch clip: %+v", o)
	}
	if n, _ := svc.MetaCallsThisHour(ctx); n != 1 {
		t.Errorf("instagram should count against the Meta budget: %d", n)
	}

	// A rejected Twitch secret is reported per target.
	if _, err := svc.SaveTwitchApp(ctx, checker.TwitchApp{ClientID: "clientid0123456789", Secret: "wrongsecret01234"}); err != nil {
		t.Fatal(err)
	}
	other := addTarget(t, st, "https://www.twitch.tv/othername")
	out, _ = svc.CheckTargets(ctx, []int64{other})
	if out[0].Status != StatusError || !strings.Contains(out[0].Summary, "Admin → Credentials") {
		t.Errorf("bad twitch secret: %+v", out[0])
	}
}

func TestValidateTwitchApp(t *testing.T) {
	if err := ValidateTwitchApp("abc", "secret0123456789"); err == nil {
		t.Error("short client ID accepted")
	}
	if err := ValidateTwitchApp("clientid0123456789", "has spaces in it!"); err == nil {
		t.Error("bad secret accepted")
	}
	if err := ValidateTwitchApp("clientid0123456789", "secret0123456789"); err != nil {
		t.Error(err)
	}
}
