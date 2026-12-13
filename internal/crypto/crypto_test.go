package crypto

import (
	"encoding/hex"
	"strings"
	"testing"
)

func testBox(t *testing.T) *Box {
	t.Helper()
	k, err := GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	key, err := ParseKey(k)
	if err != nil {
		t.Fatal(err)
	}
	b, err := NewBox(key)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestRoundTrip(t *testing.T) {
	b := testBox(t)
	ct, err := b.EncryptString("AIzaSy-secret", "credential:youtube")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(ct, "secret") {
		t.Fatal("ciphertext leaks plaintext")
	}
	pt, err := b.DecryptString(ct, "credential:youtube")
	if err != nil || pt != "AIzaSy-secret" {
		t.Fatalf("got %q, %v", pt, err)
	}
}

func TestWrongAADFails(t *testing.T) {
	b := testBox(t)
	ct, _ := b.EncryptString("x", "a")
	if _, err := b.DecryptString(ct, "b"); err == nil {
		t.Fatal("expected failure with wrong AAD")
	}
}

func TestTamperFails(t *testing.T) {
	b := testBox(t)
	ct, _ := b.EncryptString("hello world", "")
	bad := ct[:len(ct)-3] + "AAA"
	if _, err := b.DecryptString(bad, ""); err == nil {
		t.Fatal("expected failure on tampered ciphertext")
	}
}

func TestWrongKeyFails(t *testing.T) {
	ct, _ := testBox(t).EncryptString("x", "")
	if _, err := testBox(t).DecryptString(ct, ""); err == nil {
		t.Fatal("expected failure with a different key")
	}
}

func TestParseKeyFormats(t *testing.T) {
	raw := make([]byte, 32)
	for i := range raw {
		raw[i] = byte(i)
	}
	if _, err := ParseKey(hex.EncodeToString(raw)); err != nil {
		t.Fatalf("hex: %v", err)
	}
	if _, err := ParseKey("too-short"); err == nil {
		t.Fatal("expected error for short key")
	}
}

func TestLast4(t *testing.T) {
	if got := Last4("abcdefgh"); got != "••••efgh" {
		t.Fatalf("got %q", got)
	}
	if got := Last4("ab"); got != "••" {
		t.Fatalf("got %q", got)
	}
}
