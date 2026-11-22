// Package api is the control plane's public REST API (OpenAPI contract:
// protocol/openapi/public/v1/openapi.yaml).
//
// Routes:
//
//	GET /health                 liveness: the process is serving
//	GET /ready                  readiness: dependencies needed to serve are up
//	/api/v1/auth/...            setup, login, logout, me (auth.go)
//	GET /api/v1/system/status   aggregate status for the UI and `ro status`
//	GET /api/v1/workers         the caller's workers with derived online/offline status
//	GET /api/v1/workers/{id}
//	GET /api/v1/workers/{id}/sessions   a worker's terminal sessions
//	GET /api/v1/sessions/{id}/stream    WebSocket: one terminal session
//	POST /api/v1/join-codes             a one-time code to join a worker (join.go)
//	POST /api/v1/workers/join           ro-worker exchanges the code for its secret
//	POST /api/v1/workers/{id}/revoke    revoke a worker's credential and disconnect it
//	DELETE /api/v1/workers/{id}         remove an offline worker (join.go)
//	/api/v1/runs/..., GET /api/v1/approvals?state=pending, POST /api/v1/approvals/{id}
//	                            supervised runs (runs.Endpoints)
//	POST, DELETE /api/v1/workers/{id}/context       a project's context slot (contextslot.Endpoints)
//
// Reserved (501 until implemented): projects, objectives, executions, and
// approvals other than GET /api/v1/approvals and POST /api/v1/approvals/{id}. Versioning is by path prefix; a breaking change is /api/v2.
//
// Every /api/ route needs a login session except setup, login, logout and the
// worker's join exchange (middleware.go), and every state-changing /api/
// request except that exchange passes the origin check, since it comes from
// ro-worker, not a browser (design §5.1). /health and /ready are open. Reads see only the caller's workers
// and their sessions; any other worker is a 404, never a 403.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/accounts"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/contextslot"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/files"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/runs"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/store"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/terminals"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/updates"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/usage"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/workers"
	"github.com/Harshksaw/agent-control-pane/go/internal/domain/worker"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/version"
)

// Pinger reports whether a dependency is reachable.
type Pinger interface {
	Ping(ctx context.Context) error
}

// HealthChecker reports whether an optional peer service is healthy.
type HealthChecker interface {
	Health(ctx context.Context) error
}

// Deps are the collaborators the API needs.
type Deps struct {
	Database      Pinger
	Workers       *workers.Service
	ContextEngine HealthChecker
	// Terminals serves the terminal-session routes. Nil leaves them out.
	Terminals *terminals.Endpoints
	// Files serves the file browser's routes (D-047). Nil leaves them out.
	Files *files.Endpoints
	// ContextSlot serves the context slot's routes (D-069). Nil leaves them
	// out.
	ContextSlot *contextslot.Endpoints
	// Updates serves update control's routes (D-056). Nil leaves them out.
	Updates *updates.Endpoints
	// Usage holds the workers' AI usage reports (D-053). Nil leaves usage
	// out of the worker read model.
	Usage *usage.Store
	// Runs serves the supervised runs routes (plan task A9) and the worker
	// read model's supervised_runs. Nil leaves them out.
	Runs     *runs.Endpoints
	Accounts *accounts.Service
	// WebOrigins are the dashboard origins allowed to send state-changing
	// requests besides the control plane's own host (RO_WEB_ORIGINS).
	WebOrigins []string
	// SecureCookie sets Secure on the session cookie (RO_COOKIE_SECURE).
	SecureCookie bool
	// DownloadURL is where release packages are published
	// (RO_DOWNLOAD_URL). When set, a join code's command is the
	// one-command installer; validated by the app's config.
	DownloadURL string
	// Connections disconnects a worker whose credential is revoked.
	Connections Disconnecter
	// SessionRecheck is how often an open terminal stream re-checks its
	// login session; DefaultSessionRecheck if zero.
	SessionRecheck time.Duration
	Log            *slog.Logger
}

// Disconnecter closes a worker's live connection, if it has one.
type Disconnecter interface {
	Disconnect(workerID string)
}

