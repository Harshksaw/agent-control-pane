//go:build linux

package matrix

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Harshksaw/agent-control-pane/experiments/acp-compatibility/internal/harness"
	"github.com/Harshksaw/agent-control-pane/experiments/acp-compatibility/internal/proctree"
	"github.com/Harshksaw/agent-control-pane/experiments/acp-compatibility/internal/wire"
)

// Adapter is a real ACP adapter launched through npx at an exact version.
type Adapter struct {
	Name      string `json:"name"`
	Package   string `json:"package"`
	Version   string `json:"version"`
	Published string `json:"published"` // npm publish time of Version
	Why       string `json:"why"`       // how the version was chosen
}

// RealResult is the handshake-only evidence for one (SDK, adapter) pair.
// No session/prompt is ever sent.
type RealResult struct {
	SDK     string  `json:"sdk"`
	Adapter Adapter `json:"adapter"`

	InitWire       json.RawMessage        `json:"initWire,omitempty"`
	InitErr        string                 `json:"initErr,omitempty"`
	Init           *harness.InitResult    `json:"init,omitempty"`
	InitDropped    []string               `json:"initDroppedBySDK,omitempty"`
	InitMS         int64                  `json:"initMs"`
	SessionWire    json.RawMessage        `json:"sessionWire,omitempty"`
	SessionWireErr json.RawMessage        `json:"sessionWireErr,omitempty"`
	SessionErr     string                 `json:"sessionErr,omitempty"`
	Session        *harness.SessionResult `json:"session,omitempty"`
	SessionDropped []string               `json:"sessionDroppedBySDK,omitempty"`
	SessionMS      int64                  `json:"sessionMs"`

	// Agent-to-client notifications seen on the wire, and those the SDK
	// delivered to the client callbacks.
	WireNotifications []string `json:"wireNotifications"`
	// session/update notifications the agent wrote after its session/new
	// response: the client learns the session id and must route these.
	UpdatesAfterSessionResponse int             `json:"updatesAfterSessionResponse"`
	Updates                     []harness.Event `json:"updates"`

	TreeBeforeShutdown []proctree.Proc `json:"treeBeforeShutdown"`
	ShutdownMS         int64           `json:"shutdownMs"`
	ShutdownErr        string          `json:"shutdownErr,omitempty"`
	// CleanupInconclusive is set when the tree could not be inspected.
	CleanupInconclusive string          `json:"cleanupInconclusive,omitempty"`
	SurvivorsAfterSDK   []proctree.Proc `json:"survivorsAfterSdkShutdown"`
	HarnessKill         []string        `json:"harnessKill,omitempty"`
	LeftAtEnd           []proctree.Proc `json:"leftAtEnd"`
	Lifecycle           string          `json:"lifecycle"`
	StderrTail          string          `json:"stderrTail,omitempty"`
	Frames              []wire.Frame    `json:"-"`
	PromptSent          bool            `json:"promptSent"` // always false; asserted
}

// RunReal performs initialize + session/new against each adapter with each
// driver, then shuts down and verifies process cleanup.
func RunReal(ctx context.Context, drivers []harness.Driver, adapters []Adapter) []*RealResult {
	var out []*RealResult
	for _, a := range adapters {
		for _, d := range drivers {
			out = append(out, runRealOne(ctx, d, a))
		}
	}
	return out
}

type tailBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf.Write(p)
	if t.buf.Len() > 64<<10 {
		b := t.buf.Bytes()
		keep := append([]byte(nil), b[len(b)-32<<10:]...)
		t.buf.Reset()
		t.buf.Write(keep)
	}
	return len(p), nil
}

func (t *tailBuffer) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	s := t.buf.String()
	if len(s) > 4000 {
		s = s[len(s)-4000:]
	}
	return s
}

