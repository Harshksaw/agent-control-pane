package e2e

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"slices"
	"strings"
	"sync"
	"testing"

	"google.golang.org/protobuf/proto"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
)

// verdict is what a frameProxy does with one message.
type verdict int

const (
	pass         verdict = iota // passed on
	hold                        // kept back until Release
	hangUpBefore                // dropped, and the link hung up
	hangUpAfter                 // passed on, then the link hung up
)

// frameProxy forwards a worker's connection to the control plane, like
// tcpProxy, but reads the WebSocket messages on the way and shows each one,
// decoded, to a hook. So a test acts at an exact point in the protocol (hold
// a reply's last part, hang up right after its first) instead of at a time.
//
// It reads RFC 6455 frames: the worker's are masked, and neither side
// compresses or fragments (coder/websocket's Conn.Write sends a message as
// one frame). Any other frame fails the test: a fragmented or text one, one
// with an RSV bit set (permessage-deflate having been negotiated), or a
// binary frame that does not decode as its message.
type frameProxy struct {
	URL string

	mu         sync.Mutex
	paused     bool
	accepted   int
	links      []*link
	fromWorker func(*workerv1.WorkerMessage) verdict
	fromCP     func(*workerv1.ControlPlaneMessage) verdict
	err        error
}

// link is one worker connection through the proxy.
type link struct {
	worker, cp net.Conn

	// mu orders writes to the control plane with a hang-up and Release.
	mu     sync.Mutex
	hungUp bool
	held   [][]byte
}

func startFrameProxy(t *testing.T, cp *controlPlane) *frameProxy {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	target := strings.TrimPrefix(cp.URL, "http://")
	p := &frameProxy{URL: "http://" + ln.Addr().String()}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			p.mu.Lock()
			paused := p.paused
			p.mu.Unlock()
			if paused {
				_ = c.Close() // the network is still down
				continue
			}
			up, err := net.Dial("tcp", target)
			if err != nil {
				_ = c.Close()
				continue
			}
			l := &link{worker: c, cp: up}
			p.mu.Lock()
			p.accepted++
			p.links = append(p.links, l)
			p.mu.Unlock()
			go p.workerToCP(l)
			go p.cpToWorker(l)
		}
	}()
	t.Cleanup(func() {
		_ = ln.Close()
		p.mu.Lock()
		defer p.mu.Unlock()
		for _, l := range p.links {
			_ = l.worker.Close()
			_ = l.cp.Close()
		}
		if p.err != nil {
			t.Errorf("frame proxy: %v", p.err)
		}
	})
	return p
}

// onWorker sets the hook for the worker's messages. Hooks run on the
// proxy's goroutines, one per direction and link, and may call Pause and
// Release.
func (p *frameProxy) onWorker(f func(*workerv1.WorkerMessage) verdict) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.fromWorker = f
}

// onControlPlane sets the hook for the control plane's messages.
func (p *frameProxy) onControlPlane(f func(*workerv1.ControlPlaneMessage) verdict) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.fromCP = f
}

// Pause refuses new connections until Resume.
func (p *frameProxy) Pause() { p.mu.Lock(); p.paused = true; p.mu.Unlock() }

// Resume accepts connections again.
func (p *frameProxy) Resume() { p.mu.Lock(); p.paused = false; p.mu.Unlock() }

// Accepted is how many connections the proxy has carried.
func (p *frameProxy) Accepted() int { p.mu.Lock(); defer p.mu.Unlock(); return p.accepted }

// Release passes on, in order, the messages a hook held back.
func (p *frameProxy) Release() {
	p.mu.Lock()
	links := slices.Clone(p.links)
	p.mu.Unlock()
	for _, l := range links {
		l.mu.Lock()
		for _, raw := range l.held {
			if !l.hungUp {
				_, _ = l.cp.Write(raw)
			}
		}
		l.held = nil
		l.mu.Unlock()
	}
}

func (p *frameProxy) fail(err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.err == nil {
		p.err = err
	}
}

// toCP writes raw to the control plane, unless the link was hung up.
func (l *link) toCP(raw []byte) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.hungUp {
		return false
	}
	_, err := l.cp.Write(raw)
	return err == nil
}

// hangUp ends the link as a dropped connection does, but in order: the
// control plane reads everything passed on so far and then the end of the
// stream (a FIN, never a reset, which could discard bytes it has not read
// yet). The worker's side is closed, so it reconnects unless paused.
func (l *link) hangUp() {
	l.mu.Lock()
	if !l.hungUp {
		l.hungUp = true
		_ = l.cp.(*net.TCPConn).CloseWrite()
	}
	l.mu.Unlock()
	_ = l.worker.Close()
}

