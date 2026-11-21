package update

import (
	"crypto/ed25519"

	"github.com/Harshksaw/agent-control-pane/go/internal/platform/release"
)

// releaseKeys are the base64 ed25519 public keys whose signatures ro-worker
// accepts on a release (D-033). The private half is /etc/ro-release/signing.key
// on the VPS, made by infra/ci/install.sh (D-036 §2.3); it replaced the
// GitHub key before any release shipped that key. To rotate, add the new key
// here and in scripts/install.sh's release_keys (D-084) one release
// before the VPS signs with it, then drop the old one.
var releaseKeys = []string{
	"RTcvpj1c1pKuFi6EanZ4y1cbpRrYYjmCkUBvy7WM6ws=", // 2026-10-28, the VPS
}

// ReleaseKeys returns the built-in keys. With none, self-update is off.
func ReleaseKeys() []ed25519.PublicKey {
	keys := make([]ed25519.PublicKey, 0, len(releaseKeys))
	for _, s := range releaseKeys {
		k, err := release.ParsePublicKey(s)
		if err != nil {
			panic("update: bad built-in release key: " + err.Error())
		}
		keys = append(keys, k)
	}
	return keys
}
