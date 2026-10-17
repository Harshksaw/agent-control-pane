// Package wire records the raw NDJSON frames exchanged with an agent.
//
// The tap sits between an SDK connection and the subprocess pipes, so the
// transcript shows exactly what was on the wire, independent of how each SDK
// decodes it. Comparing the tap with an SDK's decoded struct reveals fields
// the SDK silently drops.
package wire

import (
	"bytes"
	"encoding/json"
	"io"
	"sync"
	"time"
)

// Frame is one NDJSON line.
type Frame struct {
	Seq  int             `json:"seq"`
	AtMS int64           `json:"atMs"`
	Dir  string          `json:"dir"` // "c2a" (client to agent) or "a2c"
	Raw  json.RawMessage `json:"raw"`
}

// Tap collects frames from both directions in arrival order.
type Tap struct {
	mu     sync.Mutex
	start  time.Time
	frames []Frame
	bufs   map[string]*bytes.Buffer
}

// NewTap returns an empty tap.
func NewTap() *Tap {
	return &Tap{start: time.Now(), bufs: map[string]*bytes.Buffer{}}
}

func (t *Tap) feed(dir string, p []byte) {
	t.mu.Lock()
	defer t.mu.Unlock()
	buf := t.bufs[dir]
	if buf == nil {
		buf = &bytes.Buffer{}
		t.bufs[dir] = buf
	}
	buf.Write(p)
	for {
		line, err := buf.ReadBytes('\n')
		if err != nil {
			// incomplete line: put it back
			rest := append([]byte(nil), line...)
			buf.Reset()
			buf.Write(rest)
			return
		}
		line = bytes.TrimSpace(line)
		if len(line) == 0 {
			continue
		}
		raw := json.RawMessage(append([]byte(nil), line...))
		if !json.Valid(raw) {
			b, _ := json.Marshal(string(line))
			raw = b
		}
		t.frames = append(t.frames, Frame{
			Seq:  len(t.frames) + 1,
			AtMS: time.Since(t.start).Milliseconds(),
			Dir:  dir,
			Raw:  raw,
		})
	}
}

// Frames returns a copy of all complete frames so far.
func (t *Tap) Frames() []Frame {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]Frame(nil), t.frames...)
}

// Writer wraps the agent's stdin.
func (t *Tap) Writer(w io.WriteCloser) io.WriteCloser { return &tapWriter{t: t, w: w} }

// Reader wraps the agent's stdout.
func (t *Tap) Reader(r io.ReadCloser) io.ReadCloser { return &tapReader{t: t, r: r} }

type tapWriter struct {
	t *Tap
	w io.WriteCloser
}

func (w *tapWriter) Write(p []byte) (int, error) {
	n, err := w.w.Write(p)
	if n > 0 {
		w.t.feed("c2a", p[:n])
	}
	return n, err
}

func (w *tapWriter) Close() error { return w.w.Close() }

type tapReader struct {
	t *Tap
	r io.ReadCloser
}

func (r *tapReader) Read(p []byte) (int, error) {
	n, err := r.r.Read(p)
	if n > 0 {
		r.t.feed("a2c", p[:n])
	}
	return n, err
}

func (r *tapReader) Close() error { return r.r.Close() }

// envelope is the subset of JSON-RPC needed to pair requests with responses.
type envelope struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
	Result json.RawMessage `json:"result"`
	Error  json.RawMessage `json:"error"`
}

// RequestParams returns the params of the first request with the given method
// sent in direction dir.
func RequestParams(frames []Frame, dir, method string) json.RawMessage {
	for _, f := range frames {
		var e envelope
		if f.Dir == dir && json.Unmarshal(f.Raw, &e) == nil && e.Method == method && len(e.ID) > 0 {
			return e.Params
		}
	}
	return nil
}

// ResponseTo returns the result (or error) answering the first request with
// the given method sent in direction dir.
func ResponseTo(frames []Frame, dir, method string) (result, rpcErr json.RawMessage) {
	var id json.RawMessage
	for _, f := range frames {
		var e envelope
		if json.Unmarshal(f.Raw, &e) != nil {
			continue
		}
		if id == nil {
			if f.Dir == dir && e.Method == method && len(e.ID) > 0 {
				id = e.ID
			}
			continue
		}
		if f.Dir != dir && e.Method == "" && bytes.Equal(bytes.TrimSpace(e.ID), bytes.TrimSpace(id)) {
			return e.Result, e.Error
		}
	}
	return nil, nil
}

// Methods lists "dir method" for every request or notification, in order.
func Methods(frames []Frame) []string {
	var out []string
	for _, f := range frames {
		var e envelope
		if json.Unmarshal(f.Raw, &e) != nil {
			continue
		}
		switch {
		case e.Method != "" && len(e.ID) > 0:
			out = append(out, f.Dir+" request "+e.Method)
		case e.Method != "":
			out = append(out, f.Dir+" notify "+e.Method)
		default:
			out = append(out, f.Dir+" response id="+string(e.ID))
		}
	}
	return out
}
