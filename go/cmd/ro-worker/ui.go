package main

// ro-worker ui draws install.sh's questions as terminal menus. The installer
// is a POSIX sh script piped from curl, so it has no menus of its own; once
// it has installed (and checksummed) ro-worker it asks through this instead,
// and falls back to plain prompts when `ro-worker ui check` fails (an older
// ro-worker, or no terminal).
//
//	ro-worker ui check
//	ro-worker ui choose --title T [--default KEY] KEY=LABEL...   prints KEY
//	ro-worker ui confirm [--default yes|no] QUESTION             exit 0 yes, 1 no
//
// Menus draw on /dev/tty, never stdout, so the answer is all stdout carries.
// Cancelling (Ctrl-C) exits 130.

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/charmbracelet/huh"
	"github.com/charmbracelet/lipgloss"
)

const uiUsage = `usage: ro-worker ui check
       ro-worker ui choose --title T [--default KEY] KEY=LABEL...
       ro-worker ui confirm [--default yes|no] QUESTION`

// exitStatus ends ro-worker with a status and no message: a question
// answers through the status.
type exitStatus int

func (s exitStatus) Error() string { return fmt.Sprintf("exit status %d", int(s)) }

const (
	exitNo        exitStatus = 1
	exitCancelled exitStatus = 130
)

func ui(args []string, stdout io.Writer) error {
	if len(args) == 0 {
		return errors.New(uiUsage)
	}
	switch args[0] {
	case "check":
		tty, err := openTTY()
		if err != nil {
			return err
		}
		return tty.Close()
	case "choose":
		title, def, opts, err := parseChoose(args[1:])
		if err != nil {
			return err
		}
		return withTTY(func(tty *os.File) error {
			key, err := choose(tty, title, def, opts)
			if err != nil {
				return err
			}
			_, err = fmt.Fprintln(stdout, key)
			return err
		})
	case "confirm":
		question, def, err := parseConfirm(args[1:])
		if err != nil {
			return err
		}
		return withTTY(func(tty *os.File) error {
			yes, err := confirm(tty, question, def)
			if err != nil {
				return err
			}
			if !yes {
				return exitNo
			}
			return nil
		})
	}
	return fmt.Errorf("unknown ui command %q\n%s", args[0], uiUsage)
}

type option struct{ key, label string }

func parseChoose(args []string) (title, def string, opts []option, err error) {
	fl := flag.NewFlagSet("ui choose", flag.ContinueOnError)
	fl.SetOutput(io.Discard)
	fl.StringVar(&title, "title", "", "the question")
	fl.StringVar(&def, "default", "", "the key selected at first")
	if err := fl.Parse(args); err != nil || title == "" || fl.NArg() == 0 {
		return "", "", nil, errors.New(uiUsage)
	}
	found := def == ""
	for _, a := range fl.Args() {
		key, label, ok := strings.Cut(a, "=")
		if !ok || key == "" || label == "" {
			return "", "", nil, fmt.Errorf("option %q is not KEY=LABEL", a)
		}
		opts = append(opts, option{key, label})
		found = found || key == def
	}
	if !found {
		return "", "", nil, fmt.Errorf("--default %q is not one of the options", def)
	}
	return title, def, opts, nil
}

func parseConfirm(args []string) (question string, def bool, err error) {
	fl := flag.NewFlagSet("ui confirm", flag.ContinueOnError)
	fl.SetOutput(io.Discard)
	d := fl.String("default", "yes", "yes or no")
	if err := fl.Parse(args); err != nil || fl.NArg() != 1 {
		return "", false, errors.New(uiUsage)
	}
	switch *d {
	case "yes", "y":
		def = true
	case "no", "n":
	default:
		return "", false, fmt.Errorf("--default must be yes or no, got %q", *d)
	}
	return fl.Arg(0), def, nil
}

// openTTY opens the terminal the installer's user is at. TERM=dumb (or none)
// cannot draw a menu, so it counts as no terminal.
func openTTY() (*os.File, error) {
	if t := os.Getenv("TERM"); t == "" || t == "dumb" {
		return nil, errors.New("no terminal to draw on (TERM is unset or dumb)")
	}
	return os.OpenFile("/dev/tty", os.O_RDWR, 0)
}

func withTTY(f func(*os.File) error) error {
	tty, err := openTTY()
	if err != nil {
		return err
	}
	defer tty.Close()
	// Colours follow the terminal the menu draws on, not stdout, which the
	// installer captures.
	lipgloss.SetDefaultRenderer(lipgloss.NewRenderer(tty))
	return f(tty)
}

func runForm(tty *os.File, field huh.Field) error {
	err := huh.NewForm(huh.NewGroup(field)).
		WithTheme(huh.ThemeCharm()).
		WithInput(tty).
		WithOutput(tty).
		WithShowHelp(true).
		Run()
	if errors.Is(err, huh.ErrUserAborted) {
		return exitCancelled
	}
	return err
}

func choose(tty *os.File, title, def string, opts []option) (string, error) {
	key := def
	options := make([]huh.Option[string], len(opts))
	for i, o := range opts {
		options[i] = huh.NewOption(o.label, o.key)
	}
	err := runForm(tty, huh.NewSelect[string]().Title(title).Options(options...).Value(&key))
	return key, err
}

func confirm(tty *os.File, question string, def bool) (bool, error) {
	yes := def
	err := runForm(tty, huh.NewConfirm().Title(question).Affirmative("Yes").Negative("No").Value(&yes))
	return yes, err
}
