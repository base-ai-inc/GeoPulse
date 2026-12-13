package checker

import (
	"context"
	"fmt"
)

// MetaApp is the Meta (Facebook) app GeoPulse uses for oEmbed and for
// inspecting tokens.
type MetaApp struct {
	ID     string
	Secret string
}

// Token is the app access token ("id|secret").
func (a MetaApp) Token() string { return a.ID + "|" + a.Secret }

func metaError(e *APIError) string {
	switch e.Reason {
	case "fb_190":
		return "Facebook token is invalid or expired — replace it in Admin → Credentials (" + e.Message + ")"
	case "fb_101", "fb_1":
		return "Meta rejected the App ID or App Secret (" + e.Message + ")"
	case "fb_4", "fb_17", "fb_32", "fb_613", "fb_80001", "fb_80004":
		return "Meta rate limit reached — try again later (" + e.Message + ")"
	case "fb_10", "fb_200", "fb_3":
		return "the Meta app or token is missing a permission or feature: " + e.Message
	}
	return fmt.Sprintf("Facebook: %s (%s)", e.Message, e.Reason)
}

type FBApp struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type FBToken struct {
	IsValid     bool     `json:"is_valid"`
	Type        string   `json:"type"` // PAGE | USER | APP
	AppID       string   `json:"app_id"`
	ProfileID   string   `json:"profile_id"`
	UserID      string   `json:"user_id"`
	ExpiresAt   *int64   `json:"expires_at"` // 0 = never
	DataExpires *int64   `json:"data_access_expires_at"`
	Scopes      []string `json:"scopes"`
	Error       string   `json:"error"`
}

// FBPageToken is a Page and its own access token.
type FBPageToken struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Link        string `json:"link"`
	AccessToken string `json:"access_token"`
}

type FBOEmbed struct {
	Found        bool   `json:"found"`
	Type         string `json:"type,omitempty"`
	ProviderName string `json:"provider_name,omitempty"`
	AuthorName   string `json:"author_name,omitempty"`
	Width        any    `json:"width,omitempty"`
	Height       any    `json:"height,omitempty"`
	HasHTML      bool   `json:"has_html,omitempty"`
	Code         int    `json:"code,omitempty"`
	Message      string `json:"message,omitempty"`
}

type FBVideo struct {
	ID              string   `json:"id"`
	Found           bool     `json:"found"`
	Title           string   `json:"title,omitempty"`
	PermalinkURL    string   `json:"permalink_url,omitempty"`
	CreatedTime     string   `json:"created_time,omitempty"`
	Published       *bool    `json:"published,omitempty"`
	Embeddable      *bool    `json:"embeddable,omitempty"`
	Length          *float64 `json:"length,omitempty"`
	VideoStatus     string   `json:"video_status,omitempty"`
	UploadingPhase  string   `json:"uploading_phase,omitempty"`
	ProcessingPhase string   `json:"processing_phase,omitempty"`
	PublishingPhase string   `json:"publishing_phase,omitempty"`
	Code            int      `json:"code,omitempty"`
	Message         string   `json:"message,omitempty"`
}

type FBPage struct {
	ID             string `json:"id"`
	Found          bool   `json:"found"`
	Name           string `json:"name"`
	Link           string `json:"link"`
	IsPublished    *bool  `json:"is_published"`
	FanCount       *int64 `json:"fan_count"`
	FollowersCount *int64 `json:"followers_count"`
}

type FBSweep struct {
	Page       *FBPage   `json:"page"`
	Videos     []FBVideo `json:"videos"`
	Reels      []FBVideo `json:"reels"`
	ReelsError string    `json:"reels_error,omitempty"`
}

func appHeaders(app MetaApp) map[string]string {
	return map[string]string{"X-Meta-Token": app.Token()}
}

func pageHeaders(app *MetaApp, token string) map[string]string {
	h := map[string]string{"X-Meta-Token": token}
	if app != nil {
		h["X-Meta-App-Secret"] = app.Secret
	}
	return h
}

// FBTestApp checks the App ID and Secret by reading the app's name.
func (c *Client) FBTestApp(ctx context.Context, app MetaApp) (*FBApp, int, error) {
	var out struct {
		App *FBApp `json:"app"`
	}
	n, err := c.postWith(ctx, "/facebook/test-app", appHeaders(app), map[string]string{"app_id": app.ID}, &out)
	return out.App, n, err
}

// FBInspectToken describes a pasted token. A Page token comes back as one
// Page; a user token is exchanged for the Pages it manages, each with a Page
// token that doesn't expire.
func (c *Client) FBInspectToken(ctx context.Context, app MetaApp, token string) (*FBToken, []FBPageToken, int, error) {
	var out struct {
		Token *FBToken      `json:"token"`
		Pages []FBPageToken `json:"pages"`
	}
	h := appHeaders(app)
	h["X-Meta-App-Secret"] = app.Secret
	n, err := c.postWith(ctx, "/facebook/inspect-token", h, map[string]string{"input_token": token, "app_id": app.ID}, &out)
	return out.Token, out.Pages, n, err
}

// FBOEmbed asks Meta whether a public URL resolves and can be embedded.
// kind is video, post or page.
func (c *Client) FBOEmbed(ctx context.Context, app MetaApp, kind, url string) (*FBOEmbed, int, error) {
	var out struct {
		OEmbed *FBOEmbed `json:"oembed"`
	}
	n, err := c.postWith(ctx, "/facebook/oembed", appHeaders(app), map[string]string{"url": url, "kind": kind}, &out)
	return out.OEmbed, n, err
}

// FBVideo reads a video's status with a Page token.
func (c *Client) FBVideo(ctx context.Context, app *MetaApp, pageToken, videoID string) (*FBVideo, int, error) {
	var out struct {
		Video *FBVideo `json:"video"`
	}
	n, err := c.postWith(ctx, "/facebook/video", pageHeaders(app, pageToken), map[string]string{"video_id": videoID}, &out)
	return out.Video, n, err
}

// FBPageSweep reads a Page and its latest videos and reels.
func (c *Client) FBPageSweep(ctx context.Context, app *MetaApp, pageToken, pageID string, max int) (*FBSweep, int, error) {
	var out FBSweep
	n, err := c.postWith(ctx, "/facebook/page-sweep", pageHeaders(app, pageToken), map[string]any{"page_id": pageID, "max_videos": max}, &out)
	return &out, n, err
}
