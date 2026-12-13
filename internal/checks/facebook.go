package checks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"

	"geopulse/internal/checker"
	"geopulse/internal/parse"
	"geopulse/internal/store"
)

const (
	// PlatformMeta is the credential platform of the Meta app (App ID + Secret).
	// Page tokens are stored under parse.Facebook with the Page ID as label.
	PlatformMeta = "meta"
	metaAppLabel = "app"
	// MetaHourlyBudget keeps GeoPulse well under Meta's per-hour limits
	// (oEmbed allows about 1,000 calls an hour per app).
	MetaHourlyBudget = 900
)

var (
	ErrNoMetaApp  = errors.New("no Meta app configured — add the App ID and App Secret in Admin → Credentials")
	ErrMetaBudget = fmt.Errorf("the Meta API budget for this hour (%d calls) is used up — checks resume next hour", MetaHourlyBudget)
	reFBDigits    = regexp.MustCompile(`^[0-9]{1,25}$`)
	reFBAppID     = regexp.MustCompile(`^[0-9]{5,25}$`)
	reFBSecret    = regexp.MustCompile(`^[0-9a-fA-F]{32}$`)
)

// PageToken is a stored Page access token.
type PageToken struct {
	Cred   store.Credential
	PageID string
	Name   string
	Link   string
	token  string
}

// MetaApp returns the configured Meta app, or nil when there is none.
func (s *Service) MetaApp(ctx context.Context) (*checker.MetaApp, error) {
	creds, err := s.st.CredentialsFor(ctx, PlatformMeta)
	if err != nil || len(creds) == 0 {
		return nil, err
	}
	c := creds[len(creds)-1]
	secret, err := s.st.CredentialSecretFor(ctx, s.box, PlatformMeta, c.Label)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	id, _ := c.Meta["app_id"].(string)
	return &checker.MetaApp{ID: id, Secret: secret}, nil
}

// PageTokens returns every stored Page token, decrypted.
func (s *Service) PageTokens(ctx context.Context) ([]PageToken, error) {
	creds, err := s.st.CredentialsFor(ctx, parse.Facebook)
	if err != nil {
		return nil, err
	}
	out := make([]PageToken, 0, len(creds))
	for _, c := range creds {
		tok, err := s.st.CredentialSecretFor(ctx, s.box, parse.Facebook, c.Label)
		if err != nil {
			return nil, err
		}
		name, _ := c.Meta["page_name"].(string)
		link, _ := c.Meta["link"].(string)
		out = append(out, PageToken{Cred: c, PageID: c.Label, Name: name, Link: link, token: tok})
	}
	return out, nil
}

// pageSlug is the username part of a Page link ("MammothClub"), if any.
func pageSlug(link string) string {
	u, err := url.Parse(link)
	if err != nil {
		return ""
	}
	seg := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(seg) == 0 || seg[0] == "" || seg[0] == "profile.php" || seg[0] == "people" || seg[0] == "pages" {
		return ""
	}
	return seg[0]
}

// tokenForPage finds the Page token of a Page target by ID or username.
func tokenForPage(tokens []PageToken, t store.Target) *PageToken {
	for i, p := range tokens {
		if p.PageID == t.ExternalID || (pageSlug(p.Link) != "" && strings.EqualFold(pageSlug(p.Link), t.ExternalID)) {
			return &tokens[i]
		}
	}
	return nil
}

func (s *Service) metaSpend(ctx context.Context, calls int) {
	if calls <= 0 {
		return
	}
	if err := s.st.AddQuota(ctx, store.MetaHour(s.now()), parse.Facebook, calls); err != nil {
		s.log.Error("record meta calls", "err", err)
	}
}

// MetaCallsThisHour is how many Meta API calls GeoPulse made this clock hour (UTC).
func (s *Service) MetaCallsThisHour(ctx context.Context) (int, error) {
	return s.st.QuotaUsed(ctx, store.MetaHour(s.now()), parse.Facebook)
}

