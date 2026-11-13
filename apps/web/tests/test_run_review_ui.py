"""The run review page (/runs/{id}, design 2026-11-10 §4, plan B3).

A finished run must be understood in five seconds: its verdict line names
the outcome and why it stopped, then what it was asked, what it changed,
what it cost, what it asked permission for, and where it stopped. An active
run polls every 2 s until it ends, can be cancelled after a confirm, and its
waiting approvals are answered from the page.

The mock control plane serves runs in every outcome, their timelines (with a
gap and an event of an unknown kind) and their diffs (pulled on click; one
worker offline, one branch changed since the run).

Build first (`pnpm build` in apps/web), then `python3 tests/test_run_review_ui.py`.
"""

import atexit
import datetime
import http.server
import json
import os
import pathlib
import re
import signal
import subprocess
import sys
import threading
import time
import urllib.request
from urllib.parse import parse_qs, urlparse

from playwright.sync_api import sync_playwright

MOCK_PORT = 8177
WEB_PORT = 3177
WID = "worker_01jbx3k9q2m4n6p8r0s2t4v6w8"
BASE = f"http://127.0.0.1:{WEB_PORT}"
POLL = 15000

lock = threading.Lock()
hits = {}  # path -> number of GETs
sent = []  # (method, path, query, body) of every POST


def iso(dt):
    return dt.astimezone(datetime.timezone.utc).isoformat().replace("+00:00", "Z")


def now():
    return datetime.datetime.now(datetime.timezone.utc)


def rid(n):
    return f"arun_{n:0>26}"


WORKER = {
    "id": WID,
    "display_name": "build-box",
    "host_name": "build-box",
    "name": None,
    "icon": {"glyph": "server", "color": "sky"},
    "tags": [],
    "notes": None,
    "view": {"tab": None, "panel": None},
    "status": "online",
    "os": "linux",
    "architecture": "arm64",
    "worker_version": "v0.9.0",
    "capabilities": {"agents": ["claude-code"], "features": ["pty", "tmux"], "cpu_count": 4, "memory_bytes": 8589934592},
    "first_seen_at": "2026-11-01T08:00:00Z",
    "last_connected_at": "2026-11-09T08:00:00Z",
    "session": None,
    "supervised_runs": {"available": True, "run_user": True},
}


def execution(n, **over):
    e = {
        "id": f"exec_{n:0>26}",
        "attempt": 1,
        "state": "ended",
        "isolation": "run_user",
        "dispatched_at": "2026-11-03T09:12:00Z",
        "accepted_at": "2026-11-03T09:12:01Z",
        "ended_at": "2026-11-03T09:16:13Z",
        "worktree_path": f"/var/lib/remote-orchestrator/runs/exec_{n}/clone",
        "branch": f"ro/exec_{n:0>26}",
        "outcome": "succeeded",
        "stop_reason": "completed",
        "termination": "verified",
        "leftover_pids": [],
        "usage": {"input_tokens": 12300, "output_tokens": 3100},
        "diff": {
            "base_commit": "3f2a9c1e",
            "head_commit": "9b8c7d6f",
            "files_changed": 3,
            "lines_added": 41,
            "lines_deleted": 7,
            "bytes": 2048,
            "sha256": "ab" * 32,
            "omitted": [],
        },
        "received_late": False,
        "integrity_errors": 0,
        "last_seq": 7,
        "reachability": None,
    }
    e.update(over)
    return e


def run(n, task, outcome, stop_reason, exec_over=None, **over):
    r = {
        "id": rid(n),
        "worker_id": WID,
        "worker_name": "build-box",
        "agent_type": "claude-code",
        "task": task,
        "repo_path": "/home/ana/projects/web",
        "base_ref": "main",
        "policy": "ask",
        "wall_clock_seconds": 1800,
        "token_limit": None,
        "state": "ended",
        "outcome": outcome,
        "stop_reason": stop_reason,
        "created_at": "2026-11-03T09:12:00Z",
        "cancel_requested": False,
        "cancel_requested_at": None,
        "ended_at": "2026-11-03T09:16:13Z",
        "isolation": {
            "mode": "run_user",
            "boundary": True,
            "label": "Runs as the worker's run user (ro-run), in its own clone.",
        },
        "execution": execution(n, outcome=outcome, stop_reason=stop_reason, **(exec_over or {})),
        "approvals": [POLICY_APPROVAL],
        "approval_counts": {"total": 1, "waiting": 0},
    }
    r.update(over)
    return r


