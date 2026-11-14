package runs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/accounts"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/events"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/store"
	"github.com/Harshksaw/agent-control-pane/go/internal/domain/approval"
	"github.com/Harshksaw/agent-control-pane/go/internal/domain/execution"
)

// The runs API (plan task A9; protocol/openapi/public/v1/openapi.yaml),
// owner-only: another account's run, approval request or worker answers
// 404, exactly like one that does not exist (D-038).
//
//	POST /api/v1/runs                  create a run on a worker the owner names
//	GET  /api/v1/runs                  the account's runs, newest first, paged
//	GET  /api/v1/runs/{id}             one run, with its execution and approvals
//	GET  /api/v1/runs/{id}/events      its timeline, paged
//	GET  /api/v1/runs/{id}/diff        its diff, from its worker (A10)
//	POST /api/v1/runs/{id}/cancel      ask for it to stop (idempotent)
//	GET  /api/v1/approvals?state=pending  the account's pending approvals, across runs
//	POST /api/v1/approvals/{id}        a person's allow or deny
//
// Answers are never cached: a run changes until it ends.

// Endpoints serves the runs routes.
type Endpoints struct {
	svc   *Service
	diffs *Diffs
	log   *slog.Logger
}

// NewEndpoints returns the routes over svc.
func NewEndpoints(svc *Service, log *slog.Logger) *Endpoints {
	return &Endpoints{svc: svc, log: log}
}

// WithDiffs serves GET /api/v1/runs/{id}/diff with d.
func (e *Endpoints) WithDiffs(d *Diffs) *Endpoints {
	e.diffs = d
	return e
}

// WorkerRunsJSON is the worker read model's supervised_runs (WorkerRuns in
// the OpenAPI document).
type WorkerRunsJSON struct {
	Available bool `json:"available"`
	RunUser   bool `json:"run_user"`
	// Isolation is what a run started there now would get: the run user
	// when the worker has one, else the host (the mock agent only). Nil
	// while the worker does not take runs.
	Isolation *isolationJSON `json:"isolation"`
}

// WorkerRuns is the worker read model's supervised_runs: nil while the
// worker is offline.
func (e *Endpoints) WorkerRuns(workerID string) *WorkerRunsJSON {
	w := e.svc.Worker(workerID)
	if !w.Connected {
		return nil
	}
	out := &WorkerRunsJSON{Available: w.Available, RunUser: w.RunUser}
	switch {
	case w.RunUser:
		out.Isolation = toIsolationJSON(execution.IsolationRunUser)
	case w.Available:
		out.Isolation = toIsolationJSON(execution.IsolationHost)
	}
	return out
}

// isolationJSON is RunIsolation: the mode and what it means, for the label.
type isolationJSON struct {
	Mode     string `json:"mode"`
	Boundary bool   `json:"boundary"`
	Label    string `json:"label"`
}

func toIsolationJSON(i execution.Isolation) *isolationJSON {
	switch i {
	case execution.IsolationRunUser:
		return &isolationJSON{Mode: string(i), Boundary: true,
			Label: "Runs as the worker's run user (ro-run), in its own clone: out of reach of your and the worker's git, SSH and gh credentials, and the worker's secret. Not of the network."}
	case execution.IsolationHost:
		return &isolationJSON{Mode: string(i), Boundary: false,
			Label: "Same user: not a boundary, stop not guaranteed. For tests and the mock agent only."}
	case "":
		return nil
	}
	return &isolationJSON{Mode: string(i), Label: "Unknown isolation."}
}

type usageJSON struct {
	InputTokens  int64 `json:"input_tokens"`
	OutputTokens int64 `json:"output_tokens"`
}

type diffJSON struct {
	BaseCommit        string        `json:"base_commit"`
	HeadCommit        string        `json:"head_commit"`
	FilesChanged      int           `json:"files_changed"`
	LinesAdded        int           `json:"lines_added"`
	LinesDeleted      int           `json:"lines_deleted"`
	Bytes             int64         `json:"bytes"`
	SHA256            string        `json:"sha256"`
	Omitted           []omittedJSON `json:"omitted,omitempty"`
	OmittedIncomplete bool          `json:"omitted_incomplete,omitempty"`
}

