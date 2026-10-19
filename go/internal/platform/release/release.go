// Package release holds what CI and ro-worker must agree on about a
// published release (D-033): package names, the SHA256SUMS format, the
// ed25519 signature over it, and how versions compare.
//
// CI signs with cmd/ro-release-sign; ro-worker verifies before it replaces
// its own binary. The signed message binds the version, so a signed list
// for one version cannot be served as another's.
package release

import (
	"bufio"
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// SumsFile and SigFile are the names of the checksum list and its
// signature in each version's directory.
const (
	SumsFile = "SHA256SUMS"
	SigFile  = "SHA256SUMS.sig"
)

const sigContext = "ro-release-v1\n"

// PackageName is the tarball's name without .tar.gz; it is also the
// directory inside the tarball.
func PackageName(version, goos, goarch string) string {
	return "remote-orchestrator_" + version + "_" + goos + "_" + goarch
}

func message(version string, sums []byte) []byte {
	m := make([]byte, 0, len(sigContext)+len(version)+1+len(sums))
	m = append(m, sigContext...)
	m = append(m, version...)
	m = append(m, '\n')
	return append(m, sums...)
}

// Sign returns the base64 signature over version and the exact bytes of
// SHA256SUMS.
func Sign(key ed25519.PrivateKey, version string, sums []byte) string {
	return base64.StdEncoding.EncodeToString(ed25519.Sign(key, message(version, sums)))
}

// ErrBadSignature means no trusted key signed this version's SHA256SUMS.
var ErrBadSignature = errors.New("release signature does not verify")

// Verify checks sig (as written by Sign, surrounding space ignored) against
// each trusted key.
func Verify(keys []ed25519.PublicKey, version string, sums []byte, sig string) error {
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(sig))
	if err != nil || len(raw) != ed25519.SignatureSize {
		return ErrBadSignature
	}
	m := message(version, sums)
	for _, k := range keys {
		if ed25519.Verify(k, m, raw) {
			return nil
		}
	}
	return ErrBadSignature
}

// NewKey returns a private key as its base64 seed, and the base64 public key.
func NewKey() (private, public string, err error) {
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		return "", "", err
	}
	return base64.StdEncoding.EncodeToString(priv.Seed()), base64.StdEncoding.EncodeToString(pub), nil
}

// ParsePrivateKey reads a base64 seed as written by NewKey.
func ParsePrivateKey(s string) (ed25519.PrivateKey, error) {
	seed, err := base64.StdEncoding.DecodeString(strings.TrimSpace(s))
	if err != nil || len(seed) != ed25519.SeedSize {
		return nil, errors.New("signing key must be a base64 ed25519 seed (32 bytes)")
	}
	return ed25519.NewKeyFromSeed(seed), nil
}

// ParsePublicKey reads a base64 public key as written by NewKey.
func ParsePublicKey(s string) (ed25519.PublicKey, error) {
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(s))
	if err != nil || len(raw) != ed25519.PublicKeySize {
		return nil, errors.New("public key must be base64 ed25519 (32 bytes)")
	}
	return ed25519.PublicKey(raw), nil
}

// SumFor returns the hex sha256 that SHA256SUMS (sha256sum's format) lists
// for file.
func SumFor(sums []byte, file string) (string, error) {
	sc := bufio.NewScanner(bytes.NewReader(sums))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) == 2 && strings.TrimPrefix(f[1], "*") == file {
			if len(f[0]) != 64 {
				return "", fmt.Errorf("%s: malformed checksum for %s", SumsFile, file)
			}
			return strings.ToLower(f[0]), nil
		}
	}
	return "", fmt.Errorf("%s does not list %s", SumsFile, file)
}

// Version is a parsed release version: vMAJOR.MINOR.PATCH[-pre].
type Version struct {
	Major, Minor, Patch int
	Pre                 string
}

// Parse reads a release version. It needs the leading "v", which release
// tags have and dev builds ("0.0.0-dev") do not. Build metadata (+…) is
// not accepted.
func Parse(s string) (Version, bool) {
	rest, ok := strings.CutPrefix(s, "v")
	if !ok {
		return Version{}, false
	}
	core, pre, hasPre := strings.Cut(rest, "-")
	if hasPre && (pre == "" || strings.ContainsAny(pre, "+ ")) {
		return Version{}, false
	}
	parts := strings.Split(core, ".")
	if len(parts) != 3 {
		return Version{}, false
	}
	var n [3]int
	for i, p := range parts {
		v, err := strconv.Atoi(p)
		if err != nil || v < 0 || (len(p) > 1 && p[0] == '0') {
			return Version{}, false
		}
		n[i] = v
	}
	return Version{Major: n[0], Minor: n[1], Patch: n[2], Pre: pre}, true
}

// Final reports whether v is a final release (no pre-release suffix).
func (v Version) Final() bool { return v.Pre == "" }

// Compare orders versions: -1, 0 or 1. A pre-release sorts before its
// final release; two pre-releases of one version compare as strings.
func (v Version) Compare(o Version) int {
	for _, d := range [3]int{v.Major - o.Major, v.Minor - o.Minor, v.Patch - o.Patch} {
		if d != 0 {
			if d < 0 {
				return -1
			}
			return 1
		}
	}
	switch {
	case v.Pre == o.Pre:
		return 0
	case v.Pre == "":
		return 1
	case o.Pre == "":
		return -1
	}
	return strings.Compare(v.Pre, o.Pre)
}