class Timeline:
    def __init__(self):
        self.events = []
        self.seq = 0

    def add(self, kind, data=None, at="2026-11-03T09:13:00Z", own=False, type_=None, gap=None, seq=None):
        if not own:
            self.seq = seq if seq is not None else self.seq + 1
        ev = {
            "id": f"evt_{len(self.events) + 1:0>26}",
            "kind": kind,
            "type": type_ or f"execution.{kind}",
            "seq": None if own else self.seq,
            "occurred_at": at,
            "gap": gap,
            "data": data or {},
        }
        self.events.append(ev)
        return ev


def ended_events(t, outcome, reason, termination="verified"):
    t.add("ended", {"outcome": outcome, "stop_reason": reason, "termination": termination, "received_late": False}, at="2026-11-03T09:16:13Z", own=True)


def basic_timeline(outcome, reason, termination="verified"):
    t = Timeline()
    t.add("started", {"branch": "ro/exec_1", "base_commit": "3f2a9c1e", "isolation": "run_user"}, at="2026-11-03T09:12:01Z")
    t.add("tool_call_started", {"tool_call_id": "t1", "title": "npm test", "kind": "execute", "status": "pending", "paths": []}, at="2026-11-03T09:13:00Z")
    t.add("approval_asked", {"approval_request_id": "appr_policy", "title": "npm test", "kind": "execute", "paths": []}, at="2026-11-03T09:13:00Z")
    t.add("approval_answered", {"approval_request_id": "appr_policy", "outcome": "allowed", "decided_by": "policy"}, at="2026-11-03T09:13:01Z")
    t.add("tool_call_finished", {"tool_call_id": "t1", "title": "npm test", "kind": "execute", "status": "completed", "paths": []}, at="2026-11-03T09:13:05Z")
    t.add("usage_reported", {"input_tokens": 12300, "output_tokens": 3100, "cost_micros": 420000, "currency": "USD"}, at="2026-11-03T09:16:00Z")
    ended_events(t, outcome, reason, termination)
    return t


POLICY_APPROVAL = {
    "id": "appr_policy",
    "execution_id": "exec_1",
    "title": "npm test",
    "kind": "execute",
    "paths": [],
    "asked_at": "2026-11-03T09:13:00Z",
    "expires_at": "2026-11-03T09:43:00Z",
    "outcome": "allowed",
    "decided_by": {"kind": "policy", "account_id": None},
    "decided_at": "2026-11-03T09:13:01Z",
}

OK, FAILED, CANCELLED, LIMIT, LOST, CHANGED, GAP, LIVE, CANCEL = (rid(n) for n in range(1, 10))

RUNS = {}
TIMELINES = {}


def add(r, t):
    RUNS[r["id"]] = r
    TIMELINES[r["id"]] = t


add(
    run(1, "Fix the failing date test in lib/format.test.ts.\nKeep the public API unchanged.", "succeeded", "completed"),
    basic_timeline("succeeded", "completed"),
)
add(
    run(2, "Upgrade eslint to v9 and fix what breaks.", "failed", "agent_failed",
        exec_over={"diff": {"base_commit": "3f2a9c1e", "head_commit": "1111111", "files_changed": 23, "lines_added": 23, "lines_deleted": 0, "bytes": 4096, "sha256": "cd" * 32}}),
    basic_timeline("failed", "agent_failed"),
)
add(
    run(3, "Rename the config loader.", "cancelled", "cancel_requested", cancel_requested=True, cancel_requested_at="2026-11-03T09:15:00Z",
        exec_over={"termination": "unverified", "leftover_pids": [4242, 4243]}),
    basic_timeline("cancelled", "cancel_requested", "unverified"),
)
add(
    run(4, "Speed up the build.", "limit_reached", "wall_clock", exec_over={"received_late": True, "integrity_errors": 2, "usage": None}),
    basic_timeline("limit_reached", "wall_clock"),
)
add(
    run(5, "Write the changelog.", "lost", "unreachable",
        exec_over={"termination": "unverified", "usage": None,
                   "diff": {"base_commit": "3f2a9c1e", "head_commit": "2222222", "files_changed": 2, "lines_added": 10, "lines_deleted": 1, "bytes": 900, "sha256": "ef" * 32,
                            "omitted": [{"path": "assets/video.mp4", "bytes": 83886080, "added": True}]}}),
    basic_timeline("lost", "unreachable", "unverified"),
)
add(run(6, "Tidy the README.", "succeeded", "completed"), basic_timeline("succeeded", "completed"))

gap_t = Timeline()
gap_t.add("started", {"branch": "ro/exec_7", "base_commit": "3f2a9c1e"}, at="2026-11-03T09:12:01Z")
for i in range(12):
    gap_t.add("tool_call_finished", {"tool_call_id": f"g{i}", "title": f"Read src/file{i}.ts", "kind": "read", "status": "completed", "paths": [f"src/file{i}.ts"]})
