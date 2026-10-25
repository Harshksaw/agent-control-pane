package files

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"google.golang.org/protobuf/reflect/protoreflect"
)

// sanitize makes every string field of m valid UTF-8, in place and at any
// depth: each run of invalid bytes becomes one U+FFFD, as strings.ToValidUTF8
// does. Protobuf strings must be UTF-8, and proto.Marshal fails a whole frame
// on one that is not, which would end the connection; a Linux file name, and
// so a path or a branch, may be any bytes. Every FilesReply the worker sends
// passes through it.
//
// FilesReply has no map fields (a test keeps it so); a map added later needs
// handling here.
func sanitize(m protoreflect.Message) {
	m.Range(func(fd protoreflect.FieldDescriptor, v protoreflect.Value) bool {
		switch {
		case fd.IsList():
			l := m.Mutable(fd).List()
			for i := range l.Len() {
				switch {
				case fd.Kind() == protoreflect.StringKind:
					l.Set(i, protoreflect.ValueOfString(validUTF8(l.Get(i).String())))
				case fd.Message() != nil:
					sanitize(l.Get(i).Message())
				}
			}
		case fd.Kind() == protoreflect.StringKind:
			if s := v.String(); !utf8.ValidString(s) {
				m.Set(fd, protoreflect.ValueOfString(validUTF8(s)))
			}
		case fd.Message() != nil && !fd.IsMap():
			sanitize(m.Mutable(fd).Message())
		}
		return true
	})
}

// validUTF8 returns s with each run of invalid bytes replaced by U+FFFD.
func validUTF8(s string) string {
	return strings.ToValidUTF8(s, "�")
}

// cleanName returns an entry's name as the browser may show it, and whether
// it had to change: each run of bytes that are not valid UTF-8 or of control
// characters becomes one U+FFFD, as strings.ToValidUTF8 does for the bytes.
// Such an entry is flagged invalid_name; it cannot be opened, since its path
// is not what the browser holds, and projects.Roots.ResolvePath refuses such
// a name anyway.
func cleanName(name string) (string, bool) {
	if utf8.ValidString(name) && !strings.ContainsFunc(name, unicode.IsControl) {
		return name, false
	}
	var b strings.Builder
	b.Grow(len(name) + 2)
	inRun := false
	for i := 0; i < len(name); {
		r, size := utf8.DecodeRuneInString(name[i:])
		i += size
		if r == utf8.RuneError && size == 1 || unicode.IsControl(r) {
			if !inRun {
				b.WriteRune(utf8.RuneError)
			}
			inRun = true
			continue
		}
		inRun = false
		b.WriteRune(r)
	}
	return b.String(), true
}
