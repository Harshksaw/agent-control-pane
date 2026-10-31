package hometools

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Harshksaw/agent-control-pane/go/internal/transport/workerws"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/session"
)

// mcpPeer drives the MCP server with raw JSON-RPC lines, as an agent does.
type mcpPeer struct {
	t   *testing.T
	in  io.WriteCloser
	out *bufio.Scanner
}

func startMCP(t *testing.T, stateDir string) *mcpPeer {
	t.Helper()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = NewMCPServer(stateDir, "test").Run(ctx, &mcp.IOTransport{Reader: inR, Writer: outW})
	}()
	t.Cleanup(func() {
		cancel()
		_ = inW.Close()
		_ = outR.Close()
		<-done
	})
	return newPeer(t, inW, outR)
}

func newPeer(t *testing.T, in io.WriteCloser, out io.Reader) *mcpPeer {
	sc := bufio.NewScanner(out)
	sc.Buffer(nil, 4<<20)
	return &mcpPeer{t: t, in: in, out: sc}
}

// stateDirEnv names the state directory of TestMCPServerProcess, which runs
// only as a child of another test.
const stateDirEnv = "RO_TEST_HOME_MCP_STATE_DIR"

// TestMCPServerProcess is `ro-worker mcp` in a process of its own: the
// test binary run again by TestARealMCPServerProcess.
func TestMCPServerProcess(t *testing.T) {
	dir := os.Getenv(stateDirEnv)
	if dir == "" {
		t.Skip("runs as a child of TestARealMCPServerProcess")
	}
	_ = NewMCPServer(dir, "test").Run(context.Background(), &mcp.StdioTransport{})
	os.Exit(0) // before the test framework writes to stdout
}

// The MCP server as its own process, as the agent starts it: the kernel and
// /proc name it, and it is answered while it descends from the Home pane.
func TestARealMCPServerProcess(t *testing.T) {
	_, tools, slots, _ := tree(t)
	dir := stateDir(t)
	s, err := Listen(dir, slots, tools, quietLog())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()

	cmd := exec.Command(os.Args[0], "-test.run=^TestMCPServerProcess$")
	cmd.Env = append(os.Environ(), stateDirEnv+"="+dir)
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = in.Close(); _ = cmd.Wait() }()
	p := newPeer(t, in, out)
	p.initialize()
	// The Home pane is this test's process; the server is its child.
	if res := p.call(2, ToolListAgents, map[string]any{}); res.IsError {
		t.Fatalf("from inside the Home tab: %+v", res)
	}
	// The Home pane is a process the server does not descend from.
	other := exec.Command("sleep", "30")
	if err := other.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = other.Process.Kill(); _ = other.Wait() }()
	slots.set(other.Process.Pid)
	if res := p.call(3, ToolListAgents, map[string]any{}); !res.IsError || res.Content[0].Text != errRefused.Error() {
		t.Fatalf("from outside the Home tab: %+v", res)
	}
}

// ask sends a request and returns its response.
func (p *mcpPeer) ask(id int, method string, params any) map[string]json.RawMessage {
	p.t.Helper()
	msg := map[string]any{"jsonrpc": "2.0", "id": id, "method": method}
	if params != nil {
		msg["params"] = params
	}
	p.send(msg)
	for {
		got := make(chan bool, 1)
		go func() { got <- p.out.Scan() }()
		select {
		case ok := <-got:
			if !ok {
				p.t.Fatalf("%s: the server closed: %v", method, p.out.Err())
			}
		case <-time.After(10 * time.Second):
			p.t.Fatalf("%s: no answer", method)
		}
		var resp map[string]json.RawMessage
		if err := json.Unmarshal(p.out.Bytes(), &resp); err != nil {
			p.t.Fatal(err)
		}
		if string(resp["id"]) == strings.TrimSpace(string(mustJSON(id))) {
			return resp
		}
	}
}

func (p *mcpPeer) send(msg any) {
	p.t.Helper()
	if _, err := p.in.Write(append(mustJSON(msg), '\n')); err != nil {
		p.t.Fatal(err)
	}
}

func mustJSON(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}