// omittedJSON is one file a diff summary lists as omitted.
type omittedJSON struct {
	Path     string `json:"path"`
	Bytes    int64  `json:"bytes"`
	Added    bool   `json:"added"`
	Modified bool   `json:"modified,omitempty"`
}

func omittedJSONs(files []execution.OmittedFile) []omittedJSON {
	out := make([]omittedJSON, 0, len(files))
	for _, o := range files {
		out = append(out, omittedJSON{Path: o.Path, Bytes: o.Bytes, Added: o.Added, Modified: o.Modified})
	}
	return out
}

type reachabilityJSON struct {
	LastHeardAt time.Time `json:"last_heard_at"`
	Unreachable bool      `json:"unreachable"`
}

type executionJSON struct {
	ID              string            `json:"id"`
	Attempt         int               `json:"attempt"`
	State           string            `json:"state"`
	Isolation       string            `json:"isolation"`
	DispatchedAt    time.Time         `json:"dispatched_at"`
	AcceptedAt      *time.Time        `json:"accepted_at"`
	EndedAt         *time.Time        `json:"ended_at"`
	WorktreePath    *string           `json:"worktree_path"`
	Branch          *string           `json:"branch"`
	Outcome         *string           `json:"outcome"`
	StopReason      *string           `json:"stop_reason"`
	Termination     *string           `json:"termination"`
	LeftoverPIDs    []int             `json:"leftover_pids"`
	Usage           *usageJSON        `json:"usage"`
	Diff            *diffJSON         `json:"diff"`
	ReceivedLate    bool              `json:"received_late"`
	IntegrityErrors int               `json:"integrity_errors"`
	LastSeq         uint64            `json:"last_seq"`
	Reachability    *reachabilityJSON `json:"reachability"`
}

type deciderJSON struct {
	Kind      string  `json:"kind"`
	AccountID *string `json:"account_id"`
}

type approvalJSON struct {
	ID          string       `json:"id"`
	ExecutionID string       `json:"execution_id"`
	Title       string       `json:"title"`
	Kind        string       `json:"kind"`
	Paths       []string     `json:"paths"`
	AskedAt     time.Time    `json:"asked_at"`
	ExpiresAt   time.Time    `json:"expires_at"`
	Outcome     *string      `json:"outcome"`
	DecidedBy   *deciderJSON `json:"decided_by"`
	DecidedAt   *time.Time   `json:"decided_at"`
}

// approvalCountsJSON is ApprovalCounts: how many approvals the run asked
// for, and how many a person can still answer.
type approvalCountsJSON struct {
	Total   int `json:"total"`
	Waiting int `json:"waiting"`
}

type runJSON struct {
	ID                string             `json:"id"`
	WorkerID          string             `json:"worker_id"`
	WorkerName        *string            `json:"worker_name"`
	AgentType         string             `json:"agent_type"`
	Task              string             `json:"task"`
	RepoPath          string             `json:"repo_path"`
	BaseRef           string             `json:"base_ref"`
	Policy            string             `json:"policy"`
	WallClockSeconds  int64              `json:"wall_clock_seconds"`
	TokenLimit        *int64             `json:"token_limit"`
	State             string             `json:"state"`
	Outcome           *string            `json:"outcome"`
	StopReason        *string            `json:"stop_reason"`
	CreatedAt         time.Time          `json:"created_at"`
	CancelRequested   bool               `json:"cancel_requested"`
	CancelRequestedAt *time.Time         `json:"cancel_requested_at"`
	EndedAt           *time.Time         `json:"ended_at"`
	Isolation         *isolationJSON     `json:"isolation"`
	Execution         *executionJSON     `json:"execution"`
	ApprovalCounts    approvalCountsJSON `json:"approval_counts"`
	// Only on GET /api/v1/runs/{id} (and the create and cancel answers).
	Approvals *[]approvalJSON `json:"approvals,omitempty"`
}

