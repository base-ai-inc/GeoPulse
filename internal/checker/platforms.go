package checker

import (
	"context"
	"strings"
)

// TwitchApp is a registered Twitch application (client credentials).
type TwitchApp struct {
	ClientID string
	Secret   string
}

func twitchHeaders(app TwitchApp) map[string]string {
	return map[string]string{"X-Twitch-Client-Id": app.ClientID, "X-Twitch-Client-Secret": app.Secret}
}

// OEmbed is a public oEmbed answer for a TikTok, Vimeo, X or Instagram URL.
type OEmbed struct {
	Found        bool   `json:"found"`
	Code         int    `json:"code,omitempty"` // platform HTTP status (or Meta error code)
	Message      string `json:"message,omitempty"`
	ResolvedURL  string `json:"resolved_url,omitempty"` // TikTok short link target
	Type         string `json:"type,omitempty"`
	Title        string `json:"title,omitempty"`
	AuthorName   string `json:"author_name,omitempty"`
	AuthorURL    string `json:"author_url,omitempty"`
	ProviderName string `json:"provider_name,omitempty"`
	Thumbnail    string `json:"thumbnail_url,omitempty"`
	HasHTML      bool   `json:"has_html,omitempty"`
	VideoID      any    `json:"video_id,omitempty"`
	Duration     any    `json:"duration,omitempty"`
}

type TwitchChannel struct {
	Found           bool   `json:"found"`
	ID              string `json:"id,omitempty"`
	Login           string `json:"login,omitempty"`
	DisplayName     string `json:"display_name,omitempty"`
	BroadcasterType string `json:"broadcaster_type,omitempty"`
	Type            string `json:"type,omitempty"`
	Thumbnail       string `json:"thumbnail,omitempty"`
	Live            bool   `json:"live"`
	StreamTitle     string `json:"stream_title,omitempty"`
	GameName        string `json:"game_name,omitempty"`
	StartedAt       string `json:"started_at,omitempty"`
	ViewerCount     *int64 `json:"viewer_count,omitempty"`
}

type TwitchVideo struct {
	Found     bool   `json:"found"`
	ID        string `json:"id"`
	Title     string `json:"title,omitempty"`
	UserLogin string `json:"user_login,omitempty"`
	UserName  string `json:"user_name,omitempty"`
	Viewable  string `json:"viewable,omitempty"` // public | private
	Type      string `json:"type,omitempty"`     // archive | highlight | upload
	Duration  string `json:"duration,omitempty"`
	CreatedAt string `json:"created_at,omitempty"`
	Thumbnail string `json:"thumbnail,omitempty"`
	ViewCount *int64 `json:"view_count,omitempty"`
}

type TwitchClip struct {
	Found           bool     `json:"found"`
	ID              string   `json:"id"`
	Title           string   `json:"title,omitempty"`
	BroadcasterName string   `json:"broadcaster_name,omitempty"`
	CreatorName     string   `json:"creator_name,omitempty"`
	Duration        *float64 `json:"duration,omitempty"`
	CreatedAt       string   `json:"created_at,omitempty"`
	Thumbnail       string   `json:"thumbnail,omitempty"`
	ViewCount       *int64   `json:"view_count,omitempty"`
}

// TwitchResult is one Helix check; exactly one field is set.
type TwitchResult struct {
	Channel *TwitchChannel `json:"channel,omitempty"`
	Video   *TwitchVideo   `json:"video,omitempty"`
	Clip    *TwitchClip    `json:"clip,omitempty"`
}

// OEmbed checks a public TikTok, Vimeo or X URL. The int is the number of
// HTTP calls made (a TikTok short link adds its redirects).
func (c *Client) OEmbed(ctx context.Context, platform, url string) (*OEmbed, int, error) {
	var out struct {
		OEmbed *OEmbed `json:"oembed"`
	}
	n, err := c.postWith(ctx, "/oembed", nil, map[string]string{"platform": platform, "url": url}, &out)
	return out.OEmbed, n, err
}

// InstagramOEmbed checks a public Instagram post through the Meta app.
func (c *Client) InstagramOEmbed(ctx context.Context, app MetaApp, url string) (*OEmbed, int, error) {
	var out struct {
		OEmbed *OEmbed `json:"oembed"`
	}
	n, err := c.postWith(ctx, "/instagram/oembed", appHeaders(app), map[string]string{"url": url}, &out)
	return out.OEmbed, n, err
}

// TwitchTest gets an app token and reads one public user.
func (c *Client) TwitchTest(ctx context.Context, app TwitchApp) (int, error) {
	var out struct {
		OK bool `json:"ok"`
	}
	return c.postWith(ctx, "/twitch/test", twitchHeaders(app), map[string]string{}, &out)
}

// TwitchCheck reads a channel (with live state), a video or a clip.
func (c *Client) TwitchCheck(ctx context.Context, app TwitchApp, kind, id string) (*TwitchResult, int, error) {
	var out TwitchResult
	n, err := c.postWith(ctx, "/twitch/check", twitchHeaders(app), map[string]string{"kind": kind, "id": id}, &out)
	if err != nil {
		return nil, n, err
	}
	return &out, n, nil
}

// platformError words api-checker errors for the oEmbed platforms and Twitch.
func platformError(e *APIError) (string, bool) {
	p, reason, ok := strings.Cut(e.Reason, "_")
	name := map[string]string{"tiktok": "TikTok", "vimeo": "Vimeo", "x": "X", "twitch": "Twitch"}[p]
	if !ok || name == "" {
		return "", false
	}
	switch reason {
	case "rate", "rate_limited":
		return name + " rate limit reached — try again later", true
	case "auth":
		return e.Message + " — check the Twitch app in Admin → Credentials", true
	case "redirect":
		return name + ": " + e.Message, true
	}
	return name + ": " + e.Message, true
}
