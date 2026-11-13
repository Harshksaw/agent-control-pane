"""The Run UI's list and New run form (plan B2; Run UI design §1–§3).

/runs lists the account's supervised runs, newest first: outcome as a word
and an icon, the task's first line, where, how long it took, what changed
and what it asked. The state and worker filters live in the URL, "Show
more" follows next_cursor, and the list reads itself again every 3 s only
while a run on it is active. /runs/new chooses a worker that takes runs
(the others are listed, disabled, with why), sends one POST and opens the
run; a 409 or 422 shows its detail under the field it names. A worker's
Details panel shows its Supervised runs state and New run.

The mock control plane answers the runs routes as the real one does
(problem codes and details included). Terminal streams go to a local
WebSocket server that holds them open.

Build first (`pnpm build` in apps/web), then `python3 tests/test_runs_list_ui.py`.
"""

import asyncio
import atexit
import copy
import datetime
import http.server
import json
import os
import pathlib
import random
import re
import signal
import string
import subprocess
import sys
import threading
import time
import urllib.request
from urllib.parse import parse_qs, urlparse

from playwright.sync_api import sync_playwright
from websockets.asyncio.server import serve

MOCK_PORT = 8187
WEB_PORT = 3187
STREAM_PORT = 8186
BASE = f"http://127.0.0.1:{WEB_PORT}"
POLL = 15000

lock = threading.Lock()


def new_id(prefix):
    return prefix + "".join(random.choices(string.digits + string.ascii_lowercase, k=26))


def iso(seconds_ago=0):
    t = datetime.datetime.now(datetime.timezone.utc) - datetime.timedelta(seconds=seconds_ago)
    return t.strftime("%Y-%m-%dT%H:%M:%SZ")


def worker(wid, name, runs, status="online"):
    return {
        "id": wid,
        "display_name": name,
        "host_name": name,
        "name": None,
        "icon": {"glyph": "server", "color": "sky"},
        "tags": [],
        "notes": None,
        "view": {"tab": None, "panel": None},
        "status": status,
        "os": "linux",
        "architecture": "arm64",
        "worker_version": "v0.8.0",
        "capabilities": {
            "agents": ["claude-code", "codex"],
            "features": ["pty", "tmux", "parallel_terminals"],
            "cpu_count": 4,
            "memory_bytes": 8589934592,
        },
        "first_seen_at": "2026-11-01T08:00:00Z",
        "last_connected_at": "2026-11-10T08:00:00Z",
        "session": None if status != "online" else {
            "id": new_id("wsess_"),
            "protocol_version": "1",
            "started_at": "2026-11-10T08:00:00Z",
            "last_heartbeat_at": "2026-11-10T08:00:00Z",
            "ended_at": None,
            "end_reason": "",
        },
        "supervised_runs": runs,
    }


# The API's own isolation labels (WorkerRuns.isolation), as the control plane writes them.
RUN_USER_ISO = {"mode": "run_user", "boundary": True,
                "label": "Runs as the worker's run user (ro-run), in its own clone: out of reach of your and the worker's git, SSH and gh credentials, and the worker's secret. Not of the network."}
HOST_ISO = {"mode": "host", "boundary": False,
            "label": "Same user: not a boundary, stop not guaranteed. For tests and the mock agent only."}


def offer(available, run_user):
    iso = RUN_USER_ISO if run_user else (HOST_ISO if available else None)
    return {"available": available, "run_user": run_user, "isolation": iso}


ON, MOCKONLY, OFF, DOWN = "worker_on", "worker_mock", "worker_off", "worker_down"
ALL_WORKERS = [
    worker(ON, "laptop", offer(True, True)),
    worker(MOCKONLY, "vps", offer(True, False)),
    worker(OFF, "pi", offer(False, False)),
    worker(DOWN, "old-mac", None, status="offline"),
]
WORKERS = copy.deepcopy(ALL_WORKERS)

HOME = "/home/ana"


