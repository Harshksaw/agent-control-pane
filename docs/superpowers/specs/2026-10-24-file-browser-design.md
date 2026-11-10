# File browser in the workspace — Design

Date: 2026-10-24. Decision: D-047. Backend and UI by Claude Code (D-037).
Status: built (F1–F6, #98–#119); the owner chose read-only for v1 on 24 Oct.
Amended by D-069 (the context slot writes `.ro-context/`) and D-076 (files
open in a pane beside the terminal).

## 1. Goal

The owner has several projects on a VPS and runs an agent in each (D-035).
Beside the terminal, they want to see the project's files and folders:

1. **Browse** the active tab's folder as a tree, and go up to the projects
   root to reach every project on the machine.
2. **See what changed:** git badges on files and folders (modified, new,
   untracked, renamed, conflicted), without asking the agent.
3. **Read a file:** a read-only preview of text files.
4. **Start an agent here:** open P8's "+ Agent" dialog with a folder chosen.

Fear it kills: "I will come back and not know what happened", for terminal
sessions as well as supervised runs. It also covers the git half of the
workspace view proposed in the dashboard spec (§9, Phase 3 P1).

## 2. What exists

- The projects root (`RO_PROJECTS_DIR`) and the workspace (`RO_WORKSPACE_DIR`),
  with path checks that resolve symlinks (`internal/worker/projects`).
- `ProjectsReport`: folders two levels below the root, git repositories
  marked (D-035 §4.2). It lists projects, not files.
- A worker connection with a control queue (heartbeats, announces) that the
  writer drains first, and a data queue. Frames are at most 64 KiB
  (`workerws.MaxFrameBytes`).
- Pending requests in memory on the control plane for terminal commands
  (`terminals/commands.go`). Those are fire-and-forget (202, then the poll);
  file requests need an answer within the HTTP request.

## 3. Rules this design keeps

- Read-only. Nothing in v1 writes, renames, deletes or creates a file.
- File names, listings and contents are relayed by the control plane and
  **never stored**, and never logged. Logs carry request ids and error codes
  only.
- Nothing parses terminal output. This reads the file system and runs `git`
  on the worker; it never looks at what an agent printed.
- Every path is checked on the worker: inside the projects root or the
  workspace, after resolving symlinks. The root guards against mistakes,
  not against the agent, which can read anything its user can (D-035).
- Owner-only, like every worker route: another account gets 404.
- No new table and no ledger events: reading changes no state.
- Additive protobuf only. A worker or control plane without the feature
  behaves exactly as today.

## 4. Design

### 4.1 Protocol (additive, `orchestrator.worker.v1`)

Feature string: `file_browser`, in the hello's and the welcome's features.
The control plane sends file requests only when both list it.

```proto
// ControlPlaneMessage
FilesRequest files_request = 15;

// WorkerMessage
FilesReply files_reply = 15;

message FilesRequest {
  string request_id = 1;
  oneof kind {
    ListDirectory list = 2;
    ReadFile read = 3;
  }
}

message ListDirectory {
  string path = 1;             // absolute or "~/..."; empty: the projects root; UTF-8 only
}

message ReadFile {
  string path = 1;             // absolute or "~/..."
  bool allow_sensitive = 2;    // the owner confirmed a sensitive name (§4.4)
}

// One or more replies with the request's id. The final one has last set,
// single replies and errors included. An error is a single final reply:
// earlier parts are discarded. Parts are never skipped; a part that cannot be
// queued ends the reply. Each part's whole WorkerMessage is at most
// workerws.MaxFilesPartBytes (48 KiB) by proto.Size.
message FilesReply {
  string request_id = 1;
  bool last = 2;
  oneof body {
    DirectoryListing listing = 3;
    FileContent content = 4;
    FilesError error = 5;
  }
  uint32 part = 6;             // from 0; a gap fails the call; not checked on an error
}

// path, root, parent and git on the first part; truncated on the last;
// entries on every part.
message DirectoryListing {
  string path = 1;             // resolved
  repeated Entry entries = 2;  // this part's entries, in the listing's order
  bool truncated = 3;          // more than MaxEntries
  GitInfo git = 4;             // when the folder is inside a repository
  string root = 5;             // the projects root, resolved
  string parent = 6;           // the folder above, inside the root or workspace; empty at the top

  message Entry {
    string name = 1;
    Kind kind = 2;
    uint64 size = 3;           // files only
    int64 modified_unix_ms = 4;
    GitState git = 5;
    bool ignored = 6;          // matched by .gitignore
    bool sensitive = 7;        // §4.4
    bool outside_root = 8;     // a symlink whose target is outside both the root and the workspace
    bool changed_inside = 9;   // a folder holding changed paths
    bool invalid_name = 10;    // not UTF-8, or a control character: U+FFFD shown, not openable
  }
  enum Kind {
    KIND_UNSPECIFIED = 0;
    KIND_DIRECTORY = 1;
    KIND_FILE = 2;
    KIND_SYMLINK = 3;          // target missing, looping, or outside both the root and the workspace; cannot be opened
    KIND_OTHER = 4;            // socket, device, fifo
  }
  enum GitState {
    GIT_STATE_UNSPECIFIED = 0; // clean, or not in a repository
    GIT_STATE_MODIFIED = 1;
    GIT_STATE_ADDED = 2;       // staged new file
    GIT_STATE_UNTRACKED = 3;
    GIT_STATE_RENAMED = 4;
    GIT_STATE_CONFLICTED = 5;
  }
}

message GitInfo {
  string repo_root = 1;
  string branch = 2;           // empty when detached
  string head = 3;             // short commit hash
  int32 ahead = 4;
  int32 behind = 5;
  bool unavailable = 6;        // git failed, timed out, or was not safe to run (§4.2); no badges
  bool has_upstream = 7;       // false: ahead and behind are 0 and mean nothing
}

// path, size, binary and truncated on the first part; data on every part;
// sha256 on the last.
message FileContent {
  string path = 1;             // resolved
  uint64 size = 2;             // the file's size on disk
  bytes data = 3;              // this part's bytes
  bool binary = 4;             // a NUL in the first 8 KiB: no data is sent
  bool truncated = 5;          // larger than MaxPreviewBytes
  string sha256 = 6;           // of all bytes sent
}

message FilesError {
  Code code = 1;
  string detail = 2;           // may name files: relayed, never logged
  enum Code {
    CODE_UNSPECIFIED = 0;
    CODE_NOT_FOUND = 1;
    CODE_OUTSIDE_ROOT = 2;
    CODE_NOT_A_DIRECTORY = 3;
    CODE_NOT_A_FILE = 4;
    CODE_PERMISSION_DENIED = 5;  // the worker's user cannot read it
    CODE_SENSITIVE = 6;          // a sensitive name without allow_sensitive
    CODE_BUSY = 7;               // the worker's 4 slots are taken, not all past their deadline; try again
    CODE_FAILED = 8;             // anything else, the worker's 8 s deadline included
    CODE_INVALID_NAME = 9;       // resolves to a name not UTF-8 or with a control character
    CODE_STUCK = 10;             // all 4 slots held, every holder past its start + 8 s
  }
}
```

**Part size.** Each part, encoded as a whole `WorkerMessage`, is at most
`workerws.MaxFilesPartBytes` = 48 KiB by `proto.Size`, so a frame never
reaches `MaxFrameBytes` (64 KiB), whatever the paths and names in it. A
frame over that limit would make the receiver close the whole connection.

**Every string is UTF-8**, as protobuf requires; Go's `proto.Marshal` fails
on one that is not, which would fail the whole frame and end the
connection. Both directions keep to it:

- **The control plane** sends only UTF-8 paths. A `?path=` whose bytes are
  not UTF-8 is refused with 422 `invalid_path` before anything is sent.
- **The worker** passes every outgoing `FilesReply` through one sanitizer
  that makes every string field valid (§4.2). A Linux file name may be any
  bytes: a name that is not valid UTF-8, or holds a control character, is
  sent as the sanitizer leaves it, with `invalid_name` set. A path that
  resolves to such a name is refused with `CODE_INVALID_NAME`.

(The same flaw in `ProjectsReport` is fixed by #99.)

### 4.2 The worker

A new package, `internal/worker/files`. (`internal/worker/filesystem` is the
stub for confining supervised executions, a different job.)

**Paths.** `projects.Roots` gains `ResolvePath(path)`, which is `Resolve`
without the directory requirement: expand `~/`, require an absolute path,
`filepath.Clean`, `EvalSymlinks`, then require it inside the resolved root or
workspace. A missing path is `CODE_NOT_FOUND`.

**Opening.** `ResolvePath` resolves every component first (`EvalSymlinks`);
the open then refuses a last component that has become a symlink since:

- A file is opened `O_RDONLY|O_NOFOLLOW|O_NONBLOCK`, then `fstat` on that
  handle must show a regular file, else `CODE_NOT_A_FILE`. With
  `O_NONBLOCK`, a FIFO swapped in after resolving cannot block the open.
- A folder is opened `O_RDONLY|O_DIRECTORY|O_NOFOLLOW` and read from that
  handle.
- If an open fails with `ELOOP` or `ENOTDIR`, or `EvalSymlinks` fails with
  "too many links", the worker `lstat`s the path. A symlink there, or an
  `lstat` that fails with `ELOOP`, is `CODE_OUTSIDE_ROOT`, the same code as
  a symlink whose target is outside both the root and the workspace.
  Otherwise `ENOTDIR` is `CODE_NOT_A_DIRECTORY`. Both errors are needed:
  `O_DIRECTORY|O_NOFOLLOW` on a symlink gives `ENOTDIR`, and Go's
  `EvalSymlinks` loop error is not `syscall.ELOOP`.
- `O_NOFOLLOW` covers only the last component. An earlier folder swapped
  for a symlink between resolving and opening is followed. That race is
  accepted: the root guards against mistakes, not against the agent (§3).

**Listing** (`ListDirectory`):

- The folder's entries are read from its handle; `Lstat` each entry. A
  symlink is resolved: if its target is inside the projects root or the
  workspace it is shown as what it points to. A symlink whose target is
  missing, loops, or is outside both is `KIND_SYMLINK`, with no target:
  shown, not followed, and it cannot be opened. `outside_root` is set when
  the target is outside.
- `.git` is never listed. Other dot-files are listed (`.env`, `.github`).
- Folders first, then everything else (files, symlinks that are not
  followed, sockets); names compared case-insensitively.
- At most `MaxEntries` = 2,000 entries, cut after sorting, `truncated` set.
- **Git.** If the folder is inside a repository that passes the checks in
  "Running git safely" below, two calls follow. Both are pinned to the
  repository that was checked (rule 3):
  - `git status --porcelain=v2 -z --branch --untracked-files=all
    --ignore-submodules=all -- <folder>` gives the branch, ahead and behind
    (with `has_upstream`), and each changed path. An entry gets the state
    of its own path; a folder gets `changed_inside` when any changed path,
    deletions included, lies under it.
  - `git check-ignore --stdin -z`, fed only the listed names, sets
    `ignored`.
  - A folder outside any repository has `git` unset: no badges, and not an
    error. Any other failure, a failed check, or the budget running out
    (`rev-parse` included, when it is not known whether this is a
    repository), sends the listing without badges and `git.unavailable`
    set.
- Git output is repository data from the `git` program, not agent terminal
  output, so the parsing rule holds (as in the dashboard spec §9).

**Running git safely.** A repository's config can run commands as whoever
runs git: `core.fsmonitor`, hooks such as `post-index-change`, and a
`filter.<name>.clean` that `.gitattributes` selects. D-049's finding S8
showed an agent using that against the worker. Checked on git 2.43:
`status` runs `core.fsmonitor`, and `post-index-change` without
`--no-optional-locks`; `check-ignore` runs `core.fsmonitor`; and a clean
filter runs during `status` even with every flag below. No flag stops
that. The control is not running git where someone else controls the
config. A top level the worker owns is not enough: a run's clone is the
worker's but group-writable by `ro-runs` (D-049), a `.git` file can point
(`gitdir:`) at a git dir elsewhere, a linked worktree reads the config in
its common dir, and an agent can plant a `.git` of its own in any folder
it can write inside a checked repository. So:

1. **Never under `RO_RUNS_DIR`.** No git runs for a folder at or under the
   resolved `RO_RUNS_DIR`; such a listing has `git` unset. A relative
   `RO_RUNS_DIR` is refused when the worker starts, since it would match
   no absolute path and so turn this rule off. D-049: the
   worker never runs git inside a run's clone.
2. **One `rev-parse` finds the repository.** `git rev-parse
   --show-toplevel --absolute-git-dir --git-common-dir` in the folder. It
   reads the config but runs nothing from it. It must print exactly three
   lines, else `git.unavailable`; the common dir, which may be relative, is
   resolved against the folder. "not a git repository", or "invalid
   gitfile format" (a stray or invalid `.git` file), means `git` unset, not
   an error. Any other failure, git's own "dubious ownership" included, is
   `git.unavailable`. It is the only call that discovers the repository.
3. **The checks, then pinned calls.** Run on every listing; nothing is
   cached. They are a few `stat` calls, inside the 3 s budget. One function
   does them, and tests can replace it, since a test cannot create files
   another uid owns. If any check fails, the listing is `git.unavailable`
   and no other git command runs.
   - `.git` at the top level is checked with `lstat`, because git does not
     follow a `.git` symlink for its own ownership check: the worker's uid
     must own it, whether it is a folder, a file or a symlink. No `.git` at
     the top level (a `core.worktree` pointing elsewhere) is
     `git.unavailable`.
   - The worker's uid must own the top level, the git dir and the common
     dir, as `rev-parse` resolved them (`lstat`).
   - In both the git dir and the common dir, each of `config` and
     `config.worktree` that exists, and `commondir` in the git dir, must
     be owned by the worker's uid (a link in a chain may be root's; the
     file it ends at must be the worker's). A symlink among them is walked link by
     link, as git follows the whole chain on every call: each link and its
     final target are checked (`lstat`), with the folders above each,
     which must be real folders, not links. A link's own mode is ignored
     (always 0777 on Linux); its folder decides who can replace it. At most
     40 links. A target with `..` after a name (`d/../config`) is refused,
     since cleaning it would skip the lookup of `d`. A missing file, at
     either end of a chain, passes only if its folder is writable by no one
     else, with no sticky exception: anyone can create an entry in `/tmp`.
   - **No one else can write them or any folder above them (D-050).** The
     pin is by path, so the checks only hold if no other user can rename
     anything on those paths between the checks and the pinned calls (a
     `RENAME_EXCHANGE` of `.git` with a planted git dir won that race 82
     times in 1,000 listings). For the top level, the git dir, the common
     dir and the config files, and for every folder from `/` down to each
     of them (`lstat` on each component; a symlink among the resolved
     components is `git.unavailable`):
     - the owner is the worker's uid or root (the checked paths
       themselves: the worker's uid, as above);
     - not writable by others, and not group-writable unless the group is
       the worker's **private** group;
     - except a folder **above** with the sticky bit (`/tmp`, 1777), which
       may be group- and other-writable, since no one else can rename the
       worker's entries in it. The checked paths get no sticky exception:
       a git dir others can write lets them add files git reads
       (`commondir`).
     - **ACLs:** a path with a POSIX access ACL (`system.posix_acl_access`)
       whose mask grants write (the group-write bit) counts as writable by
       others, whatever its group: with an ACL the group bits are the
       mask, and a named user may hold the write.
   - **A private group** is the worker's primary group when no other
     account in `/etc/passwd` has it as its primary group and its
     `/etc/group` line lists no member but the worker. The worker decides
     this once at start; if it cannot read either file, or the group is
     not private, group-write is refused. Ubuntu's default umask (002)
     makes `.git` 775 and `config` 664 under the user's own private group,
     so refusing every group-writable path would turn git off for every
     repository; a shared group (`users`, or `ro-runs`, which has the run
     user in it) is not private. Accounts from NSS sources other than these
     files (LDAP) are not seen; such hosts should not give the worker a
     shared primary group.
   - None of them may lie at or under `RO_RUNS_DIR`.
   - `include.path` and `includeIf` targets are not followed. An include
     is the owner's choice, written in a config only the owner can change.

   Every later call is pinned to what was checked: `git
   --git-dir=<git dir> --work-tree=<top level>` with `GIT_COMMON_DIR` set
   to the checked common dir, run in the top level, with
   the listed folder's path relative to the top level as the pathspec (and
   as the prefix of each name fed to `check-ignore`). The top level itself
   is the pathspec `.`, since an empty pathspec is an error; `check-ignore`
   echoes each name as it was fed, so its output is matched in that form.
   `GIT_COMMON_DIR` matters for a linked worktree: git re-reads the path
   written in `commondir` on every call, and a link on that path in a
   folder others can write could be swapped after the checks (a foreign
   filter ran 278 times in 1,000 listings, 26 Oct).
   Pathspecs are literal (`--literal-pathspecs`), so a folder named `*` or
   `:(exclude)x` is not read as a pattern. `check-ignore` refuses that flag
   ("pathspec magic not supported"); it matches each fed name as a path,
   not a pattern, and the `./` prefix keeps a name from being read as magic. Without the pin, git
   would discover the repository again from the folder, and a `.git`
   planted in a writable folder below the checked top level (with its own
   `filter.<name>.clean`) would be used instead.

   A filter, hook or fsmonitor defined in an accepted repository's own
   config is the owner's. A filter there runs by design; the flags in rule
   5 stop the others.
4. **Never set `safe.directory`.** Every call passes `-c safe.directory=`:
   the empty value resets any list from the owner's global or system
   config, `safe.directory=*` included. So git's own ownership check stays
   as a second layer on the one call that discovers the repository,
   `rev-parse`. Pinned calls skip that check, which is why rule 3 comes
   first.
5. **Flags on every call:** `git --no-optional-locks -c safe.directory=
   -c core.fsmonitor=false -c core.hooksPath=/dev/null`;
   `--literal-pathspecs` on every call but `check-ignore`; and
   `--ignore-submodules=all` on `status`. These are defence in depth, not
   the control: a clean filter still runs. `--no-optional-locks` also keeps
   the worker from taking `index.lock` in the owner's repository, where it
   would fail the agent's own git commands.
6. **Environment:** inherited `GIT_*` variables are dropped, so a `GIT_DIR`
   or `GIT_CONFIG_*` in the worker's environment is ignored. `LC_ALL=C`
   keeps the messages matched above in English, even when `LANGUAGE`
   names a translation.
7. **One 3 s budget per listing** covers every git call and the checks, so
   a listing stays well inside the 8 s deadline. Each command runs in its
   own process group, and the whole group is killed when its deadline
   passes, so no child of git keeps running. Each command's deadline is the
   budget's end minus its `cmd.WaitDelay`, so the kill and the wait, a
   child holding stdout open included, end within the 3 s. The budget
   bounds the git calls; a git stuck in the kernel (a hung network file
   system) can outlast it, and so can a `stat` in the checks, which cannot
   be interrupted. Those count against the 8 s deadline, and the held slot
   covers them.

**Names that are not UTF-8, or hold a control character**, are sent as the
sanitizer below leaves them, with `invalid_name` set; they keep their kind,
size and git badge, and cannot be opened. Git paths are matched as bytes before
any conversion. `ResolvePath` refuses a resolved path that is not valid
UTF-8 or holds a control character (`CODE_INVALID_NAME`).

**One sanitizer.** Every outgoing `FilesReply` passes through one function
that cleans every string field (`path`, `root`, `parent`, `repo_root`,
`branch`, names and `detail`), so no field is missed. It works in two
steps: `strings.ToValidUTF8(s, "\uFFFD")` replaces each *run* of invalid
bytes with one U+FFFD, then each control character (C0 U+0000–U+001F, DEL
U+007F, C1 U+0080–U+009F) is replaced by U+FFFD; `ToValidUTF8` alone leaves
control characters in place. "Control character" means Unicode Cc
(`unicode.IsControl`) everywhere: the control plane's `invalid_path`,
`ResolvePath`'s `CODE_INVALID_NAME` and this sanitizer use the same test. F2 tests it by walking every string field with
protoreflect. Paths in details are quoted with `%q`. Each part carries its
index in `part`, from 0.

**Reading** (`ReadFile`):

- The opened handle must be a regular file ("Opening" above), else
  `CODE_NOT_A_FILE`.
- A sensitive name (§4.4) without `allow_sensitive` is `CODE_SENSITIVE`.
- The first 8 KiB are checked for a NUL byte. If there is one, the reply
  has `binary` set and no data.
- At most `MaxPreviewBytes` = 512 KiB are sent, `truncated` set if the file
  is larger; `sha256` covers the bytes sent.

**Limits and queues.** The worker's files service has 4 slots, shared by
all its connections and kept across reconnects; a request when all are
taken is refused with `CODE_BUSY`. Each request has an 8 s deadline on the
worker, shorter than the control plane's 10 s so that its answer arrives
first: at the deadline it is answered `CODE_FAILED` "timed out". Its slot
stays taken until the operation really returns, so a read blocked on a hung
network file system keeps counting, and no reconnect frees it: at most 4
such operations exist per worker process, never more. A request is refused
with `CODE_STUCK` if and only if all 4 slots are held and every holder,
listing or read, is past its 8 s deadline; otherwise, when all are taken,
with `CODE_BUSY`. This is decided at admission, under the slot lock, from
each slot's start time: a holder is past its deadline when the time is
after its start + 8 s. So `CODE_STUCK` never lags the "timed out" reply. With
`CODE_STUCK`, browsing on this worker stops until an operation returns,
when it resumes on its own, or the worker restarts; the browser says so.
The late result is dropped. A reply goes only on the connection its request
came on: a result that finishes after that connection closed is dropped,
never sent on a newer connection. Replies go on the data
queue, so heartbeats and announces keep their priority; a maximum-size
preview is about eleven frames. Each part is built to stay within
`MaxFilesPartBytes`, and the worker fills each part before it starts the
next: the control plane's part caps (§4.3) rely on it. When a connection closes, replies still queued for it
are dropped; the operations behind them keep their slots until they return.

### 4.3 Control plane

- **Relay.** A `files` service keeps calls in memory: a request id, a channel
  for the replies, and a 10 s deadline. The gateway routes `files_reply`
  frames to it by connection and request id: a reply from another
  connection than the one the call was sent on is dropped. It joins the
  parts until `last` and answers the HTTP request. Everything a call keeps
  is counted, so a worker cannot hold memory with parts that carry little:
  - a listing: at most 4 MiB, the sum of each whole `FilesReply`'s
    `proto.Size` (at least 1 each; 2,000 names of 255 bytes, each byte
    turned into a 3-byte U+FFFD, stay well inside it), at most `MaxEntries`
    = 2,000 entries across its parts (an empty entry is 2 bytes on the wire
    but about 100 in memory), and at most 172 parts;
  - a file: at most 512 KiB of file bytes, its parts' `proto.Size` at most
    512 KiB plus one part, and at most 23 parts (a full preview takes
    about 11).

  The part caps are cap / (`MaxFilesPartBytes`/2) + 2: since the worker
  fills each part, every part but the first and last carries more than half
  a part of what the cap counts. Past any cap the call fails with 502
  `worker_error`. A reply whose `part` is not the
  next index fails the call with 502 `worker_error` (an error reply is
  accepted at any index). For a file it checks `sha256` against the joined
  bytes; a mismatch is 502 `worker_error`. An error code it does not know
  (`CODE_UNSPECIFIED`, or one from a newer worker) is 502 `worker_error`. A
  reply for an unknown or finished call is dropped.
- **Paths.** A requested path must be absolute or start with `~/`, hold no
  control character, and be valid UTF-8; anything else is 422
  `invalid_path`, and nothing is sent.
- **Per worker**, at most 4 calls in flight (409 `busy` beyond that), and
  calls are only sent on the worker's live connection. Calls end with the
  connection.
- **Unencodable frames.** Both writers, the gateway's and the worker's, drop
  and log a frame that cannot be encoded instead of closing the connection
  (done in #99), so one bad string can never cut the terminals.
- Nothing about a call is written to the database or the ledger.

### 4.4 Sensitive names

Files named `.env`, `.env.*`, `*.pem`, `*.key`, `*.p12`, `*.pfx`, `id_rsa*`,
`id_ecdsa*`, `id_ed25519*`, `.netrc`, `.npmrc`, `.pypirc`,
`.git-credentials`, `credentials`, `credentials.json` and `hosts.yml` are
marked `sensitive`. The browser asks before showing one:

> This file may hold passwords or keys. Show it anyway?

This guards against showing a secret by accident, for example while
sharing a screen. It is not protection: the agent and the terminal can read
the same file. The list lives in `internal/worker/files`, and the docs say
so.

### 4.5 API

| Route | Answers |
|---|---|
| `GET /api/v1/workers/{id}/files?path=` | 200 `DirectoryListing`: `path`, `root`, `parent` (null at the root), `git` (or null), `entries`, `truncated`. An empty `path` lists the projects root |
| `GET /api/v1/workers/{id}/files/content?path=&allow_sensitive=` | 200 `FileContent`: `path`, `size`, `binary`, `truncated`, `sha256`, and `text` (UTF-8 with invalid sequences replaced; absent when binary) |

Each entry in JSON: `name`, `path` (absolute, for the next request), `kind`
(`directory` / `file` / `symlink` / `other`), `size`, `modified_at`, `git`
(`modified` / `added` / `untracked` / `renamed` / `conflicted` / null),
`ignored`, `sensitive`, `outside_root`, `changed_inside`, `invalid_name`.
`path` is null for an entry with `invalid_name`.

Errors are problem details with a `code` member, as in D-035 §4.8:

| Status | `code` | When |
|---|---|---|
| 404 | `not_found` | Unknown or another account's worker; a missing path |
| 409 | `worker_offline` | No live connection |
| 409 | `not_supported` | The hello lacked `file_browser` (update the worker) |
| 409 | `busy` | Four calls in flight for this worker, or the worker's 4 slots are taken (`CODE_BUSY`) |
| 409 | `confirm_sensitive` | A sensitive name without `allow_sensitive=1` |
| 422 | `invalid_path` | Neither absolute nor `~/`, a control character, or not valid UTF-8; refused before sending |
| 422 | `outside_root` | Outside the projects root and the workspace; a symlink loop; a symlink swapped in after the path was resolved |
| 422 | `not_a_directory` / `not_a_file` | The wrong kind for the route |
| 422 | `invalid_name` | The path resolves to a name that is not valid UTF-8 or holds a control character |
| 403 | `permission_denied` | The worker's user cannot read it |
| 502 | `worker_error` | A malformed or oversized answer (more than 4 MiB of listing or 512 KiB of file, the wrong kind of part, a gap in `part`, a `sha256` mismatch), the worker's `CODE_FAILED` (its 8 s "timed out" included), or an error code the control plane does not know |
| 503 | `files_stuck` | The worker's `CODE_STUCK`: its 4 file slots are held by operations blocked in the file system; browsing returns when they end or the worker restarts |
| 504 | `worker_timeout` | No complete answer within 10 s |

OpenAPI and `@ro/api-client` are regenerated (`task generate`).
`GET /api/v1/workers/{id}` gains `file_browser: true | false | null` (null
when offline) so the UI knows before asking.

### 4.6 Browser

**The Explorer panel**, on the left of the workspace:

- Width `clamp(220px, 18vw, 320px)`. It collapses, and the choice is kept,
  as the rail's sections are (`usePersistedToggle`). Focus mode hides it.
  Below 1024 px a **Files** button in the workspace header opens it as a
  full-height drawer.
- **Root:** the active tab's folder (the session's `workspace_dir`). A path
  bar above the tree goes up one level at a time, as far as the projects
  root ("All projects").
- **Tree:** folders load when opened; results are kept for the page;
  `role="tree"` with arrow keys, Enter and Space. The header shows the
  repository's branch, and ahead/behind when it has an upstream.
- **Badges:** M (modified), A (added), U (untracked), R (renamed), ! (conflicted).
  Folders holding changes get a dot. Ignored entries are dimmed. A
  `symlink` entry (target missing, looping, or outside the root and the
  workspace) is shown with a link icon and cannot be opened. A name with
  `invalid_name` is shown as sent (with �),
  dimmed, with the tooltip "This name has characters that cannot be shown,
  so it cannot be opened here".
  A truncated folder ends with "Showing the first 2,000 entries".
  Every name and path is shown isolated (`<bdi>`, or `unicode-bidi:
  isolate`): in the tree, the path bar, the preview header and error
  details. So a right-to-left override in a name (`invoice\u202Etxt.exe`)
  cannot reorder the text around it. The sanitizer keeps such characters; they are not Cc.
- **Refresh:** a button; when the window regains focus; and when the active
  tab's agent goes from working to idle (its activity status), which is when
  files have usually just changed. No polling.
- **Folder menu:** "Start agent here" (P8's dialog with the folder chosen;
  disabled with the reason when a live agent's folder overlaps it) and "Copy
  path".

**The preview**, opened by clicking a file: a panel over the terminal (the
terminal stays mounted and connected), closed with Esc or its close button.

- Read-only text with line numbers and syntax colouring. The highlighter is
  loaded only when a preview opens, so it costs the first page load nothing.
- The path, size and modified time; "Copy path" and "Copy contents".
- "Truncated at 512 KiB", "Binary file, not shown" and sensitive-name
  confirmation states.

**States:** "Update this worker to browse files" (`not_supported`), offline,
busy (retry once after 1 s, then say so), timeout, worker error, permission
denied, and stuck (`files_stuck`): "Reading files on this worker is stuck,
probably on a network folder. Browsing resumes on its own if those reads
finish; otherwise restart the worker."

### 4.7 Failure cases

| Case | Result |
|---|---|
| The folder vanished since it was listed | 404 `not_found`; the tree drops it on refresh |
| A huge folder (`node_modules`) | First 2,000 entries, sorted, "more not shown" |
| A huge repository, slow `git status` | Listing without badges after 3 s, `git.unavailable` |
| A maximum-size preview while an agent prints a lot | Heartbeats keep flowing (control queue first); terminal output and preview share the data queue |
| The worker disconnects mid-reply | 409 `worker_offline` if the control plane had not accepted the first part (one still in flight when a newer connection retires the old one is dropped, so also 409), else 504 |
| A symlink loop | `EvalSymlinks` fails; the entry is shown as `KIND_SYMLINK`, not followed; opening it is 422 `outside_root` |
| A repository whose config another user controls (a run's clone, a `gitdir:` or worktree pointing at a not-owned git dir, or one group-writable by another group) | Listing without badges, `git.unavailable`; no git runs after `rev-parse` |
| An agent plants `D/.git`, with its own clean filter, in a writable folder `D` inside a checked repository | Not used: `status` and `check-ignore` are pinned to the checked git dir and top level; the filter never runs |
| `safe.directory=*` in the owner's global config | Reset by `-c safe.directory=`; git's own ownership check still applies to `rev-parse` |
| A name that is not UTF-8 (`caf\xe9\xe8`) or holds a tab (`a\tb`) | Listed as `caf�` (one U+FFFD per run of invalid bytes) or `a�b` with `invalid_name`; opening a path that resolves to it is 422 `invalid_name`; the frame never fails |
| `?path=` with bytes that are not UTF-8 (`%FF`) | 422 `invalid_path`; nothing reaches the worker |
| A read blocked on a hung network file system | The worker answers `CODE_FAILED` "timed out" at its 8 s deadline (502 `worker_error`); the slot stays taken until the read returns, across reconnects. Once all 4 slots are held so, requests get 503 `files_stuck`, and the browser says browsing resumes if the reads finish, else restart the worker; the late result is dropped |
| A part lost on the way (a frame dropped as unencodable) | If a later part arrives, its index shows the gap: 502 `worker_error` at once. If the lost part was the last, nothing follows: 504 `worker_timeout` at 10 s. Never a listing with entries missing |
| Worker on v0.3.0 | 409 `not_supported`; the panel says to update |

## 5. Out of scope for v1

- Writing: edit, create, rename, delete, upload, and drag and drop.
- Download, and previews of images or PDFs.
- Search across files, and fuzzy "go to file".
- Live updates from a file watcher.
- Rows for deleted files (their folder shows the dot) and diffs: the diff
  view belongs to supervised runs (A10) and the later workspace view.
- Inserting a path into the terminal; "Copy path" covers it, and nothing
  types into an agent.
- The Home agent showing the owner a file (D-046, later).

## 6. Tasks

One PR each, in this order:

- [x] F1 Protocol: the messages and fields in §4.1, the `file_browser`
      feature; `task generate`; `buf breaking` clean.
- [x] F2 Worker: `internal/worker/files` (listing, git badges, reading, caps,
      sensitive names, symlinks) and `Roots.ResolvePath`; routed from the
      connection, each reply only on its request's connection; 4 slots per
      worker process kept across reconnects, `CODE_BUSY` versus
      `CODE_STUCK` decided at admission from each slot's start time, the 8 s
      deadline; opening with `O_NOFOLLOW` and `fstat`, `ELOOP`, `ENOTDIR`
      and "too many links" on a symlink as `CODE_OUTSIDE_ROOT`; running git
      safely (§4.2: no git under `RO_RUNS_DIR`, one `rev-parse`, the
      replaceable ownership check on every listing, pinned calls, the flags
      with `-c safe.directory=`, the environment, one 3 s budget with
      process groups); the
      two-step sanitizer; `part` indexes; the hello lists the feature.
      Tests, under race:
      - Temp trees with symlinks (inside, outside, loop), a temp git
        repository with every git state, a folder outside any repository, a
        truncated folder, a binary and an oversized file.
      - A FIFO, and a symlink swapped in after resolving (a file and a
        folder): refused, never blocking; the swapped symlink and a loop
        are `CODE_OUTSIDE_ROOT`.
      - In an accepted repository, a hostile `core.fsmonitor` and a
        `post-index-change` hook, each writing a marker file: no marker
        after a listing (the flags stop them). A filter defined in an
        accepted repository's own config runs by design, so it is not
        tested there.
      - A `filter.<name>.clean` selected by `.gitattributes`, writing a
        marker file, in a rejected repository: no marker. Rejected means a
        `config` group-writable by a group that is not private, a not-owned git dir (through the
        replaceable check), or a `D/.git` planted inside a checked
        repository, which the pinned calls do not use.
      - A git dir, `config` or `config.worktree` not owned by the worker,
        or group-writable by a group that is not private, and a `.git` symlink not owned by the worker:
        `git.unavailable`, and no git command after `rev-parse`.
      - A `.git` file whose `gitdir:` points at a not-owned git dir, and a
        linked worktree whose common dir is not owned: `git.unavailable`.
      - `rev-parse` output that is not exactly three lines, and git's
        "dubious ownership": `git.unavailable`.
      - `safe.directory=*` in a global config does not let a not-owned
        repository through.
      - A folder under `RO_RUNS_DIR`: `git` unset, and no git runs.
      - `GIT_DIR` set in the worker's environment: ignored.
      - `LANGUAGE` set to a translation: messages still matched, through
        `LC_ALL=C`.
      - A stray `.git` file that is not a valid gitfile: `git` unset.
      - A folder named `*`, and one named `:(exclude)x`: badges and
        `changed_inside` cover only that folder (literal pathspecs). The top
        level lists with the pathspec `.`.
      - No `.git` at the top level (`core.worktree` pointing elsewhere):
        `git.unavailable`.
      - A folder above, the top level, a git dir or `config` with an
        access ACL whose mask grants write: `git.unavailable`, even when
        its group is private.
      - A `config` or `commondir` symlink whose middle link lies in a
        folder others can write: `git.unavailable`. A sticky checked path
        (a git dir with mode 1777): `git.unavailable`. A top level or git
        dir owned by root: `git.unavailable` (root is trusted only for the
        folders above).
      - The swap race itself needs a second uid, which CI does not have:
        it is covered by these rules' unit tests and was run by hand
        (26 Oct: `renameat2` loops as `nobody`, 1,000 listings a case).
      - A git dir or `config` group-writable by the worker's private
        group: accepted. Group-writable by a shared group (another account
        has it as primary, or `/etc/group` lists another member), or a top
        level, a folder above it, or a folder above the git dir writable by
        others: `git.unavailable`. A world-writable sticky folder above
        (`/tmp`) is accepted.
      - A git child that holds stdout open: cut off, and the listing
        answered, within the 3 s budget.
      - Blocked operations: busy, stuck, recovery; after a reconnect, a late
        result is never sent on the new connection.
- [x] F3 Control plane and API: the relay, joining parts with caps,
      deadlines, the per-worker limit, gateway routing, the welcome lists the
      feature, the two routes, `file_browser` on `Worker`, OpenAPI,
      `@ro/api-client`. Handler tests: ownership (404), offline, not
      supported, busy, timeout, a `part` gap, a `sha256` mismatch, 503
      `files_stuck`, an unknown code, each worker error, and a reply from
      another connection than the call's is dropped.
- [x] F4 End-to-end (`go/internal/e2e`): list, open a folder, read a file
      through a real worker; a 512 KiB preview while heartbeats keep flowing;
      a disconnect mid-reply.
- [x] F5 Browser: the Explorer panel, preview, badges, folder menu, the
      drawer below 1024 px and the states in §4.6. Playwright with a mocked
      API, including 390 px with no horizontal scroll and the sensitive-name
      confirmation.
- [x] F6 Docs: `docs/install.md` "Browsing files", including what the
      sensitive-name check does not do.

Ships with the next worker release and control-plane deploy; workers on
older versions see "Update this worker to browse files".
