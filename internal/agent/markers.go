package agent

import (
	"encoding/json"
	"regexp"
	"strings"
)

// marker is text in a page that tells us what the platform is showing.
type marker struct {
	Text    string
	Status  string // fail | warn
	Summary string
}

// unavailableMarkers per platform, matched case-insensitively against the
// first few MB of HTML (reachability) or the rendered text (render). Pages are
// requested with Accept-Language: en-US so the English wording applies.
var unavailableMarkers = map[string][]marker{
	"youtube": {
		{"has not made this video available in your country", "fail", "Not available in this country"},
		{"not available in your country", "fail", "Not available in this country"},
		{"This video isn't available anymore", "fail", "Video unavailable"},
		{"This video has been removed", "fail", "Video removed"},
		{"This video is private", "fail", "Video is private"},
		{"This channel does not exist", "fail", "Channel does not exist"},
		{"This account has been terminated", "fail", "Channel terminated"},
	},
	"facebook": {
		{"This content isn't available right now", "fail", "Content not available"},
		{"This page isn't available", "fail", "Page not available"},
		{"content isn't available in your country", "fail", "Not available in this country"},
	},
	"tiktok": {
		{"Video currently unavailable", "fail", "Video unavailable"},
		{"Couldn't find this account", "fail", "Account not found"},
		{"not available in your region", "fail", "Not available in this region"},
	},
	"vimeo": {
		{"Sorry, we couldn't find that page", "fail", "Not found"},
		{"not available in your country", "fail", "Not available in this country"},
		{"Because of its privacy settings, this video cannot be played here", "fail", "Private video"},
	},
	"x": {
		{"This account doesn't exist", "fail", "Account doesn't exist"},
		{"Account suspended", "fail", "Account suspended"},
	},
	"instagram": {
		{"Sorry, this page isn't available", "fail", "Page not available"},
	},
	"twitch": {
		{"Sorry. Unless you've got a time machine, that content is unavailable", "fail", "Content unavailable"},
	},
}

// consentMarkers mean a cookie-consent wall was shown instead of the content.
var consentMarkers = []string{"Before you continue to YouTube", "Before you continue", "Allow all cookies", "Accept all cookies"}

// findMarker returns the first matching marker for platform in text.
func findMarker(platform, text string) (marker, bool) {
	lt := strings.ToLower(text)
	for _, m := range unavailableMarkers[platform] {
		if strings.Contains(lt, strings.ToLower(m.Text)) {
			return m, true
		}
	}
	return marker{}, false
}

func markerTexts(platform string) []string {
	var out []string
	for _, m := range unavailableMarkers[platform] {
		out = append(out, m.Text)
	}
	return out
}

func isConsentHost(host string) bool {
	return strings.HasPrefix(strings.ToLower(host), "consent.")
}

// YouTube watch pages carry the player's own verdict in ytInitialPlayerResponse.
// It is far more reliable than text markers: every watch page ships strings
// like "Video unavailable" in its UI bundles whether or not the video plays.
var ytPlayability = regexp.MustCompile(`"playabilityStatus":\{"status":"([A-Z_]+)"(?:,"reason":"((?:[^"\\]|\\.)*)")?`)

// youtubePlayability extracts playabilityStatus from watch-page HTML.
func youtubePlayability(html string) (status, reason string, ok bool) {
	m := ytPlayability.FindStringSubmatch(html)
	if m == nil {
		return "", "", false
	}
	reason = m[2]
	if reason != "" {
		var r string
		if json.Unmarshal([]byte(`"`+reason+`"`), &r) == nil {
			reason = r
		}
	}
	return m[1], reason, true
}

// classifyPlayability turns YouTube's playability status into a result.
func classifyPlayability(platform, status, reason string) (resStatus, summary string) {
	switch status {
	case "OK":
		return "ok", ""
	case "LOGIN_REQUIRED":
		resStatus, summary = "warn", "Sign-in required (age-restricted or private)"
	case "CONTENT_CHECK_REQUIRED":
		resStatus, summary = "warn", "Content warning shown before playback"
	case "UNPLAYABLE":
		resStatus, summary = "fail", "Video unplayable here"
	case "ERROR":
		resStatus, summary = "fail", "Video unavailable"
	default:
		resStatus, summary = "fail", "YouTube: "+status
	}
	if reason != "" {
		// YouTube's status decides ok/warn/fail; a marker only names it better.
		if m, ok := findMarker(platform, reason); ok {
			summary = m.Summary
		}
		summary += " (" + reason + ")"
	}
	return resStatus, summary
}
