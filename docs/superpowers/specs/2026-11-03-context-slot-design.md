# Context slot: give an agent a file from the browser — Design

Date: 2026-11-03. Decision: D-069, amending D-047, which ruled out uploads for
v1. Backend and UI by Claude Code (D-037).
Status: approved by the owner on 3 Nov with the recommended choices (§8).

## 1. Goal

The owner has a PDF, a screenshot or a log on the computer in front of them,
and an agent running on a worker somewhere else. Today they must `scp` it across
and type the path.

1. **Add a file** to the project from the workspace: a button, drag and drop,
   or paste.
2. **See what the project has been given,** beside the terminal.
3. **Point an agent at it** with one click, then finish the prompt themselves.
4. **Remove it** when it is no longer wanted.

**Which fear this kills.** Honestly, none of the four in `docs/product.md`: it
is a convenience, and by that rule a plugin. It gets built because the owner
wants it. The rule is why it stays small: one folder, no entity, no processing.
A list of what agents were given helps a little with "I will come back and not
know what happened", and that is all it claims.

## 2. The idea

Each project folder on a worker gets one hidden folder, `.ro-context/`, holding
files the owner added. It is a normal folder on the worker's disk:

```text
~/projects/my-app/
├── src/
└── .ro-context/
    ├── .gitignore      contains "*", so git ignores the folder and itself
    ├── spec.pdf
    └── screenshot-2.png
```

- **Every agent in that folder can read it,** Claude Code, Codex or OpenCode,
  with no agent-specific code and nothing new in the data model.
- **It stays after the agent ends,** so the next agent in that folder can read
  it too.
- **The repository does not change.** The `.gitignore` lives inside the slot, so
  `git status` stays clean and `git add -A` skips it. Nothing edits the project's
  own `.gitignore`, and the worker runs no git for this.
- **It is inside the project on purpose.** Agents commonly ask permission to
  read outside their folder; a path inside it does not stop the work.

### Options considered

| Option | For | Against |
|---|---|---|
| **A. A folder in each project (chosen)** | No table, no storage; follows "relayed, never stored"; every agent can read it | One project at a time; another worker needs its own copy |
| B. One inbox per worker (`~/.ro-context/`) | Shared across projects | Outside the project, so agents ask permission; files pile up with no owner |
| C. A library on the control plane | Reaches every worker; survives losing a machine | New tables, blob storage, backups and retention; the first file contents the control plane would keep, which the file browser and the diff design refuse; the biggest change by far |

C can be added later on top of A, by copying from the library into a slot.

## 3. Rules this design keeps

- File names and contents are relayed by the control plane and **never stored**
  and never logged. Logs carry request ids and error codes only.
- **No new table.** A slot is a folder, not an entity. `state-model.md` gains a
  short note saying so.
- **Nothing reads the contents.** No text extraction, OCR, embeddings or
  summaries. The context engine (a stub today) is not involved. The agent reads
  the file itself.
- Nothing parses terminal output.
- Additive protobuf only. A worker or control plane without the feature behaves
  exactly as today.
- Owner-only, like every worker route: another account gets 404.
- **The slot is no security boundary.** The agent runs as the worker's user and
  can change or delete anything in it. An agent can also write there, and a file
  there is not proof that the owner added it. The docs say so.

## 4. Design

### 4.1 What had to be checked first

These are in the code today, and they shape the design:

| Fact | Where | Consequence |
|---|---|---|
| Production nginx caps bodies at 1 MiB | `infra/deploy/nginx/ro.conf:42` | Uploads need their own location (§4.5) |
| Frames are at most 64 KiB; a larger one closes the connection | `workerws.MaxFrameBytes` | The file goes in chunks |
| Control plane to worker is one queue of 256 messages, shared with terminal input. `enqueue` never blocks and refuses when full | `gateway/registry.go` | A window, or an upload would crowd out keystrokes (§4.2) |
| The file browser's 4 slots have an 8 s deadline | `worker/files` | Uploads get their own service, not those slots |
| The worker's read loop must not block on one message | `connection.go` | Writing to disk happens off the read loop |
| The HTTP server has no read timeout, only `ReadHeaderTimeout` | `app/app.go:185` | The route sets its own deadlines (§4.4) |

