package geopulse

import (
	"regexp"
	"testing"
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