func runRealOne(ctx context.Context, d harness.Driver, a Adapter) *RealResult {
	r := &RealResult{SDK: d.Name(), Adapter: a}
	cwd, err := os.MkdirTemp("", "acp-spike-real-")
	if err != nil {
		r.InitErr = err.Error()
		return r
	}
	defer os.RemoveAll(cwd)

	rec := harness.NewRecorder() // denies any permission request (none expected)
	stderr := &tailBuffer{}
	c, err := d.Start(ctx, harness.AgentSpec{
		Executable: "npx",
		Args:       []string{"-y", a.Package + "@" + a.Version},
		Dir:        cwd,
		Stderr:     stderr,
	}, rec)
	if err != nil {
		r.InitErr = "start: " + err.Error()
		return r
	}
	r.Lifecycle = c.Lifecycle()

	t0 := time.Now()
	ictx, cancel := context.WithTimeout(ctx, 4*time.Minute) // first npx run downloads
	init, err := c.Initialize(ictx)
	cancel()
	r.InitMS = time.Since(t0).Milliseconds()
	if err != nil {
		r.InitErr = err.Error()
	} else {
		r.Init = &init
		t1 := time.Now()
		sctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		sess, err := c.NewSession(sctx, cwd)
		cancel()
		r.SessionMS = time.Since(t1).Milliseconds()
		if err != nil {
			r.SessionErr = err.Error()
		} else {
			r.Session = &sess
		}
		// Collect notifications that follow session/new (commands, modes...).
		time.Sleep(3 * time.Second)
	}

	frames := c.Tap().Frames()
	r.Frames = frames
	r.InitWire, _ = wire.ResponseTo(frames, "c2a", "initialize")
	r.SessionWire, r.SessionWireErr = wire.ResponseTo(frames, "c2a", "session/new")
	if r.Init != nil {
		r.InitDropped = droppedKeys(r.InitWire, r.Init.Decoded)
	}
	if r.Session != nil {
		r.SessionDropped = droppedKeys(r.SessionWire, r.Session.Decoded)
	}
	for _, m := range wire.Methods(frames) {
		if strings.HasPrefix(m, "a2c notify") || strings.HasPrefix(m, "a2c request") {
			r.WireNotifications = append(r.WireNotifications, m)
		}
		if strings.Contains(m, "session/prompt") {
			r.PromptSent = true
		}
	}
	r.UpdatesAfterSessionResponse = updatesAfterResponse(frames, "session/new")
	for _, e := range rec.Events() {
		if strings.HasPrefix(e.Kind, "update:") || strings.HasPrefix(e.Kind, "permission:") {
			r.Updates = append(r.Updates, e)
		}
	}

	// Shut down with the SDK path and verify the whole tree is gone. Without
	// a valid agent PID the tree is empty and "no survivors" would mean
	// nothing, so the cleanup evidence is marked inconclusive instead.
	if c.AgentPID() <= 0 {
		r.CleanupInconclusive = "agent PID unknown; process-tree cleanup not verified"
	}
	tree := proctree.Tree(c.AgentPID())
	r.TreeBeforeShutdown = tree
	t2 := time.Now()
	shctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	if err := c.Shutdown(shctx); err != nil {
		r.ShutdownErr = err.Error()
	}
	cancel()
	r.ShutdownMS = time.Since(t2).Milliseconds()
	r.SurvivorsAfterSDK = nonNil(proctree.WaitGone(tree, 3*time.Second))
	if len(r.SurvivorsAfterSDK) > 0 {
		r.HarnessKill = proctree.KillAll(r.SurvivorsAfterSDK)
	}
	r.LeftAtEnd = nonNil(proctree.WaitGone(tree, 3*time.Second))
	r.StderrTail = redact(stderr.String())
	return r
}

func nonNil(p []proctree.Proc) []proctree.Proc {
	if p == nil {
		return []proctree.Proc{}
	}
	return p
}

var (
	emailRE = regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}`)
	// The account details adapters report in _auth/status_update: the
	// organisation, the subscription plan, and a label naming the plan.
	// JSON may put whitespace around the colon.
	accountRE = regexp.MustCompile(`"(organization|plan|label)"\s*:\s*"[^"]*"`)
)

func redact(s string) string {
	s = emailRE.ReplaceAllString(s, "<redacted-email>")
	return accountRE.ReplaceAllStringFunc(s, func(m string) string {
		key := m[:strings.Index(m[1:], `"`)+2]
		return key + `:"<redacted>"`
	})
}

func redactJSON(b json.RawMessage) json.RawMessage {
	if b == nil {
		return nil
	}
	return json.RawMessage(redact(string(b)))
}

// droppedKeys lists JSON object paths present on the wire but absent after
// the SDK decoded and re-encoded the value: fields the SDK cannot represent.
func droppedKeys(wireJSON, decoded json.RawMessage) []string {
	var a, b any
	if json.Unmarshal(wireJSON, &a) != nil || json.Unmarshal(decoded, &b) != nil {
		return nil
	}
	var out []string
	var walk func(path string, x, y any)
	walk = func(path string, x, y any) {
		switch xv := x.(type) {
		case map[string]any:
			yv, _ := y.(map[string]any)
			for k, v := range xv {
				p := path + "." + k
				w, ok := yv[k]
				if !ok {
					if !isEmpty(v) {
						out = append(out, p)
					}
					continue
				}
				walk(p, v, w)
			}
		case []any:
			yv, _ := y.([]any)
			for i := range xv {
				if i < len(yv) {
					walk(fmt.Sprintf("%s[%d]", path, i), xv[i], yv[i])
				}
			}
		}
	}
	walk("", a, b)
	// Collapse array indices so the list stays readable.
	idx := regexp.MustCompile(`\[\d+\]`)
	seen := map[string]bool{}
	var uniq []string
	for _, p := range out {
		p = idx.ReplaceAllString(p, "[]")
		if !seen[p] {
			seen[p] = true
			uniq = append(uniq, p)
		}
	}
	sort.Strings(uniq)
	return uniq
}

func isEmpty(v any) bool {
	switch x := v.(type) {
	case nil:
		return true
	case bool:
		return !x
	case float64:
		return x == 0
	case string:
		return x == ""
	}
	// An empty object is NOT empty: ACP advertises many capabilities by the
	// mere presence of {} (sessionCapabilities.fork, auth.logout, ...).
	return false
}

func updatesAfterResponse(frames []wire.Frame, method string) int {
	var id string
	after := false
	n := 0
	for _, f := range frames {
		var e struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		if json.Unmarshal(f.Raw, &e) != nil {
			continue
		}
		switch {
		case f.Dir == "c2a" && e.Method == method:
			id = string(e.ID)
		case f.Dir == "a2c" && e.Method == "" && id != "" && string(e.ID) == id:
			after = true
		case f.Dir == "a2c" && e.Method == "session/update" && after:
			n++
		}
	}
	return n
}