def session(slot, folder, started):
    return {
        "id": new_id("tsess_"),
        "tmux_name": f"ro-{slot}-{random.randint(0, 999)}",
        "slot": slot,
        "agent_type": "claude-code",
        "workspace_dir": folder,
        "status": "exited",
        "start_request_id": "",
        "title": None,
        "started_at": started,
        "ended_at": started,
    }


SESSIONS = {
    ON: [
        session("home", HOME, "2026-11-10T09:00:00Z"),
        session("main", f"{HOME}/projects/web", "2026-11-10T08:00:00Z"),
        session("extra", f"{HOME}/projects/api", "2026-11-09T08:00:00Z"),
        session("extra", f"{HOME}/projects/web", "2026-11-08T08:00:00Z"),
    ],
}


def diff(files, added, deleted):
    return {
        "base_commit": "a" * 40, "head_commit": "b" * 40, "files_changed": files,
        "lines_added": added, "lines_deleted": deleted, "bytes": 1234, "sha256": "c" * 64,
    }


def run(rid, created_ago, task, state, outcome=None, wid=ON, repo=f"{HOME}/projects/web",
        took=None, changed=None, approvals=None):
    accepted = iso(created_ago - 1) if state != "queued" else None
    ended = iso(created_ago - 1 - took) if state == "ended" and took is not None else (iso(0) if state == "ended" else None)
    return {
        "id": rid,
        "worker_id": wid,
        "agent_type": "claude-code",
        "task": task,
        "repo_path": repo,
        "base_ref": "main",
        "policy": "ask",
        "wall_clock_seconds": 1800,
        "token_limit": None,
        "state": state,
        "outcome": outcome,
        "stop_reason": None,
        "created_at": iso(created_ago),
        "cancel_requested": False,
        "cancel_requested_at": None,
        "ended_at": ended,
        "isolation": {"mode": "run_user", "boundary": True, "label": "Runs as the worker's run user (ro-run)."},
        "execution": {
            "id": "exec_" + rid[5:],
            "attempt": 1,
            "state": "ended" if state == "ended" else ("dispatched" if state == "queued" else state),
            "isolation": "run_user",
            "dispatched_at": iso(created_ago),
            "accepted_at": accepted,
            "ended_at": ended,
            "worktree_path": None,
            "branch": None,
            "outcome": outcome,
            "stop_reason": None,
            "termination": None,
            "leftover_pids": [],
            "usage": None,
            "diff": changed,
            "received_late": False,
            "integrity_errors": 0,
            "last_seq": 0,
            "reachability": None,
        },
        "_approvals": approvals or [],
    }


def approval(outcome):
    return {
        "id": new_id("appr_"), "execution_id": "exec_x", "title": "npm test", "kind": "execute", "paths": [],
        "asked_at": iso(30), "expires_at": iso(-1800), "outcome": outcome, "decided_by": None, "decided_at": None,
    }


RUNNING_ID = "arun_running000000000000000000"


def seed_runs():
    runs = [
        run(RUNNING_ID, 63, "Upgrade eslint to v9\nand fix what breaks", "running",
            approvals=[approval("allowed"), approval(None)]),
        run("arun_succeeded0000000000000000", 600, "Fix the failing date test in lib/format.test.ts", "ended",
            "succeeded", took=252, changed=diff(3, 41, 7), approvals=[approval("allowed"), approval("denied")]),
        run("arun_failed000000000000000000", 900, "Make the build faster", "ended", "failed", took=30,
            changed=diff(0, 0, 0), wid=MOCKONLY, repo=f"{HOME}/projects/api"),
        run("arun_cancelled00000000000000", 1200, "Rewrite the README", "ended", "cancelled", took=12),
        run("arun_limit0000000000000000000", 1500, "Port the tests to vitest", "ended", "limit_reached",
            took=1800, changed=diff(12, 300, 120)),
        run("arun_lost00000000000000000000", 1800, "Profile the API", "ended", "lost", took=None,
            wid=MOCKONLY, repo=f"{HOME}/projects/api"),
    ]
    for i in range(50):
        runs.append(run(f"arun_old{i:022d}", 3600 + i * 60, f"Older task {i}", "ended", "succeeded", took=60))
    return runs