// initialize runs the handshake as Claude Code does (H0): server/discover
// first, which the server may refuse, then initialize.
func (p *mcpPeer) initialize() {
	p.t.Helper()
	if r := p.ask(0, "server/discover", map[string]any{}); r["result"] == nil && r["error"] == nil {
		p.t.Fatalf("server/discover: %v", r)
	}
	r := p.ask(1, "initialize", map[string]any{
		"protocolVersion": "2025-06-18", "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "claude-code", "version": "2.1.314"},
	})
	var res struct {
		ServerInfo   struct{ Name string }
		Instructions string
	}
	if err := json.Unmarshal(r["result"], &res); err != nil || res.ServerInfo.Name != "run_control" || res.Instructions == "" {
		p.t.Fatalf("initialize: %s", r["result"])
	}
	p.send(map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"})
}

type toolResult struct {
	IsError           bool
	Content           []struct{ Text string }
	StructuredContent json.RawMessage
}

func (p *mcpPeer) call(id int, tool string, args any) toolResult {
	p.t.Helper()
	r := p.ask(id, "tools/call", map[string]any{"name": tool, "arguments": args})
	var res toolResult
	if err := json.Unmarshal(r["result"], &res); err != nil {
		p.t.Fatalf("%s: %s", tool, r["error"])
	}
	return res
}

// Claude Code sends server/discover before initialize (H0); the server
// answers it, and the session goes on. The five tools are listed with their
// arguments.
func TestTheMCPServerStartsAfterServerDiscover(t *testing.T) {
	p := startMCP(t, t.TempDir())
	p.initialize()
	r := p.ask(2, "tools/list", nil)
	var res struct {
		Tools []struct {
			Name        string
			InputSchema struct {
				Properties map[string]any
				Required   []string
			}
		}
	}
	if err := json.Unmarshal(r["result"], &res); err != nil {
		t.Fatal(err)
	}
	got := map[string][]string{}
	for _, tool := range res.Tools {
		req := slices.Clone(tool.InputSchema.Required)
		slices.Sort(req)
		got[tool.Name] = req
	}
	want := map[string][]string{
		ToolListProjects: nil, ToolListAgents: nil,
		ToolOpenAgent: {"agent", "folder"}, ToolEndAgent: {"reason", "session_id"}, ToolRequestStatus: {"request_id"},
	}
	if len(got) != len(want) {
		t.Fatalf("tools %v", got)
	}
	for name, req := range want {
		if r, ok := got[name]; !ok || !slices.Equal(r, req) {
			t.Errorf("%s requires %v, want %v", name, r, req)
		}
	}
	// With no worker listening, every tool says the Home tab is not running.
	if res := p.call(3, ToolListAgents, map[string]any{}); !res.IsError || len(res.Content) != 1 || res.Content[0].Text != session.ErrNoHome.Error() {
		t.Fatalf("no worker: %+v", res)
	}
}

// A tool call goes from the MCP server through the Home socket to the
// worker's tools and back as structured content.
func TestAToolCallReachesTheWorker(t *testing.T) {
	root, tools, slots, cp := tree(t)
	dir := stateDir(t)
	s, err := Listen(dir, slots, tools, quietLog())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	cp.connect(workerws.FeatureHomeAgent)

	p := startMCP(t, dir)
	p.initialize()
	res := p.call(2, ToolListAgents, map[string]any{})
	var agents Agents
	if err := json.Unmarshal(res.StructuredContent, &agents); res.IsError || err != nil || len(agents.Agents) != 3 {
		t.Fatalf("list_agents: %+v, %v", res, err)
	}
	res = p.call(3, ToolOpenAgent, OpenArgs{Folder: root + "/notes", Agent: "codex"})
	var st Status
	if err := json.Unmarshal(res.StructuredContent, &st); res.IsError || err != nil || st.State != "pending" || st.RequestID != cp.last().GetRequestId() {
		t.Fatalf("open_agent: %+v, %v", res, err)
	}
	// A refusal is the tool's error, in words.
	res = p.call(4, ToolOpenAgent, OpenArgs{Folder: "/etc", Agent: "codex"})
	if !res.IsError || !strings.Contains(res.Content[0].Text, "not a folder agents may run in") {
		t.Fatalf("open_agent outside the root: %+v", res)
	}
	// Once the Home tab's agent is gone, so are the tools.
	slots.set(0)
	if res := p.call(5, ToolListProjects, map[string]any{}); !res.IsError || res.Content[0].Text != session.ErrNoHome.Error() {
		t.Fatalf("after Home ended: %+v", res)
	}
	// And an MCP server from outside the Home tab is refused.
	slots.set(1 << 30) // a pane this test does not descend from
	if res := p.call(6, ToolListAgents, map[string]any{}); !res.IsError || res.Content[0].Text != errRefused.Error() {
		t.Fatalf("outside the Home tab: %+v", res)
	}
}
