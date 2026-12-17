// Package usage reads the AI usage the agents on this machine have caused
// and reports numbers only (D-053, spec
// docs/superpowers/specs/2026-10-28-worker-usage-design.md). Today's figures
// come from the agents' own files, read inside ro-worker (package native,
// D-058), or from CodeBurn; plan windows come from CodeBurn when it is
// installed, or from Codex's own files.
//
// Nothing here parses an agent's terminal output. The worker copies an
// allow-list of numbers and drops everything else, so a project name, a
// path, a session or a model never reaches the control plane.
package usage

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/usage/native"
)

const (
	// ReaderName is what the report calls CodeBurn; NativeReaderName, the
	// reader inside ro-worker (D-058).
	ReaderName       = "codeburn"
	NativeReaderName = "native"
	// supportedPrefix is the CodeBurn line this worker knows how to read.
	supportedPrefix = "0.9."
	program         = "codeburn"

	maxAgents     = 8
	maxWindows    = 8
	maxLabelRunes = 64
	// maxCount keeps a count a float64 can hold exactly.
	maxCount = 1 << 53
)

// providerOf maps an agent_type to CodeBurn's provider name. An agent not in
// it has no usage to report.
var providerOf = map[string]string{
	"claude-code": "claude",
	"codex":       "codex",
	"opencode":    "opencode",
}

// hasQuota lists the providers whose plan windows are read (CodeBurn's other
// providers are dropped).
var hasQuota = map[string]bool{"claude": true, "codex": true}

// Mode picks where the usage is read from (RO_USAGE_READER, D-058).
type Mode string

const (
	// ModeAuto, the default: today's figures from the agents' own files;
	// plan windows from CodeBurn when it is installed, otherwise Codex's
	// from its files.
	ModeAuto Mode = "auto"
	// ModeNative never runs CodeBurn.
	ModeNative Mode = "native"
	// ModeCodeBurn is D-053's reader: everything from CodeBurn.
	ModeCodeBurn Mode = "codeburn"
)

// ParseMode reads RO_USAGE_READER; ok is false for a value it does not know.
func ParseMode(s string) (m Mode, ok bool) {
	switch m := Mode(strings.ToLower(strings.TrimSpace(s))); m {
	case "":
		return ModeAuto, true
	case ModeAuto, ModeNative, ModeCodeBurn:
		return m, true
	}
	return ModeAuto, false
}

// Config configures a Reader.
type Config struct {
	// Mode is where the usage is read from; "" means ModeAuto.
	Mode Mode
	// Version is ro-worker's: the native reader's reader_version.
	Version string
	// Agents lists the agent_type values installed on this machine. It is
	// called on every read, so a newly installed agent counts at once.
	Agents func() []string
	// LookPath finds CodeBurn; nil means LookPathOrLocal.
	LookPath func(string) (string, error)
	// Off is RO_USAGE=off: nothing runs and the report says so.
	Off bool
	// QuotaOff is RO_USAGE_QUOTA=off: plan windows are not read.
	QuotaOff bool
	// Timeout bounds each command; zero means DefaultTimeout.
	Timeout time.Duration
	// Now gives the local time; nil means time.Now. For tests.
	Now func() time.Time
	// Run replaces the real command runner. For tests.
	Run func(ctx context.Context, args ...string) ([]byte, error)
	// Scan reads today's figures from the agents' files; nil means a
	// native.Scanner on the user's home. For tests.
	Scan func() native.Report
	// OpenCode replaces running `opencode`. For tests.
	OpenCode func(ctx context.Context, args ...string) ([]byte, error)
	Log      *slog.Logger
}

// LookPathOrLocal is exec.LookPath, then ~/.local/bin, where the installer
// and Install CodeBurn (D-088) put CodeBurn: a service's PATH may not list it.
func LookPathOrLocal(name string) (string, error) {
	path, err := exec.LookPath(name)
	if err == nil {
		return path, nil
	}
	if local, ok := localBin(name); ok {
		return local, nil
	}
	return "", err
}

