// Package wall holds the GeoView multi-view layout: a grid of panels, each
// showing one channel or page through the site's own embeddable player.
package wall

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"

	"geopulse/internal/crypto"
	"geopulse/internal/store"
)

const (
	MaxCols     = 6
	MaxRows     = 6
	MaxTitle    = 80
	MaxURL      = 2000
	settingKey  = "wall"
	HostMarker  = "__HOST__" // replaced with the page's host name (Twitch requires parent=)
	defaultCols = 2
	defaultRows = 2
)

// Kinds of panel.
const (
	KindYouTube         = "youtube"          // one video or live video
	KindYouTubeLive     = "youtube_live"     // a channel's current live stream
	KindYouTubePlaylist = "youtube_playlist" // a playlist
	KindYouTubeHandle   = "youtube_handle"   // @handle: must be resolved to a channel ID first
	KindTwitch          = "twitch"
	KindVimeo           = "vimeo"
	KindWeb             = "web" // any other https page
)

var kindLabels = map[string]string{
	KindYouTube:         "YouTube video",
	KindYouTubeLive:     "YouTube channel live",
	KindYouTubePlaylist: "YouTube playlist",
	KindTwitch:          "Twitch",
	KindVimeo:           "Vimeo",
	KindWeb:             "Web page",
}

// Panel is one cell of the wall.
type Panel struct {
	Title string `json:"title"`
	URL   string `json:"url"`            // what the admin pasted
	Kind  string `json:"kind,omitempty"` // empty = blank panel
	Src   string `json:"src,omitempty"`  // iframe src
	Loop  bool   `json:"loop,omitempty"` // replay from the start when it ends
}

// CanLoop reports whether the panel's player can replay when it ends. Live
// streams don't end, Twitch embeds have no loop option, and web pages aren't
// players.
func (p Panel) CanLoop() bool {
	switch p.Kind {
	case KindYouTube, KindYouTubePlaylist, KindVimeo:
		return true
	}
	return false
}

// loopParams are added to the iframe src when Loop is on. A single YouTube
// video only loops when it is also given as its own one-item playlist.
func (p Panel) loopParams() string {
	if !p.Loop || !p.CanLoop() {
		return ""
	}
	if p.Kind == KindYouTube {
		if m := reEmbedID.FindStringSubmatch(p.Src); m != nil {
			return "&loop=1&playlist=" + m[1]
		}
		return ""
	}
	return "&loop=1"
}

// Label is a short human description of the panel's kind.
func (p Panel) Label() string { return kindLabels[p.Kind] }

// HasSoundControl reports whether the wall can mute/unmute this player itself.
func (p Panel) HasSoundControl() bool {
	switch p.Kind {
	case KindYouTube, KindYouTubeLive, KindYouTubePlaylist, KindVimeo:
		return true
	}
	return false
}

// Sandboxed reports whether the panel's iframe gets a sandbox (generic pages,
// so a page can't navigate the whole wall away).
func (p Panel) Sandboxed() bool { return p.Kind == KindWeb }

// SrcFor returns the iframe src for a page served on host.
func (p Panel) SrcFor(host string) string {
	if i := strings.LastIndexByte(host, ':'); i >= 0 && !strings.Contains(host[i:], "]") {
		host = host[:i]
	}
	host = strings.Trim(host, "[]")
	return strings.ReplaceAll(p.Src, HostMarker, url.QueryEscape(host)) + p.loopParams()
}

// Config is the whole wall.
type Config struct {
	Cols   int     `json:"cols"`
	Rows   int     `json:"rows"`
	Panels []Panel `json:"panels"`
}

// Count is the number of panels shown.
func (c Config) Count() int { return c.Cols * c.Rows }

// Normalize clamps the grid and pads/trims Panels to exactly Count().
func (c *Config) Normalize() {
	if c.Cols < 1 || c.Cols > MaxCols {
		c.Cols = defaultCols
	}
	if c.Rows < 1 || c.Rows > MaxRows {
		c.Rows = defaultRows
	}
	n := c.Count()
	for len(c.Panels) < n {
		c.Panels = append(c.Panels, Panel{})
	}
	c.Panels = c.Panels[:n]
}