RUNS = seed_runs()
list_requests = []  # the query of every GET /api/v1/runs
posts = []  # the body of every POST /api/v1/runs
post_mode = []  # "offline" answers the next POST 409 worker_offline
POST_DELAY_S = 1.5


run_reads = []  # the id of every GET /api/v1/runs/{id}


def public(r, with_approvals):
    out = {k: v for k, v in r.items() if k != "_approvals"}
    names = {w["id"]: w["display_name"] for w in ALL_WORKERS}
    out["worker_name"] = names.get(r["worker_id"])
    ended = r["state"] == "ended"
    out["approval_counts"] = {
        "total": len(r["_approvals"]),
        "waiting": 0 if ended else sum(1 for a in r["_approvals"] if a["outcome"] is None),
    }
    if with_approvals:
        out["approvals"] = r["_approvals"]
    return out


class Mock(http.server.BaseHTTPRequestHandler):
    def log_message(self, format, *args):
        pass

    def json(self, status, body):
        self.send_response(status)
        self.send_header("Content-Type", "application/json")
        self.end_headers()
        self.wfile.write(json.dumps(body).encode())

    def problem(self, status, code, detail):
        self.send_response(status)
        self.send_header("Content-Type", "application/problem+json")
        self.end_headers()
        title = http.HTTPStatus(status).phrase
        self.wfile.write(json.dumps({"type": "about:blank", "title": title, "status": status, "code": code, "detail": detail}).encode())

    def body(self):
        n = int(self.headers.get("Content-Length", 0) or 0)
        return json.loads(self.rfile.read(n) or b"null") if n else None

    def do_GET(self):
        u = urlparse(self.path)
        path, q = u.path, parse_qs(u.query)
        with lock:
            if path == "/api/v1/auth/me":
                return self.json(200, {"id": "acct_01", "email": "owner@example.com"})
            if path == "/api/v1/workers":
                return self.json(200, {"workers": WORKERS})
            for w in WORKERS:
                wid = w["id"]
                if path == f"/api/v1/workers/{wid}":
                    return self.json(200, dict(w, terminal_requests=[], projects=None, max_terminal_sessions=4, home_agent=False))
                if path == f"/api/v1/workers/{wid}/sessions":
                    return self.json(200, {"sessions": SESSIONS.get(wid, [])})
                if path.startswith(f"/api/v1/workers/{wid}/files"):
                    return self.problem(409, "not_supported", "")
            if path == "/api/v1/runs":
                list_requests.append({k: v[0] for k, v in q.items()})
                state, wid = q.get("state", [None])[0], q.get("worker_id", [None])[0]
                limit = int(q.get("limit", ["50"])[0])
                if state not in (None, "queued", "running", "stopping", "ended"):
                    return self.problem(400, "bad_request", "state must be queued, running, stopping or ended")
                ordered = sorted(RUNS, key=lambda r: (r["created_at"], r["id"]), reverse=True)
                cursor = q.get("cursor", [None])[0]
                if cursor:
                    idx = next((i for i, r in enumerate(ordered) if r["id"] == cursor), None)
                    if idx is None:
                        return self.problem(400, "invalid_cursor", f'no run "{cursor}" in the list')
                    ordered = ordered[idx + 1:]
                matching = [r for r in ordered if (not state or r["state"] == state) and (not wid or r["worker_id"] == wid)]
                page = matching[:limit]
                more = len(matching) > limit
                return self.json(200, {"runs": [public(r, False) for r in page], "next_cursor": page[-1]["id"] if more else None})
            m = re.fullmatch(r"/api/v1/runs/(arun_[0-9a-z]+)", path)
            if m:
                run_reads.append(m.group(1))
                r = next((r for r in RUNS if r["id"] == m.group(1)), None)
                if r is None:
                    return self.problem(404, "not_found", "no run with that id")
                return self.json(200, public(r, True))
        self.send_response(404)
        self.end_headers()

    def do_POST(self):
        path = urlparse(self.path).path
        body = self.body()
        if path != "/api/v1/runs":
            self.send_response(404)
            self.end_headers()
            return
        time.sleep(POST_DELAY_S)
        with lock:
            posts.append(body)
            w = next((w for w in WORKERS if w["id"] == body.get("worker_id")), None)
            if w is None:
                return self.problem(404, "not_found", "no worker with that id")
            if post_mode and post_mode[0] == "offline":
                post_mode.clear()
                return self.problem(409, "worker_offline", "the worker is not connected")
            if not body.get("task", "").strip():
                return self.problem(422, "invalid_run", "invalid request: task is required")
            if not body.get("base_ref"):
                return self.problem(422, "invalid_run", "invalid request: base ref is required")
            if w["supervised_runs"] is None:
                return self.problem(409, "worker_offline", "the worker is not connected")
            if not w["supervised_runs"]["available"]:
                return self.problem(409, "not_supported", "the worker does not take supervised runs: start it with RO_MANAGED_RUNS=on, or update it")
            if body["agent_type"] != "mock" and not w["supervised_runs"]["run_user"]:
                return self.problem(409, "isolation_unavailable", "isolation unavailable: run `sudo ro-worker setup-run-user` on the worker")
            r = run(new_id("arun_"), 0, body["task"], "queued", wid=w["id"], repo=body["repo_path"])
            RUNS.append(r)
            return self.json(201, public(r, True))

    def do_PUT(self):
        # The worker page saves its view (D-078).
        self.send_response(204)
        self.end_headers()


