package api_test

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	executionv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/execution/v1"
	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/events"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/workers/gateway"
	"github.com/Harshksaw/agent-control-pane/go/internal/domain/execution"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/ids"
)

// The runs API (plan task A9) over the real runs service and the memory
// store, with each worker's connection faked: what it offers, and what the
// service queued for it. A worker's reports go straight to the service, as
// the gateway would pass them.

// connOffer is what a fake worker connection offers.
type connOffer struct{ connected, managed, runUser bool }

// runConns is the gateway's registry for the runs service: per worker,
// what its connection offers (connected with managed_runs and the run user
// unless set otherwise) and what was queued for it.
type runConns struct {
	mu     sync.Mutex
	offers map[string]connOffer
	sent   map[string][]*workerv1.ControlPlaneMessage
}

func newRunConns() *runConns {
	return &runConns{offers: map[string]connOffer{}, sent: map[string][]*workerv1.ControlPlaneMessage{}}
}

func (c *runConns) offer(workerID string) connOffer {
	if o, ok := c.offers[workerID]; ok {
		return o
	}
	return connOffer{connected: true, managed: true, runUser: true}
}

func (c *runConns) set(workerID string, o connOffer) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.offers[workerID] = o
}

func (c *runConns) Send(workerID string, msg *workerv1.ControlPlaneMessage) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.offer(workerID).connected {
		return gateway.ErrWorkerOffline
	}
	c.sent[workerID] = append(c.sent[workerID], msg)
	return nil
}

func (c *runConns) ManagedRuns(workerID string) (bool, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	o := c.offer(workerID)
	return o.connected, o.connected && o.managed
}

func (c *runConns) RunUser(workerID string) (bool, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	o := c.offer(workerID)
	return o.connected, o.connected && o.runUser
}

// take returns what was queued for the worker since the last take.
func (c *runConns) take(workerID string) []*workerv1.ControlPlaneMessage {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := c.sent[workerID]
	delete(c.sent, workerID)
	return out
}

// runJSON is the part of the API's Run the tests read.
type runJSON struct {
	ID                string     `json:"id"`
	WorkerID          string     `json:"worker_id"`
	AgentType         string     `json:"agent_type"`
	Task              string     `json:"task"`
	Policy            string     `json:"policy"`
	WallClockSeconds  int64      `json:"wall_clock_seconds"`
	TokenLimit        *int64     `json:"token_limit"`
	State             string     `json:"state"`
	Outcome           *string    `json:"outcome"`
	CancelRequested   bool       `json:"cancel_requested"`
	CancelRequestedAt *time.Time `json:"cancel_requested_at"`
	Isolation         *struct {
		Mode     string `json:"mode"`
		Boundary bool   `json:"boundary"`
		Label    string `json:"label"`
	} `json:"isolation"`
	Execution *struct {
		ID          string  `json:"id"`
		State       string  `json:"state"`
		Isolation   string  `json:"isolation"`
		Branch      *string `json:"branch"`
		LastSeq     uint64  `json:"last_seq"`
		Termination *string `json:"termination"`
		Diff        *struct {
			BaseCommit   string `json:"base_commit"`
			HeadCommit   string `json:"head_commit"`
			FilesChanged int    `json:"files_changed"`
			LinesAdded   int64  `json:"lines_added"`
			LinesDeleted int64  `json:"lines_deleted"`
			Bytes        int64  `json:"bytes"`
			SHA256       string `json:"sha256"`
			Omitted      []struct {
				Path  string `json:"path"`
				Bytes int64  `json:"bytes"`
				Added bool   `json:"added"`
			} `json:"omitted"`
		} `json:"diff"`
		Reachability *struct {
			Unreachable bool `json:"unreachable"`
		} `json:"reachability"`
	} `json:"execution"`
	Approvals *[]struct {
		ID      string  `json:"id"`
		Title   string  `json:"title"`
		Outcome *string `json:"outcome"`
	} `json:"approvals"`
	WorkerName     *string `json:"worker_name"`
	ApprovalCounts *struct {
		Total   int `json:"total"`
		Waiting int `json:"waiting"`
	} `json:"approval_counts"`
}

type problemJSON struct {
	Status int    `json:"status"`
	Code   string `json:"code"`
	Detail string `json:"detail"`
}

// runsEnv is an API with the runs routes, its owner signed in, and one
// worker of the owner's, connected with managed_runs and the run user.
type runsEnv struct {
	*env
	t      *testing.T
	token  string
	worker string
}

func newRunsEnv(t *testing.T) *runsEnv {
	t.Helper()
	e := newEnv(t, envOptions{runs: true})
	r := &runsEnv{env: e, t: t}
	r.token = e.signIn(t)
	r.worker = e.openWorker(t, e.ownerID)
	return r
}

// call makes a signed-in request with token, the Origin the API accepts,
// and decodes the answer, a problem included, into into.
func (r *runsEnv) call(token, method, path string, body, into any) int {
	r.t.Helper()
	resp := send(r.t, http.DefaultClient, method, r.srv.URL+path, r.srv.URL, body, into, "Cookie", "ro_session="+token)
	return resp.StatusCode
}

func (r *runsEnv) createBody(workerID string) map[string]any {
	return map[string]any{
		"worker_id": workerID, "agent_type": "claude-code", "repo_path": "/srv/repo", "base_ref": "main",
		"task": "fix the failing test",
	}
}

// create makes a run on the env's worker and returns it.
func (r *runsEnv) create(task string) runJSON {
	r.t.Helper()
	body := r.createBody(r.worker)
	body["task"] = task
	var run runJSON
	if code := r.call(r.token, "POST", "/api/v1/runs", body, &run); code != http.StatusCreated {
		r.t.Fatalf("create = %d %+v", code, run)
	}
	return run
}

// from is the worker's current connection, as the gateway names it.
func (r *runsEnv) from(workerID string) gateway.Sender {
	r.t.Helper()
	rec, err := r.st.GetWorker(context.Background(), workerID, "")
	if err != nil || rec.LatestSession == nil {
		r.t.Fatalf("worker %s: %v", workerID, err)
	}
	return gateway.Sender{WorkerID: workerID, InstanceID: "inst_a", WorkerSessionID: rec.LatestSession.ID}
}

// report delivers the worker's messages to the runs service.
func (r *runsEnv) report(workerID string, msgs ...*workerv1.WorkerMessage) {
	r.t.Helper()
	for _, m := range msgs {
		r.runs.FromWorker(context.Background(), r.from(workerID), m)
	}
}

