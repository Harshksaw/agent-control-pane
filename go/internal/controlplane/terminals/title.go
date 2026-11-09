package terminals

import (
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"
)

// MaxTitleLength is the longest name a tab may have, in characters (D-078).
const MaxTitleLength = 60

// ErrInvalidTitle is a tab name that cannot be stored.
var ErrInvalidTitle = errors.New("title must be at most 60 characters with no control characters")

// NormalizeTitle trims a tab's name and checks it. An empty result clears
// the name, so the tab shows its folder's name again.
func NormalizeTitle(s string) (string, error) {
	if !utf8.ValidString(s) {
		return "", ErrInvalidTitle
	}
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) > MaxTitleLength {
		return "", ErrInvalidTitle
	}
	for _, r := range s {
		if unicode.IsControl(r) {
			return "", ErrInvalidTitle
		}
	}
	return s, nil
}
