package checks

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strings"

	"geopulse/internal/checker"
	"geopulse/internal/parse"
	"geopulse/internal/store"
)

// PlatformTwitchApp is the credential platform of the Twitch app (client ID
// in meta, client secret encrypted).
const twitchAppLabel = "app"

var (
	ErrNoTwitchApp = errors.New("no Twitch app configured — add a client ID and secret in Admin → Credentials (reachability and render still run)")
	reTwitchClient = regexp.MustCompile(`^[A-Za-z0-9]{10,64}$`)
)

// APICheckable reports whether a target has a central API check, and if not,
// why. Targets without one are still covered by reachability and render.
func APICheckable(platform, kind string) (bool, string) {
	ok := false
	switch platform {
	case parse.YouTube, parse.Facebook:
		return true, ""
	case parse.TikTok:
		ok = true // videos, photo posts, short links and profiles all have oEmbed
	case parse.Vimeo:
		ok = kind == parse.KindVideo
	case parse.X:
		ok = kind == parse.KindPost
	case parse.Instagram:
		ok = kind == parse.KindPost || kind == parse.KindReel || kind == parse.KindVideo
	case parse.Twitch:
		ok = kind == parse.KindChannel || kind == parse.KindVideo || kind == parse.KindClip
	}
	if ok {
		return true, ""
	}
	return false, "no public API check for " + parse.Label(platform) + " " + kindPlural(kind) + " — reachability and render cover it"
}

func kindPlural(k string) string {
	switch k {
	case parse.KindPlaylist:
		return "showcases"
	case "":
		return "links"
	}
	return k + "s"
}

// ---------- Twitch app ----------

// TwitchApp returns the configured Twitch app, or nil when there is none.
func (s *Service) TwitchApp(ctx context.Context) (*checker.TwitchApp, error) {
	creds, err := s.st.CredentialsFor(ctx, parse.Twitch)
	if err != nil || len(creds) == 0 {
		return nil, err
	}
	c := creds[len(creds)-1]
	secret, err := s.st.CredentialSecretFor(ctx, s.box, parse.Twitch, c.Label)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	id, _ := c.Meta["client_id"].(string)
	return &checker.TwitchApp{ClientID: id, Secret: secret}, nil
}

// ValidateTwitchApp checks the shape of a client ID and secret.
func ValidateTwitchApp(id, secret string) error {
	if !reTwitchClient.MatchString(id) {
		return errors.New("the Client ID is the letters and digits shown on your app's page at dev.twitch.tv/console/apps")
	}
	if !reTwitchClient.MatchString(secret) {
		return errors.New("the Client Secret is the letters and digits shown after clicking “New Secret” on the same page")
	}
	return nil
}

// TestTwitchApp gets an app token and reads one public user.
func (s *Service) TestTwitchApp(ctx context.Context, app checker.TwitchApp) error {
	_, err := s.cli.TwitchTest(ctx, app)
	return err
}

// SaveTwitchApp stores the app; the caller tests it first.
func (s *Service) SaveTwitchApp(ctx context.Context, app checker.TwitchApp) (int64, error) {
	return s.st.ReplaceCredential(ctx, s.box, parse.Twitch, twitchAppLabel, app.Secret, map[string]any{"client_id": app.ClientID}, nil)
}

// ---------- classification ----------

// ClassifyOEmbed rates a public oEmbed answer (TikTok, Vimeo, X, Instagram).
func ClassifyOEmbed(platform string, oe *checker.OEmbed) []Issue {
	if oe != nil && oe.Found {
		return []Issue{{"public", SevInfo, "public and embeddable"}}
	}
	code := 0
	if oe != nil {
		code = oe.Code
	}
	switch platform {
	case parse.Vimeo:
		if code == 403 {
			return []Issue{{"embed_disabled", SevWarn, "Vimeo won't embed it — embedding is limited to certain sites"}}
		}
		return []Issue{{"unavailable", SevFail, "Vimeo video not found — deleted, private, or unlisted (paste the full unlisted link)"}}
	case parse.X:
		if code == 403 {
			return []Issue{{"private", SevFail, "X post is from a protected account"}}
		}
		return []Issue{{"unavailable", SevFail, "X post not found — deleted, protected, or the account is suspended"}}
	case parse.TikTok:
		return []Issue{{"unavailable", SevFail, "TikTok can't show it publicly — deleted, private, or restricted"}}
	case parse.Instagram:
		return []Issue{{"unavailable", SevFail, "Instagram can't show it publicly — deleted, private account, or restricted"}}
	}
	return []Issue{{"unavailable", SevFail, "not publicly available"}}
}

