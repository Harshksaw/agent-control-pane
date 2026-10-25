# File browser in the workspace — Design

Date: 2026-10-24. Decision: D-047. Backend and UI by Claude Code (D-037).
Status: proposal; the owner chose read-only for v1 on 24 Oct.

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
  string path = 1;             // absolute or "~/..."; empty: the projects root
}

message ReadFile {
  string path = 1;             // absolute or "~/..."
  bool allow_sensitive = 2;    // the owner confirmed a sensitive name (§4.4)
}

// One request gets one or more replies with its request_id. A listing or a
// file larger than one frame is split; the last part has last = true.
message FilesReply {
  string request_id = 1;
  bool last = 2;
  oneof body {
    DirectoryListing listing = 3;
    FileContent content = 4;
    FilesError error = 5;
  }
}

message DirectoryListing {
  string path = 1;             // resolved
  repeated Entry entries = 2;  // this part's entries, in order
  bool truncated = 3;          // more than MaxEntries; set on the last part
  GitInfo git = 4;             // set on the first part when inside a repository
  string root = 5;             // the projects root, resolved; on the first part
  string parent = 6;           // the folder above, inside the root or workspace; empty at the top

  message Entry {
    string name = 1;
    Kind kind = 2;
    uint64 size = 3;           // files only
    int64 modified_unix_ms = 4;
    GitState git = 5;
    bool ignored = 6;          // matched by .gitignore
    bool sensitive = 7;        // §4.4
    bool outside_root = 8;     // a symlink whose target is outside the root
    bool changed_inside = 9;   // a folder holding changed paths
    bool invalid_name = 10;    // the name is not UTF-8: shown with U+FFFD, not openable
  }
  enum Kind {
    KIND_UNSPECIFIED = 0;
    KIND_DIRECTORY = 1;
    KIND_FILE = 2;
    KIND_SYMLINK = 3;          // target missing or outside the root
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
  bool unavailable = 6;        // git failed or timed out; no badges
}

message FileContent {
  string path = 1;             // resolved
  uint64 size = 2;             // the file's size on disk
  bytes data = 3;              // this part's bytes
  bool binary = 4;             // a NUL in the first 8 KiB: no data is sent
  bool truncated = 5;          // larger than MaxPreviewBytes
  string sha256 = 6;           // of all bytes sent; on the last part
}

message FilesError {
  Code code = 1;
  string detail = 2;
  enum Code {
    CODE_UNSPECIFIED = 0;
    CODE_NOT_FOUND = 1;
    CODE_OUTSIDE_ROOT = 2;
    CODE_NOT_A_DIRECTORY = 3;
    CODE_NOT_A_FILE = 4;
    CODE_PERMISSION_DENIED = 5;  // the worker's user cannot read it
    CODE_SENSITIVE = 6;          // a sensitive name without allow_sensitive
    CODE_BUSY = 7;               // too many requests in flight
    CODE_FAILED = 8;
    CODE_INVALID_NAME = 9;       // the path resolves to a name that is not UTF-8
  }
}
```

Parts are sized to stay under 48 KiB of payload each, so a frame never
reaches `MaxFrameBytes`.

**Every string is UTF-8**, as protobuf requires; Go's `proto.Marshal` fails
on one that is not, which would fail the whole frame and end the
connection. A Linux file name may be any bytes, so the worker sends such a
name with each invalid byte replaced by U+FFFD and `invalid_name` set, and
refuses a path that resolves to one with `CODE_INVALID_NAME`. Branch names
and error details are made valid the same way. (The same flaw in
`ProjectsReport` is fixed by #99.)

### 4.2 The worker

A new package, `internal/worker/files`. (`internal/worker/filesystem` is the
stub for confining supervised executions, a different job.)

**Paths.** `projects.Roots` gains `ResolvePath(path)`, which is `Resolve`
without the directory requirement: expand `~/`, require an absolute path,
`filepath.Clean`, `EvalSymlinks`, then require it inside the resolved root or
workspace. A missing path is `CODE_NOT_FOUND`.

**Listing** (`ListDirectory`):

- `os.ReadDir` on the resolved folder; `Lstat` each entry. A symlink is
  resolved: if its target is inside the root it is shown as what it points
  to; otherwise as `KIND_SYMLINK` with `outside_root`, and it cannot be
  opened.
- `.git` is never listed. Other dot-files are listed (`.env`, `.github`).
- Folders first, then files; names compared case-insensitively.
- At most `MaxEntries` = 2,000 entries, cut after sorting, `truncated` set.
- **Git.** If the folder is inside a repository (`git rev-parse
  --show-toplevel`, cached per folder for 60 s):
  - `git status --porcelain=v2 -z --branch --untracked-files=all -- <folder>`
    gives the branch, ahead and behind, and each changed path. An entry gets
    the state of its own path; a folder gets `changed_inside` when any changed
    path, deletions included, lies under it.
  - `git check-ignore --stdin -z`, fed only the listed names, sets
    `ignored`.
  - Each git command has a 3 s timeout. On failure or timeout the listing is
    sent without badges and `git.unavailable` is set.
- Git output is repository data from the `git` program, not agent terminal
  output, so the parsing rule holds (as in the dashboard spec §9).

**Names that are not UTF-8** get U+FFFD for each invalid byte and
`invalid_name`; they keep their kind, size and git badge, and cannot be
opened. `ResolvePath` refuses a resolved path that is not valid UTF-8
(`CODE_INVALID_NAME`), and every error detail is made valid UTF-8.

**Reading** (`ReadFile`):

- The resolved path must be a regular file, else `CODE_NOT_A_FILE`.
- A sensitive name (§4.4) without `allow_sensitive` is `CODE_SENSITIVE`.
- The first 8 KiB are checked for a NUL byte. If there is one, the reply
  has `binary` set and no data.
- At most `MaxPreviewBytes` = 512 KiB are sent, `truncated` set if the file
  is larger; `sha256` covers the bytes sent.

**Limits and queues.** At most 4 file requests run at a time per
connection; more are refused with `CODE_BUSY`. Replies go on the data queue,
so heartbeats and announces keep their priority; a maximum-size preview is
about eleven frames. Requests are dropped when the connection closes.

### 4.3 Control plane

- **Relay.** A `files` service keeps calls in memory: a request id, a channel
  for the replies, and a 10 s deadline. The gateway routes `files_reply`
  frames to it by request id. It joins the parts until `last`, refusing more
  than 1 MiB for a listing or 512 KiB of file bytes, and
  answers the HTTP request. A reply for an unknown or finished call is
  dropped.
- **Per worker**, at most 4 calls in flight (409 `busy` beyond that), and
  calls are only sent on the worker's live connection. Calls end with the
  connection.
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
| 409 | `busy` | Four calls in flight for this worker |
| 409 | `confirm_sensitive` | A sensitive name without `allow_sensitive=1` |
| 422 | `invalid_path` | Neither absolute nor `~/` |
| 422 | `outside_root` | Outside the projects root and the workspace |
| 422 | `not_a_directory` / `not_a_file` | The wrong kind for the route |
| 422 | `invalid_name` | The path resolves to a name that is not valid UTF-8 |
| 403 | `permission_denied` | The worker's user cannot read it |
| 502 | `worker_error` | A malformed or oversized answer (more than 1 MiB of listing or 512 KiB of file, the wrong kind of part, a checksum mismatch), or the worker's `CODE_FAILED` |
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
  repository's branch and ahead/behind.
- **Badges:** M (modified), A (added), U (untracked), R (renamed), ! (conflicted).
  Folders holding changes get a dot. Ignored entries are dimmed. A
  symlink outside the root is shown with a link icon and cannot be opened.
  A name that is not UTF-8 is shown as sent (with �), dimmed, with the
  tooltip "This name is not valid UTF-8 and cannot be opened here".
  A truncated folder ends with "Showing the first 2,000 entries".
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
busy (retry once after 1 s, then say so), timeout, permission denied.

### 4.7 Failure cases

| Case | Result |
|---|---|
| The folder vanished since it was listed | 404 `not_found`; the tree drops it on refresh |
| A huge folder (`node_modules`) | First 2,000 entries, sorted, "more not shown" |
| A huge repository, slow `git status` | Listing without badges after 3 s, `git.unavailable` |
| A maximum-size preview while an agent prints a lot | Heartbeats keep flowing (control queue first); terminal output and preview share the data queue |
| The worker disconnects mid-reply | 409 `worker_offline` if before the first part, else 504 |
| A symlink loop | `EvalSymlinks` fails; the entry is shown as `KIND_SYMLINK`, not followed |
| A name that is not UTF-8 (`caf\xe9`) | Listed as `caf�` with `invalid_name`; opening a path that resolves to it is 422 `invalid_name`; the frame never fails |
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
- [ ] F2 Worker: `internal/worker/files` (listing, git badges, reading, caps,
      sensitive names, symlinks) and `Roots.ResolvePath`; routed from the
      connection; four in flight; the hello lists the feature. Tests on temp
      trees with symlinks (inside, outside, loop), a temp git repository with
      every git state, a truncated folder, a binary and an oversized file,
      under race.
- [x] F3 Control plane and API: the relay, joining parts with caps,
      deadlines, the per-worker limit, gateway routing, the welcome lists the
      feature, the two routes, `file_browser` on `Worker`, OpenAPI,
      `@ro/api-client`. Handler tests: ownership (404), offline, not
      supported, busy, timeout, each worker error.
- [ ] F4 End-to-end (`go/internal/e2e`): list, open a folder, read a file
      through a real worker; a 512 KiB preview while heartbeats keep flowing;
      a disconnect mid-reply.
- [ ] F5 Browser: the Explorer panel, preview, badges, folder menu, the
      drawer below 1024 px and the states in §4.6. Playwright with a mocked
      API, including 390 px with no horizontal scroll and the sensitive-name
      confirmation.
- [ ] F6 Docs: `docs/install.md` "Browsing files", including what the
      sensitive-name check does not do.

Ships with the next worker release and control-plane deploy; workers on
older versions see "Update this worker to browse files".