### 4.2 Protocol (additive, `orchestrator.worker.v1`)

Feature string: `context_slot`, in the hello's and the welcome's features. The
next free fields are shown; check them again when building, since #161 is open.

```proto
// ControlPlaneMessage
ContextRequest context_request = 20;

// WorkerMessage
ContextReply context_reply = 21;

message ContextRequest {
  string request_id = 1;
  oneof kind {
    ContextBegin begin = 2;
    ContextChunk chunk = 3;
    ContextCommit commit = 4;
    ContextAbort abort = 5;
    ContextRemove remove = 6;
  }
}

message ContextBegin {
  string directory = 1;        // the project folder: absolute or "~/..."
  string name = 2;             // as the browser sent it; the worker cleans it
  uint64 size = 3;             // from Content-Length
  bool allow_sensitive = 4;    // the owner confirmed a sensitive name
}

message ContextChunk {
  uint32 index = 1;            // from 0; a gap fails the upload
  bytes data = 2;              // at most 32 KiB
}

message ContextCommit {
  string sha256 = 1;           // of all bytes, computed by the control plane
}

message ContextAbort {}

message ContextRemove {
  string directory = 1;
  string name = 2;             // a name in the slot, not a path; never .gitignore
}

message ContextReply {
  string request_id = 1;
  oneof body {
    ContextReady ready = 2;      // begin accepted; send chunks
    ContextAck ack = 3;          // chunks written
    ContextStored stored = 4;    // committed
    ContextRemoved removed = 5;
    ContextError error = 6;      // final; the partial file is gone
  }
}

message ContextReady {}

message ContextAck {
  uint32 next_index = 1;       // every chunk below this is written
}

message ContextStored {
  string path = 1;             // absolute, resolved
  string name = 2;             // the name it was stored under
  uint64 size = 3;
  string sha256 = 4;
}

message ContextRemoved {}

message ContextError {
  Code code = 1;
  string detail = 2;           // may name files: relayed, never logged
  enum Code {
    CODE_UNSPECIFIED = 0;
    CODE_NOT_FOUND = 1;        // no such folder, or no such file on remove
    CODE_OUTSIDE_ROOT = 2;     // outside the roots, under RO_RUNS_DIR, or a symlinked slot
    CODE_NOT_A_DIRECTORY = 3;
    CODE_PERMISSION_DENIED = 4;
    CODE_SENSITIVE = 5;
    CODE_INVALID_NAME = 6;     // nothing left after cleaning
    CODE_TOO_LARGE = 7;
    CODE_SLOT_FULL = 8;
    CODE_NO_SPACE = 9;
    CODE_BUSY = 10;
    CODE_HASH_MISMATCH = 11;
    CODE_FAILED = 12;
  }
}
```

**The window.** The control plane has at most 4 chunks unacknowledged, 128 KiB
in total. So an upload holds at most 4 of the queue's 256 places, and a keystroke
waits behind at most 128 KiB. That also bounds the worker's buffer. Speed is about
128 KiB per round trip: a 50 MiB file at 100 ms takes around 40 s. A fifth
chunk from the control plane fails the upload.

A chunk refused by a full queue is retried for up to 5 s, then the upload fails
with 409 `busy`. Terminal input is unchanged.

### 4.3 The worker

A new package, `internal/worker/contextslot`, with its own service, routed from
the connection like `files`. One upload at a time per worker; another is
`CODE_BUSY`. A reply goes only on the connection its request came on, and a
connection that closes aborts its upload. A chunk, commit or abort for an unknown
`request_id` is ignored.

