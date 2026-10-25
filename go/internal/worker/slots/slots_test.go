package slots_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Harshksaw/agent-control-pane/go/internal/worker/slots"
)

type fakeTmux struct {
	exists  bool
	options map[string]string
	err     error
}

func (f fakeTmux) Exists(context.Context) bool { return f.exists }

func (f fakeTmux) Option(_ context.Context, name string) (string, error) {
	return f.options[name], f.err
}

func known(agent string) bool { return agent == "claude-code" || agent == "codex" }

// resolveIn accepts only folders under root, like projects.Roots.Resolve.
func resolveIn(root string) func(string) (string, error) {
	return func(dir string) (string, error) {
		if !strings.HasPrefix(dir, root+"/") {
			return "", errors.New("outside the root")
		}
		if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
			return "", errors.New("not a directory")
		}
		return dir, nil
	}
}

func TestDecideMain(t *testing.T) {
	root := t.TempDir()
	workspace := filepath.Join(root, "workspace")
	website := filepath.Join(root, "website")
	for _, d := range []string{workspace, website} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	notUTF8 := filepath.Join(root, "caf\xe9")
	notUTF8Err := os.Mkdir(notUTF8, 0o755)
	cfg := slots.Slot{Agent: "claude-code", Dir: workspace}
	choice := slots.Choice{Agent: "codex", Dir: website, SetAt: time.Now().UTC(), EnvAgent: "claude-code", EnvDir: workspace}

	for _, tc := range []struct {
		name       string
		tmux       fakeTmux
		choice     *slots.Choice
		cfg        slots.Slot
		want       slots.Slot
		source     slots.Source
		record     bool
		choiceKept bool
		notUTF8    bool
	}{
		{
			name: "running session that records its agent",
			tmux: fakeTmux{exists: true, options: map[string]string{slots.OptionAgent: "codex", slots.OptionDir: website}},
			cfg:  cfg, want: slots.Slot{Agent: "codex", Dir: website}, source: slots.FromTmux, record: true,
		},
		{
			name: "running session that records nothing",
			tmux: fakeTmux{exists: true},
			cfg:  cfg, want: cfg, source: slots.FromUnrecorded,
		},
		{
			name: "running session that records an unknown agent",
			tmux: fakeTmux{exists: true, options: map[string]string{slots.OptionAgent: "future-agent", slots.OptionDir: website}},
			cfg:  cfg, want: cfg, source: slots.FromUnrecorded,
		},
		{
			name: "running session whose recorded folder is gone",
			tmux: fakeTmux{exists: true, options: map[string]string{slots.OptionAgent: "codex", slots.OptionDir: filepath.Join(root, "gone")}},
			cfg:  cfg, want: cfg, source: slots.FromUnrecorded,
		},
		{
			name: "running session whose recorded folder is not UTF-8",
			tmux: fakeTmux{exists: true, options: map[string]string{slots.OptionAgent: "codex", slots.OptionDir: notUTF8}},
			cfg:  cfg, want: cfg, source: slots.FromUnrecorded, notUTF8: true,
		},
		{
			name: "tmux cannot be asked",
			tmux: fakeTmux{exists: true, err: errors.New("tmux broke")},
			cfg:  cfg, want: cfg, source: slots.FromUnrecorded,
		},
		{
			name: "no session and no choice",
			cfg:  cfg, want: cfg, source: slots.FromConfig, record: true,
		},
		{
			name:   "no session, a choice made under this configuration",
			choice: &choice, cfg: cfg,
			want: slots.Slot{Agent: "codex", Dir: website}, source: slots.FromChoice, record: true, choiceKept: true,
		},
		{
			name:   "no session, RO_AGENT changed since the choice",
			choice: &choice, cfg: slots.Slot{Agent: "codex", Dir: workspace},
			want: slots.Slot{Agent: "codex", Dir: workspace}, source: slots.FromConfig, record: true,
		},
		{
			name:   "no session, RO_WORKSPACE_DIR changed since the choice",
			choice: &choice, cfg: slots.Slot{Agent: "claude-code", Dir: website},
			want: slots.Slot{Agent: "claude-code", Dir: website}, source: slots.FromConfig, record: true,
		},
		{
			name:   "no session, the chosen folder is gone",
			choice: &slots.Choice{Agent: "codex", Dir: filepath.Join(root, "gone"), EnvAgent: "claude-code", EnvDir: workspace},
			cfg:    cfg, want: cfg, source: slots.FromConfig, record: true, choiceKept: true,
		},
		{
			name:   "no session, the chosen agent is unknown",
			choice: &slots.Choice{Agent: "future-agent", Dir: website, EnvAgent: "claude-code", EnvDir: workspace},
			cfg:    cfg, want: cfg, source: slots.FromConfig, record: true, choiceKept: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.notUTF8 && notUTF8Err != nil {
				t.Skipf("this file system refuses a name that is not UTF-8: %v", notUTF8Err)
			}
			state := t.TempDir()
			if tc.choice != nil {
				if err := slots.SaveChoice(state, *tc.choice); err != nil {
					t.Fatal(err)
				}
			}
			d := slots.DecideMain(context.Background(), tc.tmux, state, tc.cfg, known, resolveIn(root))
			if d.Slot != tc.want || d.Source != tc.source || d.Record != tc.record {
				t.Fatalf("DecideMain = %+v, want %+v from %s (record %v)", d, tc.want, tc.source, tc.record)
			}
			_, err := os.Stat(filepath.Join(state, slots.ChoiceFile))
			if kept := err == nil; tc.choice != nil && kept != tc.choiceKept {
				t.Fatalf("choice file kept = %v, want %v", kept, tc.choiceKept)
			}
		})
	}
}

func TestAnUnreadableChoiceIsIgnored(t *testing.T) {
	state := t.TempDir()
	if err := os.WriteFile(filepath.Join(state, slots.ChoiceFile), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := slots.Slot{Agent: "claude-code", Dir: t.TempDir()}
	d := slots.DecideMain(context.Background(), fakeTmux{}, state, cfg, known, resolveIn(""))
	if d.Slot != cfg || d.Source != slots.FromConfig || d.Note == "" {
		t.Fatalf("DecideMain with a broken choice file = %+v; want the configuration and a note", d)
	}
}

func TestChoiceRoundTripsAndIsPrivate(t *testing.T) {
	state := t.TempDir()
	want := slots.Choice{Agent: "codex", Dir: "/w", SetAt: time.Date(2026, 10, 18, 21, 4, 5, 0, time.UTC), EnvAgent: "claude-code", EnvDir: "/v"}
	if err := slots.SaveChoice(state, want); err != nil {
		t.Fatal(err)
	}
	got, err := slots.LoadChoice(state)
	if err != nil || got != want {
		t.Fatalf("LoadChoice = %+v, %v; want %+v", got, err, want)
	}
	fi, err := os.Stat(filepath.Join(state, slots.ChoiceFile))
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("choice file mode = %v, %v; want 0600", fi.Mode().Perm(), err)
	}
}
