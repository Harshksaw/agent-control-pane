package files

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/transport/workerws"
)

const bad = "a\xffb\xc0\xe9\xe8c\td" // not UTF-8, in two runs, and a control

// fill sets every field of m: each string to bad, each message filled, each
// list to two elements. It fails the test on a map or a oneof below the
// top, which sanitize, or this test, would need to learn.
func fill(t *testing.T, m protoreflect.Message, top bool) (stringsSet int) {
	t.Helper()
	fields := m.Descriptor().Fields()
	for i := range fields.Len() {
		fd := fields.Get(i)
		if fd.IsMap() {
			t.Fatalf("%s is a map: sanitize does not handle maps", fd.FullName())
		}
		if od := fd.ContainingOneof(); od != nil && !od.IsSynthetic() {
			if !top {
				t.Fatalf("%s is in a oneof below FilesReply: teach this test to choose", fd.FullName())
			}
			continue
		}
		switch {
		case fd.IsList():
			l := m.Mutable(fd).List()
			for range 2 {
				switch {
				case fd.Kind() == protoreflect.StringKind:
					l.Append(protoreflect.ValueOfString(bad))
					stringsSet++
				case fd.Message() != nil:
					e := l.NewElement()
					stringsSet += fill(t, e.Message(), false)
					l.Append(e)
				}
			}
		case fd.Kind() == protoreflect.StringKind:
			m.Set(fd, protoreflect.ValueOfString(bad))
			stringsSet++
		case fd.Message() != nil:
			stringsSet += fill(t, m.Mutable(fd).Message(), false)
		}
	}
	return stringsSet
}

// allStrings returns every string field's value in m, at any depth.
func allStrings(m protoreflect.Message) (out []string) {
	m.Range(func(fd protoreflect.FieldDescriptor, v protoreflect.Value) bool {
		switch {
		case fd.IsList():
			l := v.List()
			for i := range l.Len() {
				if fd.Kind() == protoreflect.StringKind {
					out = append(out, l.Get(i).String())
				} else if fd.Message() != nil {
					out = append(out, allStrings(l.Get(i).Message())...)
				}
			}
		case fd.Kind() == protoreflect.StringKind:
			out = append(out, v.String())
		case fd.Message() != nil:
			out = append(out, allStrings(v.Message())...)
		}
		return true
	})
	return out
}

// Every string field of every FilesReply body, at any depth, comes out of
// the sanitizer valid UTF-8, so no field can fail a frame. The fields are
// found by reflection: a string field added later is covered, or this
// fails.
func TestSanitizeCoversEveryStringField(t *testing.T) {
	body := (&workerv1.FilesReply{}).ProtoReflect().Descriptor().Oneofs().ByName("body")
	if body == nil || body.Fields().Len() < 3 {
		t.Fatal("FilesReply.body changed: update this test")
	}
	for i := range body.Fields().Len() {
		fd := body.Fields().Get(i)
		r := &workerv1.FilesReply{}
		m := r.ProtoReflect()
		n := fill(t, m, true)
		v := m.NewField(fd)
		n += fill(t, v.Message(), false)
		m.Set(fd, v)
		if _, err := proto.Marshal(r); err == nil {
			t.Fatalf("%s: the filled reply encodes before sanitizing; the test proves nothing", fd.Name())
		}
		sanitize(m)
		got := allStrings(m)
		if len(got) != n {
			t.Fatalf("%s: %d strings after sanitizing, %d set", fd.Name(), len(got), n)
		}
		for _, s := range got {
			if !utf8.ValidString(s) || s != "a�b�c�d" {
				t.Fatalf("%s: a string came out as %q", fd.Name(), s)
			}
		}
		if _, err := proto.Marshal(&workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_FilesReply{FilesReply: r}}); err != nil {
			t.Fatalf("%s: the sanitized reply does not encode: %v", fd.Name(), err)
		}
	}
}