func (s *Service) ensureMeta(ctx context.Context, need int) error {
	used, err := s.MetaCallsThisHour(ctx)
	if err != nil {
		return err
	}
	if used+need > MetaHourlyBudget {
		return ErrMetaBudget
	}
	return nil
}

// ValidateMetaApp checks the shape of an App ID and App Secret.
func ValidateMetaApp(id, secret string) error {
	if !reFBAppID.MatchString(id) {
		return errors.New("the App ID is the number at the top of your app's dashboard on developers.facebook.com")
	}
	if !reFBSecret.MatchString(secret) {
		return errors.New("the App Secret is 32 letters and digits (App settings → Basic → App secret → Show)")
	}
	return nil
}

// TestMetaApp reads the app's name with its app token.
func (s *Service) TestMetaApp(ctx context.Context, app checker.MetaApp) (string, error) {
	if err := s.ensureMeta(ctx, 1); err != nil {
		return "", err
	}
	info, n, err := s.cli.FBTestApp(ctx, app)
	s.metaSpend(ctx, n)
	if err != nil {
		return "", err
	}
	if info == nil {
		return "", errors.New("Meta returned no app")
	}
	return info.Name, nil
}

// SaveMetaApp stores the app; the caller tests it first.
func (s *Service) SaveMetaApp(ctx context.Context, app checker.MetaApp, name string) (int64, error) {
	return s.st.ReplaceCredential(ctx, s.box, PlatformMeta, metaAppLabel, app.Secret, map[string]any{"app_id": app.ID, "app_name": name}, nil)
}

// SavedPage is a Page whose token was stored.
type SavedPage struct {
	ID       string
	Name     string
	TargetID int64
	Expires  *int64
}

// AddFacebookToken inspects a pasted Page or User token and stores a Page
// token for every Page it covers. Each Page is also added as a target.
func (s *Service) AddFacebookToken(ctx context.Context, token string) ([]SavedPage, error) {
	app, err := s.MetaApp(ctx)
	if err != nil {
		return nil, err
	}
	if app == nil {
		return nil, ErrNoMetaApp
	}
	if err := s.ensureMeta(ctx, 4); err != nil {
		return nil, err
	}
	info, pages, n, err := s.cli.FBInspectToken(ctx, *app, token)
	s.metaSpend(ctx, n)
	if err != nil {
		return nil, err
	}
	switch {
	case info == nil:
		return nil, errors.New("Meta returned nothing for this token")
	case !info.IsValid:
		msg := "Meta says this token is not valid (expired or revoked)"
		if info.Error != "" {
			msg += ": " + info.Error
		}
		return nil, errors.New(msg)
	case info.AppID != app.ID:
		return nil, fmt.Errorf("this token was made for a different Meta app (%s) — in Graph API Explorer pick your GeoPulse app (%s) and generate it again", info.AppID, app.ID)
	case info.Type != "PAGE" && info.Type != "USER":
		return nil, fmt.Errorf("that is a %s token — paste a User token or a Page token", strings.ToLower(info.Type))
	case len(pages) == 0 && info.Type == "USER":
		return nil, errors.New("this user token sees no Pages — when generating it, grant pages_show_list and pages_read_engagement and tick your Page")
	case len(pages) == 0:
		return nil, errors.New("Meta returned no Page for this token")
	}
	var out []SavedPage
	for _, p := range pages {
		if !reFBDigits.MatchString(p.ID) || p.AccessToken == "" {
			continue
		}
		var exp *int64
		source := "page token"
		if info.Type == "PAGE" && info.ExpiresAt != nil && *info.ExpiresAt > 0 {
			exp = info.ExpiresAt
		}
		if info.Type == "USER" {
			source = "from user token (does not expire)"
		}
		meta := map[string]any{"page_id": p.ID, "page_name": p.Name, "link": p.Link, "source": source,
			"scopes": strings.Join(info.Scopes, ", "), "tested_at": s.now().Unix(), "test_ok": true, "test_message": "OK"}
		if _, err := s.st.ReplaceCredential(ctx, s.box, parse.Facebook, p.ID, p.AccessToken, meta, exp); err != nil {
			return out, err
		}
		sp := SavedPage{ID: p.ID, Name: p.Name, Expires: exp}
		if t := s.existingPageTarget(ctx, p); t != nil {
			sp.TargetID = t.ID
		} else {
			link := p.Link
			if !strings.HasPrefix(link, "https://") {
				link = "https://www.facebook.com/" + p.ID
			}
			id, _, err := s.st.UpsertTarget(ctx, store.Target{Platform: parse.Facebook, Kind: parse.KindPage, ExternalID: p.ID,
				URL: link, DisplayName: p.Name})
			if err != nil {
				return out, err
			}
			sp.TargetID = id
		}
		out = append(out, sp)
	}
	return out, nil
}

