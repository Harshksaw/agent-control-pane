// Package slots decides what the worker's terminal slots run (D-035). A slot
// is one tmux session running one agent in one folder. The main slot,
// RO_TMUX_SESSION (default ro-main), starts with the worker.
//
// tmux is the record of what runs: every session the worker creates carries
// the agent and folder in user options, and the worker announces those, not
// its configuration. tmux outlives the worker, so a changed RO_AGENT applies
// to the next session instead of mislabelling the running one.
package slots

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"
	"unicode/utf8"

	"github.com/Harshksaw/agent-control-pane/go/internal/worker/identity"
)

// The tmux user options a slot's session records.
const (
	OptionAgent = "@ro_agent"
	OptionDir   = "@ro_dir"
	// OptionRole is RoleHome on the Home slot's session (D-046), and unset
	// on the others.
	OptionRole = "@ro_role"
)

// The Home slot (D-046): one per worker, in the projects root.
const (
	RoleHome    = "home"
	HomeSession = "ro-home"
)

// ChoiceFile, in the worker's state directory, holds the browser's last
// choice for the main slot.
const ChoiceFile = "main-slot.json"

// Slot is an agent and the folder it runs in.
type Slot struct {
	Agent string
	Dir   string
}

// Choice is the browser's last choice for the main slot, with the
// configuration it overrode. It applies only while RO_AGENT and
// RO_WORKSPACE_DIR still have those values: the newest explicit choice
// wins.
type Choice struct {
	Agent    string    `json:"agent"`
	Dir      string    `json:"dir"`
	SetAt    time.Time `json:"set_at"`
	EnvAgent string    `json:"env_agent"`
	EnvDir   string    `json:"env_dir"`
}

// SaveChoice records the browser's choice for the main slot.
func SaveChoice(stateDir string, c Choice) error {
	return identity.WriteJSON(stateDir, ChoiceFile, c)
}

// LoadChoice reads the choice. A missing file returns an error wrapping
// fs.ErrNotExist.
func LoadChoice(stateDir string) (Choice, error) {
	b, err := os.ReadFile(filepath.Join(stateDir, ChoiceFile))
	if err != nil {
		return Choice{}, err
	}
	var c Choice
	if err := json.Unmarshal(b, &c); err != nil {
		return Choice{}, fmt.Errorf("%s: %w", ChoiceFile, err)
	}
	return c, nil
}

// Source says where the main slot's agent and folder came from.
type Source string

const (
	// FromTmux: the running session recorded them.
	FromTmux Source = "tmux"
	// FromUnrecorded: a running session from an older worker records
	// nothing, so the configuration is assumed. The control plane refuses
	// the announce if that guess is wrong.
	FromUnrecorded Source = "unrecorded"
	// FromChoice: no session runs; the browser's last choice starts.
	FromChoice Source = "browser"
	// FromConfig: no session runs; RO_AGENT and RO_WORKSPACE_DIR start.
	FromConfig Source = "config"
)

// Decision is what the main slot runs.
type Decision struct {
	Slot
	Source Source
	// Record says whether to record Slot in the session's options. False
	// only for FromUnrecorded, where the worker cannot know what runs.
	Record bool
	// Note explains a choice that was set aside, for the log; empty if none.
	Note string
}

// Tmux is what DecideMain asks tmux: *pty.Tmux for the main session.
type Tmux interface {
	Exists(ctx context.Context) bool
	Option(ctx context.Context, name string) (string, error)
}

// DecideMain decides what the main slot runs:
//
//  1. If its session is running and records an agent this worker knows and
//     a folder that exists, those.
//  2. If it is running without them, the configuration (FromUnrecorded).
//  3. Otherwise the browser's choice in stateDir, if the configuration
//     still equals what the choice overrode and the choice is still valid;
//     if the configuration changed, the choice file is removed.
//  4. Otherwise the configuration.
//
// known reports whether an adapter exists; resolve checks a folder the
// browser chose (projects.Roots.Resolve).
func DecideMain(ctx context.Context, tm Tmux, stateDir string, cfg Slot,
	known func(agent string) bool, resolve func(dir string) (string, error),
) Decision {
	if tm.Exists(ctx) {
		agent, errA := tm.Option(ctx, OptionAgent)
		dir, errD := tm.Option(ctx, OptionDir)
		if errA == nil && errD == nil && agent != "" && known(agent) && utf8.ValidString(dir) && isDir(dir) {
			return Decision{Slot: Slot{Agent: agent, Dir: dir}, Source: FromTmux, Record: true}
		}
		d := Decision{Slot: cfg, Source: FromUnrecorded}
		if agent != "" || dir != "" {
			d.Note = fmt.Sprintf("the running session records agent %q in %q, which this worker cannot use", agent, dir)
		}
		return d
	}
	c, err := LoadChoice(stateDir)
	switch {
	case os.IsNotExist(err):
		return Decision{Slot: cfg, Source: FromConfig, Record: true}
	case err != nil:
		return Decision{Slot: cfg, Source: FromConfig, Record: true, Note: "ignoring the browser's choice: " + err.Error()}
	case c.EnvAgent != cfg.Agent || c.EnvDir != cfg.Dir:
		note := "RO_AGENT or RO_WORKSPACE_DIR changed since the browser's choice; the configuration wins"
		if err := os.Remove(filepath.Join(stateDir, ChoiceFile)); err != nil && !os.IsNotExist(err) {
			note += "; removing " + ChoiceFile + ": " + err.Error()
		}
		return Decision{Slot: cfg, Source: FromConfig, Record: true, Note: note}
	}
	if !known(c.Agent) {
		return Decision{Slot: cfg, Source: FromConfig, Record: true,
			Note: fmt.Sprintf("ignoring the browser's choice: unknown agent %q", c.Agent)}
	}
	dir, err := resolve(c.Dir)
	if err != nil {
		return Decision{Slot: cfg, Source: FromConfig, Record: true,
			Note: "ignoring the browser's choice: " + err.Error()}
	}
	return Decision{Slot: Slot{Agent: c.Agent, Dir: dir}, Source: FromChoice, Record: true}
}

func isDir(dir string) bool {
	if dir == "" || !filepath.IsAbs(dir) {
		return false
	}
	fi, err := os.Stat(dir)
	return err == nil && fi.IsDir()
}
