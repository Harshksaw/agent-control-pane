package updates

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/accounts"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/store"
)

// The routes (D-056), owner-only like every worker route:
//
//	POST /api/v1/workers/{id}/update/check    ask the worker to look for an update
//	POST /api/v1/workers/{id}/update/install  ask it to install a newer offered release
//	PUT  /api/v1/workers/{id}/update/auto     {"enabled": bool}: turn auto-update on or off (D-057)
//	POST /api/v1/workers/{id}/restart         ask it to restart (D-057)
//	POST /api/v1/workers/{id}/usage/reader/install  ask it to install CodeBurn (D-089)
//
// The update routes answer with the worker's update status; the restart and
// the CodeBurn install answer 202 with their request id once the worker has
// accepted. Nothing is cached.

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

// Reader is the worker read model's usage_reader: nil while the worker is
// offline or cannot install CodeBurn (D-089).
func (e *Endpoints) Reader(workerID string) *ReaderJSON {
	i := e.svc.Reader(workerID)
	if i == nil {
		return nil
	}
	j := ReaderJSON{
		State: string(i.State), InstalledVersion: i.InstalledVersion, OfferedVersion: i.OfferedVersion,
		NpmAvailable: i.NpmAvailable, Reason: i.Reason,
	}
	if !i.ReportedAt.IsZero() {
		t := i.ReportedAt.UTC()
		j.ReportedAt = &t
	}
	return &j
}

// ReaderJSON is UsageReaderInfo in the OpenAPI document.
type ReaderJSON struct {
	State            string     `json:"state"`
	InstalledVersion string     `json:"installed_version"`
	OfferedVersion   string     `json:"offered_version"`
	NpmAvailable     bool       `json:"npm_available"`
	Reason           string     `json:"reason"`
	ReportedAt       *time.Time `json:"reported_at"`
}

// InfoJSON is UpdateInfo in the OpenAPI document.
type InfoJSON struct {
	Supported        bool       `json:"supported"`
	State            string     `json:"state"`
	CurrentVersion   string     `json:"current_version"`
	OfferedVersion   string     `json:"offered_version"`
	Reason           string     `json:"reason"`
	AutoUpdate       bool       `json:"auto_update"`
	AutoUpdateLocked bool       `json:"auto_update_locked"`
	CanSetAutoUpdate bool       `json:"can_set_auto_update"`
	CanRestart       bool       `json:"can_restart"`
	ReportedAt       *time.Time `json:"reported_at"`
}

// ToJSON is the JSON form of i.
func ToJSON(i Info) InfoJSON {
	j := InfoJSON{
		Supported: i.Supported, State: string(i.State), CurrentVersion: i.CurrentVersion,
		OfferedVersion: i.OfferedVersion, Reason: i.Reason, AutoUpdate: i.AutoUpdate,
		AutoUpdateLocked: i.AutoUpdateLocked, CanSetAutoUpdate: i.CanSetAutoUpdate, CanRestart: i.CanRestart,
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

// maxAutoBody bounds PUT /update/auto's body, {"enabled": true}.
const maxAutoBody = 1 << 10

// AutoUpdate serves PUT /api/v1/workers/{id}/update/auto.
func (e *Endpoints) AutoUpdate(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Enabled *bool `json:"enabled"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxAutoBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil || body.Enabled == nil {
		problem(w, http.StatusBadRequest, "Bad Request", "bad_request", `request body must be {"enabled": true} or {"enabled": false}`)
		return
	}
	mode := AutoUpdateOff
	if *body.Enabled {
		mode = AutoUpdateOn
	}
	e.command(w, r, mode)
}

type restartJSON struct {
	RequestID string `json:"request_id"`
}

// Restart serves POST /api/v1/workers/{id}/restart: 202 once the worker has
// accepted, 409 busy with its reason when it refuses.
func (e *Endpoints) Restart(w http.ResponseWriter, r *http.Request) {
	id, err := e.svc.Restart(r.Context(), accountID(r), r.PathValue("id"))
	if err != nil {
		e.fail(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, restartJSON{RequestID: id})
}

// InstallUsageReader serves POST /api/v1/workers/{id}/usage/reader/install:
// 202 once the worker has started installing CodeBurn, 409 refused with its
// reason when it will not (D-089).
func (e *Endpoints) InstallUsageReader(w http.ResponseWriter, r *http.Request) {
	id, err := e.svc.InstallUsageReader(r.Context(), accountID(r), r.PathValue("id"))
	if err != nil {
		e.fail(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, restartJSON{RequestID: id})
}

func (e *Endpoints) fail(w http.ResponseWriter, err error) {
	var refused *RefusedError
	if errors.As(err, &refused) {
		problem(w, http.StatusConflict, http.StatusText(http.StatusConflict), "busy", refused.Reason)
		return
	}
	var notInstalled *ReaderInstallRefusedError
	if errors.As(err, &notInstalled) {
		problem(w, http.StatusConflict, http.StatusText(http.StatusConflict), "refused", notInstalled.Reason)
		return
	}
	if errors.Is(err, ErrTooSoon) {
		w.Header().Set("Retry-After", strconv.Itoa(int(RestartEvery/time.Second)))
	}
	type mapping struct {
		err    error
		status int
		code   string
	}
	for _, m := range []mapping{
		{store.ErrNotFound, http.StatusNotFound, "not_found"},
		{ErrWorkerOffline, http.StatusConflict, "worker_offline"},
		{ErrNotSupported, http.StatusConflict, "not_supported"},
		{ErrSettingNotSupported, http.StatusConflict, "not_supported"},
		{ErrRestartNotSupported, http.StatusConflict, "not_supported"},
		{ErrReaderNotSupported, http.StatusConflict, "not_supported"},
		{ErrLocked, http.StatusConflict, "locked"},
		{ErrBusy, http.StatusConflict, "busy"},
		{ErrTooSoon, http.StatusTooManyRequests, "too_soon"},
		{ErrNotSaved, http.StatusBadGateway, "not_saved"},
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
