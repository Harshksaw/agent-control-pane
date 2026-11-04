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
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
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
//   - files over 1 MiB shown as binary (core.bigFileThreshold);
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
// listed as omitted in the summary but its bytes are never read: the diff
// shows only its "Binary files" marker, and something that large is not
// reviewable line by line anyway. Reading a blob this big would spend the
// diff git's whole 1 GiB address space on one file's size alone (the third
// challenge of #159).
const OmitThreshold = 64 << 20

// omitThreshold is the threshold in use: OmitThreshold unless a test sets
// it. It is the only reason this is a var.
var omitThreshold = int64(OmitThreshold)

// OmittedFiles is the most files a summary may list as omitted. Files
// beyond this are still marked binary in the diff; they are just not
// listed again.
const OmittedFiles = 16

// memoryLimit bounds the address space of each git that writes a diff, on
// Linux. A variable for tests.
var memoryLimit uint64 = 1 << 30

// DiffSlots is how many gits writing a diff run at once in this worker:
// requests and end-of-run summaries alike. With memoryLimit, their memory
// in all is bounded.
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
	// OmitThreshold, so a run that adds or deletes one huge file stays
	// reviewable: the diff shows only the "Binary files" marker for it,
	// and this says which file that was and how big it is. Bounded
	// (OmittedFiles entries at most).
	Omitted []OmittedFile
}

// OmittedFile is one file a canonical diff lists as omitted.
type OmittedFile struct {
	// Path is the file's path in the repository.
	Path string
	// Bytes is the blob's size, at the base for a deleted file and at the
	// branch's head for an added one.
	Bytes int64
	// Added says whether the file is new (false: it was deleted).
	Added bool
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
	cmd, err := limitedCommand(ctx, memoryLimit, withConfig(append([]string{"--git-dir=" + scratch, "--attr-source=" + empty},
		append(slicesClone(diffArgs), s.BaseCommit, s.HeadCommit, "--")...)...)...)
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
	// The slot is held until Diff returns, so the batch check runs while
	// the diff's git could. The listing is information: failing to look
	// sizes up loses it, not the diff.
	s.Omitted = omittedSizes(ctx, scratch, counts.omitted)
	return s, nil
}

// omittedSizes asks sizes for the blobs of needs, and returns the entries
// whose blob is at least OmitThreshold bytes. A blob's id that cat-file
// does not answer (a broken repository, a race with history rewriting) is
// dropped.
func omittedSizes(ctx context.Context, scratch string, needs []omittedNeed) []OmittedFile {
	if len(needs) == 0 {
		return nil
	}
	ids := map[string]struct{}{}
	for i, n := range needs {
		// An added file's blob is at the branch's head; a deleted one's at
		// the base. Full ids only: both summaries agree on the blob ids.
		if !isObjectID(n.head) || !isObjectID(n.base) {
			needs[i].added, needs[i].deleted = false, false
			continue
		}
		ids[n.head], ids[n.base] = struct{}{}, struct{}{}
	}
	if len(ids) == 0 {
		return nil
	}
	var in, out bytes.Buffer
	for id := range ids {
		in.WriteString(id)
		in.WriteByte('\n')
	}
	cmd, err := limitedCommand(ctx, memoryLimit, withConfig("--git-dir="+scratch, "cat-file", "--batch-check")...)
	if err != nil {
		return nil
	}
	cmd.Dir = scratch
	cmd.Env = hardenedEnv()
	cmd.Stdin, cmd.Stdout, cmd.Stderr = &in, &out, io.Discard
	if err := cmd.Run(); err != nil {
		return nil
	}
	sizes := map[string]int64{}
	for _, line := range strings.Split(out.String(), "\n") {
		f := strings.Fields(line)
		if len(f) != 3 || f[1] != "blob" {
			continue
		}
		if n, err := strconv.ParseInt(f[2], 10, 64); err == nil && n >= 0 {
			sizes[f[0]] = n
		}
	}
	kept := make([]OmittedFile, 0, len(needs))
	for _, n := range needs {
		id, added := "", false
		switch {
		case n.added:
			id, added = n.head, true
		case n.deleted:
			id = n.base
		default:
			continue
		}
		size, ok := sizes[id]
		if !ok || size < omitThreshold {
			continue
		}
		kept = append(kept, OmittedFile{Path: n.path, Bytes: size, Added: added})
	}
	if len(kept) == 0 {
		return nil
	}
	return kept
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
//
// It also collects the files an added or deleted blob over OmitThreshold is
// listed for: each file's header ("diff --git a/x b/x"), its "new file
// mode" or "deleted file mode" line and its full index line give path,
// direction and blob id; git's "Binary files" marker (which every file
// over core.bigFileThreshold gets) says the file needs it. The blob's size
// comes from git cat-file --batch-check afterwards, over the ids collected.
type patchCounter struct {
	bytes            int64
	files            int
	added, deleted   int64
	oldLeft, newLeft int64
	line             []byte // the start of the current line

	omitted []omittedNeed
	cur     omittedNeed
	// inFile is false before the first file and after cur is put away.
	inFile bool
}

// omittedNeed is one file whose blob size the batch check asks for.
type omittedNeed struct {
	path    string
	base    string // the blob the file had at the base
	head    string // the blob the file has at the branch's head
	added   bool
	deleted bool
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
		// A new file begins; the one before is over, judged or not.
		c.cur, c.inFile = omittedNeed{}, true
		if path, ok := splitHeader(l); ok {
			c.cur.path = path
		}
	case bytes.HasPrefix(l, []byte("new file mode ")):
		c.cur.added = true
	case bytes.HasPrefix(l, []byte("deleted file mode ")):
		c.cur.deleted = true
	case bytes.HasPrefix(l, []byte("index ")):
		c.cur.base, c.cur.head = indexBlobs(string(l))
	case bytes.HasPrefix(l, []byte("Binary files ")):
		// A blob git did not send. If the file is new or deleted, is over
		// the omission threshold is told by the size later; every blob
		// this large must be read whole by the batch check, which the
		// omitted list bounds (OmittedFiles entries, one cat-file).
		if c.inFile && (c.cur.added || c.cur.deleted) && c.cur.path != "" && len(c.omitted) < OmittedFiles {
			c.omitted = append(c.omitted, c.cur)
		}
		c.cur, c.inFile = omittedNeed{}, false
	case bytes.HasPrefix(l, []byte("@@ -")):
		c.oldLeft, c.newLeft = hunkLengths(string(l))
	}
	c.line = c.line[:0]
}

