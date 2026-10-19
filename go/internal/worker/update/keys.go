package update

import (
	"crypto/ed25519"

	"github.com/Harshksaw/agent-control-pane/go/internal/platform/release"
)

// releaseKeys are the base64 ed25519 public keys whose signatures ro-worker
// accepts on a release (D-033). The private half is the RELEASE_SIGNING_KEY
// secret in the repository's "downloads" environment. To rotate, add the
// new key here one release before CI signs with it, then drop the old one.
var releaseKeys = []string{
	"H1tA2t9IgEBgwhYRVCv1k/j2F7BhH3MF8WT4PZ4AgH0=", // 2026-10-18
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
