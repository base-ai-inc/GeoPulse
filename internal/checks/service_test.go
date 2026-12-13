package checks

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"geopulse/internal/checker"
	"geopulse/internal/crypto"
	"geopulse/internal/store"
)

// fakeChecker serves recorded api-checker responses (no network, no real key).
func fakeChecker(t *testing.T, calls *int32) *httptest.Server {
	t.Helper()
	pub := map[string]any{"id": "AAAAAAAAAA1", "found": true, "title": "Good video", "privacy_status": "public",
		"upload_status": "processed", "embeddable": true, "channel_id": "UCaaaaaaaaaaaaaaaaaaaaaa"}
	blocked := map[string]any{"id": "AAAAAAAAAA2", "found": true, "title": "Blocked video", "privacy_status": "public",
		"upload_status": "processed", "embeddable": true, "region_restriction": map[string]any{"allowed": nil, "blocked": []string{"DE"}}}
	channel := map[string]any{"id": "UCaaaaaaaaaaaaaaaaaaaaaa", "found": true, "title": "Example Channel", "handle": "@example", "privacy_status": "public"}

	mux := http.NewServeMux()
	reply := func(w http.ResponseWriter, v any) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(v)
	}
	mux.HandleFunc("/youtube/videos", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			VideoIDs []string `json:"video_ids"`
		}
		json.NewDecoder(r.Body).Decode(&req)
		var vids []any
		for _, id := range req.VideoIDs {
			switch id {
			case "AAAAAAAAAA1":
				vids = append(vids, pub)
			case "AAAAAAAAAA2":
				vids = append(vids, blocked)
			default:
				vids = append(vids, map[string]any{"id": id, "found": false})
			}
		}
		reply(w, map[string]any{"videos": vids, "quota_units": 1})
	})
	mux.HandleFunc("/youtube/resolve-channel", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if strings.Contains(string(body), "nobody") {
			reply(w, map[string]any{"channel": nil, "quota_units": 1})
			return
		}
		reply(w, map[string]any{"channel": channel, "quota_units": 1})
	})
	mux.HandleFunc("/youtube/search-channels", func(w http.ResponseWriter, r *http.Request) {
		reply(w, map[string]any{"channels": []any{channel}, "quota_units": 101})
	})
	mux.HandleFunc("/youtube/channel-sweep", func(w http.ResponseWriter, r *http.Request) {
		reply(w, map[string]any{"channel": channel, "videos": []any{pub, blocked}, "quota_units": 3})
	})
	mux.HandleFunc("/youtube/playlist", func(w http.ResponseWriter, r *http.Request) {
		reply(w, map[string]any{"playlist": map[string]any{"id": "PLx", "title": "My, list"}, "video_ids": []string{"AAAAAAAAAA1", "AAAAAAAAAA2"}, "quota_units": 2})
	})
	mux.HandleFunc("/oembed", func(w http.ResponseWriter, r *http.Request) {
		reply(w, map[string]any{"oembed": map[string]any{"found": true, "title": "Vimeo launch", "has_html": true}, "quota_units": 1})
	})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(calls, 1)
		if r.Header.Get("Authorization") != "Bearer test-token-0123456789" ||
			strings.HasPrefix(r.URL.Path, "/youtube/") && r.Header.Get("X-YouTube-Api-Key") != "AIzaTEST" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func newTestService(t *testing.T, withKey bool) (*Service, *store.Store, *int32) {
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
	if withKey {
		if _, err := st.ReplaceCredential(ctx, box, "youtube", "default", "AIzaTEST", nil, nil); err != nil {
			t.Fatal(err)
		}
	}
	var calls int32
	srv := fakeChecker(t, &calls)
	svc := NewService(st, box, checker.New(srv.URL, "test-token-0123456789"), slog.New(slog.NewTextHandler(io.Discard, nil)))
	return svc, st, &calls
}

