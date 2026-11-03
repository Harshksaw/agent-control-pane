package approval

import (
	"fmt"
	"path/filepath"
	"strings"
)

// PolicyName names one of the built-in policies. It is chosen per run and
// carried in the dispatch.
type PolicyName string

// Policies (design §6).
const (
	// PolicyReadOnly allows reads and searches inside the worktree and
	// denies edits, commands and deletes. Enforced by a read-only mount in a
	// container; advisory on the host.
	PolicyReadOnly PolicyName = "read-only"
	// PolicyAsk, the default, allows reads, searches and edits inside the
	// worktree, and asks a human for every command, delete, or path outside
	// the worktree. A read or search that names no path is not shown to be
	// inside, so it goes to a human too (D-042).
	PolicyAsk PolicyName = "ask"
	// PolicyTrusted allows everything the agent asks about whose kind is
	// known; a call of kind other, or of a kind this code does not know,
	// still goes to a human. On the host this is arbitrary shell as the
	// worker's user.
	PolicyTrusted PolicyName = "trusted"
)

// ParsePolicyName accepts the names above.
func ParsePolicyName(s string) (PolicyName, error) {
	switch PolicyName(s) {
	case PolicyReadOnly, PolicyAsk, PolicyTrusted:
		return PolicyName(s), nil
	}
	return "", fmt.Errorf("unknown approval policy %q", s)
}

// ToolKind is the kind an adapter gives a tool call. The values are ACP's
// tool kinds. What each real adapter puts here is not yet known (plan task
// A0), so anything else is treated as unknown.
type ToolKind string

// Tool kinds.
const (
	KindRead       ToolKind = "read"
	KindSearch     ToolKind = "search"
	KindThink      ToolKind = "think"
	KindEdit       ToolKind = "edit"
	KindMove       ToolKind = "move"
	KindDelete     ToolKind = "delete"
	KindExecute    ToolKind = "execute"
	KindFetch      ToolKind = "fetch"
	KindSwitchMode ToolKind = "switch_mode"
	KindOther      ToolKind = "other"
)

// Verdict is what the policy does with a tool call.
type Verdict string

// Verdicts.
const (
	VerdictAllow Verdict = "allow"
	VerdictDeny  Verdict = "deny"
	VerdictAsk   Verdict = "ask" // send it to a human
)

// Policy is a policy applied to one execution's worktree.
type Policy struct {
	Name     PolicyName
	Worktree string // absolute path of the execution's worktree
}

// Classify decides one tool call. Classification uses only the call's kind
// and paths: it is advisory on the host (see the package comment). Whatever
// it cannot place goes to a human: an unknown kind (in every policy), an
// unknown policy, a path it cannot show is inside the worktree, and a read,
// search or edit that names no path.
//
// Classify is pure: it compares paths as written and follows no symlink.
// On a host the caller must resolve the worktree and every path first, and
// pass a path it cannot resolve as "", which is never inside. The worker
// does this in executor.Classify.
func (p Policy) Classify(c ToolCall) Verdict {
	switch p.Name {
	case PolicyReadOnly, PolicyAsk, PolicyTrusted:
	default:
		return VerdictAsk
	}
	switch c.Kind {
	case KindRead, KindSearch:
		// A read or search that names no path could be of anything: the
		// agent's tools are not confined to its working directory (D-042).
		if p.Name == PolicyTrusted || (len(c.Paths) > 0 && p.inWorktree(c.Paths)) {
			return VerdictAllow
		}
		return VerdictAsk
	case KindThink:
		return VerdictAllow // no side effects
	case KindEdit, KindMove:
		switch p.Name {
		case PolicyReadOnly:
			return VerdictDeny
		case PolicyTrusted:
			return VerdictAllow
		}
		// An edit must name its paths for the policy to place it.
		if len(c.Paths) > 0 && p.inWorktree(c.Paths) {
			return VerdictAllow
		}
		return VerdictAsk
	case KindDelete, KindExecute, KindSwitchMode:
		// switch_mode is denied in read-only: the session mode is pinned, and
		// a new mode could unlock what read-only denies.
		switch p.Name {
		case PolicyReadOnly:
			return VerdictDeny
		case PolicyTrusted:
			return VerdictAllow
		}
		return VerdictAsk
	case KindFetch:
		// Network access can carry data out, so a person decides unless the
		// run is trusted.
		if p.Name == PolicyTrusted {
			return VerdictAllow
		}
		return VerdictAsk
	}
	// KindOther, an empty kind, or one this code does not know.
	return VerdictAsk
}

// inWorktree reports whether every path is inside the worktree. Relative
// paths are taken from the worktree. Symlinks are not resolved here: this
// is a pure check, and the caller resolves them (see Classify). A worktree
// of / places nothing inside it, and a path a tool may expand (MayExpand)
// is never inside.
func (p Policy) inWorktree(paths []string) bool {
	if !filepath.IsAbs(p.Worktree) {
		return false
	}
	root := filepath.Clean(p.Worktree)
	if root == string(filepath.Separator) {
		return false
	}
	for _, path := range paths {
		if path == "" || MayExpand(path) {
			return false
		}
		if !filepath.IsAbs(path) {
			path = filepath.Join(root, path)
		}
		rel, err := filepath.Rel(root, filepath.Clean(path))
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return false
		}
	}
	return true
}

// MayExpand reports whether a tool or a shell could take path to somewhere
// other than it reads: a leading ~ (a home directory) or any $ (a
// variable). Taken as written, "~/.ssh/key" is a new file in the worktree;
// expanded, it is the user's key. What the adapters expand is untested
// (D-042), so such a path is never placed inside the worktree.
func MayExpand(path string) bool {
	return strings.HasPrefix(path, "~") || strings.Contains(path, "$")
}
