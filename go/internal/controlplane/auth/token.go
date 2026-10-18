package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"strings"
)

// Token prefixes make a leaked secret recognisable in logs and secret
// scanners. platform/logging masks both; TestLoggingRedactsTokens keeps its
// copy in step.
const (
	LoginTokenPrefix   = "rols_" // login session cookie or CLI bearer token
	WorkerSecretPrefix = "rowk_" // a worker's long-term key
	ConnectPollPrefix  = "rocp_" // a pending connect request's poll token (D-029)
)

// NewToken returns prefix followed by 32 random bytes in base64url, and the
// token's hash, which is all the store keeps.
func NewToken(prefix string) (token string, hash []byte) {
	b := make([]byte, 32)
	_, _ = rand.Read(b) // never fails on supported platforms
	token = prefix + base64.RawURLEncoding.EncodeToString(b)
	return token, HashToken(token)
}

// HashToken returns the SHA-256 of a token, or of a normalized join code.
// The secrets are high-entropy (join codes are single-use and short-lived),
// so a fast hash is enough and lookups stay indexed.
func HashToken(token string) []byte {
	h := sha256.Sum256([]byte(token))
	return h[:]
}

// Join codes are 8 Crockford base32 characters (40 bits), shown as XXXX-XXXX.
const crockford = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

// NewJoinCode returns a new code in its normalized form and its hash.
func NewJoinCode() (code string, hash []byte) {
	var b [5]byte
	_, _ = rand.Read(b[:])
	v := uint64(b[0])<<32 | uint64(b[1])<<24 | uint64(b[2])<<16 | uint64(b[3])<<8 | uint64(b[4])
	var c [8]byte
	for i := 7; i >= 0; i-- {
		c[i] = crockford[v&31]
		v >>= 5
	}
	code = string(c[:4]) + "-" + string(c[4:])
	return code, HashToken(code)
}

var errBadJoinCode = errors.New("join code must be 8 characters, like K7QM-2XRA")

// NormalizeJoinCode turns what a person typed into the form NewJoinCode
// returns: case and spaces ignored, dashes optional, and the look-alikes
// O→0 and I, L→1 accepted, as Crockford base32 allows.
func NormalizeJoinCode(s string) (string, error) {
	var c []byte
	for _, r := range strings.ToUpper(s) {
		switch r {
		case ' ', '-':
			continue
		case 'O':
			r = '0'
		case 'I', 'L':
			r = '1'
		}
		if r > 0x7f || strings.IndexByte(crockford, byte(r)) < 0 {
			return "", errBadJoinCode
		}
		c = append(c, byte(r))
	}
	if len(c) != 8 {
		return "", errBadJoinCode
	}
	return string(c[:4]) + "-" + string(c[4:]), nil
}
