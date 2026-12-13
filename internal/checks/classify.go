package checks

import (
	"fmt"
	"strings"

	"geopulse/internal/checker"
)

const (
	StatusOK      = "ok"
	StatusWarn    = "warn"
	StatusFail    = "fail"
	StatusError   = "error"   // the check itself failed (quota, network, key)
	StatusSkipped = "skipped" // e.g. too soon (never stored as a result)
)

const (
	SevFail = "fail"
	SevWarn = "warn"
	SevInfo = "info"
)

type Issue struct {
	Code     string `json:"code"`
	Severity string `json:"severity"`
	Text     string `json:"text"`
}

func rollup(issues []Issue) string {
	st := StatusOK
	for _, i := range issues {
		switch i.Severity {
		case SevFail:
			return StatusFail
		case SevWarn:
			st = StatusWarn
		}
	}
	return st
}

// Summary joins fail/warn issue texts (info only when nothing else), e.g.
// "Embedding disabled; Blocked in 2 countries (DE, FR)".
func Summary(issues []Issue) string {
	var main, info []string
	for _, i := range issues {
		if i.Severity == SevInfo {
			info = append(info, i.Text)
		} else {
			main = append(main, i.Text)
		}
	}
	if len(main) > 0 {
		return strings.Join(main, "; ")
	}
	if len(info) > 0 {
		return "OK · " + strings.Join(info, "; ")
	}
	return "OK"
}

func reasonSuffix(r string) string {
	if r == "" {
		return ""
	}
	return " (" + r + ")"
}

// ClassifyVideo turns API data into a status and a list of issues.
func ClassifyVideo(v checker.Video) (string, []Issue) {
	var is []Issue
	add := func(code, sev, text string) { is = append(is, Issue{code, sev, text}) }

	if !v.Found {
		add("unavailable", SevFail, "Unavailable — removed, private, or wrong ID")
		return StatusFail, is
	}
	switch v.PrivacyStatus {
	case "private":
		add("private", SevFail, "Private")
	case "unlisted":
		add("unlisted", SevInfo, "Unlisted")
	}
	switch v.UploadStatus {
	case "", "processed":
	case "uploaded":
		add("processing", SevWarn, "Still processing")
	case "failed":
		add("upload_failed", SevFail, "Upload failed"+reasonSuffix(v.FailureReason))
	case "rejected":
		add("rejected", SevFail, "Rejected"+reasonSuffix(v.RejectionReason))
	case "deleted":
		add("deleted", SevFail, "Deleted")
	default:
		add("upload_"+v.UploadStatus, SevWarn, "Upload status: "+v.UploadStatus)
	}
	if v.Embeddable != nil && !*v.Embeddable {
		add("embed_disabled", SevWarn, "Embedding disabled")
	}
	if v.RegionRestriction != nil {
		rr := &RegionRestriction{Allowed: v.RegionRestriction.Allowed, Blocked: v.RegionRestriction.Blocked}
		blocked := BlockedCountries(rr)
		total := len(GeoMatrix(rr))
		switch {
		case len(blocked) >= total:
			add("blocked_everywhere", SevFail, "Blocked in every country")
		case len(blocked) > 0:
			add("region_blocked", SevWarn, fmt.Sprintf("Blocked in %d %s (%s)", len(blocked), plural(len(blocked), "country", "countries"), shortList(blocked, 6)))
		}
	}
	if v.YTRating == "ytAgeRestricted" {
		add("age_restricted", SevWarn, "Age-restricted (sign-in required)")
	}
	if v.MadeForKids != nil && *v.MadeForKids {
		add("made_for_kids", SevInfo, "Made for kids")
	}
	switch v.LiveBroadcastContent {
	case "live":
		add("live", SevInfo, "Live now")
	case "upcoming":
		add("upcoming", SevInfo, "Upcoming live stream")
	}
	return rollup(is), is
}

type SweepVideo struct {
	ID      string  `json:"id"`
	Title   string  `json:"title"`
	URL     string  `json:"url,omitempty"` // watch link when it isn't a YouTube video
	Status  string  `json:"status"`
	Summary string  `json:"summary"`
	Issues  []Issue `json:"issues"`
}

// ClassifyChannel rates the channel itself plus its latest uploads. A broken
// recent video makes the channel "warn"; the channel only fails when it is
// itself missing or not public.
func ClassifyChannel(ch *checker.Channel, videos []checker.Video) (string, []Issue, []SweepVideo) {
	var is []Issue
	if ch == nil || !ch.Found {
		return StatusFail, []Issue{{"channel_unavailable", SevFail, "Channel not found or terminated"}}, nil
	}
	if ch.PrivacyStatus != "" && ch.PrivacyStatus != "public" {
		is = append(is, Issue{"channel_" + ch.PrivacyStatus, SevFail, "Channel is " + ch.PrivacyStatus})
	}
	sweep := make([]SweepVideo, 0, len(videos))
	var nFail, nWarn int
	for _, v := range videos {
		st, vis := ClassifyVideo(v)
		title := v.Title
		if title == "" {
			title = v.ID
		}
		sweep = append(sweep, SweepVideo{ID: v.ID, Title: title, Status: st, Summary: Summary(vis), Issues: vis})
		switch st {
		case StatusFail:
			nFail++
		case StatusWarn:
			nWarn++
		}
	}
	if nFail > 0 {
		is = append(is, Issue{"videos_failing", SevWarn, fmt.Sprintf("%d of %d recent videos unavailable", nFail, len(videos))})
	}
	if nWarn > 0 {
		is = append(is, Issue{"videos_warning", SevWarn, fmt.Sprintf("%d of %d recent videos have warnings", nWarn, len(videos))})
	}
	if len(videos) == 0 {
		is = append(is, Issue{"no_uploads", SevInfo, "No public uploads"})
	} else if nFail == 0 && nWarn == 0 {
		is = append(is, Issue{"videos_ok", SevInfo, fmt.Sprintf("%d recent videos OK", len(videos))})
	}
	return rollup(is), is, sweep
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

func shortList(items []string, max int) string {
	if len(items) <= max {
		return strings.Join(items, ", ")
	}
	return strings.Join(items[:max], ", ") + fmt.Sprintf(", +%d more", len(items)-max)
}