stream_up = threading.Event()


def run_stream_server():
    async def hold(conn):
        await conn.wait_closed()

    async def forever():
        async with serve(hold, "127.0.0.1", STREAM_PORT):
            stream_up.set()
            await asyncio.Future()

    asyncio.run(forever())


REDIRECT_STREAM = """(() => {
  const Real = window.WebSocket;
  window.WebSocket = class extends Real {
    constructor(url, protocols) {
      super(String(url).replace(/^wss?:\\/\\/[^/]+\\/api\\/v1\\/sessions\\//,
        "ws://127.0.0.1:%d/api/v1/sessions/"), protocols);
    }
  };
})()""" % STREAM_PORT


def wait_for(predicate, what, timeout_s=10):
    end = time.time() + timeout_s
    while time.time() < end:
        if predicate():
            return
        time.sleep(0.1)
    raise AssertionError(f"timed out waiting for {what}")


def open_page(browser, width, path, ready):
    ctx = browser.new_context(viewport={"width": width, "height": 900})
    ctx.grant_permissions(["clipboard-read", "clipboard-write"], origin=BASE)
    page = ctx.new_page()
    page.add_init_script(REDIRECT_STREAM)
    page.goto(BASE + path)
    page.wait_for_selector(ready, timeout=POLL)
    return ctx, page


def row(page, rid):
    return page.locator(f"[data-testid=run-row][data-run-id='{rid}']")


def no_sideways_scroll(page, width):
    w = page.evaluate("document.documentElement.scrollWidth")
    assert w <= width, f"the page scrolls sideways: {w} > {width}"


def list_count():
    with lock:
        return len(list_requests)


