//go:build unix

package executor_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Harshksaw/agent-control-pane/go/internal/worker/executor"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/git"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/git/gittest"
)

// A run's sign-in never outlives the run (D-077): the worker deletes the
// files it wrote itself, on every end, whatever happens to the rest of the
// run's folder, and a restarted worker deletes those an earlier process
// left.

const signInFile = ".credentials.json"

// rmFails is an env(1) for the run user that refuses to run rm, as if the
// run user's clean-up failed.
func rmFails(t *testing.T) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "env")
	script := "#!/bin/sh\nfor a in \"$@\"; do [ \"$a\" = rm ] && { echo 'rm: refused' >&2; exit 1; }; done\nexec /usr/bin/env \"$@\"\n"
	if err := os.WriteFile(p, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return p
}

// The fetch back fails, so the clone is kept and the run user removes the
// rest; here that fails too. The sign-in is gone all the same. With the
// run user's clean-up working, and with a fetch back that works but a
// clean-up that does not, it is gone as well.
func TestRunUserSignInIsRemovedWhateverTheCleanUpDoes(t *testing.T) {
	for _, tc := range []struct {
		name        string
		dropBranch  bool
		rmFails     bool
		keepsTheRun bool
	}{
		{"fetch back and rm fail", true, true, true},
		{"fetch back fails", true, false, true},
		{"rm fails", false, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ru, _ := fakeSudo(t)
			if tc.rmFails {
				ru.Env = rmFails(t)
			}
			h := newHarness(t, withRunUser(ru))
			h.cfg.Credentials = staticSignIn{Source: "copy", Files: map[string][]byte{signInFile: []byte("{}")}}
			h.restart()
			task := "scenario:commit file=work.txt"
			if tc.dropBranch {
				task += " drop-branch=1"
			}
			d := h.runUserDispatch(task)
			rec := h.runAs(d)
			cfg := filepath.Join(ru.RunsDir, d.ExecutionID, "agent-config")
			gone(t, filepath.Join(cfg, signInFile))
			if want := []string{signInFile}; strings.Join(rec.SignInFiles, ",") != strings.Join(want, ",") {
				t.Fatalf("record's sign-in files = %v, want %v", rec.SignInFiles, want)
			}
			if tc.keepsTheRun && rec.End.Worktree == "" {
				t.Fatalf("end = %+v: want the clone kept", rec.End)
			}
		})
	}
}

// stageSignIn stages what an earlier worker process left of a run with a
// sign-in: its record, running, and the sign-in's file in configDir.
func stageSignIn(t *testing.T, h *harness, d executor.Dispatch, runDir, configDir string) string {
	t.Helper()
	if err := os.MkdirAll(configDir, 0o700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(configDir, signInFile)
	if err := os.WriteFile(file, []byte("{}"), 0o640); err != nil {
		t.Fatal(err)
	}
	started := time.Now().UTC()
	if err := executor.WriteRecord(h.cfg.StateDir, &executor.Record{
		Dispatch: d, State: executor.StateRunning, InstanceID: "instance-old",
		MachineID: h.cfg.Host.MachineID, BootID: h.cfg.Host.BootID, AcceptedAt: started, StartedAt: &started,
		Branch: git.BranchName(d.ExecutionID), RunDir: runDir, SignInFiles: []string{signInFile},
	}); err != nil {
		t.Fatal(err)
	}
	return file
}

// A worker restarted without the run user keeps an earlier run's folder,
// but not its sign-in. Its end is not verified (same boot, no handle):
// the agent may still be there, and its folder is left, but the sign-in
// goes.
func TestRestartWithoutTheRunUserRemovesTheSignIn(t *testing.T) {
	ru, _ := fakeSudo(t)
	h := newHarness(t)
	d := h.runUserDispatch("scenario:reply")
	gittest.Run(t, h.repo, "branch", git.BranchName(d.ExecutionID), "main")
	run := filepath.Join(ru.RunsDir, d.ExecutionID)
	file := stageSignIn(t, h, d, run, filepath.Join(run, "agent-config"))
	if err := os.MkdirAll(filepath.Join(run, "repo"), 0o700); err != nil {
		t.Fatal(err)
	}
	h.restart()
	h.wait(d.ExecutionID)
	gone(t, file)
	if _, err := os.Stat(filepath.Join(run, "repo")); err != nil {
		t.Fatalf("the run's folder was not kept: %v", err)
	}
}

// The same with the run user set up.
func TestRestartWithTheRunUserRemovesTheSignIn(t *testing.T) {
	ru, _ := fakeSudo(t)
	h := newHarness(t, withRunUser(ru))
	d := h.runUserDispatch("scenario:reply")
	run := filepath.Join(ru.RunsDir, d.ExecutionID)
	file := stageSignIn(t, h, d, run, filepath.Join(run, "agent-config"))
	h.restart()
	h.wait(d.ExecutionID)
	gone(t, file)
}

// And under host isolation, whose config directory is in the workspace.
func TestRestartRemovesAHostRunsSignIn(t *testing.T) {
	h := newHarness(t)
	d := h.dispatch("scenario:reply")
	file := stageSignIn(t, h, d, "", filepath.Join(h.cfg.WorkspaceRoot, d.ExecutionID, "agent-config"))
	h.restart()
	h.wait(d.ExecutionID)
	gone(t, file)
}

// A config directory the agent swapped for a link is not followed: the
// worker deletes nothing outside the run's own folder.
func TestSignInRemovalFollowsNoLink(t *testing.T) {
	ru, _ := fakeSudo(t)
	h := newHarness(t, withRunUser(ru))
	d := h.runUserDispatch("scenario:reply")
	run := filepath.Join(ru.RunsDir, d.ExecutionID)
	elsewhere := t.TempDir()
	outside := filepath.Join(elsewhere, signInFile)
	if err := os.WriteFile(outside, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	stageSignIn(t, h, d, run, filepath.Join(run, "agent-config"))
	if err := os.RemoveAll(filepath.Join(run, "agent-config")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(elsewhere, filepath.Join(run, "agent-config")); err != nil {
		t.Fatal(err)
	}
	h.restart()
	h.wait(d.ExecutionID)
	if _, err := os.Stat(outside); err != nil {
		t.Fatalf("a file outside the run was deleted: %v", err)
	}
}

// A sign-in that cannot be written fails the run before it starts, and
// the error, which goes to the control plane in the end report, names no
// path.
func TestSignInWriteErrorNamesNoPath(t *testing.T) {
	h := newHarness(t)
	name := strings.Repeat("n", 300) // longer than a file name may be
	h.cfg.Credentials = staticSignIn{Source: "copy", Files: map[string][]byte{name: []byte("{}")}}
	h.restart()
	d := h.dispatch("scenario:reply")
	if r := h.ex.Dispatch(d); r.State != executor.StateAccepted {
		t.Fatalf("reply = %+v", r)
	}
	e := h.wait(d.ExecutionID).End
	if e.StopReason != executor.StopAgentFailed || !strings.Contains(e.Error, "write the sign-in") {
		t.Fatalf("end = %+v", e)
	}
	for _, p := range []string{h.cfg.WorkspaceRoot, h.cfg.StateDir, "agent-config", name, "/"} {
		if strings.Contains(e.Error, p) {
			t.Fatalf("the end's error holds %q: %s", p, e.Error)
		}
	}
}
