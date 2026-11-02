package git

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// The run user's workspace (D-049, credential boundary spec §5.3) is a
// clone, not a worktree: the agent never sees the source repository's
// hooks, other branches or object store. The worker
//
//   - creates the run's branch in the source repository, at the base
//     (CreateBranch), so it exists whatever happens to the run;
//   - copies that one branch into a bare seed repository (Seed), which the
//     run user clones from;
//   - and, at the end, fetches the branch back from the run's clone, with
//     the clone's side of the fetch run as the run user (FetchBack).
//
// It never runs git inside the run's clone: its config and attributes are
// the agent's, and a core.fsmonitor, a filter or a pager there would run
// as whoever runs git (S8).

// CreateBranch creates branch in repo at the commit base resolves to, and
// returns that commit. An existing branch is an error: it is never moved.
func CreateBranch(ctx context.Context, repo, branch, base string) (string, error) {
	if err := CheckRepository(repo); err != nil {
		return "", err
	}
	commit, err := resolve(ctx, repo, base)
	if err != nil {
		return "", err
	}
	if _, err := run(ctx, repo, "branch", "--no-track", "--end-of-options", branch, commit); err != nil {
		return "", fmt.Errorf("create branch %s: %w", branch, err)
	}
	return commit, nil
}

// Seed creates dir, which must not exist, as a bare repository holding
// only branch of repo, without tags.
func Seed(ctx context.Context, repo, branch, dir string) error {
	if !filepath.IsAbs(dir) {
		return fmt.Errorf("seed path %q is not absolute", dir)
	}
	if _, err := os.Lstat(dir); !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("seed %s already exists", dir)
	}
	if _, err := run(ctx, filepath.Dir(dir), "clone", "--bare", "--no-local", "--quiet", "--single-branch", "--no-tags",
		"--branch", branch, "--", repo, dir); err != nil {
		return fmt.Errorf("seed the run's repository: %w", err)
	}
	return nil
}

// FetchBack updates branch in repo from the same branch of the clone at
// from, forced, and returns the commit it now points at. uploadPack is the
// command git runs, through a shell, for the clone's side of the fetch:
// the run user's git upload-pack, so whatever the agent configured in the
// clone runs with the agent's rights only (S9). Nothing in repo's hooks
// runs.
func FetchBack(ctx context.Context, repo, from, branch, uploadPack string) (string, error) {
	ref := "refs/heads/" + branch
	if _, err := run(ctx, repo, "fetch", "--quiet", "--no-tags", "--no-write-fetch-head", "--no-recurse-submodules",
		"--upload-pack="+uploadPack, "--", from, "+"+ref+":"+ref); err != nil {
		return "", fmt.Errorf("fetch the run's branch back: %w", err)
	}
	head, err := run(ctx, repo, "rev-parse", "--verify", "--quiet", "--end-of-options", ref+"^{commit}")
	if err != nil {
		return "", fmt.Errorf("resolve the fetched branch: %w", err)
	}
	return head, nil
}