// Routes registers the public API on mux.
func Routes(mux *http.ServeMux, d Deps) {
	h := &handlers{d}
	mux.HandleFunc("GET /health", h.health)
	mux.HandleFunc("GET /ready", h.ready)

	a := http.NewServeMux()
	a.HandleFunc("GET /api/v1/auth/setup", h.getSetup)
	a.HandleFunc("POST /api/v1/auth/setup", h.setup)
	a.HandleFunc("POST /api/v1/auth/signup", h.signup)
	a.HandleFunc("POST /api/v1/auth/login", h.login)
	a.HandleFunc("POST /api/v1/auth/logout", h.logout)

	need := h.requireSession
	a.Handle("GET /api/v1/auth/me", need(h.me))
	a.Handle("GET /api/v1/system/status", need(h.systemStatus))
	a.Handle("GET /api/v1/workers", need(h.listWorkers))
	a.Handle("GET /api/v1/workers/{id}", need(h.getWorker))
	a.Handle("PATCH /api/v1/workers/{id}", need(h.updateWorker))
	a.Handle("PUT /api/v1/workers/{id}/view", need(h.putWorkerView))
	a.Handle("POST /api/v1/join-codes", need(h.createJoinCode))
	a.Handle("POST /api/v1/workers/{id}/revoke", need(h.revokeWorker))
	a.Handle("DELETE /api/v1/workers/{id}", need(h.removeWorker))
	a.Handle("GET /api/v1/connect-requests/{code}", need(h.getConnectRequest))
	a.Handle("POST /api/v1/connect-requests/{code}/approve", need(h.approveConnect))
	a.Handle("POST /api/v1/connect-requests/{code}/deny", need(h.denyConnect))
	if d.Terminals != nil {
		// The session check runs before the WebSocket upgrade, and again
		// while the stream is open.
		a.Handle("GET /api/v1/sessions/{id}/stream", h.requireLiveSession(d.Terminals.ServeStream))
		a.Handle("GET /api/v1/workers/{id}/sessions", need(d.Terminals.ListForWorker))
		a.Handle("POST /api/v1/workers/{id}/terminals", need(d.Terminals.StartAgent))
		a.Handle("POST /api/v1/sessions/{id}/restart", need(d.Terminals.RestartSession))
		a.Handle("POST /api/v1/sessions/{id}/end", need(d.Terminals.EndSession))
		a.Handle("PATCH /api/v1/sessions/{id}", need(d.Terminals.RenameSession))
		a.Handle("POST /api/v1/workers/{id}/terminals/end-all", need(d.Terminals.EndAll))
		a.Handle("POST /api/v1/terminal-requests/{id}/allow", need(d.Terminals.AllowRequest))
		a.Handle("POST /api/v1/terminal-requests/{id}/deny", need(d.Terminals.DenyRequest))
	}
	if d.Updates != nil {
		a.Handle("POST /api/v1/workers/{id}/update/check", need(d.Updates.Check))
		a.Handle("POST /api/v1/workers/{id}/update/install", need(d.Updates.Install))
		a.Handle("PUT /api/v1/workers/{id}/update/auto", need(d.Updates.AutoUpdate))
		a.Handle("POST /api/v1/workers/{id}/restart", need(d.Updates.Restart))
		a.Handle("POST /api/v1/workers/{id}/usage/reader/install", need(d.Updates.InstallUsageReader))
	}
	if d.Runs != nil {
		a.Handle("POST /api/v1/runs", need(d.Runs.Create))
		a.Handle("GET /api/v1/runs", need(d.Runs.List))
		a.Handle("GET /api/v1/runs/{id}", need(d.Runs.Get))
		a.Handle("GET /api/v1/runs/{id}/events", need(d.Runs.Events))
		a.Handle("GET /api/v1/runs/{id}/diff", need(d.Runs.Diff))
		a.Handle("POST /api/v1/runs/{id}/cancel", need(d.Runs.Cancel))
		a.Handle("GET /api/v1/approvals", need(d.Runs.PendingApprovals))
		a.Handle("POST /api/v1/approvals/{id}", need(d.Runs.Decide))
	}
	if d.Files != nil {
		a.Handle("GET /api/v1/workers/{id}/files", need(d.Files.ListDirectory))
		a.Handle("GET /api/v1/workers/{id}/files/content", need(d.Files.ReadFile))
	}
	if d.ContextSlot != nil {
		// Both checks run before the handler, so before any of a body is read.
		a.Handle("POST /api/v1/workers/{id}/context", need(d.ContextSlot.Upload))
		a.Handle("DELETE /api/v1/workers/{id}/context", need(d.ContextSlot.Remove))
	}
	for _, p := range []string{"projects", "objectives", "executions", "approvals"} {
		a.Handle("/api/v1/"+p, need(notImplemented))
		a.Handle("/api/v1/"+p+"/", need(notImplemented))
	}
	a.Handle("/api/", need(func(w http.ResponseWriter, r *http.Request) {
		problem(w, http.StatusNotFound, "Not Found", "no such API route")
	}))
	mux.Handle("/api/", h.checkOrigin(a))
	// The join exchange needs neither a session nor an Origin: the single-use
	// code and the per-IP limit protect it. Nor do a connect request's start
	// and poll, which a new machine makes before it has any credential: the
	// per-IP limit and the poll token protect them.
	mux.HandleFunc("POST /api/v1/workers/join", h.joinWorker)
	mux.HandleFunc("POST /api/v1/workers/connect", h.startConnect)
	mux.HandleFunc("POST /api/v1/workers/connect/poll", h.pollConnect)
}

