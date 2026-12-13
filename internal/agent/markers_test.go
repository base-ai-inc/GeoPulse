package agent

import "testing"

func TestYouTubePlayability(t *testing.T) {
	// A healthy watch page still ships "Video unavailable" in its UI strings.
	ok := `<script>var ytcfg={"MSG":"Video unavailable"};var ytInitialPlayerResponse = {"responseContext":{},"playabilityStatus":{"status":"OK","playableInEmbed":true}};</script>`
	st, reason, found := youtubePlayability(ok)
	if !found || st != "OK" || reason != "" {
		t.Fatalf("ok page: %q %q %v", st, reason, found)
	}
	if s, _ := classifyPlayability("youtube", st, reason); s != "ok" {
		t.Errorf("ok page classified %q", s)
	}

	geo := `{"playabilityStatus":{"status":"UNPLAYABLE","reason":"The uploader has not made this video available in your country","errorScreen":{}}}`
	st, reason, _ = youtubePlayability(geo)
	s, sum := classifyPlayability("youtube", st, reason)
	if s != "fail" || sum != "Not available in this country (The uploader has not made this video available in your country)" {
		t.Errorf("geo: %q %q", s, sum)
	}

	gone := `{"playabilityStatus":{"status":"ERROR","reason":"This video isn't available anymore"}}`
	st, reason, _ = youtubePlayability(gone)
	if reason != "This video isn't available anymore" {
		t.Errorf("reason not unescaped: %q", reason)
	}
	if s, _ := classifyPlayability("youtube", st, reason); s != "fail" {
		t.Errorf("gone classified %q", s)
	}

	age := `{"playabilityStatus":{"status":"LOGIN_REQUIRED","reason":"Sign in to confirm your age"}}`
	st, reason, _ = youtubePlayability(age)
	if s, _ := classifyPlayability("youtube", st, reason); s != "warn" {
		t.Errorf("age classified %q", s)
	}

	if _, _, found := youtubePlayability(`<html>channel page</html>`); found {
		t.Error("found playability on a page without it")
	}
}