// Load returns the saved wall, or an empty 2×2 wall.
func Load(ctx context.Context, st *store.Store, box *crypto.Box) (Config, error) {
	var c Config
	raw, ok, err := st.GetSetting(ctx, box, settingKey)
	if err != nil {
		return c, err
	}
	if ok {
		if err := json.Unmarshal([]byte(raw), &c); err != nil {
			return c, fmt.Errorf("wall setting: %w", err)
		}
	}
	c.Normalize()
	return c, nil
}

func Save(ctx context.Context, st *store.Store, box *crypto.Box, c Config) error {
	c.Normalize()
	b, err := json.Marshal(c)
	if err != nil {
		return err
	}
	return st.SetSetting(ctx, box, settingKey, string(b))
}

var (
	reVideoID   = regexp.MustCompile(`^[A-Za-z0-9_-]{11}$`)
	reChannelID = regexp.MustCompile(`^UC[A-Za-z0-9_-]{22}$`)
	reListID    = regexp.MustCompile(`^[A-Za-z0-9_-]{10,64}$`)
	reHandle    = regexp.MustCompile(`^@[A-Za-z0-9._-]{3,30}$`)
	reTwitch    = regexp.MustCompile(`^[A-Za-z0-9_]{3,25}$`)
	reDigits    = regexp.MustCompile(`^[0-9]{1,15}$`)
	reEmbedID   = regexp.MustCompile(`/embed/([A-Za-z0-9_-]{11})\?`)
)

// ErrUnsupported is returned for links that can't be shown in a panel.
var ErrUnsupported = errors.New("unsupported link")

const ytParams = "autoplay=1&mute=1&playsinline=1&enablejsapi=1&rel=0"

// YouTubeLiveSrc is the embed for a channel's current live stream.
func YouTubeLiveSrc(channelID string) string {
	return "https://www.youtube.com/embed/live_stream?channel=" + channelID + "&" + ytParams
}

// ToPanel turns a pasted link into a panel. A YouTube @handle comes back with
// Kind KindYouTubeHandle and Src holding the handle; the caller resolves it.
func ToPanel(title, raw string) (Panel, error) {
	p := Panel{Title: strings.TrimSpace(title), URL: strings.TrimSpace(raw)}
	if len([]rune(p.Title)) > MaxTitle {
		return p, fmt.Errorf("title is longer than %d characters", MaxTitle)
	}
	if p.URL == "" {
		return p, nil // blank panel
	}
	if len(p.URL) > MaxURL {
		return p, fmt.Errorf("link is longer than %d characters", MaxURL)
	}
	s := p.URL
	if !strings.Contains(s, "://") {
		if reHandle.MatchString(s) {
			s = "https://www.youtube.com/" + s
		} else {
			s = "https://" + s
		}
	}
	u, err := url.Parse(s)
	if err != nil || u.Host == "" {
		return p, fmt.Errorf("%w: not a valid link", ErrUnsupported)
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
	case "http":
		return p, fmt.Errorf("%w: use the https:// version of the link", ErrUnsupported)
	default:
		return p, fmt.Errorf("%w: only https links can be shown", ErrUnsupported)
	}
	if u.User != nil {
		return p, fmt.Errorf("%w: links with a user name or password are not allowed", ErrUnsupported)
	}
	host := strings.ToLower(u.Hostname())
	host = strings.TrimPrefix(host, "www.")
	host = strings.TrimPrefix(host, "m.")
	segs := strings.Split(strings.Trim(u.Path, "/"), "/")
	q := u.Query()

	switch host {
	case "youtube.com", "music.youtube.com", "youtube-nocookie.com", "youtu.be":
		return youtube(p, host, segs, q)
	case "twitch.tv", "player.twitch.tv":
		return twitch(p, host, segs, q)
	case "vimeo.com", "player.vimeo.com":
		return vimeo(p, host, segs)
	}
	p.Kind, p.Src = KindWeb, u.String()
	return p, nil
}

