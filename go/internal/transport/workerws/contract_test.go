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

// goldenHello is the canonical WorkerHello shared by the Go, Python and
// TypeScript contract tests (tests/contract/README.md). Changing it is a
// deliberate act: run `go test ./internal/transport/workerws -run Golden -update`.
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

func TestGoldenWorkerHello(t *testing.T) {
	path := filepath.Join("..", "..", "..", "..", "tests", "contract", "fixtures", "worker", "v1", "worker_message_hello.binpb")
	got, err := proto.MarshalOptions{Deterministic: true}.Marshal(goldenHello())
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
		t.Fatal("encoding of the golden WorkerHello changed; if intended, rerun with -update and review the diff")
	}
	var decoded workerv1.WorkerMessage
	if err := proto.Unmarshal(want, &decoded); err != nil {
		t.Fatal(err)
	}
	if !proto.Equal(&decoded, goldenHello()) {
		t.Fatal("fixture does not decode to the golden message")
	}
}
