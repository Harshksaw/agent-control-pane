package auth

import (
	"encoding/base64"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"testing"

	"golang.org/x/crypto/argon2"
)

func TestPasswordRoundTrip(t *testing.T) {
	phc, err := HashPassword("correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(phc, "$argon2id$v=19$m=19456,t=2,p=1$") {
		t.Errorf("hash = %q, want argon2id PHC with the OWASP minimum parameters", phc)
	}
	ok, rehash, err := VerifyPassword("correct horse battery", phc)
	if err != nil || !ok || rehash {
		t.Errorf("verify right password = %v, %v, %v; want true, false, nil", ok, rehash, err)
	}
	ok, _, err = VerifyPassword("correct horse battery!", phc)
	if err != nil || ok {
		t.Errorf("verify wrong password = %v, %v; want false, nil", ok, err)
	}
	other, err := HashPassword("correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	if other == phc {
		t.Error("two hashes of one password are equal; the salt is not random")
	}
}

func TestPasswordLowerParametersNeedRehash(t *testing.T) {
	weak := hashWith("correct horse battery", params{memory: 8 * 1024, time: 1, threads: 1})
	ok, rehash, err := VerifyPassword("correct horse battery", weak)
	if err != nil || !ok || !rehash {
		t.Errorf("verify weak hash = %v, %v, %v; want true, true, nil", ok, rehash, err)
	}
}

func TestPasswordLength(t *testing.T) {
	for _, tc := range []struct {
		pw   string
		want error
	}{
		{"elevenchars", ErrPasswordTooShort},
		{"ççççççççççç", ErrPasswordTooShort}, // 11 characters, 22 bytes
		{"twelve chars", nil},
		{strings.Repeat("a", 256), nil},
		{strings.Repeat("a", 257), ErrPasswordTooLong},
		{strings.Repeat("ç", 129), ErrPasswordTooLong}, // 258 bytes
	} {
		_, err := HashPassword(tc.pw)
		if !errors.Is(err, tc.want) {
			t.Errorf("HashPassword(%d bytes) err = %v, want %v", len(tc.pw), err, tc.want)
		}
	}
	// Verify fails an oversized input, even one whose first 256 bytes match.
	phc, _ := HashPassword(strings.Repeat("a", 256))
	if ok, _, err := VerifyPassword(strings.Repeat("a", 10_000), phc); ok || err != nil {
		t.Errorf("verify oversized = %v, %v; want false, nil", ok, err)
	}
}

// An oversized password must cost a full hash like any other, or a long one
// tells a real account (fast) from an unknown email (DummyVerify, slow).
// argon2's memory is the cost that can be measured without timing.
func TestVerifyOversizedCostsAHash(t *testing.T) {
	phc, _ := HashPassword("twelve chars")
	allocated := func(f func()) uint64 {
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		f()
		runtime.ReadMemStats(&after)
		return after.TotalAlloc - before.TotalAlloc
	}
	normal := allocated(func() { _, _, _ = VerifyPassword("wrong password!!", phc) })
	long := allocated(func() { _, _, _ = VerifyPassword(strings.Repeat("a", 10_000), phc) })
	if long < normal/2 {
		t.Errorf("oversized verify allocated %d bytes, a normal one %d; want a full hash", long, normal)
	}
}

func TestPasswordMalformedHash(t *testing.T) {
	for _, phc := range []string{
		"",
		"plain",
		"$argon2i$v=19$m=19456,t=2,p=1$c2FsdHNhbHRzYWx0$aGFzaGhhc2hoYXNoaGFzaGhhc2hoYXNoaGFzaGhhc2g",
		"$argon2id$v=18$m=19456,t=2,p=1$c2FsdHNhbHRzYWx0$aGFzaGhhc2hoYXNoaGFzaGhhc2hoYXNoaGFzaGhhc2g",
		"$argon2id$v=19$m=x,t=2,p=1$c2FsdHNhbHRzYWx0$aGFzaA",
		"$argon2id$v=19$m=19456,t=2,p=1$!!!$aGFzaA",
	} {
		if ok, _, err := VerifyPassword("correct horse battery", phc); ok || err == nil {
			t.Errorf("verify against %q = %v, %v; want false and an error", phc, ok, err)
		}
	}
}

