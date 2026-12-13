// Package checker is the Go client for the internal Python api-checker service.
package checker

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

type Client struct {
	base  string
	token string
	http  *http.Client
}

func New(baseURL, token string) *Client {
	return &Client{
		base:  strings.TrimRight(baseURL, "/"),
		token: token,
		http:  &http.Client{Timeout: 90 * time.Second},
	}
}

// APIError is a failed api-checker call. QuotaUnits is what the call still cost.
type APIError struct {
	Status         int    // api-checker HTTP status
	UpstreamStatus int    // platform API HTTP status (0 if not reached)
	Reason         string // e.g. quotaExceeded, keyInvalid, network
	Message        string
	QuotaUnits     int
}

func (e *APIError) Error() string {
	switch {
	case e.Reason == "not_configured":
		return "GEOPULSE_CHECKER_TOKEN is not set (at least 16 characters) — add it to .env and restart"
	case e.Status == http.StatusUnauthorized:
		return "api-checker rejected the token — GEOPULSE_CHECKER_TOKEN must match on the server and the api-checker"
	case e.Reason == "quotaExceeded":
		return "YouTube daily quota exceeded — checks resume after midnight Pacific time"
	case e.Reason == "keyInvalid" || e.Reason == "API_KEY_INVALID" || e.Reason == "badRequest" && strings.Contains(e.Message, "API key not valid"):
		return "YouTube API key is invalid — update it in Admin → Credentials"
	case e.Reason == "accessNotConfigured" || e.Reason == "SERVICE_DISABLED":
		return "YouTube Data API v3 is not enabled for this key's Google Cloud project"
	case e.Reason == "network":
		return "could not reach the platform API (network error)"
	case strings.HasPrefix(e.Reason, "fb_"):
		return metaError(e)
	}
	if msg, ok := platformError(e); ok {
		return msg
	}
	switch {
	case e.Status == 0:
		return "api-checker unreachable: " + e.Message
	}
	if e.Message != "" {
		return fmt.Sprintf("%s (%s)", e.Message, e.Reason)
	}
	return fmt.Sprintf("api-checker error %d", e.Status)
}

type Stats struct {
	Views    *int64 `json:"views"`
	Likes    *int64 `json:"likes"`
	Comments *int64 `json:"comments"`
}

type Live struct {
	ActualStart       *string `json:"actual_start"`
	ActualEnd         *string `json:"actual_end"`
	ScheduledStart    *string `json:"scheduled_start"`
	ConcurrentViewers *int64  `json:"concurrent_viewers"`
}

type RegionRestriction struct {
	Allowed []string `json:"allowed"`
	Blocked []string `json:"blocked"`
}

type Video struct {
	ID                   string             `json:"id"`
	Found                bool               `json:"found"`
	Title                string             `json:"title,omitempty"`
	ChannelID            string             `json:"channel_id,omitempty"`
	ChannelTitle         string             `json:"channel_title,omitempty"`
	PublishedAt          string             `json:"published_at,omitempty"`
	Thumbnail            string             `json:"thumbnail,omitempty"`
	LiveBroadcastContent string             `json:"live_broadcast_content,omitempty"`
	PrivacyStatus        string             `json:"privacy_status,omitempty"`
	UploadStatus         string             `json:"upload_status,omitempty"`
	FailureReason        string             `json:"failure_reason,omitempty"`
	RejectionReason      string             `json:"rejection_reason,omitempty"`
	Embeddable           *bool              `json:"embeddable,omitempty"`
	MadeForKids          *bool              `json:"made_for_kids,omitempty"`
	PublicStatsViewable  *bool              `json:"public_stats_viewable,omitempty"`
	License              string             `json:"license,omitempty"`
	RegionRestriction    *RegionRestriction `json:"region_restriction,omitempty"`
	YTRating             string             `json:"yt_rating,omitempty"`
	Duration             string             `json:"duration,omitempty"`
	Definition           string             `json:"definition,omitempty"`
	Stats                *Stats             `json:"stats,omitempty"`
	Live                 *Live              `json:"live,omitempty"`
}

type Channel struct {
	ID                    string `json:"id"`
	Found                 bool   `json:"found"`
	Title                 string `json:"title,omitempty"`
	Handle                string `json:"handle,omitempty"`
	Description           string `json:"description,omitempty"`
	Thumbnail             string `json:"thumbnail,omitempty"`
	Country               string `json:"country,omitempty"`
	PrivacyStatus         string `json:"privacy_status,omitempty"`
	IsLinked              *bool  `json:"is_linked,omitempty"`
	MadeForKids           *bool  `json:"made_for_kids,omitempty"`
	UploadsPlaylistID     string `json:"uploads_playlist_id,omitempty"`
	SubscriberCount       *int64 `json:"subscriber_count,omitempty"`
	HiddenSubscriberCount *bool  `json:"hidden_subscriber_count,omitempty"`
	VideoCount            *int64 `json:"video_count,omitempty"`
	ViewCount             *int64 `json:"view_count,omitempty"`
}

