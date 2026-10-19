package worker_test

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/Harshksaw/agent-control-pane/go/internal/domain/worker"
)

func TestNormalizeTag(t *testing.T) {
	for in, want := range map[string]string{
		"acme-api":                               "acme-api",
		"  GPU ":                                 "gpu",
		"Acme  API\tserver":                      "acme-api-server",
		"client/acme":                            "client/acme",
		"v1.2_beta":                              "v1.2_beta",
		"9lives":                                 "9lives",
		strings.Repeat("a", worker.MaxTagLength): strings.Repeat("a", worker.MaxTagLength),
	} {
		got, err := worker.NormalizeTag(in)
		if err != nil || got != want {
			t.Errorf("NormalizeTag(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{
		"", "   ", "-lead", ".hidden", "/root", "a#b", "café", "a,b",
		strings.Repeat("a", worker.MaxTagLength+1),
	} {
		if got, err := worker.NormalizeTag(in); !errors.Is(err, worker.ErrInvalidTag) {
			t.Errorf("NormalizeTag(%q) = %q, %v; want ErrInvalidTag", in, got, err)
		}
	}
}

func TestNormalizeTags(t *testing.T) {
	got, err := worker.NormalizeTags([]string{"GPU", "acme-api", "gpu", " Acme-API "})
	if err != nil || !slices.Equal(got, []string{"gpu", "acme-api"}) {
		t.Errorf("duplicates: %v, %v; want [gpu acme-api]", got, err)
	}

	got, err = worker.NormalizeTags(nil)
	if err != nil || got == nil || len(got) != 0 {
		t.Errorf("nil: %#v, %v; want an empty, non-nil slice", got, err)
	}

	many := make([]string, worker.MaxTags+1)
	for i := range many {
		many[i] = "t" + string(rune('a'+i))
	}
	if _, err := worker.NormalizeTags(many); !errors.Is(err, worker.ErrTooManyTags) {
		t.Errorf("%d tags: %v, want ErrTooManyTags", len(many), err)
	}
	// The limit counts tags after duplicates are dropped.
	if _, err := worker.NormalizeTags(append(many[:worker.MaxTags], many[0])); err != nil {
		t.Errorf("%d distinct tags plus a duplicate: %v", worker.MaxTags, err)
	}

	if _, err := worker.NormalizeTags([]string{"ok", "not ok!"}); !errors.Is(err, worker.ErrInvalidTag) {
		t.Errorf("one bad tag: %v, want ErrInvalidTag", err)
	}
}

func TestNormalizeNotes(t *testing.T) {
	for in, want := range map[string]string{
		"":                               "",
		"  \n ":                          "",
		"Runs the Acme agent.":           "Runs the Acme agent.",
		"\r\nline one\r\n\tline two\r\n": "line one\n\tline two",
		"emoji ok 🚀":                     "emoji ok 🚀",
		strings.Repeat("é", worker.MaxNotesLength): strings.Repeat("é", worker.MaxNotesLength),
	} {
		got, err := worker.NormalizeNotes(in)
		if err != nil || got != want {
			t.Errorf("NormalizeNotes(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{
		"bell\a", "esc\x1b[31m", "nul\x00", "\xff",
		strings.Repeat("a", worker.MaxNotesLength+1),
	} {
		if _, err := worker.NormalizeNotes(in); !errors.Is(err, worker.ErrInvalidNotes) {
			t.Errorf("NormalizeNotes(%q): %v, want ErrInvalidNotes", in, err)
		}
	}
}
