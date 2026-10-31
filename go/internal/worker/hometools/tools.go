package hometools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/ids"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/files"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/projects"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/session"
)

const (
	// listWait bounds git for one list_projects.
	listWait = 20 * time.Second
	// gitAtOnce is how many repositories list_projects asks git about at
	// once.
	gitAtOnce = 8
	// MaxReason is the most characters end_agent's reason may hold.
	MaxReason = 200
)

// Slots is what the tools read of the worker's tabs. *session.Manager
// implements it.
type Slots interface {
	Home
	Agents(ctx context.Context) []session.Agent
}

// Tools answers the Home agent's tool calls (spec §4.5): the worker's
// projects and agents itself, open and end through the control plane.
type Tools struct {
	Slots    Slots
	Roots    projects.Roots
	Files    *files.Service
	Commands *Commands
}

// Handle implements Handler.
func (t *Tools) Handle(ctx context.Context, tool string, args json.RawMessage) (any, error) {
	switch tool {
	case ToolListProjects:
		return t.listProjects(ctx), nil
	case ToolListAgents:
		return t.listAgents(ctx), nil
	case ToolOpenAgent:
		var a OpenArgs
		if err := decode(args, &a); err != nil {
			return nil, err
		}
		return t.open(ctx, a)
	case ToolEndAgent:
		var a EndArgs
		if err := decode(args, &a); err != nil {
			return nil, err
		}
		return t.end(ctx, a)
	case ToolRequestStatus:
		var a StatusArgs
		if err := decode(args, &a); err != nil {
			return nil, err
		}
		return t.status(ctx, a)
	}
	return nil, fmt.Errorf("there is no tool %q", tool)
}

func decode(args json.RawMessage, v any) error {
	if err := json.Unmarshal(args, v); err != nil {
		return errors.New("malformed arguments")
	}
	return nil
}

func (t *Tools) listProjects(ctx context.Context) Projects {
	list, truncated := t.Roots.List()
	agents := t.Slots.Agents(ctx)
	out := Projects{Root: t.Roots.Root(), Projects: make([]Project, len(list)), Truncated: truncated}
	ctx, cancel := context.WithTimeout(ctx, listWait)
	defer cancel()
	var wg sync.WaitGroup
	sem := make(chan struct{}, gitAtOnce)
	for i, p := range list {
		out.Projects[i] = Project{Path: p.Path, Git: p.Git}
		for _, a := range agents {
			if a.Slot != "home" && a.SessionID != "" && within(p.Path, a.Dir) {
				out.Projects[i].Agents = append(out.Projects[i].Agents, a.SessionID)
			}
		}
		if !p.Git {
			continue
		}
		wg.Add(1)
		go func(pr *Project) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				pr.GitUnavailable = true
				return
			}
			sum, ok := t.Files.Summary(ctx, pr.Path)
			if !ok || sum.Unavailable {
				pr.GitUnavailable = ok
				return
			}
			pr.Branch, pr.Changes = sum.Branch, sum.Changes
			pr.Ahead, pr.Behind, pr.HasUpstream = sum.Ahead, sum.Behind, sum.HasUpstream
			if c := sum.LastCommit; c != nil {
				pr.LastCommit = &Commit{Hash: c.Hash, Subject: c.Subject, Time: c.Time.UTC().Format(time.RFC3339)}
			}
		}(&out.Projects[i])
	}
	wg.Wait()
	return out
}

func (t *Tools) listAgents(ctx context.Context) Agents {
	out := Agents{Agents: []Agent{}}
	for _, a := range t.Slots.Agents(ctx) {
		out.Agents = append(out.Agents, Agent{
			SessionID: a.SessionID, Agent: a.Agent, Folder: a.Dir, Slot: a.Slot,
			State: stateName(a.State), LastOutput: rfc3339(a.LastOutput), Started: rfc3339(a.Started),
		})
	}
	return out
}

