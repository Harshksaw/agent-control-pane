package agents

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// A brief with every character the quoting has to survive.
const trickyBrief = "Line one, \"quoted\", 'single', a back\\slash;\n\tline two\r\x01 and é."

var launch = HomeLaunch{Worker: "/opt/ro worker/ro-worker", StateDir: `/home/o "q"/state\`, Brief: trickyBrief, BriefFile: "/state/home-brief.md"}

var serverArgs = []string{"mcp", "--state-dir", launch.StateDir}

func TestEveryAdapterCanRunAsTheHomeAgent(t *testing.T) {
	for _, name := range Names() {
		a, _ := Get(name)
		l, ok := a.(HomeLauncher)
		if name == Shell {
			// A plain shell has no tools to give Run Control's Home agent.
			if ok {
				t.Fatal("shell must not run as the Home agent")
			}
			continue
		}
		if !ok {
			t.Fatalf("%s has no Home command (H0 confirmed all three)", name)
		}
		prog, args, env, err := l.HomeCommand(launch)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if want, _ := a.AgentCommand(); prog != want {
			t.Errorf("%s runs %q as Home, %q otherwise", name, prog, want)
		}
		for _, s := range append(args, env...) {
			if strings.HasSuffix(s, ";") {
				t.Errorf("%s: %q ends in \";\", which tmux would cut", name, s)
			}
		}
		for _, bad := range []HomeLaunch{
			{Worker: "ro-worker", StateDir: "/s", Brief: "b", BriefFile: "/f"},
			{Worker: "/ro-worker", StateDir: "s", Brief: "b", BriefFile: "/f"},
			{Worker: "/ro-worker", StateDir: "/s", Brief: " \n", BriefFile: "/f"},
		} {
			if _, _, _, err := l.HomeCommand(bad); err == nil {
				t.Errorf("%s accepted %+v", name, bad)
			}
		}
	}
}

func TestClaudeCodeLoadsTheHomeToolsAndBrief(t *testing.T) {
	_, args, env, _ := claudeCode{}.HomeCommand(launch)
	if len(args) != 4 || args[0] != "--mcp-config" || args[2] != "--append-system-prompt" || args[3] != trickyBrief || env != nil {
		t.Fatalf("args %q env %q", args, env)
	}
	var cfg struct {
		MCPServers map[string]struct {
			Command string   `json:"command"`
			Args    []string `json:"args"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal([]byte(args[1]), &cfg); err != nil {
		t.Fatal(err)
	}
	if s := cfg.MCPServers[HomeServer]; len(cfg.MCPServers) != 1 || s.Command != launch.Worker || !slices.Equal(s.Args, serverArgs) {
		t.Fatalf("mcp config %s", args[1])
	}
	if slices.Contains(args, "--strict-mcp-config") {
		t.Fatal("the owner's own servers must still load")
	}
}

func TestCodexLoadsTheHomeToolsAndBrief(t *testing.T) {
	_, args, env, _ := codex{}.HomeCommand(launch)
	if env != nil {
		t.Fatalf("env %q", env)
	}
	got := map[string]string{}
	for i := 0; i < len(args); i += 2 {
		if args[i] != "-c" || i+1 == len(args) {
			t.Fatalf("args %q", args)
		}
		k, v, _ := strings.Cut(args[i+1], "=")
		got[k] = v
	}
	if got["check_for_update_on_startup"] != "false" || len(got) != 4 {
		t.Fatalf("overrides %q", got)
	}
	// A TOML array of basic strings reads back as a JSON array here: the
	// state directory holds only escapes the two share.
	var gotArgs []string
	if err := json.Unmarshal([]byte(got["mcp_servers."+HomeServer+".args"]), &gotArgs); err != nil || !slices.Equal(gotArgs, serverArgs) {
		t.Fatalf("args override %s: %q, %v", got["mcp_servers."+HomeServer+".args"], gotArgs, err)
	}
	// A TOML basic string's escapes are a subset of Go's, so Unquote reads
	// it back; and it holds no raw newline or control character.
	for key, want := range map[string]string{"mcp_servers." + HomeServer + ".command": launch.Worker, "developer_instructions": trickyBrief} {
		v := got[key]
		if strings.ContainsFunc(v, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
			t.Errorf("%s holds a raw control character: %q", key, v)
		}
		if back, err := strconv.Unquote(v); err != nil || back != want {
			t.Errorf("%s = %s reads back as %q, %v", key, v, back, err)
		}
	}
}

func TestOpenCodeLoadsTheHomeToolsAndBriefFromItsOwnServer(t *testing.T) {
	_, args, env, _ := openCode{}.HomeCommand(launch)
	if !slices.Equal(args, []string{"--standalone"}) || len(env) != 1 {
		t.Fatalf("args %q env %q", args, env)
	}
	value, ok := strings.CutPrefix(env[0], "OPENCODE_CONFIG_CONTENT=")
	if !ok {
		t.Fatalf("env %q", env)
	}
	var cfg struct {
		MCP map[string]struct {
			Type    string   `json:"type"`
			Command []string `json:"command"`
			Enabled bool     `json:"enabled"`
		} `json:"mcp"`
		Instructions []string `json:"instructions"`
	}
	if err := json.Unmarshal([]byte(value), &cfg); err != nil {
		t.Fatal(err)
	}
	s := cfg.MCP[HomeServer]
	if len(cfg.MCP) != 1 || s.Type != "local" || !s.Enabled || !slices.Equal(s.Command, append([]string{launch.Worker}, serverArgs...)) ||
		!slices.Equal(cfg.Instructions, []string{launch.BriefFile}) {
		t.Fatalf("config %s", value)
	}
	noFile := launch
	noFile.BriefFile = "home-brief.md"
	if _, _, _, err := (openCode{}).HomeCommand(noFile); err == nil {
		t.Fatal("a relative brief file was accepted")
	}
}

func TestTOMLStringEscapesWhatTOMLRequires(t *testing.T) {
	for in, want := range map[string]string{
		``:             `""`,
		`plain`:        `"plain"`,
		`a"b\c`:        `"a\"b\\c"`,
		"\b\t\n\f\r":   `"\b\t\n\f\r"`,
		"\x00\x1f\x7f": `"\u0000\u001F\u007F"`,
		"é ✓":          `"é ✓"`,
	} {
		if got := tomlString(in); got != want {
			t.Errorf("tomlString(%q) = %s, want %s", in, got, want)
		}
	}
}