// existingPageTarget finds a Page target saved by ID or by username.
func (s *Service) existingPageTarget(ctx context.Context, p checker.FBPageToken) *store.Target {
	if t, err := s.st.FindTarget(ctx, parse.Facebook, parse.KindPage, p.ID); err == nil {
		return t
	}
	if slug := pageSlug(p.Link); slug != "" {
		if t, err := s.st.FindTarget(ctx, parse.Facebook, parse.KindPage, slug); err == nil {
			return t
		}
	}
	return nil
}

// TestPageToken re-inspects a stored Page token and records the result.
func (s *Service) TestPageToken(ctx context.Context, c store.Credential) error {
	app, err := s.MetaApp(ctx)
	if err != nil {
		return err
	}
	if app == nil {
		return ErrNoMetaApp
	}
	tok, err := s.st.CredentialSecretFor(ctx, s.box, parse.Facebook, c.Label)
	if err != nil {
		return err
	}
	if err := s.ensureMeta(ctx, 4); err != nil {
		return err
	}
	info, _, n, err := s.cli.FBInspectToken(ctx, *app, tok)
	s.metaSpend(ctx, n)
	if err == nil && (info == nil || !info.IsValid) {
		err = errors.New("Meta says this token is no longer valid — paste a new one")
	}
	if err == nil && info.ExpiresAt != nil {
		var exp *int64
		if *info.ExpiresAt > 0 {
			exp = info.ExpiresAt
		}
		_ = s.st.SetCredentialExpiry(ctx, c.ID, exp)
	}
	return err
}