func acceptedMsg(execID string) *workerv1.WorkerMessage {
	return &workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_ExecutionAccepted{ExecutionAccepted: &executionv1.ExecutionAccepted{
		ExecutionId: execID, State: executionv1.ExecutionAccepted_STATE_ACCEPTED, InstanceId: "inst_a",
	}}}
}

func eventMsg(execID string, seq uint64, kind any) *workerv1.WorkerMessage {
	m := &executionv1.ExecutionEvent{ExecutionId: execID, Seq: seq, TimeUnixMs: time.Now().UnixMilli()}
	switch k := kind.(type) {
	case *executionv1.Started:
		m.Kind = &executionv1.ExecutionEvent_Started{Started: k}
	case *executionv1.ToolCall:
		m.Kind = &executionv1.ExecutionEvent_ToolCall{ToolCall: k}
	case *executionv1.Gap:
		m.Kind = &executionv1.ExecutionEvent_Gap{Gap: k}
	case *executionv1.ApprovalAsked:
		m.Kind = &executionv1.ExecutionEvent_ApprovalAsked{ApprovalAsked: k}
	case *executionv1.ApprovalAnswered:
		m.Kind = &executionv1.ExecutionEvent_ApprovalAnswered{ApprovalAnswered: k}
	case nil: // a kind this control plane does not know
	default:
		panic("unknown kind")
	}
	return &workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_ExecutionEvent{ExecutionEvent: m}}
}

func endedMsg(execID string, lastSeq uint64, o executionv1.Outcome, reason executionv1.StopReason) *workerv1.WorkerMessage {
	return &workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_ExecutionEnded{ExecutionEnded: &executionv1.ExecutionEnded{
		ExecutionId: execID, Outcome: o, StopReason: reason, Termination: executionv1.Termination_TERMINATION_VERIFIED,
		LastSeq: lastSeq,
	}}}
}

func startedEvent() *executionv1.Started {
	return &executionv1.Started{WorktreePath: "/srv/runs/x", Branch: "ro/x", BaseCommit: "abc", Isolation: executionv1.Isolation_ISOLATION_RUN_USER}
}

func toolEvent(title string) *executionv1.ToolCall {
	return &executionv1.ToolCall{ToolCallId: "call-1", Title: title, Kind: "read", Status: executionv1.ToolCallStatus_TOOL_CALL_STATUS_IN_PROGRESS}
}

// A run is created on a worker the owner names, dispatched with the run
// user, and read back from GET /runs/{id} and GET /runs.
func TestCreateAndReadARun(t *testing.T) {
	r := newRunsEnv(t)
	body := r.createBody(r.worker)
	body["wall_clock_seconds"], body["token_limit"], body["policy"] = 600, 50000, "read-only"
	var run runJSON
	if code := r.call(r.token, "POST", "/api/v1/runs", body, &run); code != http.StatusCreated {
		t.Fatalf("create = %d %+v", code, run)
	}
	if !strings.HasPrefix(run.ID, "arun_") || run.WorkerID != r.worker || run.AgentType != "claude-code" ||
		run.State != "queued" || run.Policy != "read-only" || run.WallClockSeconds != 600 ||
		run.TokenLimit == nil || *run.TokenLimit != 50000 || run.Outcome != nil || run.CancelRequested {
		t.Fatalf("created run %+v", run)
	}
	if run.Isolation == nil || run.Isolation.Mode != "run_user" || !run.Isolation.Boundary || run.Isolation.Label == "" {
		t.Fatalf("isolation %+v, want run_user labelled as a boundary", run.Isolation)
	}
	x := run.Execution
	if x == nil || !strings.HasPrefix(x.ID, "exec_") || x.State != "dispatched" || x.Isolation != "run_user" ||
		x.Branch != nil || x.Reachability == nil || x.Reachability.Unreachable {
		t.Fatalf("execution %+v", x)
	}
	if run.Approvals == nil || len(*run.Approvals) != 0 {
		t.Fatalf("approvals %v, want an empty list", run.Approvals)
	}
	sent := r.runConn.take(r.worker)
	if len(sent) != 1 || sent[0].GetExecutionDispatch().GetExecutionId() != x.ID ||
		sent[0].GetExecutionDispatch().GetIsolation() != executionv1.Isolation_ISOLATION_RUN_USER {
		t.Fatalf("sent %v, want the dispatch", sent)
	}

	// Defaults: 30 minutes, no token limit, the ask policy.
	def := r.create("another")
	if def.WallClockSeconds != 1800 || def.TokenLimit != nil || def.Policy != "ask" {
		t.Fatalf("defaults %+v", def)
	}

	var got runJSON
	if code := r.call(r.token, "GET", "/api/v1/runs/"+run.ID, nil, &got); code != 200 || got.ID != run.ID ||
		got.Execution == nil || got.Execution.ID != x.ID || got.Approvals == nil {
		t.Fatalf("GET run = %d %+v", code, got)
	}
	var list struct {
		Runs       []runJSON `json:"runs"`
		NextCursor *string   `json:"next_cursor"`
	}
	if code := r.call(r.token, "GET", "/api/v1/runs", nil, &list); code != 200 || len(list.Runs) != 2 ||
		list.Runs[0].ID != def.ID || list.Runs[1].ID != run.ID || list.NextCursor != nil {
		t.Fatalf("GET runs = %d %+v, want both, newest first, and no next page", code, list)
	}
	if list.Runs[0].Approvals != nil {
		t.Errorf("the list carries approvals: %+v", list.Runs[0])
	}
}

// The mock agent runs on the host without the run user, labelled as no
// boundary; a real agent there is refused with how to fix it.
func TestCreateWithoutTheRunUser(t *testing.T) {
	r := newRunsEnv(t)
	r.runConn.set(r.worker, connOffer{connected: true, managed: true})
	body := r.createBody(r.worker)
	var p problemJSON
	if code := r.call(r.token, "POST", "/api/v1/runs", body, &p); code != http.StatusConflict ||
		p.Code != "isolation_unavailable" || !strings.Contains(p.Detail, "sudo ro-worker setup-run-user") {
		t.Fatalf("a real agent without the run user = %d %+v", code, p)
	}
	body["agent_type"] = execution.MockAgentType
	var run runJSON
	if code := r.call(r.token, "POST", "/api/v1/runs", body, &run); code != http.StatusCreated ||
		run.Isolation == nil || run.Isolation.Mode != "host" || run.Isolation.Boundary ||
		!strings.Contains(run.Isolation.Label, "not a boundary") {
		t.Fatalf("the mock agent = %d %+v", code, run)
	}
}

