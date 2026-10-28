package files

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"google.golang.org/protobuf/reflect/protoreflect"
)

// sanitize cleans every string field of m, in place and at any depth, with
// clean. Protobuf strings must be UTF-8, and proto.Marshal fails a whole
// frame on one that is not, which would end the connection; a Linux file
// name, and so a path or a branch, may be any bytes. Every FilesReply the
// worker sends passes through it (frames).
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
					if s, changed := clean(l.Get(i).String()); changed {
						l.Set(i, protoreflect.ValueOfString(s))
					}
				case fd.Message() != nil:
					sanitize(l.Get(i).Message())
				}
			}
		case fd.Kind() == protoreflect.StringKind:
			if s, changed := clean(v.String()); changed {
				m.Set(fd, protoreflect.ValueOfString(s))
			}
		case fd.Message() != nil && !fd.IsMap():
			sanitize(m.Mutable(fd).Message())
		}
		return true
	})
}

// clean returns s as the browser may show it, and whether it had to change,
// in two steps (spec §4.2): strings.ToValidUTF8 replaces each run of invalid
// bytes with one U+FFFD, then each control character (C0 U+0000-U+001F, DEL
// U+007F, C1 U+0080-U+009F) becomes U+FFFD, since ToValidUTF8 leaves them.
// "caf\xe9\xe8" becomes "caf\uFFFD" and "a\tb" becomes "a\uFFFDb".
func clean(s string) (string, bool) {
	if utf8.ValidString(s) && !strings.ContainsFunc(s, unicode.IsControl) {
		return s, false
	}
	s = strings.ToValidUTF8(s, string(utf8.RuneError))
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) { // exactly C0, DEL and C1
			return utf8.RuneError
		}
		return r
	}, s), true
}