def check_list(browser, width):
    with lock:
        RUNS[:] = seed_runs()
        run_reads.clear()
        list_requests.clear()
    ctx, page = open_page(browser, width, "/runs", "[data-testid=run-row]")

    # The header has Runs, marked as the current page.
    assert page.get_attribute("[data-testid=header-runs-link]", "aria-current") == "page"

    # One page of 50, newest first; every outcome a word beside its icon.
    assert page.locator("[data-testid=run-row]").count() == 50
    expected = {
        RUNNING_ID: "Running",
        "arun_succeeded0000000000000000": "Succeeded",
        "arun_failed000000000000000000": "Failed",
        "arun_cancelled00000000000000": "Cancelled",
        "arun_limit0000000000000000000": "Limit reached",
        "arun_lost00000000000000000000": "Lost",
    }
    for rid, word in expected.items():
        outcome = row(page, rid).locator("[data-testid=run-outcome]")
        assert outcome.inner_text().strip() == word, (rid, outcome.inner_text())
        assert outcome.locator("svg").count() == 1, f"{word} has no icon"
        assert outcome.is_visible()
    print(f"  ✓ {width}px: 50 runs, each outcome a word and an icon")

    ok = row(page, "arun_succeeded0000000000000000")
    assert ok.locator("[data-testid=run-task]").inner_text() == "Fix the failing date test in lib/format.test.ts"
    assert "web · laptop" in ok.locator("[data-testid=run-where]").inner_text()
    assert "4m 12s" in ok.locator("[data-testid=run-took]").inner_text()
    assert "3 files +41 −7" in ok.locator("[data-testid=run-changed]").inner_text()
    assert row(page, "arun_failed000000000000000000").locator("[data-testid=run-changed]").inner_text().endswith("No changes")
    assert "api · vps" in row(page, "arun_lost00000000000000000000").locator("[data-testid=run-where]").inner_text()
    live = row(page, RUNNING_ID)
    task = live.locator("[data-testid=run-task]")
    assert task.inner_text() == "Upgrade eslint to v9"
    assert task.get_attribute("title") == "Upgrade eslint to v9\nand fix what breaks"
    assert task.get_attribute("href") == f"/runs/{RUNNING_ID}"
    assert live.locator("[data-testid=run-took]").inner_text().rstrip().endswith("…")
    waiting = live.locator("[data-testid=run-asked-waiting]")
    waiting.wait_for(timeout=POLL)
    assert waiting.inner_text() == "1 waiting"
    assert waiting.get_attribute("href") == f"/runs/{RUNNING_ID}"
    # Ended runs show their count too, from the list alone: no run is read one by one.
    assert row(page, "arun_succeeded0000000000000000").locator("[data-testid=run-asked]").inner_text().strip().endswith("2")
    assert row(page, "arun_cancelled00000000000000").locator("[data-testid=run-asked]").inner_text().strip().endswith("None")
    with lock:
        assert run_reads == [], f"the list read runs one by one: {run_reads}"
    print(f"  ✓ {width}px: task, where, took, changed; Asked from the list (1 waiting links to the run)")

    # Show more follows next_cursor, once.
    page.click("[data-testid=runs-show-more]")
    page.wait_for_function("document.querySelectorAll('[data-testid=run-row]').length === 56", timeout=POLL)
    page.wait_for_selector("[data-testid=runs-show-more]", state="detached", timeout=POLL)
    with lock:
        assert any(q.get("cursor") for q in list_requests), list_requests
    print(f"  ✓ {width}px: Show more reads the next page, then is gone")

    # A run is active: the list reads itself again every 3 s.
    before = list_count()
    page.wait_for_timeout(7000)
    assert list_count() - before >= 2, f"{list_count() - before} refreshes in 7 s"
    # It ends: the next refresh shows it, and then the list stops reading.
    with lock:
        r = next(r for r in RUNS if r["id"] == RUNNING_ID)
        r["state"], r["outcome"], r["ended_at"] = "ended", "succeeded", iso(0)
        r["execution"]["state"], r["execution"]["ended_at"] = "ended", iso(0)
        r["_approvals"][1]["outcome"] = "allowed"
    page.wait_for_selector(f"[data-testid=run-row][data-run-id='{RUNNING_ID}'] [data-outcome=succeeded]", timeout=POLL)
    page.wait_for_function(
        f"!document.querySelector(\"[data-run-id='{RUNNING_ID}'] [data-testid=run-asked-waiting]\")", timeout=POLL
    )
    assert live.locator("[data-testid=run-asked]").inner_text().strip().endswith("2")
    page.wait_for_timeout(1000)
    settled = list_count()
    page.wait_for_timeout(7000)
    assert list_count() == settled, f"{list_count() - settled} reads after every run ended"
    assert page.locator("[data-testid=run-row]").count() == 56
    print(f"  ✓ {width}px: refreshes every 3 s while a run is active, none once all ended")

    # Filters live in the URL.
    page.click("[data-testid=runs-filter-active]")
    page.wait_for_url(f"{BASE}/runs?state=active", timeout=POLL)
    page.wait_for_selector("[data-testid=runs-empty-filtered]", timeout=POLL)
    with lock:
        states = {q.get("state") for q in list_requests[-3:]}
    assert states == {"queued", "running", "stopping"}, states
    page.click("[data-testid=runs-filter-ended]")
    page.wait_for_url(f"{BASE}/runs?state=ended", timeout=POLL)
    page.wait_for_selector("[data-testid=run-row]", timeout=POLL)
    page.select_option("[data-testid=runs-filter-worker]", MOCKONLY)
    page.wait_for_url(f"{BASE}/runs?state=ended&worker={MOCKONLY}", timeout=POLL)
    page.wait_for_function("document.querySelectorAll('[data-testid=run-row]').length === 2", timeout=POLL)
    with lock:
        assert list_requests[-1] == {"state": "ended", "worker_id": MOCKONLY, "limit": "50"}, list_requests[-1]
    assert page.get_attribute("[data-testid=runs-new-run]", "href") == f"/runs/new?worker={MOCKONLY}"
    page.reload()
    page.wait_for_function("document.querySelectorAll('[data-testid=run-row]').length === 2", timeout=POLL)
    assert page.input_value("[data-testid=runs-filter-worker]") == MOCKONLY
    assert page.get_attribute("[data-testid=runs-filter-ended]", "aria-pressed") == "true"
    no_sideways_scroll(page, width)
    print(f"  ✓ {width}px: Active, Ended and the worker filter are in the URL and survive a reload")
    ctx.close()


