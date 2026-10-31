package hometools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/ids"
	"github.com/Harshksaw/agent-control-pane/go/internal/transport/workerws"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/files"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/projects"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/session"
)

// fakeSlots is the worker's tabs as a test sets them.
type fakeSlots struct {
	fakeHome
	agents []session.Agent
}

func (f *fakeSlots) Agents(context.Context) []session.Agent { return f.agents }

// controlPlane answers each HomeCommand the Commands send with answer, or
// not at all when answer is nil, and records them.
type controlPlane struct {
	c      *Commands
	answer func(*workerv1.HomeCommand) *workerv1.HomeCommandResult

	mu   sync.Mutex
	sent []*workerv1.HomeCommand
}

func (p *controlPlane) connect(features ...string) {
	p.c.Connected(features, func(m *workerv1.WorkerMessage) bool {
		cmd := m.GetHomeCommand()
		p.mu.Lock()
		p.sent = append(p.sent, cmd)
		p.mu.Unlock()
		if r := p.answer(cmd); r != nil {
			go p.c.Handle(&workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_HomeCommandResult{HomeCommandResult: r}})
		}
		return true
	})
}

func (p *controlPlane) last() *workerv1.HomeCommand {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.sent) == 0 {
		return nil
	}
	return p.sent[len(p.sent)-1]
}

// pending answers every command pending, echoing its request id.
func pending(cmd *workerv1.HomeCommand) *workerv1.HomeCommandResult {
	return &workerv1.HomeCommandResult{RequestId: cmd.GetRequestId(), State: workerv1.HomeCommandResult_STATE_PENDING}
}

// tree is a projects root holding a git repository with an agent in it, a
// plain folder, and a repository with nothing committed.
func tree(t *testing.T) (root string, tools *Tools, slots *fakeSlots, cp *controlPlane) {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root = filepath.Join(base, "projects")
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Fatal(err)
	}
	shop := filepath.Join(root, "shop")
	gitDo(t, root, "init", "-q", shop)
	writeFile(t, filepath.Join(shop, "README.md"), "shop\n")
	gitDo(t, shop, "add", "README.md")
	gitDo(t, shop, "commit", "-q", "-m", "Start the shop")
	writeFile(t, filepath.Join(shop, "README.md"), "changed\n")
	writeFile(t, filepath.Join(root, "notes", "a.txt"), "a\n")
	gitDo(t, root, "init", "-q", filepath.Join(root, "fresh"))

	roots, err := projects.New(root, shop)
	if err != nil {
		t.Fatal(err)
	}
	// The test's user with a private group, as the file browser's tests
	// have it: a CI user whose group has other members, under umask 0002,
	// would otherwise find its own test repositories refused (D-050).
	accounts := t.TempDir()
	passwd, group := filepath.Join(accounts, "passwd"), filepath.Join(accounts, "group")
	writeFile(t, passwd, fmt.Sprintf("worker:x:%d:%d::/home/worker:/bin/sh\n", os.Getuid(), os.Getgid()))
	writeFile(t, group, fmt.Sprintf("worker:x:%d:\n", os.Getgid()))
	fs := files.New(files.Config{Roots: roots, PasswdFile: passwd, GroupFile: group}, quietLog())
	t.Cleanup(func() { _ = fs.Close() })
	slots = &fakeSlots{fakeHome: fakeHome{id: "tsess_home", pid: os.Getpid()}, agents: []session.Agent{
		{SessionID: "tsess_main", Agent: "claude-code", Dir: shop, Slot: "main", State: workerv1.SessionStatus_STATE_RUNNING,
			LastOutput: time.Date(2026, 10, 31, 9, 0, 0, 0, time.UTC), Started: time.Date(2026, 10, 31, 8, 0, 0, 0, time.UTC)},
		{SessionID: "tsess_sub", Agent: "codex", Dir: filepath.Join(shop, "docs"), Slot: "extra", State: workerv1.SessionStatus_STATE_STARTING},
		{SessionID: "tsess_home", Agent: "claude-code", Dir: root, Slot: "home", State: workerv1.SessionStatus_STATE_RUNNING},
	}}
	cp = &controlPlane{c: NewCommands(), answer: pending}
	return root, &Tools{Slots: slots, Roots: roots, Files: fs, Commands: cp.c}, slots, cp
}

func gitDo(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.com",
		"-c", "init.defaultBranch=main", "-c", "commit.gpgsign=false"}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func writeFile(t *testing.T, path, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
}

// handle calls a tool as the socket would, with args encoded.
func handle(t *testing.T, tools *Tools, tool string, args any) (json.RawMessage, error) {
	t.Helper()
	raw, _ := json.Marshal(args)
	v, err := tools.Handle(context.Background(), tool, raw)
	if err != nil {
		return nil, err
	}
	out, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return out, nil
}

