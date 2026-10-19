package worker

import (
	"errors"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// A worker's tags and notes belong to its owner (D-034): short labels such
// as "acme-api" to say what the machine is for, and free text to remember
// the rest. Both are plain data; the dashboard never renders the notes as
// Markdown or HTML.

// Limits on tags and notes.
const (
	MaxTags        = 12
	MaxTagLength   = 32
	MaxNotesLength = 4000 // characters
)

// Tag- and notes-validation errors.
var (
	ErrInvalidTag   = errors.New("a tag must be 1 to 32 characters from a-z, 0-9, '-', '_', '.' and '/', starting with a letter or digit")
	ErrTooManyTags  = errors.New("a worker has at most 12 tags")
	ErrInvalidNotes = errors.New("notes must be at most 4000 characters with no control characters other than newline and tab")
)

var (
	tagPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._/-]*$`)
	spaceRuns  = regexp.MustCompile(`\s+`)
)

// NormalizeTag trims a tag, lower-cases it and makes each run of spaces one
// "-", then checks it.
func NormalizeTag(s string) (string, error) {
	s = spaceRuns.ReplaceAllString(strings.ToLower(strings.TrimSpace(s)), "-")
	if utf8.RuneCountInString(s) > MaxTagLength || !tagPattern.MatchString(s) {
		return "", ErrInvalidTag
	}
	return s, nil
}

// NormalizeTags normalises each tag and drops duplicates, keeping the order
// given. The result is never nil, so "no tags" has one form.
func NormalizeTags(tags []string) ([]string, error) {
	out := make([]string, 0, len(tags))
	seen := make(map[string]bool, len(tags))
	for _, t := range tags {
		n, err := NormalizeTag(t)
		if err != nil {
			return nil, err
		}
		if !seen[n] {
			seen[n] = true
			out = append(out, n)
		}
	}
	if len(out) > MaxTags {
		return nil, ErrTooManyTags
	}
	return out, nil
}

// NormalizeNotes makes line endings "\n", trims the text and checks it. An
// empty result means no notes.
func NormalizeNotes(s string) (string, error) {
	if !utf8.ValidString(s) {
		return "", ErrInvalidNotes
	}
	s = strings.TrimSpace(strings.ReplaceAll(s, "\r\n", "\n"))
	if utf8.RuneCountInString(s) > MaxNotesLength {
		return "", ErrInvalidNotes
	}
	for _, r := range s {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return "", ErrInvalidNotes
		}
	}
	return s, nil
}