**Replies go on the worker's control queue** (`controlFrame` in `connection.go`),
not the shared `out` queue, which refuses when an agent is printing a lot. Otherwise
a lost `ready` or `ack` stalls the upload, and a lost `stored` tells the browser it
failed when the file is on disk. An upload sends only a few small replies. A
reply's `detail` is fixed text with a bounded name, as the file browser's is.

**Where it may write.** Only `<folder>/.ro-context/`, a path the worker builds
itself:

- `Roots.ResolvePath(directory)` must resolve to a folder inside the projects
  root or the workspace, and not at or under `RO_RUNS_DIR` (a run's clone
  belongs to the run; D-049), `RO_EXECUTIONS_DIR` or the worker's state
  directory, nor inside `.git` or a slot.
- The folder is opened with `os.OpenRoot`, and everything below goes through
  that handle, so nothing can walk out of the project.
- `.ro-context` is created `0700` if missing. If it exists and `Lstat` says it is
  not a real folder (an agent may plant a symlink), the request is
  `CODE_OUTSIDE_ROOT`.
- Its `.gitignore`, holding `*`, is written if missing.

**Cleaning the name.** The browser's name is never trusted:

- Keep the base name only, so `../../x` becomes `x`.
- Keep Unicode letters, digits and their combining marks (Hindi needs them, and
  they run no command), plus `.`, `_`, `-` and space. Anything else
  becomes `_`. So `$(rm -rf ~).pdf` and a right-to-left override both come out
  harmless, which matters because the name gets pasted into a terminal.
- Trim leading dots and spaces, so a name cannot hide, or become `.gitignore`,
  and cap it at 200 bytes, keeping the extension. Nothing left is
  `CODE_INVALID_NAME`.
- A name on the file browser's sensitive list (`.env`, `*.pem`, `id_rsa*`...),
  checked before trimming, is `CODE_SENSITIVE` without `allow_sensitive`.

**Writing.**

1. On begin, check the caps and free space, then create
   `.upload-<random>.part` with a name the worker generates (the request id
   never becomes a file name), `O_CREAT|O_EXCL`, `0600`. Reply `ready`.
2. Chunks go through a bounded channel to one goroutine that writes them and
   hashes them. A byte count past `size` fails the upload.
3. On commit, check the size and hash, `fsync`, then link the part file to its
   final name. **A file is never overwritten:** `spec.pdf` exists, so this one
   is `spec-2.pdf`. An agent may already have read the first one.
4. On abort, any error, a closed connection, or 60 s without a chunk: delete the
   part file. Part files older than an hour are swept on the next upload to that
   slot, which covers a worker killed mid-upload.

**Caps** (first guesses, not measured; constants, and said so in the docs):

| Cap | Value | Past it |
|---|---|---|
| One file | 50 MiB | `CODE_TOO_LARGE` |
| One slot | 200 MiB and 100 files | `CODE_SLOT_FULL` |
| Free disk left after the upload | 1 GiB | `CODE_NO_SPACE`; agents share this disk |

An `ENOSPC` while writing is also `CODE_NO_SPACE`.

### 4.4 Control plane and API

| Route | Answers |
|---|---|
| `POST /api/v1/workers/{id}/context?directory=&name=&allow_sensitive=` | The raw file as the body (not multipart, so it streams). 201: `path`, `relative_path` (`.ro-context/spec.pdf`), `name`, `size`, `sha256` |
| `DELETE /api/v1/workers/{id}/context?directory=&name=` | 204 |
| `GET /api/v1/workers/{id}/files?path=<folder>/.ro-context` | **The existing route** is the list. The browser treats 404 as an empty slot and hides `.gitignore` and `*.part` |

`GET /api/v1/workers/{id}` gains `context_slot: true | false | null`. OpenAPI and
`@ro/api-client` are regenerated.

**Streaming.** Authentication, ownership, the origin check and the feature check
come **before** any of the body is read. `Content-Length` is required and at most
50 MiB (else 411 or 413). The body is read through `http.MaxBytesReader` into
32 KiB chunks and is never held whole, never written to the control plane's disk.

