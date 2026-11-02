package session_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/transport/workerws"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/home"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/pty"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/session"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/slots"
)

var withHome = append(append([]string(nil), parallel...), workerws.FeatureHomeAgent)

const roleHome = workerv1.SessionRole_SESSION_ROLE_HOME

func (h *harness) connectMainWith(features []string) {
	h.t.Helper()
	h.connect(features)
	h.assign(h.announce(), "tsess_main")
}

// startHome starts the Home slot and assigns it id.
func (h *harness) startHome(requestID, agent, id string) *workerv1.SessionAnnounce {
	h.t.Helper()
	h.start(&workerv1.SessionStart{RequestId: requestID, AgentType: agent, Role: roleHome})
	a := h.announce()
	h.assign(a, id)
	return a
}

func (h *harness) config(name string, i int) session.Config {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.configs[name][i]
}

func TestManagerStartsTheHomeSlotInTheProjectsRoot(t *testing.T) {
	h := newHarness(t, 4, nil)
	h.connectMainWith(withHome)
	// The folder asked for is ignored: Home always runs in the root.
	h.start(&workerv1.SessionStart{RequestId: "treq_home", AgentType: "claude-code", Role: roleHome, Directory: h.dir("web")})
	a := h.announce()
	if a.GetTmuxName() != slots.HomeSession || a.GetWorkspaceDir() != h.root || a.GetRole() != roleHome ||
		a.GetStartRequestId() != "treq_home" || a.GetAgentType() != "claude-code" {
		t.Fatalf("Home announce = %v", a)
	}
	c := h.config(slots.HomeSession, 0)
	briefFile := filepath.Join(h.state, session.BriefFile)
	if c.Home == nil || c.Home.Worker != "/opt/ro/ro-worker" || c.Home.StateDir != h.state || c.Home.BriefFile != briefFile ||
		c.Home.Brief != home.Brief(h.root) || !c.Record {
		t.Fatalf("Home config = %+v", c)
	}
	fi, err := os.Stat(briefFile)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("brief file: %v, %v", fi, err)
	}
	if b, _ := os.ReadFile(briefFile); string(b) != c.Home.Brief {
		t.Fatalf("brief file holds %q", b)
	}
	// The other slots run as before.
	if c := h.config("ro-main", 0); c.Home != nil {
		t.Fatalf("main config = %+v", c)
	}
}

// The Home slot runs in the root, which contains every project: one agent
// per folder skips it in both directions, and still holds between others.
func TestTheHomeSlotIsExemptFromOneAgentPerFolder(t *testing.T) {
	h := newHarness(t, 4, nil)
	h.connectMainWith(withHome) // main runs in root/main, inside the root
	h.startHome("treq_home", "claude-code", "tsess_home")
	h.startExtra("treq_web", "codex", h.dir("web"), "tsess_web")
	h.start(&workerv1.SessionStart{RequestId: "treq_sub", AgentType: "codex", Directory: h.dir("web/sub")})
	if r := h.refusal(); r.GetReason() != workerv1.SessionCommandRefused_REASON_FOLDER_IN_USE {
		t.Fatalf("start inside web: %v, want FOLDER_IN_USE", r)
	}
}

func TestThereIsOneHomeSlot(t *testing.T) {
	h := newHarness(t, 4, nil)
	h.connectMainWith(withHome)
	a := h.startHome("treq_home", "claude-code", "tsess_home")

	h.start(&workerv1.SessionStart{RequestId: "treq_second", AgentType: "codex", Role: roleHome})
	if r := h.refusal(); r.GetReason() != workerv1.SessionCommandRefused_REASON_STALE {
		t.Fatalf("a second Home: %v, want STALE", r)
	}
	// Not as an ordinary slot either.
	h.start(&workerv1.SessionStart{RequestId: "treq_plain", AgentType: "codex", TmuxName: slots.HomeSession, ReplacesSessionId: "tsess_home"})
	if r := h.refusal(); r.GetReason() != workerv1.SessionCommandRefused_REASON_STALE {
		t.Fatalf("ro-home without the role: %v, want STALE", r)
	}
	// Another slot's name is not Home's.
	h.start(&workerv1.SessionStart{RequestId: "treq_main", AgentType: "codex", Role: roleHome, TmuxName: "ro-main", ReplacesSessionId: "tsess_main"})
	if r := h.refusal(); r.GetReason() != workerv1.SessionCommandRefused_REASON_STALE {
		t.Fatalf("Home in ro-main: %v, want STALE", r)
	}
	// Changing Home's agent names its slot and session, as for any slot.
	b := h.startAfterEnd(&workerv1.SessionStart{RequestId: "treq_codex", AgentType: "codex", Role: roleHome,
		TmuxName: a.GetTmuxName(), ReplacesSessionId: "tsess_home"})
	if b.GetTmuxName() != slots.HomeSession || b.GetAgentType() != "codex" || b.GetReplacesSessionId() != "tsess_home" || b.GetRole() != roleHome {
		t.Fatalf("Home's new agent: %v", b)
	}
}