// list_projects on temporary git repositories: each project's git state
// and the agents running in it (D-046, spec §4.5).
func TestListProjects(t *testing.T) {
	root, tools, _, _ := tree(t)
	raw, err := handle(t, tools, ToolListProjects, struct{}{})
	if err != nil {
		t.Fatal(err)
	}
	var got Projects
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if got.Root != root || got.Truncated || len(got.Projects) != 3 {
		t.Fatalf("Projects = %s", raw)
	}
	byPath := map[string]Project{}
	for _, p := range got.Projects {
		byPath[strings.TrimPrefix(p.Path, root+"/")] = p
	}
	shop := byPath["shop"]
	if !shop.Git || shop.GitUnavailable || shop.Branch != "main" || shop.Changes != 1 || shop.HasUpstream ||
		shop.LastCommit == nil || shop.LastCommit.Subject != "Start the shop" || len(shop.LastCommit.Hash) != 7 {
		t.Fatalf("shop = %+v", shop)
	}
	if _, err := time.Parse(time.RFC3339, shop.LastCommit.Time); err != nil {
		t.Fatalf("last commit time %q: %v", shop.LastCommit.Time, err)
	}
	// The agents in the folder and below it; not Home, which runs above.
	if !slices.Equal(shop.Agents, []string{"tsess_main", "tsess_sub"}) {
		t.Fatalf("shop's agents = %v", shop.Agents)
	}
	if fresh := byPath["fresh"]; !fresh.Git || fresh.LastCommit != nil || fresh.GitUnavailable || fresh.Changes != 0 {
		t.Fatalf("fresh = %+v", fresh)
	}
	if notes := byPath["notes"]; notes.Git || notes.Branch != "" || notes.Agents != nil {
		t.Fatalf("notes = %+v", notes)
	}
}

func TestListAgents(t *testing.T) {
	root, tools, _, _ := tree(t)
	raw, err := handle(t, tools, ToolListAgents, struct{}{})
	if err != nil {
		t.Fatal(err)
	}
	var got Agents
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	want := []Agent{
		{SessionID: "tsess_main", Agent: "claude-code", Folder: filepath.Join(root, "shop"), Slot: "main", State: "running",
			LastOutput: "2026-10-31T09:00:00Z", Started: "2026-10-31T08:00:00Z"},
		{SessionID: "tsess_sub", Agent: "codex", Folder: filepath.Join(root, "shop", "docs"), Slot: "extra", State: "starting"},
		{SessionID: "tsess_home", Agent: "claude-code", Folder: root, Slot: "home", State: "running"},
	}
	if !slices.Equal(got.Agents, want) {
		t.Fatalf("Agents = %s", raw)
	}
}

// open_agent checks the folder on the worker, then asks the control plane
// as the Home slot.
func TestOpenAgent(t *testing.T) {
	root, tools, slots, cp := tree(t)
	open := OpenArgs{Folder: filepath.Join(root, "notes"), Agent: "codex"}
	if _, err := handle(t, tools, ToolOpenAgent, open); !errors.Is(err, ErrUnreachable) {
		t.Fatalf("offline: %v", err)
	}
	// Connected, but the control plane does not list home_agent.
	cp.connect(workerws.FeatureTerminalSessions)
	if _, err := handle(t, tools, ToolOpenAgent, open); !errors.Is(err, ErrUnreachable) {
		t.Fatalf("without home_agent: %v", err)
	}
	cp.connect(workerws.FeatureHomeAgent)

	raw, err := handle(t, tools, ToolOpenAgent, open)
	if err != nil {
		t.Fatal(err)
	}
	cmd := cp.last()
	if cmd.GetHomeSessionId() != "tsess_home" || cmd.GetOpen().GetAgentType() != "codex" || cmd.GetOpen().GetDirectory() != open.Folder ||
		!strings.HasPrefix(cmd.GetRequestId(), "treq_") {
		t.Fatalf("sent %v", cmd)
	}
	var st Status
	if err := json.Unmarshal(raw, &st); err != nil || st.State != "pending" || st.RequestID != cmd.GetRequestId() {
		t.Fatalf("Status = %s, %v", raw, err)
	}

	for _, bad := range []OpenArgs{{Folder: "/etc", Agent: "codex"}, {Folder: filepath.Join(root, "nope"), Agent: "codex"}, {Agent: "codex"}, {Folder: root}} {
		if _, err := handle(t, tools, ToolOpenAgent, bad); err == nil {
			t.Errorf("%+v was sent", bad)
		}
	}
	// Before the control plane assigns the Home tab a session there is none
	// to send as.
	slots.mu.Lock()
	slots.id = ""
	slots.mu.Unlock()
	if _, err := handle(t, tools, ToolOpenAgent, open); err == nil || !strings.Contains(err.Error(), "session") {
		t.Fatalf("no Home session: %v", err)
	}
	slots.set(0)
	if _, err := handle(t, tools, ToolOpenAgent, open); !errors.Is(err, session.ErrNoHome) {
		t.Fatalf("no Home agent: %v", err)
	}
}

