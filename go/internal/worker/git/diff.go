package git

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Diffs (plan task A10, design §10). An execution's diff is its branch
// against its base commit, read from the worker's own repository (the
// source repository, which also holds a host execution's worktree), never
// from a run user's clone, whose config and attributes are the agent's
// (credential boundary S8). Both commits are fixed before the diff runs,
// so with the same git the same two commits give the same bytes, and
// their SHA-256, recorded in the end report, tells whether the branch
// moved since. Another git version may write other bytes (a changed
// rename heuristic, say): after a git upgrade a diff can show as changed.
//
// The source repository is read twice, and only for this: its object
// directory's path and object format, and the two commits the base and the
// branch resolve to (rev-parse, hardened, without replace refs). The diff
// itself runs in an empty bare repository of its own, made per diff in a
// temporary folder, whose objects/info/alternates names the source's
// object directory. So the source's config, info/attributes, replace refs
// and hooks are never read by the git that writes the diff; git-annex and
// other repositories with their own attributes diff as any other. On top
// of that the diff's git runs hardened:
//
//   - an environment built from an allowlist (hardenedEnv), never the
//     worker's: no GIT_ variable, credential or agent socket reaches it;
//   - no system or global config, and -c settings for every key that
//     could run a command (fsmonitor, hooks, pager, external diff) or
//     shape the output;
//   - the empty tree as the attribute source (--attr-source);
//   - no replace refs (--no-replace-objects, GIT_NO_REPLACE_OBJECTS);
//   - files over 1 MiB shown as binary (core.bigFileThreshold), which git
//     still reads whole to write the diff;
//   - files too large for the limit below left out of the diff altogether,
//     and named in the summary (excludeOver);
//   - on Linux, an address-space limit set before git starts
//     (limitedCommand), and at most DiffSlots such gits at once in this
//     worker (AcquireDiffSlot), so a large blob, which git still reads
//     whole, cannot take the machine's memory;
//   - every option that shapes the output on the command line.
//
// What a diff holds: what the branch's commits hold. Work the agent did
// not commit does not come back; the agent is told so in its prompt.

// ErrNoBranch means the branch or the base commit is not in the repository.
var ErrNoBranch = errors.New("the branch or its base is not in the repository")

// BigFileThreshold is the size over which a file shows as binary in a
// diff: git's whole-file diff of a large blob takes many times its size in
// memory.
const BigFileThreshold = 1 << 20

// OmitThreshold is the blob size over which an added or deleted file is
// listed as omitted in the summary: the diff shows only its "Binary files"
// marker, and something that large is not reviewable line by line anyway, so
// the list says which file it was and how big.
const OmitThreshold = 64 << 20

// omitThreshold is the threshold in use: OmitThreshold unless a test sets
// it. It is the only reason this is a var.
var omitThreshold = int64(OmitThreshold)

// OmittedFiles is the most files a summary may list as omitted: the first
// this many in the diff's order. Past it the summary says the list is
// incomplete.
const OmittedFiles = 16

// omittedBatch and omittedBatchBytes bound one cat-file's lookup, in entries
// and in the paths held meanwhile.
const (
	omittedBatch      = 1 << 10
	omittedBatchBytes = 1 << 20
)

// maxExcludedPath is the longest path an exclusion can name in one argument,
// and maxExcludedBytes the most all of them may take. A diff with more fails,
// as it would without them, and is never wrong.
const (
	maxExcludedPath  = 64 << 10
	maxExcludedBytes = 1 << 20
)

// maxOmittedPath is the most of a path a summary keeps.
const maxOmittedPath = 768

// omitListTimeout bounds finding the oversized files. The listing reads trees
// and object headers, so it is quick; a diff it runs out on still goes ahead,
// and says its list is incomplete. A variable for tests.
var omitListTimeout = 20 * time.Second

// memoryLimit bounds the address space of each git that writes a diff, on
// Linux. A variable for tests.
var memoryLimit uint64 = 1 << 30

// excludeOver is the blob size over which a file is left out of the diff: git
// reads a blob whole to write even its "Binary files" marker, and rename
// detection or a rewrite reads two at once, so past this a diff could die at
// memoryLimit and leave the run with nothing to review. Three tenths of the
// limit leaves room for two such blobs beside the pack windows git may map
// (core.packedGitLimit counts against an address-space limit); two fifths was
// tried at the real limit and ran out.
func excludeOver() int64 {
	if memoryLimit == 0 {
		return math.MaxInt64
	}
	return int64(memoryLimit / 10 * 3)
}