func TestTheHomeSlotCountsTowardsTheLimit(t *testing.T) {
	h := newHarness(t, 1, nil)
	h.connectMainWith(withHome)
	h.start(&workerv1.SessionStart{RequestId: "treq_home", AgentType: "claude-code", Role: roleHome})
	if r := h.refusal(); r.GetReason() != workerv1.SessionCommandRefused_REASON_LIMIT {
		t.Fatalf("Home past the limit: %v, want LIMIT", r)
	}
}

// Without "home_agent" in the welcome there is no Home slot: none starts, and
// one tmux still runs is not announced, so an older control plane never
// shows it as an extra tab.
func TestTheHomeSlotNeedsTheHomeAgentFeature(t *testing.T) {
	h := adoptingHome(t, func(h *harness) map[string]string {
		return map[string]string{slots.OptionAgent: "codex", slots.OptionDir: h.root, slots.OptionRole: slots.RoleHome}
	})

	h.connectMainWith(parallel)
	h.none(func(m *workerv1.WorkerMessage) bool { return m.GetSessionAnnounce() != nil })
	h.start(&workerv1.SessionStart{RequestId: "treq_home", AgentType: "claude-code", Role: roleHome})
	if r := h.refusal(); r.GetReason() != workerv1.SessionCommandRefused_REASON_BAD_DIRECTORY {
		t.Fatalf("Home without the feature: %v", r)
	}

	// With it, the adopted Home slot is announced as Home.
	h.connect(withHome)
	var got *workerv1.SessionAnnounce
	for range 2 {
		if a := h.announce(); a.GetTmuxName() == slots.HomeSession {
			got = a
		}
	}
	if got == nil || got.GetRole() != roleHome || got.GetAgentType() != "codex" || got.GetWorkspaceDir() != h.root {
		t.Fatalf("adopted Home announce = %v", got)
	}
	if c := h.config(slots.HomeSession, 0); c.Home == nil || !strings.Contains(c.Home.Brief, h.root) {
		t.Fatalf("adopted Home config = %+v", c)
	}
}

// A Home slot outside the root (left by a worker whose RO_PROJECTS_DIR has
// since changed) is not exempt: the exemption is for the root only.
func TestTheExemptionHoldsOnlyInTheRoot(t *testing.T) {
	h := adoptingHome(t, func(h *harness) map[string]string {
		return map[string]string{slots.OptionAgent: "codex", slots.OptionDir: h.dir("web"), slots.OptionRole: slots.RoleHome}
	})
	h.connectMainWith(withHome)
	h.start(&workerv1.SessionStart{RequestId: "treq_sub", AgentType: "codex", Directory: h.dir("web/sub")})
	if r := h.refusal(); r.GetReason() != workerv1.SessionCommandRefused_REASON_FOLDER_IN_USE {
		t.Fatalf("start inside a Home slot that left the root: %v, want FOLDER_IN_USE", r)
	}
}

// "ro-home" fits the extra slots' names, so an older worker may have named
// one so: without the Home role it stays an extra slot, and Home waits for it.
func TestARoHomeSessionWithoutTheRoleStaysAnExtraSlot(t *testing.T) {
	h := adoptingHome(t, func(h *harness) map[string]string {
		return map[string]string{slots.OptionAgent: "codex", slots.OptionDir: h.dir("web")}
	})
	h.connect(withHome)
	var extra *workerv1.SessionAnnounce
	for range 2 {
		if a := h.announce(); a.GetTmuxName() == slots.HomeSession {
			extra = a
		}
	}
	if extra == nil || extra.GetRole() != workerv1.SessionRole_SESSION_ROLE_UNSPECIFIED {
		t.Fatalf("announce = %v, want ro-home as an extra slot", extra)
	}
	if c := h.config(slots.HomeSession, 0); c.Home != nil {
		t.Fatalf("config = %+v", c)
	}
	h.start(&workerv1.SessionStart{RequestId: "treq_home", AgentType: "claude-code", Role: roleHome})
	if r := h.refusal(); r.GetReason() != workerv1.SessionCommandRefused_REASON_FOLDER_IN_USE {
		t.Fatalf("Home beside an extra ro-home: %v", r)
	}
}

