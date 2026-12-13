package checks

import (
	"testing"
	"time"

	"geopulse/internal/checker"
)

func TestCountryList(t *testing.T) {
	if len(Countries) != 249 {
		t.Fatalf("expected 249 ISO countries, got %d", len(Countries))
	}
	if CountryName("DE") != "Germany" || CountryName("ZZ") != "ZZ" {
		t.Fatal("country names")
	}
}

func avail(m []CountryStatus) map[string]bool {
	out := map[string]bool{}
	for _, c := range m {
		out[c.Code] = c.Available
	}
	return out
}

func TestGeoMatrixNoRestriction(t *testing.T) {
	m := GeoMatrix(nil)
	for _, c := range m {
		if !c.Available {
			t.Fatalf("%s should be available", c.Code)
		}
	}
	if BlockedCountries(nil) != nil {
		t.Fatal("nil restriction should block nothing")
	}
}

func TestGeoMatrixBlockedList(t *testing.T) {
	a := avail(GeoMatrix(&RegionRestriction{Blocked: []string{"DE", "fr"}}))
	if a["DE"] || a["FR"] || !a["US"] || !a["GB"] {
		t.Fatalf("unexpected matrix: DE=%v FR=%v US=%v", a["DE"], a["FR"], a["US"])
	}
}

func TestGeoMatrixAllowedList(t *testing.T) {
	rr := &RegionRestriction{Allowed: []string{"US", "CA"}}
	a := avail(GeoMatrix(rr))
	if !a["US"] || !a["CA"] || a["GB"] || a["DE"] {
		t.Fatal("allow-list should only permit US and CA")
	}
	if got := len(BlockedCountries(rr)); got != 247 {
		t.Fatalf("expected 247 blocked, got %d", got)
	}
}

func TestGeoMatrixEmptyAllowedBlocksEverywhere(t *testing.T) {
	rr := &RegionRestriction{Allowed: []string{}}
	if len(BlockedCountries(rr)) != 249 {
		t.Fatal("empty allow-list should block every country")
	}
}

func TestGeoMatrixAllowedAndBlocked(t *testing.T) {
	a := avail(GeoMatrix(&RegionRestriction{Allowed: []string{"US", "CA"}, Blocked: []string{"CA"}}))
	if !a["US"] || a["CA"] {
		t.Fatal("blocked should win over allowed")
	}
}

func TestGeoMatrixUnknownCode(t *testing.T) {
	a := avail(GeoMatrix(&RegionRestriction{Blocked: []string{"XK"}})) // Kosovo: user-assigned, used by YouTube
	if v, ok := a["XK"]; !ok || v {
		t.Fatal("unknown codes should appear in the matrix as blocked")
	}
}

func TestRecheckFloor(t *testing.T) {
	now := time.Unix(1_000_000, 0)
	if soon, _ := TooSoon(0, now, 15); soon {
		t.Fatal("never-checked target must be allowed")
	}
	if soon, _ := TooSoon(now.Add(-10*time.Minute).Unix(), now, 15); !soon {
		t.Fatal("10 min ago with 15 min interval must be too soon")
	}
	if soon, _ := TooSoon(now.Add(-16*time.Minute).Unix(), now, 15); soon {
		t.Fatal("16 min ago must be allowed")
	}
	// Configured below the floor: the 5-minute floor still applies.
	if soon, next := TooSoon(now.Add(-2*time.Minute).Unix(), now, 0); !soon || !next.Equal(now.Add(3*time.Minute)) {
		t.Fatalf("floor not enforced: soon=%v next=%v", soon, next)
	}
	if EffectiveInterval(1) != 5*time.Minute {
		t.Fatal("EffectiveInterval must clamp to 5 minutes")
	}
}

func bp(b bool) *bool { return &b }

func TestClassifyVideo(t *testing.T) {
	ok := checker.Video{ID: "a", Found: true, PrivacyStatus: "public", UploadStatus: "processed", Embeddable: bp(true)}
	if st, is := ClassifyVideo(ok); st != StatusOK || Summary(is) != "OK" {
		t.Fatalf("public video: %s %v", st, is)
	}
	if st, _ := ClassifyVideo(checker.Video{ID: "x"}); st != StatusFail {
		t.Fatal("missing video should fail")
	}
	priv := ok
	priv.PrivacyStatus = "private"
	if st, _ := ClassifyVideo(priv); st != StatusFail {
		t.Fatal("private should fail")
	}
	unl := ok
	unl.PrivacyStatus = "unlisted"
	if st, is := ClassifyVideo(unl); st != StatusOK || Summary(is) != "OK · Unlisted" {
		t.Fatalf("unlisted: %s %q", st, Summary(is))
	}
	w := ok
	w.Embeddable = bp(false)
	w.YTRating = "ytAgeRestricted"
	w.RegionRestriction = &checker.RegionRestriction{Blocked: []string{"DE", "FR"}}
	st, is := ClassifyVideo(w)
	if st != StatusWarn {
		t.Fatalf("expected warn, got %s", st)
	}
	if got := Summary(is); got != "Embedding disabled; Blocked in 2 countries (DE, FR); Age-restricted (sign-in required)" {
		t.Fatalf("summary: %q", got)
	}
	every := ok
	every.RegionRestriction = &checker.RegionRestriction{Allowed: []string{}}
	if st, _ := ClassifyVideo(every); st != StatusFail {
		t.Fatal("blocked everywhere should fail")
	}
	proc := ok
	proc.UploadStatus = "rejected"
	proc.RejectionReason = "copyright"
	if st, is := ClassifyVideo(proc); st != StatusFail || Summary(is) != "Rejected (copyright)" {
		t.Fatalf("rejected: %s %q", st, Summary(is))
	}
}

func TestClassifyChannel(t *testing.T) {
	ch := &checker.Channel{ID: "UC", Found: true, PrivacyStatus: "public"}
	good := checker.Video{ID: "a", Found: true, PrivacyStatus: "public", UploadStatus: "processed"}
	if st, is, _ := ClassifyChannel(ch, []checker.Video{good}); st != StatusOK || Summary(is) != "OK · 1 recent videos OK" {
		t.Fatalf("healthy channel: %s %q", st, Summary(is))
	}
	st, is, sv := ClassifyChannel(ch, []checker.Video{good, {ID: "gone"}})
	if st != StatusWarn || Summary(is) != "1 of 2 recent videos unavailable" || sv[1].Status != StatusFail {
		t.Fatalf("channel with a missing video: %s %q", st, Summary(is))
	}
	if st, _, _ := ClassifyChannel(nil, nil); st != StatusFail {
		t.Fatal("missing channel should fail")
	}
}
