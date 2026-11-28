package api_test

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/contextslot"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/events"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/workers/gateway"
)

// The test's own name for what must never be logged or recorded.
const (
	secretDir  = "/srv/DIRMARKER"
	secretName = "NAMEMARKER.pdf"
)

// slotQuery is the query of an upload or a removal of secretName.
func slotQuery() string {
	return "directory=" + url.QueryEscape(secretDir) + "&name=" + url.QueryEscape(secretName)
}

func contextPath(id, query string) string { return "/api/v1/workers/" + id + "/context?" + query }

func sumHex(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func newContextEnv(t *testing.T, cfg contextslot.Config) (*env, string) {
	t.Helper()
	e := newEnv(t, envOptions{contextSlot: true, contextCfg: cfg})
	return e, e.signIn(t)
}

// upload posts body as an upload, as the signed-in browser does.
func (e *env) uploadFile(t *testing.T, token, id, query string, body []byte) (int, map[string]any) {
	t.Helper()
	req, err := http.NewRequest("POST", e.srv.URL+contextPath(id, query), bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	return e.do(t, req, token)
}

func (e *env) removeFile(t *testing.T, token, id, query string) (int, map[string]any) {
	t.Helper()
	req, err := http.NewRequest("DELETE", e.srv.URL+contextPath(id, query), nil)
	if err != nil {
		t.Fatal(err)
	}
	return e.do(t, req, token)
}

func (e *env) do(t *testing.T, req *http.Request, token string) (int, map[string]any) {
	t.Helper()
	req.Header.Set("Origin", e.srv.URL)
	req.AddCookie(&http.Cookie{Name: "ro_session", Value: token})
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil && !errors.Is(err, io.EOF) {
		t.Fatalf("decode: %v", err)
	}
	return resp.StatusCode, out
}

// slotWorker stands in for a connected worker. It reads the connection's queue
// and hands each request to handle, which answers through reply.
type slotWorker struct {
	e  *env
	id string
	o  *gateway.Outbound

	mu       sync.Mutex
	requests []*workerv1.ContextRequest
}

type slotHandler func(w *slotWorker, req *workerv1.ContextRequest)

func (w *slotWorker) reply(req *workerv1.ContextRequest, r *workerv1.ContextReply) {
	r.RequestId = req.GetRequestId()
	w.e.context.FromWorker(context.Background(), w.o.ID(), w.id, r)
}

func (w *slotWorker) ready(req *workerv1.ContextRequest) {
	w.reply(req, &workerv1.ContextReply{Body: &workerv1.ContextReply_Ready{Ready: &workerv1.ContextReady{}}})
}

func (w *slotWorker) ack(req *workerv1.ContextRequest, next uint32) {
	w.reply(req, &workerv1.ContextReply{Body: &workerv1.ContextReply_Ack{Ack: &workerv1.ContextAck{NextIndex: next}}})
}

func (w *slotWorker) fail(req *workerv1.ContextRequest, code workerv1.ContextError_Code, detail string) {
	w.reply(req, &workerv1.ContextReply{Body: &workerv1.ContextReply_Error{Error: &workerv1.ContextError{Code: code, Detail: detail}}})
}

func stored(size uint64, sum string) *workerv1.ContextReply {
	return &workerv1.ContextReply{Body: &workerv1.ContextReply_Stored{Stored: &workerv1.ContextStored{
		Path: secretDir + "/.ro-context/" + secretName, Name: secretName, Size: size, Sha256: sum,
	}}}
}

// goodWorker is a worker that takes everything: it counts the bytes and hashes
// them, as the real one does.
func goodWorker() slotHandler {
	hash := sha256.New()
	var size uint64
	var next uint32
	return func(w *slotWorker, req *workerv1.ContextRequest) {
		switch k := req.GetKind().(type) {
		case *workerv1.ContextRequest_Begin:
			hash.Reset()
			size, next = 0, 0
			w.ready(req)
		case *workerv1.ContextRequest_Chunk:
			hash.Write(k.Chunk.GetData())
			size += uint64(len(k.Chunk.GetData()))
			next++
			w.ack(req, next)
		case *workerv1.ContextRequest_Commit:
			w.reply(req, stored(size, hex.EncodeToString(hash.Sum(nil))))
		case *workerv1.ContextRequest_Remove:
			w.reply(req, &workerv1.ContextReply{Body: &workerv1.ContextReply_Removed{Removed: &workerv1.ContextRemoved{}}})
		}
	}
}

// startWorker connects a slot worker for the account.
func (e *env) startWorker(t *testing.T, accountID string, handle slotHandler) *slotWorker {
	t.Helper()
	return e.startWorkerQueue(t, accountID, 512, handle)
}

func (e *env) startWorkerQueue(t *testing.T, accountID string, queue int, handle slotHandler) *slotWorker {
	t.Helper()
	id := e.openWorker(t, accountID)
	o, sent := gateway.NewTestContextOutbound(queue)
	unregister := e.reg.Register(id, o)
	t.Cleanup(func() { unregister(nil) })
	w := &slotWorker{e: e, id: id, o: o}
	stop := make(chan struct{})
	done := make(chan struct{})
	t.Cleanup(func() {
		close(stop)
		<-done
	})
	go func() {
		defer close(done)
		for {
			select {
			case msg := <-sent:
				req := msg.GetContextRequest()
				w.mu.Lock()
				w.requests = append(w.requests, req)
				w.mu.Unlock()
				if handle != nil {
					handle(w, req)
				}
			case <-stop:
				return
			}
		}
	}()
	return w
}

// kinds lists the requests the worker has read: begin, chunk, commit, abort or
// remove.
func (w *slotWorker) kinds() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	out := make([]string, 0, len(w.requests))
	for _, r := range w.requests {
		switch r.GetKind().(type) {
		case *workerv1.ContextRequest_Begin:
			out = append(out, "begin")
		case *workerv1.ContextRequest_Chunk:
			out = append(out, "chunk")
		case *workerv1.ContextRequest_Commit:
			out = append(out, "commit")
		case *workerv1.ContextRequest_Abort:
			out = append(out, "abort")
		case *workerv1.ContextRequest_Remove:
			out = append(out, "remove")
		}
	}
	return out
}

func (w *slotWorker) saw(kind string) bool {
	for _, k := range w.kinds() {
		if k == kind {
			return true
		}
	}
	return false
}

func (w *slotWorker) count(kind string) int {
	n := 0
	for _, k := range w.kinds() {
		if k == kind {
			n++
		}
	}
	return n
}

func eventuallyTrue(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("never happened: %s", what)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// contextEvents are the worker's context slot events.
func (e *env) contextEvents(t *testing.T, id string) []events.Event {
	t.Helper()
	evts, err := e.st.ListEventsUnscoped(context.Background(), events.SubjectWorker, id)
	if err != nil {
		t.Fatal(err)
	}
	var out []events.Event
	for _, ev := range evts {
		if ev.Type == events.ContextFileAdded || ev.Type == events.ContextFileRemoved {
			out = append(out, ev)
		}
	}
	return out
}

func wantProblem(t *testing.T, status int, p map[string]any, wantStatus int, wantCode string) {
	t.Helper()
	if status != wantStatus || p["code"] != wantCode {
		t.Fatalf("answer = %d %v, want %d %s", status, p, wantStatus, wantCode)
	}
}

func TestWorkerSaysWhetherItTakesContextFiles(t *testing.T) {
	e := newEnv(t, envOptions{contextSlot: true})
	token := e.signIn(t)
	field := func(e *env, token, id string) (any, bool) {
		var w map[string]any
		if code := e.get(t, token, "/api/v1/workers/"+id, &w); code != http.StatusOK {
			t.Fatalf("GET worker = %d", code)
		}
		v, ok := w["context_slot"]
		return v, ok
	}
	with, plain := e.openWorker(t, e.ownerID), e.openWorker(t, e.ownerID)
	if v, ok := field(e, token, with); !ok || v != nil {
		t.Fatalf("offline: context_slot = %v (present %v), want null", v, ok)
	}
	o, _ := gateway.NewTestContextOutbound(8)
	unregister := e.reg.Register(with, o)
	t.Cleanup(func() { unregister(nil) })
	if v, _ := field(e, token, with); v != true {
		t.Fatalf("online with the feature: context_slot = %v, want true", v)
	}
	po, _ := gateway.NewTestOutbound(8)
	unregisterPlain := e.reg.Register(plain, po)
	t.Cleanup(func() { unregisterPlain(nil) })
	if v, _ := field(e, token, plain); v != false {
		t.Fatalf("online without the feature: context_slot = %v, want false", v)
	}

	without := newEnv(t, envOptions{})
	tok := without.signIn(t)
	if _, ok := field(without, tok, without.openWorker(t, without.ownerID)); ok {
		t.Fatal("context_slot present without the context slot routes")
	}
}

func TestContextRoutesAreLeftOutWithoutTheService(t *testing.T) {
	e := newEnv(t, envOptions{})
	token := e.signIn(t)
	id := e.openWorker(t, e.ownerID)
	if code, _ := e.uploadFile(t, token, id, slotQuery(), []byte("x")); code != http.StatusNotFound {
		t.Errorf("upload = %d, want 404", code)
	}
}

// countingBody counts every read of a request body.
type countingBody struct {
	mu    sync.Mutex
	reads int
}

func (b *countingBody) Read(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.reads++
	return len(p), nil
}

// Every refusal comes before any of the body is read: the handler runs here with
// no server around it, which would read some of a refused body on its own.
func TestARefusedUploadLeavesItsBodyUnread(t *testing.T) {
	e := newEnv(t, envOptions{contextSlot: true, origins: nil})
	owner := e.signIn(t)
	stranger, _ := e.addAccount(t, "other@example.com")

	withFeature := e.startWorker(t, e.ownerID, goodWorker())
	refusing := e.startWorker(t, e.ownerID, func(w *slotWorker, req *workerv1.ContextRequest) {
		if req.GetBegin() != nil {
			w.fail(req, workerv1.ContextError_CODE_SENSITIVE, "")
		}
	})
	offline := e.openWorker(t, e.ownerID)
	plain := e.openWorker(t, e.ownerID)
	po, plainSent := gateway.NewTestOutbound(8)
	unregister := e.reg.Register(plain, po)
	t.Cleanup(func() { unregister(nil) })

	const small = "100"
	for _, tc := range []struct {
		name       string
		token      string
		origin     string
		worker     string
		query      string
		length     string
		wantStatus int
		wantCode   string
	}{
		{name: "no session", worker: withFeature.id, query: slotQuery(), length: small, wantStatus: 401},
		{name: "another account's worker", token: stranger, worker: withFeature.id, query: slotQuery(), length: small, wantStatus: 404, wantCode: "not_found"},
		{name: "a worker that does not exist", token: owner, worker: "worker_00000000000000000000000000", query: slotQuery(), length: small, wantStatus: 404, wantCode: "not_found"},
		{name: "another origin", token: owner, origin: "https://evil.example", worker: withFeature.id, query: slotQuery(), length: small, wantStatus: 403},
		{name: "offline", token: owner, worker: offline, query: slotQuery(), length: small, wantStatus: 409, wantCode: "worker_offline"},
		{name: "a worker without the feature", token: owner, worker: plain, query: slotQuery(), length: small, wantStatus: 409, wantCode: "not_supported"},
		{name: "no length", token: owner, worker: withFeature.id, query: slotQuery(), wantStatus: 411, wantCode: "length_required"},
		{name: "over the limit", token: owner, worker: withFeature.id, query: slotQuery(), length: fmt.Sprint(contextslot.MaxFileBytes + 1), wantStatus: 413, wantCode: "too_large"},
		{name: "no directory", token: owner, worker: withFeature.id, query: "name=a", length: small, wantStatus: 422, wantCode: "invalid_path"},
		{name: "a relative directory", token: owner, worker: withFeature.id, query: "directory=srv&name=a", length: small, wantStatus: 422, wantCode: "invalid_path"},
		{name: "a directory past 4 KiB", token: owner, worker: withFeature.id, query: "name=a&directory=/" + strings.Repeat("a", 4096), length: small, wantStatus: 422, wantCode: "invalid_path"},
		{name: "a directory with a control character", token: owner, worker: withFeature.id, query: "name=a&directory=/srv%0a", length: small, wantStatus: 422, wantCode: "invalid_path"},
		{name: "a directory that is not UTF-8", token: owner, worker: withFeature.id, query: "name=a&directory=/srv%ff", length: small, wantStatus: 422, wantCode: "invalid_path"},
		{name: "a query Go cannot parse", token: owner, worker: withFeature.id, query: "directory=/srv;name=a", length: small, wantStatus: 422, wantCode: "invalid_path"},
		{name: "no name", token: owner, worker: withFeature.id, query: "directory=/srv", length: small, wantStatus: 422, wantCode: "invalid_name"},
		{name: "a name past 1 KiB", token: owner, worker: withFeature.id, query: "directory=/srv&name=" + strings.Repeat("a", 1025), length: small, wantStatus: 422, wantCode: "invalid_name"},
		{name: "a name with a control character", token: owner, worker: withFeature.id, query: "directory=/srv&name=a%00b", length: small, wantStatus: 422, wantCode: "invalid_name"},
		{name: "a name that is not UTF-8", token: owner, worker: withFeature.id, query: "directory=/srv&name=a%ff", length: small, wantStatus: 422, wantCode: "invalid_name"},
		{name: "the worker refuses the name", token: owner, worker: refusing.id, query: slotQuery(), length: small, wantStatus: 409, wantCode: "confirm_sensitive"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := len(withFeature.kinds())
			body := &countingBody{}
			req := httptest.NewRequest("POST", contextPath(tc.worker, tc.query), body)
			origin := tc.origin
			if origin == "" {
				origin = "http://" + req.Host
			}
			req.Header.Set("Origin", origin)
			if tc.token != "" {
				req.AddCookie(&http.Cookie{Name: "ro_session", Value: tc.token})
			}
			req.ContentLength = -1
			if tc.length != "" {
				req.Header.Set("Content-Length", tc.length)
				_, _ = fmt.Sscan(tc.length, &req.ContentLength)
			}
			rec := httptest.NewRecorder()
			e.srv.Config.Handler.ServeHTTP(rec, req)
			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d %s, want %d", rec.Code, rec.Body, tc.wantStatus)
			}
			if tc.wantCode != "" {
				var p map[string]any
				if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil || p["code"] != tc.wantCode {
					t.Fatalf("problem = %s, want code %s", rec.Body, tc.wantCode)
				}
			}
			if body.reads != 0 {
				t.Fatalf("the body was read %d times before the refusal", body.reads)
			}
			if got := len(withFeature.kinds()); got != before {
				t.Fatalf("the worker was sent %v", withFeature.kinds()[before:])
			}
		})
	}
	select {
	case m := <-plainSent:
		t.Fatalf("a worker without the feature was sent %v", m)
	default:
	}
}

