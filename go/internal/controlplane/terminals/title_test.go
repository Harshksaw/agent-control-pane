package terminals_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/events"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/store"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/terminals"
)

func TestNormalizeTitle(t *testing.T) {
	for _, tc := range []struct {
		in, want string
		err      error
	}{
		{"  Auth refactor  ", "Auth refactor", nil},
		{"", "", nil},
		{"   ", "", nil},
		{"Shop ✓ API", "Shop ✓ API", nil},
		{strings.Repeat("é", 60), strings.Repeat("é", 60), nil},
		{strings.Repeat("é", 61), "", terminals.ErrInvalidTitle},
		{"a\nb", "", terminals.ErrInvalidTitle},
		{"a\tb", "", terminals.ErrInvalidTitle},
		{"a\u001b[31mb", "", terminals.ErrInvalidTitle},
		{"bad \xff utf8", "", terminals.ErrInvalidTitle},
	} {
		got, err := terminals.NormalizeTitle(tc.in)
		if got != tc.want || !errors.Is(err, tc.err) {
			t.Errorf("NormalizeTitle(%q) = %q, %v; want %q, %v", tc.in, got, err, tc.want, tc.err)
		}
	}
}

func TestRenameRecordsTheLengthNotTheText(t *testing.T) {
	ctx := context.Background()
	f := newParallelFixture(t, 4, true)
	rec, err := f.svc.Rename(ctx, f.mainID, pOwner, "  Secret plan ")
	if err != nil || rec.Title != "Secret plan" {
		t.Fatalf("rename = %+v, %v", rec, err)
	}
	// The same name again is no change and no event.
	if _, err := f.svc.Rename(ctx, f.mainID, pOwner, "Secret plan"); err != nil {
		t.Fatal(err)
	}
	evts, err := f.st.ListEventsUnscoped(ctx, events.SubjectTerminalSession, f.mainID)
	if err != nil {
		t.Fatal(err)
	}
	var renamed []events.Event
	for _, e := range evts {
		if e.Type == events.TerminalSessionRenamed {
			renamed = append(renamed, e)
		}
	}
	if len(renamed) != 1 {
		t.Fatalf("renamed events = %d, want 1", len(renamed))
	}
	p := renamed[0].Payload
	if len(p) != 2 || p["account_id"] != pOwner || fmt.Sprint(p["length"]) != "11" {
		t.Errorf("payload = %v, want only the account and length 11", p)
	}

	if _, err := f.svc.Rename(ctx, f.mainID, "acct_someoneelse", "Mine"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("another account's rename: %v, want ErrNotFound", err)
	}
	if _, err := f.svc.Rename(ctx, "tsess_unknown", pOwner, "x"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("unknown session: %v, want ErrNotFound", err)
	}
	if _, err := f.svc.Rename(ctx, f.mainID, pOwner, strings.Repeat("x", 61)); !errors.Is(err, terminals.ErrInvalidTitle) {
		t.Errorf("long title: %v, want ErrInvalidTitle", err)
	}
	if got, _ := f.svc.Get(ctx, f.mainID); got.Title != "Secret plan" {
		t.Errorf("a refused rename changed the title to %q", got.Title)
	}
}

// A restart, or a change of agent or folder, keeps the tab's name; a new
// start in a slot does not inherit an ended session's name.
func TestATabsNameSurvivesARestart(t *testing.T) {
	ctx := context.Background()
	f := newParallelFixture(t, 4, true)
	if _, err := f.svc.Rename(ctx, f.mainID, pOwner, "Main work"); err != nil {
		t.Fatal(err)
	}
	next := f.announce(t, &workerv1.SessionAnnounce{TmuxName: "ro-main", AgentType: "codex", WorkspaceDir: "/home/u/api",
		ReplacesSessionId: f.mainID})
	if got, _ := f.svc.Get(ctx, next); got.Title != "Main work" {
		t.Errorf("replacing row's title = %q, want Main work", got.Title)
	}

	// The worker's exit report arrives before the announce: still kept.
	extra := f.announce(t, &workerv1.SessionAnnounce{TmuxName: "ro-abcd", AgentType: "codex", WorkspaceDir: "/home/u/web"})
	if _, err := f.svc.Rename(ctx, extra, pOwner, "Web"); err != nil {
		t.Fatal(err)
	}
	f.bridge.FromWorker(ctx, f.workerID, &workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_SessionStatus{
		SessionStatus: &workerv1.SessionStatus{SessionId: extra, State: workerv1.SessionStatus_STATE_EXITED},
	}})
	if got, _ := f.svc.Get(ctx, extra); got.Live() {
		t.Fatal("the extra session did not end")
	}
	again := f.announce(t, &workerv1.SessionAnnounce{TmuxName: "ro-abcd", AgentType: "codex", WorkspaceDir: "/home/u/web",
		ReplacesSessionId: extra})
	if got, _ := f.svc.Get(ctx, again); got.Title != "Web" {
		t.Errorf("start again after the exit: title %q, want Web", got.Title)
	}

	// A fresh start in an ended slot names nothing it replaces.
	f.bridge.FromWorker(ctx, f.workerID, &workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_SessionStatus{
		SessionStatus: &workerv1.SessionStatus{SessionId: again, State: workerv1.SessionStatus_STATE_EXITED},
	}})
	fresh := f.announce(t, &workerv1.SessionAnnounce{TmuxName: "ro-abcd", AgentType: "claude-code", WorkspaceDir: "/home/u/web"})
	if got, _ := f.svc.Get(ctx, fresh); got.Title != "" {
		t.Errorf("a fresh start inherited %q", got.Title)
	}

	// A replacement naming another slot's session takes nothing from it.
	other := f.announce(t, &workerv1.SessionAnnounce{TmuxName: "ro-wxyz", AgentType: "codex", WorkspaceDir: "/home/u/x",
		ReplacesSessionId: next})
	if got, _ := f.svc.Get(ctx, other); got.Title != "" {
		t.Errorf("a session in another slot took %q", got.Title)
	}
}
