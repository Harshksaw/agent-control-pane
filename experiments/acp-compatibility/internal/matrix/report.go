//go:build linux

package matrix

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/Harshksaw/agent-control-pane/experiments/acp-compatibility/internal/harness"
	"github.com/Harshksaw/agent-control-pane/experiments/acp-compatibility/internal/wire"
)

func writeJSON(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(b, '\n'), 0o644)
}

func writeTranscript(path string, frames []wire.Frame, redactIt bool) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	var buf bytes.Buffer
	for _, f := range frames {
		if redactIt {
			f.Raw = redactJSON(f.Raw)
		}
		b, err := json.Marshal(f)
		if err != nil {
			return err
		}
		buf.Write(b)
		buf.WriteByte('\n')
	}
	return os.WriteFile(path, buf.Bytes(), 0o644)
}

func header(title string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n\n", title)
	fmt.Fprintf(&b, "Generated %s by `go run ./cmd/spike` (or the matrix test) on %s/%s, %s.\n\n",
		time.Now().UTC().Format(time.RFC3339), runtime.GOOS, runtime.GOARCH, runtime.Version())
	for _, d := range Drivers() {
		fmt.Fprintf(&b, "- `%s`: %s\n", d.Name(), d.Module())
	}
	b.WriteString("\n")
	return b.String()
}

// WriteMockReport writes mock-matrix.{json,md} and per-run wire transcripts.
func WriteMockReport(results []*harness.Result, dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if err := writeJSON(filepath.Join(dir, "mock-matrix.json"), results); err != nil {
		return err
	}
	for _, r := range results {
		p := filepath.Join(dir, "transcripts", "mock", r.SDK, r.Scenario+".jsonl")
		if err := writeTranscript(p, r.Frames, false); err != nil {
			return err
		}
	}

	var sdks []string
	byKey := map[string]*harness.Result{}
	var scen []string
	seenS := map[string]bool{}
	for _, r := range results {
		if !seenS[r.Scenario] {
			seenS[r.Scenario] = true
			scen = append(scen, r.Scenario)
		}
		if _, ok := byKey[r.SDK]; !ok {
			byKey[r.SDK] = nil
			sdks = append(sdks, r.SDK)
		}
		byKey[r.SDK+"/"+r.Scenario] = r
	}

	var b strings.Builder
	b.WriteString(header("ACP mock matrix"))
	b.WriteString("Agent: `mockagent` (built with caelis-labs/acp-go-sdk v1.5.0, deterministic, no model). ")
	b.WriteString("Each cell is a fresh agent process: initialize, session/new, the scenario, then the SDK's shutdown and a /proc check that nothing survived.\n\n")
	b.WriteString("| Scenario | " + strings.Join(sdks, " | ") + " |\n|---|" + strings.Repeat("---|", len(sdks)) + "\n")
	for _, s := range scen {
		row := "| " + s + " |"
		for _, sdk := range sdks {
			r := byKey[sdk+"/"+s]
			mark := "FAIL"
			if r != nil && r.Pass {
				mark = "PASS"
			}
			row += fmt.Sprintf(" %s (%dms) |", mark, r.DurationMS)
		}
		b.WriteString(row + "\n")
	}

	b.WriteString("\n## Recorded evidence (info checks, not pass/fail)\n\n")
	for _, s := range scen {
		for _, sdk := range sdks {
			r := byKey[sdk+"/"+s]
			for _, c := range r.Checks {
				if c.Info {
					fmt.Fprintf(&b, "- **%s / %s** — %s: `%v`. %s\n", s, sdk, c.Name, c.OK, c.Detail)
				}
			}
		}
	}

	b.WriteString("\n## Details\n")
	for _, s := range scen {
		first := byKey[sdks[0]+"/"+s]
		fmt.Fprintf(&b, "\n### %s\n\n%s\n", s, first.Description)
		for _, sdk := range sdks {
			r := byKey[sdk+"/"+s]
			fmt.Fprintf(&b, "\n**%s** (%s)\n\n", sdk, map[bool]string{true: "PASS", false: "FAIL"}[r.Pass])
			for _, c := range r.Checks {
				tag := "pass"
				switch {
				case c.Info:
					tag = "info"
				case !c.OK:
					tag = "FAIL"
				}
				fmt.Fprintf(&b, "- [%s] %s", tag, c.Name)
				if c.Info {
					fmt.Fprintf(&b, " = `%t`", c.OK)
				}
				if c.Detail != "" {
					fmt.Fprintf(&b, ": `%s`", strings.ReplaceAll(c.Detail, "`", "'"))
				}
				b.WriteString("\n")
			}
			if r.PromptErr != "" {
				fmt.Fprintf(&b, "- prompt error surfaced by SDK: `%s`\n", r.PromptErr)
			}
			fmt.Fprintf(&b, "- transcript: `results/transcripts/mock/%s/%s.jsonl`\n", sdk, s)
		}
	}
	b.WriteString("\n## Process lifecycle per SDK\n\n")
	for _, sdk := range sdks {
		fmt.Fprintf(&b, "- `%s`: %s\n", sdk, byKey[sdk+"/"+scen[0]].Lifecycle)
	}
	return os.WriteFile(filepath.Join(dir, "mock-matrix.md"), []byte(b.String()), 0o644)
}