// adoptingHome is newHarness with tmux running a ro-home session that
// records options, as a worker restart finds it.
func adoptingHome(t *testing.T, options func(*harness) map[string]string) *harness {
	t.Helper()
	return buildHarnessWith(t, 4, func(h *harness) []pty.SessionInfo {
		return []pty.SessionInfo{{Name: slots.HomeSession, Options: options(h)}}
	}, "main")
}

// The Home socket renews its token before each Home agent starts (D-046);
// if it cannot, the agent does not start.
func TestEachHomeStartRunsHomeStartingFirst(t *testing.T) {
	h := newHarness(t, 4, nil)
	var starts int
	h.mu.Lock()
	h.homeStarting = func() error { starts++; return nil }
	h.mu.Unlock()
	h.connectMainWith(withHome)
	a := h.startHome("treq_home", "claude-code", "tsess_home")
	h.assign(h.startAfterEnd(&workerv1.SessionStart{RequestId: "treq_codex", AgentType: "codex", Role: roleHome,
		TmuxName: a.GetTmuxName(), ReplacesSessionId: "tsess_home"}), "tsess_home2")
	h.mu.Lock()
	got := starts
	h.homeStarting = func() error { return errors.New("the disk is full") }
	h.mu.Unlock()
	if got != 2 {
		t.Fatalf("HomeStarting ran %d times for two Home starts", got)
	}
	// An ordinary slot does not run it.
	h.startExtra("treq_web", "codex", h.dir("web"), "tsess_web")

	h.end("treq_end", "tsess_home2")
	h.exited("tsess_home2")
	for range 100 {
		h.start(&workerv1.SessionStart{RequestId: "treq_again", AgentType: "claude-code", Role: roleHome})
		r := h.refusal()
		if r.GetReason() == workerv1.SessionCommandRefused_REASON_BUSY {
			time.Sleep(10 * time.Millisecond) // still ending
			continue
		}
		if r.GetReason() != workerv1.SessionCommandRefused_REASON_FAILED || !strings.Contains(r.GetDetail(), "disk is full") {
			t.Fatalf("Home start with a failing HomeStarting: %v", r)
		}
		return
	}
	t.Fatal("the Home slot stayed busy")
}

// Agents lists the running agents for the Home tools, main first; Home names
// the Home slot's session and pane process.
func TestAgentsAndHomeForTheHomeTools(t *testing.T) {
	h := newHarness(t, 4, nil)
	ctx := context.Background()
	if _, _, err := h.m.Home(ctx); !errors.Is(err, session.ErrNoHome) {
		t.Fatalf("Home with none running: %v", err)
	}
	h.connectMainWith(withHome)
	h.startExtra("treq_web", "codex", h.dir("web"), "tsess_web")
	h.startHome("treq_home", "claude-code", "tsess_home")

	if _, _, err := h.m.Home(ctx); !errors.Is(err, session.ErrNoPane) {
		t.Fatalf("Home before tmux names its pane: %v", err)
	}
	created := time.Unix(1_800_000_000, 0)
	h.backend(slots.HomeSession, 0).SetPane(pty.Pane{PID: 4242, Created: created})
	id, pane, err := h.m.Home(ctx)
	if err != nil || id != "tsess_home" || pane.PID != 4242 {
		t.Fatalf("Home = %q, %+v, %v", id, pane, err)
	}

	got := h.m.Agents(ctx)
	type row struct{ id, agent, dir, slot string }
	var rows []row
	for _, a := range got {
		rows = append(rows, row{a.SessionID, a.Agent, a.Dir, a.Slot})
	}
	want := []row{
		{"tsess_main", "claude-code", h.dir("main"), "main"},
		{"tsess_home", "claude-code", h.root, "home"},
		{"tsess_web", "codex", h.dir("web"), "extra"},
	}
	if !slices.Equal(rows, want) {
		t.Fatalf("Agents = %+v\nwant %+v", rows, want)
	}
	if !got[1].Started.Equal(created) || !got[0].Started.IsZero() {
		t.Fatalf("Started = %v, %v", got[1].Started, got[0].Started)
	}
}