def check_empty(browser, width):
    with lock:
        RUNS.clear()
    ctx, page = open_page(browser, width, "/runs", "[data-testid=runs-empty]")
    page.wait_for_timeout(500)
    assert page.locator("[data-testid=runs-empty-no-worker]").count() == 0
    assert "supervised run" in page.inner_text("[data-testid=runs-empty]")
    assert page.get_attribute("[data-testid=runs-empty-new-run]", "href") == "/runs/new"
    ctx.close()
    print(f"  ✓ {width}px: no runs: what a run is, and New run")

    with lock:
        saved = copy.deepcopy(WORKERS)
        WORKERS[:] = [w for w in WORKERS if w["id"] in (OFF, DOWN)]
    try:
        ctx, page = open_page(browser, width, "/runs", "[data-testid=runs-empty-no-worker]")
        assert "ro-worker runs on" in page.inner_text("[data-testid=runs-empty-command]")
        assert page.locator(f"[data-testid=runs-empty-no-worker] a[href='/workers/{OFF}?tab=details']").count() == 1
        no_sideways_scroll(page, width)
        ctx.close()
    finally:
        with lock:
            WORKERS[:] = saved
    print(f"  ✓ {width}px: no worker takes runs: it says so, with ro-worker runs on")


def worker_radio(page, name):
    return page.locator("[data-testid=new-run-worker]", has_text=name).locator("input[type=radio]")


def agent_radio(page, label):
    return page.locator("[data-testid=new-run-agent]", has_text=label).locator("input[type=radio]")