// Over a real connection, a refusal does not wait for the client to send. A
// large body is left where it is, and a small one is given a moment, so that a
// client which declared little and sends nothing cannot hold the connection.
func TestARefusalDoesNotWaitForTheBody(t *testing.T) {
	e, token := newContextEnv(t, contextslot.Config{})
	offline := e.openWorker(t, e.ownerID)
	for _, tc := range []struct {
		name   string
		length int64
		within time.Duration
	}{
		{"large", 50 << 20, time.Second},
		{"small", 1 << 10, 4 * time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pr, pw := io.Pipe()
			defer func() { _ = pw.Close() }()
			req, err := http.NewRequest("POST", e.srv.URL+contextPath(offline, slotQuery()), pr)
			if err != nil {
				t.Fatal(err)
			}
			req.ContentLength = tc.length
			start := time.Now()
			code, p := e.do(t, req, token)
			wantProblem(t, code, p, http.StatusConflict, "worker_offline")
			if took := time.Since(start); took > tc.within {
				t.Fatalf("the refusal took %v, want under %v", took, tc.within)
			}
		})
	}
}

// Go's client always sends a length or chunks, so these two are written by hand.
func TestUploadWithoutALength(t *testing.T) {
	e, token := newContextEnv(t, contextslot.Config{})
	w := e.startWorker(t, e.ownerID, goodWorker())
	for _, tc := range []struct{ name, headers, body string }{
		{"no header", "", ""},
		{"chunked", "Transfer-Encoding: chunked\r\n", "1\r\nx\r\n0\r\n\r\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			conn, err := net.Dial("tcp", e.srv.Listener.Addr().String())
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = conn.Close() }()
			fmt.Fprintf(conn, "POST %s HTTP/1.1\r\nHost: %s\r\nOrigin: %s\r\nCookie: ro_session=%s\r\n%s\r\n%s",
				contextPath(w.id, slotQuery()), e.srv.Listener.Addr(), e.srv.URL, token, tc.headers, tc.body)
			_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
			resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			var p map[string]any
			_ = json.NewDecoder(resp.Body).Decode(&p)
			wantProblem(t, resp.StatusCode, p, http.StatusLengthRequired, "length_required")
		})
	}
	if w.saw("begin") {
		t.Fatalf("the worker was sent %v", w.kinds())
	}
}

