package contextslot

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"time"

	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/accounts"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/store"
)

// The context slot's routes (D-069), owner-only like every worker route:
//
//	POST   /api/v1/workers/{id}/context?directory=&name=&allow_sensitive=1   the raw file as the body
//	DELETE /api/v1/workers/{id}/context?directory=&name=
//
// The list is the file browser's: GET /api/v1/workers/{id}/files.

// refusedDrain bounds what the server does with a refused request's body, which
// the handler never reads. Up to 256 KiB of it the server reads on its own, so
// that a small file's client can read the refusal instead of having its
// connection reset, and a body larger than that it leaves. With no deadline, a
// client that declared a little and sent none would hold the connection for
// good, since the server sets no read timeout.
const refusedDrain = 2 * time.Second

// Endpoints serves the context slot's routes.
type Endpoints struct {
	svc *Service
	log *slog.Logger
}

// NewEndpoints returns the routes over svc.
func NewEndpoints(svc *Service, log *slog.Logger) *Endpoints {
	return &Endpoints{svc: svc, log: log}
}

// Supported is the worker read model's context_slot: nil while the worker is
// offline.
func (e *Endpoints) Supported(workerID string) *bool { return e.svc.Supported(workerID) }

// storedJSON is ContextFile in the OpenAPI document.
type storedJSON struct {
	Path         string `json:"path"`
	RelativePath string `json:"relative_path"`
	Name         string `json:"name"`
	Size         uint64 `json:"size"`
	SHA256       string `json:"sha256"`
}

// Upload serves POST /api/v1/workers/{id}/context. The session and origin were
// checked before this ran, and nothing here reads the body until every check
// has passed and the worker is ready for it.
func (e *Endpoints) Upload(w http.ResponseWriter, r *http.Request) {
	rc := http.NewResponseController(w)
	// The first write is the 100 Continue a client may be waiting for, as the
	// body's first read. The answer sets its own below.
	_ = rc.SetWriteDeadline(time.Now().Add(e.svc.Overall() + e.svc.Stall()))
	q := query(r)
	stored, err := e.svc.Upload(r.Context(), accountID(r), r.PathValue("id"), UploadRequest{
		Directory: q.Get("directory"), Name: q.Get("name"), AllowSensitive: q.Get("allow_sensitive") == "1",
		Size: declaredSize(r), Body: http.MaxBytesReader(w, r.Body, MaxFileBytes), SetReadDeadline: rc.SetReadDeadline,
	})
	_ = rc.SetWriteDeadline(time.Now().Add(e.svc.Stall()))
	if err != nil {
		_ = rc.SetReadDeadline(time.Now().Add(refusedDrain))
		e.fail(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, storedJSON{
		Path: stored.Path, RelativePath: SlotDir + "/" + stored.Name, Name: stored.Name, Size: stored.Size, SHA256: stored.SHA256,
	})
}

// Remove serves DELETE /api/v1/workers/{id}/context.
func (e *Endpoints) Remove(w http.ResponseWriter, r *http.Request) {
	q := query(r)
	if err := e.svc.Remove(r.Context(), accountID(r), r.PathValue("id"), q.Get("directory"), q.Get("name")); err != nil {
		e.fail(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusNoContent)
}

// query parses the request's query. One Go cannot parse (a ";" or a bad
// escape) has no directory at all, so it is refused as an invalid path, after
// the ownership check like any other. r.URL.Query would drop just that pair.
func query(r *http.Request) url.Values {
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return nil
	}
	return q
}

// declaredSize is the Content-Length, or -1 without one. Go reads a request with
// no such header and no chunking as an empty body, ContentLength 0, which is not
// the same as saying the file is empty.
func declaredSize(r *http.Request) int64 {
	if r.Header.Get("Content-Length") == "" {
		return -1
	}
	return r.ContentLength
}

// fail answers err with its status and code (the spec's §4.4). The server may
// still be reading a refused body, so every failure has an answer, even if the
// client has gone: nothing here may fall through to an empty 200.
func (e *Endpoints) fail(w http.ResponseWriter, err error) {
	type mapping struct {
		err    error
		status int
		code   string
	}
	for _, m := range []mapping{
		{store.ErrNotFound, http.StatusNotFound, "not_found"},
		{ErrPathNotFound, http.StatusNotFound, "not_found"},
		{ErrWorkerOffline, http.StatusConflict, "worker_offline"},
		{ErrNotSupported, http.StatusConflict, "not_supported"},
		{ErrBusy, http.StatusConflict, "busy"},
		{ErrConfirmSensitive, http.StatusConflict, "confirm_sensitive"},
		{ErrSlotFull, http.StatusConflict, "slot_full"},
		{ErrLengthRequired, http.StatusLengthRequired, "length_required"},
		{ErrTooLarge, http.StatusRequestEntityTooLarge, "too_large"},
		{ErrInvalidPath, http.StatusUnprocessableEntity, "invalid_path"},
		{ErrOutsideRoot, http.StatusUnprocessableEntity, "outside_root"},
		{ErrNotADirectory, http.StatusUnprocessableEntity, "not_a_directory"},
		{ErrInvalidName, http.StatusUnprocessableEntity, "invalid_name"},
		{ErrPermissionDenied, http.StatusForbidden, "permission_denied"},
		{ErrBadReply, http.StatusBadGateway, "worker_error"},
		{ErrWorkerFailed, http.StatusBadGateway, "worker_error"},
		{ErrTimeout, http.StatusGatewayTimeout, "worker_timeout"},
		{ErrNoSpace, http.StatusInsufficientStorage, "no_space"},
		{ErrIncomplete, http.StatusBadRequest, "incomplete_body"},
	} {
		if errors.Is(err, m.err) {
			detail := err.Error()
			if errors.Is(err, store.ErrNotFound) {
				detail = "no worker with that id"
			}
			problem(w, m.status, m.code, detail)
			return
		}
	}
	if errors.Is(err, context.Canceled) {
		problem(w, http.StatusBadRequest, "incomplete_body", ErrIncomplete.Error())
		return
	}
	e.log.Error("context slot request", slog.String("error", errorCode(err)))
	problem(w, http.StatusInternalServerError, "internal", "")
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// problem writes an RFC 9457 problem with the machine-readable code member the
// dashboard switches on.
func problem(w http.ResponseWriter, status int, code, detail string) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"type": "about:blank", "title": http.StatusText(status), "status": status, "code": code, "detail": detail})
}

func accountID(r *http.Request) string {
	a, _ := accounts.FromContext(r.Context())
	return a.ID
}