func pretty(raw json.RawMessage) string {
	if len(raw) == 0 {
		return "(none)"
	}
	var buf bytes.Buffer
	if json.Indent(&buf, raw, "", "  ") != nil {
		return string(raw)
	}
	return buf.String()
}

// sessionSummary pulls the interesting parts out of a session/new result
// without dumping the whole model catalogue.
func sessionSummary(raw json.RawMessage) string {
	var m map[string]json.RawMessage
	if json.Unmarshal(raw, &m) != nil {
		return "(unparseable)"
	}
	var keys []string
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	fmt.Fprintf(&b, "- top-level keys: `%s`\n", strings.Join(keys, "`, `"))
	if modes, ok := m["modes"]; ok {
		var mv struct {
			Current   string `json:"currentModeId"`
			Available []struct {
				ID string `json:"id"`
			} `json:"availableModes"`
		}
		_ = json.Unmarshal(modes, &mv)
		var ids []string
		for _, a := range mv.Available {
			ids = append(ids, a.ID)
		}
		fmt.Fprintf(&b, "- modes: current `%s`, available `%s`\n", mv.Current, strings.Join(ids, "`, `"))
	}
	if models, ok := m["models"]; ok {
		var mv struct {
			Current   string `json:"currentModelId"`
			Available []struct {
				ID string `json:"modelId"`
			} `json:"availableModels"`
		}
		_ = json.Unmarshal(models, &mv)
		var ids []string
		for _, a := range mv.Available {
			ids = append(ids, a.ID)
		}
		fmt.Fprintf(&b, "- models (unstable field): current `%s`, %d available: `%s`\n", mv.Current, len(ids), strings.Join(ids, "`, `"))
	}
	if co, ok := m["configOptions"]; ok {
		var opts []struct {
			ID       string `json:"id"`
			Category string `json:"category"`
			Current  any    `json:"currentValue"`
		}
		_ = json.Unmarshal(co, &opts)
		var ids []string
		for _, o := range opts {
			ids = append(ids, fmt.Sprintf("%s(%s)=%v", o.ID, o.Category, o.Current))
		}
		fmt.Fprintf(&b, "- configOptions: `%s`\n", strings.Join(ids, "`, `"))
	}
	if meta, ok := m["_meta"]; ok {
		var mm map[string]json.RawMessage
		_ = json.Unmarshal(meta, &mm)
		var ks []string
		for k := range mm {
			ks = append(ks, k)
		}
		sort.Strings(ks)
		fmt.Fprintf(&b, "- _meta keys: `%s`\n", strings.Join(ks, "`, `"))
	}
	return b.String()
}

