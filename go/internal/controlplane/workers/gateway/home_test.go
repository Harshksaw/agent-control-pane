package gateway_test

import (
	"errors"
	"slices"
	"testing"
	"time"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/workers/gateway"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/ids"
	"github.com/Harshksaw/agent-control-pane/go/internal/transport/workerws"
)

// The welcome lists home_agent wherever it lists parallel terminals: the
// session handler takes Home commands (D-046).
func TestWelcomeListsHomeAgentWithTheSessionHandler(t *testing.T) {
	url, _ := startGateway(t, nil)
	if f := dialWorker(t, url, ids.New(ids.Worker)).welcome.GetFeatures(); slices.Contains(f, workerws.FeatureHomeAgent) {
		t.Fatalf("no handler: features = %v", f)
	}
	url, _ = startGateway(t, newFakeSessions(nil))
	if f := dialWorker(t, url, ids.New(ids.Worker)).welcome.GetFeatures(); !slices.Contains(f, workerws.FeatureHomeAgent) {
		t.Fatalf("with a handler: features = %v", f)
	}
}

// Where both sides listed home_agent, a Home command reaches the session
// handler, an announce keeps its role, and the Home messages may be sent.
// Elsewhere the command is dropped, the role cleared, and both held back.
func TestHomeMessagesNeedHomeAgentOnBothSides(t *testing.T) {
	cmd := &workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_HomeCommand{HomeCommand: &workerv1.HomeCommand{
		RequestId: ids.New(ids.TerminalRequest), Kind: &workerv1.HomeCommand_StatusOf{StatusOf: ids.New(ids.TerminalRequest)},
	}}}
	announce := &workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_SessionAnnounce{SessionAnnounce: &workerv1.SessionAnnounce{
		TmuxName: "ro-home", AgentType: "codex", WorkspaceDir: "/home/u", Role: workerv1.SessionRole_SESSION_ROLE_HOME,
	}}}
	toWorker := []*workerv1.ControlPlaneMessage{
		{Body: &workerv1.ControlPlaneMessage_SessionStart{SessionStart: &workerv1.SessionStart{
			RequestId: ids.New(ids.TerminalRequest), AgentType: "codex", TmuxName: "ro-home", Role: workerv1.SessionRole_SESSION_ROLE_HOME,
		}}},
		{Body: &workerv1.ControlPlaneMessage_HomeCommandResult{HomeCommandResult: &workerv1.HomeCommandResult{
			RequestId: ids.New(ids.TerminalRequest), State: workerv1.HomeCommandResult_STATE_PENDING,
		}}},
	}
	for _, c := range []struct {
		name     string
		features []string
		home     bool
	}{
		{"both", []string{workerws.FeatureParallelTerminals, workerws.FeatureHomeAgent}, true},
		{"no home_agent", []string{workerws.FeatureParallelTerminals}, false},
		{"home_agent alone", []string{workerws.FeatureHomeAgent}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			fake := newFakeSessions(&workerv1.SessionAssigned{SessionId: testSessionID, TmuxName: "ro-home"})
			tg, reg := startGateway(t, fake)
			w := dialInstance(t, tg, ids.New(ids.Worker), "", c.features...)
			registered(t, w)

			w.write(cmd)
			w.write(announce)
			if got := w.read().GetSessionAssigned(); got.GetSessionId() != testSessionID {
				t.Fatalf("assigned = %v", got)
			}
			fake.mu.Lock()
			roles := slices.Clone(fake.roles)
			fake.mu.Unlock()
			want := workerv1.SessionRole_SESSION_ROLE_UNSPECIFIED
			if c.home {
				want = workerv1.SessionRole_SESSION_ROLE_HOME
			}
			if len(roles) != 1 || roles[0] != want {
				t.Fatalf("announced roles = %v, want [%v]", roles, want)
			}
			// The command was read before the announce.
			select {
			case m := <-fake.fromWorker:
				if !c.home || m.GetHomeCommand() == nil {
					t.Fatalf("handler got %v", m)
				}
			case <-time.After(100 * time.Millisecond):
				if c.home {
					t.Fatal("the Home command did not reach the handler")
				}
			}

			if connected, home := reg.Home(w.id); !connected || home != c.home {
				t.Fatalf("Home = %v, %v; want connected, %v", connected, home, c.home)
			}
			for _, m := range toWorker {
				err := reg.Send(w.id, m)
				if c.home && err != nil || !c.home && !errors.Is(err, gateway.ErrFeatureNotNegotiated) {
					t.Errorf("send %T: %v", m.GetBody(), err)
				}
			}
		})
	}
}
