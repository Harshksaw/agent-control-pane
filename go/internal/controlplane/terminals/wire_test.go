package terminals_test

import (
	"bytes"
	"encoding/binary"
	"flag"
	"os"
	"path/filepath"
	"testing"

	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/terminals"
)

func TestEncodeOutputRoundTrip(t *testing.T) {
	frame := terminals.EncodeOutput(1<<40, []byte("hello"))
	if frame[0] != 0x01 {
		t.Fatalf("tag = %#x, want 0x01", frame[0])
	}
	if got := binary.BigEndian.Uint64(frame[1:9]); got != 1<<40 {
		t.Fatalf("seq = %d, want %d", got, uint64(1<<40))
	}
	if string(frame[9:]) != "hello" {
		t.Fatalf("payload = %q", frame[9:])
	}
}

func TestEncodeSnapshotMarksFinal(t *testing.T) {
	if got := terminals.EncodeSnapshot([]byte("z"), false)[0]; got != 0x02 {
		t.Fatalf("non-final tag = %#x, want 0x02", got)
	}
	if got := terminals.EncodeSnapshot([]byte("z"), true)[0]; got != 0x03 {
		t.Fatalf("final tag = %#x, want 0x03", got)
	}
	if got := terminals.EncodeSnapshot([]byte("zy"), true); string(got[1:]) != "zy" {
		t.Fatalf("payload = %q, want the bytes straight after the tag", got[1:])
	}
}

func TestEncodeStatusCarriesTheJSON(t *testing.T) {
	j := []byte(`{"state":"STATE_RUNNING","lastOutputUnixMs":1}`)
	frame := terminals.EncodeStatus(j)
	if frame[0] != 0x04 || string(frame[1:]) != string(j) {
		t.Fatalf("frame = %q, want 0x04 then the JSON", frame)
	}
}

func TestDecodeClientResize(t *testing.T) {
	frame := []byte{0x02, 0x00, 0x84, 0x00, 0x2b} // 132 x 43
	m, err := terminals.DecodeClient(frame)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if m.Kind != terminals.ClientResize || m.Cols != 132 || m.Rows != 43 {
		t.Fatalf("got %+v, want resize 132x43", m)
	}
}

func TestDecodeClientInput(t *testing.T) {
	m, err := terminals.DecodeClient([]byte{0x01, 'h', 'i'})
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if m.Kind != terminals.ClientInput || string(m.Data) != "hi" {
		t.Fatalf("got %+v, want input hi", m)
	}
}

func TestEncodeOfflineIsATagAlone(t *testing.T) {
	if got := terminals.EncodeOffline(); len(got) != 1 || got[0] != 0x05 {
		t.Fatalf("offline frame = %v, want [0x05]", got)
	}
}

func TestDecodeClientRejectsShortAndUnknownFrames(t *testing.T) {
	for _, bad := range [][]byte{
		{},                                   // empty
		{0x02, 0x00},                         // short resize
		{0x02, 0x00, 0x84, 0x00, 0x2b, 0x00}, // long resize
		{0x02, 0x00, 0x00, 0x00, 0x2b},       // zero columns
		{0x02, 0x00, 0x84, 0x00, 0x00},       // zero rows
		{0x7f, 0x01},                         // unknown tag
	} {
		if _, err := terminals.DecodeClient(bad); err == nil {
			t.Fatalf("want an error for %v", bad)
		}
	}
}

var update = flag.Bool("update", false, "rewrite golden browser-frame fixtures")

// Golden browser frames, shared with the TypeScript codec
// (apps/web/lib/terminal-wire.ts): Go writes the fixtures under
// tests/contract/fixtures/terminal/v1, and the browser's tests decode the
// server frames and re-encode the client frames to the same bytes. Changing
// one is a deliberate act: run
// `go test ./internal/controlplane/terminals -run Golden -update` and review
// the diff.
var goldenFrames = []struct {
	name  string
	frame func() []byte
}{
	{"server_output.bin", func() []byte { return terminals.EncodeOutput(1<<40+7, []byte("hi\r\n\x1b[0m")) }},
	{"server_snapshot.bin", func() []byte { return terminals.EncodeSnapshot([]byte("scroll"), false) }},
	{"server_snapshot_final.bin", func() []byte { return terminals.EncodeSnapshot([]byte("back"), true) }},
	{"server_status.bin", func() []byte {
		return terminals.EncodeStatus([]byte(`{"state":"STATE_RUNNING","lastOutputUnixMs":1760184000000}`))
	}},
	{"server_offline.bin", terminals.EncodeOffline},
	{"client_input.bin", func() []byte { return append([]byte{0x01}, "ls\r\x03"...) }},
	{"client_resize.bin", func() []byte { return []byte{0x02, 0x00, 0x84, 0x00, 0x2b} }}, // 132 x 43
}

func TestGoldenBrowserFrames(t *testing.T) {
	dir := filepath.Join("..", "..", "..", "..", "tests", "contract", "fixtures", "terminal", "v1")
	for _, g := range goldenFrames {
		path := filepath.Join(dir, g.name)
		got := g.frame()
		if *update {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, got, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		want, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read fixture (run with -update to create): %v", err)
		}
		if !bytes.Equal(got, want) {
			t.Fatalf("encoding of %s changed; if intended, rerun with -update and review the diff", g.name)
		}
	}

	// The client fixtures decode to what the browser meant.
	in, err := terminals.DecodeClient(goldenFrames[5].frame())
	if err != nil || in.Kind != terminals.ClientInput || string(in.Data) != "ls\r\x03" {
		t.Fatalf("client_input decodes to %+v, %v", in, err)
	}
	rs, err := terminals.DecodeClient(goldenFrames[6].frame())
	if err != nil || rs.Kind != terminals.ClientResize || rs.Cols != 132 || rs.Rows != 43 {
		t.Fatalf("client_resize decodes to %+v, %v", rs, err)
	}
}
