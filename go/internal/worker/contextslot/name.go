package contextslot

import (
	"path"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Harshksaw/agent-control-pane/go/internal/worker/files"
)

const (
	// maxNameBytes caps a cleaned name. A suffix for a name already taken
	// may pass it by a little, well inside any file system's limit.
	maxNameBytes = 200
	// maxKeptExtension is the longest extension kept whole when a name is cut.
	maxKeptExtension = 32
)

// cleanName makes the name the browser sent safe to be a file name and to be
// pasted into a terminal (spec §4.3). It keeps the base name only; letters,
// digits, their combining marks, ".", "_", "-" and space, with "_" for
// anything else; no leading dots or spaces, so a name cannot hide or become
// .gitignore; and at most maxNameBytes, keeping the extension. It says
// whether anything is left, and whether the name looks sensitive, judged
// before trimming and after.
func cleanName(name string) (cleaned string, ok, sensitive bool) {
	if i := strings.LastIndexAny(name, `/\`); i >= 0 {
		name = name[i+1:]
	}
	// Trailing dots and spaces are an accident's way past the list as well.
	sensitive = files.Sensitive(name) || files.Sensitive(strings.TrimRight(name, ". "))
	mapped := strings.Map(func(r rune) rune {
		switch {
		case r == utf8.RuneError:
			return '_'
		case invisible(r):
			return '_'
		case unicode.IsLetter(r), unicode.IsDigit(r), unicode.IsMark(r), r == '.', r == '_', r == '-', r == ' ':
			return r
		}
		return '_'
	}, strings.ToValidUTF8(name, "_"))
	trimmed := strings.TrimLeft(mapped, ". ")
	sensitive = sensitive || files.Sensitive(mapped) || files.Sensitive(trimmed) || files.Sensitive(strings.TrimRight(trimmed, ". "))
	if strings.TrimSpace(trimmed) == "" {
		return "", false, sensitive
	}
	return capName(trimmed), true, sensitive
}

// invisible says r is a letter or mark that shows nothing: a name holding one
// could look like another file's, and a path retyped from the screen would
// miss it.
func invisible(r rune) bool {
	switch {
	case r == 0x034F, r == 0x115F, r == 0x1160, r == 0x17B4, r == 0x17B5, r == 0x3164, r == 0xFFA0:
		return true // combining grapheme joiner, Hangul fillers, Khmer inherent vowels
	case r >= 0x180B && r <= 0x180F, r >= 0xFE00 && r <= 0xFE0F, r >= 0xE0100 && r <= 0xE01EF:
		return true // variation selectors
	}
	return false
}

// capName cuts name to maxNameBytes on a rune boundary, keeping a short
// extension.
func capName(name string) string {
	if len(name) <= maxNameBytes {
		return name
	}
	ext := path.Ext(name)
	if len(ext) > maxKeptExtension {
		ext = ""
	}
	stem := name[:maxNameBytes-len(ext)]
	for !utf8.ValidString(stem) {
		stem = stem[:len(stem)-1]
	}
	return stem + ext
}

// numbered is name's nth candidate: spec.pdf, spec-2.pdf, spec-3.pdf.
func numbered(name string, n int) string {
	if n <= 1 {
		return name
	}
	ext := path.Ext(name)
	return strings.TrimSuffix(name, ext) + "-" + strconv.Itoa(n) + ext
}
