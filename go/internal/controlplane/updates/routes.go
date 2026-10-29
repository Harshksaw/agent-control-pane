package updates

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/accounts"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/store"
)

// The routes (D-056), owner-only like every worker route:
//
//	POST /api/v1/workers/{id}/update/check    ask the worker to look for an update
//	POST /api/v1/workers/{id}/update/install  ask it to install a newer offered release
//
// Both answer with the worker's update status. Nothing is cached.

// Endpoints serves the routes.
type Endpoints struct {
	svc *Service
	log *slog.Logger
}

// NewEndpoints returns the routes over svc.
func NewEndpoints(svc *Service, log *slog.Logger) *Endpoints {
	return &Endpoints{svc: svc, log: log}
}

// Info is the worker read model's update: nil while the worker is offline.
func (e *Endpoints) Info(workerID string) *InfoJSON {
	i := e.svc.Info(workerID)
	if i == nil {
		return nil
	}
	j := ToJSON(*i)
	return &j
}

// InfoJSON is UpdateInfo in the OpenAPI document.
type InfoJSON struct {
	Supported      bool       `json:"supported"`
	State          string     `json:"state"`
	CurrentVersion string     `json:"current_version"`
	OfferedVersion string     `json:"offered_version"`
	Reason         string     `json:"reason"`
	AutoUpdate     bool       `json:"auto_update"`
	ReportedAt     *time.Time `json:"reported_at"`
}

// ToJSON is the JSON form of i.
func ToJSON(i Info) InfoJSON {
	j := InfoJSON{
		Supported: i.Supported, State: string(i.State), CurrentVersion: i.CurrentVersion,
		OfferedVersion: i.OfferedVersion, Reason: i.Reason, AutoUpdate: i.AutoUpdate,
	}
	if !i.ReportedAt.IsZero() {
		t := i.ReportedAt.UTC()
		j.ReportedAt = &t
	}
	return j
}

// Check serves POST /api/v1/workers/{id}/update/check.
func (e *Endpoints) Check(w http.ResponseWriter, r *http.Request) { e.command(w, r, Check) }

// Install serves POST /api/v1/workers/{id}/update/install.
func (e *Endpoints) Install(w http.ResponseWriter, r *http.Request) { e.command(w, r, Install) }

func (e *Endpoints) command(w http.ResponseWriter, r *http.Request, mode Mode) {
	info, err := e.svc.Command(r.Context(), accountID(r), r.PathValue("id"), mode)
	if err != nil {
		e.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, ToJSON(info))
}

func (e *Endpoints) fail(w http.ResponseWriter, err error) {
	type mapping struct {
		err    error
		status int
		code   string
	}
	for _, m := range []mapping{
		{store.ErrNotFound, http.StatusNotFound, "not_found"},
		{ErrWorkerOffline, http.StatusConflict, "worker_offline"},
		{ErrNotSupported, http.StatusConflict, "not_supported"},
		{ErrBusy, http.StatusConflict, "busy"},
		{ErrQueueFull, http.StatusServiceUnavailable, "worker_busy"},
		{ErrTimeout, http.StatusGatewayTimeout, "worker_timeout"},
	} {
		if errors.Is(err, m.err) {
			detail := err.Error()
			if errors.Is(err, store.ErrNotFound) {
				detail = "no worker with that id"
			}
			problem(w, m.status, http.StatusText(m.status), m.code, detail)
			return
		}
	}
	if errors.Is(err, context.Canceled) {
		return // the browser went away
	}
	e.log.Error("update request", slog.Any("error", err))
	problem(w, http.StatusInternalServerError, "Internal Server Error", "internal", "")
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// problem writes an RFC 9457 problem with the machine-readable code member
// the dashboard switches on.
func problem(w http.ResponseWriter, status int, title, code, detail string) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"type": "about:blank", "title": title, "status": status, "code": code, "detail": detail})
}

func accountID(r *http.Request) string {
	a, _ := accounts.FromContext(r.Context())
	return a.ID
}