gap_t.add("gap", {"covers_from": 14, "covers_to": 19}, type_="execution.events_dropped", gap={"from": 14, "to": 19}, seq=14)
gap_t.seq = 19
gap_t.add("unknown", {}, type_="execution.mood_reported")
for i in range(45):
    gap_t.add("tool_call_finished", {"tool_call_id": f"h{i}", "title": f"Edit src/page{i}.tsx", "kind": "edit", "status": "completed", "paths": []})
ended_events(gap_t, "succeeded", "completed")
add(run(7, "Refactor the pages.", "succeeded", "completed", exec_over={"last_seq": 66}), gap_t)


def live_run(n, task, approvals):
    started = now() - datetime.timedelta(seconds=63)
    r = run(n, task, None, None, approvals=approvals, state="running", ended_at=None,
            created_at=iso(started),
            exec_over={"state": "running", "ended_at": None, "termination": None, "usage": None, "diff": None,
                       "dispatched_at": iso(started), "accepted_at": iso(started),
                       "reachability": {"last_heard_at": iso(now()), "unreachable": False}})
    t = Timeline()
    t.add("started", {"branch": f"ro/exec_{n}", "base_commit": "3f2a9c1e"}, at=iso(started))
    return r, t


live, live_t = live_run(8, "Delete the stale build folder.", [])
live_t.add("tool_call_started", {"tool_call_id": "rm", "title": "rm -rf dist", "kind": "delete", "status": "pending", "paths": ["dist"]}, at=iso(now()))
live_t.add("approval_asked", {"approval_request_id": "appr_live", "title": "rm -rf dist", "kind": "delete", "paths": ["dist"], "expires_after_ms": 1800000}, at=iso(now()))
live["approvals"] = [{
    "id": "appr_live",
    "execution_id": live["execution"]["id"],
    "title": "rm -rf dist",
    "kind": "delete",
    "paths": ["dist"],
    "asked_at": iso(now()),
    "expires_at": iso(now() + datetime.timedelta(minutes=30)),
    "outcome": None,
    "decided_by": None,
    "decided_at": None,
}]
add(live, live_t)
cancel_run, cancel_t = live_run(9, "Count the lines of code.", [])
add(cancel_run, cancel_t)

ROWS = [
    ("lib/format.ts", ["export function format(d: Date) {", "  return d.toISOString();", "}"], ["export function format(d: Date): string {", "  return d.toISOString().slice(0, 10);", "}"]),
    ("lib/format.test.ts", ["it('formats', () => {", "  expect(format(day)).toBe('2026-11-03T00:00:00.000Z');", "});"], ["it('formats', () => {", "  expect(format(day)).toBe('2026-11-03');", "});"]),
]


def file_diff(path, old, new):
    out = [f"diff --git a/{path} b/{path}", "index 1111111111111111111111111111111111111111..2222222222222222222222222222222222222222 100644", f"--- a/{path}", f"+++ b/{path}", f"@@ -1,{len(old)} +1,{len(new)} @@"]
    for o, n in zip(old, new, strict=True):
        if o == n:
            out.append(" " + o)
        else:
            out.append("-" + o)
            out.append("+" + n)
    return "\n".join(out) + "\n"


def binary_diff(path):
    return (f"diff --git a/{path} b/{path}\nnew file mode 100644\nindex 0000000000000000000000000000000000000000..3333333333333333333333333333333333333333\n"
            f"Binary files /dev/null and b/{path} differ\n")


def new_file(path, lines):
    out = [f"diff --git a/{path} b/{path}", "new file mode 100644", "index 0000000000000000000000000000000000000000..4444444444444444444444444444444444444444", "--- /dev/null", f"+++ b/{path}", f"@@ -0,0 +1,{len(lines)} @@"]
    out += ["+" + line for line in lines]
    return "\n".join(out) + "\n"


DIFFS = {
    OK: "".join(file_diff(*r) for r in ROWS) + binary_diff("assets/logo.png"),
    FAILED: "".join(new_file(f"src/rule{i:02}.ts", [f"export const rule{i} = true;"]) for i in range(23)),
    CHANGED: file_diff("README.md", ["# Web", "Old intro."], ["# Web", "New intro."]),
}
DIFF_BYTES = {k: v.encode() for k, v in DIFFS.items()}
DIFF_BYTES[CHANGED] += b"+caf\xff\n"  # not UTF-8


