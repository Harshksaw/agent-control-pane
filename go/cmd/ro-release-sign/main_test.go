package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestKeygenSignVerify(t *testing.T) {
	var out bytes.Buffer
	if err := run([]string{"keygen"}, &out); err != nil {
		t.Fatal(err)
	}
	var priv, pub string
	for _, line := range strings.Split(out.String(), "\n") {
		f := strings.Fields(line)
		switch {
		case strings.HasPrefix(line, "private"):
			priv = f[len(f)-1]
		case strings.HasPrefix(line, "public"):
			pub = f[len(f)-1]
		}
	}
	dir := t.TempDir()
	sums := filepath.Join(dir, "SHA256SUMS")
	if err := os.WriteFile(sums, []byte("x  y.tar.gz\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("RO_RELEASE_SIGNING_KEY", priv)
	if err := run([]string{"sign", "v1.0.0", sums}, &out); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"verify", "v1.0.0", sums, pub}, &out); err != nil {
		t.Fatalf("verify: %v", err)
	}
	if err := run([]string{"verify", "v1.0.1", sums, pub}, &out); err == nil {
		t.Fatal("verified under another version")
	}
	if err := run([]string{"sign", "1.0.0", sums}, &out); err == nil {
		t.Fatal("signed a version without the v")
	}
	t.Setenv("RO_RELEASE_SIGNING_KEY", "")
	if err := run([]string{"sign", "v1.0.0", sums}, &out); err == nil {
		t.Fatal("signed with no key")
	}
}