// DiffSlots is how many gits writing a diff run at once in this worker:
// requests and end-of-run summaries alike. With memoryLimit, their memory
// in all is bounded. A slot's listing of omitted files runs after its diff
// has ended, and adds only a cat-file, which reads objects' headers.
const DiffSlots = 2

var diffSlots = make(chan struct{}, DiffSlots)

// AcquireDiffSlot waits, while ctx lasts, for one of the worker's
// DiffSlots, and returns what gives it back.
func AcquireDiffSlot(ctx context.Context) (release func(), err error) {
	select {
	case diffSlots <- struct{}{}:
		var once bool
		return func() {
			if !once {
				once = true
				<-diffSlots
			}
		}, nil
	case <-ctx.Done():
		return nil, fmt.Errorf("waiting for one of the worker's %d diff slots: %w", DiffSlots, ctx.Err())
	}
}

// diffArgs fix every option that shapes the canonical diff's bytes. A
// binary file is marked ("Binary files a/x and b/y differ"), never sent
// (no --binary). Index lines carry full object names (--full-index), whose
// abbreviation would otherwise grow with the repository.
var diffArgs = []string{
	"diff", "--no-color", "--no-ext-diff", "--no-textconv", "--full-index",
	"--find-renames=50%", "-l1000", "--diff-algorithm=myers", "--indent-heuristic",
	"-U3", "--inter-hunk-context=0", "--src-prefix=a/", "--dst-prefix=b/", "--no-relative",
	"--ignore-submodules=none", "--submodule=short", "-O/dev/null",
}

// listArgs list what changed between two commits, NUL-delimited so a path
// needs no parsing. Without rename detection git compares trees and reads no
// blob, so this cannot die on a huge one. So a renamed file shows here as one
// deleted and one added, even where the patch shows a rename.
var listArgs = []string{
	"diff", "--raw", "-z", "--no-abbrev", "--no-color", "--no-ext-diff", "--no-textconv",
	"--no-renames", "--no-relative", "--ignore-submodules=none", "-O/dev/null",
}

// hardenedConfig sets every key that could run a command or change the
// output.
var hardenedConfig = []string{
	"core.fsmonitor=false", "core.hooksPath=/dev/null", "core.attributesFile=/dev/null",
	"core.excludesFile=/dev/null", "core.pager=cat", "core.quotePath=true", "core.autocrlf=false",
	"core.safecrlf=false", "core.bigFileThreshold=" + strconv.Itoa(BigFileThreshold), "core.untrackedCache=false",
	"core.packedGitLimit=256m", "core.packedGitWindowSize=32m", "core.deltaBaseCacheLimit=64m",
	"diff.external=", "diff.renames=true", "diff.mnemonicPrefix=false", "diff.noprefix=false",
	"diff.suppressBlankEmpty=false", "diff.ignoreSubmodules=none", "diff.relative=false",
	"color.ui=false", "submodule.recurse=false", "protocol.allow=never",
}

// envAllowed are the worker's variables git gets, if set; everything else
// is fixed by hardenedEnv.
var envAllowed = []string{"PATH", "HOME", "TMPDIR"}

// hardenedEnv is git's whole environment: PATH (to find git's helpers),
// HOME and TMPDIR from the worker, and fixed values for the rest: no
// system or global config, no system attributes, no replace refs, no
// prompt, no pager, no optional locks, the C locale.
func hardenedEnv() []string {
	var env []string
	for _, k := range envAllowed {
		if v, ok := os.LookupEnv(k); ok {
			env = append(env, k+"="+v)
		}
	}
	return append(env, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_ATTR_NOSYSTEM=1",
		"GIT_NO_REPLACE_OBJECTS=1", "GIT_TERMINAL_PROMPT=0", "GIT_PAGER=cat", "PAGER=cat", "LC_ALL=C",
		"GIT_OPTIONAL_LOCKS=0")
}

// withConfig is args after "--no-pager --no-replace-objects" and
// hardenedConfig's -c settings.
func withConfig(args ...string) []string {
	full := []string{"--no-pager", "--no-replace-objects"}
	for _, c := range hardenedConfig {
		full = append(full, "-c", c)
	}
	return append(full, args...)
}

