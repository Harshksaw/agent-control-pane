package native

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"
)

// Tokens are one call's token counts. Input is the input that was not read
// from the cache. CacheWrite1h is the part of CacheWrite kept for an hour,
// which costs more than the rest (Claude Code; N5).
type Tokens struct {
	Input, Output, CacheRead, CacheWrite, CacheWrite1h uint64
}

// Call is one API call as an agent's file records it, and only what the
// usage needs: an id to dedupe it, the model to price it, the session to
// count sessions and the time to place it in a day. None of it leaves the
// worker except as totals (D-053).
type Call struct {
	// Key identifies the call: lines with the same Key record the same call.
	Key     string
	Model   string
	Session string
	At      time.Time
	Tokens  Tokens
}

// Read is what one read of an agent's file found.
type Read struct {
	Calls []Call
	// Consumed is how many bytes of complete lines were read: where the next
	// read of the file continues.
	Consumed int64
	// Bad counts lines that record a call but cannot be read; TooLong, lines
	// longer than MaxLine.
	Bad, TooLong int
}

const (
	// maxID bounds the ids, model and session kept from a line. A real one
	// is far shorter; a longer one is a line that cannot be read.
	maxID = 256
	// maxTokens keeps a count, and a day's sum of them, exact in a float64.
	maxTokens = 1 << 53
	// synthetic is the model Claude Code writes on messages it makes itself,
	// such as an API error: no call was made, so none is counted.
	synthetic = "<synthetic>"
)

var errUnreadable = errors.New("unreadable line")

// claudeLine is the part of a Claude Code session line the usage needs.
// Nothing else is decoded, so message text, tool input, paths (cwd) and git
// data are never kept.
type claudeLine struct {
	Type      string `json:"type"`
	Timestamp string `json:"timestamp"`
	RequestID string `json:"requestId"`
	SessionID string `json:"sessionId"`
	Message   *struct {
		ID    string `json:"id"`
		Model string `json:"model"`
		Usage *struct {
			InputTokens         uint64 `json:"input_tokens"`
			OutputTokens        uint64 `json:"output_tokens"`
			CacheReadTokens     uint64 `json:"cache_read_input_tokens"`
			CacheCreationTokens uint64 `json:"cache_creation_input_tokens"`
			CacheCreation       *struct {
				OneHour uint64 `json:"ephemeral_1h_input_tokens"`
			} `json:"cache_creation"`
		} `json:"usage"`
	} `json:"message"`
}

// assistant marks the only entries that carry usage; other lines are not
// decoded at all, which keeps large entries (attachments) cheap.
var assistant = []byte(`"assistant"`)

// ParseClaude decodes one line of a Claude Code session file
// (~/.claude/projects/<project>/<session>.jsonl). ok is false for a line that
// records no API call: another entry type, no usage, or a message Claude Code
// made itself. err is set for an assistant entry that cannot be read: not
// JSON, a count that is not a whole number in range, or a missing time or
// message id.
//
// Claude Code writes one line per content block of a message, each with the
// same message id, request id and usage (N0), so one call may come back
// several times with the same Key; the caller keeps one.
func ParseClaude(line []byte) (c Call, ok bool, err error) {
	if !bytes.Contains(line, assistant) {
		return Call{}, false, nil
	}
	var l claudeLine
	if err := json.Unmarshal(line, &l); err != nil {
		return Call{}, false, fmt.Errorf("%w: not a JSON object", errUnreadable)
	}
	if l.Type != "assistant" || l.Message == nil || l.Message.Usage == nil || l.Message.Model == synthetic {
		return Call{}, false, nil
	}
	m, u := l.Message, l.Message.Usage
	if m.ID == "" {
		return Call{}, false, fmt.Errorf("%w: no message id", errUnreadable)
	}
	if len(m.ID) > maxID || len(l.RequestID) > maxID || len(m.Model) > maxID || len(l.SessionID) > maxID {
		return Call{}, false, fmt.Errorf("%w: an id is too long", errUnreadable)
	}
	at, err := time.Parse(time.RFC3339Nano, l.Timestamp)
	if err != nil {
		return Call{}, false, fmt.Errorf("%w: no valid timestamp", errUnreadable)
	}
	t := Tokens{Input: u.InputTokens, Output: u.OutputTokens, CacheRead: u.CacheReadTokens, CacheWrite: u.CacheCreationTokens}
	if u.CacheCreation != nil {
		t.CacheWrite1h = u.CacheCreation.OneHour
	}
	if t.Input > maxTokens || t.Output > maxTokens || t.CacheRead > maxTokens || t.CacheWrite > maxTokens {
		return Call{}, false, fmt.Errorf("%w: a token count is out of range", errUnreadable)
	}
	if t.CacheWrite1h > t.CacheWrite {
		return Call{}, false, fmt.Errorf("%w: more hour-long cache writes than cache writes", errUnreadable)
	}
	return Call{
		Key: m.ID + "\x00" + l.RequestID, Model: m.Model, Session: l.SessionID,
		At: at, Tokens: t,
	}, true, nil
}

// ReadClaude reads a Claude Code session file from where the last read
// stopped (the caller seeks r there) and returns the calls in its complete
// lines.
func ReadClaude(r io.Reader) (Read, error) { return readClaude(r, MaxLine) }

func readClaude(r io.Reader, maxLine int) (Read, error) {
	var rd Read
	consumed, tooLong, err := scanLines(r, maxLine, func(line []byte) {
		c, ok, err := ParseClaude(line)
		switch {
		case err != nil:
			rd.Bad++
		case ok:
			rd.Calls = append(rd.Calls, c)
		}
	})
	rd.Consumed, rd.TooLong = consumed, tooLong
	return rd, err
}
