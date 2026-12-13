// Package parse detects what a pasted line refers to: platform, kind and ID.
// Detection is purely local (no network); resolving names/handles to IDs
// happens later through the platform APIs.
package parse

import (
	"net/url"
	"regexp"
	"strings"
)

const (
	YouTube   = "youtube"
	Facebook  = "facebook"
	TikTok    = "tiktok"
	Vimeo     = "vimeo"
	X         = "x"
	Instagram = "instagram"
	Twitch    = "twitch"
)

// Detection kinds.
const (
	KindVideo         = "video"
	KindShort         = "short"
	KindLive          = "live"
	KindPlaylist      = "playlist"
	KindChannelID     = "channel_id"
	KindHandle        = "handle"
	KindUsername      = "username"     // legacy youtube.com/user/NAME
	KindCustomURL     = "custom_url"   // youtube.com/c/NAME or youtube.com/NAME
	KindChannelSearch = "channel_name" // free text → search.list, then confirm
	KindPage          = "page"
	KindReel          = "reel"
	KindPost          = "post"
	KindProfile       = "profile"
	KindChannel       = "channel" // Twitch channel
	KindClip          = "clip"
	KindShortLink     = "short_link" // fb.watch / vm.tiktok.com style redirects
)

type Detection struct {
	Input    string `json:"input"`
	Platform string `json:"platform,omitempty"`
	Kind     string `json:"kind,omitempty"`
	ID       string `json:"id,omitempty"`
	URL      string `json:"url,omitempty"`
	Error    string `json:"error,omitempty"`
}

func (d Detection) OK() bool { return d.Error == "" }

var platformNames = map[string]string{
	YouTube: "YouTube", Facebook: "Facebook", TikTok: "TikTok", Vimeo: "Vimeo",
	X: "X", Instagram: "Instagram", Twitch: "Twitch",
}

var kindNames = map[string]string{
	KindVideo: "video", KindShort: "Short", KindLive: "live video", KindPlaylist: "playlist",
	KindChannelID: "channel", KindHandle: "channel handle", KindUsername: "channel (legacy user)",
	KindCustomURL: "channel (custom URL)", KindChannelSearch: "channel name → search",
	KindPage: "Page", KindReel: "reel", KindPost: "post", KindProfile: "profile",
	KindChannel: "channel", KindClip: "clip", KindShortLink: "short link",
}

// Label is a platform's display name ("TikTok"), or the code itself.
func Label(platform string) string {
	if n, ok := platformNames[platform]; ok {
		return n
	}
	return platform
}

// Label is the badge text, e.g. "YouTube · video".
func (d Detection) Label() string {
	if !d.OK() {
		return "Not recognised"
	}
	return platformNames[d.Platform] + " · " + kindNames[d.Kind]
}

// TargetKind is the kind stored on a target row.
func (d Detection) TargetKind() string {
	switch d.Kind {
	case KindVideo, KindShort, KindLive, KindShortLink:
		return "video"
	case KindChannelID, KindHandle, KindUsername, KindCustomURL, KindChannelSearch:
		return "channel"
	default:
		return d.Kind
	}
}

const MaxLines = 500

// Lines detects each non-blank line, dropping exact duplicates.
func Lines(text string) []Detection {
	var out []Detection
	seen := map[string]bool{}
	for _, raw := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || seen[line] {
			continue
		}
		seen[line] = true
		out = append(out, Detect(line))
		if len(out) >= MaxLines {
			break
		}
	}
	return out
}

