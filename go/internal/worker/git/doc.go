// Package git prepares and inspects repository state for executions. Code
// state is reported by commit, never by copying files into the control plane.
//
// worktree.go gives each execution its own worktree on its own branch
// (design §7, host isolation). clone.go prepares the run user's clone and
// fetches its branch back (D-049). Commit and diff are not implemented yet.
package git
