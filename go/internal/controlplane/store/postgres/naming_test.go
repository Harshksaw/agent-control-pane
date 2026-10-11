package postgres

import (
	"io/fs"
	"regexp"
	"slices"
	"testing"

	"github.com/Harshksaw/agent-control-pane/go/internal/platform/ids"
)

// idCheck matches the id CHECK constraint each table carries, capturing the
// prefix, e.g. CHECK (id ~ '^wsess_[0-9a-z]{26}$').
var idCheck = regexp.MustCompile(`CHECK \(id ~ '\^([a-z]+)_\[0-9a-z\]\{26\}\$'\)`)

// TestMigrationIDPrefixesAreKnown keeps the prefixes written into SQL in step
// with platform/ids, which owns them. It needs no database.
func TestMigrationIDPrefixesAreKnown(t *testing.T) {
	files, err := fs.Glob(migrations, "migrations/*.sql")
	if err != nil {
		t.Fatal(err)
	}
	found := 0
	for _, f := range files {
		b, err := migrations.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range idCheck.FindAllStringSubmatch(string(b), -1) {
			found++
			if !slices.Contains(ids.Known(), ids.Prefix(m[1])) {
				t.Errorf("%s: id prefix %q is not defined in platform/ids", f, m[1])
			}
		}
	}
	if found == 0 {
		t.Fatal("no id CHECK constraints found; has the constraint format changed?")
	}
}