// frames is the one way out, and it sanitizes every reply it builds.
func TestFramesAreSanitized(t *testing.T) {
	for name, res := range map[string]result{
		"error": failure(workerv1.FilesError_CODE_FAILED, bad),
		"listing": {listing: &workerv1.DirectoryListing{Path: bad, Root: bad, Parent: bad,
			Git:     &workerv1.GitInfo{RepoRoot: bad, Branch: bad, Head: bad},
			Entries: []*workerv1.DirectoryListing_Entry{{Name: bad}}}},
		"content": {content: &workerv1.FileContent{Path: bad, Data: []byte(bad), Sha256: bad}},
	} {
		for _, f := range frames("req_"+bad, res) {
			if _, err := proto.Marshal(f); err != nil {
				t.Errorf("%s: a frame does not encode: %v", name, err)
			}
		}
	}
	// Bytes are bytes: a file's content is never changed.
	f := frames("req_1", result{content: &workerv1.FileContent{Data: []byte(bad)}})
	if got := f[0].GetFilesReply().GetContent().GetData(); string(got) != bad {
		t.Fatalf("data = %q, want it unchanged", got)
	}
}

func TestClean(t *testing.T) {
	for in, want := range map[string]string{
		"plain.txt":     "plain.txt",
		"café":          "café",
		"caf\xe9\xe8":   "caf�",
		"a\tb":          "a�b",
		"a\xff\t\x01b":  "a���b", // a run of invalid bytes, then two controls
		"\x00":          "�",
		"a\u009fb":      "a�b",      // the last C1
		"a\u00a0b":      "a\u00a0b", // a no-break space is no control
		"�":             "�",        // already a replacement: unchanged
		"x\u0085y":      "x�y",      // a C1 control
		"\x7f":          "�",
		"日本\xffend\xfe": "日本�end�",
	} {
		got, changed := clean(in)
		if got != want || changed != (in != want) {
			t.Errorf("clean(%q) = %q, %v; want %q", in, got, changed, want)
		}
	}
}

// Whatever the budget, every part stays within it, the parts join to the
// whole, and each field is on the part the contract names.
func TestPartsStayWithinTheBudget(t *testing.T) {
	var entries []*workerv1.DirectoryListing_Entry
	for i := range 700 {
		entries = append(entries, &workerv1.DirectoryListing_Entry{
			Name: fmt.Sprintf("%04d-%s", i, strings.Repeat("é", i%120)), Kind: workerv1.DirectoryListing_KIND_FILE,
			Size: uint64(i) << 20, ModifiedUnixMs: 1_700_000_000_000 + int64(i), Git: workerv1.DirectoryListing_GitState(i % 6),
			Ignored: i%3 == 0, Sensitive: i%5 == 0, InvalidName: i%7 == 0,
		})
	}
	listing := &workerv1.DirectoryListing{
		Path: "/home/u/" + strings.Repeat("p", 300), Root: "/home/u", Parent: "/home/u/x", Truncated: true,
		Git:     &workerv1.GitInfo{RepoRoot: "/home/u/r", Branch: strings.Repeat("b", 200), Head: "abcdef0", Ahead: 3, Behind: 4, HasUpstream: true},
		Entries: entries,
	}
	data := bytes.Repeat([]byte("0123456789"), 60<<10) // 600 KiB
	content := &workerv1.FileContent{Path: "/home/u/" + strings.Repeat("f", 300), Size: 1 << 30, Truncated: true, Data: data, Sha256: strings.Repeat("e", 64)}
	id := strings.Repeat("r", maxRequestID)

	for _, budget := range []int{4 << 10, 5000, 8 << 10, 16 << 10, 33333, workerws.MaxFilesPartBytes} {
		lf := framesWithin(id, result{listing: proto.Clone(listing).(*workerv1.DirectoryListing)}, budget)
		cf := framesWithin(id, result{content: proto.Clone(content).(*workerv1.FileContent)}, budget)
		for _, f := range append(append([]*workerv1.WorkerMessage{}, lf...), cf...) {
			if n := proto.Size(f); n > budget {
				t.Fatalf("budget %d: a part is %d bytes", budget, n)
			}
			if f.GetFilesReply().GetError() != nil {
				t.Fatalf("budget %d: refused: %v", budget, f.GetFilesReply().GetError())
			}
		}
		var rs []*workerv1.FilesReply
		for _, f := range lf {
			rs = append(rs, f.GetFilesReply())
		}
		l, _, _ := checkParts(t, rs)
		if !proto.Equal(l, listing) {
			t.Fatalf("budget %d: the listing's parts do not join to the listing", budget)
		}
		rs = rs[:0]
		for _, f := range cf {
			rs = append(rs, f.GetFilesReply())
		}
		_, c, _ := checkParts(t, rs)
		if !proto.Equal(c, content) {
			t.Fatalf("budget %d: the content's parts do not join to the content", budget)
		}
		if budget == workerws.MaxFilesPartBytes && len(cf) > 14 {
			t.Fatalf("600 KiB in %d parts at the full budget", len(cf))
		}
	}
}

