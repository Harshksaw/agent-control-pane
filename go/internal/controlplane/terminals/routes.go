package terminals

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/accounts"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/store"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/logging"
)

// Session statuses as the discovery route reports them. The stored status
// column says how the session started; whether it is live comes from
// ended_at, so an ended session always reads "exited".
const (
	apiStatusRunning = "running"
	apiStatusExited  = "exited"
)

// sessionJSON is the public shape of a terminal session
// (protocol/openapi/public/v1/openapi.yaml, TerminalSession).
type sessionJSON struct {
	ID             string     `json:"id"`
	TmuxName       string     `json:"tmux_name"`
	Slot           string     `json:"slot"`
	AgentType      string     `json:"agent_type"`
	WorkspaceDir   string     `json:"workspace_dir"`
	Status         string     `json:"status"`
	StartRequestID string     `json:"start_request_id"`
	StartedAt      time.Time  `json:"started_at"`
	EndedAt        *time.Time `json:"ended_at"`
}

type listSessionsResponse struct {
	Sessions []sessionJSON `json:"sessions"`
}

func toSessionJSON(r store.TerminalSessionRecord) sessionJSON {
	status := apiStatusRunning
	if !r.Live() {
		status = apiStatusExited
	}
	return sessionJSON{
		ID: r.ID, TmuxName: r.TmuxName, Slot: slotOf(r.TmuxName, r.Role), AgentType: r.AgentType,
		WorkspaceDir: r.WorkspaceDir, Status: status, StartRequestID: r.StartRequestID,
		StartedAt: r.StartedAt, EndedAt: r.EndedAt,
	}
}

// ListForWorker serves GET /api/v1/workers/{id}/sessions: the worker's
// terminal sessions, live and ended, newest first. A worker the caller does
// not own, or that does not exist, is a 404.
func (e *Endpoints) ListForWorker(w http.ResponseWriter, r *http.Request) {
	workerID := r.PathValue("id")
	recs, err := e.svc.ListOwned(r.Context(), workerID, accountID(r))
	if errors.Is(err, store.ErrNotFound) {
		problem(w, http.StatusNotFound, "Not Found", "no worker with that id")
		return
	}
	if err != nil {
		e.log.Error("list terminal sessions", slog.String(logging.WorkerID, workerID), slog.Any("error", err))
		problem(w, http.StatusInternalServerError, "Internal Server Error", "")
		return
	}
	resp := listSessionsResponse{Sessions: make([]sessionJSON, len(recs))}
	for i, rec := range recs {
		resp.Sessions[i] = toSessionJSON(rec)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(resp)
}

// accountID is the signed-in account's id, which the API's session check put
// in the context, or empty if there is none.
func accountID(r *http.Request) string {
	a, _ := accounts.FromContext(r.Context())
	return a.ID
}