func TestUploadRelaysTheFileInChunksAndRecordsIt(t *testing.T) {
	e, token := newContextEnv(t, contextslot.Config{})
	w := e.startWorker(t, e.ownerID, goodWorker())
	body := bytes.Repeat([]byte("abcdefgh"), 12*(32<<10)/8) // 12 full chunks
	body = append(body, "tail"...)

	code, out := e.uploadFile(t, token, w.id, slotQuery()+"&allow_sensitive=1", body)
	if code != http.StatusCreated {
		t.Fatalf("upload = %d %v", code, out)
	}
	want := map[string]any{
		"path": secretDir + "/.ro-context/" + secretName, "relative_path": ".ro-context/" + secretName,
		"name": secretName, "size": float64(len(body)), "sha256": sumHex(body),
	}
	for k, v := range want {
		if out[k] != v {
			t.Errorf("%s = %v, want %v", k, out[k], v)
		}
	}
	if len(out) != len(want) {
		t.Errorf("answer = %v, want only %v", out, want)
	}

	w.mu.Lock()
	reqs := append([]*workerv1.ContextRequest(nil), w.requests...)
	w.mu.Unlock()
	begin := reqs[0].GetBegin()
	if begin.GetDirectory() != secretDir || begin.GetName() != secretName || begin.GetSize() != uint64(len(body)) || !begin.GetAllowSensitive() {
		t.Fatalf("begin = %v", begin)
	}
	var joined []byte
	for i, r := range reqs[1 : len(reqs)-1] {
		c := r.GetChunk()
		if c == nil || c.GetIndex() != uint32(i) || len(c.GetData()) > 32<<10 {
			t.Fatalf("request %d = %v", i+1, r)
		}
		joined = append(joined, c.GetData()...)
	}
	if !bytes.Equal(joined, body) {
		t.Fatal("the chunks do not join into the file")
	}
	if got := reqs[len(reqs)-1].GetCommit().GetSha256(); got != sumHex(body) {
		t.Fatalf("commit = %q", got)
	}
	for _, r := range reqs {
		if r.GetRequestId() != reqs[0].GetRequestId() {
			t.Fatalf("request ids differ: %v", reqs)
		}
	}

	evts := e.contextEvents(t, w.id)
	if len(evts) != 1 || evts[0].Type != events.ContextFileAdded || evts[0].SubjectID != w.id {
		t.Fatalf("events = %v", evts)
	}
	p, err := events.NormalizePayload(evts[0].Payload)
	if err != nil {
		t.Fatal(err)
	}
	if len(p) != 2 || p["bytes"] != float64(len(body)) || p["sha256"] != sumHex(body) {
		t.Fatalf("payload = %v, want bytes and sha256 only", p)
	}
}

func TestAnUploadCanTakeTheLimitOrNothing(t *testing.T) {
	e, token := newContextEnv(t, contextslot.Config{})

	empty := e.startWorker(t, e.ownerID, goodWorker())
	code, out := e.uploadFile(t, token, empty.id, slotQuery(), nil)
	if code != http.StatusCreated || out["size"] != float64(0) || out["sha256"] != sumHex(nil) {
		t.Fatalf("an empty file = %d %v", code, out)
	}
	if got := strings.Join(empty.kinds(), " "); got != "begin commit" {
		t.Fatalf("an empty file sent %q", got)
	}

	full := e.startWorker(t, e.ownerID, goodWorker())
	req, err := http.NewRequest("POST", e.srv.URL+contextPath(full.id, slotQuery()), io.LimitReader(zeroes{}, contextslot.MaxFileBytes))
	if err != nil {
		t.Fatal(err)
	}
	req.ContentLength = contextslot.MaxFileBytes
	code, out = e.do(t, req, token)
	if code != http.StatusCreated || out["size"] != float64(contextslot.MaxFileBytes) {
		t.Fatalf("a file at the limit = %d %v", code, out)
	}
	if got := full.count("chunk"); got != contextslot.MaxFileBytes/(32<<10) {
		t.Fatalf("a file at the limit took %d chunks", got)
	}
}

type zeroes struct{}

func (zeroes) Read(p []byte) (int, error) {
	clear(p)
	return len(p), nil
}

// The window: however fast the client sends, at most 4 chunks are unacknowledged.
func TestTheWindowHoldsChunksBackUntilTheyAreAcknowledged(t *testing.T) {
	e, token := newContextEnv(t, contextslot.Config{})
	const chunks = 8
	var mu sync.Mutex
	var chunk *workerv1.ContextRequest // any chunk, for its request id
	w := e.startWorker(t, e.ownerID, func(w *slotWorker, req *workerv1.ContextRequest) {
		switch {
		case req.GetBegin() != nil:
			w.ready(req)
		case req.GetChunk() != nil:
			mu.Lock()
			chunk = req
			mu.Unlock()
		case req.GetCommit() != nil:
			w.reply(req, stored(chunks*(32<<10), req.GetCommit().GetSha256()))
		}
	})
	acknowledge := func(next uint32) {
		mu.Lock()
		req := chunk
		mu.Unlock()
		w.ack(req, next)
	}
	holdsAt := func(want int) {
		t.Helper()
		eventuallyTrue(t, fmt.Sprintf("%d chunks", want), func() bool { return w.count("chunk") == want })
		time.Sleep(50 * time.Millisecond)
		if got := w.count("chunk"); got != want {
			t.Fatalf("%d chunks sent, want it to hold at %d", got, want)
		}
		if w.saw("commit") {
			t.Fatal("a commit with chunks unacknowledged")
		}
	}
	type result struct {
		code int
		out  map[string]any
	}
	res := make(chan result, 1)
	go func() {
		code, out := e.uploadFile(t, token, w.id, slotQuery(), make([]byte, chunks*(32<<10)))
		res <- result{code, out}
	}()

	holdsAt(4)
	// One acknowledgement opens one place, and one that covers two opens two.
	acknowledge(1)
	holdsAt(5)
	acknowledge(3)
	holdsAt(7)
	acknowledge(4)
	holdsAt(8)
	// An acknowledgement that adds nothing is harmless, and all but one is not
	// enough for the commit.
	acknowledge(4)
	acknowledge(7)
	holdsAt(8)
	acknowledge(8)
	r := <-res
	if r.code != http.StatusCreated {
		t.Fatalf("upload = %d %v", r.code, r.out)
	}
}

