package api

import (
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/workers"
	"github.com/Harshksaw/agent-control-pane/go/internal/domain/worker"
)

// Connecting a worker from the browser (D-029 design §4):
//
//	POST /api/v1/workers/connect                       {worker_id, display_name, os, architecture} → {user_code, poll_token, interval, expires_at}
//	POST /api/v1/workers/connect/poll                  {poll_token} → {status, worker_id?, secret?}
//	GET  /api/v1/connect-requests/{code}               session → the machine's details
//	POST /api/v1/connect-requests/{code}/approve       session → 204
//	POST /api/v1/connect-requests/{code}/deny          session → 204
//
// The worker builds the approval link from the server URL it was given:
// <server>/connect?code=<user_code>.

type connectStartedJSON struct {
	UserCode  string    `json:"user_code"`
	PollToken string    `json:"poll_token"`
	Interval  int       `json:"interval"` // seconds
	ExpiresAt time.Time `json:"expires_at"`
}

type connectPollRequest struct {
	PollToken string `json:"poll_token"`
}

type connectPollJSON struct {
	Status   string `json:"status"`
	WorkerID string `json:"worker_id,omitempty"`
	Secret   string `json:"secret,omitempty"`
}

type connectInfoJSON struct {
	UserCode     string    `json:"user_code"`
	DisplayName  string    `json:"display_name"`
	OS           string    `json:"os"`
	Architecture string    `json:"architecture"`
	IP           string    `json:"ip"`
	CreatedAt    time.Time `json:"created_at"`
	ExpiresAt    time.Time `json:"expires_at"`
	// Replaces is null unless approving re-keys one of the caller's workers.
	Replaces *replacedWorkerJSON `json:"replaces"`
}

type replacedWorkerJSON struct {
	WorkerID    string `json:"worker_id"`
	DisplayName string `json:"display_name"`
}

func (h *handlers) startConnect(w http.ResponseWriter, r *http.Request) {
	var req joinRequest // the same machine fields, without a code
	if !readJSON(w, r, &req) {
		return
	}
	s, err := h.Workers.StartConnect(r.Context(), workers.ConnectRequest{
		WorkerID: req.WorkerID, DisplayName: req.DisplayName, OS: req.OS, Architecture: req.Architecture,
	}, clientIP(r))
	switch {
	case errors.Is(err, worker.ErrInvalidWorkerID), errors.Is(err, worker.ErrMissingPlatform):
		problem(w, http.StatusBadRequest, "Bad Request", err.Error())
	case errors.Is(err, workers.ErrConnectRateLimited):
		w.Header().Set("Retry-After", strconv.Itoa(int((15 * time.Minute).Seconds())))
		problem(w, http.StatusTooManyRequests, "Too Many Requests", err.Error())
	case errors.Is(err, workers.ErrConnectBusy):
		w.Header().Set("Retry-After", "60")
		problem(w, http.StatusServiceUnavailable, "Service Unavailable", err.Error())
	case err != nil:
		h.internalError(w, "start connect", err)
	default:
		writeJSON(w, http.StatusCreated, connectStartedJSON{
			UserCode: s.UserCode, PollToken: s.PollToken, Interval: int(s.Interval.Seconds()), ExpiresAt: s.ExpiresAt,
		})
	}
}

func (h *handlers) pollConnect(w http.ResponseWriter, r *http.Request) {
	var req connectPollRequest
	if !readJSON(w, r, &req) {
		return
	}
	p, err := h.Workers.PollConnect(r.Context(), req.PollToken, clientIP(r))
	switch {
	case errors.Is(err, workers.ErrConnectNotFound):
		problem(w, http.StatusNotFound, "Not Found", err.Error())
		return
	case errors.Is(err, workers.ErrWorkerOwnedElsewhere):
		problem(w, http.StatusForbidden, "Forbidden", err.Error())
		return
	case errors.Is(err, workers.ErrJoinRateLimited):
		w.Header().Set("Retry-After", strconv.Itoa(int((15 * time.Minute).Seconds())))
		problem(w, http.StatusTooManyRequests, "Too Many Requests", err.Error())
		return
	case err != nil:
		h.internalError(w, "poll connect", err)
		return
	}
	if p.Status == workers.ConnectApproved && h.Connections != nil {
		// As for /workers/join: a re-join revoked the worker's old secret.
		h.Connections.Disconnect(p.Joined.WorkerID)
	}
	writeJSON(w, http.StatusOK, connectPollJSON{Status: string(p.Status), WorkerID: p.Joined.WorkerID, Secret: p.Joined.Secret})
}

func (h *handlers) getConnectRequest(w http.ResponseWriter, r *http.Request) {
	info, err := h.Workers.ConnectInfo(r.Context(), accountID(r), r.PathValue("code"), clientIP(r))
	if h.connectError(w, "read connect request", err) {
		return
	}
	out := connectInfoJSON{
		UserCode: info.UserCode, DisplayName: info.DisplayName, OS: info.OS, Architecture: info.Architecture,
		IP: info.IP, CreatedAt: info.CreatedAt, ExpiresAt: info.ExpiresAt,
	}
	if info.Replaces != nil {
		out.Replaces = &replacedWorkerJSON{WorkerID: info.Replaces.WorkerID, DisplayName: info.Replaces.DisplayName}
	}
	writeJSON(w, http.StatusOK, out)
}

func (h *handlers) approveConnect(w http.ResponseWriter, r *http.Request) {
	if !h.connectError(w, "approve connect", h.Workers.ApproveConnect(r.Context(), accountID(r), r.PathValue("code"), clientIP(r))) {
		w.WriteHeader(http.StatusNoContent)
	}
}

func (h *handlers) denyConnect(w http.ResponseWriter, r *http.Request) {
	if !h.connectError(w, "deny connect", h.Workers.DenyConnect(r.Context(), accountID(r), r.PathValue("code"), clientIP(r))) {
		w.WriteHeader(http.StatusNoContent)
	}
}

// connectError writes the answer for a failed lookup by user code, and
// reports whether there was one.
func (h *handlers) connectError(w http.ResponseWriter, op string, err error) bool {
	switch {
	case err == nil:
		return false
	case errors.Is(err, workers.ErrConnectNotFound):
		problem(w, http.StatusNotFound, "Not Found", err.Error())
	case errors.Is(err, workers.ErrConnectLookupLimited):
		w.Header().Set("Retry-After", strconv.Itoa(int((15 * time.Minute).Seconds())))
		problem(w, http.StatusTooManyRequests, "Too Many Requests", err.Error())
	default:
		h.internalError(w, op, err)
	}
	return true
}
