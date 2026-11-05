package git

import (
	"bufio"
	"strings"
	"testing"
	"unicode/utf8"
)

// drives the counter with a patch's bytes, as the streaming multiwriter
// does.
func feed(t *testing.T, patch string) *patchCounter {
	t.Helper()
	c := &patchCounter{}
	if _, err := c.Write([]byte(patch)); err != nil {
		t.Fatal(err)
	}
	return c
}

// content lines inside hunks are never taken for header lines, whatever
// they start with.
func TestPatchCounterHunksStayContent(t *testing.T) {
	patch := "diff --git a/x b/x\nnew file mode 100644\nindex " +
		strings.Repeat("0", 40) + ".." + strings.Repeat("a", 40) +
		"\n--- /dev/null\n+++ b/x\n@@ -0,0 +1,3 @@\n+diff --git a/fake b/fake\n+index " + strings.Repeat("0", 40) + ".." + strings.Repeat("0", 40) + "\n+Binary files /dev/null and b/fake differ\n"
	c := feed(t, patch)
	if c.files != 1 || c.added != 3 {
		t.Fatalf("files %d, added %d; want 1 and 3: the hunks' content leaked", c.files, c.added)
	}
}

// Fields are read to their NUL however long, and kept only up to the limit.
func TestNulField(t *testing.T) {
	long := strings.Repeat("x", 100<<10)
	r := bufio.NewReaderSize(strings.NewReader("short\x00"+long+"\x00tail"), 16)
	if f, ok := nulField(r, 1024); !ok || f != "short" {
		t.Fatalf("first: %q %v", f, ok)
	}
	if f, ok := nulField(r, 1024); !ok || f != long[:1024] {
		t.Fatalf("second: %d bytes, %v", len(f), ok)
	}
	if _, ok := nulField(r, 1024); ok {
		t.Fatal("a field with no NUL was returned")
	}
}

// A side counts if it is a blob; a submodule's never does, and a change of mode
// alone reads none.
func TestChangedFileOf(t *testing.T) {
	zero, a, b := strings.Repeat("0", 40), strings.Repeat("a", 40), strings.Repeat("b", 40)
	for _, c := range []struct {
		meta                  string
		oldID, newID          string
		added, modified, keep bool
	}{
		{":000000 100644 " + zero + " " + a + " A", "", a, true, false, true},
		{":100755 000000 " + a + " " + zero + " D", a, "", false, false, true},
		{":100644 100644 " + a + " " + b + " M", a, b, false, true, true},
		{":100644 120000 " + a + " " + b + " T", a, b, false, true, true},
		{":120000 100644 " + a + " " + b + " T", a, b, false, true, true},
		{":120000 120000 " + a + " " + b + " M", a, b, false, true, true},
		{":000000 120000 " + zero + " " + a + " A", "", a, true, false, true},
		{":100644 160000 " + a + " " + b + " T", a, "", false, true, true},
		{":000000 160000 " + zero + " " + a + " A", "", "", false, false, false},
		{":100644 100755 " + a + " " + a + " M", "", "", false, false, false},
		{":100644 120000 " + a + " " + a + " T", a, a, false, true, true},
		{":000000 100644 " + zero + " abc A", "", "", false, false, false},
		{"nonsense", "", "", false, false, false},
	} {
		got, ok := changedFileOf(c.meta, "p")
		if ok != c.keep || (ok && (got.oldID != c.oldID || got.newID != c.newID || got.added != c.added || got.modified != c.modified || got.path != "p")) {
			t.Errorf("%q: %+v, %v", c.meta, got, ok)
		}
	}
}

// One cleaning, and doing it twice changes nothing, so a record and what is
// re-sent from it agree.
func TestCleanPath(t *testing.T) {
	for in, want := range map[string]string{
		"plain/path.bin":           "plain/path.bin",
		"caf\xe9\xe8.bin":          "caf\uFFFD.bin",
		"evil\x1b]0;x\x07.bin":     "evil\uFFFD]0;x\uFFFD.bin",
		"gpj.\u202eexe.bin":        "gpj.\uFFFDexe.bin",
		"\u0645\u06cc\u200c\u062e": "\u0645\u06cc\u200c\u062e", // a ZWNJ is part of the name
	} {
		got := cleanPath(in)
		if got != want || cleanPath(got) != got {
			t.Errorf("cleanPath(%q) = %q, want %q", in, got, want)
		}
	}
	if got := cleanPath(strings.Repeat("é", 1000)); len(got) > maxOmittedPath || !utf8.ValidString(got) {
		t.Errorf("a long path: %d bytes, valid %v", len(got), utf8.ValidString(got))
	}
}