// Each row of the spec's §4.4 that comes from the worker, refused at the begin.
func TestWorkerRefusalsAnswerTheirStatus(t *testing.T) {
	for _, tc := range []struct {
		code       workerv1.ContextError_Code
		wantStatus int
		wantCode   string
	}{
		{workerv1.ContextError_CODE_NOT_FOUND, 404, "not_found"},
		{workerv1.ContextError_CODE_OUTSIDE_ROOT, 422, "outside_root"},
		{workerv1.ContextError_CODE_NOT_A_DIRECTORY, 422, "not_a_directory"},
		{workerv1.ContextError_CODE_PERMISSION_DENIED, 403, "permission_denied"},
		{workerv1.ContextError_CODE_SENSITIVE, 409, "confirm_sensitive"},
		{workerv1.ContextError_CODE_INVALID_NAME, 422, "invalid_name"},
		{workerv1.ContextError_CODE_TOO_LARGE, 413, "too_large"},
		{workerv1.ContextError_CODE_SLOT_FULL, 409, "slot_full"},
		{workerv1.ContextError_CODE_NO_SPACE, 507, "no_space"},
		{workerv1.ContextError_CODE_BUSY, 409, "busy"},
		{workerv1.ContextError_CODE_HASH_MISMATCH, 502, "worker_error"},
		{workerv1.ContextError_CODE_FAILED, 502, "worker_error"},
		{workerv1.ContextError_CODE_UNSPECIFIED, 502, "worker_error"},
		{workerv1.ContextError_Code(99), 502, "worker_error"},
	} {
		t.Run(tc.code.String(), func(t *testing.T) {
			e, token := newContextEnv(t, contextslot.Config{})
			refuse := func(w *slotWorker, req *workerv1.ContextRequest) {
				if req.GetBegin() != nil || req.GetRemove() != nil {
					w.fail(req, tc.code, "the worker's\x00 reason")
				}
			}
			w := e.startWorker(t, e.ownerID, refuse)
			code, p := e.uploadFile(t, token, w.id, slotQuery(), []byte("hello"))
			wantProblem(t, code, p, tc.wantStatus, tc.wantCode)
			if d, _ := p["detail"].(string); !strings.HasSuffix(d, "the worker's reason") {
				t.Errorf("detail = %q, want the worker's reason without its control character", d)
			}
			// The worker's error is final: nothing follows it.
			if got := strings.Join(w.kinds(), " "); got != "begin" {
				t.Errorf("the worker was sent %q, want the begin only", got)
			}
			if evts := e.contextEvents(t, w.id); len(evts) != 0 {
				t.Errorf("events = %v", evts)
			}

			code, p = e.removeFile(t, token, w.id, slotQuery())
			wantProblem(t, code, p, tc.wantStatus, tc.wantCode)
			if evts := e.contextEvents(t, w.id); len(evts) != 0 {
				t.Errorf("events after a refused removal = %v", evts)
			}
		})
	}
}

// The worker's refusal during a commit reaches the client too, with no abort.
func TestAHashMismatchAtTheCommitFailsTheUpload(t *testing.T) {
	e, token := newContextEnv(t, contextslot.Config{})
	good := goodWorker()
	w := e.startWorker(t, e.ownerID, func(w *slotWorker, req *workerv1.ContextRequest) {
		if req.GetCommit() != nil {
			w.fail(req, workerv1.ContextError_CODE_HASH_MISMATCH, "the bytes written are not the bytes sent")
			return
		}
		good(w, req)
	})
	code, p := e.uploadFile(t, token, w.id, slotQuery(), []byte("hello"))
	wantProblem(t, code, p, http.StatusBadGateway, "worker_error")
	if w.saw("abort") {
		t.Error("an abort followed a commit")
	}
	if evts := e.contextEvents(t, w.id); len(evts) != 0 {
		t.Errorf("events = %v", evts)
	}
}

// A worker's refusal part-way ends the read that is waiting on the client, who
// may be slow: the answer does not wait for its next byte.
func TestAWorkerErrorPartWayDoesNotWaitForTheClient(t *testing.T) {
	e, token := newContextEnv(t, contextslot.Config{Stall: time.Minute})
	w := e.startWorker(t, e.ownerID, func(w *slotWorker, req *workerv1.ContextRequest) {
		switch {
		case req.GetBegin() != nil:
			w.ready(req)
		case req.GetChunk() != nil:
			w.fail(req, workerv1.ContextError_CODE_NO_SPACE, "")
		}
	})
	pr, pw := io.Pipe()
	defer func() { _ = pw.Close() }()
	go func() {
		// One whole chunk, then the client goes quiet.
		_, _ = pw.Write(make([]byte, 32<<10))
	}()
	req, err := http.NewRequest("POST", e.srv.URL+contextPath(w.id, slotQuery()), pr)
	if err != nil {
		t.Fatal(err)
	}
	req.ContentLength = 1 << 20
	start := time.Now()
	code, p := e.do(t, req, token)
	wantProblem(t, code, p, http.StatusInsufficientStorage, "no_space")
	if took := time.Since(start); took > 5*time.Second {
		t.Fatalf("the answer took %v", took)
	}
	if w.saw("abort") {
		t.Error("an abort followed the worker's own error")
	}
}

// Every send compares the connection with the upload's: the worker reconnecting
// fails the upload, and nothing more is sent as if it had not.
func TestAConnIDChangeFailsTheUpload(t *testing.T) {
	for _, tc := range []struct {
		name string
		size int
	}{
		{"before the next chunk", 3 * (32 << 10)},
		{"before the commit", 16},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, token := newContextEnv(t, contextslot.Config{})
			second, secondSent := gateway.NewTestContextOutbound(32)
			var once sync.Once
			w := e.startWorker(t, e.ownerID, func(w *slotWorker, req *workerv1.ContextRequest) {
				switch {
				case req.GetBegin() != nil:
					w.ready(req)
				case req.GetChunk() != nil:
					once.Do(func() {
						// The worker comes back. The gateway has yet to tell the
						// service that the old connection went, and might not.
						unregister := e.reg.Register(w.id, second)
						t.Cleanup(func() { unregister(nil) })
					})
					w.ack(req, req.GetChunk().GetIndex()+1)
				}
			})
			code, p := e.uploadFile(t, token, w.id, slotQuery(), make([]byte, tc.size))
			wantProblem(t, code, p, http.StatusConflict, "worker_offline")
			if w.saw("commit") || w.saw("abort") {
				t.Errorf("the old connection was sent %v", w.kinds())
			}
		drain:
			for {
				select {
				case m := <-secondSent:
					if m.GetContextRequest().GetAbort() != nil {
						t.Errorf("the new connection was sent an abort")
					}
				default:
					break drain
				}
			}
			if evts := e.contextEvents(t, w.id); len(evts) != 0 {
				t.Errorf("events = %v", evts)
			}
		})
	}
}

func TestTheConnectionGoingFailsTheUpload(t *testing.T) {
	t.Run("before the commit", func(t *testing.T) {
		e, token := newContextEnv(t, contextslot.Config{})
		w := e.startWorker(t, e.ownerID, func(w *slotWorker, req *workerv1.ContextRequest) {
			if req.GetBegin() != nil {
				e.context.ConnGone(context.Background(), w.o.ID())
			}
		})
		code, p := e.uploadFile(t, token, w.id, slotQuery(), []byte("hello"))
		wantProblem(t, code, p, http.StatusConflict, "worker_offline")
		if d, _ := p["detail"].(string); strings.Contains(d, "may have been stored") {
			t.Errorf("detail = %q; nothing was committed", d)
		}
	})
	t.Run("after the commit the file may be there", func(t *testing.T) {
		e, token := newContextEnv(t, contextslot.Config{})
		good := goodWorker()
		w := e.startWorker(t, e.ownerID, func(w *slotWorker, req *workerv1.ContextRequest) {
			if req.GetCommit() != nil {
				e.context.ConnGone(context.Background(), w.o.ID())
				return
			}
			good(w, req)
		})
		code, p := e.uploadFile(t, token, w.id, slotQuery(), []byte("hello"))
		wantProblem(t, code, p, http.StatusGatewayTimeout, "worker_timeout")
		if d, _ := p["detail"].(string); !strings.Contains(d, "may have been stored") {
			t.Errorf("detail = %q", d)
		}
		if w.saw("abort") {
			t.Error("an abort followed a commit")
		}
	})
}

// A timeout after a commit is a 504 that says the file may be there. No abort
// follows it, and no event claims what nobody knows.
func TestATimeoutAfterTheCommit(t *testing.T) {
	e, token := newContextEnv(t, contextslot.Config{Stall: 100 * time.Millisecond})
	good := goodWorker()
	var mu sync.Mutex
	silent := true
	var commit *workerv1.ContextRequest
	w := e.startWorker(t, e.ownerID, func(w *slotWorker, req *workerv1.ContextRequest) {
		mu.Lock()
		quiet := silent
		if req.GetCommit() != nil && quiet {
			commit = req
		}
		mu.Unlock()
		if req.GetCommit() != nil && quiet {
			return
		}
		good(w, req)
	})
	code, p := e.uploadFile(t, token, w.id, slotQuery(), []byte("hello"))
	wantProblem(t, code, p, http.StatusGatewayTimeout, "worker_timeout")
	if d, _ := p["detail"].(string); !strings.Contains(d, "may have been stored") {
		t.Errorf("detail = %q, want it to say the file may have been stored", d)
	}
	if w.saw("abort") {
		t.Error("an abort followed a commit")
	}
	if evts := e.contextEvents(t, w.id); len(evts) != 0 {
		t.Errorf("events = %v", evts)
	}
	// Its answer coming late is dropped, and the worker's place is free again.
	mu.Lock()
	late := commit
	silent = false
	mu.Unlock()
	w.reply(late, stored(5, sumHex([]byte("hello"))))
	if evts := e.contextEvents(t, w.id); len(evts) != 0 {
		t.Errorf("events after the late answer = %v", evts)
	}
	if code, out := e.uploadFile(t, token, w.id, slotQuery(), []byte("hello")); code != http.StatusCreated {
		t.Errorf("the next upload = %d %v", code, out)
	}
}

