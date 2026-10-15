// Package auth holds the control plane's credential primitives: password
// hashing, bearer tokens and join codes (D-009). It stores nothing; the store
// keeps only the hashes these functions return. Design:
// docs/superpowers/specs/2026-10-12-accounts-and-worker-joining-design.md §5.
package auth

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"golang.org/x/crypto/argon2"
)

// Password limits (NIST 800-63B): a minimum length and no composition
// rules. The upper bound stops a huge input from costing a hash.
const (
	MinPasswordChars = 12
	MaxPasswordBytes = 256
)

var (
	ErrPasswordTooShort = fmt.Errorf("password must be at least %d characters", MinPasswordChars)
	ErrPasswordTooLong  = fmt.Errorf("password must be at most %d bytes", MaxPasswordBytes)
)

// params are argon2id's cost settings, stored in each hash (PHC format) so
// they can be raised later without breaking old hashes.
type params struct {
	memory  uint32 // KiB
	time    uint32
	threads uint8
}

// current follows OWASP's 2024 minimum for argon2id: 19 MiB, 2 passes, 1 lane.
var current = params{memory: 19 * 1024, time: 2, threads: 1}

const (
	saltLen = 16
	keyLen  = 32
)

// Caps on what a stored hash may ask for. The store is trusted, but a
// corrupt or planted row must not turn one login into a memory or CPU
// exhaustion. They leave room to raise current well past today's values.
const (
	maxMemory  = 256 * 1024 // KiB
	maxTime    = 16
	maxThreads = 16
	maxSaltKey = 64 // bytes, for each of salt and key
)

// Floors on a stored hash's salt and key. A short key makes a wrong password
// match by chance (one byte: one in 256), so a corrupt or planted row must
// not be able to lower them.
const (
	minSalt = 8
	minKey  = 16
)

// CheckPassword reports whether pw meets the length rules.
func CheckPassword(pw string) error {
	switch {
	case len(pw) > MaxPasswordBytes:
		return ErrPasswordTooLong
	case utf8.RuneCountInString(pw) < MinPasswordChars:
		return ErrPasswordTooShort
	}
	return nil
}

// HashPassword returns an argon2id hash of pw in PHC string format.
func HashPassword(pw string) (string, error) {
	if err := CheckPassword(pw); err != nil {
		return "", err
	}
	return hashWith(pw, current), nil
}

func hashWith(pw string, p params) string {
	salt := make([]byte, saltLen)
	_, _ = rand.Read(salt) // never fails on supported platforms
	key := argon2.IDKey([]byte(pw), salt, p.time, p.memory, p.threads, keyLen)
	b64 := base64.RawStdEncoding
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version, p.memory, p.time, p.threads, b64.EncodeToString(salt), b64.EncodeToString(key))
}

// VerifyPassword reports whether pw matches the PHC hash, and whether the
// hash was made with weaker settings than today's, so the caller should
// store a fresh HashPassword after a successful login. A malformed hash is
// an error. An oversized pw always fails, but costs the same hash as any
// other: skipping it would make a login with a long password fast for a real
// account and slow for an unknown one, revealing which emails exist.
func VerifyPassword(pw, phc string) (ok, needsRehash bool, err error) {
	p, salt, want, err := parsePHC(phc)
	if err != nil {
		return false, false, err
	}
	tooLong := len(pw) > MaxPasswordBytes
	if tooLong {
		pw = "" // hash something short instead of the oversized input
	}
	got := argon2.IDKey([]byte(pw), salt, p.time, p.memory, p.threads, uint32(len(want)))
	if tooLong || subtle.ConstantTimeCompare(got, want) != 1 {
		return false, false, nil
	}
	return true, p.memory < current.memory || p.time < current.time || p.threads != current.threads ||
		len(salt) != saltLen || len(want) != keyLen, nil
}

// dummyHash is verified against for unknown emails, so a login for an email
// that does not exist costs as much as one that does.
var dummyHash = hashWith("not a real password, never matches", current)

// DummyVerify does the work of one VerifyPassword and discards the result.
func DummyVerify() { _, _, _ = VerifyPassword("dummy password input", dummyHash) }

var errMalformed = errors.New("malformed password hash")

func parsePHC(phc string) (p params, salt, key []byte, err error) {
	// "", "argon2id", "v=19", "m=…,t=…,p=…", salt, key
	parts := strings.Split(phc, "$")
	if len(parts) != 6 || parts[0] != "" || parts[1] != "argon2id" {
		return p, nil, nil, errMalformed
	}
	var v int
	if _, err := fmt.Sscanf(parts[2], "v=%d", &v); err != nil || v != argon2.Version {
		return p, nil, nil, fmt.Errorf("%w: version %q", errMalformed, parts[2])
	}
	if n, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &p.memory, &p.time, &p.threads); err != nil || n != 3 ||
		p.memory == 0 || p.time == 0 || p.threads == 0 ||
		p.memory > maxMemory || p.time > maxTime || p.threads > maxThreads {
		return p, nil, nil, fmt.Errorf("%w: parameters %q", errMalformed, parts[3])
	}
	b64 := base64.RawStdEncoding
	if salt, err = b64.DecodeString(parts[4]); err != nil || len(salt) < minSalt || len(salt) > maxSaltKey {
		return p, nil, nil, fmt.Errorf("%w: salt", errMalformed)
	}
	if key, err = b64.DecodeString(parts[5]); err != nil || len(key) < minKey || len(key) > maxSaltKey {
		return p, nil, nil, fmt.Errorf("%w: key", errMalformed)
	}
	return p, salt, key, nil
}