class Mock(http.server.BaseHTTPRequestHandler):
    def log_message(self, format, *args):
        pass

    def json(self, status, body):
        self.send_response(status)
        self.send_header("Content-Type", "application/json")
        self.end_headers()
        self.wfile.write(json.dumps(body).encode())

    def problem(self, status, code, detail, headers=None):
        self.send_response(status)
        self.send_header("Content-Type", "application/problem+json")
        for k, v in (headers or {}).items():
            self.send_header(k, v)
        self.end_headers()
        title = http.HTTPStatus(status).phrase
        self.wfile.write(json.dumps({"type": "about:blank", "title": title, "status": status, "code": code, "detail": detail}).encode())

    def body(self):
        n = int(self.headers.get("Content-Length", 0) or 0)
        return json.loads(self.rfile.read(n) or b"null") if n else None

    def diff(self, run_id, query):
        r = RUNS[run_id]
        if r["state"] != "ended":
            return self.problem(409, "no_diff", "the run has not ended")
        if run_id == LOST:
            return self.problem(409, "worker_offline", "the run's worker is not connected")
        check = "matches"
        if run_id == CHANGED:
            if query.get("allow_changed") != ["true"]:
                return self.problem(409, "diff_changed", "recorded head 9b8c7d6f, now 5555555")
            check = "changed"
        body = DIFF_BYTES.get(run_id, b"")
        d = r["execution"]["diff"]
        self.send_response(200)
        self.send_header("Content-Type", "text/x-diff")
        for k, v in {
            "X-RO-Diff-Check": check,
            "X-RO-Diff-Truncated": "false",
            "X-RO-Diff-Base-Commit": d["base_commit"],
            "X-RO-Diff-Head-Commit": d["head_commit"],
            "X-RO-Diff-Sha256": d["sha256"],
            "X-RO-Diff-Bytes": str(len(body)),
            "X-RO-Diff-Files-Changed": str(d["files_changed"]),
            "X-RO-Diff-Lines-Added": str(d["lines_added"]),
            "X-RO-Diff-Lines-Deleted": str(d["lines_deleted"]),
        }.items():
            self.send_header(k, v)
        self.end_headers()
        self.wfile.write(body)

    def do_GET(self):
        u = urlparse(self.path)
        path, query = u.path, parse_qs(u.query)
        with lock:
            hits[path] = hits.get(path, 0) + 1
            if path == "/api/v1/auth/me":
                return self.json(200, {"id": "acct_01", "email": "owner@example.com"})
            if path == "/api/v1/workers":
                return self.json(200, {"workers": [WORKER]})
            if path == f"/api/v1/workers/{WID}":
                return self.json(200, WORKER)
            parts = path.split("/")
            if len(parts) >= 5 and parts[3] == "runs" and parts[4] in RUNS:
                run_id = parts[4]
                if len(parts) == 5:
                    return self.json(200, RUNS[run_id])
                if parts[5] == "events":
                    evs = TIMELINES[run_id].events
                    cursor = query.get("cursor", [None])[0]
                    limit = int(query.get("limit", ["200"])[0])
                    start = 0
                    if cursor:
                        idx = next((i for i, e in enumerate(evs) if e["id"] == cursor), None)
                        if idx is None:
                            return self.problem(400, "invalid_cursor", "no such event")
                        start = idx + 1
                    page = evs[start:start + limit]
                    nxt = page[-1]["id"] if page else cursor
                    return self.json(200, {"events": page, "next_cursor": nxt, "has_more": start + limit < len(evs)})
                if parts[5] == "diff":
                    return self.diff(run_id, query)
            if path.startswith("/api/v1/runs/"):
                return self.problem(404, "not_found", "no run with that id")
        self.send_response(404)
        self.end_headers()

    def do_POST(self):
        u = urlparse(self.path)
        path = u.path
        body = self.body()
        with lock:
            sent.append(("POST", path, u.query, body))
            if path == "/api/v1/approvals/appr_live":
                a = RUNS[LIVE]["approvals"][0]
                if a["outcome"] is not None:
                    return self.problem(409, "not_pending", "already answered")
                # The worker applies it at once here.
                a["outcome"] = "allowed" if body["decision"] == "allow_once" else "denied"
                a["decided_by"] = {"kind": "account", "account_id": "acct_01"}
                a["decided_at"] = iso(now())
                t = TIMELINES[LIVE]
                t.add("approval_decision_requested", {"approval_request_id": "appr_live", "decision": body["decision"], "account_id": "acct_01"}, at=iso(now()), own=True)
                t.add("approval_answered", {"approval_request_id": "appr_live", "outcome": a["outcome"], "decided_by": "acct_01"}, at=iso(now()))
                return self.json(202, {"approval_id": "appr_live", "decision": body["decision"], "delivered": True})
            parts = path.split("/")
            if len(parts) == 6 and parts[3] == "runs" and parts[5] == "cancel" and parts[4] in RUNS:
                r = RUNS[parts[4]]
                if r["state"] != "ended":
                    r["state"] = "stopping"
                    r["execution"]["state"] = "stopping"
                    r["cancel_requested"] = True
                    r["cancel_requested_at"] = r["cancel_requested_at"] or iso(now())
                    TIMELINES[parts[4]].add("cancel_requested", {"account_id": "acct_01"}, at=iso(now()), own=True)
                return self.json(202, r)
        self.send_response(404)
        self.end_headers()


