package release

import (
	"crypto/ed25519"
	"errors"
	"testing"
)

func TestSignVerify(t *testing.T) {
	privS, pubS, err := NewKey()
	if err != nil {
		t.Fatal(err)
	}
	priv, err := ParsePrivateKey(privS)
	if err != nil {
		t.Fatal(err)
	}
	pub, err := ParsePublicKey(pubS)
	if err != nil {
		t.Fatal(err)
	}
	_, otherS, _ := NewKey()
	other, _ := ParsePublicKey(otherS)
	sums := []byte("abc  remote-orchestrator_v1.2.3_linux_amd64.tar.gz\n")
	sig := Sign(priv, "v1.2.3", sums)

	if err := Verify([]ed25519.PublicKey{other, pub}, "v1.2.3", sums, sig+"\n"); err != nil {
		t.Fatalf("verify with the right key among others: %v", err)
	}
	for name, tc := range map[string]struct {
		keys    []ed25519.PublicKey
		version string
		sums    []byte
		sig     string
	}{
		"wrong key":     {[]ed25519.PublicKey{other}, "v1.2.3", sums, sig},
		"no keys":       {nil, "v1.2.3", sums, sig},
		"other version": {[]ed25519.PublicKey{pub}, "v1.2.4", sums, sig},
		"changed sums":  {[]ed25519.PublicKey{pub}, "v1.2.3", append([]byte("x"), sums...), sig},
		"not base64":    {[]ed25519.PublicKey{pub}, "v1.2.3", sums, "!!"},
		"short":         {[]ed25519.PublicKey{pub}, "v1.2.3", sums, "AAAA"},
		"empty":         {[]ed25519.PublicKey{pub}, "v1.2.3", sums, ""},
	} {
		if err := Verify(tc.keys, tc.version, tc.sums, tc.sig); !errors.Is(err, ErrBadSignature) {
			t.Errorf("%s: got %v, want ErrBadSignature", name, err)
		}
	}
}

func TestParseKeysRejectsGarbage(t *testing.T) {
	if _, err := ParsePrivateKey("AAAA"); err == nil {
		t.Error("short seed accepted")
	}
	if _, err := ParsePublicKey("not base64!"); err == nil {
		t.Error("garbage public key accepted")
	}
}

func TestSumFor(t *testing.T) {
	h := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789ABCDEF"
	sums := []byte("ffff  other.tar.gz\n" + h + "  a.tar.gz\n" + h + " *b.tar.gz\n")
	if got, err := SumFor(sums, "a.tar.gz"); err != nil || got != "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef" {
		t.Errorf("a: %q %v", got, err)
	}
	if _, err := SumFor(sums, "b.tar.gz"); err != nil {
		t.Errorf("binary-mode entry: %v", err)
	}
	if _, err := SumFor(sums, "other.tar.gz"); err == nil {
		t.Error("malformed checksum accepted")
	}
	if _, err := SumFor(sums, "c.tar.gz"); err == nil {
		t.Error("missing file accepted")
	}
}

func TestParseAndCompare(t *testing.T) {
	for _, bad := range []string{"", "0.0.0-dev", "1.2.3", "v1.2", "v1.2.3.4", "v01.2.3", "v1.2.3-", "v1.2.3+meta", "v1.-2.3", "va.b.c"} {
		if _, ok := Parse(bad); ok {
			t.Errorf("Parse(%q) accepted", bad)
		}
	}
	order := []string{"v0.2.1", "v0.3.0-rc1", "v0.3.0-rc2", "v0.3.0", "v0.3.1", "v0.10.0", "v1.0.0"}
	for i := range order {
		for j := range order {
			a, okA := Parse(order[i])
			b, okB := Parse(order[j])
			if !okA || !okB {
				t.Fatalf("parse %s/%s", order[i], order[j])
			}
			want := 0
			if i < j {
				want = -1
			} else if i > j {
				want = 1
			}
			if got := a.Compare(b); got != want {
				t.Errorf("%s vs %s = %d, want %d", order[i], order[j], got, want)
			}
		}
	}
	if v, _ := Parse("v1.0.0-rc1"); v.Final() {
		t.Error("rc is final")
	}
	if v, _ := Parse("v1.0.0"); !v.Final() {
		t.Error("v1.0.0 not final")
	}
}