var (
	reVideoID    = regexp.MustCompile(`^[A-Za-z0-9_-]{11}$`)
	reChannelID  = regexp.MustCompile(`^UC[A-Za-z0-9_-]{22}$`)
	rePlaylistID = regexp.MustCompile(`^(PL|UU|LL|FL|OL|RD|UL|OLAK5uy_)[A-Za-z0-9_-]{10,60}$`)
	reHandle     = regexp.MustCompile(`^@[A-Za-z0-9._-]{3,30}$`)
	reDigits     = regexp.MustCompile(`^[0-9]+$`)
	reSlug       = regexp.MustCompile(`^[A-Za-z0-9._-]{1,100}$`)
	reHasIDChar  = regexp.MustCompile(`[0-9_-]`)
	reScheme     = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.-]*:\S`) // "javascript:x", "mailto:x"
)

// Detect classifies one line.
func Detect(line string) Detection {
	in := strings.TrimSpace(line)
	d := Detection{Input: in}
	if in == "" {
		d.Error = "empty line"
		return d
	}
	if len(in) > 2048 {
		d.Error = "line too long"
		return d
	}

	// Bare identifiers (no URL).
	if (!strings.ContainsAny(in, "/.") && !reScheme.MatchString(in)) || reHandle.MatchString(in) {
		return detectBare(d)
	}

	u, err := parseURL(in)
	if err != nil {
		d.Error = "not a valid URL"
		return d
	}
	host := normHost(u.Hostname())
	switch {
	case host == "youtu.be" || host == "youtube.com" || host == "youtube-nocookie.com":
		return detectYouTube(d, host, u)
	case host == "facebook.com" || host == "fb.com" || host == "fb.watch":
		return detectFacebook(d, host, u)
	case host == "tiktok.com" || host == "vm.tiktok.com" || host == "vt.tiktok.com":
		return detectTikTok(d, host, u)
	case host == "vimeo.com" || host == "player.vimeo.com":
		return detectVimeo(d, host, u)
	case host == "x.com" || host == "twitter.com":
		return detectX(d, u)
	case host == "instagram.com" || host == "instagr.am":
		return detectInstagram(d, u)
	case host == "twitch.tv" || host == "clips.twitch.tv":
		return detectTwitch(d, host, u)
	}
	d.Error = "unsupported site: " + host
	return d
}

func detectBare(d Detection) Detection {
	in := d.Input
	switch {
	case reHandle.MatchString(in):
		return yt(d, KindHandle, strings.TrimPrefix(in, "@"))
	case reChannelID.MatchString(in):
		return yt(d, KindChannelID, in)
	case rePlaylistID.MatchString(in):
		return yt(d, KindPlaylist, in)
	case reVideoID.MatchString(in) && reHasIDChar.MatchString(in):
		// 11 chars with a digit, "-" or "_": a video ID. Plain words of 11
		// letters (e.g. "MammothClub") are treated as channel names instead.
		return yt(d, KindVideo, in)
	case reDigits.MatchString(in):
		if len(in) >= 12 {
			return fb(d, KindPage, in)
		}
		d.Error = "ambiguous number — paste the full URL"
		return d
	case len(in) <= 100:
		return yt(d, KindChannelSearch, in)
	}
	d.Error = "channel name too long"
	return d
}

func parseURL(s string) (*url.URL, error) {
	if !strings.Contains(s, "://") {
		s = "https://" + s
	}
	u, err := url.Parse(s)
	if err != nil {
		return nil, err
	}
	if u.Scheme != "http" && u.Scheme != "https" || u.Host == "" {
		return nil, url.InvalidHostError(u.Host)
	}
	return u, nil
}

func normHost(h string) string {
	h = strings.ToLower(strings.TrimSuffix(h, "."))
	for _, p := range []string{"www.", "m.", "mobile.", "music.", "web.", "touch."} {
		h = strings.TrimPrefix(h, p)
	}
	return h
}

func segments(u *url.URL) []string {
	var out []string
	for _, s := range strings.Split(u.Path, "/") {
		if s != "" {
			out = append(out, s)
		}
	}
	return out
}

// ---------- YouTube ----------

func yt(d Detection, kind, id string) Detection {
	d.Platform, d.Kind, d.ID = YouTube, kind, id
	switch kind {
	case KindVideo, KindLive:
		d.URL = "https://www.youtube.com/watch?v=" + id
	case KindShort:
		d.URL = "https://www.youtube.com/shorts/" + id
	case KindPlaylist:
		d.URL = "https://www.youtube.com/playlist?list=" + id
	case KindChannelID:
		d.URL = "https://www.youtube.com/channel/" + id
	case KindHandle:
		d.URL = "https://www.youtube.com/@" + id
	case KindUsername:
		d.URL = "https://www.youtube.com/user/" + id
	case KindCustomURL:
		d.URL = "https://www.youtube.com/c/" + id
	}
	return d
}

func ytVideo(d Detection, kind, id string) Detection {
	if !reVideoID.MatchString(id) {
		d.Error = "invalid YouTube video ID"
		return d
	}
	return yt(d, kind, id)
}

var ytReserved = map[string]bool{
	"feed": true, "results": true, "account": true, "about": true, "premium": true, "gaming": true,
	"hashtag": true, "redirect": true, "signin": true, "logout": true, "t": true, "kids": true,
}

func detectYouTube(d Detection, host string, u *url.URL) Detection {
	seg := segments(u)
	q := u.Query()
	if host == "youtu.be" {
		if len(seg) == 0 {
			d.Error = "missing video ID"
			return d
		}
		return ytVideo(d, KindVideo, seg[0])
	}
	if len(seg) == 0 {
		d.Error = "no video, channel or playlist in URL"
		return d
	}
	switch seg[0] {
	case "watch":
		if v := q.Get("v"); v != "" {
			return ytVideo(d, KindVideo, v)
		}
		if l := q.Get("list"); l != "" {
			return yt(d, KindPlaylist, l)
		}
	case "shorts":
		if len(seg) > 1 {
			return ytVideo(d, KindShort, seg[1])
		}
	case "live":
		if len(seg) > 1 {
			return ytVideo(d, KindLive, seg[1])
		}
	case "embed", "v", "e":
		if len(seg) > 1 {
			if seg[1] == "videoseries" && q.Get("list") != "" {
				return yt(d, KindPlaylist, q.Get("list"))
			}
			return ytVideo(d, KindVideo, seg[1])
		}
	case "playlist":
		if l := q.Get("list"); l != "" && reSlug.MatchString(l) {
			return yt(d, KindPlaylist, l)
		}
	case "channel":
		if len(seg) > 1 && reChannelID.MatchString(seg[1]) {
			return yt(d, KindChannelID, seg[1])
		}
		d.Error = "invalid channel ID"
		return d
	case "user":
		if len(seg) > 1 && reSlug.MatchString(seg[1]) {
			return yt(d, KindUsername, seg[1])
		}
	case "c":
		if len(seg) > 1 && reSlug.MatchString(seg[1]) {
			return yt(d, KindCustomURL, seg[1])
		}
	default:
		if strings.HasPrefix(seg[0], "@") && reHandle.MatchString(seg[0]) {
			return yt(d, KindHandle, seg[0][1:])
		}
		if !ytReserved[seg[0]] && reSlug.MatchString(seg[0]) {
			return yt(d, KindCustomURL, seg[0])
		}
	}
	d.Error = "unrecognised YouTube URL"
	return d
}

// ---------- Facebook ----------

func fb(d Detection, kind, id string) Detection {
	d.Platform, d.Kind, d.ID = Facebook, kind, id
	switch kind {
	case KindPage:
		if reDigits.MatchString(id) {
			d.URL = "https://www.facebook.com/profile.php?id=" + id
		} else {
			d.URL = "https://www.facebook.com/" + id
		}
	case KindVideo:
		d.URL = "https://www.facebook.com/watch/?v=" + id
	case KindReel:
		d.URL = "https://www.facebook.com/reel/" + id
	}
	return d
}

var fbReserved = map[string]bool{
	"watch": true, "groups": true, "events": true, "marketplace": true, "gaming": true, "help": true,
	"login": true, "login.php": true, "share": true, "sharer.php": true, "photo.php": true, "photo": true,
	"stories": true, "hashtag": true, "search": true, "settings": true, "notifications": true, "messages": true,
	"reel": true, "reels": true, "video.php": true, "story.php": true, "permalink.php": true, "pages": true,
}

func detectFacebook(d Detection, host string, u *url.URL) Detection {
	seg := segments(u)
	q := u.Query()
	if host == "fb.watch" {
		if len(seg) > 0 && reSlug.MatchString(seg[0]) {
			d.Platform, d.Kind, d.ID, d.URL = Facebook, KindShortLink, seg[0], "https://fb.watch/"+seg[0]+"/"
			return d
		}
		d.Error = "missing fb.watch code"
		return d
	}
	if len(seg) == 0 {
		d.Error = "no Page or video in URL"
		return d
	}
	switch seg[0] {
	case "watch":
		if v := q.Get("v"); reDigits.MatchString(v) {
			return fb(d, KindVideo, v)
		}
	case "video.php":
		if v := q.Get("v"); reDigits.MatchString(v) {
			return fb(d, KindVideo, v)
		}
	case "reel", "reels":
		if len(seg) > 1 && reDigits.MatchString(seg[1]) {
			return fb(d, KindReel, seg[1])
		}
	case "share":
		if len(seg) > 2 && (seg[1] == "v" || seg[1] == "r") && reSlug.MatchString(seg[2]) {
			d.Platform, d.Kind, d.ID = Facebook, KindShortLink, seg[2]
			d.URL = "https://www.facebook.com/share/" + seg[1] + "/" + seg[2] + "/"
			return d
		}
	case "profile.php":
		if id := q.Get("id"); reDigits.MatchString(id) {
			return fb(d, KindPage, id)
		}
	case "pages":
		// /pages/Name/123456789
		if len(seg) > 2 && reDigits.MatchString(seg[len(seg)-1]) {
			return fb(d, KindPage, seg[len(seg)-1])
		}
	default:
		if fbReserved[seg[0]] {
			break
		}
		if len(seg) >= 3 && seg[1] == "videos" {
			if id := seg[len(seg)-1]; reDigits.MatchString(id) {
				return fb(d, KindVideo, id)
			}
		}
		if len(seg) >= 3 && seg[1] == "posts" {
			d.Platform, d.Kind, d.ID = Facebook, KindPost, seg[2]
			d.URL = "https://www.facebook.com/" + seg[0] + "/posts/" + seg[2]
			return d
		}
		if reSlug.MatchString(seg[0]) {
			return fb(d, KindPage, seg[0])
		}
	}
	d.Error = "unrecognised Facebook URL"
	return d
}

// ---------- TikTok ----------

func detectTikTok(d Detection, host string, u *url.URL) Detection {
	seg := segments(u)
	d.Platform = TikTok
	if host == "vm.tiktok.com" || host == "vt.tiktok.com" || len(seg) == 2 && seg[0] == "t" {
		code := ""
		if len(seg) > 0 {
			code = seg[len(seg)-1]
		}
		if reSlug.MatchString(code) {
			d.Kind, d.ID, d.URL = KindShortLink, code, "https://"+u.Host+u.Path
			return d
		}
	}
	if len(seg) >= 1 && strings.HasPrefix(seg[0], "@") && len(seg[0]) > 1 {
		user := seg[0]
		if len(seg) >= 3 && (seg[1] == "video" || seg[1] == "photo") && reDigits.MatchString(seg[2]) {
			d.Kind, d.ID = KindVideo, seg[2]
			if seg[1] == "photo" {
				d.Kind = KindPost
			}
			d.URL = "https://www.tiktok.com/" + user + "/" + seg[1] + "/" + seg[2]
			return d
		}
		if len(seg) == 1 {
			d.Kind, d.ID, d.URL = KindProfile, user[1:], "https://www.tiktok.com/"+user
			return d
		}
	}
	if len(seg) >= 2 && seg[0] == "embed" && reDigits.MatchString(seg[len(seg)-1]) {
		d.Kind, d.ID = KindVideo, seg[len(seg)-1]
		d.URL = "https://www.tiktok.com/embed/v2/" + d.ID
		return d
	}
	d.Platform, d.Error = "", "unrecognised TikTok URL"
	return d
}

// ---------- Vimeo ----------

func detectVimeo(d Detection, host string, u *url.URL) Detection {
	seg := segments(u)
	d.Platform = Vimeo
	if host == "player.vimeo.com" {
		if len(seg) >= 2 && seg[0] == "video" && reDigits.MatchString(seg[1]) {
			d.Kind, d.ID, d.URL = KindVideo, seg[1], "https://vimeo.com/"+seg[1]
			return d
		}
	} else if len(seg) > 0 {
		switch {
		case reDigits.MatchString(seg[0]):
			d.Kind, d.ID, d.URL = KindVideo, seg[0], "https://vimeo.com/"+seg[0]
			if len(seg) > 1 && reSlug.MatchString(seg[1]) { // unlisted hash
				d.URL += "/" + seg[1]
			}
			return d
		case (seg[0] == "channels" || seg[0] == "groups") && len(seg) >= 3 && reDigits.MatchString(seg[len(seg)-1]):
			id := seg[len(seg)-1]
			d.Kind, d.ID, d.URL = KindVideo, id, "https://vimeo.com/"+id
			return d
		case (seg[0] == "showcase" || seg[0] == "album") && len(seg) >= 2 && reDigits.MatchString(seg[1]):
			d.Kind, d.ID, d.URL = KindPlaylist, seg[1], "https://vimeo.com/showcase/"+seg[1]
			return d
		case len(seg) == 1 && reSlug.MatchString(seg[0]):
			d.Kind, d.ID, d.URL = KindProfile, seg[0], "https://vimeo.com/"+seg[0]
			return d
		}
	}
	d.Platform, d.Error = "", "unrecognised Vimeo URL"
	return d
}

// ---------- X / Twitter ----------

var xReserved = map[string]bool{"home": true, "explore": true, "search": true, "settings": true, "i": true, "notifications": true, "messages": true, "intent": true}

func detectX(d Detection, u *url.URL) Detection {
	seg := segments(u)
	d.Platform = X
	if len(seg) >= 3 && (seg[1] == "status" || seg[1] == "statuses") && reDigits.MatchString(seg[2]) {
		d.Kind, d.ID = KindPost, seg[2]
		d.URL = "https://x.com/" + seg[0] + "/status/" + seg[2]
		return d
	}
	if len(seg) >= 3 && seg[0] == "i" && seg[1] == "status" && reDigits.MatchString(seg[2]) {
		d.Kind, d.ID, d.URL = KindPost, seg[2], "https://x.com/i/status/"+seg[2]
		return d
	}
	if len(seg) == 1 && !xReserved[seg[0]] && reSlug.MatchString(seg[0]) {
		d.Kind, d.ID, d.URL = KindProfile, seg[0], "https://x.com/"+seg[0]
		return d
	}
	d.Platform, d.Error = "", "unrecognised X URL"
	return d
}

// ---------- Instagram ----------

var igReserved = map[string]bool{"explore": true, "accounts": true, "direct": true, "stories": true, "about": true}

func detectInstagram(d Detection, u *url.URL) Detection {
	seg := segments(u)
	d.Platform = Instagram
	if len(seg) >= 2 {
		code := seg[1]
		if reSlug.MatchString(code) {
			switch seg[0] {
			case "p":
				d.Kind, d.ID, d.URL = KindPost, code, "https://www.instagram.com/p/"+code+"/"
				return d
			case "reel", "reels":
				d.Kind, d.ID, d.URL = KindReel, code, "https://www.instagram.com/reel/"+code+"/"
				return d
			case "tv":
				d.Kind, d.ID, d.URL = KindVideo, code, "https://www.instagram.com/tv/"+code+"/"
				return d
			}
		}
	}
	if len(seg) == 1 && !igReserved[seg[0]] && reSlug.MatchString(seg[0]) {
		d.Kind, d.ID, d.URL = KindProfile, seg[0], "https://www.instagram.com/"+seg[0]+"/"
		return d
	}
	d.Platform, d.Error = "", "unrecognised Instagram URL"
	return d
}

// ---------- Twitch ----------

var twitchReserved = map[string]bool{"directory": true, "settings": true, "downloads": true, "jobs": true, "p": true, "search": true}

func detectTwitch(d Detection, host string, u *url.URL) Detection {
	seg := segments(u)
	d.Platform = Twitch
	if host == "clips.twitch.tv" {
		if len(seg) >= 1 && reSlug.MatchString(seg[0]) {
			d.Kind, d.ID, d.URL = KindClip, seg[0], "https://clips.twitch.tv/"+seg[0]
			return d
		}
	} else {
		switch {
		case len(seg) >= 2 && seg[0] == "videos" && reDigits.MatchString(seg[1]):
			d.Kind, d.ID, d.URL = KindVideo, seg[1], "https://www.twitch.tv/videos/"+seg[1]
			return d
		case len(seg) >= 3 && seg[1] == "clip" && reSlug.MatchString(seg[2]):
			d.Kind, d.ID, d.URL = KindClip, seg[2], "https://clips.twitch.tv/"+seg[2]
			return d
		case len(seg) == 1 && !twitchReserved[seg[0]] && reSlug.MatchString(seg[0]):
			d.Kind, d.ID, d.URL = KindChannel, strings.ToLower(seg[0]), "https://www.twitch.tv/"+strings.ToLower(seg[0])
			return d
		}
	}
	d.Platform, d.Error = "", "unrecognised Twitch URL"
	return d
}