func TestCreateRefusals(t *testing.T) {
	r := newRunsEnv(t)
	_, otherID := r.addAccount(t, "second@example.com")
	theirs := r.openWorker(t, otherID)
	offline := r.openWorker(t, r.ownerID)
	r.runConn.set(offline, connOffer{})
	unmanaged := r.openWorker(t, r.ownerID)
	r.runConn.set(unmanaged, connOffer{connected: true})

	with := func(k string, v any) map[string]any {
		b := r.createBody(r.worker)
		if v == nil {
			delete(b, k)
		} else {
			b[k] = v
		}
		return b
	}
	for name, c := range map[string]struct {
		body   any
		status int
		code   string
	}{
		"not an object":        {body: []int{1}, status: 400, code: "bad_request"},
		"an unknown field":     {body: with("priority", "high"), status: 400, code: "bad_request"},
		"a string wall clock":  {body: with("wall_clock_seconds", "10m"), status: 400, code: "bad_request"},
		"no task":              {body: with("task", nil), status: 422, code: "invalid_run"},
		"a blank task":         {body: with("task", "  "), status: 422, code: "invalid_run"},
		"no agent":             {body: with("agent_type", nil), status: 422, code: "invalid_run"},
		"no repository":        {body: with("repo_path", nil), status: 422, code: "invalid_run"},
		"a relative path":      {body: with("repo_path", "srv/repo"), status: 422, code: "invalid_run"},
		"no base ref":          {body: with("base_ref", nil), status: 422, code: "invalid_run"},
		"a zero wall clock":    {body: with("wall_clock_seconds", 0), status: 422, code: "invalid_run"},
		"over the wall clock":  {body: with("wall_clock_seconds", 25*3600), status: 422, code: "invalid_run"},
		"a negative limit":     {body: with("token_limit", -1), status: 422, code: "invalid_run"},
		"an unknown policy":    {body: with("policy", "yolo"), status: 422, code: "invalid_run"},
		"no worker":            {body: with("worker_id", nil), status: 422, code: "invalid_run"},
		"not a worker id":      {body: with("worker_id", "box"), status: 422, code: "invalid_run"},
		"an unknown worker":    {body: with("worker_id", ids.New(ids.Worker)), status: 404, code: "not_found"},
		"another's worker":     {body: with("worker_id", theirs), status: 404, code: "not_found"},
		"an offline worker":    {body: with("worker_id", offline), status: 409, code: "worker_offline"},
		"without managed runs": {body: with("worker_id", unmanaged), status: 409, code: "not_supported"},
	} {
		var p problemJSON
		if code := r.call(r.token, "POST", "/api/v1/runs", c.body, &p); code != c.status || p.Code != c.code {
			t.Errorf("%s: %d %+v, want %d %s", name, code, p, c.status, c.code)
		}
	}
	var list struct{ Runs []runJSON }
	if r.call(r.token, "GET", "/api/v1/runs", nil, &list); len(list.Runs) != 0 {
		t.Errorf("refused creates stored %d runs", len(list.Runs))
	}
}

// GET /runs pages newest first with a cursor, and filters by state and
// worker; a page's cursor still works after a run on it changed state.
func TestListRunsPages(t *testing.T) {
	r := newRunsEnv(t)
	other := r.openWorker(t, r.ownerID)
	var made []runJSON // oldest first
	for i := range 5 {
		made = append(made, r.create("task "+string(rune('a'+i))))
	}
	body := r.createBody(other)
	var onOther runJSON
	if code := r.call(r.token, "POST", "/api/v1/runs", body, &onOther); code != 201 {
		t.Fatalf("create on the other worker = %d", code)
	}
	type page struct {
		Runs       []runJSON `json:"runs"`
		NextCursor *string   `json:"next_cursor"`
	}
	idsOf := func(p page) []string {
		var out []string
		for _, r := range p.Runs {
			out = append(out, r.ID)
		}
		return out
	}

	var p1, p2, p3 page
	r.call(r.token, "GET", "/api/v1/runs?limit=2", nil, &p1)
	if got := idsOf(p1); len(got) != 2 || got[0] != onOther.ID || got[1] != made[4].ID || p1.NextCursor == nil || *p1.NextCursor != made[4].ID {
		t.Fatalf("page 1 %v next %v", got, p1.NextCursor)
	}
	// A run on the first page is cancelled before the next is read: the
	// cursor still places the next page.
	if code := r.call(r.token, "POST", "/api/v1/runs/"+made[4].ID+"/cancel", nil, nil); code != 202 {
		t.Fatalf("cancel = %d", code)
	}
	r.call(r.token, "GET", "/api/v1/runs?limit=2&cursor="+*p1.NextCursor, nil, &p2)
	if got := idsOf(p2); len(got) != 2 || got[0] != made[3].ID || got[1] != made[2].ID || p2.NextCursor == nil {
		t.Fatalf("page 2 %v", got)
	}
	r.call(r.token, "GET", "/api/v1/runs?limit=2&cursor="+*p2.NextCursor, nil, &p3)
	if got := idsOf(p3); len(got) != 2 || got[0] != made[1].ID || got[1] != made[0].ID || p3.NextCursor != nil {
		t.Fatalf("page 3 %v next %v, want the last two and no next page", got, p3.NextCursor)
	}

	var f page
	r.call(r.token, "GET", "/api/v1/runs?state=stopping", nil, &f)
	if got := idsOf(f); len(got) != 1 || got[0] != made[4].ID {
		t.Errorf("state=stopping %v", got)
	}
	r.call(r.token, "GET", "/api/v1/runs?worker_id="+other, nil, &f)
	if got := idsOf(f); len(got) != 1 || got[0] != onOther.ID {
		t.Errorf("worker_id %v", got)
	}
	r.call(r.token, "GET", "/api/v1/runs?state=queued&worker_id="+r.worker+"&limit=3", nil, &f)
	if got := idsOf(f); len(got) != 3 || got[0] != made[3].ID || f.NextCursor == nil || *f.NextCursor != made[1].ID {
		t.Errorf("state and worker, limit 3: %v next %v", got, f.NextCursor)
	}

	for _, q := range []string{"limit=0", "limit=201", "limit=x", "state=lost", "cursor=" + "arun_00000000000000000000000000", "a=%zz"} {
		var p problemJSON
		if code := r.call(r.token, "GET", "/api/v1/runs?"+q, nil, &p); code != 400 {
			t.Errorf("?%s = %d %+v, want 400", q, code, p)
		} else if strings.HasPrefix(q, "cursor") && p.Code != "invalid_cursor" {
			t.Errorf("?%s code %q, want invalid_cursor", q, p.Code)
		}
	}
}