def check_form(browser, width):
    with lock:
        RUNS[:] = seed_runs()
        posts.clear()
    # ?worker= chooses vps: on, without a run user, so the mock agent only.
    ctx, page = open_page(browser, width, f"/runs/new?worker={MOCKONLY}", "[data-testid=new-run-form]")
    page.wait_for_selector("[data-testid=new-run-agent]", timeout=POLL)
    assert worker_radio(page, "vps").is_checked()
    assert worker_radio(page, "laptop").is_enabled()
    pi = page.locator("[data-testid=new-run-worker]", has_text="pi")
    assert worker_radio(page, "pi").is_disabled()
    assert "Supervised runs are off" in pi.inner_text()
    assert worker_radio(page, "old-mac").is_disabled()
    assert "Offline" in page.locator("[data-testid=new-run-worker]", has_text="old-mac").inner_text()
    assert agent_radio(page, "Mock").is_checked()
    assert agent_radio(page, "Claude Code").is_disabled()
    assert agent_radio(page, "Codex").is_disabled()
    assert "sudo ro-worker setup-run-user" in page.inner_text("[data-testid=new-run-agent-fix]")
    assert "advisory" in page.inner_text("[data-testid=new-run-advisory]")
    assert page.inner_text("[data-testid=new-run-isolation]") == HOST_ISO["label"]
    print(f"  ✓ {width}px: ?worker= chooses vps; pi and old-mac disabled with why; mock agent only")

    # laptop: a run user, Claude Code first, its latest folder filled in.
    worker_radio(page, "laptop").check()
    page.wait_for_function(f"document.getElementById('run-repo').value === '{HOME}/projects/web'", timeout=POLL)
    assert agent_radio(page, "Claude Code").is_checked()
    assert page.locator("[data-testid=new-run-agent]", has_text="Mock").count() == 0
    assert page.locator("[data-testid=new-run-advisory]").count() == 0
    chips = page.locator("[data-testid=new-run-recent-folder]")
    assert [chips.nth(i).inner_text() for i in range(chips.count())] == ["web", "api"]
    chips.nth(1).click()
    assert page.input_value("#run-repo") == f"{HOME}/projects/api"
    assert page.input_value("#run-base") == "main"
    print(f"  ✓ {width}px: laptop: Claude Code, recent folders web then api")

    # No task: said under Task, nothing sent.
    page.click("[data-testid=new-run-start]")
    page.wait_for_selector("[data-testid=run-error-task]", timeout=5000)
    assert len(posts) == 0

    # A 422 goes under the field its detail names.
    page.fill("#run-task", "Fix the failing date test\nin lib/format.test.ts")
    page.fill("#run-base", "")
    page.click("[data-testid=new-run-start]")
    err = page.locator("[data-testid=run-error-base]")
    err.wait_for(timeout=POLL)
    assert "base ref is required" in err.inner_text(), err.inner_text()
    assert page.get_attribute("#run-base", "aria-invalid") == "true"
    assert "run-base-error" in page.get_attribute("#run-base", "aria-describedby")
    print(f"  ✓ {width}px: 422 invalid_run shown under Start from")

    # A 409 worker_offline goes under Worker.
    page.fill("#run-base", "main")
    with lock:
        post_mode[:] = ["offline"]
    page.click("[data-testid=new-run-start]")
    err = page.locator("[data-testid=run-error-worker]")
    err.wait_for(timeout=POLL)
    assert "the worker is not connected" in err.inner_text()
    assert page.locator("[data-testid=run-error-base]").count() == 0
    print(f"  ✓ {width}px: 409 worker_offline shown under Worker")

    # Limits fold away; opened, they are sent in seconds.
    page.click("[data-testid=new-run-limits]")
    page.fill("#run-wall-clock", "45")
    page.fill("#run-token-limit", "200000")
    page.check("[data-testid=new-run-policy]:has-text('Read only') input")

    # Start: the button stays disabled while the POST is out, which is sent once.
    with lock:
        posts.clear()
    page.click("[data-testid=new-run-start]")
    page.wait_for_function("document.querySelector('[data-testid=new-run-start]').disabled", timeout=1000)
    page.locator("[data-testid=new-run-start]").click(force=True, timeout=1000)
    page.wait_for_url(re.compile(r".*/runs/arun_[0-9a-z]{26}$"), timeout=POLL)
    with lock:
        assert len(posts) == 1, posts
        body = posts[0]
    assert body == {
        "worker_id": ON,
        "agent_type": "claude-code",
        "repo_path": f"{HOME}/projects/api",
        "base_ref": "main",
        "task": "Fix the failing date test\nin lib/format.test.ts",
        "policy": "read-only",
        "wall_clock_seconds": 2700,
        "token_limit": 200000,
    }, body
    print(f"  ✓ {width}px: Start run disabled in flight, one POST, then /runs/{{id}}")
    ctx.close()

    # isolation_unavailable goes under Agent (a real agent sent for a worker without a run user).
    # The form saw a run user; the worker lost it before Start.
    with lock:
        WORKERS[1]["supervised_runs"]["run_user"] = True
    try:
        ctx, page = open_page(browser, width, f"/runs/new?worker={MOCKONLY}", "[data-testid=new-run-agent]")
        assert agent_radio(page, "Claude Code").is_checked()
        with lock:
            WORKERS[1]["supervised_runs"]["run_user"] = False
        page.fill("#run-task", "Try it")
        page.fill("#run-repo", "/srv/app")
        page.click("[data-testid=new-run-start]")
        err = page.locator("[data-testid=run-error-agent]")
        err.wait_for(timeout=POLL)
        assert "sudo ro-worker setup-run-user" in err.inner_text()
        no_sideways_scroll(page, width)
        ctx.close()
    finally:
        with lock:
            WORKERS[1]["supervised_runs"]["run_user"] = False
    print(f"  ✓ {width}px: 409 isolation_unavailable shown under Agent")