func optString[T ~string](s T) *string {
	if s == "" {
		return nil
	}
	v := string(s)
	return &v
}

func utc(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC()
	return &u
}

func toRunJSON(v RunView, withApprovals bool) runJSON {
	r := v.Run
	out := runJSON{
		ID: r.ID, WorkerID: r.WorkerID, AgentType: r.AgentType, Task: r.Task,
		RepoPath: r.Workspace.RepoPath, BaseRef: r.Workspace.BaseRef, Policy: string(r.Limits.Policy),
		WallClockSeconds: int64(r.Limits.WallClock / time.Second), State: string(r.State),
		Outcome: optString(r.Outcome), StopReason: optString(r.StopReason), CreatedAt: r.CreatedAt.UTC(),
		CancelRequested: r.CancelRequestedAt != nil, CancelRequestedAt: utc(r.CancelRequestedAt), EndedAt: utc(r.EndedAt),
		WorkerName:     optString(v.WorkerName),
		ApprovalCounts: approvalCountsJSON{Total: len(v.Approvals), Waiting: v.Waiting},
	}
	if r.Limits.TokenLimit > 0 {
		out.TokenLimit = &r.Limits.TokenLimit
	}
	if e := v.Execution; e.ID != "" {
		out.Isolation = toIsolationJSON(e.Isolation)
		x := &executionJSON{
			ID: e.ID, Attempt: e.Attempt, State: string(e.State), Isolation: string(e.Isolation),
			DispatchedAt: e.DispatchedAt.UTC(), AcceptedAt: utc(e.AcceptedAt), EndedAt: utc(e.EndedAt),
			WorktreePath: optString(e.WorktreePath), Branch: optString(e.Branch),
			Outcome: optString(e.Outcome), StopReason: optString(e.StopReason), Termination: optString(e.Termination),
			LeftoverPIDs: e.LeftoverPIDs, ReceivedLate: e.ReceivedLate, IntegrityErrors: e.IntegrityErrors,
			LastSeq: e.LastContiguousSeq,
		}
		if x.LeftoverPIDs == nil {
			x.LeftoverPIDs = []int{}
		}
		if e.Usage != (execution.Usage{}) {
			x.Usage = &usageJSON{InputTokens: e.Usage.InputTokens, OutputTokens: e.Usage.OutputTokens}
		}
		if d := e.Diff; d != nil {
			x.Diff = &diffJSON{BaseCommit: d.BaseCommit, HeadCommit: d.HeadCommit, FilesChanged: d.FilesChanged,
				LinesAdded: d.LinesAdded, LinesDeleted: d.LinesDeleted, Bytes: d.Bytes, SHA256: d.SHA256, OmittedIncomplete: d.OmittedIncomplete}
			if len(d.Omitted) > 0 {
				x.Diff.Omitted = omittedJSONs(d.Omitted)
			}
		}
		if rc := v.Reachability; rc != nil {
			x.Reachability = &reachabilityJSON{LastHeardAt: rc.LastHeardAt.UTC(), Unreachable: rc.Unreachable}
		}
		out.Execution = x
	}
	if withApprovals {
		list := make([]approvalJSON, len(v.Approvals))
		for i, a := range v.Approvals {
			list[i] = toApprovalJSON(a)
		}
		out.Approvals = &list
	}
	return out
}

func toApprovalJSON(a approval.Request) approvalJSON {
	out := approvalJSON{
		ID: a.ID, ExecutionID: a.ExecutionID, Title: a.Call.Title, Kind: string(a.Call.Kind), Paths: a.Call.Paths,
		AskedAt: a.AskedAt.UTC(), ExpiresAt: a.ExpiresAt.UTC(), Outcome: optString(a.Outcome), DecidedAt: utc(a.DecidedAt),
	}
	if out.Paths == nil {
		out.Paths = []string{}
	}
	if a.DecidedBy.Kind != "" {
		out.DecidedBy = &deciderJSON{Kind: string(a.DecidedBy.Kind), AccountID: optString(a.DecidedBy.AccountID)}
	}
	return out
}