type eventJSON struct {
	ID   string  `json:"id"`
	Kind string  `json:"kind"`
	Type string  `json:"type"`
	Seq  *uint64 `json:"seq"`
	Gap  *struct {
		From uint64 `json:"from"`
		To   uint64 `json:"to"`
	} `json:"gap"`
	Data map[string]any `json:"data"`
}

type eventPage struct {
	Events     []eventJSON `json:"events"`
	NextCursor *string     `json:"next_cursor"`
	HasMore    bool        `json:"has_more"`
}

// The timeline pages in stored order; a gap shows its range, an event of a
// kind the control plane does not know shows as unknown, and the control
// plane's own events carry no seq. The cursor of the last page keeps
// working while the run goes on.
func TestRunEventsPages(t *testing.T) {
	r := newRunsEnv(t)
	run := r.create("fix it")
	execID := run.Execution.ID
	r.report(r.worker,
		acceptedMsg(execID),
		eventMsg(execID, 1, startedEvent()),
		eventMsg(execID, 2, toolEvent("read main.go")),
		eventMsg(execID, 3, &executionv1.Gap{CoversFrom: 3, CoversTo: 5}),
		eventMsg(execID, 6, nil),
	)
	if code := r.call(r.token, "POST", "/api/v1/runs/"+run.ID+"/cancel", nil, nil); code != 202 {
		t.Fatalf("cancel = %d", code)
	}

	var all []eventJSON
	var p eventPage
	path := "/api/v1/runs/" + run.ID + "/events?limit=2"
	for range 10 {
		p = eventPage{} // decoding into the last page would reuse its pointers
		if code := r.call(r.token, "GET", path, nil, &p); code != 200 {
			t.Fatalf("GET %s = %d", path, code)
		}
		all = append(all, p.Events...)
		if !p.HasMore {
			break
		}
		if p.NextCursor == nil {
			t.Fatalf("has_more without a cursor")
		}
		path = "/api/v1/runs/" + run.ID + "/events?limit=2&cursor=" + *p.NextCursor
	}
	var kinds []string
	for _, e := range all {
		kinds = append(kinds, e.Kind)
	}
	if want := "started tool_call_started gap unknown cancel_requested"; strings.Join(kinds, " ") != want {
		t.Fatalf("kinds %v, want %s", kinds, want)
	}
	seq := func(e eventJSON) uint64 {
		if e.Seq == nil {
			return 0
		}
		return *e.Seq
	}
	if seq(all[0]) != 1 || seq(all[1]) != 2 || seq(all[2]) != 3 || seq(all[3]) != 6 || all[4].Seq != nil {
		t.Errorf("seqs %v %v %v %v %v", all[0].Seq, all[1].Seq, all[2].Seq, all[3].Seq, all[4].Seq)
	}
	if g := all[2].Gap; g == nil || g.From != 3 || g.To != 5 || all[2].Type != string(events.ExecutionEventsDropped) {
		t.Errorf("gap %+v", all[2])
	}
	if all[3].Type != string(events.ExecutionOtherReported) || all[3].Gap != nil || all[3].Data == nil {
		t.Errorf("unknown %+v", all[3])
	}
	if all[0].Data["branch"] != "ro/x" {
		t.Errorf("started data %v", all[0].Data)
	}

	// Polling at the end: an empty page keeps the cursor, and what the
	// worker reports next follows it.
	last := *p.NextCursor
	var empty eventPage
	r.call(r.token, "GET", "/api/v1/runs/"+run.ID+"/events?cursor="+last, nil, &empty)
	if len(empty.Events) != 0 || empty.HasMore || empty.NextCursor == nil || *empty.NextCursor != last {
		t.Fatalf("at the end %+v, want no events and the same cursor", empty)
	}
	r.report(r.worker, endedMsg(execID, 6, executionv1.Outcome_OUTCOME_CANCELLED, executionv1.StopReason_STOP_REASON_CANCEL_REQUESTED))
	var tail eventPage
	r.call(r.token, "GET", "/api/v1/runs/"+run.ID+"/events?cursor="+last, nil, &tail)
	if len(tail.Events) != 1 || tail.Events[0].Kind != "ended" || tail.Events[0].Data["outcome"] != "cancelled" {
		t.Fatalf("after the end %+v", tail)
	}

	var whole eventPage
	if r.call(r.token, "GET", "/api/v1/runs/"+run.ID+"/events", nil, &whole); len(whole.Events) != 6 || whole.HasMore {
		t.Errorf("default page %d events, has_more %v", len(whole.Events), whole.HasMore)
	}
	for _, q := range []string{"limit=0", "limit=1001", "cursor=evt_nope"} {
		var pr problemJSON
		if code := r.call(r.token, "GET", "/api/v1/runs/"+run.ID+"/events?"+q, nil, &pr); code != 400 {
			t.Errorf("events?%s = %d %+v, want 400", q, code, pr)
		}
	}
	// Another run's event is no cursor for this one.
	other := r.create("other")
	var pr problemJSON
	if code := r.call(r.token, "GET", "/api/v1/runs/"+other.ID+"/events?cursor="+last, nil, &pr); code != 400 || pr.Code != "invalid_cursor" {
		t.Errorf("another run's cursor = %d %+v", code, pr)
	}
}

