package geopulse

import (
	"regexp"
	"testing"
	"time"
)

func TestVersion(t *testing.T) {
	if !regexp.MustCompile(`^\d+\.\d+\.\d+(-[0-9A-Za-z.-]+)?$`).MatchString(Version()) {
		t.Fatalf("VERSION %q is not a semantic version (MAJOR.MINOR.PATCH)", Version())
	}
	cases := []struct {
		b    Build
		want string
	}{
		{Build{Version: "1.2.3"}, "1.2.3"},
		{Build{Version: "1.2.3", Commit: "abc1234"}, "1.2.3 (abc1234)"},
		{Build{Version: "1.2.3", Commit: "abc1234", Modified: true}, "1.2.3 (abc1234, modified)"},
	}
	for _, c := range cases {
		if got := c.b.String(); got != c.want {
			t.Errorf("String() = %q, want %q", got, c.want)
		}
	}
}

func TestInfoLinkTimeCommit(t *testing.T) {
	old, oldMod := Commit, Modified
	defer func() { Commit, Modified = old, oldMod }()
	Commit, Modified = "0123456789abcdef", "true"
	b := Info()
	if b.Commit != "0123456" || !b.Modified || b.Version != Version() {
		t.Fatalf("Info() = %+v", b)
	}
}

func TestBuilt(t *testing.T) {
	old := Built
	defer func() { Built = old }()
	Built = "2026-12-18T08:30:00Z"
	b := Info()
	if !b.Built.Equal(time.Date(2026, 12, 18, 8, 30, 0, 0, time.UTC)) {
		t.Fatalf("Built = %v", b.Built)
	}
	if want := b.Built.Local().Format("2006-01-02 15:04"); b.BuiltAt() != want {
		t.Errorf("BuiltAt() = %q, want %q", b.BuiltAt(), want)
	}
	// Not passed: falls back to the test binary's file time.
	Built = ""
	if b := Info(); b.Built.IsZero() || time.Since(b.Built) > 24*time.Hour {
		t.Errorf("fallback Built = %v", b.Built)
	}
	if (Build{}).BuiltAt() != "" {
		t.Error("zero time should be empty")
	}
}
