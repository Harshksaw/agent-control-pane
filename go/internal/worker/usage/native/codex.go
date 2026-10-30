package native

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// PlanWindows are an agent's plan limits as its file last reported them.
type PlanWindows struct {
	// At is when the agent reported them.
	At time.Time
	// Plan is the plan's name, such as "Plus"; it may be empty.
	Plan    string
	Windows []Window
}

// Window is one plan limit. Its label is made here from the window's length,
// never copied from the file.
type Window struct {
	Label    string
	UsedPct  float64
	ResetsAt time.Time
}

// Live returns the windows that have not reset by now: a window that has
// reset says nothing about the new one (spec §2).
func (p PlanWindows) Live(now time.Time) []Window {
	var out []Window
	for _, w := range p.Windows {
		if !w.ResetsAt.IsZero() && !w.ResetsAt.After(now) {
			continue
		}
		out = append(out, w)
	}
	return out
}

// CodexRead is what one read of a Codex rollout found.
type CodexRead struct {
	Read
	// Windows are the latest plan limits in this read, or nil.
	Windows *PlanWindows
}

// CodexFile reads one Codex rollout (~/.codex/sessions/YYYY/MM/DD/rollout-*.jsonl)
// across reads: the thread, its session and the model come from earlier
// lines of the same file, so a read that continues where the last stopped
// still knows them.
type CodexFile struct {
	thread, session, model string
}

// maxPlanRunes bounds the plan's name.
const maxPlanRunes = 32

// codexMarks are the line types read; other lines are not decoded at all.
var codexMarks = [][]byte{[]byte(`"session_meta"`), []byte(`"turn_context"`), []byte(`"token_count"`), []byte(`"token_usage_record"`)}

type codexLine struct {
	Timestamp string          `json:"timestamp"`
	Type      string          `json:"type"`
	Payload   json.RawMessage `json:"payload"`
}

// codexUsage is one of Codex's token blocks. input_tokens includes the cached
// tokens; output_tokens includes reasoning (N0).
type codexUsage struct {
	InputTokens       uint64 `json:"input_tokens"`
	CachedInputTokens uint64 `json:"cached_input_tokens"`
	CacheWriteTokens  uint64 `json:"cache_write_input_tokens"`
	OutputTokens      uint64 `json:"output_tokens"`
	TotalTokens       uint64 `json:"total_tokens"`
}

type codexWindow struct {
	UsedPercent   *float64 `json:"used_percent"`
	WindowMinutes uint64   `json:"window_minutes"`
	ResetsAt      int64    `json:"resets_at"`
}

// Read reads the rollout from where the last read stopped (the caller seeks
// r there) and returns the calls in its complete lines, and the latest plan
// limits among them.
//
// Codex records each call twice: a token_count event and a
// token_usage_record (N0). Both carry the thread's running total after the
// call, so both get the same Key, thread and running total, and the caller's
// one-per-Key dedupe keeps one. An older Codex that writes only token_count
// is read the same way, and a repeated event, with the same running total,
// is the same call.
func (f *CodexFile) Read(r io.Reader) (CodexRead, error) { return f.read(r, MaxLine) }

func (f *CodexFile) read(r io.Reader, maxLine int) (CodexRead, error) {
	var rd CodexRead
	consumed, tooLong, err := scanLines(r, maxLine, func(line []byte) {
		c, w, ok, err := f.parse(line)
		switch {
		case err != nil:
			rd.Bad++
			return
		case ok:
			rd.Calls = append(rd.Calls, c)
		}
		if w != nil && (rd.Windows == nil || !w.At.Before(rd.Windows.At)) {
			rd.Windows = w
		}
	})
	rd.Consumed, rd.TooLong = consumed, tooLong
	return rd, err
}

// parse reads one line: it updates the file's thread, session or model, or
// returns a call, plan limits, or both.
func (f *CodexFile) parse(line []byte) (c Call, w *PlanWindows, ok bool, err error) {
	if !markedCodex(line) {
		return Call{}, nil, false, nil
	}
	var l codexLine
	if err := json.Unmarshal(line, &l); err != nil {
		return Call{}, nil, false, fmt.Errorf("%w: not a JSON object", errUnreadable)
	}
	switch l.Type {
	case "session_meta":
		var p struct {
			ID        string `json:"id"`
			SessionID string `json:"session_id"`
		}
		if err := json.Unmarshal(l.Payload, &p); err != nil || p.ID == "" || len(p.ID) > maxID || len(p.SessionID) > maxID {
			return Call{}, nil, false, fmt.Errorf("%w: no usable session_meta", errUnreadable)
		}
		f.thread, f.session = p.ID, p.SessionID
		if f.session == "" {
			f.session = p.ID
		}
		return Call{}, nil, false, nil
	case "turn_context":
		var p struct {
			Model json.RawMessage `json:"model"`
		}
		var model string
		if json.Unmarshal(l.Payload, &p) == nil && json.Unmarshal(p.Model, &model) == nil && len(model) <= maxID {
			f.model = model
		}
		return Call{}, nil, false, nil
	case "token_usage_record":
		var p struct {
			ThreadID    string      `json:"thread_id"`
			SessionID   string      `json:"session_id"`
			Usage       *codexUsage `json:"usage"`
			ThreadUsage *codexUsage `json:"thread_token_usage"`
		}
		if err := json.Unmarshal(l.Payload, &p); err != nil || p.Usage == nil || p.ThreadUsage == nil {
			return Call{}, nil, false, fmt.Errorf("%w: no usage in a token_usage_record", errUnreadable)
		}
		thread, session := p.ThreadID, p.SessionID
		if thread == "" {
			thread = f.thread
		}
		if session == "" {
			session = f.session
		}
		c, err := f.call(l.Timestamp, thread, session, *p.Usage, p.ThreadUsage.TotalTokens)
		return c, nil, err == nil, err
	case "event_msg":
		var p struct {
			Type string `json:"type"`
			Info *struct {
				Last  *codexUsage `json:"last_token_usage"`
				Total *codexUsage `json:"total_token_usage"`
			} `json:"info"`
			RateLimits json.RawMessage `json:"rate_limits"`
		}
		if err := json.Unmarshal(l.Payload, &p); err != nil {
			return Call{}, nil, false, fmt.Errorf("%w: an event that cannot be read", errUnreadable)
		}
		if p.Type != "token_count" {
			return Call{}, nil, false, nil
		}
		// Plan limits that cannot be read leave the windows out; the call
		// still counts (spec §8).
		w := planWindows(l.Timestamp, p.RateLimits)
		if p.Info == nil || p.Info.Last == nil || p.Info.Total == nil {
			return Call{}, w, false, nil // limits only
		}
		c, err := f.call(l.Timestamp, f.thread, f.session, *p.Info.Last, p.Info.Total.TotalTokens)
		return c, w, err == nil, err
	}
	return Call{}, nil, false, nil
}

