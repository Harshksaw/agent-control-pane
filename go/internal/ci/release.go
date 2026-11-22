package ci

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Harshksaw/agent-control-pane/go/internal/platform/release"
)

// Releaser publishes tags (D-036 §2.2). It runs as ro-release, which owns
// the downloads directory and the signing key: a tag vX.Y.Z or vX.Y.Z-rc1
// on main, whose commit has all five checks green and that is not yet
// published, is built, signed, published and (a final one) deployed by
// Command, ro-release-build.
type Releaser struct {
	GitHub    GitHub // statuses only
	Mirror    Mirror // ro-release's own
	Downloads string // /var/www/ro-downloads: a tag published there is done
	Command   []string
	// LogDir holds <tag>.log, <tag>.failed (do not try again until
	// release-retry) and <tag>.done (released: published and, for a final
	// release, deployed).
	LogDir string
	Log    *slog.Logger
	// Main, when set, deploys the head of main once its checks pass
	// (D-040), whenever no tag is ready to release.
	Main *MainDeploy
	// Auto, when set, tags the head of main for release when it changed
	// what workers download (D-085). It looks before Main, so such a head
	// usually goes out as a release; when the push fails or waits, Main
	// deploys it as a commit and the tag, later, deploys the same code
	// again, which ro-deploy allows.
	Auto *AutoTag
}

// Tag is a release tag and the commit it names.
type Tag struct {
	Name string
	SHA  string
}

// errNotReady: the tag's checks are still running or not posted yet.
var errNotReady = errors.New("checks not finished")

// tags lists the mirror's version tags, oldest version first, each with
// the commit it points at (an annotated tag's, peeled).
func (r *Releaser) tags(ctx context.Context) ([]Tag, error) {
	out, err := r.Mirror.command(ctx, r.Mirror.Dir, "for-each-ref",
		"--format=%(refname:strip=2) %(objectname) %(*objectname)", "refs/tags/v*").Output()
	if err != nil {
		return nil, fmt.Errorf("list tags: %w", err)
	}
	var tags []Tag
	for line := range strings.Lines(string(out)) {
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		if _, ok := release.Parse(f[0]); !ok {
			continue
		}
		t := Tag{Name: f[0], SHA: f[1]}
		if len(f) == 3 {
			t.SHA = f[2]
		}
		tags = append(tags, t)
	}
	slices.SortFunc(tags, func(a, b Tag) int {
		va, _ := release.Parse(a.Name)
		vb, _ := release.Parse(b.Name)
		return va.Compare(vb)
	})
	return tags, nil
}

// gate says whether t may be released: nil when it may, errNotReady when
// its checks are not finished, another error when it never may.
func (r *Releaser) gate(ctx context.Context, t Tag) error {
	if err := r.Mirror.command(ctx, r.Mirror.Dir, "merge-base", "--is-ancestor", t.SHA, "refs/heads/main").Run(); err != nil {
		return fmt.Errorf("%s (%s) is not on main", t.Name, short(t.SHA))
	}
	st, err := r.GitHub.Statuses(ctx, t.SHA)
	if err != nil {
		return fmt.Errorf("%w: %w", errNotReady, err) // GitHub unreachable: ask again later
	}
	for _, c := range Checks {
		switch st[c.Name] {
		case StateSuccess:
		case StateFailure, StateError:
			return fmt.Errorf("check %s is %s on %s", c.Name, st[c.Name], short(t.SHA))
		default:
			return errNotReady
		}
	}
	return nil
}

// done says whether name needs nothing more: released here (its .done
// marker), or published before this host released anything (a folder in
// Downloads and no log here, as v0.1.0 to v0.3.0 were by GitHub Actions).
// A folder with a log but no marker is a release that stopped after
// publishing, for example in the deploy: ro-release-build picks it up.
func (r *Releaser) done(name string) bool {
	if exists(filepath.Join(r.LogDir, name+".done")) {
		return true
	}
	return exists(filepath.Join(r.Downloads, name)) && !exists(filepath.Join(r.LogDir, name+".log"))
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func (r *Releaser) failed(name string) bool {
	_, err := os.Stat(filepath.Join(r.LogDir, name+".failed"))
	return err == nil
}

func (r *Releaser) markFailed(name, why string) error {
	if err := os.MkdirAll(r.LogDir, 0o750); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(r.LogDir, name+".failed"), []byte(why+"\n"), 0o640)
}