func TestAddCheckAndFloor(t *testing.T) {
	ctx := context.Background()
	svc, st, _ := newTestService(t, true)
	clock := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	svc.now = func() time.Time { return clock }

	res, err := svc.AddLines(ctx, "youtu.be/AAAAAAAAAA1\nhttps://youtu.be/AAAAAAAAAA2\n@example\nExample Channel\nhttps://vimeo.com/76979871\nnot a url.example/x", "launch")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"added", "added", "added", "choose", "added", "error"}
	for i, r := range res {
		if r.Status != want[i] {
			t.Errorf("line %d (%s): status %s (%s), want %s", i, r.Input, r.Status, r.Message, want[i])
		}
	}
	if res[0].Name != "Good video" || len(res[3].Choices) != 1 {
		t.Fatalf("unexpected results: %+v", res)
	}
	// Confirming the searched channel finds the one already added via @example.
	conf, err := svc.ConfirmChannel(ctx, "UCaaaaaaaaaaaaaaaaaaaaaa", "")
	if err != nil || conf.Status != "exists" {
		t.Fatalf("confirm: %+v %v", conf, err)
	}

	ids := []int64{res[0].TargetID, res[1].TargetID, res[2].TargetID, res[4].TargetID}
	out, err := svc.CheckTargets(ctx, ids)
	if err != nil {
		t.Fatal(err)
	}
	got := map[int64]Outcome{}
	for _, o := range out {
		got[o.TargetID] = o
	}
	if got[ids[0]].Status != StatusOK || got[ids[1]].Status != StatusWarn || got[ids[2]].Status != StatusWarn {
		t.Fatalf("statuses: %+v", out)
	}
	if got[ids[3]].Status != StatusOK || got[ids[3]].Name != "Vimeo launch" {
		t.Fatalf("vimeo oEmbed check: %+v", got[ids[3]])
	}
	latest, err := st.LatestResult(ctx, ids[1], CheckTypeAPI)
	if err != nil || !strings.Contains(latest.DetailsJSON, `"blocked_countries":["DE"]`) {
		t.Fatalf("details: %v %s", err, latest.DetailsJSON)
	}

	// Re-check floor: 10 minutes later everything is skipped – too soon.
	clock = clock.Add(10 * time.Minute)
	out, _ = svc.CheckTargets(ctx, ids[:3])
	for _, o := range out {
		if o.Status != StatusSkipped || !strings.Contains(o.Summary, "too soon") {
			t.Fatalf("expected too soon, got %+v", o)
		}
	}
	// 16 minutes after the first check it runs again.
	clock = clock.Add(6 * time.Minute)
	out, _ = svc.CheckTargets(ctx, ids[:1])
	if out[0].Status != StatusOK {
		t.Fatalf("expected re-check, got %+v", out[0])
	}

	q, _ := svc.Quota(ctx)
	// add: videos 1 + handle 1 + search 101 + confirm 1; checks: videos 1 + sweep 3; recheck: videos 1
	if q.Used != 109 {
		t.Fatalf("quota used = %d, want 109", q.Used)
	}
}

func TestPlaylistExpands(t *testing.T) {
	ctx := context.Background()
	svc, st, _ := newTestService(t, true)
	res, err := svc.AddLines(ctx, "https://www.youtube.com/playlist?list=PL0123456789abcdefABCDEF0123456789", "")
	if err != nil || res[0].Status != "added" {
		t.Fatalf("%+v %v", res, err)
	}
	rows, _ := st.ListTargets(ctx, false)
	if len(rows) != 2 || !strings.Contains(rows[0].Tags, "playlist: My  list") {
		t.Fatalf("rows: %+v", rows)
	}
}

func TestNoKey(t *testing.T) {
	ctx := context.Background()
	svc, _, calls := newTestService(t, false)
	// Videos are saved from the ID in the link (agents can still check them);
	// channels need the API to resolve.
	res, err := svc.AddLines(ctx, "youtu.be/AAAAAAAAAA1\n@somechannel", "")
	if err != nil || res[0].Status != "added" || !strings.Contains(res[0].Message, "no YouTube API key") {
		t.Fatalf("video: %+v %v", res, err)
	}
	if res[1].Status != "error" || !strings.Contains(res[1].Message, "API key") {
		t.Fatalf("channel: %+v", res[1])
	}
	if *calls != 0 {
		t.Fatal("no api-checker calls expected without a key")
	}
}

func TestQuotaExhaustedBlocksCalls(t *testing.T) {
	ctx := context.Background()
	svc, st, calls := newTestService(t, true)
	_ = st.AddQuota(ctx, store.YouTubeQuotaDay(time.Now()), "youtube", 10000)
	res, _ := svc.AddLines(ctx, "Example Channel", "")
	if res[0].Status != "error" || !errors.Is(svc.ensureQuota(ctx, 1), ErrQuotaExhausted) {
		t.Fatalf("expected quota error: %+v", res)
	}
	if *calls != 0 {
		t.Fatal("no calls expected once the quota is used up")
	}
}