**Before anything is sent:** `directory` is checked as the file routes check a
path (at most 4 KiB, UTF-8, no control character; 422 `invalid_path`), and `name` is
at most 1 KiB, UTF-8, no control character (422 `invalid_name`). An oversized
`ContextBegin` would exceed the frame limit and close the worker's connection, so
this is not only tidiness.

**The relay.** `Registry.SendConn` gains a `case` refusing `ContextRequest` on a
connection without the feature. Every send compares the `ConnID` it returns with the
upload's: a change means a reconnect, and the upload fails. A commit is final: no
abort follows it, even if the client has gone, and the control plane waits for
`stored` so that the ledger event is written. If it times out after a commit, the
answer is 504 and the browser says the file may have been stored, and refreshes the
list rather than offering a plain retry, which would make a `-2` copy.

**Limits.** One upload per worker and 8 in total, so all uploads together hold
about 1 MiB of memory. 30 s without progress in either direction ends the upload,
and so does 10 minutes overall, using `http.NewResponseController` deadlines,
since the server sets no read timeout. A client that goes away aborts the upload.

**Ledger.** A new event, `context.file_added`, subject the worker, with `bytes`
and `sha256` only, never the name, and `context.file_removed` with an empty
payload. This follows the rule for terminal input: record that it happened,
not what it was. *No new table.*

**Errors** are problem details with a `code`:

| Status | `code` | When |
|---|---|---|
| 404 | `not_found` | Unknown or another account's worker; a missing folder or file |
| 409 | `worker_offline` / `not_supported` | No live connection; the hello lacked `context_slot` |
| 409 | `busy` | Another upload on this worker, or the global limit |
| 409 | `confirm_sensitive` | A sensitive name without `allow_sensitive=1` |
| 409 | `slot_full` | Past the slot's cap |
| 411 / 413 | `length_required` / `too_large` | No `Content-Length`; over 50 MiB |
| 422 | `invalid_path` / `outside_root` / `not_a_directory` / `invalid_name` | As in the file browser, plus under `RO_RUNS_DIR` or a symlinked slot |
| 403 | `permission_denied` | The worker's user cannot write there |
| 502 | `worker_error` | A hash mismatch, a malformed reply, `CODE_FAILED` |
| 504 | `worker_timeout` | No progress for 30 s |
| 507 | `no_space` | The worker's disk |

### 4.5 nginx

`client_max_body_size 1m` stays for everything else. One location opens it, for
this route only. Every `proxy_set_header` stays at server level, as the comment
in `ro.conf` requires:

```nginx
location ~ ^/api/v1/workers/[^/]+/context$ {
    proxy_pass http://ro_control_plane;
    client_max_body_size 51m;
    proxy_request_buffering off;   # stream; don't spool to nginx's disk
    proxy_buffering off;
    proxy_read_timeout 11m;
    proxy_send_timeout 11m;
}
```

`proxy_request_buffering off` also means an unauthenticated client cannot make
nginx store 51 MiB: the control plane refuses it before reading. **Without this
change, every upload over 1 MiB gets a 413 from nginx in production**, and the
browser must say something useful when it does. Installs that don't use this
nginx file go through Next's rewrite instead; task C4 tests a large upload through
it, since that hasn't been checked.

**What C4 found (6 Nov).** Through this nginx site (`TestUploadThroughNginx`,
which runs `ro.conf` itself), over HTTP/2 and HTTP/1.1: a 50 MiB file arrives with
its hash; a refusal of a 50 MiB body sent before any of it is read (`slot_full`,
`too_large`) arrives as the control plane's answer, 44 of 44; past 51 MiB nginx
answers its own 413; every other route still answers 2 MiB with 413. **Next's
rewrite needed a fix:** Next copies each proxied request body and passes on only
the first 10 MB (`experimental.proxyClientMaxBodySize`), so a larger upload
reached the control plane short and ended in its 30 s `worker_timeout`.
`next.config.ts` now sets it to `51mb`. Next holds that copy in memory, so an
install without this nginx site holds up to 51 MiB per upload in the dashboard;
production never routes `/api/` through Next. With it (`TestUploadThroughTheWebProxy`,
under `next start` and `next dev`), a 50 MiB file arrives with its hash, 16 of 16.
**A refusal through Next's rewrite sometimes arrives as a connection reset**: 6 of
32, under both 409 and 413, because Next closes the socket while the body is still
coming. The browser sees a network error, as §4.6 feared.