def finish(run_id, outcome, reason):
    """The worker reports the end."""
    with lock:
        r = RUNS[run_id]
        at = iso(now())
        r.update(state="ended", outcome=outcome, stop_reason=reason, ended_at=at)
        r["execution"].update(state="ended", outcome=outcome, stop_reason=reason, ended_at=at, termination="verified", reachability=None,
                              diff={"base_commit": "3f2a9c1e", "head_commit": "7777777", "files_changed": 0, "lines_added": 0, "lines_deleted": 0, "bytes": 0, "sha256": "00" * 32})
        for a in r["approvals"]:
            if a["outcome"] is None:
                a["outcome"] = "cancelled"
        TIMELINES[run_id].add("ended", {"outcome": outcome, "stop_reason": reason, "termination": "verified", "received_late": False}, at=at, own=True)


def get_hits(path):
    with lock:
        return hits.get(path, 0)


def posts(prefix):
    with lock:
        return [s for s in sent if s[1].startswith(prefix)]


def wait_for(predicate, what, timeout_s=10):
    end = time.time() + timeout_s
    while time.time() < end:
        if predicate():
            return
        time.sleep(0.1)
    raise AssertionError(f"timed out waiting for {what}")


def open_run(browser, width, run_id):
    ctx = browser.new_context(viewport={"width": width, "height": 900})
    page = ctx.new_page()
    errors = []
    page.on("pageerror", lambda e: errors.append(str(e)))
    page.goto(f"{BASE}/runs/{run_id}")
    page.wait_for_selector("[data-testid=run-verdict]", timeout=POLL)
    page.wait_for_selector("[data-testid=timeline-event]", timeout=POLL)
    return ctx, page, errors


def text(page, testid):
    return page.locator(f"[data-testid={testid}]").first.inner_text()


def no_sideways_scroll(page, width):
    sw = page.evaluate("document.documentElement.scrollWidth")
    assert sw <= width, f"the page scrolls sideways at {width} px: {sw}"


VERDICTS = [
    (OK, "succeeded", "Succeeded", "Finished on its own"),
    (FAILED, "failed", "Failed", "The agent stopped with an error"),
    (CANCELLED, "cancelled", "Cancelled", "Cancelled by you; not verified stopped"),
    (LIMIT, "limit_reached", "Limit reached", "Stopped: the 30-minute limit"),
    (LOST, "lost", "Lost", "Lost: the worker went silent; not verified stopped"),
]


def check_verdicts(browser, width):
    for run_id, key, word, reason in VERDICTS:
        ctx, page, errors = open_run(browser, width, run_id)
        outcome = page.locator("[data-testid=run-outcome]")
        assert outcome.get_attribute("data-outcome") == key, outcome.get_attribute("data-outcome")
        assert outcome.inner_text().strip() == word, outcome.inner_text()
        assert outcome.locator("svg").count() == 1, "the outcome has an icon beside its word"
        assert text(page, "run-stop-reason") == reason, text(page, "run-stop-reason")
        meta = text(page, "run-meta")
        for part in ("Claude Code", "build-box", "web@main", f"ro/exec_{RUNS[run_id]['execution']['id'][5:]}", "took 4m 12s"):
            assert part in meta, (part, meta)
        with lock:
            assert hits.get(f"/api/v1/workers/{WID}", 0) == 0, "the worker's name comes with the run, not a read of the worker"
        assert text(page, "run-task").startswith(RUNS[run_id]["task"].split("\n")[0])
        # The sections in the order of the five questions.
        order = page.evaluate("""() => ['run-verdict','run-task','run-changed','run-cost','run-asked','run-timeline']
            .map(id => document.querySelector(`[data-testid=${id}]`).getBoundingClientRect().top)""")
        assert order == sorted(order), order
        assert page.locator("[data-testid=run-cancel]").count() == 0
        assert page.locator("[data-testid=runs-back]").get_attribute("href") == "/runs"
        if width <= 390:
            no_sideways_scroll(page, width)
        assert not errors, errors
        ctx.close()
        print(f"  ✓ {width} px: {word} · {reason}")


