package checks

import (
	"fmt"
	"time"

	"geopulse/internal/checker"
)

// ClassifyFBOEmbed rates Meta's oEmbed answer for a public URL.
func ClassifyFBOEmbed(o *checker.FBOEmbed, what string) []Issue {
	if o == nil || !o.Found {
		return []Issue{{Code: "fb_not_public", Severity: SevFail,
			Text: "Meta can't show this " + what + " publicly (deleted, not public, restricted, or embedding is off)"}}
	}
	return []Issue{{Code: "fb_public", Severity: SevInfo, Text: "public and embeddable"}}
}

// ClassifyFBVideo rates a video read with a Page token.
func ClassifyFBVideo(v *checker.FBVideo) []Issue {
	if v == nil || !v.Found {
		return []Issue{{Code: "fb_missing", Severity: SevFail, Text: "video not found on your Page"}}
	}
	var is []Issue
	switch v.VideoStatus {
	case "", "ready":
	case "processing", "upload_complete", "uploading":
		is = append(is, Issue{"fb_processing", SevWarn, "still processing (" + v.VideoStatus + ")"})
	case "error":
		is = append(is, Issue{"fb_error", SevFail, "Facebook reports a processing error"})
	case "expired":
		is = append(is, Issue{"fb_expired", SevFail, "video has expired"})
	default:
		is = append(is, Issue{"fb_status", SevWarn, "video status: " + v.VideoStatus})
	}
	if v.ProcessingPhase == "error" && v.VideoStatus != "error" {
		is = append(is, Issue{"fb_error", SevFail, "processing failed"})
	}
	if v.Published != nil && !*v.Published {
		is = append(is, Issue{"fb_unpublished", SevWarn, "not published (draft or scheduled)"})
	}
	if v.Embeddable != nil && !*v.Embeddable {
		is = append(is, Issue{"fb_no_embed", SevWarn, "embedding disabled"})
	}
	return is
}

// TokenExpiryIssue warns when a Page token runs out within a week.
func TokenExpiryIssue(expiresAt *int64, now time.Time) *Issue {
	if expiresAt == nil || *expiresAt <= 0 {
		return nil
	}
	exp := time.Unix(*expiresAt, 0)
	switch left := exp.Sub(now); {
	case left <= 0:
		return &Issue{"fb_token_expired", SevFail, "Page token expired " + exp.Local().Format("2 Jan 15:04") + " — paste a new one in Admin → Credentials"}
	case left < 7*24*time.Hour:
		return &Issue{"fb_token_expiring", SevWarn, "Page token expires " + exp.Local().Format("2 Jan 15:04") + " — replace it in Admin → Credentials"}
	}
	return nil
}

// ClassifyFBPage rates the Page and its latest videos and reels. Broken
// recent videos make the Page "warn"; it only fails when it is unpublished.
func ClassifyFBPage(sw *checker.FBSweep) (string, []Issue, []SweepVideo) {
	var is []Issue
	if sw == nil || sw.Page == nil || !sw.Page.Found {
		is = append(is, Issue{"fb_page_missing", SevFail, "Page not found"})
		return rollup(is), is, nil
	}
	if sw.Page.IsPublished != nil && !*sw.Page.IsPublished {
		is = append(is, Issue{"fb_page_unpublished", SevFail, "Page is unpublished"})
	}
	var out []SweepVideo
	bad := 0
	add := func(v checker.FBVideo, kind string) {
		vi := ClassifyFBVideo(&v)
		st := rollup(vi)
		if st != StatusOK {
			bad++
		}
		title := v.Title
		if title == "" {
			title = kind + " " + v.ID
		}
		out = append(out, SweepVideo{ID: v.ID, Title: title, URL: v.PermalinkURL, Status: st, Summary: Summary(vi), Issues: vi})
	}
	for _, v := range sw.Videos {
		add(v, "video")
	}
	for _, v := range sw.Reels {
		add(v, "reel")
	}
	if bad > 0 {
		is = append(is, Issue{"fb_videos_bad", SevWarn, fmt.Sprintf("%d of %d recent videos/reels have problems", bad, len(out))})
	}
	is = append(is, Issue{"fb_swept", SevInfo, fmt.Sprintf("%d videos and %d reels checked", len(sw.Videos), len(sw.Reels))})
	if sw.ReelsError != "" {
		is = append(is, Issue{"fb_reels_skipped", SevInfo, "reels not checked: " + sw.ReelsError})
	}
	return rollup(is), is, out
}
