package api

import (
	"errors"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/store"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/workers"
	"github.com/Harshksaw/agent-control-pane/go/internal/domain/worker"
)

// Joining workers (design §4.3, §6):
//
//	POST /api/v1/join-codes            session → {code, expires_at, command}
//	POST /api/v1/workers/join          {code, worker_id, display_name, os, architecture} → {worker_id, secret}
//	POST /api/v1/workers/{id}/revoke   session, owner → 204

type joinCodeJSON struct {
	Code      string    `json:"code"`
	ExpiresAt time.Time `json:"expires_at"`
	Command   string    `json:"command"`
}

type joinRequest struct {
	Code         string `json:"code"`
	WorkerID     string `json:"worker_id"`
	DisplayName  string `json:"display_name"`
	OS           string `json:"os"`
	Architecture string `json:"architecture"`
}

type joinedJSON struct {
	WorkerID string `json:"worker_id"`
	Secret   string `json:"secret"`
}

func (h *handlers) createJoinCode(w http.ResponseWriter, r *http.Request) {
	c, err := h.Workers.CreateJoinCode(r.Context(), accountID(r))
	if err != nil {
		h.internalError(w, "create join code", err)
		return
	}
	writeJSON(w, http.StatusCreated, joinCodeJSON{
		Code: c.Code, ExpiresAt: c.ExpiresAt,
		Command: joinCommand(h.publicHost(r), c.Code, h.DownloadURL),
	})
}

func (h *handlers) joinWorker(w http.ResponseWriter, r *http.Request) {
	var req joinRequest
	if !readJSON(w, r, &req) {
		return
	}
	j, err := h.Workers.Join(r.Context(), workers.JoinRequest{
		Code: req.Code, WorkerID: req.WorkerID, DisplayName: req.DisplayName, OS: req.OS, Architecture: req.Architecture,
	}, clientIP(r))
	switch {
	case errors.Is(err, worker.ErrInvalidWorkerID), errors.Is(err, worker.ErrMissingPlatform):
		problem(w, http.StatusBadRequest, "Bad Request", err.Error())
	case errors.Is(err, workers.ErrInvalidJoinCode):
		problem(w, http.StatusNotFound, "Not Found", err.Error())
	case errors.Is(err, workers.ErrWorkerOwnedElsewhere):
		problem(w, http.StatusForbidden, "Forbidden", err.Error())
	case errors.Is(err, workers.ErrJoinRateLimited):
		w.Header().Set("Retry-After", strconv.Itoa(int((15 * time.Minute).Seconds())))
		problem(w, http.StatusTooManyRequests, "Too Many Requests", err.Error())
	case err != nil:
		h.internalError(w, "join worker", err)
	default:
		// A re-join revoked the worker's old secret; a connection still
		// using it must not outlive that.
		if h.Connections != nil {
			h.Connections.Disconnect(j.WorkerID)
		}
		writeJSON(w, http.StatusOK, joinedJSON{WorkerID: j.WorkerID, Secret: j.Secret})
	}
}

func (h *handlers) revokeWorker(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	err := h.Workers.Revoke(r.Context(), id, accountID(r))
	if errors.Is(err, store.ErrNotFound) {
		problem(w, http.StatusNotFound, "Not Found", "no worker with that id")
		return
	}
	if err != nil {
		h.internalError(w, "revoke worker", err)
		return
	}
	if h.Connections != nil {
		h.Connections.Disconnect(id)
	}
	if h.Usage != nil {
		h.Usage.Forget(id)
	}
	w.WriteHeader(http.StatusNoContent)
}

// removeWorker removes an offline worker (D-060): it leaves the fleet,
// cannot connect, and comes back if it joins again.
func (h *handlers) removeWorker(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	err := h.Workers.Remove(r.Context(), id, accountID(r))
	switch {
	case errors.Is(err, store.ErrNotFound):
		problem(w, http.StatusNotFound, "Not Found", "no worker with that id")
		return
	case errors.Is(err, workers.ErrWorkerOnline):
		problemCode(w, http.StatusConflict, "Conflict", "worker_online",
			"the worker is connected: stop ro-worker on the machine, or revoke it, to remove it")
		return
	case errors.Is(err, workers.ErrExecutionsUnended):
		problemCode(w, http.StatusConflict, "Conflict", "executions_unended", "a run on the worker has not ended")
		return
	case err != nil:
		h.internalError(w, "remove worker", err)
		return
	}
	// A connection that raced the removal is refused by its hello; one
	// that got in first was seen as online. Disconnect anyway, as Revoke.
	if h.Connections != nil {
		h.Connections.Disconnect(id)
	}
	if h.Usage != nil {
		h.Usage.Forget(id)
	}
	w.WriteHeader(http.StatusNoContent)
}

// publicHost is the host the browser used, for the join command. Behind the
// dashboard's proxy (a loopback peer, as in clientIP) that is the
// X-Forwarded-Host the proxy set, if it is a plain host[:port] that
// RO_WEB_ORIGINS allows; otherwise the request's own Host. Next.js passes a
// client's X-Forwarded-Host through, and the result is pasted into a shell,
// so an unchecked value could smuggle a command into it.
func (h *handlers) publicHost(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		fwd := strings.TrimSpace(strings.Split(r.Header.Get("X-Forwarded-Host"), ",")[0])
		if plainHost(fwd) && originAllowed("https://"+fwd, r.Host, h.WebOrigins) {
			return fwd
		}
	}
	if plainHost(r.Host) {
		return r.Host
	}
	// Go accepts a Host header with shell syntax in it; never echo one.
	return "CONTROL_PLANE_HOST"
}

// joinCommand is the command the dashboard shows. With a download URL it is
// the one-command installer, which installs ro-worker, joins and starts it;
// the installer joins the server it was published by. Otherwise it is
// `ro-worker join`, for a machine that already has the binary. host is a
// plain host[:port]; an IPv6 address is quoted, since a shell would read its
// brackets as a glob.
func joinCommand(host, code, downloadURL string) string {
	if downloadURL != "" {
		return "curl -fsSL " + downloadURL + "/install.sh | sh -s -- --code " + code
	}
	server := "https://" + host
	if strings.ContainsAny(host, "[]") {
		server = "'" + server + "'"
	}
	return "ro-worker join --server " + server + " --code " + code
}

// plainHost reports whether s is non-empty and only has the characters of a
// host name, an IP address and a port.
func plainHost(s string) bool {
	allowed := func(c rune) bool {
		return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.ContainsRune(".-:[]", c)
	}
	return s != "" && !strings.ContainsFunc(s, func(c rune) bool { return !allowed(c) })
}