// Event kinds as the API shows them. A ledger type this list does not
// name, and the worker's events of a kind the control plane did not know
// (execution.other_reported), are "unknown": shown, never dropped, so the
// timeline keeps its seqs.
var eventKinds = map[events.Type]string{
	events.ExecutionStarted:                   "started",
	events.ExecutionToolCallStarted:           "tool_call_started",
	events.ExecutionToolCallFinished:          "tool_call_finished",
	events.ExecutionApprovalAsked:             "approval_asked",
	events.ExecutionApprovalAnswered:          "approval_answered",
	events.ExecutionUsageReported:             "usage_reported",
	events.ExecutionMessageReported:           "message_reported",
	events.ExecutionLimitReached:              "limit_reached",
	events.ExecutionCancelRequested:           "cancel_requested",
	events.ExecutionApprovalDecisionRequested: "approval_decision_requested",
	events.ExecutionEventsDropped:             "gap",
	events.ExecutionEnded:                     "ended",
}

const unknownKind = "unknown"

type gapJSON struct {
	From uint64 `json:"from"`
	To   uint64 `json:"to"`
}

type eventJSON struct {
	ID         string         `json:"id"`
	Kind       string         `json:"kind"`
	Type       string         `json:"type"`
	Seq        *uint64        `json:"seq"`
	OccurredAt time.Time      `json:"occurred_at"`
	Gap        *gapJSON       `json:"gap"`
	Data       map[string]any `json:"data"`
}

func toEventJSON(ev events.Event) eventJSON {
	kind, ok := eventKinds[ev.Type]
	if !ok {
		kind = unknownKind
	}
	out := eventJSON{ID: ev.ID, Kind: kind, Type: string(ev.Type), OccurredAt: ev.OccurredAt.UTC(), Data: ev.Payload}
	if out.Data == nil {
		out.Data = map[string]any{}
	}
	if ev.SubjectSeq > 0 {
		s := ev.SubjectSeq
		out.Seq = &s
	}
	if kind == "gap" {
		from, okFrom := seqOf(ev.Payload["covers_from"])
		to, okTo := seqOf(ev.Payload["covers_to"])
		if okFrom && okTo {
			out.Gap = &gapJSON{From: from, To: to}
		}
	}
	return out
}

// seqOf reads a seq from a stored payload, where numbers are float64.
func seqOf(v any) (uint64, bool) {
	switch n := v.(type) {
	case float64:
		if n >= 1 && n == float64(uint64(n)) {
			return uint64(n), true
		}
	case uint64:
		return n, n > 0
	case int64:
		return uint64(n), n > 0
	case int:
		return uint64(n), n > 0
	}
	return 0, false
}

// createJSON is CreateRun in the OpenAPI document.
type createJSON struct {
	WorkerID         string `json:"worker_id"`
	AgentType        string `json:"agent_type"`
	RepoPath         string `json:"repo_path"`
	BaseRef          string `json:"base_ref"`
	Task             string `json:"task"`
	WallClockSeconds *int64 `json:"wall_clock_seconds"`
	TokenLimit       *int64 `json:"token_limit"`
	Policy           string `json:"policy"`
}

// maxCreateBody bounds POST /api/v1/runs: room for a long task.
const maxCreateBody = 256 << 10