// checkFacebook runs the central check of one Facebook target.
func (s *Service) checkFacebook(ctx context.Context, t store.Target, sweep int) Outcome {
	o := Outcome{TargetID: t.ID, Name: t.DisplayName}
	cfgErr := func(err error) Outcome { o.Status, o.Summary = StatusError, err.Error(); return o }
	app, err := s.MetaApp(ctx)
	if err != nil {
		return cfgErr(err)
	}
	tokens, err := s.PageTokens(ctx)
	if err != nil {
		return cfgErr(err)
	}
	if app == nil && len(tokens) == 0 {
		return cfgErr(ErrNoMetaApp)
	}
	need := 2
	if t.Kind == parse.KindPage {
		need = 6
	} else {
		need += len(tokens)
	}
	if err := s.ensureMeta(ctx, need); err != nil {
		return cfgErr(err)
	}

	start := s.now()
	calls := 0
	var issues []Issue
	details := map[string]any{}
	var apiErr error
	pageURL := t.URL

	switch t.Kind {
	case parse.KindPage:
		if pt := tokenForPage(tokens, t); pt != nil {
			sw, n, err := s.cli.FBPageSweep(ctx, app, pt.token, pt.PageID, sweep)
			calls += n
			if err != nil {
				apiErr = err
				break
			}
			_, is, vids := ClassifyFBPage(sw)
			issues = append(issues, is...)
			if ti := TokenExpiryIssue(pt.Cred.ExpiresAt, s.now()); ti != nil {
				issues = append(issues, *ti)
			}
			details["fb_page"], details["videos"], details["sweep_size"] = sw.Page, vids, sweep
			if sw.ReelsError != "" {
				details["reels_error"] = sw.ReelsError
			}
			if sw.Page != nil && sw.Page.Found {
				meta, _ := json.Marshal(map[string]any{"page_id": sw.Page.ID, "link": sw.Page.Link})
				if err := s.st.UpdateTargetMeta(ctx, t.ID, sw.Page.Name, string(meta)); err == nil && sw.Page.Name != "" {
					o.Name = sw.Page.Name
				}
			}
			break
		}
		if app == nil {
			return cfgErr(ErrNoMetaApp)
		}
		oe, n, err := s.cli.FBOEmbed(ctx, *app, "page", pageURL)
		calls += n
		if err != nil {
			apiErr = err
			break
		}
		details["oembed"] = oe
		issues = append(issues, ClassifyFBOEmbed(oe, "Page")...)
		issues = append(issues, Issue{"fb_no_token", SevInfo, "no Page token for this Page, so its videos weren't checked"})
		if oe != nil && oe.Found && oe.AuthorName != "" {
			if err := s.st.UpdateTargetMeta(ctx, t.ID, oe.AuthorName, "{}"); err == nil {
				o.Name = oe.AuthorName
			}
		}

	case "video", parse.KindReel, parse.KindPost:
		// Your own video: its status through the Page token that owns it.
		if t.Kind != parse.KindPost && reFBDigits.MatchString(t.ExternalID) {
			for _, pt := range tokens {
				v, n, err := s.cli.FBVideo(ctx, app, pt.token, t.ExternalID)
				calls += n
				if err != nil {
					// One bad token shouldn't hide the public check below.
					issues = append(issues, Issue{"fb_token_problem", SevWarn, "couldn't read it with the Page token of " + pt.Name + ": " + err.Error()})
					continue
				}
				if v != nil && v.Found {
					details["fb_video"], details["page_id"] = v, pt.PageID
					issues = append(issues, ClassifyFBVideo(v)...)
					if ti := TokenExpiryIssue(pt.Cred.ExpiresAt, s.now()); ti != nil {
						issues = append(issues, *ti)
					}
					if v.Title != "" {
						if err := s.st.UpdateTargetMeta(ctx, t.ID, v.Title, "{}"); err == nil {
							o.Name = v.Title
						}
					}
					break
				}
			}
		}
		// Public view: does the URL resolve and embed for everyone?
		if app != nil {
			kind, what := "video", "video"
			if t.Kind == parse.KindPost {
				kind, what = "post", "post"
			}
			oe, n, err := s.cli.FBOEmbed(ctx, *app, kind, pageURL)
			calls += n
			if err != nil {
				apiErr = err
				break
			}
			details["oembed"] = oe
			issues = append(issues, ClassifyFBOEmbed(oe, what)...)
		}
		if details["fb_video"] == nil && details["oembed"] == nil {
			issues = append(issues, Issue{"fb_unchecked", SevWarn, "not one of your Pages' videos, and no Meta app for the public check"})
		}

	default:
		o.Status, o.Summary = StatusSkipped, "unsupported Facebook target kind: "+t.Kind
		return o
	}

	s.metaSpend(ctx, calls)
	latency := int(s.now().Sub(start).Milliseconds())
	if apiErr != nil {
		o.Status, o.Summary = StatusError, apiErr.Error()
		s.save(ctx, t.ID, o.Status, o.Summary, latency, map[string]any{"error": apiErr.Error()})
		return o
	}
	details["issues"] = issues
	o.Status, o.Summary = rollup(issues), Summary(issues)
	s.save(ctx, t.ID, o.Status, o.Summary, latency, details)
	return o
}

// PageTokenExpiresSoon reports a token that runs out within a week (Admin list).
func PageTokenExpiresSoon(c store.Credential, now time.Time) bool {
	return c.ExpiresAt != nil && time.Unix(*c.ExpiresAt, 0).Sub(now) < 7*24*time.Hour
}
