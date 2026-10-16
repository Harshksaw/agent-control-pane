//go:build linux

package matrix

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestDroppedKeys(t *testing.T) {
	wire := json.RawMessage(`{"a":1,"caps":{"fork":{},"x":false,"list":{}},"models":{"m":[1]},"arr":[{"k":1,"z":2}],"n":null}`)
	dec := json.RawMessage(`{"a":1,"caps":{"list":{}},"arr":[{"k":1}]}`)
	got := droppedKeys(wire, dec)
	want := []string{".arr[].z", ".caps.fork", ".models"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
}

func TestRedact(t *testing.T) {
	in := `{"email":"someone@example.com","organization":"Acme"}`
	want := `{"email":"<redacted-email>","organization":"<redacted>"}`
	if got := redact(in); got != want {
		t.Fatalf("got %s", got)
	}
	// Spaced JSON, as stderr may carry, and the plan fields of
	// _auth/status_update.
	in = `{"organization" : "Private Co", "plan": "team", "label":"Claude Team", "kind":"account"}`
	want = `{"organization":"<redacted>", "plan":"<redacted>", "label":"<redacted>", "kind":"account"}`
	if got := redact(in); got != want {
		t.Fatalf("spaced: got %s\nwant %s", got, want)
	}
}

// A run whose tree could not be inspected must not read as a clean one.
func TestReportMarksUnverifiedCleanup(t *testing.T) {
	dir := t.TempDir()
	r := &RealResult{SDK: "sdk", Adapter: Adapter{Name: "agent", Version: "1.0.0"},
		CleanupInconclusive: "agent PID unknown; process-tree cleanup not verified"}
	if err := WriteRealReport([]*RealResult{r}, dir); err != nil {
		t.Fatal(err)
	}
	md, err := os.ReadFile(filepath.Join(dir, "real-adapters.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"| unverified | unverified |", "**cleanup not verified:** agent PID unknown"} {
		if !strings.Contains(string(md), want) {
			t.Errorf("report lacks %q:\n%s", want, md)
		}
	}
}

// TestRealHandshake probes the real adapters (initialize + session/new only,
// never session/prompt). It needs npx, network and signed-in CLIs, so it only
// runs with ACP_SPIKE_REAL=1.
func TestRealHandshake(t *testing.T) {
	if os.Getenv("ACP_SPIKE_REAL") != "1" {
		t.Skip("set ACP_SPIKE_REAL=1 to probe real adapters")
	}
	adapters := []Adapter{
		{Name: "claude-agent-acp", Package: "@agentclientprotocol/claude-agent-acp", Version: "0.90.0"},
		{Name: "codex-acp", Package: "@agentclientprotocol/codex-acp", Version: "2.2.2"},
	}
	for _, r := range RunReal(context.Background(), Drivers(), adapters) {
		if r.PromptSent {
			t.Errorf("%s/%s: session/prompt was sent", r.SDK, r.Adapter.Name)
		}
		if r.InitErr != "" || r.SessionErr != "" {
			t.Errorf("%s/%s: init=%q session=%q", r.SDK, r.Adapter.Name, r.InitErr, r.SessionErr)
		}
		if r.Init != nil && r.Init.ProtocolVersion != 1 {
			t.Errorf("%s/%s: protocolVersion %d", r.SDK, r.Adapter.Name, r.Init.ProtocolVersion)
		}
		if len(r.LeftAtEnd) != 0 {
			t.Errorf("%s/%s: processes left: %v", r.SDK, r.Adapter.Name, r.LeftAtEnd)
		}
		t.Logf("%s/%s: tree=%d survivorsAfterSDK=%d", r.SDK, r.Adapter.Name, len(r.TreeBeforeShutdown), len(r.SurvivorsAfterSDK))
	}
}