// Create serves POST /api/v1/runs: 201 with the run, queued and dispatched.
func (e *Endpoints) Create(w http.ResponseWriter, r *http.Request) {
	var body createJSON
	if !readJSON(w, r, &body, maxCreateBody) {
		return
	}
	req := CreateRequest{
		WorkerID: body.WorkerID, AgentType: body.AgentType, RepoPath: body.RepoPath, BaseRef: body.BaseRef,
		Task: body.Task, Policy: body.Policy,
	}
	if s := body.WallClockSeconds; s != nil {
		// Zero would mean the default to the service.
		if *s <= 0 || *s > int64(e.svc.cfg.MaxWallClock/time.Second) {
			problem(w, http.StatusUnprocessableEntity, "invalid_run",
				"wall_clock_seconds must be between 1 and "+strconv.FormatInt(int64(e.svc.cfg.MaxWallClock/time.Second), 10))
			return
		}
		req.WallClock = time.Duration(*s) * time.Second
	}
	if body.TokenLimit != nil {
		req.TokenLimit = *body.TokenLimit
	}
	v, err := e.svc.Create(r.Context(), accountID(r), req)
	if err != nil {
		e.fail(w, "create run", "", err)
		return
	}
	writeJSON(w, http.StatusCreated, toRunJSON(v, true))
}

type listJSON struct {
	Runs       []runJSON `json:"runs"`
	NextCursor *string   `json:"next_cursor"`
}

// List serves GET /api/v1/runs?state=&worker_id=&cursor=&limit=.
func (e *Endpoints) List(w http.ResponseWriter, r *http.Request) {
	q, ok := query(w, r)
	if !ok {
		return
	}
	lq := ListQuery{State: execution.RunState(q.Get("state")), WorkerID: q.Get("worker_id"), After: q.Get("cursor")}
	switch lq.State {
	case "", execution.RunQueued, execution.RunRunning, execution.RunStopping, execution.RunEnded:
	default:
		problem(w, http.StatusBadRequest, "bad_request", "state must be queued, running, stopping or ended")
		return
	}
	if lq.Limit, ok = limitParam(w, q, MaxRunsPage); !ok {
		return
	}
	page, err := e.svc.ListPage(r.Context(), accountID(r), lq)
	if err != nil {
		e.fail(w, "list runs", "", err)
		return
	}
	out := listJSON{Runs: make([]runJSON, len(page.Runs)), NextCursor: optString(page.Next)}
	for i, v := range page.Runs {
		out.Runs[i] = toRunJSON(v, false)
	}
	writeJSON(w, http.StatusOK, out)
}

// Get serves GET /api/v1/runs/{id}.
func (e *Endpoints) Get(w http.ResponseWriter, r *http.Request) {
	v, err := e.svc.Get(r.Context(), r.PathValue("id"), accountID(r))
	if err != nil {
		e.fail(w, "get run", noRun, err)
		return
	}
	writeJSON(w, http.StatusOK, toRunJSON(v, true))
}

type eventsJSON struct {
	Events     []eventJSON `json:"events"`
	NextCursor *string     `json:"next_cursor"`
	HasMore    bool        `json:"has_more"`
}

// Events serves GET /api/v1/runs/{id}/events?cursor=&limit=.
func (e *Endpoints) Events(w http.ResponseWriter, r *http.Request) {
	q, ok := query(w, r)
	if !ok {
		return
	}
	limit, ok := limitParam(w, q, MaxEventsPage)
	if !ok {
		return
	}
	page, err := e.svc.EventsPage(r.Context(), r.PathValue("id"), accountID(r), q.Get("cursor"), limit)
	if err != nil {
		e.fail(w, "list run events", noRun, err)
		return
	}
	out := eventsJSON{Events: make([]eventJSON, len(page.Events)), NextCursor: optString(page.Next), HasMore: page.More}
	for i, ev := range page.Events {
		out.Events[i] = toEventJSON(ev)
	}
	writeJSON(w, http.StatusOK, out)
}

