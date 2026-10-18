package worker_test

import (
	"errors"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/Harshksaw/agent-control-pane/go/internal/domain/worker"
)

// The OpenAPI enums are the contract the dashboard is typed by; the Go lists
// pick random icons and validate updates, so they must hold the same values.
func TestIconListsMatchTheOpenAPIEnums(t *testing.T) {
	spec, err := os.ReadFile("../../../../protocol/openapi/public/v1/openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	for schema, want := range map[string][]string{
		"WorkerIconGlyph": worker.IconGlyphs,
		"WorkerIconColor": worker.IconColors,
	} {
		re := regexp.MustCompile(`(?m)^    ` + schema + `:\n(?:      .*\n)*?      enum: \[([^\]]*)\]`)
		m := re.FindSubmatch(spec)
		if m == nil {
			t.Fatalf("no enum for %s in openapi.yaml", schema)
		}
		var got []string
		for v := range strings.SplitSeq(string(m[1]), ",") {
			got = append(got, strings.TrimSpace(v))
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s: openapi.yaml has %v, Go has %v", schema, got, want)
		}
	}
}

func TestNormalizeName(t *testing.T) {
	for in, want := range map[string]string{
		"build-box":             "build-box",
		"  spaced out  ":        "spaced out",
		"東京のマシン":                "東京のマシン",
		strings.Repeat("a", 64): strings.Repeat("a", 64),
	} {
		got, err := worker.NormalizeName(in)
		if err != nil || got != want {
			t.Errorf("NormalizeName(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"", "   ", strings.Repeat("a", 65), "tab\there", "new\nline", "bell\a", "bad\xffutf8"} {
		if _, err := worker.NormalizeName(in); !errors.Is(err, worker.ErrInvalidName) {
			t.Errorf("NormalizeName(%q) error = %v, want ErrInvalidName", in, err)
		}
	}
}

func TestParseIcon(t *testing.T) {
	if i, ok := worker.ParseIcon("rocket:violet"); !ok || i != (worker.Icon{Glyph: "rocket", Color: "violet"}) || i.String() != "rocket:violet" {
		t.Errorf("ParseIcon(rocket:violet) = %+v, %v", i, ok)
	}
	for _, s := range []string{"", "rocket", "rocket:", ":violet", "unicorn:violet", "rocket:beige", "rocket:violet:x"} {
		if _, ok := worker.ParseIcon(s); ok {
			t.Errorf("ParseIcon(%q) ok, want not", s)
		}
	}
}

func TestRandomNameAndIconAreValid(t *testing.T) {
	name := regexp.MustCompile(`^[a-z]+-[a-z]+$`)
	for range 200 {
		if n := worker.RandomName(); !name.MatchString(n) {
			t.Fatalf("RandomName() = %q", n)
		}
		if err := worker.RandomIcon().Validate(); err != nil {
			t.Fatalf("RandomIcon() invalid: %v", err)
		}
	}
}

func TestShownNamePrefersTheOwnersName(t *testing.T) {
	w := worker.Worker{DisplayName: "ip-10-0-0-1"}
	if w.ShownName() != "ip-10-0-0-1" {
		t.Errorf("no name: shown %q", w.ShownName())
	}
	w.Name = "build-box"
	if w.ShownName() != "build-box" {
		t.Errorf("with name: shown %q", w.ShownName())
	}
}
