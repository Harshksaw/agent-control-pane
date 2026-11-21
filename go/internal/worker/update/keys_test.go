package update

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// The first install checks a release's signature against keys written in
// scripts/install.sh (D-084); they must be the keys self-update trusts, or a
// rotation would leave one of the two refusing every release.
func TestInstallScriptTrustsTheSameKeys(t *testing.T) {
	script, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "scripts", "install.sh"))
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?m)^release_keys="([^"]*)"$`).FindSubmatch(script)
	if m == nil {
		t.Fatal(`scripts/install.sh has no line release_keys="…"`)
	}
	got := strings.Fields(string(m[1]))
	if !slices.Equal(got, releaseKeys) {
		t.Fatalf("scripts/install.sh release_keys = %q, keys.go has %q", got, releaseKeys)
	}
}