// Headers of GET /api/v1/runs/{id}/diff (RunDiff in the OpenAPI document).
const (
	HeaderDiffCheck        = "X-RO-Diff-Check"
	HeaderDiffTruncated    = "X-RO-Diff-Truncated"
	HeaderDiffBaseCommit   = "X-RO-Diff-Base-Commit"
	HeaderDiffHeadCommit   = "X-RO-Diff-Head-Commit"
	HeaderDiffSHA256       = "X-RO-Diff-Sha256"
	HeaderDiffBytes        = "X-RO-Diff-Bytes"
	HeaderDiffFilesChanged = "X-RO-Diff-Files-Changed"
	HeaderDiffLinesAdded   = "X-RO-Diff-Lines-Added"
	HeaderDiffLinesDeleted = "X-RO-Diff-Lines-Deleted"
)

// Diff serves GET /api/v1/runs/{id}/diff?allow_changed=: the run's
// canonical diff as its worker computes it now, relayed and never stored
// (plan task A10, design §10). The body is the unified diff's bytes as git
// wrote them (text/x-diff; any bytes, not necessarily UTF-8), cut at the
// cap when X-RO-Diff-Truncated is true; the headers carry the whole
// diff's summary and how it compares with the one the run recorded. A
// diff that changed since the run ended answers 409 diff_changed, unless
// allow_changed=true asks for it anyway (then X-RO-Diff-Check: changed).
func (e *Endpoints) Diff(w http.ResponseWriter, r *http.Request) {
	q, ok := query(w, r)
	if !ok {
		return
	}
	allowChanged := false
	switch q.Get("allow_changed") {
	case "", "false", "0":
	case "true", "1":
		allowChanged = true
	default:
		problem(w, http.StatusBadRequest, "bad_request", "allow_changed must be true or false")
		return
	}
	if e.diffs == nil {
		problem(w, http.StatusConflict, "not_supported", "this control plane does not relay run diffs")
		return
	}
	d, err := e.diffs.Diff(r.Context(), r.PathValue("id"), accountID(r))
	if errors.Is(err, ErrWorkerOffline) {
		problem(w, http.StatusConflict, "worker_offline",
			"the run's worker is not connected: its diff stays on the worker and can be shown once the worker is back; the run's diff summary still stands")
		return
	}
	if errors.Is(err, ErrDiffBusy) {
		w.Header().Set("Retry-After", "5")
		problem(w, http.StatusServiceUnavailable, "busy", err.Error())
		return
	}
	var failure *DiffFailure
	if errors.As(err, &failure) {
		writeProblem(w, http.StatusBadGateway, map[string]any{
			"code": "worker_error", "detail": failure.Error(),
			"omitted": omittedJSONs(failure.Omitted), "omitted_incomplete": failure.OmittedIncomplete,
		})
		return
	}
	if err != nil {
		e.fail(w, "get run diff", noRun, err)
		return
	}
	// Its slot and its share of the byte budget are held until the bytes
	// are written, which a slow reader cannot stretch past WriteTimeout.
	defer d.Done()
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(e.diffs.cfg.WriteTimeout))
	h := w.Header()
	h.Set(HeaderDiffCheck, string(d.Check))
	h.Set(HeaderDiffTruncated, strconv.FormatBool(d.Truncated))
	h.Set(HeaderDiffBaseCommit, d.Summary.BaseCommit)
	h.Set(HeaderDiffHeadCommit, d.Summary.HeadCommit)
	h.Set(HeaderDiffSHA256, d.Summary.SHA256)
	h.Set(HeaderDiffBytes, strconv.FormatInt(d.Summary.Bytes, 10))
	h.Set(HeaderDiffFilesChanged, strconv.Itoa(d.Summary.FilesChanged))
	h.Set(HeaderDiffLinesAdded, strconv.Itoa(d.Summary.LinesAdded))
	h.Set(HeaderDiffLinesDeleted, strconv.Itoa(d.Summary.LinesDeleted))
	if d.Check == DiffChanged && !allowChanged {
		recorded := d.Recorded.SHA256
		if recorded == "" {
			recorded = "none"
		}
		problem(w, http.StatusConflict, "diff_changed", fmt.Sprintf(
			"the run's branch changed since the run ended: it recorded head %s (sha256 %s), and is now at %s (sha256 %s); ask with allow_changed=true to see it as it is now",
			d.Recorded.HeadCommit, recorded, d.Summary.HeadCommit, d.Summary.SHA256))
		return
	}
	h.Set("Content-Type", "text/x-diff")
	h.Set("Content-Length", strconv.Itoa(len(d.Data)))
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	// The body is the agent's text: never a page the browser renders.
	h.Set("Content-Disposition", `attachment; filename="run.diff"`)
	h.Set("Content-Security-Policy", "sandbox")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(d.Data)
}

