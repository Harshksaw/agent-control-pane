// Package git prepares and inspects repository state for executions. Code
// state is reported by commit, never by copying files into the control plane.
//
// worktree.go gives each execution its own worktree on its own branch
// (design §7, host isolation). Clone (container isolation), commit and diff
// are not implemented yet.
package git