// A commit is final: a client that goes away after it neither aborts the upload
// nor loses the file's ledger event.
func TestAClientGoingAwayAfterTheCommit(t *testing.T) {
	e, token := newContextEnv(t, contextslot.Config{})
	committed := make(chan *workerv1.ContextRequest, 1)
	var chunks uint32
	w := e.startWorker(t, e.ownerID, func(w *slotWorker, req *workerv1.ContextRequest) {
		switch {
		case req.GetBegin() != nil:
			w.ready(req)
		case req.GetChunk() != nil:
			chunks++
			w.ack(req, chunks)
		case req.GetCommit() != nil:
			committed <- req
		}
	})
	body := []byte("hello")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "POST", e.srv.URL+contextPath(w.id, slotQuery()), bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Origin", e.srv.URL)
	req.AddCookie(&http.Cookie{Name: "ro_session", Value: token})
	gone := make(chan error, 1)
	go func() {
		resp, err := http.DefaultClient.Do(req)
		if err == nil {
			resp.Body.Close()
		}
		gone <- err
	}()
	var commit *workerv1.ContextRequest
	select {
	case commit = <-committed:
	case <-time.After(5 * time.Second):
		t.Fatal("no commit")
	}
	cancel()
	<-gone
	// Long enough for the server to see the connection close.
	time.Sleep(50 * time.Millisecond)
	w.reply(commit, stored(uint64(len(body)), sumHex(body)))
	eventuallyTrue(t, "the ledger event", func() bool { return len(e.contextEvents(t, w.id)) == 1 })
	if w.saw("abort") {
		t.Error("an abort followed a commit")
	}
}

// A client that goes away before the commit aborts the upload.
func TestAClientGoingAwayPartWayAbortsTheUpload(t *testing.T) {
	e, token := newContextEnv(t, contextslot.Config{})
	var chunks uint32
	var mu sync.Mutex
	w := e.startWorker(t, e.ownerID, func(w *slotWorker, req *workerv1.ContextRequest) {
		switch {
		case req.GetBegin() != nil:
			w.ready(req)
		case req.GetChunk() != nil:
			mu.Lock()
			chunks++
			n := chunks
			mu.Unlock()
			w.ack(req, n)
		}
	})
	pr, pw := io.Pipe()
	req, err := http.NewRequest("POST", e.srv.URL+contextPath(w.id, slotQuery()), pr)
	if err != nil {
		t.Fatal(err)
	}
	req.ContentLength = 10 << 20
	req.Header.Set("Origin", e.srv.URL)
	req.AddCookie(&http.Cookie{Name: "ro_session", Value: token})
	done := make(chan struct{})
	go func() {
		defer close(done)
		resp, err := http.DefaultClient.Do(req)
		if err == nil {
			resp.Body.Close()
		}
	}()
	if _, err := pw.Write(make([]byte, 64<<10)); err != nil {
		t.Fatal(err)
	}
	eventuallyTrue(t, "a chunk", func() bool { return w.count("chunk") >= 1 })
	_ = pw.CloseWithError(errors.New("the browser went away"))
	<-done
	eventuallyTrue(t, "the abort", func() bool { return w.saw("abort") })
	if w.saw("commit") {
		t.Error("a commit for a file the client did not finish")
	}
	if evts := e.contextEvents(t, w.id); len(evts) != 0 {
		t.Errorf("events = %v", evts)
	}
}

// A client that sends less than it declared, then waits, is told: an empty 200
// would read as success.
func TestABodyShorterThanDeclaredIsAnError(t *testing.T) {
	e, token := newContextEnv(t, contextslot.Config{})
	w := e.startWorker(t, e.ownerID, goodWorker())
	conn, err := net.Dial("tcp", e.srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	fmt.Fprintf(conn, "POST %s HTTP/1.1\r\nHost: %s\r\nOrigin: %s\r\nCookie: ro_session=%s\r\nContent-Length: 100\r\n\r\nshort",
		contextPath(w.id, slotQuery()), e.srv.Listener.Addr(), e.srv.URL, token)
	_ = conn.(*net.TCPConn).CloseWrite()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var p map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&p)
	wantProblem(t, resp.StatusCode, p, http.StatusBadRequest, "incomplete_body")
	// The abort goes to the worker beside the answer, not before it.
	eventuallyTrue(t, "the abort", func() bool { return w.saw("abort") })
	if w.saw("commit") {
		t.Errorf("the worker was sent %v", w.kinds())
	}
}

func TestNoProgressEndsTheUpload(t *testing.T) {
	const stall = 150 * time.Millisecond
	cfg := contextslot.Config{Stall: stall}
	t.Run("no ready from the worker", func(t *testing.T) {
		e, token := newContextEnv(t, cfg)
		w := e.startWorker(t, e.ownerID, nil)
		code, p := e.uploadFile(t, token, w.id, slotQuery(), []byte("hello"))
		wantProblem(t, code, p, http.StatusGatewayTimeout, "worker_timeout")
		eventuallyTrue(t, "the abort", func() bool { return w.saw("abort") })
		if d, _ := p["detail"].(string); strings.Contains(d, "may have been stored") {
			t.Errorf("detail = %q; nothing was committed", d)
		}
	})
	t.Run("no acknowledgement from the worker", func(t *testing.T) {
		e, token := newContextEnv(t, cfg)
		w := e.startWorker(t, e.ownerID, func(w *slotWorker, req *workerv1.ContextRequest) {
			if req.GetBegin() != nil {
				w.ready(req)
			}
		})
		code, p := e.uploadFile(t, token, w.id, slotQuery(), make([]byte, 10*(32<<10)))
		wantProblem(t, code, p, http.StatusGatewayTimeout, "worker_timeout")
		eventuallyTrue(t, "the abort", func() bool { return w.saw("abort") })
		if got := w.count("chunk"); got != 4 {
			t.Errorf("%d chunks sent, want the window of 4", got)
		}
	})
	t.Run("no bytes from the client", func(t *testing.T) {
		e, token := newContextEnv(t, cfg)
		w := e.startWorker(t, e.ownerID, goodWorker())
		pr, pw := io.Pipe()
		defer func() { _ = pw.Close() }()
		go func() { _, _ = pw.Write([]byte("a little")) }()
		req, err := http.NewRequest("POST", e.srv.URL+contextPath(w.id, slotQuery()), pr)
		if err != nil {
			t.Fatal(err)
		}
		req.ContentLength = 1 << 20
		code, p := e.do(t, req, token)
		wantProblem(t, code, p, http.StatusGatewayTimeout, "worker_timeout")
		eventuallyTrue(t, "the abort", func() bool { return w.saw("abort") })
	})
	t.Run("progress keeps it going past the stall", func(t *testing.T) {
		// A longer window of its own, with a third of it per pause: a loaded
		// machine (CI beside other tests) adds tens of milliseconds to each,
		// which 2/3 of 150 ms did not leave room for. A pause on every chunk
		// keeps the last wait (for the window's acks) at four pauses, more
		// than one window: without the stall's reset on progress it ends in
		// 504, so only that reset can explain a 201.
		const stall = time.Second
		e, token := newContextEnv(t, contextslot.Config{Stall: stall})
		good := goodWorker()
		w := e.startWorker(t, e.ownerID, func(w *slotWorker, req *workerv1.ContextRequest) {
			if req.GetChunk() != nil {
				time.Sleep(stall / 3)
			}
			good(w, req)
		})
		start := time.Now()
		code, p := e.uploadFile(t, token, w.id, slotQuery(), make([]byte, 8*(32<<10)))
		if code != http.StatusCreated {
			t.Fatalf("upload = %d %v", code, p)
		}
		if took := time.Since(start); took < stall {
			t.Fatalf("the upload took %v; it does not show progress past a stall of %v", took, stall)
		}
	})
}

