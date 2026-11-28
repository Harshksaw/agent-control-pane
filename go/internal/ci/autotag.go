package ci

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/Harshksaw/agent-control-pane/go/internal/platform/release"
)

// AutoTag cuts releases without a person (D-085). When the head of main is
// green on all five checks and changed something a worker downloads since
// the newest final release on main, it pushes the next patch tag
// (v0.8.0 → v0.8.1) on that head to GitHub. The Releaser then releases the
// tag exactly as it would one pushed by hand.
//
// It pushes with a deploy key, not the CI token: a deploy key is this
// repository's only and cannot get past main's branch protection, so the
// most it can do is push a tag or a branch. It never moves or deletes a
// tag (no force), and it waits while any tag is still unreleased.
type AutoTag struct {
	GitHub GitHub // statuses only
	Mirror Mirror // ro-release's own, fetched by the Releaser before each look
	// PushURL is where tags go, e.g. git@github.com:owner/name.git.
	PushURL string
	// SSHCommand is git's ssh for the push (the deploy key, a pinned
	// known_hosts); empty uses git's default (the tests push to a path).
	SSHCommand string
	// RetryAfter is the wait after a failed push before trying again.
	RetryAfter time.Duration
	Log        *slog.Logger
	Now        func() time.Time

	seenHead  string          // the head the messages in seen were logged for
	seen      map[string]bool // so each is logged once per head
	failed    string          // the head whose push failed
	notBefore time.Time       // and when to try it again
}

// WorkerFacing reports whether a change to path (relative to the
// repository's root) can change what a worker downloads: the ro and
// ro-worker binaries, built from go/, and install.sh. It errs towards yes:
// only what neither binary builds from is left out, and
// TestWorkerBinariesBuildNothingAutoTagLeavesOut keeps that list honest.
// protocol/ counts though Go builds from the generated go/gen: a change
// there is one for workers.
func WorkerFacing(path string) bool {
	switch {
	case path == "scripts/install.sh", strings.HasPrefix(path, "scripts/release/"),
		strings.HasPrefix(path, "protocol/"):
		return true
	case !strings.HasPrefix(path, "go/"):
		return false
	case strings.HasSuffix(path, "_test.go"), strings.Contains(path, "/testdata/"),
		path == "go/.golangci.yml":
		return false
	}
	for _, dir := range notWorkerDirs {
		if strings.HasPrefix(path, dir) {
			return false
		}
	}
	return true
}

// notWorkerDirs: Go packages neither ro nor ro-worker imports.
var notWorkerDirs = []string{
	"go/cmd/control-plane/",
	"go/internal/controlplane/",
	"go/cmd/ro-ci/",
	"go/internal/ci/",
	"go/cmd/ro-release-sign/",
}

// NotWorkerDirs returns the Go directories WorkerFacing leaves out.
func NotWorkerDirs() []string { return append([]string{}, notWorkerDirs...) }

func (a *AutoTag) now() time.Time {
	if a.Now != nil {
		return a.Now()
	}
	return time.Now()
}

// once logs msg at most once for each head.
func (a *AutoTag) once(head, msg string, args ...any) {
	if a.seenHead != head {
		a.seenHead, a.seen = head, map[string]bool{}
	}
	if a.seen[msg] {
		return
	}
	a.seen[msg] = true
	a.Log.Info(msg, append([]any{"commit", short(head)}, args...)...)
}