// WriteRealReport writes real-adapters.{json,md} and redacted transcripts.
func WriteRealReport(results []*RealResult, dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	red := make([]*RealResult, len(results))
	for i, r := range results {
		c := *r
		c.InitWire = redactJSON(c.InitWire)
		c.SessionWire = redactJSON(c.SessionWire)
		c.SessionWireErr = redactJSON(c.SessionWireErr)
		if c.Init != nil {
			in := *c.Init
			in.Decoded = redactJSON(in.Decoded)
			c.Init = &in
		}
		if c.Session != nil {
			s := *c.Session
			s.Decoded = redactJSON(s.Decoded)
			c.Session = &s
		}
		red[i] = &c
		p := filepath.Join(dir, "transcripts", "real", r.Adapter.Name, r.SDK+".jsonl")
		if err := writeTranscript(p, r.Frames, true); err != nil {
			return err
		}
	}
	if err := writeJSON(filepath.Join(dir, "real-adapters.json"), red); err != nil {
		return err
	}

	var b strings.Builder
	b.WriteString(header("Real ACP adapters: handshake only"))
	b.WriteString("Each run: `npx -y <package>@<exact version>` in a fresh temp directory, `initialize` (protocolVersion 1, no fs/terminal capabilities), `session/new` (cwd = that temp directory, no MCP servers supplied in `mcpServers`; the Claude adapter still started servers from the user's local configuration), 3 s to collect follow-up notifications, then the SDK's shutdown and a /proc check of the whole process tree. Where the agent's PID was unknown the tree could not be checked; those rows say `unverified` instead of a survivor count. **No `session/prompt` was sent** (asserted from the wire transcript). Emails, organisation and plan are redacted.\n\n")
	b.WriteString("| Adapter | SDK | init | session/new | protocol | prompt sent | tree size | survivors after SDK shutdown | left at end |\n|---|---|---|---|---|---|---|---|---|\n")
	for _, r := range red {
		initS, sessS, proto := "ok", "ok", "-"
		if r.InitErr != "" {
			initS = "error"
		}
		if r.SessionErr != "" {
			sessS = "error"
		} else if r.Session == nil {
			sessS = "not run"
		}
		if r.Init != nil {
			proto = fmt.Sprint(r.Init.ProtocolVersion)
		}
		surv, left := fmt.Sprint(len(r.SurvivorsAfterSDK)), fmt.Sprint(len(r.LeftAtEnd))
		if r.CleanupInconclusive != "" {
			surv, left = "unverified", "unverified"
		}
		fmt.Fprintf(&b, "| %s@%s | %s | %s (%dms) | %s (%dms) | %s | %v | %d | %s | %s |\n",
			r.Adapter.Name, r.Adapter.Version, r.SDK, initS, r.InitMS, sessS, r.SessionMS, proto,
			r.PromptSent, len(r.TreeBeforeShutdown), surv, left)
	}

	done := map[string]bool{}
	for _, r := range red {
		if done[r.Adapter.Name] {
			continue
		}
		done[r.Adapter.Name] = true
		a := r.Adapter
		fmt.Fprintf(&b, "\n## %s\n\n- package: `%s@%s` (published %s)\n- version choice: %s\n", a.Name, a.Package, a.Version, a.Published, a.Why)
		fmt.Fprintf(&b, "\n### initialize result (wire, from the first SDK run)\n\n```json\n%s\n```\n", pretty(r.InitWire))
		if len(r.SessionWire) > 0 {
			fmt.Fprintf(&b, "\n### session/new result (summary)\n\n%s", sessionSummary(r.SessionWire))
		}
		if len(r.SessionWireErr) > 0 {
			fmt.Fprintf(&b, "\n### session/new error (wire)\n\n```json\n%s\n```\n", pretty(r.SessionWireErr))
		}
		for _, x := range red {
			if x.Adapter.Name != a.Name {
				continue
			}
			fmt.Fprintf(&b, "\n### %s via `%s`\n\n", a.Name, x.SDK)
			if x.InitErr != "" {
				fmt.Fprintf(&b, "- initialize error: `%s`\n", x.InitErr)
			}
			if x.SessionErr != "" {
				fmt.Fprintf(&b, "- session/new error: `%s`\n", x.SessionErr)
			}
			if x.Init != nil {
				fmt.Fprintf(&b, "- decoded: protocolVersion %d, agentInfo `%s %s`, authMethods `%v`\n", x.Init.ProtocolVersion, x.Init.AgentName, x.Init.AgentVersion, x.Init.AuthMethods)
			}
			fmt.Fprintf(&b, "- initialize fields on the wire that the SDK dropped when decoding: `%v`\n", x.InitDropped)
			fmt.Fprintf(&b, "- session/new fields on the wire that the SDK dropped when decoding: `%v`\n", x.SessionDropped)
			fmt.Fprintf(&b, "- agent-to-client messages on the wire: `%v`\n", x.WireNotifications)
			fmt.Fprintf(&b, "- session/update notifications written after the session/new response: %d\n", x.UpdatesAfterSessionResponse)
			var ups []string
			for _, e := range x.Updates {
				ups = append(ups, e.Kind+" "+e.Detail)
			}
			fmt.Fprintf(&b, "- delivered to client callbacks: `%v`\n", ups)
			var tree []string
			for _, p := range x.TreeBeforeShutdown {
				tree = append(tree, fmt.Sprintf("%d(ppid %d, pgid %d) %s", p.PID, p.PPID, p.PGID, p.Comm))
			}
			fmt.Fprintf(&b, "- process tree before shutdown (%d): `%s`\n", len(tree), strings.Join(tree, "; "))
			fmt.Fprintf(&b, "- shutdown: %dms, err=`%s`\n", x.ShutdownMS, x.ShutdownErr)
			if x.CleanupInconclusive != "" {
				fmt.Fprintf(&b, "- **cleanup not verified:** %s. The counts below are not evidence that the tree is gone.\n", x.CleanupInconclusive)
			}
			var surv []string
			for _, p := range x.SurvivorsAfterSDK {
				surv = append(surv, fmt.Sprintf("%d %s (pgid %d)", p.PID, p.Comm, p.PGID))
			}
			fmt.Fprintf(&b, "- survivors after SDK shutdown: `%v`\n", surv)
			if len(x.HarnessKill) > 0 {
				fmt.Fprintf(&b, "- harness kill actions: `%v`\n", x.HarnessKill)
			}
			fmt.Fprintf(&b, "- left at end: %d\n", len(x.LeftAtEnd))
			fmt.Fprintf(&b, "- transcript: `results/transcripts/real/%s/%s.jsonl`\n", a.Name, x.SDK)
		}
	}
	return os.WriteFile(filepath.Join(dir, "real-adapters.md"), []byte(b.String()), 0o644)
}
