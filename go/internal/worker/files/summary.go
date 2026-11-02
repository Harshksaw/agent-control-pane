package files

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// maxSubject bounds a commit subject in a summary, in bytes.
const maxSubject = 200

// RepoSummary is what the Home agent's list_projects says about a git
// repository (D-046): its branch, how far it is from its upstream, how many
// paths have changes, and its last commit. Commit subjects are repository
// data, not terminal output.
type RepoSummary struct {
	// Unavailable is set when git did not run there (the runs folder, or a
	// repository the worker's user does not alone control) or failed. The
	// other fields are then empty.
	Unavailable bool
	// Branch is empty when HEAD is detached.
	Branch        string
	Ahead, Behind int32
	HasUpstream   bool
	// Changes counts the paths git status lists: changed, staged, untracked
	// (an untracked folder counts once) and conflicted.
	Changes int
	// LastCommit is nil before the first commit.
	LastCommit *Commit
}

// Commit is one commit of a summary.
type Commit struct {
	Hash    string // abbreviated, as git status prints the head
	Subject string // valid UTF-8, at most maxSubject bytes
	Time    time.Time
}

// Summary describes the repository whose top level is dir. git runs as for
// a listing (gitFor): never at or under the runs folder, only in a
// repository trustRepo accepts, and pinned to what it checked, within one
// GitTimeout. dir must be a resolved absolute path. The second result is
// false when dir is not the top level of a repository.
func (s *Service) Summary(ctx context.Context, dir string) (RepoSummary, bool) {
	if top, ok := nearestRepo(dir); !ok || top != dir {
		return RepoSummary{}, false
	}
	unavailable := RepoSummary{Unavailable: true}
	if within(s.runsDir(), dir) {
		return unavailable, true
	}
	ctx, cancel := context.WithTimeout(ctx, s.cfg.GitTimeout)
	defer cancel()
	r, err := s.repoFor(ctx, dir)
	switch {
	case errors.Is(err, errNotRepo):
		return RepoSummary{}, false
	case err != nil, r.top != dir, s.trustRepo(r) != "":
		return unavailable, true
	}
	// --untracked-files=normal names an untracked folder once rather than
	// every file in it: a count is all a summary needs.
	out, err := s.git(ctx, r.top, pinnedEnv(r), nil, 0, pinned(r,
		"--literal-pathspecs", "status", "--porcelain=v2", "-z", "--branch",
		"--untracked-files=normal", "--ignore-submodules=all")...)
	if err != nil {
		return unavailable, true
	}
	st, err := parseStatus(out)
	if err != nil {
		return unavailable, true
	}
	sum := RepoSummary{
		Branch: st.branch, Ahead: st.ahead, Behind: st.behind, HasUpstream: st.upstream,
		Changes: st.records,
	}
	if st.head == "" {
		return sum, true // no commit yet
	}
	out, err = s.git(ctx, r.top, pinnedEnv(r), nil, 0, pinned(r,
		"log", "-1", "--no-show-signature", "--no-mailmap", "--format=%ct%x00%s")...)
	if err != nil {
		return unavailable, true
	}
	when, subject, ok := strings.Cut(strings.TrimSuffix(string(out), "\n"), "\x00")
	secs, err := strconv.ParseInt(when, 10, 64)
	if !ok || err != nil {
		return unavailable, true
	}
	sum.LastCommit = &Commit{Hash: st.head, Subject: cutUTF8(strings.ToValidUTF8(subject, "\uFFFD"), maxSubject), Time: time.Unix(secs, 0)}
	return sum, true
}

// cutUTF8 cuts s to at most n bytes without splitting a character.
func cutUTF8(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}