func (p *frameProxy) workerToCP(l *link) {
	defer l.hangUp()
	r := bufio.NewReader(l.worker)
	head, err := readHead(r) // the upgrade request
	if err != nil || !l.toCP(head) {
		return
	}
	for {
		raw, payload, err := readFrame(r)
		if err != nil {
			if errors.Is(err, errUnexpectedFrame) {
				p.fail(fmt.Errorf("worker to control plane: %w", err))
			}
			return
		}
		v := pass
		p.mu.Lock()
		hook := p.fromWorker
		p.mu.Unlock()
		var msg workerv1.WorkerMessage
		if payload != nil {
			if err := proto.Unmarshal(payload, &msg); err != nil {
				p.fail(fmt.Errorf("worker to control plane: a binary frame that is not a WorkerMessage: %w", err))
			} else if hook != nil {
				v = hook(&msg)
			}
		}
		switch v {
		case hold:
			l.mu.Lock()
			l.held = append(l.held, raw)
			l.mu.Unlock()
		case hangUpBefore:
			return
		case hangUpAfter:
			l.toCP(raw)
			return
		default:
			if !l.toCP(raw) {
				return
			}
		}
	}
}

func (p *frameProxy) cpToWorker(l *link) {
	r := bufio.NewReader(l.cp)
	defer func() {
		// After a hang-up the control plane may write until it reads the
		// end of the stream. Read it all, so that closing sends no reset.
		_, _ = io.Copy(io.Discard, r)
		_ = l.cp.Close()
	}()
	defer l.hangUp()
	head, err := readHead(r)
	if err != nil {
		return
	}
	if _, err := l.worker.Write(head); err != nil {
		return
	}
	if !bytes.Contains(head[:bytes.IndexByte(head, '\n')+1], []byte(" 101 ")) {
		_, _ = io.Copy(l.worker, r) // a refusal: no frames follow
		return
	}
	for {
		raw, payload, err := readFrame(r)
		if err != nil {
			if errors.Is(err, errUnexpectedFrame) {
				p.fail(fmt.Errorf("control plane to worker: %w", err))
			}
			return
		}
		v := pass
		p.mu.Lock()
		hook := p.fromCP
		p.mu.Unlock()
		var msg workerv1.ControlPlaneMessage
		if payload != nil {
			if err := proto.Unmarshal(payload, &msg); err != nil {
				p.fail(fmt.Errorf("control plane to worker: a binary frame that is not a ControlPlaneMessage: %w", err))
			} else if hook != nil {
				v = hook(&msg)
			}
		}
		switch v {
		case hangUpBefore:
			return
		case hangUpAfter:
			_, _ = l.worker.Write(raw)
			return
		case hold:
			p.fail(errors.New("holding a control-plane message is not supported"))
			return
		default:
			if _, err := l.worker.Write(raw); err != nil {
				return
			}
		}
	}
}

// errUnexpectedFrame is a frame the proxy cannot read, unlike a connection
// that ends, which is a link going away.
var errUnexpectedFrame = errors.New("unexpected frame")

// readHead reads an HTTP head, up to and including its empty line.
func readHead(r *bufio.Reader) ([]byte, error) {
	var head []byte
	for {
		line, err := r.ReadBytes('\n')
		head = append(head, line...)
		if err != nil {
			return nil, err
		}
		if string(line) == "\r\n" {
			return head, nil
		}
		if len(head) > 64<<10 {
			return nil, fmt.Errorf("%w: an HTTP head over 64 KiB", errUnexpectedFrame)
		}
	}
}

// readFrame reads one WebSocket frame: raw as it was sent, and for a binary
// message its payload, unmasked. payload is nil for a control frame. A frame
// no one here sends is errUnexpectedFrame: one with an RSV bit set, a text or
// fragmented message, or one over 1 MiB.
func readFrame(r *bufio.Reader) (raw, payload []byte, err error) {
	var h [2]byte
	if _, err := io.ReadFull(r, h[:]); err != nil {
		return nil, nil, err
	}
	raw = append(raw, h[:]...)
	if rsv := h[0] & 0x70; rsv != 0 {
		return nil, nil, fmt.Errorf("%w: RSV bits %#02x set; no extension is negotiated", errUnexpectedFrame, rsv)
	}
	fin, op, masked := h[0]&0x80 != 0, h[0]&0x0f, h[1]&0x80 != 0
	n := uint64(h[1] & 0x7f)
	switch n {
	case 126:
		var b [2]byte
		if _, err := io.ReadFull(r, b[:]); err != nil {
			return nil, nil, err
		}
		raw, n = append(raw, b[:]...), uint64(binary.BigEndian.Uint16(b[:]))
	case 127:
		var b [8]byte
		if _, err := io.ReadFull(r, b[:]); err != nil {
			return nil, nil, err
		}
		raw, n = append(raw, b[:]...), binary.BigEndian.Uint64(b[:])
	}
	if n > 1<<20 {
		return nil, nil, fmt.Errorf("%w: %d bytes", errUnexpectedFrame, n)
	}
	var key [4]byte
	if masked {
		if _, err := io.ReadFull(r, key[:]); err != nil {
			return nil, nil, err
		}
		raw = append(raw, key[:]...)
	}
	data := make([]byte, n)
	if _, err := io.ReadFull(r, data); err != nil {
		return nil, nil, err
	}
	raw = append(raw, data...)
	if masked {
		for i := range data {
			data[i] ^= key[i%4]
		}
	}
	switch {
	case op >= 0x8: // close, ping, pong
		return raw, nil, nil
	case op != 0x2 || !fin:
		return nil, nil, fmt.Errorf("%w: opcode %#x, fin %v; only whole binary messages are expected", errUnexpectedFrame, op, fin)
	}
	return raw, data, nil
}
