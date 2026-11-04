package git

import (
	"bufio"
	"strings"
	"testing"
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
	if c.binary {
		t.Fatal("a marker inside a hunk's content was taken for a binary file")
	}
}

// A "Binary files" line outside a hunk is the marker.
func TestPatchCounterNotesABinaryFile(t *testing.T) {
	c := feed(t, "diff --git a/x b/x\nnew file mode 100644\nindex "+strings.Repeat("0", 40)+".."+strings.Repeat("a", 40)+
		"\nBinary files /dev/null and b/x differ\n")
	if !c.binary || c.files != 1 {
		t.Fatalf("binary %v, files %d", c.binary, c.files)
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

// Only a whole raw entry of an added or deleted file with a full id counts.
func TestOmittedNeedOf(t *testing.T) {
	zero, id := strings.Repeat("0", 40), strings.Repeat("a", 40)
	for _, c := range []struct {
		meta, want string
		added, ok  bool
	}{
		{":000000 100644 " + zero + " " + id + " A", id, true, true},
		{":100644 000000 " + id + " " + zero + " D", id, false, true},
		{":100644 100644 " + id + " " + id + " M", "", false, false},
		{":000000 100644 " + zero + " abc A", "", false, false},
		{"nonsense", "", false, false},
	} {
		n, ok := omittedNeedOf(c.meta, "p")
		if ok != c.ok || (ok && (n.id != c.want || n.added != c.added || n.path != "p")) {
			t.Errorf("%q: %+v %v", c.meta, n, ok)
		}
	}
}