// Cancel serves POST /api/v1/runs/{id}/cancel: 202 with the run, stopping
// until its worker reports the end. Asking again, or for an ended run,
// changes nothing and answers the same way.
func (e *Endpoints) Cancel(w http.ResponseWriter, r *http.Request) {
	v, err := e.svc.Cancel(r.Context(), r.PathValue("id"), accountID(r))
	if err != nil {
		e.fail(w, "cancel run", noRun, err)
		return
	}
	writeJSON(w, http.StatusAccepted, toRunJSON(v, true))
}

type decisionJSON struct {
	Decision string `json:"decision"`
}

type decidedJSON struct {
	ApprovalID string `json:"approval_id"`
	Decision   string `json:"decision"`
	Delivered  bool   `json:"delivered"`
}

// Decide serves POST /api/v1/approvals/{id}: 202 once the decision is
// recorded. The worker's answer, which arrives as an approval_answered
// event, is the record (design §6).
func (e *Endpoints) Decide(w http.ResponseWriter, r *http.Request) {
	var body decisionJSON
	if !readJSON(w, r, &body, 1<<10) {
		return
	}
	id := r.PathValue("id")
	sent, err := e.svc.Decide(r.Context(), id, accountID(r), body.Decision)
	if err != nil {
		e.fail(w, "decide approval", "no approval request with that id", err)
		return
	}
	writeJSON(w, http.StatusAccepted, decidedJSON{ApprovalID: id, Decision: body.Decision, Delivered: sent})
}

// pendingApprovalJSON is PendingApproval in the OpenAPI document: an
// ApprovalRequest with its run's id and task.
type pendingApprovalJSON struct {
	approvalJSON
	RunID   string `json:"run_id"`
	RunTask string `json:"run_task"`
}

type pendingApprovalsJSON struct {
	Approvals []pendingApprovalJSON `json:"approvals"`
	HasMore   bool                  `json:"has_more"`
}

// PendingApprovals serves GET /api/v1/approvals?state=pending: the
// account's requests still waiting for an answer, across its runs, oldest
// first, at most MaxPendingApprovals. state is required, and pending is
// its only value.
func (e *Endpoints) PendingApprovals(w http.ResponseWriter, r *http.Request) {
	q, ok := query(w, r)
	if !ok {
		return
	}
	if q.Get("state") != "pending" {
		problem(w, http.StatusBadRequest, "bad_request", "state must be pending")
		return
	}
	list, more, err := e.svc.PendingApprovals(r.Context(), accountID(r))
	if err != nil {
		e.fail(w, "list pending approvals", "", err)
		return
	}
	out := pendingApprovalsJSON{Approvals: make([]pendingApprovalJSON, len(list)), HasMore: more}
	for i, p := range list {
		out.Approvals[i] = pendingApprovalJSON{approvalJSON: toApprovalJSON(p.Request), RunID: p.RunID, RunTask: p.RunTask}
	}
	writeJSON(w, http.StatusOK, out)
}

const noRun = "no run with that id"