### 4.6 Browser

**A Context section** at the top of the Explorer panel, for the active tab's
folder. On a phone the same section is in the Files drawer.

```text
┌ Explorer ─────────────────┐
│ CONTEXT                 + │   + opens the file picker
│  spec.pdf          2.1 MB │   hover or tap: Insert, Copy path, Delete
│  screenshot-2.png  340 KB │
│───────────────────────────│
│ ▾ my-app      main ↑1     │
│   src/                    │
```

**Three ways in:**

- The **+** button: the native picker, several files allowed, works on phones.
- **Drag and drop** onto the terminal or the Explorer. An overlay names the
  destination: "Add to my-app's context".
- **Paste** a file or screenshot into the terminal. Text paste is unchanged: only
  a `paste` event whose `clipboardData` holds files is taken, the rest goes to
  xterm.js as today. Clipboard images have no real name, so the browser names
  them `pasted-<time>.png`. Its own task, C7, since it touches the terminal.

**Insert** puts the path in the terminal through `term.paste()`, **with no
Enter**: `.ro-context/spec.pdf`, in single quotes if the name holds anything but
letters, digits, `.`, `_`, `-` (inside single quotes a shell expands nothing, not even
an interactive shell's `!`). The owner writes the rest of the prompt and sends it. It
uses the same path as a paste, so only its byte count is recorded. After an upload the
row is highlighted for a few seconds. **Nothing moves the focus to Insert** (D-073): the
owner presses it on purpose, with a click or by Tab. A key held on Insert, or a double
click, presses it once.

The file browser's spec (§5) put inserting a path out of scope, saying "nothing
types into an agent". This changes that for an explicit click only. Nothing is
ever inserted on its own, and never with Enter (§8).

**Progress and states:** a bar with the percentage and Cancel per file; several
files go one after another. Each state gets its own sentence: "Update this worker
to add files" (`not_supported`), offline, busy (retry once, then say so), too
large ("The limit is 50 MB"), slot full, no space, and a 413 from a proxy ("A
proxy in front of Run Control refused this size: see the install guide").
Sensitive names ask first: "This file may hold passwords or keys, and every agent
in this folder can read it. Add it anyway?"

A refusal sent before a large body is read (`slot_full`, `busy`) may reach
`XMLHttpRequest` as a network error rather than a status, depending on the Go
server, nginx and Next's rewrite. So the browser checks the size and the slot's total
from its list first, and C4 tests a refused 50 MiB upload through each path.
**C4's answer:** nginx passes the refusal on; Next's rewrite sometimes resets the
connection (§4.5). So C6 also checks the sensitive-name list before sending, and
treats a network error during an upload as "refused or cut off": it refreshes the
worker and the slot's list, says what it can tell from them (offline, not
supported, slot full), and otherwise that the connection dropped, with Retry.

The Home tab shows no section in v1: its folder is the projects root, not a
project.

The upload uses `XMLHttpRequest`, since `fetch` reports no upload progress. It sends
the `File` directly, so a 50 MiB file isn't read into page memory first.

**As built (C6, 6 Nov).** `apps/web/lib/context-slot.ts` (the checks and words),
`lib/hooks/use-context-slot.ts` (the page's state: lists by folder, one upload at a
time, kept while the owner looks at other tabs) and
`app/components/workspace/context-section.tsx`. Where it goes beyond the sketch:
- The sensitive question and Delete's confirmation are dialogs, so a file dropped on
  the terminal with the Explorer hidden is asked about too. The browser checks the
  worker's sensitive list itself before sending; the worker's own answer still asks.
- With the Explorer hidden, a strip over the terminal shows the upload in progress,
  a failure, and "Added … to the context" with its Insert (a click; nothing focuses it).
- Insert from the phone's drawer closes the drawer, then pastes. A control character
  in a name becomes `_` in what Insert types, so it can never act as Enter. After a
  paste the terminal drops the held key's auto-repeat until a fresh key.
- The sensitive question shows one file after another in place; its buttons look
  disabled and ignore clicks for 400 ms after a new file shows (`aria-disabled`, so the
  focus stays on them), and held keys, Escape and outside clicks, so a double click
  answers for one file. A key pressed before then starts the 400 ms again, and Tab
  is held, so keys typed for the terminal as the worker asks cannot reach Add anyway.
  Each new file moves the focus to Don't add and is announced
  (`aria-live`). It has no X. It and Delete's dialog give the focus back to what held it when they opened;
  back to the terminal, the closing key's auto-repeat is dropped.
- The caps are counted as the worker's `checkRoom` counts them (every entry but
  `.gitignore` and `.upload-*.part`, and every file's bytes); only `.upload-*.part` is
  hidden. A 201 that cannot be read, a proxy's 502/503/504 and a timeout say the file
  may be there and offer no retry. A file dropped where nothing takes it is refused
  rather than opened in place of the page.
- Sizes are said in MiB, as the rest of the file browser says them.

### 4.7 Failure cases

| Case | Result |
|---|---|
| The connection drops mid-upload | Upload fails, the part file is deleted, the browser offers Retry from the start. No resume in v1 |
| The worker is killed mid-upload | The part file stays, hidden from the list; swept on a later upload |
| A keystroke during a 50 MiB upload | Waits behind at most 128 KiB. C5 measured, on loopback under `-race` with the agent printing: median 4 to 12 ms, worst tens of ms (up to 439 ms on a loaded VPS); on a shaped link of about 110 KiB/s, about 1 s, the window's time on that link. Heartbeat acks wait the same. The worker's watchdog counts from the last ack, so delayed acks leave one gap of an interval plus the delay, and the worker drops once the delay passes 2 intervals (20 s in production): a link under about 6 KiB/s drops it during an upload (C5's challenge measured the e2e equivalent near 55 KiB/s with a 1 s interval). The gateway's 5 s frame write timeout is not reached on loopback (the kernel takes the whole window); where the buffers are smaller than the window a write waits up to about window / rate, so such a path can drop the worker below about 25 KiB/s, earlier than the watchdog |
| Same name twice | `spec.pdf`, then `spec-2.pdf`; nothing overwritten |
| The agent replaces `.ro-context` with a symlink | `CODE_OUTSIDE_ROOT`; nothing written through it |
| `git clean -fdx` in the project | The slot is deleted, as any ignored file would be. Said in the docs |
| A worktree of the project (later, D-035) | Ignored files aren't in a worktree, so its agent needs the absolute path. Copy path gives it; Insert is relative to the tab's own folder |
| A supervised run | Not reachable: it works in `ro-run`'s own clone, and the slot is `0700`. §5 |
| Worker on an older release | 409 `not_supported`; the section says to update |

## 5. Out of scope for v1

- **Supervised runs.** The later shape: a run's dispatch names slot files and the
  worker copies them into the run's clone, so `ro-run` is never pointed at the
  source folder (D-049). It waits until supervised runs are on (D-062).
- Sharing a file across projects or workers (option C), and folders or archives.
- Resuming an upload. Downloading a file. Editing, renaming, or previewing images
  and PDFs (D-047 stands).
- Writing anywhere else from the browser. This is one folder, not general upload.
- Reading or processing contents, and telling agents about the slot automatically.
  An agent knows about a file when the owner points it there.

## 6. What this does not protect you from

For `docs/install.md`: a file in the slot can be read by every agent in that
folder, and what an agent reads may go to its model provider. Don't add what you
wouldn't paste into the prompt. A PDF can also hold instructions aimed at the
agent (prompt injection), and nothing here checks for that. The sensitive-name
question guards against accidents only, on names, not contents.

## 7. Tasks

One PR each, in this order. Builder and challenger as D-037.

- [x] C1 Protocol: the messages in §4.2, the `context_slot` feature; `task generate`;
      `buf breaking` clean; golden fixtures.
- [x] C2 Worker: `internal/worker/contextslot`. Tests under race: `../` and
      `$(...)` names, a planted symlink (slot and `.gitignore`), a folder under
      `RO_RUNS_DIR`, never overwriting, each cap, `ENOSPC`, hash mismatch, a chunk
      gap, past the window, past `size`, the 60 s stall, a closed connection, the
      sweep, messages for an unknown request id, a full `out` queue with replies
      still delivered, and no reply without the feature. Git stays clean with a slot
      present (`git status --porcelain` empty).
- [x] C3 Control plane and API: the relay with its window, the routes, limits,
      deadlines, the two ledger events, `context_slot` on `Worker`, OpenAPI,
      `@ro/api-client`. Handler tests: ownership (404), the body unread when
      refused, each row of §4.4, feature gating as `updates_test.go` does, a `ConnID`
      change failing the upload, a timeout after commit, and no name in any log or
      event.
- [x] C4 nginx: the location in §4.5 and `infra/deploy` notes. Test a large upload
      through Next's rewrite, as `TestStreamThroughTheWebProxy` does for the stream,
      and a refused 50 MiB upload through nginx and through the rewrite (§4.6).
      The owner applies nginx at deploy, before C6 ships.
- [x] C5 End-to-end (`go/internal/e2e`): a 50 MiB upload through a real worker,
      checked by hash, with keystrokes and heartbeats flowing, an agent printing
      heavily, and keystroke latency recorded; a disconnect mid-upload leaves no part
      file; remove. One pass on a shaped slow link: the gateway's 5 s frame write
      timeout closes the whole connection on an error, and 32 KiB frames have not
      been measured against it.
- [x] C6 Browser: the Context section, the picker, drag and drop, progress, Cancel,
      Insert, Copy path, Delete, every state in §4.6. Playwright with a mocked API at
      1280 and 390 px.
- [x] C7 Browser: paste a file or screenshot into the terminal; text paste shown
      unchanged by test.
- [x] C8 Docs: `docs/install.md` "Giving an agent a file" with §6; `state-model.md`'s
      note; the roadmap. Try one real PDF with Claude Code, Codex and OpenCode and
      write down what each did. Only Claude Code's PDF reading is assumed so far.

### 7.1 Real-agent PDF trial (C8)

Tested on 2026-11-07 against `/tmp/pdf-trial/test.pdf` (contains text `Context Slot PDF test 12345`):
- **Claude Code** (`v2.0.30`): Native document parser directly read the PDF file and extracted `Context Slot PDF test 12345`.
- **Codex** (`v0.167.0`): Detected that system `pdftotext` and Python PDF libraries were absent; inspected the PDF content stream with `cat test.pdf` and extracted `Context Slot PDF test 12345`.
- **OpenCode** (`v0.1.0`): Triggered built-in `pdf` skill, verified missing `pdftotext`, probed Python packages, then inspected content stream strings using `strings /tmp/pdf-trial/test.pdf` and extracted `Context Slot PDF test 12345`.

Ships with the next worker release and control-plane deploy.

## 8. What the owner chose (3 Nov, D-069)

1. **Where it lives:** a folder in each project (A).
2. **Insert:** a click may put a path in the terminal, never with Enter.
3. **Caps:** 50 MiB a file and 200 MiB a slot, as first guesses to revisit.
4. **Order:** start now. #161 (the A10 follow-up) should merge first, but C1 does
   not touch its files' messages: it changes `worker.proto`, #161 `execution.proto`.