func (t *Tools) open(ctx context.Context, a OpenArgs) (Status, error) {
	if a.Agent == "" || a.Folder == "" {
		return Status{}, errors.New("open_agent needs a folder and an agent")
	}
	dir, err := t.Roots.Resolve(a.Folder)
	if err != nil {
		return Status{}, fmt.Errorf("%s is not a folder agents may run in: it must be inside %s", a.Folder, t.Roots.Root())
	}
	return t.command(ctx, &workerv1.HomeCommand{Kind: &workerv1.HomeCommand_Open{
		Open: &workerv1.OpenAgent{AgentType: a.Agent, Directory: dir},
	}})
}

func (t *Tools) end(ctx context.Context, a EndArgs) (Status, error) {
	reason := strings.TrimSpace(a.Reason)
	switch {
	case !ids.Valid(ids.TerminalSession, a.SessionID):
		return Status{}, errors.New("end_agent needs a session id from list_agents")
	case reason == "":
		return Status{}, errors.New("end_agent needs a reason: the owner reads it before choosing")
	case utf8.RuneCountInString(reason) > MaxReason:
		return Status{}, fmt.Errorf("the reason has %d characters; keep it to %d", utf8.RuneCountInString(reason), MaxReason)
	}
	return t.command(ctx, &workerv1.HomeCommand{Kind: &workerv1.HomeCommand_End{
		End: &workerv1.EndAgent{SessionId: a.SessionID, Reason: reason},
	}})
}

func (t *Tools) status(ctx context.Context, a StatusArgs) (Status, error) {
	if !ids.Valid(ids.TerminalRequest, a.RequestID) {
		return Status{}, errors.New("request_status needs a request_id that open_agent or end_agent answered")
	}
	return t.command(ctx, &workerv1.HomeCommand{Kind: &workerv1.HomeCommand_StatusOf{StatusOf: a.RequestID}})
}

// command sends cmd as the Home slot's, and words the answer.
func (t *Tools) command(ctx context.Context, cmd *workerv1.HomeCommand) (Status, error) {
	home, _, err := t.Slots.Home(ctx)
	if err != nil {
		return Status{}, err
	}
	if home == "" {
		return Status{}, errors.New("the Home tab has no session from Run Control yet; try again in a moment")
	}
	cmd.HomeSessionId = home
	r, err := t.Commands.Do(ctx, cmd)
	if err != nil {
		if r != nil {
			return Status{}, fmt.Errorf("%w %s", err, r.GetRequestId())
		}
		return Status{}, err
	}
	s := Status{
		RequestID: r.GetRequestId(), State: resultState(r.GetState()),
		Reason: r.GetReason(), Detail: r.GetDetail(), SessionID: r.GetSessionId(),
	}
	if cmd.GetStatusOf() != "" {
		s.RequestID = cmd.GetStatusOf() // the request asked about
	}
	return s, nil
}

func resultState(s workerv1.HomeCommandResult_State) string {
	switch s {
	case workerv1.HomeCommandResult_STATE_PENDING:
		return "pending"
	case workerv1.HomeCommandResult_STATE_AWAITING_OWNER:
		return "awaiting_owner"
	case workerv1.HomeCommandResult_STATE_DONE:
		return "done"
	case workerv1.HomeCommandResult_STATE_REFUSED:
		return "refused"
	case workerv1.HomeCommandResult_STATE_DENIED:
		return "denied"
	case workerv1.HomeCommandResult_STATE_EXPIRED:
		return "expired"
	}
	return "unknown"
}

func stateName(s workerv1.SessionStatus_State) string {
	switch s {
	case workerv1.SessionStatus_STATE_STARTING:
		return "starting"
	case workerv1.SessionStatus_STATE_RUNNING:
		return "running"
	case workerv1.SessionStatus_STATE_EXITED:
		return "exited"
	}
	return "unknown"
}

func rfc3339(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

// within reports whether path is dir or lies under it.
func within(dir, path string) bool {
	return path == dir || strings.HasPrefix(path, dir+string(filepath.Separator))
}