// Cancel records the intent once and answers the same however often it is
// asked, before and after the run ends.
func TestCancelIsIdempotent(t *testing.T) {
	r := newRunsEnv(t)
	run := r.create("fix it")
	execID := run.Execution.ID
	r.report(r.worker, acceptedMsg(execID), eventMsg(execID, 1, startedEvent()))
	r.runConn.take(r.worker)

	var first, second runJSON
	if code := r.call(r.token, "POST", "/api/v1/runs/"+run.ID+"/cancel", nil, &first); code != 202 ||
		first.State != "stopping" || !first.CancelRequested || first.CancelRequestedAt == nil {
		t.Fatalf("cancel = %d %+v", code, first)
	}
	if code := r.call(r.token, "POST", "/api/v1/runs/"+run.ID+"/cancel", nil, &second); code != 202 ||
		second.State != "stopping" || second.CancelRequestedAt == nil || !second.CancelRequestedAt.Equal(*first.CancelRequestedAt) {
		t.Fatalf("second cancel = %d %+v, want the first request's time", code, second)
	}
	// Each request sends the cancel again (the worker ignores a repeat), but
	// the intent is recorded once.
	var cancels int
	for _, m := range r.runConn.take(r.worker) {
		if m.GetExecutionCancel().GetExecutionId() != execID {
			t.Errorf("sent %v, want only cancels", m)
		}
		cancels++
	}
	if cancels == 0 {
		t.Errorf("no cancel sent")
	}
	var p eventPage
	r.call(r.token, "GET", "/api/v1/runs/"+run.ID+"/events", nil, &p)
	n := 0
	for _, e := range p.Events {
		if e.Kind == "cancel_requested" {
			n++
		}
	}
	if n != 1 {
		t.Errorf("%d cancel_requested events, want 1", n)
	}

	r.report(r.worker, endedMsg(execID, 1, executionv1.Outcome_OUTCOME_CANCELLED, executionv1.StopReason_STOP_REASON_CANCEL_REQUESTED))
	var ended runJSON
	if code := r.call(r.token, "POST", "/api/v1/runs/"+run.ID+"/cancel", nil, &ended); code != 202 || ended.State != "ended" ||
		ended.Outcome == nil || *ended.Outcome != "cancelled" || ended.Execution.Termination == nil ||
		*ended.Execution.Termination != "verified" || ended.Execution.Reachability != nil {
		t.Fatalf("cancel after the end = %d %+v", code, ended)
	}
	for _, m := range r.runConn.take(r.worker) {
		if m.GetExecutionCancel() != nil {
			t.Errorf("a cancel was sent for an ended run")
		}
	}
}

// A person allows or denies a pending request; the worker's answer is the
// record, so the request stays pending until it arrives.
func TestDecideAnApproval(t *testing.T) {
	r := newRunsEnv(t)
	run := r.create("fix it")
	execID := run.Execution.ID
	apprID := ids.New(ids.ApprovalRequest)
	r.report(r.worker,
		acceptedMsg(execID),
		eventMsg(execID, 1, startedEvent()),
		eventMsg(execID, 2, &executionv1.ApprovalAsked{ApprovalId: apprID, ExecutionId: execID, ToolCall: toolEvent("rm -rf build"),
			AskedUnixMs: time.Now().UnixMilli(), ExpiresAfterMs: 30 * 60 * 1000,
			Options: []executionv1.Decision{executionv1.Decision_DECISION_ALLOW_ONCE, executionv1.Decision_DECISION_DENY}}),
	)
	r.runConn.take(r.worker)

	var got runJSON
	r.call(r.token, "GET", "/api/v1/runs/"+run.ID, nil, &got)
	if got.Approvals == nil || len(*got.Approvals) != 1 || (*got.Approvals)[0].ID != apprID ||
		(*got.Approvals)[0].Title != "rm -rf build" || (*got.Approvals)[0].Outcome != nil {
		t.Fatalf("approvals %+v", got.Approvals)
	}

	path := "/api/v1/approvals/" + apprID
	for name, c := range map[string]struct {
		body   any
		status int
		code   string
	}{
		"no body":        {body: nil, status: 400, code: "bad_request"},
		"unknown field":  {body: map[string]string{"decision": "deny", "why": "x"}, status: 400, code: "bad_request"},
		"unknown choice": {body: map[string]string{"decision": "maybe"}, status: 422, code: "invalid_decision"},
		"allow always":   {body: map[string]string{"decision": "allow_always"}, status: 422, code: "invalid_decision"},
	} {
		var p problemJSON
		if code := r.call(r.token, "POST", path, c.body, &p); code != c.status || p.Code != c.code {
			t.Errorf("%s: %d %+v, want %d %s", name, code, p, c.status, c.code)
		}
	}
	var p problemJSON
	if code := r.call(r.token, "POST", "/api/v1/approvals/"+ids.New(ids.ApprovalRequest), map[string]string{"decision": "deny"}, &p); code != 404 || p.Code != "not_found" {
		t.Errorf("an unknown request = %d %+v", code, p)
	}

	var d struct {
		ApprovalID string `json:"approval_id"`
		Decision   string `json:"decision"`
		Delivered  bool   `json:"delivered"`
	}
	if code := r.call(r.token, "POST", path, map[string]string{"decision": "allow_once"}, &d); code != 202 ||
		d.ApprovalID != apprID || d.Decision != "allow_once" || !d.Delivered {
		t.Fatalf("decide = %d %+v", code, d)
	}
	sent := r.runConn.take(r.worker)
	if len(sent) != 1 || sent[0].GetApprovalDecision().GetApprovalId() != apprID ||
		sent[0].GetApprovalDecision().GetDecision() != executionv1.Decision_DECISION_ALLOW_ONCE {
		t.Fatalf("sent %v", sent)
	}
	r.call(r.token, "GET", "/api/v1/runs/"+run.ID, nil, &got)
	if (*got.Approvals)[0].Outcome != nil {
		t.Fatalf("a person's click decided the request before the worker: %+v", (*got.Approvals)[0])
	}
	// Only the first decision counts (#157 LOW-2).
	if code := r.call(r.token, "POST", path, map[string]string{"decision": "deny"}, &p); code != 409 || p.Code != "already_decided" {
		t.Errorf("a different second decision = %d %+v, want 409 already_decided", code, p)
	}
	r.runConn.take(r.worker)

	r.report(r.worker, eventMsg(execID, 3, &executionv1.ApprovalAnswered{ApprovalId: apprID,
		Outcome: executionv1.ApprovalOutcome_APPROVAL_OUTCOME_ALLOWED, DecidedBy: r.ownerID}))
	r.call(r.token, "GET", "/api/v1/runs/"+run.ID, nil, &got)
	if o := (*got.Approvals)[0].Outcome; o == nil || *o != "allowed" {
		t.Fatalf("after the worker's answer %+v", (*got.Approvals)[0])
	}
	if code := r.call(r.token, "POST", path, map[string]string{"decision": "deny"}, &p); code != 409 || p.Code != "not_pending" {
		t.Errorf("deciding an answered request = %d %+v", code, p)
	}
}

