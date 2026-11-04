package git

import (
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

// A big added file with quoted paths, abbreviated ids, 17 files: the cap
// holds at OmittedFiles, ids that are not full object ids are dropped,
// and a file listed has every field the summary carries.
func TestPatchCounterCollectsNeeds(t *testing.T) {
	c := feed(t, patchOfFiles(t, 17))
	if len(c.omitted) != OmittedFiles {
		t.Fatalf("collected %d needs; want the cap %d", len(c.omitted), OmittedFiles)
	}
	for i, n := range c.omitted {
		if n.path != file(i) || !n.added {
			t.Fatalf("need %d = %+v", i, n)
		}
		if !isObjectID(n.head) {
			t.Fatalf("need %d head %q is not an object id", i, n.head)
		}
	}
	if c.files != 17 {
		t.Fatalf("files %d; want 17", c.files)
	}
}

// An abbreviated id is collected by the counter but is not an object id:
// asking for it answers ambiguous, which the summary's lookup skips.
func TestPatchCounterKeepsShortIdsSymbolless(t *testing.T) {
	patch := "diff --git a/x b/x\nnew file mode 100644\nindex 0000000..abc1234\nBinary files /dev/null and b/x differ\n"
	c := feed(t, patch)
	if len(c.omitted) != 1 {
		t.Fatalf("the need was not kept: %+v", c.omitted)
	}
	if isObjectID(c.omitted[0].head) {
		t.Fatalf("%q must not read as an object id", c.omitted[0].head)
	}
}

// a deleted file keeps the base side of the index line.
func TestPatchCounterReadsADeletedFile(t *testing.T) {
	id := strings.Repeat("b", 40)
	patch := "diff --git a/old b/old\ndeleted file mode 100644\nindex " + id + ".." + strings.Repeat("0", 40) + "\nBinary files a/old and /dev/null differ\n"
	c := feed(t, patch)
	if len(c.omitted) != 1 {
		t.Fatalf("omitted %+v", c.omitted)
	}
	if c.omitted[0].base != id || c.omitted[0].head == id {
		t.Fatalf("ids: base %q head %q", c.omitted[0].base, c.omitted[0].head)
	}
}

// content lines inside hunks are never taken for header lines, whatever
// they start with.
func TestPatchCounterHunksStayContent(t *testing.T) {
	n := file(0)
	patch := "diff --git a/" + n + " b/" + n + "\nnew file mode 100644\nindex " +
		strings.Repeat("0", 40) + ".." + strings.Repeat("a", 40) +
		"@@ -0,0 +1,3 @@\n+diff --git a/fake b/fake\n+index " + strings.Repeat("0", 40) + ".." + strings.Repeat("0", 40) + "\n+Binary files /dev/null and b/fake differ\n"
	c := feed(t, patch)
	if c.files != 1 {
		t.Fatalf("files %d; want 1: the hunks' content leaked", c.files)
	}
	// The file has hunks, not a "Binary files" marker: nothing is listed,
	// and the headers inside the content start no file.
	if len(c.omitted) != 0 {
		t.Fatalf("omitted %+v; a file with hunks is never listed", c.omitted)
	}
}

func file(i int) string { return "nodes/big-file-" + strings.Repeat("f", 20+i) + ".bin" }

// patchOfFiles writes a whole diff patch of n added binary-marked files,
// with full index lines.
func patchOfFiles(t *testing.T, n int) string {
	t.Helper()
	var p strings.Builder
	for i := 0; i < n; i++ {
		name := file(i)
		p.WriteString("diff --git a/" + name + " b/" + name + "\n")
		p.WriteString("new file mode 100644\n")
		p.WriteString("index " + strings.Repeat("0", 40) + ".." + strings.Repeat("a", 40) + "\n")
		p.WriteString("Binary files /dev/null and b/" + name + " differ\n")
	}
	return p.String()
}