type Playlist struct {
	ID            string `json:"id"`
	Title         string `json:"title"`
	ChannelID     string `json:"channel_id"`
	ChannelTitle  string `json:"channel_title"`
	PrivacyStatus string `json:"privacy_status"`
	ItemCount     *int   `json:"item_count"`
}

// Configured reports whether a usable shared token is set.
func (c *Client) Configured() bool { return len(c.token) >= 16 }

func (c *Client) post(ctx context.Context, path, apiKey string, body, out any) (int, error) {
	return c.postWith(ctx, path, map[string]string{"X-YouTube-Api-Key": apiKey}, body, out)
}

// postWith calls the api-checker with the given credential headers.
func (c *Client) postWith(ctx context.Context, path string, headers map[string]string, body, out any) (int, error) {
	if !c.Configured() {
		return 0, &APIError{Reason: "not_configured"}
	}
	b, err := json.Marshal(body)
	if err != nil {
		return 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+path, bytes.NewReader(b))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.token)
	for k, v := range headers {
		if v != "" {
			req.Header.Set(k, v)
		}
	}
	res, err := c.http.Do(req)
	if err != nil {
		return 0, &APIError{Message: err.Error()}
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 32<<20))
	if err != nil {
		return 0, &APIError{Status: res.StatusCode, Message: err.Error()}
	}
	var meta struct {
		QuotaUnits int `json:"quota_units"`
		Error      *struct {
			UpstreamStatus int    `json:"upstream_status"`
			Reason         string `json:"reason"`
			Message        string `json:"message"`
		} `json:"error"`
		Detail any `json:"detail"`
	}
	_ = json.Unmarshal(raw, &meta)
	if res.StatusCode != http.StatusOK {
		e := &APIError{Status: res.StatusCode, QuotaUnits: meta.QuotaUnits}
		if meta.Error != nil {
			e.UpstreamStatus, e.Reason, e.Message = meta.Error.UpstreamStatus, meta.Error.Reason, meta.Error.Message
		} else {
			e.Reason = "checker_" + http.StatusText(res.StatusCode)
			e.Message = fmt.Sprint(meta.Detail)
		}
		return e.QuotaUnits, e
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return meta.QuotaUnits, fmt.Errorf("decode api-checker response: %w", err)
	}
	return meta.QuotaUnits, nil
}

func (c *Client) Health(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+"/health", nil)
	if err != nil {
		return err
	}
	res, err := c.http.Do(req)
	if err != nil {
		return err
	}
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("api-checker health: HTTP %d", res.StatusCode)
	}
	return nil
}

func (c *Client) TestKey(ctx context.Context, key string) (int, error) {
	var out struct{}
	return c.post(ctx, "/youtube/test-key", key, struct{}{}, &out)
}

func (c *Client) Videos(ctx context.Context, key string, ids []string) ([]Video, int, error) {
	var out struct {
		Videos []Video `json:"videos"`
	}
	units, err := c.post(ctx, "/youtube/videos", key, map[string]any{"video_ids": ids}, &out)
	return out.Videos, units, err
}

// ResolveChannel looks a channel up by "handle", "channel_id" or "username". nil = not found.
func (c *Client) ResolveChannel(ctx context.Context, key, by, value string) (*Channel, int, error) {
	var out struct {
		Channel *Channel `json:"channel"`
	}
	units, err := c.post(ctx, "/youtube/resolve-channel", key, map[string]string{by: value}, &out)
	return out.Channel, units, err
}

func (c *Client) SearchChannels(ctx context.Context, key, query string) ([]Channel, int, error) {
	var out struct {
		Channels []Channel `json:"channels"`
	}
	units, err := c.post(ctx, "/youtube/search-channels", key, map[string]any{"query": query, "max_results": 5}, &out)
	return out.Channels, units, err
}

func (c *Client) Playlist(ctx context.Context, key, id string, max int) (*Playlist, []string, int, error) {
	var out struct {
		Playlist *Playlist `json:"playlist"`
		VideoIDs []string  `json:"video_ids"`
	}
	units, err := c.post(ctx, "/youtube/playlist", key, map[string]any{"playlist_id": id, "max_items": max}, &out)
	return out.Playlist, out.VideoIDs, units, err
}

func (c *Client) ChannelSweep(ctx context.Context, key, channelID string, max int) (*Channel, []Video, int, error) {
	var out struct {
		Channel *Channel `json:"channel"`
		Videos  []Video  `json:"videos"`
	}
	units, err := c.post(ctx, "/youtube/channel-sweep", key, map[string]any{"channel_id": channelID, "max_videos": max}, &out)
	return out.Channel, out.Videos, units, err
}