// defaultLookPath finds CodeBurn in ~/.local/bin first, where Install
// CodeBurn (D-088) and the installer put the version this worker reads, so an
// older copy earlier on the PATH does not hide it; anything else on the PATH
// first.
func defaultLookPath(name string) (string, error) {
	if name == program {
		if local, ok := localBin(name); ok {
			return local, nil
		}
	}
	return LookPathOrLocal(name)
}

// localBin is ~/.local/bin/name when it is a file that can run.
func localBin(name string) (string, bool) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", false
	}
	local := filepath.Join(home, ".local", "bin", name)
	if st, err := os.Stat(local); err == nil && st.Mode().IsRegular() && st.Mode().Perm()&0o111 != 0 {
		return local, true
	}
	return "", false
}

// Reader makes one usage report at a time.
type Reader struct {
	cfg  Config
	busy sync.Mutex
}

// NewReader returns a Reader.
func NewReader(cfg Config) *Reader {
	if cfg.LookPath == nil {
		cfg.LookPath = defaultLookPath
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = DefaultTimeout
	}
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	if cfg.Mode == "" {
		cfg.Mode = ModeAuto
	}
	if cfg.Mode != ModeCodeBurn && cfg.Scan == nil {
		cfg.Scan = homeScanner(cfg.Log)
	}
	return &Reader{cfg: cfg}
}

// Collect reads the usage now. It returns nil when another read is still
// running (that tick is skipped), never a partly made report.
func (r *Reader) Collect(ctx context.Context) *workerv1.UsageReport {
	if !r.busy.TryLock() {
		return nil
	}
	defer r.busy.Unlock()
	start := r.cfg.Now()
	rep := &workerv1.UsageReport{
		Reader:          ReaderName,
		CollectedUnixMs: start.UnixMilli(),
		Day:             start.Format("2006-01-02"),
	}
	if r.cfg.Mode != ModeCodeBurn {
		rep.Reader, rep.ReaderVersion = NativeReaderName, cleanString(r.cfg.Version, maxLabelRunes)
	}
	if r.cfg.Off {
		rep.Status, rep.Day, rep.Detail = workerv1.UsageReport_STATUS_OFF, "", "switched off with RO_USAGE=off"
		return rep
	}
	if r.cfg.Mode != ModeCodeBurn {
		return r.collectNative(ctx, rep)
	}
	return r.collectCodeBurn(ctx, rep)
}

// installed lists the agents on this machine that have usage, in order.
func (r *Reader) installed() []string {
	var agents []string
	for _, a := range r.cfg.Agents() {
		if _, ok := providerOf[a]; ok && !slices.Contains(agents, a) {
			agents = append(agents, a)
		}
	}
	slices.Sort(agents)
	if len(agents) > maxAgents {
		agents = agents[:maxAgents]
	}
	return agents
}

