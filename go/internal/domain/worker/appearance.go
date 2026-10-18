package worker

import (
	"errors"
	"math/rand/v2"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// A worker's name and icon belong to its owner (D-032): the dashboard sets
// them, and a new worker gets random ones when it joins. They are cosmetic,
// so a weak random source is fine.

// MaxNameLength is the longest name an owner may give a worker, in
// characters.
const MaxNameLength = 64

// IconGlyphs are the Lucide glyphs an icon may use. The OpenAPI enum
// WorkerIconGlyph lists the same values; a test keeps them equal.
var IconGlyphs = []string{
	"server", "laptop", "monitor", "cpu", "hard-drive", "cloud", "bot", "rocket",
	"zap", "flame", "leaf", "mountain", "sun", "moon", "star", "gem",
	"anchor", "compass", "coffee", "bird", "cat", "dog", "fish", "turtle",
}

// IconColors are the colours an icon may use (OpenAPI WorkerIconColor).
var IconColors = []string{"red", "orange", "amber", "emerald", "teal", "sky", "violet", "pink"}

// nameAdjectives and nameAnimals make random names such as "brave-otter".
// The dashboard's 🎲 button uses copies of these lists.
var (
	nameAdjectives = []string{
		"agile", "amber", "bold", "brave", "bright", "brisk", "calm", "clever",
		"cosmic", "crisp", "curious", "daring", "deft", "eager", "early", "fancy",
		"fearless", "fleet", "gentle", "giddy", "glad", "golden", "grand", "happy",
		"hardy", "humble", "jolly", "keen", "kind", "lively", "lucky", "lunar",
		"mellow", "merry", "mighty", "misty", "nimble", "noble", "patient", "plucky",
		"polite", "proud", "quick", "quiet", "rapid", "ready", "robust", "rustic",
		"shiny", "silent", "sleek", "snappy", "solar", "spry", "steady", "sunny",
		"swift", "tidy", "trusty", "vivid", "wise", "witty", "zany", "zesty",
	}
	nameAnimals = []string{
		"badger", "beaver", "bison", "bobcat", "condor", "corgi", "coyote", "crane",
		"dingo", "dolphin", "eagle", "falcon", "ferret", "finch", "fox", "gecko",
		"gibbon", "heron", "ibis", "impala", "jackal", "jaguar", "koala", "lemur",
		"lynx", "magpie", "marmot", "marten", "mole", "moose", "narwhal", "newt",
		"ocelot", "orca", "osprey", "otter", "owl", "panda", "panther", "pelican",
		"penguin", "puffin", "quail", "raccoon", "raven", "robin", "salmon", "seal",
		"shrike", "sloth", "sparrow", "squid", "stoat", "swan", "tapir", "tiger",
		"toucan", "viper", "walrus", "weasel", "wombat", "wren", "yak", "zebra",
	}
)

// Appearance-validation errors.
var (
	ErrInvalidName = errors.New("name must be 1 to 64 characters with no control characters")
	ErrInvalidIcon = errors.New("icon must name a known glyph and colour")
)

// Icon is a glyph drawn in a colour. Stored as "glyph:colour".
type Icon struct {
	Glyph string
	Color string
}

// String returns the stored form, "glyph:colour".
func (i Icon) String() string { return i.Glyph + ":" + i.Color }

// Validate checks both parts against the fixed lists.
func (i Icon) Validate() error {
	if !slices.Contains(IconGlyphs, i.Glyph) || !slices.Contains(IconColors, i.Color) {
		return ErrInvalidIcon
	}
	return nil
}

// ParseIcon reads the stored form. An empty string is no icon (ok false);
// so is a value that is no longer valid, such as a glyph since removed.
func ParseIcon(s string) (Icon, bool) {
	glyph, color, found := strings.Cut(s, ":")
	i := Icon{Glyph: glyph, Color: color}
	if !found || i.Validate() != nil {
		return Icon{}, false
	}
	return i, true
}

// NormalizeName trims a name an owner typed and checks it.
func NormalizeName(s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" || utf8.RuneCountInString(s) > MaxNameLength || !utf8.ValidString(s) {
		return "", ErrInvalidName
	}
	for _, r := range s {
		if unicode.IsControl(r) {
			return "", ErrInvalidName
		}
	}
	return s, nil
}

// RandomName returns a name such as "brave-otter". Names are not unique.
func RandomName() string {
	return nameAdjectives[rand.IntN(len(nameAdjectives))] + "-" + nameAnimals[rand.IntN(len(nameAnimals))]
}

// RandomIcon returns any valid icon.
func RandomIcon() Icon {
	return Icon{Glyph: IconGlyphs[rand.IntN(len(IconGlyphs))], Color: IconColors[rand.IntN(len(IconColors))]}
}

// ShownName is the name to show: the owner's, otherwise the one the machine
// reports.
func (w Worker) ShownName() string {
	if w.Name != "" {
		return w.Name
	}
	return w.DisplayName
}