func TestEndAgentNeedsAReasonTheOwnerCanRead(t *testing.T) {
	_, tools, _, cp := tree(t)
	cp.answer = func(cmd *workerv1.HomeCommand) *workerv1.HomeCommandResult {
		return &workerv1.HomeCommandResult{RequestId: cmd.GetRequestId(), State: workerv1.HomeCommandResult_STATE_AWAITING_OWNER}
	}
	cp.connect(workerws.FeatureHomeAgent)
	sub := ids.New(ids.TerminalSession)
	for _, bad := range []EndArgs{
		{SessionID: sub, Reason: "  "},
		{SessionID: sub, Reason: strings.Repeat("é", MaxReason+1)},
		{SessionID: "ro-main", Reason: "idle"},
	} {
		if _, err := handle(t, tools, ToolEndAgent, bad); err == nil {
			t.Errorf("%+v was sent", bad)
		}
	}
	if cp.last() != nil {
		t.Fatalf("sent %v", cp.last())
	}
	raw, err := handle(t, tools, ToolEndAgent, EndArgs{SessionID: sub, Reason: " " + strings.Repeat("é", MaxReason) + " "})
	if err != nil {
		t.Fatal(err)
	}
	if end := cp.last().GetEnd(); end.GetSessionId() != sub || end.GetReason() != strings.Repeat("é", MaxReason) {
		t.Fatalf("sent %v", cp.last())
	}
	if !strings.Contains(string(raw), `"state":"awaiting_owner"`) {
		t.Fatalf("Status = %s", raw)
	}
}

// request_status asks about an earlier request, and answers with that
// request's id and the control plane's words.
func TestRequestStatus(t *testing.T) {
	_, tools, _, cp := tree(t)
	cp.answer = func(cmd *workerv1.HomeCommand) *workerv1.HomeCommandResult {
		return &workerv1.HomeCommandResult{RequestId: cmd.GetRequestId(), State: workerv1.HomeCommandResult_STATE_REFUSED,
			Reason: "folder_in_use", Detail: "codex already runs there"}
	}
	cp.connect(workerws.FeatureHomeAgent)
	if _, err := handle(t, tools, ToolRequestStatus, StatusArgs{RequestID: "nope"}); err == nil {
		t.Fatal("a malformed request id was sent")
	}
	asked := "treq_01jbx3y8m2k5q7r9t1v3w5x7z9"
	raw, err := handle(t, tools, ToolRequestStatus, StatusArgs{RequestID: asked})
	if err != nil {
		t.Fatal(err)
	}
	if cp.last().GetStatusOf() != asked || cp.last().GetRequestId() == asked {
		t.Fatalf("sent %v", cp.last())
	}
	var st Status
	if err := json.Unmarshal(raw, &st); err != nil || st != (Status{RequestID: asked, State: "refused", Reason: "folder_in_use", Detail: "codex already runs there"}) {
		t.Fatalf("Status = %s, %v", raw, err)
	}
}

// When the control plane does not answer, or the connection ends first, the
// Home agent is given the request id to ask about later: the command may
// still be carried out.
func TestAnUnansweredCommandGivesItsRequestID(t *testing.T) {
	root, tools, _, cp := tree(t)
	cp.answer = func(*workerv1.HomeCommand) *workerv1.HomeCommandResult { return nil }
	cp.c.wait = 50 * time.Millisecond
	cp.connect(workerws.FeatureHomeAgent)
	open := OpenArgs{Folder: filepath.Join(root, "notes"), Agent: "codex"}
	_, err := handle(t, tools, ToolOpenAgent, open)
	if !errors.Is(err, errNoAnswer) || !strings.HasSuffix(err.Error(), cp.last().GetRequestId()) {
		t.Fatalf("no answer: %v", err)
	}

	cp.c.wait = time.Minute
	done := make(chan error, 1)
	go func() {
		_, err := handle(t, tools, ToolOpenAgent, open)
		done <- err
	}()
	for cp.last().GetRequestId() == "" || len(waitingIDs(cp.c)) == 0 {
		time.Sleep(time.Millisecond)
	}
	cp.c.Disconnected()
	select {
	case err := <-done:
		if !errors.Is(err, errLost) || !strings.HasSuffix(err.Error(), cp.last().GetRequestId()) {
			t.Fatalf("lost connection: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the command kept waiting after the connection ended")
	}
	// A late answer for a request nobody waits for is dropped.
	cp.c.Handle(&workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_HomeCommandResult{
		HomeCommandResult: &workerv1.HomeCommandResult{RequestId: cp.last().GetRequestId()},
	}})
}

func waitingIDs(c *Commands) []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	var ids []string
	for id := range c.waiting {
		ids = append(ids, id)
	}
	return ids
}

func TestAnUnknownToolOrMalformedArgumentsAreRefused(t *testing.T) {
	_, tools, _, _ := tree(t)
	if _, err := tools.Handle(context.Background(), "rm_rf", nil); err == nil {
		t.Fatal("an unknown tool was answered")
	}
	if _, err := tools.Handle(context.Background(), ToolOpenAgent, json.RawMessage(`[1]`)); err == nil {
		t.Fatal("malformed arguments were accepted")
	}
}