// collectCodeBurn is D-053's reader: CodeBurn for everything.
func (r *Reader) collectCodeBurn(ctx context.Context, rep *workerv1.UsageReport) *workerv1.UsageReport {
	path, err := r.cfg.LookPath(program)
	if err != nil {
		rep.Status, rep.Day, rep.Detail = workerv1.UsageReport_STATUS_NOT_INSTALLED, "", "CodeBurn is not on this machine's PATH"
		return rep
	}
	run := r.cfg.Run
	if run == nil {
		run = execRunner(path, r.cfg.Timeout, r.cfg.Log)
	}

	out, err := run(ctx, "--version")
	if err != nil {
		rep.Status, rep.Detail = workerv1.UsageReport_STATUS_FAILED, failure(err, "could not read CodeBurn's version")
		return rep
	}
	version := cleanString(strings.TrimSpace(string(out)), maxLabelRunes)
	rep.ReaderVersion = version
	if !strings.HasPrefix(version, supportedPrefix) {
		rep.Status, rep.Detail = workerv1.UsageReport_STATUS_UNSUPPORTED, "this worker reads CodeBurn "+supportedPrefix+"x"
		return rep
	}

	agents := r.installed()

	// Today's figures, per agent. A report that fails leaves that agent out
	// of Today; the others still count.
	today := map[string]*workerv1.UsageReport_Today{}
	var lastErr error
	for _, a := range agents {
		out, err := run(ctx, "report", "-p", "today", "--provider", providerOf[a], "--format", "json")
		if err == nil {
			var t *workerv1.UsageReport_Today
			if t, err = decodeReport(out); err == nil {
				today[a] = t
				continue
			}
		}
		lastErr = err
		r.cfg.Log.Info("usage report skipped", slog.String("agent_type", a), slog.String("error", err.Error()))
	}

	// Plan windows, for the providers that have them.
	quota := map[string]quotaPlan{}
	quotaOK := false
	if !r.cfg.QuotaOff {
		if out, err := run(ctx, "quota", "--format", "json"); err != nil {
			r.cfg.Log.Info("usage quota skipped", slog.String("error", err.Error()))
		} else if q, err := decodeQuota(out); err != nil {
			r.cfg.Log.Info("usage quota skipped", slog.String("error", err.Error()))
		} else {
			quotaOK = true
			for _, a := range agents {
				if p, ok := q[providerOf[a]]; ok {
					quota[a] = p
				}
			}
		}
	}

	for _, a := range agents {
		u := &workerv1.UsageReport_AgentUsage{AgentType: a, Today: today[a]}
		if hasQuota[providerOf[a]] {
			if p, ok := quota[a]; ok && quotaOK {
				u.Plan, u.Quota = p.name, p.windows
			} else {
				u.QuotaUnavailable = true
			}
		}
		if u.Today == nil && len(u.Quota) == 0 && !u.QuotaUnavailable {
			continue // nothing was read for it
		}
		rep.Agents = append(rep.Agents, u)
	}
	// Failed when every attempt gave nothing: no agent has a figure or a window.
	usable := false
	for _, u := range rep.Agents {
		usable = usable || u.Today != nil || len(u.Quota) > 0
	}
	if len(agents) > 0 && !usable {
		rep.Status, rep.Detail = workerv1.UsageReport_STATUS_FAILED, failure(lastErr, "report failed")
		rep.Agents = nil
		return rep
	}
	rep.Status = workerv1.UsageReport_STATUS_OK
	return rep
}

// failure is the detail for a failed read, from the error that ended it.
func failure(err error, fallback string) string {
	switch {
	case errors.Is(err, errTimedOut):
		return "timed out"
	case errors.Is(err, errTooLarge):
		return "output too large"
	case errors.Is(err, errUnreadable):
		return "unreadable output"
	}
	return fallback
}

var errUnreadable = errors.New("unreadable output")

// reportJSON is the part of `codeburn report --format json` that is read.
// Everything else in the document, per-project and per-model arrays
// included, is dropped by the decoder.
type reportJSON struct {
	Overview *struct {
		Cost            float64 `json:"cost"`
		Calls           float64 `json:"calls"`
		Sessions        float64 `json:"sessions"`
		CacheHitPercent float64 `json:"cacheHitPercent"`
		Tokens          struct {
			Input      float64 `json:"input"`
			Output     float64 `json:"output"`
			CacheRead  float64 `json:"cacheRead"`
			CacheWrite float64 `json:"cacheWrite"`
		} `json:"tokens"`
	} `json:"overview"`
}

func decodeReport(b []byte) (*workerv1.UsageReport_Today, error) {
	var d reportJSON
	if err := json.Unmarshal(b, &d); err != nil || d.Overview == nil {
		return nil, errUnreadable
	}
	o := d.Overview
	return &workerv1.UsageReport_Today{
		CostUsd:          money(o.Cost),
		Calls:            count(o.Calls),
		Sessions:         uint32(min(count(o.Sessions), math.MaxUint32)),
		InputTokens:      count(o.Tokens.Input),
		OutputTokens:     count(o.Tokens.Output),
		CacheReadTokens:  count(o.Tokens.CacheRead),
		CacheWriteTokens: count(o.Tokens.CacheWrite),
		CacheHitPct:      percent(o.CacheHitPercent),
	}, nil
}