func gitError(what string, err error, stderr *bytes.Buffer) error {
	if msg := strings.TrimSpace(stderr.String()); msg != "" {
		return fmt.Errorf("%s: %w: %s", what, err, msg)
	}
	return fmt.Errorf("%s: %w", what, err)
}

// inSource runs hardened git in the source repository and returns its
// stdout, trimmed. Only rev-parse runs there.
func inSource(ctx context.Context, repo string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", withConfig(append([]string{"-C", repo}, args...)...)...)
	cmd.Env = hardenedEnv()
	var out, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &stderr
	if err := cmd.Run(); err != nil {
		return "", gitError("git "+args[0], err, &stderr)
	}
	return strings.TrimSpace(out.String()), nil
}

// DiffSummary describes a canonical diff.
type DiffSummary struct {
	BaseCommit   string
	HeadCommit   string
	FilesChanged int
	LinesAdded   int64
	LinesDeleted int64
	// Bytes and SHA256 (lowercase hex) are those of the whole canonical
	// diff.
	Bytes  int64
	SHA256 string
	// Omitted lists the added or deleted files whose blob is over
	// OmitThreshold, and any file left out of the diff because a blob of it
	// is over excludeOver, so a run that holds a huge file stays reviewable.
	// At most OmittedFiles entries.
	Omitted []OmittedFile
	// OmittedIncomplete says Omitted may not be all of them: there were
	// more, or the listing could not finish. The diff's bytes hold either way.
	OmittedIncomplete bool
}

// OmittedFile is one file a canonical diff lists as omitted.
type OmittedFile struct {
	// Path is the file's path in the repository, as valid UTF-8 without
	// control characters, and cut at maxOmittedPath bytes.
	Path string
	// Bytes is the blob's size, at the base for a deleted file and at the
	// branch's head for an added one; the larger side's for a modified one.
	Bytes int64
	// Added says the file is new. With neither this nor Modified it was
	// deleted.
	Added bool
	// Modified says the file changed and was left out of the diff.
	Modified bool
}

// Head returns the commit branch points at in repo, or ErrNoBranch.
func Head(ctx context.Context, repo, branch string) (string, error) {
	return commitOf(ctx, repo, "refs/heads/"+branch)
}

func commitOf(ctx context.Context, repo, rev string) (string, error) {
	if err := CheckRepository(repo); err != nil {
		return "", err
	}
	if strings.HasPrefix(rev, "-") || rev == "" {
		return "", fmt.Errorf("invalid revision %q", rev)
	}
	c, err := inSource(ctx, repo, "rev-parse", "--verify", "--quiet", "--end-of-options", rev+"^{commit}")
	if err != nil {
		// rev-parse --verify --quiet exits 1 without a word when there is no
		// such commit.
		var ee *exec.ExitError
		if errors.As(err, &ee) && ee.ExitCode() == 1 {
			return "", fmt.Errorf("%w: %s", ErrNoBranch, rev)
		}
		return "", err
	}
	return c, nil
}

// emptyTrees are the empty tree's object names by object format: git
// knows the object without storing it.
var emptyTrees = map[string]string{
	"sha1":   "4b825dc642cb6eb9a060e54bf8d69288fbee4904",
	"sha256": "6ef19b41225c5369f1c104d45d8d85efa9b057b53b14b4b9b939dd74decc5321",
}

// scratchRepo makes an empty bare repository in a new temporary folder,
// in format, borrowing objects from the absolute object directory objects,
// and returns its folder, which the caller removes. Git is not run to make
// it, so no template or config of anyone's is copied in.
func scratchRepo(format, objects string) (string, error) {
	if strings.ContainsAny(objects, "\n\"") || !filepath.IsAbs(objects) {
		return "", fmt.Errorf("the object directory %q cannot be named in an alternates file", objects)
	}
	dir, err := os.MkdirTemp("", "ro-diff-*")
	if err != nil {
		return "", err
	}
	config := "[core]\n\trepositoryformatversion = 0\n\tbare = true\n"
	if format != "sha1" {
		config = "[core]\n\trepositoryformatversion = 1\n\tbare = true\n[extensions]\n\tobjectformat = " + format + "\n"
	}
	for _, d := range []string{"objects/info", "objects/pack", "refs/heads", "refs/tags"} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o700); err != nil {
			_ = os.RemoveAll(dir)
			return "", err
		}
	}
	for name, body := range map[string]string{
		"HEAD":                    "ref: refs/heads/main\n",
		"config":                  config,
		"objects/info/alternates": objects + "\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			_ = os.RemoveAll(dir)
			return "", err
		}
	}
	return dir, nil
}