// step looks at the head of main once, after the Releaser found no tag
// ready, and reports whether it pushed a tag (so the Releaser looks again
// at once). tags is the mirror's version tags, oldest first; pending says
// whether one is neither released nor marked failed, released whether it
// went out.
func (a *AutoTag) step(ctx context.Context, tags []Tag, pending, released func(Tag) bool) bool {
	out, err := a.Mirror.command(ctx, a.Mirror.Dir, "rev-parse", "--verify", "-q", "refs/heads/main^{commit}").Output()
	head := strings.TrimSpace(string(out))
	if err != nil || !fullSHA.MatchString(head) {
		a.Log.Warn("auto release: cannot read main in the mirror", "err", err)
		return false
	}
	for _, t := range tags {
		if pending(t) {
			// That release first. A tag on a commit never checked waits
			// here until `ro-ci run SHA`.
			a.once(head, "auto release: waiting for an unreleased tag", "tag", t.Name)
			return false
		}
	}
	if head == a.failed && a.now().Before(a.notBefore) {
		return false
	}

	// On main: the highest version (the next one follows it), and the
	// newest final release that went out (what workers have; the diff
	// starts there, so a worker change whose release failed still counts).
	var top, base Tag
	var topV, baseV release.Version
	for _, t := range tags {
		v, _ := release.Parse(t.Name)
		if t.SHA == head && v.Final() {
			return false // already a release
		}
		if a.Mirror.command(ctx, a.Mirror.Dir, "merge-base", "--is-ancestor", t.SHA, head).Run() != nil {
			continue
		}
		if top.Name == "" || v.Compare(topV) > 0 {
			top, topV = t, v
		}
		if v.Final() && released(t) && (base.Name == "" || v.Compare(baseV) > 0) {
			base, baseV = t, v
		}
	}
	switch {
	case top.Name == "" || base.Name == "":
		a.once(head, "auto release: no final release on main yet; tag the first one by hand")
		return false
	case !topV.Final():
		// A patch after v0.8.0-rc1 would be v0.7.x: lower than what some
		// workers may run.
		a.once(head, "auto release: the newest version on main is a pre-release; tag the next by hand", "tag", top.Name)
		return false
	case top != base:
		a.once(head, "auto release: counting worker changes from the last release that went out",
			"since", base.Name, "newest", top.Name)
	}

	st, err := a.GitHub.Statuses(ctx, head)
	if err != nil {
		return false // GitHub unreachable: the next look asks again
	}
	for _, c := range Checks {
		if st[c.Name] != StateSuccess {
			return false // not finished, or red: main's deploy reports it
		}
	}

	out, err = a.Mirror.command(ctx, a.Mirror.Dir, "diff", "--name-only", "--no-renames", base.SHA, head).Output()
	if err != nil {
		a.Log.Warn("auto release: diff", "since", base.Name, "err", err)
		return false
	}
	var changed []string
	for p := range strings.Lines(string(out)) {
		if p = strings.TrimSpace(p); WorkerFacing(p) {
			changed = append(changed, p)
		}
	}
	if len(changed) == 0 {
		a.once(head, "auto release: nothing a worker downloads changed", "since", base.Name)
		return false
	}

	next := fmt.Sprintf("v%d.%d.%d", topV.Major, topV.Minor, topV.Patch+1)
	for _, t := range tags {
		if t.Name == next {
			a.once(head, "auto release: the next version is taken; tag by hand", "tag", next)
			return false
		}
	}

	pctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	// A new ref only: git refuses to move a tag that exists without --force.
	push := a.Mirror.command(pctx, a.Mirror.Dir, "push", "--quiet", a.PushURL, head+":refs/tags/"+next)
	if a.SSHCommand != "" {
		push.Env = append(push.Env, "GIT_SSH_COMMAND="+a.SSHCommand)
	}
	// git's ssh child holds the output pipe; without WaitDelay a stalled ssh
	// outlives the killed git and CombinedOutput never returns.
	push.WaitDelay = 30 * time.Second
	if b, err := push.CombinedOutput(); err != nil {
		if ctx.Err() != nil {
			return false
		}
		a.failed, a.notBefore = head, a.now().Add(a.RetryAfter)
		a.Log.Warn("auto release: push failed; is the deploy key added with write access?",
			"tag", next, "commit", short(head), "err", err, "output", strings.TrimSpace(string(b)),
			"retry_in", a.RetryAfter.String())
		return false
	}
	a.failed = ""
	a.Log.Info("auto release: tagged", "tag", next, "commit", short(head), "since", base.Name,
		"worker_files", len(changed), "first", changed[0])
	return true
}

// SSHCommandFor is the ssh git pushes with: only the deploy key, and only a
// host in knownHosts. Both are paths the installer writes; ones git's shell
// would split or expand are refused.
func SSHCommandFor(key, knownHosts string) (string, error) {
	for _, p := range []string{key, knownHosts} {
		if p == "" || strings.ContainsAny(p, " \t\n'\"\\$`;&|<>()*?[]{}~#!") {
			return "", fmt.Errorf("unsafe path for ssh: %q", p)
		}
		if _, err := os.Stat(p); err != nil {
			return "", err
		}
	}
	return "ssh -i " + key + " -o IdentitiesOnly=yes -o IdentityAgent=none -o BatchMode=yes" +
		" -o StrictHostKeyChecking=yes -o UserKnownHostsFile=" + knownHosts +
		" -o GlobalKnownHostsFile=/dev/null -o ConnectTimeout=30" +
		" -o ServerAliveInterval=15 -o ServerAliveCountMax=4", nil
}
