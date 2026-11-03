package daemon

import "time"

// FastConnect makes Connect poll every few milliseconds and records the
// links it would open, for the length of a test.
func FastConnect(opened func(string)) (restore func()) {
	every, open := pollEvery, openBrowser
	pollEvery = func(int) time.Duration { return 5 * time.Millisecond }
	openBrowser = opened
	return func() { pollEvery, openBrowser = every, open }
}

// ProjectsDirForTest exposes projectsDir.
func ProjectsDirForTest(dir, workspace string) string { return projectsDir(dir, workspace) }

// OpenRunsForTest exposes openRuns, the executor's real builder.
var OpenRunsForTest = openRuns