def check_finished_details(browser):
    ctx, page, errors = open_run(browser, 1280, OK)
    # The task in full, line breaks kept.
    assert text(page, "run-task") == RUNS[OK]["task"], text(page, "run-task")
    assert "Ask me" in text(page, "run-policy")
    # Cost: wall clock of the limit, tokens, the reported cost.
    assert text(page, "cost-wall-clock") == "4m 12s of 30m", text(page, "cost-wall-clock")
    assert text(page, "cost-tokens").startswith("12K in · 3.1K out"), text(page, "cost-tokens")
    assert text(page, "cost-money") == "$0.42"
    # The approval the policy answered.
    a = page.locator("[data-testid=approval]")
    assert a.count() == 1
    assert "Allowed once" in a.inner_text() and "by the policy" in a.inner_text(), a.inner_text()
    # The tool call is one row with how long it took; the note on what isn't stored.
    rows = page.locator("[data-testid=timeline-event]")
    assert any("took 5s" in rows.nth(i).inner_text() for i in range(rows.count()))
    assert "not stored" in text(page, "timeline-not-stored")
    assert "Ended: Succeeded" in rows.last.inner_text()
    print("  ✓ The task in full, cost, the policy's answer, the timeline ending last")

    # The diff is fetched only on Show diff.
    diff_path = f"/api/v1/runs/{OK}/diff"
    assert "3 files changed" in text(page, "diff-summary") and "+41" in text(page, "diff-summary")
    assert get_hits(diff_path) == 0
    page.click("[data-testid=diff-show]")
    page.wait_for_selector("[data-testid=diff-view]", timeout=POLL)
    assert get_hits(diff_path) == 1
    files = page.locator("[data-testid=diff-file]")
    assert files.count() == 3, files.count()
    assert page.locator(".run-diff-sign[data-sign=insert]").count() == 3
    assert page.locator(".run-diff-sign[data-sign=delete]").count() == 3
    assert page.locator(".run-diff-sign[data-sign=insert]").first.inner_text().startswith("+")
    binary = page.locator("[data-testid=diff-file][data-path='assets/logo.png']")
    assert "not shown" in binary.inner_text() and "added" in binary.inner_text(), binary.inner_text()
    assert page.locator("[data-testid=diff-changed]").count() == 0
    assert not errors, errors
    ctx.close()
    print("  ✓ Show diff fetches once and renders each file with +/− signs; binary listed")


def check_notices(browser):
    ctx, page, _ = open_run(browser, 1280, LIMIT)
    assert page.locator("[data-testid=notice-received-late]").is_visible()
    assert "2 events were sent again" in text(page, "notice-integrity-errors")
    assert text(page, "cost-tokens").startswith("not reported")
    ctx.close()
    ctx, page, _ = open_run(browser, 1280, CANCELLED)
    assert "4242, 4243" in text(page, "notice-leftover-pids")
    ctx.close()
    ctx, page, _ = open_run(browser, 1280, OK)
    assert page.locator("[data-testid=run-notices]").count() == 0
    ctx.close()
    print("  ✓ Notices: reported late, integrity errors, leftover processes; none when clean")


def check_lost_and_offline_diff(browser, width):
    ctx, page, errors = open_run(browser, width, LOST)
    assert text(page, "run-outcome").strip() == "Lost"
    omitted = text(page, "diff-omitted")
    assert "assets/video.mp4" in omitted and "80 MiB" in omitted, omitted
    page.click("[data-testid=diff-show]")
    page.wait_for_selector("[data-testid=diff-error]", timeout=POLL)
    assert page.get_attribute("[data-testid=diff-error]", "data-code") == "worker_offline"
    assert "The diff lives on the worker, which is offline" in text(page, "diff-error")
    # The summary stays.
    assert "2 files changed" in text(page, "diff-summary")
    assert page.locator("[data-testid=diff-show]").count() == 1
    assert page.locator("[data-testid=diff-show]").inner_text() == "Show diff"
    assert not errors, errors
    if width <= 390:
        no_sideways_scroll(page, width)
    ctx.close()
    print(f"  ✓ {width} px: a lost run; its diff offline, the summary and omitted file kept")


def check_changed_diff(browser, width):
    ctx, page, errors = open_run(browser, width, CHANGED)
    page.click("[data-testid=diff-show]")
    page.wait_for_selector("[data-testid=diff-view]", timeout=POLL)
    assert page.locator("[data-testid=diff-changed]").is_visible()
    assert "Changed since the run" in text(page, "diff-changed")
    # Shown above the diff.
    top = page.locator("[data-testid=diff-changed]").bounding_box()["y"]
    assert top < page.locator("[data-testid=diff-file]").first.bounding_box()["y"]
    assert page.locator("[data-testid=diff-not-utf8]").is_visible()
    assert page.locator("[data-testid=diff-file]").count() == 1
    assert not errors, errors
    if width <= 390:
        no_sideways_scroll(page, width)
    ctx.close()
    print(f"  ✓ {width} px: a changed diff is marked Changed since the run, above it")


