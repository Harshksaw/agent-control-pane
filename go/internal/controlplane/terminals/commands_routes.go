package terminals

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"regexp"
	"time"

	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/store"
)

// The routes that start and end agents from the browser (D-035):
//
//	POST /api/v1/workers/{id}/terminals   a new agent in a new tab
//	POST /api/v1/sessions/{id}/restart    change, restart or start again
//	POST /api/v1/sessions/{id}/end        end it
//	POST /api/v1/workers/{id}/terminals/end-all  end every agent on the worker (D-057)
//	POST /api/v1/terminal-requests/{id}/allow    the owner allows the Home agent's end (D-046)
//	POST /api/v1/terminal-requests/{id}/deny     the owner keeps the agent
//
// Each answers 202 with the request (end-all: the requests and what it
// skipped): sent to the worker, not yet done. The browser sees the result
// in the sessions list, or the worker's refusal in the worker's
// terminal_requests. Deny is done at once and answers 200.

// maxCommandBody bounds a start or restart body.
const maxCommandBody = 8 << 10

// extraSlot matches the tmux names the worker gives extra slots.
var extraSlot = regexp.MustCompile(`^ro-[a-z2-7]{4}$`)

// Slots as the API names them.
const (
	slotMain  = "main"
	slotExtra = "extra"
	slotHome  = "home"
)

func slotOf(tmuxName, role string) string {
	switch {
	case role == store.RoleHome:
		return slotHome
	case tmuxName != "ro-main" && extraSlot.MatchString(tmuxName):
		return slotExtra
	}
	return slotMain
}

// requestedByOwner is RequestedBy's API name for the owner's own request.
const requestedByOwner = "owner"

type startBody struct {
	AgentType string `json:"agent_type"`
	Directory string `json:"directory"`
	// Role is "" or "home", which starts the Home tab and ignores
	// Directory.
	Role string `json:"role"`
}

// requestJSON is TerminalRequest in the OpenAPI document.
type requestJSON struct {
	ID        string    `json:"id"`
	Kind      string    `json:"kind"`
	AgentType string    `json:"agent_type"`
	Directory string    `json:"directory"`
	SessionID string    `json:"session_id"`
	TmuxName  string    `json:"tmux_name"`
	State     string    `json:"state"`
	Reason    string    `json:"reason"`
	Detail    string    `json:"detail"`
	At        time.Time `json:"at"`
	// RequestedBy is "owner" or "home"; EndReason is the Home agent's
	// reason for an end, which the owner reads before answering.
	RequestedBy string `json:"requested_by"`
	EndReason   string `json:"end_reason"`
}

func toRequestJSON(r Request) requestJSON {
	by := r.RequestedBy
	if by == "" {
		by = requestedByOwner
	}
	return requestJSON{ID: r.ID, Kind: r.Kind, AgentType: r.AgentType, Directory: r.Directory, SessionID: r.SessionID,
		TmuxName: r.TmuxName, State: r.State, Reason: r.Reason, Detail: r.Detail, At: r.At,
		RequestedBy: by, EndReason: r.EndReason}
}

type acceptedJSON struct {
	Request requestJSON `json:"request"`
}

// StartAgent serves POST /api/v1/workers/{id}/terminals. Role home starts
// the worker's Home tab (D-046) in its projects root.
func (e *Endpoints) StartAgent(w http.ResponseWriter, r *http.Request) {
	var b startBody
	if !readBody(w, r, &b) {
		return
	}
	var req Request
	var err error
	switch b.Role {
	case "":
		req, err = e.bridge.commands.StartNew(r.Context(), accountID(r), r.PathValue("id"), b.AgentType, b.Directory)
	case store.RoleHome:
		req, err = e.bridge.commands.StartHome(r.Context(), accountID(r), r.PathValue("id"), b.AgentType)
	default:
		problemCode(w, http.StatusBadRequest, "Bad Request", "bad_request", `role must be "home" or absent`)
		return
	}
	e.accepted(w, req, err, "no worker with that id")
}

// RestartSession serves POST /api/v1/sessions/{id}/restart. An empty
// directory keeps the session's folder.
func (e *Endpoints) RestartSession(w http.ResponseWriter, r *http.Request) {
	var b startBody
	if !readBody(w, r, &b) {
		return
	}
	req, err := e.bridge.commands.Restart(r.Context(), accountID(r), r.PathValue("id"), b.AgentType, b.Directory)
	e.accepted(w, req, err, "no session with that id")
}

// EndSession serves POST /api/v1/sessions/{id}/end.
func (e *Endpoints) EndSession(w http.ResponseWriter, r *http.Request) {
	req, err := e.bridge.commands.End(r.Context(), accountID(r), r.PathValue("id"))
	e.accepted(w, req, err, "no session with that id")
}

// AllowRequest serves POST /api/v1/terminal-requests/{id}/allow: the
// owner allows the Home agent's end request, which is sent as the owner's
// own end. 202 with the request, pending.
func (e *Endpoints) AllowRequest(w http.ResponseWriter, r *http.Request) {
	req, err := e.bridge.commands.Answer(r.Context(), accountID(r), r.PathValue("id"), true)
	e.accepted(w, req, err, "no request with that id")
}

