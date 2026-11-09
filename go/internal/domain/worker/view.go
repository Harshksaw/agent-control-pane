package worker

import (
	"errors"
	"regexp"
)

// A worker's view is the tab and panel its owner last selected on the
// worker's page (D-078), so any device opens the page where the owner left
// it. Both belong to the owner; the worker never writes them. Empty means
// not set.

// Panels of a worker's page, as the dashboard names them.
var viewPanels = map[string]bool{"terminal": true, "activity": true, "sessions": true, "details": true}

// Errors for a view that cannot be stored.
var (
	ErrInvalidViewTab   = errors.New("tab must be a tmux session name: 1 to 64 characters from A-Z, a-z, 0-9, '_', '.' and '-'")
	ErrInvalidViewPanel = errors.New("panel must be terminal, activity, sessions or details")
)

// viewTabPattern admits any tmux name a worker could give a slot: ro-main,
// ro-home, an extra slot's ro-xxxx, or a main session renamed with
// RO_TMUX_SESSION.
var viewTabPattern = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)

// CheckView reports whether tab and panel can be stored. Empty clears each.
func CheckView(tab, panel string) error {
	if tab != "" && !viewTabPattern.MatchString(tab) {
		return ErrInvalidViewTab
	}
	if panel != "" && !viewPanels[panel] {
		return ErrInvalidViewPanel
	}
	return nil
}