def check_diff_folding(browser):
    ctx, page, _ = open_run(browser, 1280, FAILED)
    page.click("[data-testid=diff-show]")
    page.wait_for_selector("[data-testid=diff-view]", timeout=POLL)
    assert page.locator("[data-testid=diff-file]").count() == 20
    assert text(page, "diff-show-all") == "Show 3 more files"
    page.click("[data-testid=diff-show-all]")
    assert page.locator("[data-testid=diff-file]").count() == 23
    ctx.close()
    print("  ✓ 23 files fold at 20 with Show 3 more files")


def check_timeline(browser, width):
    ctx, page, errors = open_run(browser, width, GAP)
    rows = page.locator("[data-testid=timeline-event]")
    total = len(TIMELINES[GAP].events)
    assert rows.count() == 50, rows.count()
    assert f"Show all {total} events" in text(page, "timeline-show-all")
    # The newest is last.
    assert "Ended: Succeeded" in rows.last.inner_text()
    page.click("[data-testid=timeline-show-all]")
    assert rows.count() == total
    gap = page.locator("[data-testid=timeline-event][data-kind=gap]")
    assert "Events 14–19 were dropped by the worker" in gap.inner_text(), gap.inner_text()
    unknown = page.locator("[data-testid=timeline-event][data-kind=unknown]")
    assert "execution.mood_reported" in unknown.inner_text(), unknown.inner_text()
    assert not errors, errors
    if width <= 390:
        no_sideways_scroll(page, width)
    ctx.close()
    print(f"  ✓ {width} px: the timeline folds at 50; a gap shows 14–19; an unknown kind its type")


def check_live_approval_and_end(browser, width):
    ctx, page, errors = open_run(browser, width, LIVE)
    run_path = f"/api/v1/runs/{LIVE}"
    assert page.locator("[data-testid=run-outcome]").get_attribute("data-outcome") == "running"
    assert "so far" in text(page, "run-duration")
    assert "Shown when the run ends" in text(page, "diff-summary")
    waiting = page.locator("[data-testid=approval][data-state=waiting]")
    assert waiting.count() == 1
    assert "rm -rf dist" in waiting.inner_text() and "dist" in waiting.inner_text()
    assert re.match(r"Expires in (29|30):\d\d", text(page, "approval-countdown")), text(page, "approval-countdown")

    # It polls every 2 s while active.
    n = get_hits(run_path)
    time.sleep(4.5)
    assert get_hits(run_path) - n >= 2, (n, get_hits(run_path))
    print(f"  ✓ {width} px: an active run polls every 2 s; the approval waits with a countdown")

    page.click("[data-testid=approval-allow]")
    page.wait_for_selector("[data-testid=approval][data-state=answered]", timeout=POLL)
    answer = text(page, "approval-answer")
    assert "Allowed once" in answer and "by you" in answer, answer
    assert [s[3] for s in posts("/api/v1/approvals/")] == [{"decision": "allow_once"}]
    page.wait_for_selector("[data-testid=timeline-event][data-kind=approval_answered]", timeout=POLL)
    print(f"  ✓ {width} px: Allow once from the page: Allowed once · by you")

    finish(LIVE, "succeeded", "completed")
    page.wait_for_selector("[data-testid=run-outcome][data-outcome=succeeded]", timeout=POLL)
    page.wait_for_selector("[data-testid=timeline-event][data-kind=ended]", timeout=POLL)
    assert page.locator("[data-testid=run-cancel]").count() == 0
    n = get_hits(run_path)
    events_n = get_hits(f"{run_path}/events")
    time.sleep(5)
    assert get_hits(run_path) == n, ("polling went on after the end", n, get_hits(run_path))
    assert get_hits(f"{run_path}/events") == events_n
    assert not errors, errors
    ctx.close()
    print(f"  ✓ {width} px: the run ends: Succeeded, and polling stops")


def reset_live():
    r, t = live_run(8, "Delete the stale build folder.", [])
    t.add("approval_asked", {"approval_request_id": "appr_live", "title": "rm -rf dist", "kind": "delete", "paths": ["dist"]}, at=iso(now()))
    r["approvals"] = [dict(live["approvals"][0], outcome=None, decided_by=None, decided_at=None, expires_at=iso(now() + datetime.timedelta(minutes=30)))]
    with lock:
        RUNS[LIVE] = r
        TIMELINES[LIVE] = t
        sent.clear()


