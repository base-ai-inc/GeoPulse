package agents

import "testing"

func TestFlyAppURL(t *testing.T) {
	ok := map[string]string{
		"geopulse-agents":              "https://geopulse-agents.fly.dev",
		" GeoPulse-Agents ":            "https://geopulse-agents.fly.dev",
		"https://my-agents-7.fly.dev/": "https://my-agents-7.fly.dev",
		"my-agents-7.fly.dev":          "https://my-agents-7.fly.dev",
	}
	for in, want := range ok {
		if got, err := FlyAppURL(in); err != nil || got != want {
			t.Errorf("%q: %q %v", in, got, err)
		}
	}
	for _, bad := range []string{"", "a", "-x-", "bad_name", "evil.com/x", "https://example.com", "a b"} {
		if _, err := FlyAppURL(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	defaults := 0
	for _, r := range FlyRegions {
		if r.Default {
			defaults++
		}
	}
	if defaults != 6 {
		t.Errorf("%d default regions, the deploy script uses 6", defaults)
	}
}