// 10 minutes overall, however steadily the client trickles.
func TestTheOverallLimitEndsAnUploadStillMakingProgress(t *testing.T) {
	e, token := newContextEnv(t, contextslot.Config{Stall: time.Minute, Overall: 200 * time.Millisecond})
	w := e.startWorker(t, e.ownerID, goodWorker())
	pr, pw := io.Pipe()
	defer func() { _ = pw.Close() }()
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		for {
			select {
			case <-stop:
				return
			case <-time.After(10 * time.Millisecond):
				if _, err := pw.Write([]byte("x")); err != nil {
					return
				}
			}
		}
	}()
	req, err := http.NewRequest("POST", e.srv.URL+contextPath(w.id, slotQuery()), pr)
	if err != nil {
		t.Fatal(err)
	}
	req.ContentLength = 1 << 20
	start := time.Now()
	code, p := e.do(t, req, token)
	wantProblem(t, code, p, http.StatusGatewayTimeout, "worker_timeout")
	if took := time.Since(start); took > 5*time.Second {
		t.Fatalf("the limit took %v", took)
	}
	eventuallyTrue(t, "the abort", func() bool { return w.saw("abort") })
}

// A chunk refused by a full queue waits a while, then gives way: terminal input
// shares this queue.
func TestAFullQueueFailsTheUploadAsBusy(t *testing.T) {
	e, token := newContextEnv(t, contextslot.Config{QueueWait: 100 * time.Millisecond})
	id := e.openWorker(t, e.ownerID)
	o, sent := gateway.NewTestContextOutbound(1)
	unregister := e.reg.Register(id, o)
	t.Cleanup(func() { unregister(nil) })
	go func() {
		// Take the begin, answer it, and leave the first chunk in the queue,
		// which is then full.
		msg := <-sent
		e.context.FromWorker(context.Background(), o.ID(), id, &workerv1.ContextReply{
			RequestId: msg.GetContextRequest().GetRequestId(), Body: &workerv1.ContextReply_Ready{Ready: &workerv1.ContextReady{}},
		})
	}()
	start := time.Now()
	code, p := e.uploadFile(t, token, id, slotQuery(), make([]byte, 3*(32<<10)))
	wantProblem(t, code, p, http.StatusConflict, "busy")
	if took := time.Since(start); took < 100*time.Millisecond {
		t.Fatalf("gave up after %v, before the wait", took)
	}
}

// holdingWorker takes the begin and says nothing until released, which fails the
// upload.
func (e *env) holdingWorker(t *testing.T, accountID string, release <-chan struct{}) *slotWorker {
	t.Helper()
	return e.startWorker(t, accountID, func(w *slotWorker, req *workerv1.ContextRequest) {
		if req.GetBegin() == nil {
			return
		}
		go func() {
			<-release
			w.fail(req, workerv1.ContextError_CODE_FAILED, "")
		}()
	})
}

func TestUploadLimits(t *testing.T) {
	e, owner := newContextEnv(t, contextslot.Config{})
	second, secondID := e.addAccount(t, "second@example.com")
	third, thirdID := e.addAccount(t, "third@example.com")
	release := make(chan struct{})
	var wg sync.WaitGroup
	// Whatever a test's failure leaves running ends with the test.
	var once sync.Once
	stop := func() { once.Do(func() { close(release) }) }
	t.Cleanup(wg.Wait)
	t.Cleanup(stop)
	hold := func(token string, w *slotWorker) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			e.uploadFile(t, token, w.id, slotQuery(), []byte("hello"))
		}()
		eventuallyTrue(t, "the upload begins", func() bool { return w.saw("begin") })
	}

	first := e.holdingWorker(t, e.ownerID, release)
	hold(owner, first)

	// One per worker, and the worker hears nothing of a second.
	code, p := e.uploadFile(t, owner, first.id, slotQuery(), []byte("hello"))
	wantProblem(t, code, p, http.StatusConflict, "busy")
	if got := first.count("begin"); got != 1 {
		t.Fatalf("%d begins reached the worker", got)
	}
	// Refused like the others, before any of the body is read.
	body := &countingBody{}
	req := httptest.NewRequest("POST", contextPath(first.id, slotQuery()), body)
	req.Header.Set("Origin", "http://"+req.Host)
	req.Header.Set("Content-Length", "100")
	req.ContentLength = 100
	req.AddCookie(&http.Cookie{Name: "ro_session", Value: owner})
	rec := httptest.NewRecorder()
	e.srv.Config.Handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict || body.reads != 0 {
		t.Fatalf("a busy worker = %d, its body read %d times", rec.Code, body.reads)
	}

	// An account's share of the 8: half.
	for range contextslot.MaxUploadsPerAccount - 1 {
		hold(owner, e.holdingWorker(t, e.ownerID, release))
	}
	spare := e.holdingWorker(t, e.ownerID, release)
	code, p = e.uploadFile(t, owner, spare.id, slotQuery(), []byte("hello"))
	wantProblem(t, code, p, http.StatusConflict, "busy")
	if spare.saw("begin") {
		t.Fatal("past its share, an account's upload reached the worker")
	}

	// So another account still finds room, up to 8 in all.
	for range contextslot.MaxUploadsPerAccount {
		hold(second, e.holdingWorker(t, secondID, release))
	}
	late := e.holdingWorker(t, thirdID, release)
	code, p = e.uploadFile(t, third, late.id, slotQuery(), []byte("hello"))
	wantProblem(t, code, p, http.StatusConflict, "busy")
	if late.saw("begin") {
		t.Fatal("past the limit, an upload reached the worker")
	}

	// When they end, the places are free again.
	stop()
	wg.Wait()
	done := e.startWorker(t, thirdID, goodWorker())
	if code, out := e.uploadFile(t, third, done.id, slotQuery(), []byte("hello")); code != http.StatusCreated {
		t.Fatalf("after the others ended: %d %v", code, out)
	}
}

// Whatever a worker sends that makes no sense fails the upload, as 502, and no
// event is recorded for it.
func TestAMalformedReplyFailsTheUpload(t *testing.T) {
	body := []byte("hello")
	sum := sumHex(body)
	storedAs := func(path, name string, size uint64, sha string) *workerv1.ContextReply {
		return &workerv1.ContextReply{Body: &workerv1.ContextReply_Stored{Stored: &workerv1.ContextStored{Path: path, Name: name, Size: size, Sha256: sha}}}
	}
	atBegin := func(r *workerv1.ContextReply) slotHandler {
		return func(w *slotWorker, req *workerv1.ContextRequest) {
			if req.GetBegin() != nil {
				w.reply(req, r)
			}
		}
	}
	atCommit := func(r *workerv1.ContextReply) slotHandler {
		good := goodWorker()
		return func(w *slotWorker, req *workerv1.ContextRequest) {
			if req.GetCommit() != nil {
				w.reply(req, r)
				return
			}
			good(w, req)
		}
	}
	for _, tc := range []struct {
		name   string
		handle slotHandler
	}{
		{"no body at all", atBegin(&workerv1.ContextReply{})},
		{"stored before the commit", atBegin(stored(5, sum))},
		{"removed for an upload", atBegin(&workerv1.ContextReply{Body: &workerv1.ContextReply_Removed{Removed: &workerv1.ContextRemoved{}}})},
		{"an acknowledgement before ready", atBegin(&workerv1.ContextReply{Body: &workerv1.ContextReply_Ack{Ack: &workerv1.ContextAck{}}})},
		{"ready twice", func(w *slotWorker, req *workerv1.ContextRequest) {
			if req.GetBegin() != nil {
				w.ready(req)
				w.ready(req)
			}
		}},
		{"an acknowledgement of chunks not sent", func(w *slotWorker, req *workerv1.ContextRequest) {
			if req.GetBegin() != nil {
				w.ready(req)
				// The body is one chunk, so 2 is past anything ever sent.
				// An ack of 1 raced the first chunk: once chunk 0 was
				// out, it was valid and the upload stalled (504).
				w.ack(req, 2)
			}
		}},
		{"an acknowledgement going back", func(w *slotWorker, req *workerv1.ContextRequest) {
			switch {
			case req.GetBegin() != nil:
				w.ready(req)
			case req.GetChunk() != nil:
				w.ack(req, 1)
				w.reply(req, &workerv1.ContextReply{Body: &workerv1.ContextReply_Ack{Ack: &workerv1.ContextAck{NextIndex: 0}}})
			}
		}},
		{"stored with another size", atCommit(storedAs("/srv/a.pdf", "a.pdf", 6, sum))},
		{"stored with another checksum", atCommit(storedAs("/srv/a.pdf", "a.pdf", 5, sumHex([]byte("other"))))},
		{"stored with no name", atCommit(storedAs("/srv/a.pdf", "", 5, sum))},
		{"stored with a path for a name", atCommit(storedAs("/srv/../x", "../x", 5, sum))},
		{"stored with a backslash in its name", atCommit(storedAs(`/srv/a\b`, `a\b`, 5, sum))},
		{"stored as ..", atCommit(storedAs("/srv/..", "..", 5, sum))},
		{"stored with a control character", atCommit(storedAs("/srv/a\x1bb", "a\x1bb", 5, sum))},
		{"stored at another path", atCommit(storedAs("/srv/other", "a.pdf", 5, sum))},
		{"stored with a shell in its name", atCommit(storedAs(`/srv/.ro-context/a"; rm -rf ~; ".pdf`, `a"; rm -rf ~; ".pdf`, 5, sum))},
		{"stored with a leading dot", atCommit(storedAs("/srv/.ro-context/.env", ".env", 5, sum))},
		{"stored outside a slot", atCommit(storedAs("/etc/passwd", "passwd", 5, sum))},
		{"stored under a longer name", atCommit(storedAs("/srv/.ro-context/evila.pdf", "a.pdf", 5, sum))},
		{"stored at a relative path", atCommit(storedAs(".ro-context/a.pdf", "a.pdf", 5, sum))},
		{"stored at a path that is not clean", atCommit(storedAs("/srv/x/../.ro-context/a.pdf", "a.pdf", 5, sum))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, token := newContextEnv(t, contextslot.Config{Stall: 5 * time.Second})
			w := e.startWorker(t, e.ownerID, tc.handle)
			code, p := e.uploadFile(t, token, w.id, slotQuery(), body)
			wantProblem(t, code, p, http.StatusBadGateway, "worker_error")
			if evts := e.contextEvents(t, w.id); len(evts) != 0 {
				t.Errorf("events = %v", evts)
			}
		})
	}
}

