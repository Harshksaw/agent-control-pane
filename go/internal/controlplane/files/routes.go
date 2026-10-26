package files

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"

	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/accounts"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/store"
)

// The file browser's routes (D-047), owner-only like every worker route:
//
//	GET /api/v1/workers/{id}/files?path=                         a folder's entries
//	GET /api/v1/workers/{id}/files/content?path=&allow_sensitive=1   a file's text
//
// Answers are never cached: they hold file names and contents.

// Endpoints serves the file browser's routes.
type Endpoints struct {
	svc *Service
	log *slog.Logger
}

// NewEndpoints returns the routes over svc.
func NewEndpoints(svc *Service, log *slog.Logger) *Endpoints {
	return &Endpoints{svc: svc, log: log}
}

// Supported is the worker read model's file_browser: nil while the worker is
// offline.
func (e *Endpoints) Supported(workerID string) *bool { return e.svc.Supported(workerID) }

// listingJSON is DirectoryListing in the OpenAPI document.
type listingJSON struct {
	Path      string      `json:"path"`
	Root      string      `json:"root"`
	Parent    *string     `json:"parent"`
	Git       *gitJSON    `json:"git"`
	Entries   []entryJSON `json:"entries"`
	Truncated bool        `json:"truncated"`
}

type gitJSON struct {
	RepoRoot    string `json:"repo_root"`
	Branch      string `json:"branch"`
	Head        string `json:"head"`
	Ahead       int32  `json:"ahead"`
	Behind      int32  `json:"behind"`
	HasUpstream bool   `json:"has_upstream"`
	Unavailable bool   `json:"unavailable"`
}

type entryJSON struct {
	Name string `json:"name"`
	// Path is null for an entry with invalid_name: no path reaches it.
	Path          *string    `json:"path"`
	Kind          string     `json:"kind"`
	Size          *uint64    `json:"size"`
	ModifiedAt    *time.Time `json:"modified_at"`
	Git           *string    `json:"git"`
	Ignored       bool       `json:"ignored"`
	Sensitive     bool       `json:"sensitive"`
	OutsideRoot   bool       `json:"outside_root"`
	ChangedInside bool       `json:"changed_inside"`
	InvalidName   bool       `json:"invalid_name"`
}

// contentJSON is FileContent in the OpenAPI document.
type contentJSON struct {
	Path      string  `json:"path"`
	Size      uint64  `json:"size"`
	Binary    bool    `json:"binary"`
	Truncated bool    `json:"truncated"`
	SHA256    string  `json:"sha256"`
	Text      *string `json:"text"`
}

// ListDirectory serves GET /api/v1/workers/{id}/files.
func (e *Endpoints) ListDirectory(w http.ResponseWriter, r *http.Request) {
	q, err := query(r)
	if err != nil {
		e.fail(w, err)
		return
	}
	l, err := e.svc.List(r.Context(), accountID(r), r.PathValue("id"), q.Get("path"))
	if err != nil {
		e.fail(w, err)
		return
	}
	out := listingJSON{Path: l.Path, Root: l.Root, Entries: make([]entryJSON, 0, len(l.Entries)), Truncated: l.Truncated}
	if l.Parent != "" {
		out.Parent = &l.Parent
	}
	if g := l.Git; g != nil {
		out.Git = &gitJSON{RepoRoot: g.RepoRoot, Branch: g.Branch, Head: g.Head, Ahead: g.Ahead, Behind: g.Behind,
			HasUpstream: g.HasUpstream, Unavailable: g.Unavailable}
	}
	for _, en := range l.Entries {
		j := entryJSON{
			Name: en.Name, Kind: en.Kind, Ignored: en.Ignored, Sensitive: en.Sensitive,
			OutsideRoot: en.OutsideRoot, ChangedInside: en.ChangedInside, InvalidName: en.InvalidName,
		}
		if !en.InvalidName {
			p := path.Join(l.Path, en.Name)
			j.Path = &p
		}
		if en.Kind == "file" {
			j.Size = &en.Size
		}
		if !en.Modified.IsZero() {
			j.ModifiedAt = &en.Modified
		}
		if en.Git != "" {
			j.Git = &en.Git
		}
		out.Entries = append(out.Entries, j)
	}
	writeJSON(w, out)
}

// ReadFile serves GET /api/v1/workers/{id}/files/content.
func (e *Endpoints) ReadFile(w http.ResponseWriter, r *http.Request) {
	q, err := query(r)
	if err != nil {
		e.fail(w, err)
		return
	}
	c, err := e.svc.Read(r.Context(), accountID(r), r.PathValue("id"), q.Get("path"), q.Get("allow_sensitive") == "1")
	if err != nil {
		e.fail(w, err)
		return
	}
	out := contentJSON{Path: c.Path, Size: c.Size, Binary: c.Binary, Truncated: c.Truncated, SHA256: c.SHA256}
	if !c.Binary {
		text := strings.ToValidUTF8(string(c.Data), "�")
		out.Text = &text
	}
	writeJSON(w, out)
}

// query parses the request's query, refusing one Go cannot parse (a ";" or
// a bad escape) as an invalid path. r.URL.Query would drop such a pair, and
// a dropped path is the empty one: the projects root.
func query(r *http.Request) (url.Values, error) {
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return nil, fmt.Errorf("%w: the query cannot be parsed", ErrInvalidPath)
	}
	return q, nil
}

// fail answers err with its status and code.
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
		{ErrInvalidPath, http.StatusUnprocessableEntity, "invalid_path"},
		{ErrOutsideRoot, http.StatusUnprocessableEntity, "outside_root"},
		{ErrNotADirectory, http.StatusUnprocessableEntity, "not_a_directory"},
		{ErrNotAFile, http.StatusUnprocessableEntity, "not_a_file"},
		{ErrInvalidName, http.StatusUnprocessableEntity, "invalid_name"},
		{ErrPermissionDenied, http.StatusForbidden, "permission_denied"},
		{ErrTimeout, http.StatusGatewayTimeout, "worker_timeout"},
		{ErrBadReply, http.StatusBadGateway, "worker_error"},
		{ErrWorkerFailed, http.StatusBadGateway, "worker_error"},
		{ErrStuck, http.StatusServiceUnavailable, "files_stuck"},
	} {
		if errors.Is(err, m.err) {
			detail := err.Error()
			if errors.Is(err, store.ErrNotFound) {
				detail = "no worker with that id"
			}
			problemCode(w, m.status, http.StatusText(m.status), m.code, detail)
			return
		}
	}
	if errors.Is(err, context.Canceled) {
		// The browser went away; nobody reads the answer.
		return
	}
	e.log.Error("file browser request", slog.String("error", errorCode(err)))
	problemCode(w, http.StatusInternalServerError, "Internal Server Error", "internal", "")
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(v)
}

// problemCode writes an RFC 9457 problem with the machine-readable code
// member the dashboard switches on.
func problemCode(w http.ResponseWriter, status int, title, code, detail string) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"type": "about:blank", "title": title, "status": status, "code": code, "detail": detail})
}

func accountID(r *http.Request) string {
	a, _ := accounts.FromContext(r.Context())
	return a.ID
}
