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
	"time"

	"geopulse/internal/checker"
	"geopulse/internal/crypto"
	"geopulse/internal/parse"
	"geopulse/internal/store"
)

const (
	fbAppID     = "1234567890"
	fbAppSecret = "0123456789abcdef0123456789abcdef"
	fbPageTok   = "EAAPage42token0123456789"
	fbUserTok   = "EAAUser0123456789abcdefgh"
)

// fakeMeta plays the api-checker's Facebook endpoints.
func fakeMeta(t *testing.T, seen *[]string) *httptest.Server {
	t.Helper()
	reply := func(w http.ResponseWriter, v any) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(v)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		*seen = append(*seen, r.URL.Path+" "+r.Header.Get("X-Meta-Token"))
		if r.Header.Get("Authorization") != "Bearer test-token-0123456789" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/facebook/test-app":
			if r.Header.Get("X-Meta-Token") != fbAppID+"|"+fbAppSecret {
				w.WriteHeader(http.StatusBadGateway)
				reply(w, map[string]any{"error": map[string]any{"upstream_status": 400, "reason": "fb_101", "message": "Error validating application"}, "quota_units": 1})
				return
			}
			reply(w, map[string]any{"app": map[string]any{"id": fbAppID, "name": "GeoPulse"}, "quota_units": 1})
		case "/facebook/inspect-token":
			var req struct {
				InputToken string `json:"input_token"`
			}
			json.Unmarshal(body, &req)
			switch req.InputToken {
			case fbUserTok:
				reply(w, map[string]any{"token": map[string]any{"is_valid": true, "type": "USER", "app_id": fbAppID, "expires_at": 1},
					"pages":       []any{map[string]any{"id": "42", "name": "Mammoth Club", "link": "https://www.facebook.com/MammothClub", "access_token": fbPageTok}},
					"quota_units": 3})
			case fbPageTok:
				reply(w, map[string]any{"token": map[string]any{"is_valid": true, "type": "PAGE", "app_id": fbAppID, "expires_at": 0}, "quota_units": 1})
			default:
				reply(w, map[string]any{"token": map[string]any{"is_valid": true, "type": "USER", "app_id": "999"}, "pages": []any{}, "quota_units": 1})
			}
		case "/facebook/page-sweep":
			reply(w, map[string]any{
				"page": map[string]any{"id": "42", "found": true, "name": "Mammoth Club", "link": "https://www.facebook.com/MammothClub", "is_published": true},
				"videos": []any{
					map[string]any{"id": "1", "found": true, "title": "Good", "video_status": "ready", "published": true, "embeddable": true},
					map[string]any{"id": "2", "found": true, "title": "Stuck", "video_status": "processing", "published": true},
				},
				"reels": []any{}, "reels_error": "needs pages_read_user_content", "quota_units": 4})
		case "/facebook/video":
			var req struct {
				VideoID string `json:"video_id"`
			}
			json.Unmarshal(body, &req)
			if req.VideoID == "555" {
				reply(w, map[string]any{"video": map[string]any{"id": "555", "found": true, "title": "Launch", "video_status": "ready", "published": false, "embeddable": true}, "quota_units": 1})
				return
			}
			reply(w, map[string]any{"video": map[string]any{"id": req.VideoID, "found": false}, "quota_units": 1})
		case "/facebook/oembed":
			if strings.Contains(string(body), "777") {
				reply(w, map[string]any{"oembed": map[string]any{"found": false, "code": 100, "message": "not found"}, "quota_units": 1})
				return
			}
			reply(w, map[string]any{"oembed": map[string]any{"found": true, "author_name": "Mammoth Club", "has_html": true}, "quota_units": 1})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func newFBService(t *testing.T) (*Service, *store.Store, *[]string) {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "s.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	k, _ := crypto.GenerateKey()
	key, _ := crypto.ParseKey(k)
	box, _ := crypto.NewBox(key)
	var seen []string
	srv := fakeMeta(t, &seen)
	return NewService(st, box, checker.New(srv.URL, "test-token-0123456789"), slog.New(slog.NewTextHandler(io.Discard, nil))), st, &seen
}

func TestFacebookFlow(t *testing.T) {
	ctx := context.Background()
	svc, st, seen := newFBService(t)
	clock := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	svc.now = func() time.Time { return clock }

	// A Page saved by username before any credentials exist.
	res, err := svc.AddLines(ctx, "https://www.facebook.com/MammothClub\nhttps://www.facebook.com/watch/?v=555\nhttps://www.facebook.com/watch/?v=777", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range res {
		if r.Status != "added" || !strings.Contains(r.Message, "Meta app") {
			t.Fatalf("add: %+v", r)
		}
	}
	pageT, vidT, goneT := res[0].TargetID, res[1].TargetID, res[2].TargetID

	// Without a Meta app the check explains what to add.
	out, err := svc.CheckTargets(ctx, []int64{pageT})
	if err != nil || out[0].Status != StatusError || !strings.Contains(out[0].Summary, "Meta app") {
		t.Fatalf("no app: %+v %v", out, err)
	}

	// Wrong secret is refused by Meta; the right one is saved.
	if _, err := svc.TestMetaApp(ctx, checker.MetaApp{ID: fbAppID, Secret: strings.Repeat("f", 32)}); err == nil {
		t.Fatal("bad secret accepted")
	}
	app := checker.MetaApp{ID: fbAppID, Secret: fbAppSecret}
	name, err := svc.TestMetaApp(ctx, app)
	if err != nil || name != "GeoPulse" {
		t.Fatalf("test app: %q %v", name, err)
	}
	if _, err := svc.SaveMetaApp(ctx, app, name); err != nil {
		t.Fatal(err)
	}

	// A token for another app is refused with a hint.
	if _, err := svc.AddFacebookToken(ctx, "EAAOtherApp0123456789xyz"); err == nil || !strings.Contains(err.Error(), "different Meta app") {
		t.Fatalf("other app: %v", err)
	}
	// A user token becomes a Page token; the Page matches the username target.
	pages, err := svc.AddFacebookToken(ctx, fbUserTok)
	if err != nil || len(pages) != 1 || pages[0].TargetID != pageT || pages[0].Expires != nil {
		t.Fatalf("add token: %+v %v", pages, err)
	}
	if got, _ := st.CredentialSecretFor(ctx, svc.box, parse.Facebook, "42"); got != fbPageTok {
		t.Fatalf("stored page token %q", got)
	}
	if _, err := st.CredentialSecretFor(ctx, svc.box, parse.Facebook, fbUserTok); err == nil {
		t.Fatal("the pasted user token must not be stored")
	}

	out, err = svc.CheckTargets(ctx, []int64{pageT, vidT, goneT})
	if err != nil {
		t.Fatal(err)
	}
	got := map[int64]Outcome{}
	for _, o := range out {
		got[o.TargetID] = o
	}
	if o := got[pageT]; o.Status != StatusWarn || !strings.Contains(o.Summary, "1 of 2 recent videos") || o.Name != "Mammoth Club" {
		t.Errorf("page: %+v", o)
	}
	if o := got[vidT]; o.Status != StatusWarn || !strings.Contains(o.Summary, "not published") || o.Name != "Launch" {
		t.Errorf("video: %+v", o)
	}
	if o := got[goneT]; o.Status != StatusFail || !strings.Contains(o.Summary, "can't show this video publicly") {
		t.Errorf("gone video: %+v", o)
	}

	// The Page sweep used the Page token, oEmbed used the app token.
	var sweepTok, oembedTok string
	for _, s := range *seen {
		if strings.HasPrefix(s, "/facebook/page-sweep ") {
			sweepTok = strings.TrimPrefix(s, "/facebook/page-sweep ")
		}
		if strings.HasPrefix(s, "/facebook/oembed ") {
			oembedTok = strings.TrimPrefix(s, "/facebook/oembed ")
		}
	}
	if sweepTok != fbPageTok || oembedTok != fbAppID+"|"+fbAppSecret {
		t.Errorf("tokens used: sweep %q oembed %q", sweepTok, oembedTok)
	}
	// Calls are counted for the hour.
	if n, _ := svc.MetaCallsThisHour(ctx); n < 8 {
		t.Errorf("meta calls this hour = %d", n)
	}
	// And the re-check floor applies.
	out, _ = svc.CheckTargets(ctx, []int64{pageT})
	if out[0].Status != StatusSkipped {
		t.Errorf("floor: %+v", out[0])
	}
}

func TestMetaBudget(t *testing.T) {
	ctx := context.Background()
	svc, st, _ := newFBService(t)
	if err := st.AddQuota(ctx, store.MetaHour(svc.now()), parse.Facebook, MetaHourlyBudget); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.TestMetaApp(ctx, checker.MetaApp{ID: fbAppID, Secret: fbAppSecret}); err != ErrMetaBudget {
		t.Fatalf("want budget error, got %v", err)
	}
}

func TestTokenExpiryIssue(t *testing.T) {
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	at := func(d time.Duration) *int64 { v := now.Add(d).Unix(); return &v }
	zero := int64(0)
	if TokenExpiryIssue(nil, now) != nil || TokenExpiryIssue(&zero, now) != nil || TokenExpiryIssue(at(30*24*time.Hour), now) != nil {
		t.Fatal("non-expiring tokens flagged")
	}
	if i := TokenExpiryIssue(at(2*24*time.Hour), now); i == nil || i.Severity != SevWarn {
		t.Fatalf("soon: %+v", i)
	}
	if i := TokenExpiryIssue(at(-time.Hour), now); i == nil || i.Severity != SevFail {
		t.Fatalf("expired: %+v", i)
	}
}

func TestPageSlug(t *testing.T) {
	for in, want := range map[string]string{
		"https://www.facebook.com/MammothClub":            "MammothClub",
		"https://www.facebook.com/MammothClub/":           "MammothClub",
		"https://www.facebook.com/profile.php?id=6155012": "",
		"": "",
	} {
		if got := pageSlug(in); got != want {
			t.Errorf("pageSlug(%q) = %q, want %q", in, got, want)
		}
	}
}