// Replies are matched by connection, worker and request id; any other is dropped
// and the upload goes on.
func TestRepliesFromElsewhereAreDropped(t *testing.T) {
	e, token := newContextEnv(t, contextslot.Config{})
	other, _ := gateway.NewTestContextOutbound(1)
	good := goodWorker()
	w := e.startWorker(t, e.ownerID, func(w *slotWorker, req *workerv1.ContextRequest) {
		bad := stored(1, "nonsense")
		bad.RequestId = req.GetRequestId()
		e.context.FromWorker(context.Background(), other.ID(), w.id, bad)
		e.context.FromWorker(context.Background(), w.o.ID(), "worker_someoneelse", bad)
		wrong := stored(1, "nonsense")
		wrong.RequestId = "creq_unknown"
		e.context.FromWorker(context.Background(), w.o.ID(), w.id, wrong)
		good(w, req)
	})
	if code, out := e.uploadFile(t, token, w.id, slotQuery(), []byte("hello")); code != http.StatusCreated {
		t.Fatalf("upload = %d %v", code, out)
	}
}

func TestRemoveRelaysAndRecordsNothingOfTheName(t *testing.T) {
	e, token := newContextEnv(t, contextslot.Config{})
	w := e.startWorker(t, e.ownerID, goodWorker())
	code, out := e.removeFile(t, token, w.id, slotQuery())
	if code != http.StatusNoContent {
		t.Fatalf("remove = %d %v", code, out)
	}
	w.mu.Lock()
	r := w.requests[0].GetRemove()
	w.mu.Unlock()
	if r.GetDirectory() != secretDir || r.GetName() != secretName {
		t.Fatalf("the worker was sent %v", r)
	}
	evts := e.contextEvents(t, w.id)
	if len(evts) != 1 || evts[0].Type != events.ContextFileRemoved || evts[0].SubjectID != w.id || len(evts[0].Payload) != 0 {
		t.Fatalf("events = %v, want context.file_removed with an empty payload", evts)
	}
}

func TestRemoveIsRefusedBeforeItIsSent(t *testing.T) {
	e, token := newContextEnv(t, contextslot.Config{})
	stranger, _ := e.addAccount(t, "other@example.com")
	w := e.startWorker(t, e.ownerID, goodWorker())
	offline := e.openWorker(t, e.ownerID)
	plain := e.openWorker(t, e.ownerID)
	po, _ := gateway.NewTestOutbound(8)
	unregister := e.reg.Register(plain, po)
	t.Cleanup(func() { unregister(nil) })

	code, p := e.removeFile(t, stranger, w.id, slotQuery())
	wantProblem(t, code, p, http.StatusNotFound, "not_found")
	code, p = e.removeFile(t, token, offline, slotQuery())
	wantProblem(t, code, p, http.StatusConflict, "worker_offline")
	code, p = e.removeFile(t, token, plain, slotQuery())
	wantProblem(t, code, p, http.StatusConflict, "not_supported")
	code, p = e.removeFile(t, token, w.id, "directory=relative&name=a")
	wantProblem(t, code, p, http.StatusUnprocessableEntity, "invalid_path")
	code, p = e.removeFile(t, token, w.id, "directory=/srv&name=")
	wantProblem(t, code, p, http.StatusUnprocessableEntity, "invalid_name")
	if w.saw("remove") {
		t.Fatalf("the worker was sent %v", w.kinds())
	}
	if code := send(t, http.DefaultClient, "DELETE", e.srv.URL+contextPath(w.id, slotQuery()), "", nil, nil, "Cookie", "ro_session="+token).StatusCode; code != http.StatusForbidden {
		t.Errorf("no origin = %d, want 403", code)
	}
}

func TestRemovalsPerWorkerAreBounded(t *testing.T) {
	e, token := newContextEnv(t, contextslot.Config{})
	release := make(chan struct{})
	var wg sync.WaitGroup
	w := e.startWorker(t, e.ownerID, func(w *slotWorker, req *workerv1.ContextRequest) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-release
			w.reply(req, &workerv1.ContextReply{Body: &workerv1.ContextReply_Removed{Removed: &workerv1.ContextRemoved{}}})
		}()
	})
	var clients sync.WaitGroup
	for range contextslot.MaxRemovals {
		clients.Add(1)
		go func() {
			defer clients.Done()
			e.removeFile(t, token, w.id, slotQuery())
		}()
	}
	eventuallyTrue(t, "the removals in flight", func() bool { return w.count("remove") == contextslot.MaxRemovals })
	code, p := e.removeFile(t, token, w.id, slotQuery())
	wantProblem(t, code, p, http.StatusConflict, "busy")
	close(release)
	clients.Wait()
	wg.Wait()
	// One upload at a time does not keep a removal out, nor these an upload.
	if evts := e.contextEvents(t, w.id); len(evts) != contextslot.MaxRemovals {
		t.Fatalf("%d events", len(evts))
	}
}

// Places come back when calls end: one after another, more of them than any limit
// allows at once, all go through.
func TestFinishedCallsGiveTheirPlacesBack(t *testing.T) {
	e, token := newContextEnv(t, contextslot.Config{})
	w := e.startWorker(t, e.ownerID, goodWorker())
	for i := range contextslot.MaxUploads + 1 {
		if code, out := e.uploadFile(t, token, w.id, slotQuery(), []byte("hello")); code != http.StatusCreated {
			t.Fatalf("upload %d = %d %v", i, code, out)
		}
	}
	for i := range contextslot.MaxRemovals + 1 {
		if code, out := e.removeFile(t, token, w.id, slotQuery()); code != http.StatusNoContent {
			t.Fatalf("removal %d = %d %v", i, code, out)
		}
	}
}

// A removal already sent, then a lost connection: it may have been carried out,
// so the answer is a time-out, not "offline", which reads as nothing happened.
func TestTheConnectionGoingDuringARemovalIsATimeout(t *testing.T) {
	e, token := newContextEnv(t, contextslot.Config{})
	w := e.startWorker(t, e.ownerID, func(w *slotWorker, req *workerv1.ContextRequest) {
		if req.GetRemove() != nil {
			e.context.ConnGone(context.Background(), w.o.ID())
		}
	})
	code, p := e.removeFile(t, token, w.id, slotQuery())
	wantProblem(t, code, p, http.StatusGatewayTimeout, "worker_timeout")
	if d, _ := p["detail"].(string); !strings.Contains(d, "may already be gone") {
		t.Errorf("detail = %q", d)
	}
}