// A run carries its worker's name and its approval counts, on the list
// too, so the runs page needs no read per run (Run UI follow-ups).
func TestRunCarriesWorkerNameAndApprovalCounts(t *testing.T) {
	r := newRunsEnv(t)
	if code := r.call(r.token, "PATCH", "/api/v1/workers/"+r.worker, map[string]any{"name": "build-box"}, nil); code != 200 {
		t.Fatalf("rename the worker = %d", code)
	}
	run := r.create("fix it")
	execID := run.Execution.ID

	var w struct {
		DisplayName string `json:"display_name"`
	}
	r.call(r.token, "GET", "/api/v1/workers/"+r.worker, nil, &w)
	if w.DisplayName != "build-box" || run.WorkerName == nil || *run.WorkerName != w.DisplayName {
		t.Fatalf("worker_name %v, want the worker's shown name %q", run.WorkerName, w.DisplayName)
	}
	if c := run.ApprovalCounts; c == nil || c.Total != 0 || c.Waiting != 0 {
		t.Fatalf("a new run's approval_counts %+v, want 0 and 0", c)
	}

	waitingID, expiredID := ids.New(ids.ApprovalRequest), ids.New(ids.ApprovalRequest)
	ask := func(id string, expires uint64) *executionv1.ApprovalAsked {
		return &executionv1.ApprovalAsked{ApprovalId: id, ExecutionId: execID, ToolCall: toolEvent("npm test"),
			AskedUnixMs: time.Now().UnixMilli(), ExpiresAfterMs: expires,
			Options: []executionv1.Decision{executionv1.Decision_DECISION_ALLOW_ONCE, executionv1.Decision_DECISION_DENY}}
	}
	r.report(r.worker, acceptedMsg(execID), eventMsg(execID, 1, startedEvent()),
		eventMsg(execID, 2, ask(waitingID, 30*60*1000)), eventMsg(execID, 3, ask(expiredID, 1)))
	r.runConn.take(r.worker)
	time.Sleep(5 * time.Millisecond) // the second one's expiry passes

	counts := func(want string) {
		t.Helper()
		var page struct {
			Runs []runJSON `json:"runs"`
		}
		r.call(r.token, "GET", "/api/v1/runs", nil, &page)
		var one runJSON
		r.call(r.token, "GET", "/api/v1/runs/"+run.ID, nil, &one)
		for name, got := range map[string]runJSON{"list": page.Runs[0], "get": one} {
			c := got.ApprovalCounts
			if c == nil || fmt.Sprintf("%d/%d", c.Waiting, c.Total) != want {
				t.Errorf("%s: approval_counts %+v, want waiting/total %s", name, c, want)
			}
			if got.WorkerName == nil || *got.WorkerName != w.DisplayName {
				t.Errorf("%s: worker_name %v", name, got.WorkerName)
			}
		}
		if page.Runs[0].Approvals != nil {
			t.Error("the list carries approvals; it carries only their counts")
		}
	}
	counts("1/2") // the expired one is asked, not waiting

	r.report(r.worker, eventMsg(execID, 4, &executionv1.ApprovalAnswered{ApprovalId: waitingID,
		Outcome: executionv1.ApprovalOutcome_APPROVAL_OUTCOME_ALLOWED, DecidedBy: r.ownerID}))
	counts("0/2")
}

// pendingJSON is PendingApprovalList as the tests read it.
type pendingJSON struct {
	Approvals []struct {
		ID          string    `json:"id"`
		ExecutionID string    `json:"execution_id"`
		Title       string    `json:"title"`
		Kind        string    `json:"kind"`
		Paths       []string  `json:"paths"`
		AskedAt     time.Time `json:"asked_at"`
		ExpiresAt   time.Time `json:"expires_at"`
		Outcome     *string   `json:"outcome"`
		DecidedBy   *struct{} `json:"decided_by"`
		RunID       string    `json:"run_id"`
		RunTask     string    `json:"run_task"`
	} `json:"approvals"`
	HasMore *bool `json:"has_more"`
}

// The owner's inbox: every request still waiting for an answer, across
// the account's runs, oldest first, each with its run's id and task. An
// answered request, and one of a run that ended, leave it; another
// account sees none of them.
func TestPendingApprovals(t *testing.T) {
	r := newRunsEnv(t)
	b, _ := r.addAccount(t, "second@example.com")
	const path = "/api/v1/approvals?state=pending"
	var got pendingJSON
	if code := r.call(r.token, "GET", path, nil, &got); code != 200 || got.Approvals == nil || len(got.Approvals) != 0 ||
		got.HasMore == nil || *got.HasMore {
		t.Fatalf("no runs: %d %+v, want 200 and an empty list", code, got)
	}

	first, second := r.create("fix it"), r.create("update the changelog")
	asked := time.Now().Add(-time.Minute)
	ask := func(run runJSON, seq uint64, title string, at time.Time) string {
		id := ids.New(ids.ApprovalRequest)
		r.report(r.worker, eventMsg(run.Execution.ID, seq, &executionv1.ApprovalAsked{ApprovalId: id, ExecutionId: run.Execution.ID,
			ToolCall: toolEvent(title), AskedUnixMs: at.UnixMilli(), ExpiresAfterMs: 30 * 60 * 1000}))
		return id
	}
	for _, run := range []runJSON{first, second} {
		r.report(r.worker, acceptedMsg(run.Execution.ID), eventMsg(run.Execution.ID, 1, startedEvent()))
	}
	onSecond := ask(second, 2, "rm -rf build", asked)
	onFirst := ask(first, 2, "go test ./...", asked.Add(time.Second))
	answered := ask(first, 3, "curl example.com", asked.Add(2*time.Second))
	r.report(r.worker, eventMsg(first.Execution.ID, 4, &executionv1.ApprovalAnswered{ApprovalId: answered,
		Outcome: executionv1.ApprovalOutcome_APPROVAL_OUTCOME_DENIED, DecidedBy: r.ownerID}))
	r.runConn.take(r.worker)

	if code := r.call(r.token, "GET", path, nil, &got); code != 200 || len(got.Approvals) != 2 || got.HasMore == nil || *got.HasMore {
		t.Fatalf("pending = %d %+v", code, got)
	}
	for i, want := range []struct {
		id, title string
		run       runJSON
	}{{onSecond, "rm -rf build", second}, {onFirst, "go test ./...", first}} {
		a := got.Approvals[i]
		if a.ID != want.id || a.Title != want.title || a.ExecutionID != want.run.Execution.ID || a.RunID != want.run.ID ||
			a.RunTask != want.run.Task || a.Outcome != nil || a.DecidedBy != nil || a.Paths == nil || !a.ExpiresAt.After(a.AskedAt) {
			t.Errorf("[%d] = %+v, want %s on run %s (%q)", i, a, want.id, want.run.ID, want.run.Task)
		}
	}

	// Another account's inbox is empty, not A's.
	var other pendingJSON
	if code := r.call(b, "GET", path, nil, &other); code != 200 || other.Approvals == nil || len(other.Approvals) != 0 {
		t.Errorf("B's pending = %d %+v, want 200 and none", code, other)
	}

	// A run that ends closes its requests: they leave the inbox.
	r.report(r.worker, endedMsg(second.Execution.ID, 2, executionv1.Outcome_OUTCOME_CANCELLED, executionv1.StopReason_STOP_REASON_CANCEL_REQUESTED))
	if code := r.call(r.token, "GET", path, nil, &got); code != 200 || len(got.Approvals) != 1 || got.Approvals[0].ID != onFirst {
		t.Errorf("after the second run ended = %d %+v, want only %s", code, got, onFirst)
	}

	for _, q := range []string{"", "?state=", "?state=answered", "?state=Pending", "?state=%zz"} {
		var p problemJSON
		if code := r.call(r.token, "GET", "/api/v1/approvals"+q, nil, &p); code != 400 || p.Code != "bad_request" {
			t.Errorf("GET /api/v1/approvals%s = %d %+v, want 400 bad_request", q, code, p)
		}
	}
	// Only GET is served; the rest of /api/v1/approvals stays reserved.
	if code := r.call(r.token, "POST", path, nil, nil); code != http.StatusNotImplemented {
		t.Errorf("POST %s = %d, want 501", path, code)
	}
}