// Diff writes the canonical diff of head against base, two revisions of
// repo, to w and returns its summary, counted from the same output in one
// git run. Both are resolved to commits in repo first: a missing one is
// ErrNoBranch. The diff then runs in a scratch repository on repo's
// objects (see above), in one of the worker's diff slots, waited for while
// ctx lasts. An error from w ends it.
func Diff(ctx context.Context, repo, base, head string, w io.Writer) (DiffSummary, error) {
	var s DiffSummary
	var err error
	if s.BaseCommit, err = commitOf(ctx, repo, base); err != nil {
		return DiffSummary{}, err
	}
	if s.HeadCommit, err = commitOf(ctx, repo, head); err != nil {
		return DiffSummary{}, err
	}
	// --git-path honours a worktree's common directory and GIT_OBJECT_DIRECTORY
	// alike; it may be relative to repo.
	out, err := inSource(ctx, repo, "rev-parse", "--show-object-format", "--git-path", "objects")
	if err != nil {
		return DiffSummary{}, err
	}
	format, objects, _ := strings.Cut(out, "\n")
	empty, ok := emptyTrees[format]
	if !ok {
		return DiffSummary{}, fmt.Errorf("unknown object format %q", format)
	}
	if !filepath.IsAbs(objects) {
		objects = filepath.Join(repo, objects)
	}
	scratch, err := scratchRepo(format, objects)
	if err != nil {
		return DiffSummary{}, err
	}
	defer func() { _ = os.RemoveAll(scratch) }()

	release, err := AcquireDiffSlot(ctx)
	if err != nil {
		return DiffSummary{}, err
	}
	defer release()
	// Before the patch, so a file too large for its git is left out of it.
	listed := listOversized(ctx, scratch, empty, s.BaseCommit, s.HeadCommit)
	s.Omitted, s.OmittedIncomplete = listed.omitted, listed.incomplete
	args := append(slicesClone(diffArgs), s.BaseCommit, s.HeadCommit, "--")
	for _, path := range listed.exclude {
		args = append(args, ":(top,exclude,literal)"+path)
	}
	cmd, err := limitedCommand(ctx, memoryLimit, withConfig(append([]string{"--git-dir=" + scratch, "--attr-source=" + empty}, args...)...)...)
	if err != nil {
		return DiffSummary{}, err
	}
	cmd.Dir = scratch
	cmd.Env = hardenedEnv()
	sum := sha256.New()
	counts := &patchCounter{}
	var stderr bytes.Buffer
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return DiffSummary{}, err
	}
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return DiffSummary{}, err
	}
	_, cerr := io.Copy(io.MultiWriter(sum, counts, w), bufio.NewReaderSize(pipe, 64<<10))
	if cerr != nil {
		_, _ = io.Copy(io.Discard, pipe)
	}
	if err := cmd.Wait(); err != nil {
		return DiffSummary{}, gitError("git diff", err, &stderr)
	}
	if cerr != nil {
		return DiffSummary{}, cerr
	}
	s.FilesChanged, s.LinesAdded, s.LinesDeleted = counts.files, counts.added, counts.deleted
	s.Bytes, s.SHA256 = counts.bytes, hex.EncodeToString(sum.Sum(nil))
	return s, nil
}

// listing is what listOversized found.
type listing struct {
	omitted    []OmittedFile
	incomplete bool
	exclude    []string // raw paths to leave out of the patch
	excluded   int      // bytes of them
}