def check_details(browser, width):
    cases = [
        (ON, "on", "On"),
        (MOCKONLY, "no_run_user", "mock agent only"),
        (OFF, "off", "Off"),
        (DOWN, "offline", "offline"),
    ]
    for wid, offer, word in cases:
        ctx, page = open_page(browser, width, f"/workers/{wid}?tab=details", "[data-testid=supervised-runs]")
        section = page.locator("[data-testid=supervised-runs]")
        assert section.get_attribute("data-offer") == offer, (wid, section.get_attribute("data-offer"))
        assert word.lower() in page.inner_text("[data-testid=supervised-runs-state]").lower()
        new_run = page.locator("[data-testid=supervised-runs-new-run]")
        if offer in ("on", "no_run_user"):
            assert new_run.get_attribute("href") == f"/runs/new?worker={wid}"
        else:
            assert new_run.is_disabled()
        if offer == "off":
            assert page.inner_text("[data-testid=supervised-runs-command] code") == "ro-worker runs on"
            page.click("[data-testid=supervised-runs-command-copy]")
            page.wait_for_selector("[data-testid=supervised-runs-command-copy]:has-text('Copied')", timeout=5000)
        if offer == "no_run_user":
            assert page.inner_text("[data-testid=supervised-runs-fix] code") == "sudo ro-worker setup-run-user"
        no_sideways_scroll(page, width)
        if offer == "on":
            new_run.click()
            page.wait_for_url(f"{BASE}/runs/new?worker={ON}", timeout=POLL)
            page.wait_for_selector("[data-testid=new-run-agent]", timeout=POLL)
            assert worker_radio(page, "laptop").is_checked()
        ctx.close()
    print(f"  ✓ {width}px: Details: on, mock only with the fix, off with ro-worker runs on, offline; New run")


def main():
    print(f"[1/4] Starting mock control plane on 127.0.0.1:{MOCK_PORT}...")
    server = http.server.ThreadingHTTPServer(("127.0.0.1", MOCK_PORT), Mock)
    threading.Thread(target=server.serve_forever, daemon=True).start()
    threading.Thread(target=run_stream_server, daemon=True).start()
    if not stream_up.wait(10):
        sys.exit(f"The stream server could not listen on 127.0.0.1:{STREAM_PORT}")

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

        print(f"[3/4] Running runs list and New run checks against {BASE}...")
        with sync_playwright() as p:
            browser = p.chromium.launch(headless=True)
            for width in (1280, 390):
                check_list(browser, width)
                check_empty(browser, width)
                check_form(browser, width)
                check_details(browser, width)
            browser.close()
        print("[4/4] ALL RUNS LIST AND NEW RUN CHECKS PASSED")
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
