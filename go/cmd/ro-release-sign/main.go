// Command ro-release-sign signs a release's SHA256SUMS for ro-worker's
// self-update (D-033). ro-release-build runs it on the VPS (D-036); it is
// not shipped in the release packages.
//
//	ro-release-sign keygen                          print a new key pair
//	ro-release-sign sign VERSION SHA256SUMS         write SHA256SUMS.sig next to it
//	ro-release-sign verify VERSION SHA256SUMS [PUBLIC_KEY]
//
// sign reads the private key (a base64 seed, from keygen) from
// RO_RELEASE_SIGNING_KEY, which ro-release-build fills from
// /etc/ro-release/signing.key. verify checks against PUBLIC_KEY, or against
// the keys built into ro-worker when it is left out.
package main

import (
	"crypto/ed25519"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/Harshksaw/agent-control-pane/go/internal/platform/release"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/update"
)

const usage = `usage: ro-release-sign keygen
       ro-release-sign sign VERSION SHA256SUMS        (key in RO_RELEASE_SIGNING_KEY)
       ro-release-sign verify VERSION SHA256SUMS [PUBLIC_KEY]`

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "ro-release-sign:", err)
		os.Exit(1)
	}
}

func run(args []string, out io.Writer) error {
	if len(args) == 0 {
		return errors.New(usage)
	}
	switch {
	case args[0] == "keygen" && len(args) == 1:
		priv, pub, err := release.NewKey()
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(out, "private (/etc/ro-release/signing.key): %s\npublic  (go/internal/worker/update/keys.go): %s\n", priv, pub)
		return err
	case args[0] == "sign" && len(args) == 3:
		key, err := release.ParsePrivateKey(os.Getenv("RO_RELEASE_SIGNING_KEY"))
		if err != nil {
			return fmt.Errorf("RO_RELEASE_SIGNING_KEY: %w", err)
		}
		if err := checkVersion(args[1]); err != nil {
			return err
		}
		sums, err := os.ReadFile(args[2])
		if err != nil {
			return err
		}
		sigPath := filepath.Join(filepath.Dir(args[2]), release.SigFile)
		if err := os.WriteFile(sigPath, []byte(release.Sign(key, args[1], sums)+"\n"), 0o644); err != nil {
			return err
		}
		_, err = fmt.Fprintf(out, "signed %s for %s: %s\n", args[2], args[1], sigPath)
		return err
	case args[0] == "verify" && (len(args) == 3 || len(args) == 4):
		keys := update.ReleaseKeys()
		if len(args) == 4 {
			k, err := release.ParsePublicKey(args[3])
			if err != nil {
				return err
			}
			keys = []ed25519.PublicKey{k}
		}
		if len(keys) == 0 {
			return errors.New("no public key given and none built in")
		}
		sums, err := os.ReadFile(args[2])
		if err != nil {
			return err
		}
		sig, err := os.ReadFile(filepath.Join(filepath.Dir(args[2]), release.SigFile))
		if err != nil {
			return err
		}
		if err := release.Verify(keys, args[1], sums, string(sig)); err != nil {
			return err
		}
		_, err = fmt.Fprintf(out, "signature ok: %s for %s\n", args[2], args[1])
		return err
	}
	return errors.New(usage)
}

func checkVersion(v string) error {
	if _, ok := release.Parse(v); !ok {
		return fmt.Errorf("version must look like v1.2.3 or v1.2.3-rc1, got %q", v)
	}
	return nil
}
