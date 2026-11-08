# Context Slot Quota Preflight Follow-up

**Goal:** Let the browser check the worker's actual context-slot usage before it sends a file.

**Context:** The file browser deliberately omits `.git` entries. The worker's
context-slot quota counts a `.git` entry if an agent creates one in the slot,
so a browser listing cannot always reproduce the worker's byte and file counts.
The worker still enforces its limits; an early refusal can surface as a network
error through a proxy.

- [ ] Claude Code: extend the worker/control-plane API contract to report
      authoritative slot usage, including entries omitted by the file browser
      and active partial uploads. Keep names and contents out of logs and
      persisted state (D-069).
- [ ] Add worker, API and end-to-end tests for a slot containing a hidden
      `.git` entry, a partial upload, and concurrent changes.
- [ ] Update the browser's upload preflight to use that usage and test that it
      refuses an oversized upload before sending its body.
