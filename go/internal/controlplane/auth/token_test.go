package auth

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"regexp"
	"strings"
	"testing"
)

func TestNewToken(t *testing.T) {
	for _, prefix := range []string{LoginTokenPrefix, WorkerSecretPrefix, ConnectPollPrefix} {
		tok, hash := NewToken(prefix)
		if !strings.HasPrefix(tok, prefix) {
			t.Fatalf("token %q lacks prefix %q", tok, prefix)
		}
		raw, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(tok, prefix))
		if err != nil || len(raw) != 32 {
			t.Errorf("token body = %d bytes, %v; want 32 bytes of base64url", len(raw), err)
		}
		if want := sha256.Sum256([]byte(tok)); !bytes.Equal(hash, want[:]) || !bytes.Equal(HashToken(tok), hash) {
			t.Errorf("hash is not SHA-256 of the whole token")
		}
		if again, _ := NewToken(prefix); again == tok {
			t.Error("two tokens are equal")
		}
	}
}

var codeShape = regexp.MustCompile(`^[0-9A-HJKMNP-TV-Z]{4}-[0-9A-HJKMNP-TV-Z]{4}$`)

func TestNewJoinCode(t *testing.T) {
	code, hash := NewJoinCode()
	if !codeShape.MatchString(code) {
		t.Fatalf("code %q is not XXXX-XXXX in Crockford base32", code)
	}
	n, err := NormalizeJoinCode(code)
	if err != nil || n != code {
		t.Fatalf("normalize(%q) = %q, %v; want it unchanged", code, n, err)
	}
	if !bytes.Equal(HashToken(n), hash) {
		t.Error("code hash differs from HashToken of the normalized code")
	}
}

func TestNormalizeJoinCode(t *testing.T) {
	for in, want := range map[string]string{
		"K7QM-2XRA":   "K7QM-2XRA",
		"k7qm2xra":    "K7QM-2XRA",
		" k7qm 2xra ": "K7QM-2XRA",
		"oOiI-lL01":   "0011-1101",
		"K7QM--2XRA":  "K7QM-2XRA",
	} {
		if got, err := NormalizeJoinCode(in); err != nil || got != want {
			t.Errorf("normalize(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "K7QM-2XR", "K7QM-2XRAB", "K7QM-2XRU", "K7QM_2XRA", "K7QM-2XR!"} {
		if got, err := NormalizeJoinCode(bad); err == nil {
			t.Errorf("normalize(%q) = %q; want an error", bad, got)
		}
	}
}