// Another account's run and approval request answer 404 on every route,
// exactly like unknown ones, and nothing is recorded or sent for them.
// Creating a run on another account's worker is a 404 whatever that
// worker's connection offers: ownership is checked before the connection,
// so B learns nothing of A's worker (offline, without managed runs, without
// the run user), and nothing is stored or sent.
func TestCreateOnAnotherAccountsWorker(t *testing.T) {
	r := newRunsEnv(t)
	b, bID := r.addAccount(t, "second@example.com")
	for name, offer := range map[string]connOffer{
		"connected":            {connected: true, managed: true, runUser: true},
		"offline":              {},
		"without managed runs": {connected: true},
		"without the run user": {connected: true, managed: true},
	} {
		aWorker := r.openWorker(t, r.ownerID)
		r.runConn.set(aWorker, offer)
		var p problemJSON
		if code := r.call(b, "POST", "/api/v1/runs", r.createBody(aWorker), &p); code != 404 || p.Code != "not_found" ||
			p.Detail != "no worker with that id" {
			t.Errorf("%s: B creating on A's worker = %d %+v, want 404 not_found", name, code, p)
		}
		if sent := r.runConn.take(aWorker); len(sent) != 0 {
			t.Errorf("%s: %d messages sent to A's worker", name, len(sent))
		}
	}
	for _, acct := range []string{r.ownerID, bID} {
		if runs, err := r.st.ListAgentRuns(context.Background(), acct); err != nil || len(runs) != 0 {
			t.Errorf("account %s has runs %+v, %v; want none", acct, runs, err)
		}
	}
}

func TestAnotherAccountsRunsAreHidden(t *testing.T) {
	r := newRunsEnv(t)
	b, _ := r.addAccount(t, "second@example.com")
	run := r.create("fix it")
	execID := run.Execution.ID
	apprID := ids.New(ids.ApprovalRequest)
	r.report(r.worker,
		acceptedMsg(execID),
		eventMsg(execID, 1, startedEvent()),
		eventMsg(execID, 2, &executionv1.ApprovalAsked{ApprovalId: apprID, ExecutionId: execID, ToolCall: toolEvent("rm -rf build"),
			AskedUnixMs: time.Now().UnixMilli(), ExpiresAfterMs: 30 * 60 * 1000}),
	)
	r.runConn.take(r.worker)

	unknownRun := ids.New(ids.AgentRun)
	for _, c := range []struct {
		method, path string
		body         any
	}{
		{"GET", "/api/v1/runs/" + run.ID, nil},
		{"GET", "/api/v1/runs/" + unknownRun, nil},
		{"GET", "/api/v1/runs/" + run.ID + "/events", nil},
		{"GET", "/api/v1/runs/" + unknownRun + "/events", nil},
		{"POST", "/api/v1/runs/" + run.ID + "/cancel", nil},
		{"POST", "/api/v1/runs/" + unknownRun + "/cancel", nil},
		{"POST", "/api/v1/approvals/" + apprID, map[string]string{"decision": "allow_once"}},
		{"POST", "/api/v1/approvals/" + ids.New(ids.ApprovalRequest), map[string]string{"decision": "allow_once"}},
		{"POST", "/api/v1/runs", r.createBody(r.worker)},
	} {
		var p problemJSON
		if code := r.call(b, c.method, c.path, c.body, &p); code != 404 || p.Code != "not_found" {
			t.Errorf("B: %s %s = %d %+v, want 404 not_found", c.method, c.path, code, p)
		}
	}
	var list struct{ Runs []runJSON }
	if code := r.call(b, "GET", "/api/v1/runs", nil, &list); code != 200 || len(list.Runs) != 0 {
		t.Errorf("B lists %d %+v", code, list)
	}
	if code := r.call(b, "GET", "/api/v1/runs?worker_id="+r.worker, nil, &list); code != 200 || len(list.Runs) != 0 {
		t.Errorf("B lists A's worker's runs: %d %+v", code, list)
	}
	// A cursor from A's list is unknown to B.
	var p problemJSON
	if code := r.call(b, "GET", "/api/v1/runs?cursor="+run.ID, nil, &p); code != 400 || p.Code != "invalid_cursor" {
		t.Errorf("B with A's cursor = %d %+v", code, p)
	}
	if sent := r.runConn.take(r.worker); len(sent) != 0 {
		t.Errorf("B's requests sent %d messages to A's worker", len(sent))
	}
	var got runJSON
	r.call(r.token, "GET", "/api/v1/runs/"+run.ID, nil, &got)
	if got.CancelRequested || got.State != "running" {
		t.Errorf("B's cancel changed A's run: %+v", got)
	}
}