// splitHeader reads the second path of a "diff --git a/x b/y" header line
// (the paths are the same for a new or a deleted file; only that path is
// needed), or says a path cannot be read. With core.quotePath a side with
// a control byte or non-ASCII byte is git's C-quoted form, a/"…".
func splitHeader(l []byte) (dst string, ok bool) {
	s := string(l)
	_, s, _ = strings.Cut(s, "diff --git ")
	s = strings.TrimSuffix(s, "\r")
	if s == "" {
		return "", false
	}
	// Either side may be quoted; read both, keep the second.
	side, rest := "", s
	for n := 0; n < 2; n++ {
		var was bool
		if side, rest, was = nextHeaderSide(rest); !was {
			return "", false
		}
	}
	return side, true
}

// nextHeaderSide reads one "a/…" or "b/…" side of a "diff --git " line —
// plain, or git's quoted form `"a/tab\tbig.bin"` with the prefix inside
// the quotes — and returns the repo path without the prefix, and what
// follows the side. It stops the quoted scan at the first unescaped
// double quote (backslashes escape; git doubles backslashes, so the scan
// jumps an escape pair whole).
func nextHeaderSide(s string) (path, rest string, was bool) {
	s = strings.TrimPrefix(s, " ")
	if s == "" {
		return "", "", false
	}
	body := ""
	if strings.HasPrefix(s, `"`) {
		for i := 1; i < len(s); i++ {
			if s[i] == '\\' {
				i++ // the escape's second byte
				continue
			}
			if s[i] == '"' {
				body, rest = unquoted(s[:i+1]), s[i+1:]
				break
			}
		}
		if body == "" {
			return "", s, false
		}
	} else {
		// Unquoted: the side runs to the next side's " a/" or " b/".
		end := len(s)
		for _, sep := range []string{" a/", " b/"} {
			if i := strings.Index(s, sep); i >= 0 && i < end {
				end = i
			}
		}
		body, rest = s[:end], s[end:]
	}
	for _, p := range []string{"a/", "b/"} {
		if strings.HasPrefix(body, p) {
			return strings.TrimPrefix(body, p), strings.TrimPrefix(rest, " "), true
		}
	}
	return "", rest, false
}

// indexBlobs reads an index line's two object ids: "index <base>..<head>",
// full ones with --full-index.
func indexBlobs(l string) (base, head string) {
	_, ids, ok := strings.Cut(l, "index ")
	if !ok {
		return "", ""
	}
	base, head, ok = strings.Cut(ids, "..")
	if !ok {
		return "", ""
	}
	if i := strings.IndexByte(head, ' '); i >= 0 {
		head = head[:i]
	}
	return base, head
}

// unquoted strips git's C-style quotes from a path, if the path has them.
func unquoted(p string) string {
	if len(p) < 3 || p[0] != '"' || p[len(p)-1] != '"' {
		return p
	}
	if q, err := strconv.Unquote(p); err == nil {
		return q
	}
	return p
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
