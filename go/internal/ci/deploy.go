package ci

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// Deploy outcomes, as root's ro-deploy-request writes them to the result
// file ("ok SHA") and MainDeploy records them.
const (
	DeployOK      = "ok"      // deployed, or already deployed
	DeployFailed  = "failed"  // refused or failed; the previous deploy is back
	DeploySkipped = "skipped" // nothing done: main deploys are off, or main moved on
)

// MainDeploy deploys the head of main once its five checks pass (D-040).
// It runs inside ro-release, after the tags: ro-release already holds the
// GitHub token and the one deploy request root acts on, so a tag deploy and
// a main deploy are never requested at the same time. Root's ro-deploy
// checks again that the commit is the head of main and newer than what is
// deployed, and takes the same lock, backup and rollback as for a release.
//
// Only the current head is ever looked at, so when main moves on while
// checks run, the older head is never deployed. A head whose checks failed
// is looked at again on every pass (a re-run can turn it green); a head
// that was deployed, failed to deploy or was skipped is not asked for
// again: the next commit on main is.
type MainDeploy struct {
	GitHub GitHub // statuses only
	Mirror Mirror // ro-release's own, fetched by the Releaser before each look
	// Request is ro-release's request file: root's ro-deploy-request.path
	// deploys the tag or commit written to it.
	Request string
	// Result is root's answer, "<outcome> <ref>", written after Request.
	Result string
	// State holds the last head asked for and how it went, "<sha> <outcome>".
	State string
	// Wait is how long to wait for root's answer; Poll how often to look.
	Wait, Poll time.Duration
	Log        *slog.Logger

	lastRed string // a head whose failed checks were logged already
}

var fullSHA = regexp.MustCompile(`^[0-9a-f]{40}$`)

// handled is the head last asked for, if any.
func (d *MainDeploy) handled() string {
	b, err := os.ReadFile(d.State)
	if err != nil {
		return ""
	}
	sha, _, _ := strings.Cut(strings.TrimSpace(string(b)), " ")
	return sha
}

func (d *MainDeploy) record(sha, outcome string) error {
	if err := os.MkdirAll(filepath.Dir(d.State), 0o750); err != nil {
		return err
	}
	tmp := d.State + ".new"
	if err := os.WriteFile(tmp, []byte(sha+" "+outcome+"\n"), 0o640); err != nil {
		return err
	}
	return os.Rename(tmp, d.State)
}

// head is the commit main points at in the mirror.
func (d *MainDeploy) head(ctx context.Context) (string, error) {
	out, err := d.Mirror.command(ctx, d.Mirror.Dir, "rev-parse", "--verify", "-q", "refs/heads/main^{commit}").Output()
	if err != nil {
		return "", fmt.Errorf("read main in the mirror: %w", err)
	}
	sha := strings.TrimSpace(string(out))
	if !fullSHA.MatchString(sha) {
		return "", fmt.Errorf("main in the mirror is %q, not a commit", sha)
	}
	return sha, nil
}

// Next returns the head of main if it should be deployed now: not asked
// for before, and all five checks green. ok is false otherwise. The mirror
// must have been fetched.
func (d *MainDeploy) Next(ctx context.Context) (string, bool, error) {
	sha, err := d.head(ctx)
	if err != nil {
		return "", false, err
	}
	if sha == d.handled() {
		return "", false, nil
	}
	st, err := d.GitHub.Statuses(ctx, sha)
	if err != nil {
		return "", false, err
	}
	for _, c := range Checks {
		switch st[c.Name] {
		case StateSuccess:
		case StateFailure, StateError:
			if d.lastRed != sha {
				d.lastRed = sha
				d.Log.Warn("not deploying main: a check did not pass", "commit", short(sha), "check", c.Name, "state", st[c.Name])
			}
			return "", false, nil
		default:
			return "", false, nil // pending, or not posted yet
		}
	}
	return sha, true, nil
}

// errNoAnswer: root did not answer within Wait. Nothing is recorded, so the
// head is asked for again; ro-deploy does nothing if it is deployed by then.
var errNoAnswer = errors.New("no answer from ro-deploy-request")

// Deploy asks root to deploy sha and waits for the answer, which it records
// so the same head is not asked for again. It returns the outcome.
func (d *MainDeploy) Deploy(ctx context.Context, sha string) (string, error) {
	if !fullSHA.MatchString(sha) {
		return "", fmt.Errorf("%q is not a full commit", sha)
	}
	if err := os.WriteFile(d.Request, []byte(sha+"\n"), 0o644); err != nil {
		return "", fmt.Errorf("ask for the deploy: %w", err)
	}
	asked, err := os.Stat(d.Request)
	if err != nil {
		return "", err
	}
	deadline := time.Now().Add(d.Wait)
	for {
		// Only an answer written after this request counts, not an
		// earlier one's.
		if fi, err := os.Stat(d.Result); err == nil && fi.ModTime().After(asked.ModTime()) {
			b, err := os.ReadFile(d.Result)
			if err == nil {
				outcome, ref, _ := strings.Cut(strings.TrimSpace(string(b)), " ")
				switch {
				case ref != sha:
				case outcome == DeployOK, outcome == DeployFailed, outcome == DeploySkipped:
					return outcome, d.record(sha, outcome)
				}
			}
		}
		if time.Now().After(deadline) {
			return "", fmt.Errorf("%w for %s within %s; see journalctl -u ro-deploy-request -t ro-deploy", errNoAnswer, short(sha), d.Wait)
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(d.Poll):
		}
	}
}

// step deploys the head of main if it is ready. It reports whether root
// answered, so the caller can look again at once; after an error it waits.
func (d *MainDeploy) step(ctx context.Context) bool {
	sha, ok, err := d.Next(ctx)
	if err != nil {
		if ctx.Err() == nil {
			d.Log.Warn("look at main", "err", err)
		}
		return false
	}
	if !ok {
		return false
	}
	d.Log.Info("deploying main", "commit", short(sha))
	outcome, err := d.Deploy(ctx, sha)
	switch {
	case err != nil:
		if ctx.Err() == nil {
			d.Log.Warn("deploy main", "commit", short(sha), "err", err)
		}
		return false
	case outcome == DeployOK:
		d.Log.Info("deployed main", "commit", short(sha))
	case outcome == DeploySkipped:
		d.Log.Info("main not deployed: off on this host, or main moved on; see journalctl -t ro-deploy", "commit", short(sha))
	default:
		d.Log.Warn("deploying main failed; the previous deploy is back. The next commit on main is tried; see journalctl -t ro-deploy", "commit", short(sha))
	}
	return true
}
