package auth

import (
	"testing"
	"time"
)

func TestPasswordHashing(t *testing.T) {
	h, err := HashPassword("correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	if !CheckPassword(h, "correct horse battery") || CheckPassword(h, "wrong") {
		t.Fatal("bcrypt check mismatch")
	}
}

func TestValidatePassword(t *testing.T) {
	bad := map[string]string{
		"short":            "too short",
		"Ab1!":             "too short even with number and symbol",
		"longpassword":     "no number or special character",
		"longpassword1":    "no special character",
		"long-password":    "no number",
		"spaces are 1 not": "a space is not a special character",
	}
	for pw, why := range bad {
		if ValidatePassword(pw) == nil {
			t.Errorf("%q accepted (%s)", pw, why)
		}
	}
	for _, pw := range []string{"geoview-12", "Pass!word9", "test-password-123", "ünïcødé#7x"} {
		if err := ValidatePassword(pw); err != nil {
			t.Errorf("%q rejected: %v", pw, err)
		}
	}
	for i := 0; i < 200; i++ {
		pw, err := GeneratePassword()
		if err != nil || ValidatePassword(pw) != nil {
			t.Fatalf("generated %q: %v", pw, err)
		}
	}
}

func TestSafeNext(t *testing.T) {
	cases := map[string]string{
		"":                 "/",
		"/admin":           "/admin",
		"//evil.com":       "/",
		"/\\evil.com":      "/",
		"https://evil.com": "/",
		"/targets?tag=a":   "/targets?tag=a",
	}
	for in, want := range cases {
		if got := SafeNext(in); got != want {
			t.Errorf("SafeNext(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestFailureLimiter(t *testing.T) {
	l := NewFailureLimiter(3, time.Minute)
	clock := time.Unix(1000, 0)
	l.now = func() time.Time { return clock }
	for i := 0; i < 3; i++ {
		if l.Blocked("ip") {
			t.Fatalf("blocked too early at %d", i)
		}
		l.Fail("ip")
	}
	if !l.Blocked("ip") {
		t.Fatal("expected block after 3 failures")
	}
	clock = clock.Add(61 * time.Second)
	if l.Blocked("ip") {
		t.Fatal("expected window to expire")
	}
}