// A corrupt or planted hash must not turn one login into a memory or CPU
// exhaustion: costs above sane caps are refused before hashing.
func TestPasswordHashCostsAreCapped(t *testing.T) {
	const tail = "$c2FsdHNhbHRzYWx0$aGFzaGhhc2hoYXNoaGFzaGhhc2hoYXNoaGFzaGhhc2g"
	for _, params := range []string{
		"m=4294967295,t=2,p=1", // 4 TiB
		"m=19456,t=1000000,p=1",
		"m=19456,t=2,p=255",
	} {
		phc := "$argon2id$v=19$" + params + tail
		if ok, _, err := VerifyPassword("correct horse battery", phc); ok || err == nil {
			t.Errorf("verify against %s = %v, %v; want false and an error", params, ok, err)
		}
	}
	// A valid 16-byte salt, so the key's length is what is refused.
	long := "$argon2id$v=19$m=19456,t=2,p=1$MDEyMzQ1Njc4OWFiY2RlZg$" + strings.Repeat("A", 1000)
	if ok, _, err := VerifyPassword("correct horse battery", long); ok || err == nil {
		t.Errorf("verify against a 750-byte key = %v, %v; want false and an error", ok, err)
	}
}

func TestDummyVerifyRuns(t *testing.T) {
	DummyVerify() // must not panic; its cost is the point, not its result
}

// A stored hash with a tiny salt or key is refused: a one-byte key would let
// one wrong password in 256 through.
func TestPasswordShortSaltOrKeyIsMalformed(t *testing.T) {
	b64 := base64.RawStdEncoding
	salt, key := b64.EncodeToString(make([]byte, 16)), b64.EncodeToString(make([]byte, 32))
	for name, phc := range map[string]string{
		"1-byte key":  "$argon2id$v=19$m=19456,t=2,p=1$" + salt + "$" + b64.EncodeToString([]byte{7}),
		"15-byte key": "$argon2id$v=19$m=19456,t=2,p=1$" + salt + "$" + b64.EncodeToString(make([]byte, 15)),
		"4-byte salt": "$argon2id$v=19$m=19456,t=2,p=1$" + b64.EncodeToString(make([]byte, 4)) + "$" + key,
	} {
		if ok, _, err := VerifyPassword("correct horse battery", phc); ok || err == nil {
			t.Errorf("%s: verify = %v, %v; want false and an error", name, ok, err)
		}
	}
}

// Any setting that differs from today's, not only weaker memory or passes,
// asks for a fresh hash after a successful login.
func TestPasswordOtherParametersNeedRehash(t *testing.T) {
	const pw = "correct horse battery"
	b64 := base64.RawStdEncoding
	salt := []byte("0123456789abcdef")
	for name, h := range map[string]string{
		"2 lanes": fmt.Sprintf("$argon2id$v=19$m=19456,t=2,p=2$%s$%s", b64.EncodeToString(salt),
			b64.EncodeToString(argon2.IDKey([]byte(pw), salt, 2, 19456, 2, 32))),
		"16-byte key": fmt.Sprintf("$argon2id$v=19$m=19456,t=2,p=1$%s$%s", b64.EncodeToString(salt),
			b64.EncodeToString(argon2.IDKey([]byte(pw), salt, 2, 19456, 1, 16))),
		"8-byte salt": fmt.Sprintf("$argon2id$v=19$m=19456,t=2,p=1$%s$%s", b64.EncodeToString(salt[:8]),
			b64.EncodeToString(argon2.IDKey([]byte(pw), salt[:8], 2, 19456, 1, 32))),
	} {
		ok, rehash, err := VerifyPassword(pw, h)
		if !ok || !rehash || err != nil {
			t.Errorf("%s: verify = %v, rehash %v, %v; want true, true", name, ok, rehash, err)
		}
	}
	h, _ := HashPassword(pw)
	if ok, rehash, _ := VerifyPassword(pw, h); !ok || rehash {
		t.Errorf("today's hash: ok %v rehash %v; want true, false", ok, rehash)
	}
}