type handlers struct{ Deps }

type healthResponse struct {
	Status string `json:"status"`
}

func (h *handlers) health(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, healthResponse{Status: "ok"})
}

type readyResponse struct {
	Status string            `json:"status"`
	Checks map[string]string `json:"checks"`
}

func (h *handlers) ready(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	resp := readyResponse{Status: "ready", Checks: map[string]string{"database": "ok"}}
	code := http.StatusOK
	if err := h.Database.Ping(ctx); err != nil {
		h.Log.Warn("readiness: database unavailable", slog.Any("error", err))
		resp.Status, resp.Checks["database"], code = "not_ready", "unavailable", http.StatusServiceUnavailable
	}
	writeJSON(w, code, resp)
}

type componentStatus struct {
	Status  string `json:"status"` // "ok" or "unavailable"
	Version string `json:"version,omitempty"`
}

type workerCounts struct {
	Total  int `json:"total"`
	Online int `json:"online"`
}

type systemStatusResponse struct {
	ControlPlane  componentStatus `json:"control_plane"`
	Database      componentStatus `json:"database"`
	ContextEngine componentStatus `json:"context_engine"`
	Workers       workerCounts    `json:"workers"`
}

func (h *handlers) systemStatus(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	resp := systemStatusResponse{
		ControlPlane:  componentStatus{Status: "ok", Version: version.Version},
		Database:      componentStatus{Status: "ok"},
		ContextEngine: componentStatus{Status: "ok"},
	}
	if err := h.Database.Ping(ctx); err != nil {
		resp.Database.Status = "unavailable"
	}
	if err := h.ContextEngine.Health(ctx); err != nil {
		resp.ContextEngine.Status = "unavailable"
	}
	if resp.Database.Status == "ok" {
		views, err := h.Workers.List(ctx, accountID(r))
		if err != nil {
			h.Log.Error("system status: list workers", slog.Any("error", err))
		}
		resp.Workers.Total = len(views)
		for _, v := range views {
			if v.Status == worker.StatusOnline {
				resp.Workers.Online++
			}
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

// workerJSON is the public representation of a worker. It is a separate type
// so API shape can evolve independently of the domain model.
type workerJSON struct {
	ID string `json:"id"`
	// DisplayName is the name to show: the owner's name, otherwise HostName.
	DisplayName     string       `json:"display_name"`
	HostName        string       `json:"host_name"`
	Name            *string      `json:"name"`
	Icon            *iconJSON    `json:"icon"`
	Tags            []string     `json:"tags"`
	Notes           *string      `json:"notes"`
	View            viewJSON     `json:"view"`
	Status          string       `json:"status"`
	OS              string       `json:"os"`
	Architecture    string       `json:"architecture"`
	WorkerVersion   string       `json:"worker_version"`
	Capabilities    capsJSON     `json:"capabilities"`
	FirstSeenAt     time.Time    `json:"first_seen_at"`
	LastConnectedAt time.Time    `json:"last_connected_at"`
	Session         *sessionJSON `json:"session"`
	// Only on GET /api/v1/workers/{id}, when terminal routes are served.
	*terminals.WorkerTerminals
	// Only on GET /api/v1/workers/{id}, when file browser routes are served.
	*FileBrowserState
	// Only on GET /api/v1/workers/{id}, when context slot routes are served.
	*ContextSlotState
	// Only on GET /api/v1/workers/{id}, when update control is served.
	*UpdateState
	// Only on GET /api/v1/workers/{id}, when update control is served (D-088).
	*UsageReaderState
	// On the list and on GET /api/v1/workers/{id}, when usage is served.
	*UsageState
	// On the list and on GET /api/v1/workers/{id}, when runs are served.
	*RunsState
}

// RunsState is what the worker's live connection offers for supervised
// runs (plan task A9, CB4): null while the worker is offline.
type RunsState struct {
	SupervisedRuns *runs.WorkerRunsJSON `json:"supervised_runs"`
}

// UsageState is the worker's latest AI usage report (D-053): null until the
// worker has sent one since the control plane started.
type UsageState struct {
	Usage *usage.JSON `json:"usage"`
}

// UpdateState is the worker's update status (D-056): null while the worker
// is offline.
type UpdateState struct {
	Update *updates.InfoJSON `json:"update"`
}

// UsageReaderState is where the worker stands on CodeBurn, for Install
// CodeBurn (D-088): null while the worker is offline or cannot install it.
type UsageReaderState struct {
	UsageReader *updates.ReaderJSON `json:"usage_reader"`
}

// FileBrowserState says whether the worker's connection serves the file
// browser (D-047): null while the worker is offline.
type FileBrowserState struct {
	FileBrowser *bool `json:"file_browser"`
}

// ContextSlotState says whether the worker's connection takes files for a
// project's context slot (D-069): null while the worker is offline.
type ContextSlotState struct {
	ContextSlot *bool `json:"context_slot"`
}

// viewJSON is the owner's last selected tab and panel on the worker's page
// (D-078); null when not set.
type viewJSON struct {
	Tab   *string `json:"tab"`
	Panel *string `json:"panel"`
}

type iconJSON struct {
	Glyph string `json:"glyph"`
	Color string `json:"color"`
}

type capsJSON struct {
	Agents      []string `json:"agents"`
	Features    []string `json:"features"`
	CPUCount    uint32   `json:"cpu_count"`
	MemoryBytes uint64   `json:"memory_bytes"`
}

type sessionJSON struct {
	ID              string     `json:"id"`
	ProtocolVersion string     `json:"protocol_version"`
	StartedAt       time.Time  `json:"started_at"`
	LastHeartbeatAt time.Time  `json:"last_heartbeat_at"`
	EndedAt         *time.Time `json:"ended_at"`
	EndReason       string     `json:"end_reason,omitempty"`
}

func toJSON(v workers.View) workerJSON {
	c := v.Worker.Capabilities
	out := workerJSON{
		ID: v.Worker.ID, DisplayName: v.Worker.ShownName(), HostName: v.Worker.DisplayName, Status: string(v.Status),
		OS: v.Worker.OS, Architecture: v.Worker.Architecture, WorkerVersion: v.Worker.WorkerVersion,
		Capabilities: capsJSON{Agents: nonNil(c.Agents), Features: nonNil(c.Features), CPUCount: c.CPUCount, MemoryBytes: c.MemoryBytes},
		FirstSeenAt:  v.Worker.FirstSeenAt, LastConnectedAt: v.Worker.LastConnectedAt,
	}
	if v.Worker.Name != "" {
		out.Name = &v.Worker.Name
	}
	if icon, ok := worker.ParseIcon(v.Worker.Icon); ok {
		out.Icon = &iconJSON{Glyph: icon.Glyph, Color: icon.Color}
	}
	out.Tags = nonNil(v.Worker.Tags)
	if v.Worker.Notes != "" {
		out.Notes = &v.Worker.Notes
	}
	if v.Worker.ViewTab != "" {
		out.View.Tab = &v.Worker.ViewTab
	}
	if v.Worker.ViewPanel != "" {
		out.View.Panel = &v.Worker.ViewPanel
	}
	if s := v.Session; s != nil {
		out.Session = &sessionJSON{
			ID: s.ID, ProtocolVersion: s.ProtocolVersion, StartedAt: s.StartedAt,
			LastHeartbeatAt: s.LastHeartbeatAt, EndedAt: s.EndedAt, EndReason: string(s.EndReason),
		}
	}
	return out
}

type listWorkersResponse struct {
	Workers []workerJSON `json:"workers"`
}

func (h *handlers) listWorkers(w http.ResponseWriter, r *http.Request) {
	views, err := h.Workers.List(r.Context(), accountID(r))
	if err != nil {
		h.internalError(w, "list workers", err)
		return
	}
	resp := listWorkersResponse{Workers: make([]workerJSON, len(views))}
	for i, v := range views {
		resp.Workers[i] = toJSON(v)
		if h.Runs != nil {
			resp.Workers[i].RunsState = &RunsState{SupervisedRuns: h.Runs.WorkerRuns(v.Worker.ID)}
		}
		if h.Usage != nil {
			resp.Workers[i].UsageState = &UsageState{Usage: h.Usage.View(v.Worker.ID)}
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

func (h *handlers) getWorker(w http.ResponseWriter, r *http.Request) {
	v, err := h.Workers.Get(r.Context(), r.PathValue("id"), accountID(r))
	if errors.Is(err, store.ErrNotFound) {
		problem(w, http.StatusNotFound, "Not Found", "no worker with that id")
		return
	}
	if err != nil {
		h.internalError(w, "get worker", err)
		return
	}
	out := toJSON(v)
	if h.Terminals != nil {
		t := h.Terminals.WorkerTerminals(v.Worker.ID)
		out.WorkerTerminals = &t
	}
	if h.Files != nil {
		out.FileBrowserState = &FileBrowserState{FileBrowser: h.Files.Supported(v.Worker.ID)}
	}
	if h.ContextSlot != nil {
		out.ContextSlotState = &ContextSlotState{ContextSlot: h.ContextSlot.Supported(v.Worker.ID)}
	}
	if h.Updates != nil {
		out.UpdateState = &UpdateState{Update: h.Updates.Info(v.Worker.ID)}
		out.UsageReaderState = &UsageReaderState{UsageReader: h.Updates.Reader(v.Worker.ID)}
	}
	if h.Usage != nil {
		out.UsageState = &UsageState{Usage: h.Usage.View(v.Worker.ID)}
	}
	if h.Runs != nil {
		out.RunsState = &RunsState{SupervisedRuns: h.Runs.WorkerRuns(v.Worker.ID)}
	}
	writeJSON(w, http.StatusOK, out)
}

// updateWorkerRequest is a PATCH body: a field left out is unchanged, and
// null clears it, so each is kept raw until it is known which it was.
type updateWorkerRequest struct {
	Name  json.RawMessage `json:"name"`
	Icon  json.RawMessage `json:"icon"`
	Tags  json.RawMessage `json:"tags"`
	Notes json.RawMessage `json:"notes"`
}

// maxUpdateWorkerBody leaves room for 4000 characters of notes even if
// every one is sent as a \uXXXX surrogate pair.
const maxUpdateWorkerBody = 64 << 10

func (h *handlers) updateWorker(w http.ResponseWriter, r *http.Request) {
	var req updateWorkerRequest
	if !readJSONMax(w, r, &req, maxUpdateWorkerBody) {
		return
	}
	var u workers.Update
	if req.Name != nil {
		var name *string
		if err := json.Unmarshal(req.Name, &name); err != nil {
			problem(w, http.StatusBadRequest, "Bad Request", "name must be a string or null")
			return
		}
		if name == nil {
			name = new(string)
		} else if strings.TrimSpace(*name) == "" {
			problem(w, http.StatusBadRequest, "Bad Request", "name must not be empty; send null to use the host name")
			return
		}
		u.Name = name
	}
	if req.Icon != nil {
		var icon *iconJSON
		if err := json.Unmarshal(req.Icon, &icon); err != nil {
			problem(w, http.StatusBadRequest, "Bad Request", "icon must be an object with glyph and color, or null")
			return
		}
		u.Icon = &worker.Icon{}
		if icon != nil {
			*u.Icon = worker.Icon{Glyph: icon.Glyph, Color: icon.Color}
			if *u.Icon == (worker.Icon{}) {
				problem(w, http.StatusBadRequest, "Bad Request", worker.ErrInvalidIcon.Error())
				return
			}
		}
	}
	if req.Tags != nil {
		// null clears the tags, like [].
		var tags []string
		if err := json.Unmarshal(req.Tags, &tags); err != nil {
			problem(w, http.StatusBadRequest, "Bad Request", "tags must be an array of strings, or null")
			return
		}
		u.Tags = &tags
	}
	if req.Notes != nil {
		// null clears the notes, like "".
		var notes *string
		if err := json.Unmarshal(req.Notes, &notes); err != nil {
			problem(w, http.StatusBadRequest, "Bad Request", "notes must be a string or null")
			return
		}
		if notes == nil {
			notes = new(string)
		}
		u.Notes = notes
	}
	v, err := h.Workers.Update(r.Context(), r.PathValue("id"), accountID(r), u)
	switch {
	case errors.Is(err, store.ErrNotFound):
		problem(w, http.StatusNotFound, "Not Found", "no worker with that id")
	case errors.Is(err, worker.ErrInvalidName), errors.Is(err, worker.ErrInvalidIcon),
		errors.Is(err, worker.ErrInvalidTag), errors.Is(err, worker.ErrTooManyTags), errors.Is(err, worker.ErrInvalidNotes):
		problem(w, http.StatusBadRequest, "Bad Request", err.Error())
	case err != nil:
		h.internalError(w, "update worker", err)
	default:
		writeJSON(w, http.StatusOK, toJSON(v))
	}
}

// maxViewBody bounds PUT /api/v1/workers/{id}/view: two short strings.
const maxViewBody = 1 << 10

// putWorkerView serves PUT /api/v1/workers/{id}/view (D-078): the owner's
// last selected tab and panel, so any device opens the page there. A field
// left out or null clears it. 204; not recorded in the ledger.
func (h *handlers) putWorkerView(w http.ResponseWriter, r *http.Request) {
	var req viewJSON
	if !readJSONMax(w, r, &req, maxViewBody) {
		return
	}
	var tab, panel string
	if req.Tab != nil {
		tab = *req.Tab
	}
	if req.Panel != nil {
		panel = *req.Panel
	}
	err := h.Workers.SetView(r.Context(), r.PathValue("id"), accountID(r), tab, panel)
	switch {
	case errors.Is(err, store.ErrNotFound):
		problem(w, http.StatusNotFound, "Not Found", "no worker with that id")
	case errors.Is(err, worker.ErrInvalidViewTab), errors.Is(err, worker.ErrInvalidViewPanel):
		problem(w, http.StatusBadRequest, "Bad Request", err.Error())
	case err != nil:
		h.internalError(w, "set worker view", err)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

func notImplemented(w http.ResponseWriter, _ *http.Request) {
	problem(w, http.StatusNotImplemented, "Not Implemented", "this API is reserved and not implemented yet")
}

func (h *handlers) internalError(w http.ResponseWriter, op string, err error) {
	h.Log.Error(op, slog.Any("error", err))
	problem(w, http.StatusInternalServerError, "Internal Server Error", "")
}

// problem writes an RFC 9457 problem details response.
func problem(w http.ResponseWriter, code int, title, detail string) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]any{"type": "about:blank", "title": title, "status": code, "detail": detail})
}

// problemCode is problem with a machine-readable code.
func problemCode(w http.ResponseWriter, status int, title, code, detail string) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"type": "about:blank", "title": title, "status": status, "code": code, "detail": detail})
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}