// listOversized finds the files the summary lists and the patch leaves out.
// The listing is information: what it cannot find, it says it did not. A blob
// too large that it did not find fails the diff, which is never wrong.
func listOversized(ctx context.Context, scratch, empty, base, head string) listing {
	var l listing
	ctx, stop := context.WithTimeout(ctx, omitListTimeout)
	defer stop()
	cmd, err := limitedCommand(ctx, memoryLimit, withConfig(append([]string{"--git-dir=" + scratch, "--attr-source=" + empty},
		append(slicesClone(listArgs), base, head, "--")...)...)...)
	if err != nil {
		l.incomplete = true
		return l
	}
	cmd.Dir = scratch
	cmd.Env = hardenedEnv()
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		l.incomplete = true
		return l
	}
	if err := cmd.Start(); err != nil {
		l.incomplete = true
		return l
	}
	batch, held := make([]changedFile, 0, omittedBatch), 0
	r := bufio.NewReaderSize(pipe, 64<<10)
	for {
		meta, metaOK := nulField(r, 256)
		path, pathOK := nulField(r, maxExcludedPath)
		if !metaOK || !pathOK {
			break
		}
		if c, ok := changedFileOf(meta, path); ok {
			batch = append(batch, c)
			held += len(path)
		}
		if len(batch) == omittedBatch || held >= omittedBatchBytes {
			l.add(batch, omittedSizes(ctx, scratch, batch))
			batch, held = batch[:0], 0
		}
	}
	l.add(batch, omittedSizes(ctx, scratch, batch))
	// All of the output was read, so the wait cannot hang on a full pipe.
	if err := cmd.Wait(); err != nil {
		l.incomplete = true
	}
	return l
}

// add judges a batch by the blobs' sizes. A blob with no size is one cat-file
// did not answer for: the list says so.
func (l *listing) add(batch []changedFile, sizes map[string]int64) {
	for _, c := range batch {
		old, oldOK := sizes[c.oldID]
		now, nowOK := sizes[c.newID]
		if (c.oldID != "" && !oldOK) || (c.newID != "" && !nowOK) {
			l.incomplete = true
		}
		size := max(old, now)
		excluded := size > excludeOver()
		if excluded {
			if len(c.path) >= maxExcludedPath || l.excluded+len(c.path) > maxExcludedBytes {
				l.incomplete = true
			} else {
				l.exclude = append(l.exclude, c.path)
				l.excluded += len(c.path)
			}
		}
		if size <= omitThreshold || (c.modified && !excluded) {
			continue
		}
		if len(l.omitted) == OmittedFiles {
			l.incomplete = true
			continue
		}
		l.omitted = append(l.omitted, OmittedFile{
			Path: cleanPath(c.path), Bytes: size, Added: !c.modified && now >= old && c.newID != "", Modified: c.modified,
		})
	}
}

// cleanPath makes a path safe to store and show, once, here, so what a worker
// records and what it re-sends after a restart are the same: invalid bytes and
// control characters become U+FFFD, and it is cut on a rune boundary.
func cleanPath(p string) string {
	p = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return utf8.RuneError
		}
		return r
	}, strings.ToValidUTF8(p, string(utf8.RuneError)))
	if len(p) <= maxOmittedPath {
		return p
	}
	p = p[:maxOmittedPath]
	for !utf8.ValidString(p) {
		p = p[:len(p)-1]
	}
	return p
}

// nulField reads up to the next NUL and returns at most limit bytes of what
// came before it; ok is false at the end of the input.
func nulField(r *bufio.Reader, limit int) (field string, ok bool) {
	var b []byte
	for {
		chunk, err := r.ReadSlice(0)
		if err == nil {
			chunk = chunk[:len(chunk)-1]
		}
		if room := limit - len(b); room > 0 {
			b = append(b, chunk[:min(room, len(chunk))]...)
		}
		switch {
		case err == nil:
			return string(b), true
		case !errors.Is(err, bufio.ErrBufferFull):
			return "", false
		}
	}
}

// changedFile is one changed path and the blobs on its sides that can be
// files: oldID at the base, newID at the head, either "" if there is none.
type changedFile struct {
	path         string
	oldID, newID string
	modified     bool
}

// changedFileOf reads a raw diff entry, ":<mode> <mode> <base> <head> <status>",
// and its path. A side counts only if its mode is a file's: a submodule's
// entry holds a commit's id, or anything a crafted repository put there, and a
// symlink's blob is its target. So a huge file swapped for a symlink, which
// the patch writes as one deleted and one new, counts by its file's side.
func changedFileOf(meta, path string) (changedFile, bool) {
	f := strings.Fields(meta)
	if len(f) != 5 || path == "" {
		return changedFile{}, false
	}
	c := changedFile{path: path, modified: f[4] == "M"}
	if strings.HasPrefix(f[0], ":100") && isObjectID(f[2]) {
		c.oldID = f[2]
	}
	if strings.HasPrefix(f[1], "100") && isObjectID(f[3]) {
		c.newID = f[3]
	}
	return c, c.oldID != "" || c.newID != ""
}

