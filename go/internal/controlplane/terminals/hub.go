package terminals

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"sync"
	"time"

	"github.com/coder/websocket"
)

// viewerQueueBytes is how much may wait for one viewer's writer. It is a
// byte budget, not a frame count, because a snapshot arrives as a burst: with
// D-013's 50,000 lines of scrollback it is several MiB, sent in 32 KiB chunks
// by a worker on the same machine far faster than a remote tab reads them.
// The budget holds a whole snapshot with room for live output behind it; a
// viewer that falls further behind than this is not reading.
const viewerQueueBytes = 32 << 20

// viewerWriteTimeout bounds one frame's write to a browser. A viewer that
// cannot take a frame in this time is dropped.
const viewerWriteTimeout = 10 * time.Second

// ViewerSize is one viewer's terminal size, as last reported by its tab.
type ViewerSize struct {
	ViewerID   string
	Cols, Rows uint16
}

// viewer is one open browser tab on a session. Only its writer goroutine
// writes to conn.
type viewer struct {
	id, session string
	conn        *websocket.Conn
	done        chan struct{} // closed when the viewer leaves the hub
	cols, rows  uint16        // guarded by Hub.mu

	qmu    sync.Mutex
	queue  [][]byte
	queued int           // bytes in queue
	wake   chan struct{} // capacity 1: the queue has frames
}

// Hub holds each session's open browser tabs. Output is broadcast to every
// viewer of a session; a snapshot goes to exactly one viewer.
//
// Sends never block. Each viewer has its own queue and writer goroutine, and
// a viewer whose queue passes its byte budget is dropped and its socket
// closed, so a slow tab can never stall the worker connection that feeds the
// hub. The tab reconnects and gets a fresh snapshot, which is what it needs
// anyway after missing output.
type Hub struct {
	mu       sync.Mutex
	sessions map[string]map[string]*viewer // session id -> viewer id -> viewer
	viewers  map[string]*viewer            // viewer id -> viewer
}

// NewHub returns an empty Hub.
func NewHub() *Hub {
	return &Hub{sessions: make(map[string]map[string]*viewer), viewers: make(map[string]*viewer)}
}

// Add registers c as a viewer of the session with its initial size and
// starts its writer. remove takes it out of the hub; it is safe to call more
// than once. The hub never closes c except to drop a viewer that cannot keep
// up; the caller owns it otherwise.
func (h *Hub) Add(sessionID string, c *websocket.Conn, cols, rows uint16) (viewerID string, remove func()) {
	v := &viewer{
		id: newViewerID(), session: sessionID, conn: c,
		done: make(chan struct{}), wake: make(chan struct{}, 1),
		cols: cols, rows: rows,
	}
	h.mu.Lock()
	byID, ok := h.sessions[sessionID]
	if !ok {
		byID = make(map[string]*viewer)
		h.sessions[sessionID] = byID
	}
	byID[v.id] = v
	h.viewers[v.id] = v
	h.mu.Unlock()

	go h.write(v)
	return v.id, func() { h.remove(v) }
}

// write is v's only writer. It stops when v leaves the hub, or drops v when
// a write fails or times out.
func (h *Hub) write(v *viewer) {
	for {
		select {
		case <-v.done:
			return
		case <-v.wake:
		}
		for {
			f, ok := v.dequeue()
			if !ok {
				break
			}
			ctx, cancel := context.WithTimeout(context.Background(), viewerWriteTimeout)
			err := v.conn.Write(ctx, websocket.MessageBinary, f)
			cancel()
			if err != nil {
				h.remove(v)
				_ = v.conn.CloseNow()
				return
			}
		}
	}
}

// remove takes v out of the hub. Only the first call for v has an effect.
func (h *Hub) remove(v *viewer) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.viewers[v.id] != v {
		return
	}
	delete(h.viewers, v.id)
	if byID := h.sessions[v.session]; byID != nil {
		delete(byID, v.id)
		if len(byID) == 0 {
			delete(h.sessions, v.session)
		}
	}
	close(v.done)
}

// Broadcast queues frame for every viewer of the session.
func (h *Hub) Broadcast(sessionID string, frame []byte) {
	h.mu.Lock()
	var slow []*viewer
	for _, v := range h.sessions[sessionID] {
		if !v.enqueue(frame) {
			slow = append(slow, v)
		}
	}
	h.mu.Unlock()
	for _, v := range slow {
		h.drop(v)
	}
}

// SendTo queues frame for one viewer. An unknown viewer is ignored: the tab
// may have closed while the frame was on its way.
func (h *Hub) SendTo(viewerID string, frame []byte) {
	h.sendTo("", viewerID, frame)
}

// sendTo queues frame for one viewer, and only if it watches sessionID when
// sessionID is not empty. It reports whether the frame was queued.
func (h *Hub) sendTo(sessionID, viewerID string, frame []byte) bool {
	h.mu.Lock()
	v, ok := h.viewers[viewerID]
	if !ok || (sessionID != "" && v.session != sessionID) {
		h.mu.Unlock()
		return false
	}
	queued := v.enqueue(frame)
	h.mu.Unlock()
	if !queued {
		h.drop(v)
	}
	return queued
}

// Viewers returns the size of each viewer of the session, in no set order.
func (h *Hub) Viewers(sessionID string) []ViewerSize {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]ViewerSize, 0, len(h.sessions[sessionID]))
	for _, v := range h.sessions[sessionID] {
		out = append(out, ViewerSize{ViewerID: v.id, Cols: v.cols, Rows: v.rows})
	}
	return out
}

// SetSize records a viewer's latest size, used when it is re-attached.
func (h *Hub) SetSize(viewerID string, cols, rows uint16) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if v, ok := h.viewers[viewerID]; ok {
		v.cols, v.rows = cols, rows
	}
}

// drop removes a viewer that cannot keep up and closes its socket with a
// status the tab can act on. The close handshake can take a while with a
// stalled peer, so it runs on its own goroutine.
func (h *Hub) drop(v *viewer) {
	h.remove(v)
	go func() { _ = v.conn.Close(websocket.StatusTryAgainLater, "viewer too slow; reconnect") }()
}

// enqueue queues f without blocking and reports whether it fit in the
// viewer's byte budget. It is safe after the viewer has left: nothing reads
// the queue then, and it is garbage once the viewer is.
func (v *viewer) enqueue(f []byte) bool {
	v.qmu.Lock()
	if v.queued+len(f) > viewerQueueBytes {
		v.qmu.Unlock()
		return false
	}
	v.queue = append(v.queue, f)
	v.queued += len(f)
	v.qmu.Unlock()
	select {
	case v.wake <- struct{}{}:
	default: // already signalled
	}
	return true
}

// dequeue takes the oldest queued frame.
func (v *viewer) dequeue() ([]byte, bool) {
	v.qmu.Lock()
	defer v.qmu.Unlock()
	if len(v.queue) == 0 {
		return nil, false
	}
	f := v.queue[0]
	v.queue[0] = nil
	v.queue = v.queue[1:]
	v.queued -= len(f)
	return f, true
}

// newViewerID returns a random id for one browser tab. Viewers are not
// stored, so this is not an entity id; it is random rather than a counter so
// that a snapshot answering an attach sent before a control-plane restart
// can never name a different tab after it.
func newViewerID() string {
	var b [12]byte
	_, _ = rand.Read(b[:]) // crypto/rand does not fail on supported platforms
	return "view_" + hex.EncodeToString(b[:])
}