// The worker read model says what the worker's live connection offers for
// supervised runs, for the New run form.
func TestWorkerSupervisedRuns(t *testing.T) {
	r := newRunsEnv(t)
	full := r.worker
	hostOnly := r.openWorker(t, r.ownerID)
	r.runConn.set(hostOnly, connOffer{connected: true, managed: true})
	off := r.openWorker(t, r.ownerID)
	r.runConn.set(off, connOffer{connected: true})
	offline := r.openWorker(t, r.ownerID)
	r.runConn.set(offline, connOffer{})

	type sr struct {
		Available bool   `json:"available"`
		RunUser   bool   `json:"run_user"`
		Isolation string `json:"-"`
	}
	want := map[string]*sr{full: {true, true, "run_user"}, hostOnly: {true, false, "host"}, off: {false, false, ""}, offline: nil}
	var list struct {
		Workers []map[string]any `json:"workers"`
	}
	r.call(r.token, "GET", "/api/v1/workers", nil, &list)
	if len(list.Workers) != 4 {
		t.Fatalf("%d workers", len(list.Workers))
	}
	for id, w := range want {
		var one struct {
			SupervisedRuns *struct {
				sr
				Isolation *struct {
					Mode     string `json:"mode"`
					Boundary bool   `json:"boundary"`
					Label    string `json:"label"`
				} `json:"isolation"`
			} `json:"supervised_runs"`
		}
		if code := r.call(r.token, "GET", "/api/v1/workers/"+id, nil, &one); code != 200 {
			t.Fatalf("GET worker = %d", code)
		}
		got := one.SupervisedRuns
		if (got == nil) != (w == nil) {
			t.Fatalf("%s: supervised_runs %+v, want %+v", id, got, w)
		}
		if w == nil {
			continue
		}
		if got.Available != w.Available || got.RunUser != w.RunUser {
			t.Errorf("%s: supervised_runs %+v, want %+v", id, got.sr, *w)
		}
		// The isolation a run started now would get, with the API's label.
		switch {
		case w.Isolation == "" && got.Isolation != nil:
			t.Errorf("%s: isolation %+v on a worker that takes no runs", id, got.Isolation)
		case w.Isolation != "" && (got.Isolation == nil || got.Isolation.Mode != w.Isolation ||
			got.Isolation.Boundary != (w.Isolation == "run_user") || got.Isolation.Label == ""):
			t.Errorf("%s: isolation %+v, want %s", id, got.Isolation, w.Isolation)
		}
	}
	for _, w := range list.Workers {
		if _, ok := w["supervised_runs"]; !ok {
			t.Errorf("listed worker %v has no supervised_runs; it is null, not absent", w["id"])
		}
	}
}

// Every runs route needs a session, and the state-changing ones the
// Origin check.
func TestRunsRoutesNeedASessionAndOrigin(t *testing.T) {
	r := newRunsEnv(t)
	run := r.create("fix it")
	routes := []struct{ method, path string }{
		{"POST", "/api/v1/runs"},
		{"GET", "/api/v1/runs"},
		{"GET", "/api/v1/runs/" + run.ID},
		{"GET", "/api/v1/runs/" + run.ID + "/events"},
		{"POST", "/api/v1/runs/" + run.ID + "/cancel"},
		{"GET", "/api/v1/approvals?state=pending"},
		{"POST", "/api/v1/approvals/" + ids.New(ids.ApprovalRequest)},
	}
	for _, c := range routes {
		if resp := send(t, http.DefaultClient, c.method, r.srv.URL+c.path, r.srv.URL, nil, nil); resp.StatusCode != 401 {
			t.Errorf("%s %s without a session = %d, want 401", c.method, c.path, resp.StatusCode)
		}
		if c.method != "POST" {
			continue
		}
		resp := send(t, http.DefaultClient, c.method, r.srv.URL+c.path, "https://evil.example", nil, nil, "Cookie", "ro_session="+r.token)
		if resp.StatusCode != 403 {
			t.Errorf("%s %s from another origin = %d, want 403", c.method, c.path, resp.StatusCode)
		}
	}
	var got runJSON
	if r.call(r.token, "GET", "/api/v1/runs/"+run.ID, nil, &got); got.CancelRequested {
		t.Errorf("a refused cancel was recorded")
	}
}

// The run's recorded summary carries the omitted list to GET /runs/{id}:
// the added or deleted files git never sends (D-068.1).
func TestRunDiffSummaryCarriesTheOmittedFiles(t *testing.T) {
	r := newRunsEnv(t)
	run := r.create("fix it")
	execID := run.Execution.ID
	r.report(r.worker, acceptedMsg(execID), eventMsg(execID, 1, startedEvent()))
	ended := &workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_ExecutionEnded{ExecutionEnded: &executionv1.ExecutionEnded{
		ExecutionId: execID, Outcome: executionv1.Outcome_OUTCOME_SUCCEEDED,
		StopReason: executionv1.StopReason_STOP_REASON_END_TURN, Termination: executionv1.Termination_TERMINATION_VERIFIED,
		LastSeq: 2,
		Diff: &executionv1.DiffSummary{BaseCommit: "abc", HeadCommit: "def", Branch: "ro/x", Bytes: 4, Sha256: "00",
			Omitted: []*executionv1.OmittedFile{
				{Path: "assets/movie.mp4", Bytes: 805306368, Added: true},
				{Path: "old.tgz", Bytes: 134217728, Added: false},
			}},
	}}}
	r.report(r.worker, ended)

	var got runJSON
	if code := r.call(r.token, "GET", "/api/v1/runs/"+run.ID, nil, &got); code != 200 || got.Execution == nil || got.Execution.Diff == nil {
		t.Fatalf("GET run = %d %+v", code, got)
	}
	d := got.Execution.Diff
	if d.BaseCommit != "abc" || d.SHA256 != "00" {
		t.Fatalf("diff = %+v", d)
	}
	if len(d.Omitted) != 2 || d.Omitted[0].Path != "assets/movie.mp4" || d.Omitted[0].Bytes != 805306368 || !d.Omitted[0].Added ||
		d.Omitted[1].Path != "old.tgz" || d.Omitted[1].Added {
		t.Fatalf("omitted = %+v", d.Omitted)
	}
}
