package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"geopulse/internal/auth"
	"geopulse/internal/checker"
	"geopulse/internal/checks"
	"geopulse/internal/parse"
	"geopulse/internal/store"
)

func (s *Server) adminSaveYouTubeKey(w http.ResponseWriter, r *http.Request) {
	key := strings.TrimSpace(r.PostFormValue("api_key"))
	if len(key) < 20 || len(key) > 200 || strings.ContainsAny(key, " \t\r\n") {
		s.renderAdmin(w, r, http.StatusBadRequest, "That doesn't look like a YouTube Data API key (they start with “AIza” and are about 39 characters).")
		return
	}
	ctx := r.Context()
	testErr := s.yt.TestKey(ctx, key)
	var apiErr *checker.APIError
	if errors.As(testErr, &apiErr) && apiErr.UpstreamStatus >= 400 && apiErr.UpstreamStatus < 500 && apiErr.Reason != "quotaExceeded" {
		// Google rejected the key itself: don't store it.
		s.renderAdmin(w, r, http.StatusBadRequest, "Key not saved: "+testErr.Error())
		return
	}
	id, err := s.st.ReplaceCredential(ctx, s.box, parse.YouTube, "default", key, nil, nil)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.recordTest(ctx, id, testErr)
	_ = s.st.Audit(ctx, auth.FromContext(ctx).UserID, "credential_saved", map[string]any{"platform": parse.YouTube})
	if testErr != nil {
		http.Redirect(w, r, "/admin?ok=key_saved_untest#credentials", http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/admin?ok=key_saved#credentials", http.StatusSeeOther)
}

func (s *Server) recordTest(ctx context.Context, id int64, testErr error) {
	meta := map[string]any{"tested_at": time.Now().Unix(), "test_ok": testErr == nil, "test_message": "OK"}
	if testErr != nil {
		meta["test_message"] = testErr.Error()
	}
	if err := s.st.SetCredentialMeta(ctx, id, meta); err != nil {
		s.log.Error("credential meta", "err", err)
	}
}

func (s *Server) adminTestCredential(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	c, err := s.st.CredentialByID(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	ctx := r.Context()
	switch c.Platform {
	case parse.YouTube:
		key, err := s.st.CredentialSecret(ctx, s.box, parse.YouTube)
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		s.recordTest(ctx, id, s.yt.TestKey(ctx, key))
	case checks.PlatformMeta:
		app, err := s.yt.MetaApp(ctx)
		if err != nil || app == nil {
			s.serverError(w, r, fmt.Errorf("load meta app: %v", err))
			return
		}
		_, err = s.yt.TestMetaApp(ctx, *app)
		s.recordTest(ctx, id, err)
	case parse.Facebook:
		s.recordTest(ctx, id, s.yt.TestPageToken(ctx, *c))
	case parse.Twitch:
		app, err := s.yt.TwitchApp(ctx)
		if err != nil || app == nil {
			s.serverError(w, r, fmt.Errorf("load twitch app: %v", err))
			return
		}
		s.recordTest(ctx, id, s.yt.TestTwitchApp(ctx, *app))
	default:
		s.renderAdmin(w, r, http.StatusBadRequest, "This credential type can't be tested yet.")
		return
	}
	http.Redirect(w, r, "/admin?ok=cred_tested#credentials", http.StatusSeeOther)
}

func (s *Server) adminDeleteCredential(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	c, err := s.st.CredentialByID(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		http.Redirect(w, r, "/admin#credentials", http.StatusSeeOther)
		return
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if err := s.st.DeleteCredential(r.Context(), id); err != nil {
		s.serverError(w, r, err)
		return
	}
	_ = s.st.Audit(r.Context(), auth.FromContext(r.Context()).UserID, "credential_deleted", map[string]any{"platform": c.Platform, "label": c.Label})
	http.Redirect(w, r, "/admin?ok=cred_deleted#credentials", http.StatusSeeOther)
}

func (s *Server) adminSaveLimits(w http.ResponseWriter, r *http.Request) {
	l, err := s.st.GetLimits(r.Context(), s.box)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	// Fields missing from the form keep their current value.
	set := func(k string, dst *int) {
		if v, ok := r.PostForm[k]; ok {
			n, _ := strconv.Atoi(strings.TrimSpace(v[0]))
			*dst = n
		}
	}
	_ = r.ParseForm()
	set("min_recheck_minutes", &l.MinRecheckMinutes)
	set("sweep_count", &l.SweepCount)
	set("youtube_quota_daily", &l.YouTubeQuotaDaily)
	set("quota_alarm_pct", &l.QuotaAlarmPct)
	set("concurrency", &l.Concurrency)
	set("rate_youtube", &l.RateYouTube)
	set("rate_facebook", &l.RateFacebook)
	set("rate_other", &l.RateOther)
	if err := s.st.SaveLimits(r.Context(), s.box, l); err != nil {
		s.renderAdmin(w, r, http.StatusBadRequest, capitalize(err.Error())+".")
		return
	}
	_ = s.st.Audit(r.Context(), auth.FromContext(r.Context()).UserID, "limits_saved", map[string]any{
		"min_recheck_minutes": l.MinRecheckMinutes, "sweep_count": l.SweepCount,
		"youtube_quota_daily": l.YouTubeQuotaDaily, "quota_alarm_pct": l.QuotaAlarmPct,
		"concurrency": l.Concurrency, "rate_youtube": l.RateYouTube, "rate_facebook": l.RateFacebook, "rate_other": l.RateOther,
	})
	http.Redirect(w, r, "/admin?ok=limits_saved#limits", http.StatusSeeOther)
}

// metaRejected reports that Meta refused the credentials themselves, so they
// shouldn't be stored (as opposed to a network or rate-limit problem).
func metaRejected(err error) bool {
	var apiErr *checker.APIError
	return errors.As(err, &apiErr) && apiErr.UpstreamStatus >= 400 && apiErr.UpstreamStatus < 500 &&
		apiErr.Reason != "fb_4" && apiErr.Reason != "fb_17" && apiErr.Reason != "fb_32" && apiErr.Reason != "fb_613"
}

func (s *Server) adminSaveMetaApp(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PostFormValue("app_id"))
	secret := strings.TrimSpace(r.PostFormValue("app_secret"))
	if err := checks.ValidateMetaApp(id, secret); err != nil {
		s.renderAdmin(w, r, http.StatusBadRequest, capitalize(err.Error())+".")
		return
	}
	ctx := r.Context()
	app := checker.MetaApp{ID: id, Secret: secret}
	name, testErr := s.yt.TestMetaApp(ctx, app)
	if metaRejected(testErr) {
		s.renderAdmin(w, r, http.StatusBadRequest, "Meta app not saved: "+testErr.Error())
		return
	}
	cid, err := s.yt.SaveMetaApp(ctx, app, name)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.recordTest(ctx, cid, testErr)
	_ = s.st.Audit(ctx, auth.FromContext(ctx).UserID, "credential_saved", map[string]any{"platform": checks.PlatformMeta, "app_id": id})
	if testErr != nil {
		http.Redirect(w, r, "/admin?ok=meta_saved_untest#credentials", http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/admin?ok=meta_saved#credentials", http.StatusSeeOther)
}

// twitchRejected reports that Twitch refused the client ID or secret.
func twitchRejected(err error) bool {
	var apiErr *checker.APIError
	return errors.As(err, &apiErr) && apiErr.Reason == "twitch_auth"
}

func (s *Server) adminSaveTwitchApp(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PostFormValue("client_id"))
	secret := strings.TrimSpace(r.PostFormValue("client_secret"))
	if err := checks.ValidateTwitchApp(id, secret); err != nil {
		s.renderAdmin(w, r, http.StatusBadRequest, capitalize(err.Error())+".")
		return
	}
	ctx := r.Context()
	app := checker.TwitchApp{ClientID: id, Secret: secret}
	testErr := s.yt.TestTwitchApp(ctx, app)
	if twitchRejected(testErr) {
		s.renderAdmin(w, r, http.StatusBadRequest, "Twitch app not saved: "+testErr.Error())
		return
	}
	cid, err := s.yt.SaveTwitchApp(ctx, app)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.recordTest(ctx, cid, testErr)
	_ = s.st.Audit(ctx, auth.FromContext(ctx).UserID, "credential_saved", map[string]any{"platform": parse.Twitch})
	if testErr != nil {
		http.Redirect(w, r, "/admin?ok=twitch_saved_untest#credentials", http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/admin?ok=twitch_saved#credentials", http.StatusSeeOther)
}

func (s *Server) adminAddFacebookToken(w http.ResponseWriter, r *http.Request) {
	tok := strings.TrimSpace(r.PostFormValue("token"))
	if len(tok) < 20 || len(tok) > 1000 || strings.ContainsAny(tok, " \t\r\n") {
		s.renderAdmin(w, r, http.StatusBadRequest, "That doesn't look like a Facebook access token (a long string that usually starts with “EAA”).")
		return
	}
	ctx := r.Context()
	pages, err := s.yt.AddFacebookToken(ctx, tok)
	if err != nil && len(pages) == 0 {
		s.renderAdmin(w, r, http.StatusBadRequest, "Token not saved: "+err.Error())
		return
	}
	names := make([]string, len(pages))
	for i, p := range pages {
		names[i] = p.Name
	}
	_ = s.st.Audit(ctx, auth.FromContext(ctx).UserID, "credential_saved", map[string]any{"platform": parse.Facebook, "pages": names})
	if err != nil {
		s.renderAdmin(w, r, http.StatusInternalServerError, "Some Pages were saved, then this failed: "+err.Error())
		return
	}
	http.Redirect(w, r, "/admin?ok=fb_pages_saved#credentials", http.StatusSeeOther)
}