// Next fetches the mirror and returns the oldest unpublished tag if it is
// ready to release. Tags go out in version order: one whose checks are not
// finished holds back the newer ones (a commit tagged without ever being
// checked needs `ro-ci run SHA`). A tag that never may be released (not on
// main, a failed check) is marked failed, logged once and passed over. ok
// is false when nothing is ready.
func (r *Releaser) Next(ctx context.Context) (Tag, bool, error) {
	if err := r.Mirror.Fetch(ctx); err != nil {
		return Tag{}, false, err
	}
	tags, err := r.tags(ctx)
	if err != nil {
		return Tag{}, false, err
	}
	for _, t := range tags {
		if r.done(t.Name) || r.failed(t.Name) {
			continue
		}
		switch err := r.gate(ctx, t); {
		case err == nil:
			return t, true, nil
		case errors.Is(err, errNotReady):
			return Tag{}, false, nil
		default:
			r.Log.Warn("not releasing", "tag", t.Name, "reason", err.Error())
			if err := r.markFailed(t.Name, err.Error()); err != nil {
				return Tag{}, false, err
			}
		}
	}
	return Tag{}, false, nil
}

// autoTag gives Auto the mirror's tags, which Next has just fetched.
func (r *Releaser) autoTag(ctx context.Context) bool {
	tags, err := r.tags(ctx)
	if err != nil {
		r.Log.Warn("auto release", "err", err)
		return false
	}
	return r.Auto.step(ctx, tags,
		func(t Tag) bool { return !r.done(t.Name) && !r.failed(t.Name) },
		func(t Tag) bool { return r.done(t.Name) })
}

// Release runs Command for t into its log. A failure marks the tag failed:
// it is not tried again until the marker is removed (ro-ci release-retry).
func (r *Releaser) Release(ctx context.Context, t Tag) error {
	if err := os.MkdirAll(r.LogDir, 0o750); err != nil {
		return err
	}
	f, err := os.Create(filepath.Join(r.LogDir, t.Name+".log"))
	if err != nil {
		return err
	}
	defer f.Close()
	cmd := exec.CommandContext(ctx, r.Command[0], append(append([]string{}, r.Command[1:]...), t.Name, t.SHA)...)
	cmd.Stdout, cmd.Stderr = f, f
	cmd.WaitDelay = 30 * time.Second
	runErr := cmd.Run()
	if ctx.Err() != nil {
		return ctx.Err() // stopped: not a failure of the tag; tried again on the next start
	}
	if runErr != nil {
		why := fmt.Sprintf("release failed: %v; see %s", runErr, f.Name())
		if err := r.markFailed(t.Name, why); err != nil {
			return err
		}
		return errors.New(why)
	}
	return os.WriteFile(filepath.Join(r.LogDir, t.Name+".done"), nil, 0o640)
}

// Retry clears a tag's failed marker, so the next look releases it again.
func (r *Releaser) Retry(name string) error {
	if _, ok := release.Parse(name); !ok {
		return fmt.Errorf("%q is not a release tag", name)
	}
	err := os.Remove(filepath.Join(r.LogDir, name+".failed"))
	if errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("%s is not marked failed", name)
	}
	return err
}

// Watch releases tags until ctx ends, looking every interval.
func (r *Releaser) Watch(ctx context.Context, interval time.Duration) error {
	for {
		t, ok, err := r.Next(ctx)
		switch {
		case err != nil:
			if ctx.Err() == nil {
				r.Log.Warn("look for tags", "err", err)
			}
		case ok:
			r.Log.Info("releasing", "tag", t.Name, "commit", short(t.SHA))
			if err := r.Release(ctx, t); err == nil {
				r.Log.Info("released", "tag", t.Name)
				continue // another tag may be ready
			} else if ctx.Err() == nil {
				r.Log.Warn("release", "tag", t.Name, "err", err)
			}
		default:
			if r.Auto != nil && r.autoTag(ctx) {
				continue // the new tag is released on the next look
			}
			// Tags first: a release and a main deploy are never asked for
			// at once, and the newest head goes out after the release.
			if r.Main != nil && r.Main.step(ctx) {
				continue // a tag may have become ready meanwhile
			}
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(interval):
		}
	}
}
