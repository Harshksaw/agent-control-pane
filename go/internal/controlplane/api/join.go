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
		Command: "ro-worker join --server https://" + h.publicHost(r) + " --code " + c.Code,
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
	return r.Host
}

// plainHost reports whether s is non-empty and only has the characters of a
// host name, an IP address and a port.
func plainHost(s string) bool {
	allowed := func(c rune) bool {
		return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.ContainsRune(".-:[]", c)
	}
	return s != "" && !strings.ContainsFunc(s, func(c rune) bool { return !allowed(c) })
}