func youtube(p Panel, host string, segs []string, q url.Values) (Panel, error) {
	video := func(id string) (Panel, error) {
		if !reVideoID.MatchString(id) {
			return p, fmt.Errorf("%w: that YouTube video ID doesn't look right", ErrUnsupported)
		}
		p.Kind, p.Src = KindYouTube, "https://www.youtube.com/embed/"+id+"?"+ytParams
		return p, nil
	}
	first := segs[0]
	if host == "youtu.be" {
		return video(first)
	}
	switch {
	case first == "watch":
		if v := q.Get("v"); v != "" {
			return video(v)
		}
	case first == "shorts" || first == "live" || first == "v" || first == "embed":
		if len(segs) > 1 {
			if first == "embed" && segs[1] == "live_stream" {
				if ch := q.Get("channel"); reChannelID.MatchString(ch) {
					p.Kind, p.Src = KindYouTubeLive, YouTubeLiveSrc(ch)
					return p, nil
				}
				break
			}
			if first == "embed" && segs[1] == "videoseries" {
				break // handled by list= below
			}
			return video(segs[1])
		}
	case first == "channel":
		if len(segs) > 1 && reChannelID.MatchString(segs[1]) {
			p.Kind, p.Src = KindYouTubeLive, YouTubeLiveSrc(segs[1])
			return p, nil
		}
	case strings.HasPrefix(first, "@"):
		if reHandle.MatchString(first) {
			p.Kind, p.Src = KindYouTubeHandle, first
			return p, nil
		}
	}
	if list := q.Get("list"); reListID.MatchString(list) {
		p.Kind, p.Src = KindYouTubePlaylist, "https://www.youtube.com/embed/videoseries?list="+list+"&"+ytParams
		return p, nil
	}
	return p, fmt.Errorf("%w: paste a YouTube video, live, playlist, /channel/UC… or @handle link", ErrUnsupported)
}

func twitch(p Panel, host string, segs []string, q url.Values) (Panel, error) {
	const tail = "&parent=" + HostMarker + "&autoplay=true&muted=true"
	if host == "player.twitch.tv" {
		if ch := q.Get("channel"); reTwitch.MatchString(ch) {
			segs = []string{ch}
		} else if v := strings.TrimPrefix(q.Get("video"), "v"); reDigits.MatchString(v) {
			segs = []string{"videos", v}
		}
	}
	if len(segs) >= 2 && segs[0] == "videos" && reDigits.MatchString(segs[1]) {
		p.Kind, p.Src = KindTwitch, "https://player.twitch.tv/?video=v"+segs[1]+tail
		return p, nil
	}
	switch segs[0] {
	case "", "directory", "videos", "search", "settings", "downloads", "p":
	default:
		if reTwitch.MatchString(segs[0]) {
			p.Kind, p.Src = KindTwitch, "https://player.twitch.tv/?channel="+strings.ToLower(segs[0])+tail
			return p, nil
		}
	}
	return p, fmt.Errorf("%w: paste a twitch.tv/<channel> or twitch.tv/videos/<id> link", ErrUnsupported)
}

func vimeo(p Panel, host string, segs []string) (Panel, error) {
	const params = "?autoplay=1&muted=1"
	if host == "player.vimeo.com" && len(segs) >= 2 && segs[0] == "video" && reDigits.MatchString(segs[1]) {
		p.Kind, p.Src = KindVimeo, "https://player.vimeo.com/video/"+segs[1]+params
		return p, nil
	}
	if len(segs) >= 2 && segs[0] == "event" && reDigits.MatchString(segs[1]) {
		p.Kind, p.Src = KindVimeo, "https://vimeo.com/event/"+segs[1]+"/embed"+params
		return p, nil
	}
	if reDigits.MatchString(segs[len(segs)-1]) {
		p.Kind, p.Src = KindVimeo, "https://player.vimeo.com/video/"+segs[len(segs)-1]+params
		return p, nil
	}
	return p, fmt.Errorf("%w: paste a vimeo.com/<number> link", ErrUnsupported)
}