func markedCodex(line []byte) bool {
	for _, m := range codexMarks {
		if bytes.Contains(line, m) {
			return true
		}
	}
	return false
}

// call makes the Call for one of Codex's two records of a call.
func (f *CodexFile) call(ts, thread, session string, u codexUsage, runningTotal uint64) (Call, error) {
	if thread == "" {
		return Call{}, fmt.Errorf("%w: a call before the file's session_meta", errUnreadable)
	}
	if len(thread) > maxID || len(session) > maxID {
		return Call{}, fmt.Errorf("%w: an id is too long", errUnreadable)
	}
	at, err := time.Parse(time.RFC3339Nano, ts)
	if err != nil {
		return Call{}, fmt.Errorf("%w: no valid timestamp", errUnreadable)
	}
	if u.CachedInputTokens > u.InputTokens {
		return Call{}, fmt.Errorf("%w: more cached input than input", errUnreadable)
	}
	t := Tokens{
		Input: u.InputTokens - u.CachedInputTokens, Output: u.OutputTokens,
		CacheRead: u.CachedInputTokens, CacheWrite: u.CacheWriteTokens,
	}
	if t.Input > maxTokens || t.Output > maxTokens || t.CacheRead > maxTokens || t.CacheWrite > maxTokens || runningTotal > maxTokens {
		return Call{}, fmt.Errorf("%w: a token count is out of range", errUnreadable)
	}
	return Call{
		Key: thread + "\x00" + strconv.FormatUint(runningTotal, 10), Model: f.model,
		Session: session, At: at, Tokens: t,
	}, nil
}

// planWindows reads a token_count event's rate_limits, or returns nil when
// there are none or they cannot be read.
func planWindows(ts string, raw json.RawMessage) *PlanWindows {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	at, err := time.Parse(time.RFC3339Nano, ts)
	if err != nil {
		return nil
	}
	var rl struct {
		Primary   *codexWindow `json:"primary"`
		Secondary *codexWindow `json:"secondary"`
		PlanType  string       `json:"plan_type"`
	}
	if json.Unmarshal(raw, &rl) != nil {
		return nil
	}
	p := &PlanWindows{At: at, Plan: planName(rl.PlanType)}
	for _, cw := range []*codexWindow{rl.Primary, rl.Secondary} {
		if cw == nil || cw.UsedPercent == nil || cw.WindowMinutes == 0 {
			continue
		}
		w := Window{Label: windowLabel(cw.WindowMinutes), UsedPct: min(max(*cw.UsedPercent, 0), 100)}
		if cw.ResetsAt > 0 && cw.ResetsAt < 1<<40 { // seconds; a later value is not a time
			w.ResetsAt = time.Unix(cw.ResetsAt, 0)
		}
		p.Windows = append(p.Windows, w)
	}
	if len(p.Windows) == 0 {
		return nil
	}
	return p
}

// windowLabel names a window by its length, as CodeBurn does for the common
// ones ("5-hour", "Weekly").
func windowLabel(minutes uint64) string {
	switch {
	case minutes == 7*24*60:
		return "Weekly"
	case minutes%(24*60) == 0:
		return strconv.FormatUint(minutes/(24*60), 10) + "-day"
	case minutes%60 == 0:
		return strconv.FormatUint(minutes/60, 10) + "-hour"
	}
	return strconv.FormatUint(minutes, 10) + "-minute"
}

// planName keeps a plan type that is a plain word, capitalised as CodeBurn
// shows it ("plus" becomes "Plus"), and drops anything else.
func planName(s string) string {
	if s == "" || len([]rune(s)) > maxPlanRunes {
		return ""
	}
	for _, r := range s {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != ' ' && r != '-' && r != '_' {
			return ""
		}
	}
	s = strings.ReplaceAll(s, "_", " ")
	r := []rune(s)
	r[0] = unicode.ToUpper(r[0])
	return string(r)
}