// A client that leaves does not cost a removal its answer or its ledger event: the
// worker has done it (spec §4.4).
func TestAClientGoingAwayDuringARemovalStillRecordsIt(t *testing.T) {
	var live atomic.Int32
	e := newEnv(t, envOptions{contextSlot: true, contextRecordSaw: func(ctx context.Context) {
		if ctx.Err() == nil {
			live.Add(1)
		}
	}})
	token := e.signIn(t)
	got := make(chan *workerv1.ContextRequest, 1)
	w := e.startWorker(t, e.ownerID, func(_ *slotWorker, req *workerv1.ContextRequest) {
		if req.GetRemove() != nil {
			got <- req
		}
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "DELETE", e.srv.URL+contextPath(w.id, slotQuery()), nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Origin", e.srv.URL)
	req.AddCookie(&http.Cookie{Name: "ro_session", Value: token})
	gone := make(chan struct{})
	go func() {
		defer close(gone)
		if resp, err := http.DefaultClient.Do(req); err == nil {
			_ = resp.Body.Close()
		}
	}()
	var sent *workerv1.ContextRequest
	select {
	case sent = <-got:
	case <-time.After(5 * time.Second):
		t.Fatal("no removal reached the worker")
	}
	cancel()
	<-gone
	// Long enough for the server to see the connection close.
	time.Sleep(50 * time.Millisecond)
	w.reply(sent, &workerv1.ContextReply{Body: &workerv1.ContextReply_Removed{Removed: &workerv1.ContextRemoved{}}})
	eventuallyTrue(t, "the ledger event", func() bool { return len(e.contextEvents(t, w.id)) == 1 })
	if live.Load() != 1 {
		t.Fatalf("%d events written with a live context, want 1", live.Load())
	}
}

// The file is on the worker's disk whether or not the ledger took it. Telling
// the owner it failed would make them add it again.
func TestALedgerFailureDoesNotFailAStoredFile(t *testing.T) {
	var logs lockedBuffer
	e := newEnv(t, envOptions{contextSlot: true, contextRecordErr: errors.New("the ledger is down"), logTo: &logs})
	token := e.signIn(t)
	w := e.startWorker(t, e.ownerID, goodWorker())
	if code, out := e.uploadFile(t, token, w.id, slotQuery(), []byte("hello")); code != http.StatusCreated {
		t.Fatalf("upload = %d %v", code, out)
	}
	if code, out := e.removeFile(t, token, w.id, slotQuery()); code != http.StatusNoContent {
		t.Fatalf("remove = %d %v", code, out)
	}
	if got := strings.Count(logs.String(), "record a context slot event"); got != 2 {
		t.Errorf("logged %d failures to record, want 2:\n%s", got, logs.String())
	}
}

type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// Across success, refusal, timeout and a dropped reply, down to debug, neither a
// name nor a folder reaches a log or an event. The worker's own detail may name
// the file: it is relayed to the owner, and goes nowhere else.
func TestNoNameInAnyLogOrEvent(t *testing.T) {
	var logs lockedBuffer
	e := newEnv(t, envOptions{contextSlot: true, logTo: &logs, contextCfg: contextslot.Config{Stall: 100 * time.Millisecond}})
	token := e.signIn(t)
	markers := []string{"DIRMARKER", "NAMEMARKER"}

	good := e.startWorker(t, e.ownerID, goodWorker())
	if code, out := e.uploadFile(t, token, good.id, slotQuery(), []byte("hello")); code != http.StatusCreated {
		t.Fatalf("upload = %d %v", code, out)
	}
	if code, out := e.removeFile(t, token, good.id, slotQuery()); code != http.StatusNoContent {
		t.Fatalf("remove = %d %v", code, out)
	}
	// The test means something only if the name did reach the worker.
	if b := func() *workerv1.ContextBegin {
		good.mu.Lock()
		defer good.mu.Unlock()
		return good.requests[0].GetBegin()
	}(); !strings.Contains(b.GetName(), "NAMEMARKER") || !strings.Contains(b.GetDirectory(), "DIRMARKER") {
		t.Fatalf("begin = %v", b)
	}

	refusing := e.startWorker(t, e.ownerID, func(w *slotWorker, req *workerv1.ContextRequest) {
		w.fail(req, workerv1.ContextError_CODE_FAILED, "could not store "+secretName+" in "+secretDir)
	})
	code, p := e.uploadFile(t, token, refusing.id, slotQuery(), []byte("hello"))
	wantProblem(t, code, p, http.StatusBadGateway, "worker_error")
	if d, _ := p["detail"].(string); !strings.Contains(d, "NAMEMARKER") {
		t.Fatalf("the owner should read the worker's detail, got %q", d)
	}
	code, _ = e.removeFile(t, token, refusing.id, slotQuery())
	if code != http.StatusBadGateway {
		t.Fatalf("remove = %d", code)
	}

	badStored := goodWorker()
	malformed := e.startWorker(t, e.ownerID, func(w *slotWorker, req *workerv1.ContextRequest) {
		if req.GetCommit() != nil {
			w.reply(req, stored(999, "nonsense"))
			return
		}
		badStored(w, req)
	})
	code, _ = e.uploadFile(t, token, malformed.id, slotQuery(), []byte("hello"))
	if code != http.StatusBadGateway {
		t.Fatalf("a malformed stored = %d", code)
	}

	silent := e.startWorker(t, e.ownerID, nil)
	code, _ = e.uploadFile(t, token, silent.id, slotQuery(), []byte("hello"))
	if code != http.StatusGatewayTimeout {
		t.Fatalf("a silent worker = %d", code)
	}
	code, _ = e.removeFile(t, token, silent.id, slotQuery())
	if code != http.StatusGatewayTimeout {
		t.Fatalf("a silent worker's removal = %d", code)
	}

	// A refused origin logs the path; the query has the name.
	if code := send(t, http.DefaultClient, "POST", e.srv.URL+contextPath(good.id, slotQuery()), "https://evil.example", nil, nil, "Cookie", "ro_session="+token).StatusCode; code != http.StatusForbidden {
		t.Fatalf("cross-origin = %d", code)
	}
	e.context.FromWorker(context.Background(), good.o.ID(), good.id, &workerv1.ContextReply{RequestId: "creq_late", Body: stored(1, "x").GetBody()})

	if !strings.Contains(logs.String(), "request_id=creq_") {
		t.Fatalf("the logs do not carry the request ids:\n%s", logs.String())
	}
	for _, m := range markers {
		if strings.Contains(logs.String(), m) {
			t.Errorf("a log holds %q:\n%s", m, logs.String())
		}
	}
	for _, w := range []*slotWorker{good, refusing, malformed, silent} {
		evts, err := e.st.ListEventsUnscoped(context.Background(), events.SubjectWorker, w.id)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(evts)
		for _, m := range markers {
			if strings.Contains(string(raw), m) {
				t.Errorf("an event holds %q: %s", m, raw)
			}
		}
	}
}

// The keep-alive connection a browser reuses works after an upload, with no
// deadline left behind on it.
func TestTheConnectionWorksAfterAnUpload(t *testing.T) {
	e, token := newContextEnv(t, contextslot.Config{Stall: 100 * time.Millisecond})
	w := e.startWorker(t, e.ownerID, goodWorker())
	conn, err := net.Dial("tcp", e.srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	r := bufio.NewReader(conn)
	fmt.Fprintf(conn, "POST %s HTTP/1.1\r\nHost: %s\r\nOrigin: %s\r\nCookie: ro_session=%s\r\nContent-Length: 5\r\n\r\nhello",
		contextPath(w.id, slotQuery()), e.srv.Listener.Addr(), e.srv.URL, token)
	resp, err := http.ReadResponse(r, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("upload = %d", resp.StatusCode)
	}
	time.Sleep(250 * time.Millisecond) // past the stall
	fmt.Fprintf(conn, "GET /health HTTP/1.1\r\nHost: %s\r\n\r\n", e.srv.Listener.Addr())
	resp, err = http.ReadResponse(r, nil)
	if err != nil {
		t.Fatalf("the connection did not last past the upload: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("health = %d", resp.StatusCode)
	}
}