// Empty bodies are one part, with last.
func TestEmptyBodiesAreOnePart(t *testing.T) {
	l := frames("req_1", result{listing: &workerv1.DirectoryListing{Path: "/r", Root: "/r"}})
	c := frames("req_2", result{content: &workerv1.FileContent{Path: "/r/f", Sha256: "e3b0"}})
	if len(l) != 1 || !l[0].GetFilesReply().GetLast() || l[0].GetFilesReply().GetListing().GetPath() != "/r" {
		t.Fatalf("empty listing = %v", l)
	}
	if len(c) != 1 || !c[0].GetFilesReply().GetLast() || c[0].GetFilesReply().GetContent().GetSha256() != "e3b0" {
		t.Fatalf("empty file = %v", c)
	}
}

// A reply whose header alone cannot fit a part is refused as one error,
// never sent over the budget.
func TestOversizedHeadersAreRefused(t *testing.T) {
	huge := strings.Repeat("x", workerws.MaxFilesPartBytes)
	for name, res := range map[string]result{
		"listing path":   {listing: &workerv1.DirectoryListing{Path: huge, Entries: []*workerv1.DirectoryListing_Entry{{Name: "a"}}}},
		"listing branch": {listing: &workerv1.DirectoryListing{Path: "/r", Git: &workerv1.GitInfo{Branch: huge}}},
		"listing parts":  {listing: &workerv1.DirectoryListing{Path: huge[:30<<10], Root: huge[:30<<10]}},
		"content path":   {content: &workerv1.FileContent{Path: huge, Data: []byte("abc")}},
		"content near":   {content: &workerv1.FileContent{Path: huge[:47<<10], Data: []byte("abc")}},
		"entry name":     {listing: &workerv1.DirectoryListing{Path: "/r", Entries: []*workerv1.DirectoryListing_Entry{{Name: huge}}}},
	} {
		f := frames("req_1", res)
		if len(f) != 1 || f[0].GetFilesReply().GetError().GetCode() != workerv1.FilesError_CODE_FAILED || !f[0].GetFilesReply().GetLast() {
			t.Errorf("%s: %d frames, first %v; want one CODE_FAILED", name, len(f), f[0].GetFilesReply().GetError())
		}
		if n := proto.Size(f[0]); n > workerws.MaxFilesPartBytes {
			t.Errorf("%s: %d bytes", name, n)
		}
	}
}

// Repeated strings are cleaned too. FilesReply has none today; the
// sanitizer is generic, so it is checked on a message that has one.
func TestSanitizeCleansRepeatedStrings(t *testing.T) {
	m := &workerv1.WorkerCapabilities{Features: []string{"ok", bad}}
	sanitize(m.ProtoReflect())
	if m.GetFeatures()[0] != "ok" || m.GetFeatures()[1] != "a\uFFFDb\uFFFDc\uFFFDd" {
		t.Fatalf("features = %q", m.GetFeatures())
	}
}
