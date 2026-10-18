package main

import (
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
)

func TestChooseParsesOptions(t *testing.T) {
	title, def, opts, err := parseChoose([]string{"--title", "Agent?", "--default", "codex",
		"claude-code=Claude Code", "codex=Codex  installed, signed in"})
	if err != nil {
		t.Fatal(err)
	}
	want := []option{{"claude-code", "Claude Code"}, {"codex", "Codex  installed, signed in"}}
	if title != "Agent?" || def != "codex" || !slices.Equal(opts, want) {
		t.Fatalf("got %q %q %v", title, def, opts)
	}
}

func TestChooseRefusesBadArguments(t *testing.T) {
	for _, args := range [][]string{
		{},                     // nothing
		{"--title", "T"},       // no options
		{"a=A"},                // no title
		{"--title", "T", "a"},  // not KEY=LABEL
		{"--title", "T", "=A"}, // empty key
		{"--title", "T", "a="}, // empty label
		{"--title", "T", "--default", "b", "a=A"}, // default not an option
	} {
		if _, _, _, err := parseChoose(args); err == nil {
			t.Errorf("%q: accepted", args)
		}
	}
}

func TestConfirmParsesTheDefault(t *testing.T) {
	for args, want := range map[string]bool{"": true, "--default yes": true, "--default no": false, "--default n": false} {
		q, def, err := parseConfirm(append(strings.Fields(args), "Install tmux?"))
		if err != nil || q != "Install tmux?" || def != want {
			t.Errorf("%q: %q %v %v, want default %v", args, q, def, err, want)
		}
	}
	for _, args := range [][]string{{}, {"a", "b"}, {"--default", "maybe", "q"}} {
		if _, _, err := parseConfirm(args); err == nil {
			t.Errorf("%q: accepted", args)
		}
	}
}

// With no terminal to draw on, check fails, so install.sh falls back to
// plain prompts; the questions fail rather than wait on nothing.
func TestUIWithoutATerminalFails(t *testing.T) {
	t.Setenv("TERM", "dumb")
	for _, args := range [][]string{
		{"check"},
		{"choose", "--title", "T", "a=A"},
		{"confirm", "Q?"},
	} {
		err := ui(args, io.Discard)
		var status exitStatus
		if err == nil || errors.As(err, &status) {
			t.Errorf("%q: err = %v, want a plain error", args, err)
		}
	}
}

func TestUIUsage(t *testing.T) {
	for _, args := range [][]string{{}, {"nope"}} {
		if err := ui(args, io.Discard); err == nil || !strings.Contains(err.Error(), "usage: ro-worker ui") {
			t.Errorf("%q: err = %v, want the usage", args, err)
		}
	}
}