// ClassifyTwitch rates a Helix answer.
func ClassifyTwitch(r *checker.TwitchResult) []Issue {
	switch {
	case r == nil:
		return []Issue{{"unavailable", SevFail, "Twitch returned nothing"}}
	case r.Channel != nil:
		c := r.Channel
		if !c.Found {
			return []Issue{{"channel_unavailable", SevFail, "Twitch channel not found — renamed, suspended or deleted"}}
		}
		if c.Live {
			t := "Live now"
			if c.StreamTitle != "" {
				t += ": " + c.StreamTitle
			}
			return []Issue{{"live", SevInfo, t}}
		}
		return []Issue{{"offline", SevInfo, "Offline"}}
	case r.Video != nil:
		v := r.Video
		if !v.Found {
			return []Issue{{"unavailable", SevFail, "Twitch video not found — deleted or expired"}}
		}
		if v.Viewable == "private" {
			return []Issue{{"private", SevFail, "Twitch video is private"}}
		}
		return []Issue{{"public", SevInfo, "public"}}
	case r.Clip != nil:
		if !r.Clip.Found {
			return []Issue{{"unavailable", SevFail, "Twitch clip not found — deleted"}}
		}
		return []Issue{{"public", SevInfo, "public"}}
	}
	return []Issue{{"unavailable", SevFail, "Twitch returned nothing"}}
}

// ---------- the check ----------

// checkPlatform runs the central check of a TikTok, Vimeo, X, Instagram or
// Twitch target.
func (s *Service) checkPlatform(ctx context.Context, t store.Target) Outcome {
	o := Outcome{TargetID: t.ID, Name: t.DisplayName}
	if ok, why := APICheckable(t.Platform, t.Kind); !ok {
		o.Status, o.Summary = StatusSkipped, why
		return o
	}
	start := s.now()
	var issues []Issue
	details := map[string]any{}
	var apiErr error
	name, thumb := "", ""

	switch t.Platform {
	case parse.Twitch:
		app, err := s.TwitchApp(ctx)
		if err != nil {
			o.Status, o.Summary = StatusError, err.Error()
			return o
		}
		if app == nil {
			o.Status, o.Summary = StatusSkipped, ErrNoTwitchApp.Error()
			return o
		}
		res, _, err := s.cli.TwitchCheck(ctx, *app, t.Kind, t.ExternalID)
		if err != nil {
			apiErr = err
			break
		}
		issues = ClassifyTwitch(res)
		switch {
		case res.Channel != nil:
			details["twitch_channel"] = res.Channel
			name, thumb = res.Channel.DisplayName, res.Channel.Thumbnail
		case res.Video != nil:
			details["twitch_video"] = res.Video
			name, thumb = res.Video.Title, res.Video.Thumbnail
		case res.Clip != nil:
			details["twitch_clip"] = res.Clip
			name, thumb = res.Clip.Title, res.Clip.Thumbnail
		}

	case parse.Instagram:
		app, err := s.MetaApp(ctx)
		if err != nil {
			o.Status, o.Summary = StatusError, err.Error()
			return o
		}
		if app == nil {
			o.Status, o.Summary = StatusSkipped, "Instagram's public check uses your Meta app — add it in Admin → Credentials (reachability and render still run)"
			return o
		}
		if err := s.ensureMeta(ctx, 1); err != nil {
			o.Status, o.Summary = StatusError, err.Error()
			return o
		}
		oe, n, err := s.cli.InstagramOEmbed(ctx, *app, t.URL)
		s.metaSpend(ctx, n)
		if err != nil {
			apiErr = err
			break
		}
		details["oembed"] = oe
		issues = ClassifyOEmbed(t.Platform, oe)
		if oe != nil && oe.AuthorName != "" {
			name, thumb = "Instagram post by "+oe.AuthorName, oe.Thumbnail
		}

	default: // TikTok, Vimeo, X
		oe, _, err := s.cli.OEmbed(ctx, t.Platform, t.URL)
		if err != nil {
			apiErr = err
			break
		}
		details["oembed"] = oe
		issues = ClassifyOEmbed(t.Platform, oe)
		if oe != nil && oe.Found {
			name, thumb = oe.Title, oe.Thumbnail
			if t.Platform == parse.X && oe.AuthorName != "" {
				name = "X post by " + oe.AuthorName
			}
			if t.Kind == parse.KindProfile && oe.AuthorName != "" {
				name = oe.AuthorName
			}
		}
	}

	latency := int(s.now().Sub(start).Milliseconds())
	if apiErr != nil {
		o.Status, o.Summary = StatusError, apiErr.Error()
		s.save(ctx, t.ID, o.Status, o.Summary, latency, map[string]any{"error": apiErr.Error()})
		return o
	}
	details["issues"] = issues
	o.Status, o.Summary = rollup(issues), Summary(issues)
	s.save(ctx, t.ID, o.Status, o.Summary, latency, details)

	if name = strings.TrimSpace(name); name != "" {
		if len([]rune(name)) > 120 {
			name = string([]rune(name)[:119]) + "…"
		}
		meta := map[string]any{}
		if thumb != "" {
			meta["thumbnail"] = thumb
		}
		if oe, ok := details["oembed"].(*checker.OEmbed); ok && oe != nil && oe.ResolvedURL != "" {
			meta["resolved_url"] = oe.ResolvedURL
		}
		b, _ := json.Marshal(meta)
		if err := s.st.UpdateTargetMeta(ctx, t.ID, name, string(b)); err == nil {
			o.Name = name
		}
	}
	return o
}
