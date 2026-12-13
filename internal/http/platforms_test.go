package server

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"geopulse/internal/store"
)

func TestTwitchAppAndPlatformPages(t *testing.T) {
	e := newTestEnv(t)
	c := e.client(t)
	login(t, e, c, "admin")
	csrf := sessionCSRF(t, e, c)
	ctx := context.Background()

	res, _ := c.Get(e.srv.URL + "/admin")
	page := body(t, res)
	for _, want := range []string{"Twitch app", "How to create the Twitch app", "TikTok, Vimeo, X and Instagram", "No Twitch app yet."} {
		if !strings.Contains(page, want) {
			t.Errorf("admin page lacks %q", want)
		}
	}

	// Badly shaped and rejected credentials are not saved.
	res = postForm(t, c, e.srv.URL+"/admin/credentials/twitch-app", csrf, url.Values{"client_id": {"x"}, "client_secret": {"y"}})
	if b := body(t, res); res.StatusCode != http.StatusBadRequest || !strings.Contains(b, "Client ID is the letters") {
		t.Errorf("bad shape: %d", res.StatusCode)
	}
	res = postForm(t, c, e.srv.URL+"/admin/credentials/twitch-app", csrf, url.Values{"client_id": {"clientid0123456789"}, "client_secret": {"badsecret0123"}})
	if b := body(t, res); res.StatusCode != http.StatusBadRequest || !strings.Contains(b, "Twitch app not saved") {
		t.Errorf("rejected secret: %d", res.StatusCode)
	}
	if creds, _ := e.st.CredentialsFor(ctx, "twitch"); len(creds) != 0 {
		t.Fatal("rejected Twitch app was stored")
	}

	res = postForm(t, c, e.srv.URL+"/admin/credentials/twitch-app", csrf, url.Values{"client_id": {"clientid0123456789"}, "client_secret": {"goodsecret0123456789"}})
	if res.StatusCode != http.StatusSeeOther || !strings.Contains(res.Header.Get("Location"), "twitch_saved#") {
		t.Fatalf("save: %d %s", res.StatusCode, res.Header.Get("Location"))
	}
	res, _ = c.Get(e.srv.URL + "/admin?ok=twitch_saved")
	page = body(t, res)
	if strings.Contains(page, "goodsecret0123456789") || strings.Contains(page, "clientid0123456789") {
		t.Fatal("admin page shows the Twitch secret or full client ID")
	}
	if !strings.Contains(page, "••••6789") || !strings.Contains(page, "Twitch app saved and tested") {
		t.Error("admin page should show the saved app's last 4 and the flash")
	}

	// Detection notes: profiles without a public API, Twitch with an app now.
	html := body(t, postForm(t, c, e.srv.URL+"/targets/detect", csrf, url.Values{"lines": {"https://x.com/mammothclub\nhttps://www.twitch.tv/mammothclub\nhttps://vimeo.com/76979871"}}))
	if !strings.Contains(html, "reachability and render only") {
		t.Error("X profile should be marked reachability and render only")
	}
	if strings.Contains(html, "needs a Twitch app") || strings.Contains(html, "arrive in phase") {
		t.Error("stale notes in detection list")
	}

	// The detail page shows a Twitch result.
	id, _, err := e.st.UpsertTarget(ctx, store.Target{Platform: "twitch", Kind: "channel", ExternalID: "mammothclub", URL: "https://www.twitch.tv/mammothclub", DisplayName: "MammothClub"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.InsertResult(ctx, store.CheckResult{TargetID: id, Region: "central", CheckType: "api", Status: "ok", Summary: "OK · Live now: Launch",
		DetailsJSON: `{"twitch_channel":{"found":true,"login":"mammothclub","display_name":"MammothClub","live":true,"stream_title":"Launch","viewer_count":12},"issues":[{"code":"live","severity":"info","text":"Live now: Launch"}]}`,
		CreatedAt:   1765500000}); err != nil {
		t.Fatal(err)
	}
	res, _ = c.Get(e.srv.URL + "/targets/" + itoa(id))
	page = body(t, res)
	for _, want := range []string{"Twitch channel", "badge-twitch", "Viewers (snapshot)", "Launch"} {
		if !strings.Contains(page, want) {
			t.Errorf("detail page lacks %q", want)
		}
	}

	// A TikTok oEmbed result is labelled with its platform.
	tid, _, _ := e.st.UpsertTarget(ctx, store.Target{Platform: "tiktok", Kind: "video", ExternalID: "1", URL: "https://www.tiktok.com/@a/video/1", DisplayName: "clip"})
	_, _ = e.st.InsertResult(ctx, store.CheckResult{TargetID: tid, Region: "central", CheckType: "api", Status: "fail", Summary: "gone",
		DetailsJSON: `{"oembed":{"found":false,"code":400,"message":"Something went wrong"}}`, CreatedAt: 1765500000})
	res, _ = c.Get(e.srv.URL + "/targets/" + itoa(tid))
	if page = body(t, res); !strings.Contains(page, "Public embed (TikTok oEmbed)") || !strings.Contains(page, "Something went wrong") {
		t.Error("tiktok oEmbed card missing")
	}
}