// fail answers err as a problem. notFound is the detail of a 404 for the
// path's id.
func (e *Endpoints) fail(w http.ResponseWriter, op, notFound string, err error) {
	type mapping struct {
		err    error
		status int
		code   string
		detail string
	}
	for _, m := range []mapping{
		{store.ErrNotFound, http.StatusNotFound, "not_found", notFound},
		{ErrNoSuchWorker, http.StatusNotFound, "not_found", "no worker with that id"},
		{ErrInvalidCursor, http.StatusBadRequest, "invalid_cursor", ""},
		{approval.ErrOnlyOnce, http.StatusUnprocessableEntity, "invalid_decision", ""},
		{approval.ErrInvalidDecision, http.StatusUnprocessableEntity, "invalid_decision", ""},
		{ErrInvalid, http.StatusUnprocessableEntity, "invalid_run", ""},
		{ErrWorkerOffline, http.StatusConflict, "worker_offline", "the worker is not connected"},
		{ErrNoManagedRuns, http.StatusConflict, "not_supported",
			"the worker does not take supervised runs: start it with RO_MANAGED_RUNS=on, or update it"},
		{execution.ErrIsolationUnavailable, http.StatusConflict, "isolation_unavailable", ""},
		{ErrNotPending, http.StatusConflict, "not_pending", ""},
		{ErrNoDiff, http.StatusConflict, "no_diff", ""},
		{ErrDiffNotSupported, http.StatusConflict, "not_supported", ""},
		{ErrDiffGone, http.StatusConflict, "diff_gone", ""},
		{ErrDiffTimeout, http.StatusGatewayTimeout, "worker_timeout", ""},
		{ErrDiffBadReply, http.StatusBadGateway, "worker_error", ""},
		{ErrDiffFailed, http.StatusBadGateway, "worker_error", ""},
		{ErrAlreadyDecided, http.StatusConflict, "already_decided", ""},
	} {
		if errors.Is(err, m.err) {
			detail := m.detail
			if detail == "" {
				detail = err.Error()
			}
			problem(w, m.status, m.code, detail)
			return
		}
	}
	if errors.Is(err, context.Canceled) {
		return // the browser went away
	}
	e.log.Error(op, slog.Any("error", err))
	problem(w, http.StatusInternalServerError, "internal", "")
}

// readJSON decodes one JSON object with only the documented fields, or
// answers 400 bad_request.
func readJSON(w http.ResponseWriter, r *http.Request, into any, maxBytes int64) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBytes))
	dec.DisallowUnknownFields()
	if err := dec.Decode(into); err != nil {
		problem(w, http.StatusBadRequest, "bad_request", "the body must be a JSON object with the documented fields: "+err.Error())
		return false
	}
	if dec.More() {
		problem(w, http.StatusBadRequest, "bad_request", "the body must be one JSON object")
		return false
	}
	return true
}

// query parses the query string strictly, so a malformed one is a 400
// rather than parameters silently dropped.
func query(w http.ResponseWriter, r *http.Request) (url.Values, bool) {
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		problem(w, http.StatusBadRequest, "bad_request", "the query string cannot be parsed")
		return nil, false
	}
	return q, true
}

// limitParam reads limit: zero (the default page) when absent, else 1 to
// maxN, or it answers 400.
func limitParam(w http.ResponseWriter, q url.Values, maxN int) (int, bool) {
	s := q.Get("limit")
	if s == "" {
		return 0, true
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 1 || n > maxN {
		problem(w, http.StatusBadRequest, "bad_request", "limit must be an integer from 1 to "+strconv.Itoa(maxN))
		return 0, false
	}
	return n, true
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// problem writes an RFC 9457 problem with the machine-readable code member
// the dashboard switches on.
func problem(w http.ResponseWriter, status int, code, detail string) {
	writeProblem(w, status, map[string]any{"code": code, "detail": detail})
}

// writeProblem answers a problem with fields, its code and detail among them.
func writeProblem(w http.ResponseWriter, status int, fields map[string]any) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	fields["type"], fields["title"], fields["status"] = "about:blank", http.StatusText(status), status
	_ = json.NewEncoder(w).Encode(fields)
}

func accountID(r *http.Request) string {
	a, _ := accounts.FromContext(r.Context())
	return a.ID
}