// DenyRequest serves POST /api/v1/terminal-requests/{id}/deny: the owner
// keeps the agent. 200 with the request, denied.
func (e *Endpoints) DenyRequest(w http.ResponseWriter, r *http.Request) {
	req, err := e.bridge.commands.Answer(r.Context(), accountID(r), r.PathValue("id"), false)
	if err != nil {
		e.accepted(w, req, err, "no request with that id")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(acceptedJSON{Request: toRequestJSON(req)})
}

// endAllJSON is EndAllResult in the OpenAPI document.
type endAllJSON struct {
	Ended   []string      `json:"ended"`
	Skipped []skippedJSON `json:"skipped"`
}

type skippedJSON struct {
	SessionID string `json:"session_id"`
	Reason    string `json:"reason"`
}

// EndAll serves POST /api/v1/workers/{id}/terminals/end-all (D-057): 202
// with the end requests sent and the sessions skipped.
func (e *Endpoints) EndAll(w http.ResponseWriter, r *http.Request) {
	ended, skipped, err := e.bridge.commands.EndAll(r.Context(), accountID(r), r.PathValue("id"))
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return // the browser went away
		}
		e.accepted(w, Request{}, err, "no worker with that id")
		return
	}
	out := endAllJSON{Ended: []string{}, Skipped: []skippedJSON{}}
	for _, req := range ended {
		out.Ended = append(out.Ended, req.ID)
	}
	for _, s := range skipped {
		out.Skipped = append(out.Skipped, skippedJSON(s))
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusAccepted)
	_ = json.NewEncoder(w).Encode(out)
}

// accepted answers a command: 202 with the request, or the error's status
// and code.
func (e *Endpoints) accepted(w http.ResponseWriter, req Request, err error, notFound string) {
	type mapping struct {
		err    error
		status int
		code   string
	}
	for _, m := range []mapping{
		{store.ErrNotFound, http.StatusNotFound, "not_found"},
		{ErrWorkerOffline, http.StatusConflict, "worker_offline"},
		{ErrNotSupported, http.StatusConflict, "not_supported"},
		{ErrHomeNotSupported, http.StatusConflict, "not_supported"},
		{ErrHomeExists, http.StatusConflict, "home_exists"},
		{ErrNotAwaiting, http.StatusConflict, "not_awaiting"},
		{ErrBusy, http.StatusConflict, "busy"},
		{ErrLimitReached, http.StatusConflict, "limit_reached"},
		{ErrFolderInUse, http.StatusConflict, "folder_in_use"},
		{ErrNotLive, http.StatusConflict, "not_live"},
		{ErrAgentNotInstalled, http.StatusUnprocessableEntity, "agent_not_installed"},
		{ErrInvalidDirectory, http.StatusUnprocessableEntity, "invalid_directory"},
		{ErrHomeFolder, http.StatusUnprocessableEntity, "home_folder"},
	} {
		if errors.Is(err, m.err) {
			detail := err.Error()
			if m.status == http.StatusNotFound {
				detail = notFound
			}
			problemCode(w, m.status, http.StatusText(m.status), m.code, detail)
			return
		}
	}
	if err != nil {
		e.log.Error("terminal command", slog.Any("error", err))
		problem(w, http.StatusInternalServerError, "Internal Server Error", "")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusAccepted)
	_ = json.NewEncoder(w).Encode(acceptedJSON{Request: toRequestJSON(req)})
}

// WorkerTerminals is what the worker read model adds while the control plane
// knows it (GET /api/v1/workers/{id}): pending requests and recent
// refusals, the folders the worker offers (nil while offline), how many
// agents it runs at most (nil while offline or without parallel terminals),
// and whether it can run a Home tab (nil while offline).
type WorkerTerminals struct {
	Requests            []requestJSON `json:"terminal_requests"`
	Projects            *projectsJSON `json:"projects"`
	MaxTerminalSessions *uint32       `json:"max_terminal_sessions"`
	HomeAgent           *bool         `json:"home_agent"`
}

type projectsJSON struct {
	Root      string        `json:"root"`
	Items     []projectJSON `json:"items"`
	Truncated bool          `json:"truncated"`
}

type projectJSON struct {
	Path string `json:"path"`
	Git  bool   `json:"git"`
}

// WorkerTerminals returns the worker's terminal state held in memory. The
// caller has checked that the worker is the account's.
func (e *Endpoints) WorkerTerminals(workerID string) WorkerTerminals {
	c := e.bridge.commands
	out := WorkerTerminals{Requests: []requestJSON{}}
	for _, r := range c.Requests(workerID) {
		out.Requests = append(out.Requests, toRequestJSON(r))
	}
	if p, ok := c.Projects(workerID); ok {
		pj := &projectsJSON{Root: p.Root, Items: []projectJSON{}, Truncated: p.Truncated}
		for _, it := range p.Items {
			pj.Items = append(pj.Items, projectJSON(it))
		}
		out.Projects = pj
	}
	// Zero means the worker sent no limit, which the API shows as null.
	if connected, parallel, max := c.reg.Terminals(workerID); connected && parallel && max > 0 {
		out.MaxTerminalSessions = &max
	}
	if connected, home := c.reg.Home(workerID); connected {
		out.HomeAgent = &home
	}
	return out
}

func readBody(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxCommandBody)).Decode(v); err != nil {
		problemCode(w, http.StatusBadRequest, "Bad Request", "bad_request", "request body must be a JSON object with the documented fields")
		return false
	}
	return true
}

// problemCode is problem with the machine-readable code member the
// dashboard switches on.
func problemCode(w http.ResponseWriter, status int, title, code, detail string) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"type": "about:blank", "title": title, "status": status, "code": code, "detail": detail})
}
