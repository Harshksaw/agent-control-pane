package workerws_test

import (
	"bytes"
	"flag"
	"os"
	"path/filepath"
	"testing"

	"google.golang.org/protobuf/proto"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
)

var update = flag.Bool("update", false, "rewrite golden contract fixtures")

// The golden messages below are shared by the Go, Python and TypeScript
// contract tests: Go writes the fixtures, the other languages decode them.
// Changing one is a deliberate act: run
// `go test ./internal/transport/workerws -run Golden -update` and review the diff.

func goldenHello() *workerv1.WorkerMessage {
	return &workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_Hello{Hello: &workerv1.WorkerHello{
		WorkerId:                  "worker_01j00000000000000000000000",
		WorkerVersion:             "1.2.3",
		SupportedProtocolVersions: []string{"orchestrator.worker.v1"},
		Os:                        "linux",
		Architecture:              "arm64",
		DisplayName:               "contract-fixture",
		Capabilities: &workerv1.WorkerCapabilities{
			Agents:    []string{"claude-code"},
			Features:  []string{"pty"},
			Resources: &workerv1.WorkerResources{CpuCount: 8, MemoryBytes: 17179869184},
		},
	}}}
}

func goldenSessionOutput() *workerv1.WorkerMessage {
	return &workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_SessionOutput{SessionOutput: &workerv1.SessionOutput{
		SessionId: "tsess_00000000000000000000000000",
		Seq:       1,
		Data:      []byte("hi"),
	}}}
}

func goldenSessionAnnounce() *workerv1.WorkerMessage {
	return &workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_SessionAnnounce{SessionAnnounce: &workerv1.SessionAnnounce{
		TmuxName:     "ro-main",
		WorkspaceDir: "/srv/project",
		AgentType:    "claude-code",
	}}}
}

func goldenRejectedUnauthorized() *workerv1.ControlPlaneMessage {
	return &workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_Rejected{Rejected: &workerv1.WorkerRejected{
		Reason: workerv1.WorkerRejected_REASON_UNAUTHORIZED,
		Detail: "hello worker_id does not match the credential",
	}}}
}

func checkGolden[M proto.Message](t *testing.T, name string, golden func() M) {
	t.Helper()
	path := filepath.Join("..", "..", "..", "..", "tests", "contract", "fixtures", "worker", "v1", name)
	got, err := proto.MarshalOptions{Deterministic: true}.Marshal(golden())
	if err != nil {
		t.Fatal(err)
	}
	if *update {
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read fixture (run with -update to create): %v", err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("encoding of the golden %s changed; if intended, rerun with -update and review the diff", name)
	}
	decoded := golden().ProtoReflect().New().Interface()
	if err := proto.Unmarshal(want, decoded); err != nil {
		t.Fatal(err)
	}
	if !proto.Equal(decoded, golden()) {
		t.Fatalf("fixture %s does not decode to the golden message", name)
	}
}

func TestGoldenWorkerHello(t *testing.T) {
	checkGolden(t, "worker_message_hello.binpb", goldenHello)
}

func TestGoldenSessionOutput(t *testing.T) {
	checkGolden(t, "worker_message_session_output.binpb", goldenSessionOutput)
}

func TestGoldenSessionAnnounce(t *testing.T) {
	checkGolden(t, "worker_message_session_announce.binpb", goldenSessionAnnounce)
}

func TestGoldenRejectedUnauthorized(t *testing.T) {
	checkGolden(t, "control_plane_message_rejected_unauthorized.binpb", goldenRejectedUnauthorized)
}
