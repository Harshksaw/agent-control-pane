package terminals

import (
	"encoding/binary"
	"errors"
	"fmt"
)

// The browser stream carries binary WebSocket messages, one frame each: a
// one-byte tag, then a payload. Terminal bytes travel as they are, with no
// encoding and no parsing (apps/web/lib/terminal-wire.ts mirrors this file).
//
// Control plane to browser:
//
//	0x01 output          seq (8 bytes, big-endian uint64), then the bytes
//	0x02 snapshot chunk  the bytes; more chunks follow
//	0x03 snapshot final  the bytes; the last chunk of this snapshot
//	0x04 status          UTF-8 JSON {"state": "...", "lastOutputUnixMs": n}
//	0x05 worker offline  no payload
//
// Browser to control plane:
//
//	0x01 input   the raw bytes typed, control characters included
//	0x02 resize  cols, rows (2 bytes each, big-endian uint16); 5 bytes in all
const (
	tagOutput        byte = 0x01
	tagSnapshot      byte = 0x02
	tagSnapshotFinal byte = 0x03
	tagStatus        byte = 0x04
	tagOffline       byte = 0x05

	tagInput  byte = 0x01
	tagResize byte = 0x02
)

const (
	outputHeaderLen = 1 + 8
	resizeFrameLen  = 1 + 2 + 2
)

// ErrBadClientFrame means a browser sent a frame this endpoint cannot read.
var ErrBadClientFrame = errors.New("terminals: malformed client frame")

// EncodeOutput frames one chunk of live output with its sequence number.
func EncodeOutput(seq uint64, data []byte) []byte {
	f := make([]byte, outputHeaderLen+len(data))
	f[0] = tagOutput
	binary.BigEndian.PutUint64(f[1:outputHeaderLen], seq)
	copy(f[outputHeaderLen:], data)
	return f
}

// EncodeSnapshot frames one chunk of scrollback. final marks the last chunk.
func EncodeSnapshot(data []byte, final bool) []byte {
	tag := tagSnapshot
	if final {
		tag = tagSnapshotFinal
	}
	return tagged(tag, data)
}

// EncodeStatus frames a status report already encoded as JSON.
func EncodeStatus(j []byte) []byte { return tagged(tagStatus, j) }

// EncodeOffline tells a viewer that the session's worker is not connected.
func EncodeOffline() []byte { return []byte{tagOffline} }

func tagged(tag byte, payload []byte) []byte {
	f := make([]byte, 1+len(payload))
	f[0] = tag
	copy(f[1:], payload)
	return f
}

// ClientKind says what a browser frame asks for.
type ClientKind uint8

// The kinds of frame a browser sends.
const (
	ClientInput ClientKind = iota + 1
	ClientResize
)

// ClientMsg is one decoded browser frame. Data is set for input; Cols and
// Rows for a resize.
type ClientMsg struct {
	Kind       ClientKind
	Data       []byte
	Cols, Rows uint16
}

// DecodeClient reads one browser frame. Data aliases frame. It returns an
// error wrapping ErrBadClientFrame for an empty frame, an unknown tag, or a
// resize that is not exactly five bytes or has a zero dimension.
func DecodeClient(frame []byte) (ClientMsg, error) {
	if len(frame) == 0 {
		return ClientMsg{}, fmt.Errorf("%w: empty", ErrBadClientFrame)
	}
	switch frame[0] {
	case tagInput:
		return ClientMsg{Kind: ClientInput, Data: frame[1:]}, nil
	case tagResize:
		if len(frame) != resizeFrameLen {
			return ClientMsg{}, fmt.Errorf("%w: resize is %d bytes, want %d", ErrBadClientFrame, len(frame), resizeFrameLen)
		}
		m := ClientMsg{Kind: ClientResize, Cols: binary.BigEndian.Uint16(frame[1:3]), Rows: binary.BigEndian.Uint16(frame[3:5])}
		if m.Cols == 0 || m.Rows == 0 {
			return ClientMsg{}, fmt.Errorf("%w: resize to %dx%d", ErrBadClientFrame, m.Cols, m.Rows)
		}
		return m, nil
	default:
		return ClientMsg{}, fmt.Errorf("%w: unknown tag %#x", ErrBadClientFrame, frame[0])
	}
}