// omittedSizes asks one cat-file the sizes of batch's blobs. An id it does not
// answer as a blob is left out.
func omittedSizes(ctx context.Context, scratch string, batch []changedFile) map[string]int64 {
	sizes := map[string]int64{}
	if len(batch) == 0 {
		return sizes
	}
	var in, out bytes.Buffer
	for _, c := range batch {
		for _, id := range []string{c.oldID, c.newID} {
			if id != "" {
				in.WriteString(id)
				in.WriteByte('\n')
			}
		}
	}
	cmd, err := limitedCommand(ctx, memoryLimit, withConfig("--git-dir="+scratch, "cat-file", "--batch-check")...)
	if err != nil {
		return sizes
	}
	cmd.Dir = scratch
	cmd.Env = hardenedEnv()
	cmd.Stdin, cmd.Stdout, cmd.Stderr = &in, &out, io.Discard
	if err := cmd.Run(); err != nil {
		return sizes
	}
	for _, line := range strings.Split(out.String(), "\n") {
		f := strings.Fields(line)
		if len(f) != 3 || f[1] != "blob" {
			continue
		}
		if n, err := strconv.ParseInt(f[2], 10, 64); err == nil && n >= 0 {
			sizes[f[0]] = n
		}
	}
	return sizes
}

// isObjectID says whether id is a full object id: hex digits, 40 or 64 of
// them (SHA-1 or SHA-256 repositories).
func isObjectID(id string) bool {
	if len(id) != 40 && len(id) != 64 {
		return false
	}
	for _, c := range id {
		switch {
		case c >= '0' && c <= '9', c >= 'a' && c <= 'f':
		default:
			return false
		}
	}
	return true
}

// Summarize is Diff without the bytes: the summary of branch against base.
func Summarize(ctx context.Context, repo, base, branch string) (DiffSummary, error) {
	return Diff(ctx, repo, base, "refs/heads/"+branch, io.Discard)
}

func slicesClone(s []string) []string { return append([]string(nil), s...) }

// patchCounter counts a canonical diff as it streams: its bytes, its files
// (each "diff --git " header) and the lines its hunks add and delete, as
// git's --numstat does. Inside a hunk it counts down the lengths its
// header gives, so a content line that looks like a header ("+++ x",
// "+diff --git ...") is never taken for one. It keeps only the start of
// each line, so a long line costs nothing.
type patchCounter struct {
	bytes            int64
	files            int
	added, deleted   int64
	oldLeft, newLeft int64
	line             []byte // the start of the current line
}

const counterPrefix = 160

func (c *patchCounter) Write(p []byte) (int, error) {
	n := len(p)
	c.bytes += int64(n)
	for len(p) > 0 {
		i := bytes.IndexByte(p, '\n')
		chunk := p
		if i >= 0 {
			chunk = p[:i]
		}
		if room := counterPrefix - len(c.line); room > 0 {
			c.line = append(c.line, chunk[:min(room, len(chunk))]...)
		}
		if i < 0 {
			break
		}
		c.endLine()
		p = p[i+1:]
	}
	return n, nil
}

func (c *patchCounter) endLine() {
	l := c.line
	switch {
	case c.oldLeft > 0 || c.newLeft > 0:
		if len(l) == 0 {
			break
		}
		switch l[0] {
		case '+':
			c.added++
			c.newLeft--
		case '-':
			c.deleted++
			c.oldLeft--
		case ' ':
			c.oldLeft--
			c.newLeft--
		}
	case bytes.HasPrefix(l, []byte("diff --git ")):
		c.files++
	case bytes.HasPrefix(l, []byte("@@ -")):
		c.oldLeft, c.newLeft = hunkLengths(string(l))
	}
	c.line = c.line[:0]
}

// hunkLengths reads the old and new lengths of a hunk header
// "@@ -a[,b] +c[,d] @@"; a missing length is 1.
func hunkLengths(h string) (int64, int64) {
	f := strings.Fields(h)
	if len(f) < 3 {
		return 0, 0
	}
	length := func(r string) int64 {
		_, n, ok := strings.Cut(r, ",")
		if !ok {
			return 1
		}
		v, err := strconv.ParseInt(n, 10, 64)
		if err != nil || v < 0 {
			return 0
		}
		return v
	}
	return length(strings.TrimPrefix(f[1], "-")), length(strings.TrimPrefix(f[2], "+"))
}