// quotaJSON is the part of `codeburn quota --format json` that is read.
type quotaJSON struct {
	Providers []struct {
		ID        string `json:"id"`
		Available bool   `json:"available"`
		Plan      string `json:"plan"`
		Windows   []struct {
			Label    string          `json:"label"`
			UsedPct  *float64        `json:"usedPct"`
			ResetsAt json.RawMessage `json:"resetsAt"`
		} `json:"windows"`
	} `json:"providers"`
}

// quotaPlan is one provider's plan name and windows.
type quotaPlan struct {
	name    string
	windows []*workerv1.UsageReport_QuotaWindow
}

// decodeQuota returns the plan of each available provider that has windows
// read here, by CodeBurn's provider id.
func decodeQuota(b []byte) (map[string]quotaPlan, error) {
	var d quotaJSON
	if err := json.Unmarshal(b, &d); err != nil || d.Providers == nil {
		return nil, errUnreadable
	}
	out := map[string]quotaPlan{}
	for _, p := range d.Providers {
		if !hasQuota[p.ID] || !p.Available {
			continue
		}
		plan := quotaPlan{name: cleanString(p.Plan, maxLabelRunes)}
		for _, w := range p.Windows {
			if w.UsedPct == nil || len(plan.windows) >= maxWindows {
				continue
			}
			plan.windows = append(plan.windows, &workerv1.UsageReport_QuotaWindow{
				Label:          cleanString(w.Label, maxLabelRunes),
				UsedPct:        percent(*w.UsedPct),
				ResetsAtUnixMs: resetsAt(w.ResetsAt),
			})
		}
		out[p.ID] = plan
	}
	return out, nil
}

// resetsAt reads a reset time given as an RFC 3339 string, or as a number of
// milliseconds or seconds since the epoch; anything else is 0, "no reset
// time".
func resetsAt(raw json.RawMessage) int64 {
	s := strings.TrimSpace(string(raw))
	if s == "" || s == "null" {
		return 0
	}
	if strings.HasPrefix(s, `"`) {
		var str string
		if json.Unmarshal(raw, &str) != nil {
			return 0
		}
		t, err := time.Parse(time.RFC3339Nano, str)
		if err != nil {
			return 0
		}
		return t.UnixMilli()
	}
	var n float64
	if json.Unmarshal(raw, &n) != nil || !finite(n) || n <= 0 {
		return 0
	}
	if n < 1e11 { // seconds
		n *= 1000
	}
	if n > 1e15 {
		return 0
	}
	return int64(n)
}

func finite(f float64) bool { return !math.IsNaN(f) && !math.IsInf(f, 0) }

// money is a cost: finite and not negative, else 0.
func money(f float64) float64 {
	if !finite(f) || f < 0 {
		return 0
	}
	return math.Min(f, maxCount)
}

// count is a whole number: finite and not negative, else 0.
func count(f float64) uint64 {
	if !finite(f) || f < 0 {
		return 0
	}
	return uint64(math.Min(math.Floor(f), maxCount))
}

// percent is 0 to 100; a number that is not finite is 0.
func percent(f float64) float64 {
	if !finite(f) {
		return 0
	}
	return math.Max(0, math.Min(f, 100))
}

// cleanString makes s fit a protobuf string and the page: valid UTF-8, each
// control character replaced, at most n characters.
func cleanString(s string, n int) string {
	s = strings.ToValidUTF8(s, string(utf8.RuneError))
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return utf8.RuneError
		}
		return r
	}, s)
	if utf8.RuneCountInString(s) > n {
		s = string([]rune(s)[:n])
	}
	return s
}