def check_cancel(browser, width):
    r, t = live_run(9, "Count the lines of code.", [])
    with lock:
        RUNS[CANCEL] = r
        TIMELINES[CANCEL] = t
    ctx, page, errors = open_run(browser, width, CANCEL)
    cancels = f"/api/v1/runs/{CANCEL}/cancel"
    # Keep running sends nothing.
    page.click("[data-testid=run-cancel]")
    page.wait_for_selector("[data-testid=cancel-confirm-dialog]", timeout=5000)
    page.click("[data-testid=cancel-keep]")
    page.wait_for_selector("[data-testid=cancel-confirm-dialog]", state="detached", timeout=5000)
    assert posts(cancels) == []
    # Confirm sends it once; the run shows stopping until the worker reports.
    page.click("[data-testid=run-cancel]")
    page.click("[data-testid=cancel-confirm]")
    page.wait_for_selector("[data-testid=run-outcome][data-outcome=stopping]", timeout=POLL)
    assert len(posts(cancels)) == 1
    assert text(page, "run-stop-reason").startswith("Stopping")
    assert page.locator("[data-testid=run-cancel]").count() == 0
    page.wait_for_selector("[data-testid=timeline-event][data-kind=cancel_requested]", timeout=POLL)
    finish(CANCEL, "cancelled", "cancel_requested")
    page.wait_for_selector("[data-testid=run-outcome][data-outcome=cancelled]", timeout=POLL)
    assert text(page, "run-stop-reason") == "Cancelled by you"
    assert not errors, errors
    if width <= 390:
        no_sideways_scroll(page, width)
    ctx.close()
    with lock:
        sent.clear()
    print(f"  ✓ {width} px: Cancel run asks first; Keep running sends nothing; confirmed, it ends Cancelled by you")


def check_not_found(browser):
    ctx = browser.new_context(viewport={"width": 1280, "height": 900})
    page = ctx.new_page()
    page.goto(f"{BASE}/runs/{rid(99)}")
    page.wait_for_selector("[data-testid=run-load-error]", timeout=POLL)
    assert text(page, "run-load-error") == "Run not found"
    ctx.close()
    print("  ✓ An unknown run: Run not found")


def main():
    print(f"[1/4] Starting mock control plane on 127.0.0.1:{MOCK_PORT}...")
    server = http.server.ThreadingHTTPServer(("127.0.0.1", MOCK_PORT), Mock)
    threading.Thread(target=server.serve_forever, daemon=True).start()

    print(f"[2/4] Starting Next.js app on port {WEB_PORT}...")
    web_dir = os.path.abspath(os.path.join(os.path.dirname(__file__), ".."))
    manifest_path = os.path.join(web_dir, ".next", "routes-manifest.json")
    original = pathlib.Path(manifest_path).read_text()
    manifest = json.loads(original)
    for rw in manifest.get("rewrites", {}).get("afterFiles", []):
        if rw.get("source") == "/api/v1/:path*":
            rw["destination"] = f"http://127.0.0.1:{MOCK_PORT}/api/v1/:path*"
    pathlib.Path(manifest_path).write_text(json.dumps(manifest, indent=2))
    atexit.register(pathlib.Path(manifest_path).write_text, original)

    web = subprocess.Popen(
        ["pnpm", "start", "--port", str(WEB_PORT)],
        cwd=web_dir,
        env=dict(os.environ, RO_CONTROL_PLANE_URL=f"http://127.0.0.1:{MOCK_PORT}"),
        stdout=subprocess.DEVNULL,
        stderr=subprocess.STDOUT,
        start_new_session=True,
    )
    try:
        for _ in range(60):
            try:
                urllib.request.urlopen(f"{BASE}/login", timeout=1)
                break
            except Exception:
                time.sleep(0.5)
        else:
            sys.exit("Next.js did not start within 30 seconds")

        print(f"[3/4] Running run review checks against {BASE}...")
        with sync_playwright() as p:
            browser = p.chromium.launch(headless=True)
            for width in (1280, 390):
                check_verdicts(browser, width)
            check_finished_details(browser)
            check_notices(browser)
            check_diff_folding(browser)
            check_not_found(browser)
            for width in (1280, 390):
                check_lost_and_offline_diff(browser, width)
                check_changed_diff(browser, width)
                check_timeline(browser, width)
                reset_live()
                check_live_approval_and_end(browser, width)
                check_cancel(browser, width)
            browser.close()
        print("[4/4] ALL RUN REVIEW CHECKS PASSED")
    finally:
        try:
            os.killpg(web.pid, signal.SIGTERM)
            web.wait(timeout=5)
        except Exception:
            try:
                os.killpg(web.pid, signal.SIGKILL)
            except Exception:
                pass


if __name__ == "__main__":
    main()
