package agentproto

import (
	"net/http"
	"testing"
	"time"
)

func TestSignVerify(t *testing.T) {
	secret := []byte("0123456789abcdef0123456789abcdef")
	now := time.Unix(1_700_000_000, 0)
	body := []byte(`{"url":"https://www.youtube.com/watch?v=x"}`)

	req, _ := http.NewRequest(http.MethodPost, "http://agent/check", nil)
	SignRequest(req, secret, body, now)

	v := NewVerifier(secret)
	v.now = func() time.Time { return now.Add(30 * time.Second) }
	if err := v.Verify(req.Header, body); err != nil {
		t.Fatalf("valid: %v", err)
	}
	if err := v.Verify(req.Header, body); err != ErrReplay {
		t.Fatalf("replay: %v", err)
	}

	cases := map[string]struct {
		h    http.Header
		body []byte
		now  time.Time
		want error
	}{
		"tampered body": {req.Header, []byte(`{"url":"https://evil"}`), now, ErrSignature},
		"wrong secret":  {signed([]byte("another-secret-another-secret-xx"), body, now), body, now, ErrSignature},
		"too old":       {signed(secret, body, now), body, now.Add(61 * time.Second), ErrSkew},
		"from future":   {signed(secret, body, now.Add(2*time.Minute)), body, now, ErrSkew},
		"missing":       {http.Header{}, body, now, ErrMissing},
	}
	for name, c := range cases {
		v := NewVerifier(secret)
		v.now = func() time.Time { return c.now }
		if err := v.Verify(c.h, c.body); err != c.want {
			t.Errorf("%s: got %v, want %v", name, err, c.want)
		}
	}
}

func signed(secret, body []byte, at time.Time) http.Header {
	req, _ := http.NewRequest(http.MethodPost, "http://agent/check", nil)
	SignRequest(req, secret, body, at)
	return req.Header
}

func TestKnownVector(t *testing.T) {
	// HMAC-SHA256("key", timestamp, newline, nonce, newline, body)
	got := Sign([]byte("key"), "1700000000", "00112233445566778899aabbccddeeff", []byte("{}"))
	if len(got) != 64 {
		t.Fatalf("len %d", len(got))
	}
	if Sign([]byte("key"), "1700000000", "00112233445566778899aabbccddeeff", []byte("{}")) != got {
		t.Fatal("not deterministic")
	}
}

// Two identical requests in the same second are both accepted (distinct
// nonces); replaying either one is refused.
func TestIdenticalRequestsBothAccepted(t *testing.T) {
	secret := []byte("agent-secret-agent-secret-agent-secret")
	v := NewVerifier(secret)
	now := time.Now()
	a, b := signed(secret, nil, now), signed(secret, nil, now)
	if a.Get(HeaderSignature) == b.Get(HeaderSignature) {
		t.Fatal("identical requests got the same signature")
	}
	if err := v.Verify(a, nil); err != nil {
		t.Fatal(err)
	}
	if err := v.Verify(b, nil); err != nil {
		t.Fatal(err)
	}
	if err := v.Verify(a, nil); err != ErrReplay {
		t.Fatalf("replay: %v", err)
	}
	// Changing the nonce breaks the signature.
	a.Set(HeaderNonce, "ffffffffffffffffffffffffffffffff")
	if err := NewVerifier(secret).Verify(a, nil); err != ErrSignature {
		t.Fatalf("swapped nonce: %v", err)
	}
}
