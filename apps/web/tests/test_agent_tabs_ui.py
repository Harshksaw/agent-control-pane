"""Agent tabs on a worker's page (D-035, spec §4.9 and §7, task P8).

The mock control plane checks commands as the real one does (the same 409
and 422 codes) and answers 202 with a pending request. The test plays the
worker: it carries out a request, refuses it, or lets an agent exit, and the
page sees the result in its next poll, as it would for real. Terminal
streams go to a local WebSocket server that holds them open, so a stream
closes only when the page closes it.

Build first (`pnpm build` in apps/web), then `python3 tests/test_agent_tabs_ui.py`.
"""

import asyncio
import atexit
import http.server
import json
import os
import pathlib
import random
import signal
import string
import subprocess
import sys
import threading
import time
import urllib.request
from datetime import datetime, timezone
from urllib.parse import urlparse

from playwright.sync_api import sync_playwright
from websockets.asyncio.server import serve

MOCK_PORT = 8599
WEB_PORT = 3599
STREAM_PORT = 8598
HOME = "/home/ro-agent"
SHOP = f"{HOME}/projects/shop-api"
WEBSITE = f"{HOME}/projects/website"
BLOG = f"{HOME}/projects/blog"
NOPE_DETAIL = (
    'not a folder agents may run in: "/home/ro-agent/projects/nope": '
    "lstat /home/ro-agent/projects/nope: no such file or directory"
)

lock = threading.Lock()


def now(ago=0):
    return datetime.fromtimestamp(time.time() - ago, timezone.utc).isoformat().replace("+00:00", "Z")


def new_id(prefix):
    return prefix + "".join(random.choices(string.digits + string.ascii_lowercase, k=26))


def worker(wid, name, status="online", parallel=True, agents=("claude-code", "codex"), max_sessions=3):
    return {
        "id": wid,
        "display_name": name,
        "host_name": name,
        "name": None,
        "icon": {"glyph": "server", "color": "sky"},
        "tags": [],
        "notes": None,
        "status": status,
        "os": "linux",
        "architecture": "arm64",
        "worker_version": "v0.4.0" if parallel else "v0.3.0",
        "capabilities": {
            "agents": list(agents),
            "features": ["pty", "tmux", "parallel_terminals"] if parallel else ["pty", "tmux"],
            "cpu_count": 4,
            "memory_bytes": 8589934592,
        },
        "first_seen_at": "2026-10-20T08:00:00Z",
        "last_connected_at": "2026-10-24T08:00:00Z",
        "session": {
            "id": new_id("wsess_"),
            "protocol_version": "1",
            "started_at": "2026-10-24T08:00:00Z",
            "last_heartbeat_at": now(),
            "ended_at": None,
        },
        "_parallel": parallel,
        "_max": max_sessions if parallel else None,
    }


def session(tmux, slot, agent, folder, started=None, request_id=""):
    return {
        "id": new_id("tsess_"),
        "tmux_name": tmux,
        "slot": slot,
        "agent_type": agent,
        "workspace_dir": folder,
        "status": "running",
        "start_request_id": request_id,
        "started_at": started or now(),
        "ended_at": None,
    }


# The worker's folder list, in its order: the workspace, then git repositories, then the rest.
PROJECTS = {
    "root": HOME,
    "truncated": False,
    "items": [
        {"path": f"{HOME}/ro-workspace", "git": False},
        {"path": BLOG, "git": True},
        {"path": SHOP, "git": True},
        {"path": WEBSITE, "git": True},
        {"path": f"{HOME}/notes", "git": False},
        {"path": f"{HOME}/projects", "git": False},
    ],
}

workers = {
    "worker_tabs": worker("worker_tabs", "build-box"),
    "worker_old": worker("worker_old", "old-box", parallel=False, agents=("claude-code",)),
}
sessions = {
    "worker_tabs": [session("ro-main", "main", "claude-code", SHOP, "2026-10-24T08:00:05Z")],
    "worker_old": [session("ro-main", "main", "claude-code", f"{HOME}/ro-workspace", "2026-10-24T08:00:05Z")],
}
requests = {"worker_tabs": [], "worker_old": []}
posts = []  # (path, body) as the page sent them


def expand(directory):
    if directory == "~" or directory.startswith("~/"):
        return HOME + directory[1:]
    return directory


def overlaps(a, b):
    a, b = a.rstrip("/") or "/", b.rstrip("/") or "/"
    return a == b or a.startswith(b + "/") or b.startswith(a + "/")


def live(wid):
    return [s for s in sessions[wid] if s["status"] == "running"]


def latest_in(wid, tmux):
    same = [s for s in sessions[wid] if s["tmux_name"] == tmux]
    running = [s for s in same if s["status"] == "running"]
    if running:
        return running[0]
    return max(same, key=lambda s: s["ended_at"] or "", default=None)


def problem(handler, status, code, detail=""):
    body = {"type": "about:blank", "title": "x", "status": status, "code": code, "detail": detail}
    handler.send_response(status)
    handler.send_header("Content-Type", "application/problem+json")
    handler.end_headers()
    handler.wfile.write(json.dumps(body).encode())


def owner_of(session_id):
    for wid, list_ in sessions.items():
        for s in list_:
            if s["id"] == session_id:
                return wid, s
    return None, None


def pending_creates(wid):
    n = 0
    for r in requests[wid]:
        if r["state"] != "pending":
            continue
        if r["kind"] == "start":
            n += 1
        elif r["kind"] == "restart":
            _, s = owner_of(r["session_id"])
            if s and s["status"] == "exited":
                n += 1
    return n


def valid_directory(d):
    return d != "" and (d == "~" or d.startswith("~/") or d.startswith("/"))


def new_request(wid, kind, agent="", directory="", session_id="", tmux=""):
    r = {
        "id": new_id("treq_"),
        "kind": kind,
        "agent_type": agent,
        "directory": directory,
        "session_id": session_id,
        "tmux_name": tmux,
        "state": "pending",
        "reason": "",
        "detail": "",
        "at": now(),
    }
    requests[wid].append(r)
    return r


# ---- the worker, played by the test ------------------------------------------


def request_by(predicate, wait_s=10):
    """The first request that matches, waiting for the page's POST to arrive."""
    deadline = time.time() + wait_s
    while True:
        with lock:
            for list_ in requests.values():
                for r in list_:
                    if predicate(r):
                        return r
        if time.time() > deadline:
            raise AssertionError("no such request")
        time.sleep(0.05)


def complete(request_id, started_ago=0):
    """Carries out a request as the worker would, and announces the result."""
    with lock:
        for wid, list_ in requests.items():
            for r in list_:
                if r["id"] != request_id:
                    continue
                list_.remove(r)
                if r["kind"] == "start":
                    tmux = "ro-" + "".join(random.choices("abcdefghijklmnopqrstuvwxyz234567", k=4))
                    s = session(tmux, "extra", r["agent_type"], expand(r["directory"]), now(started_ago), r["id"])
                    sessions[wid].insert(0, s)
                    return s
                _, old = owner_of(r["session_id"])
                if old["status"] == "running":
                    old["status"], old["ended_at"] = "exited", now()
                if r["kind"] == "end":
                    return old
                s = session(old["tmux_name"], old["slot"], r["agent_type"],
                            expand(r["directory"]) if r["directory"] else old["workspace_dir"],
                            request_id=r["id"])
                sessions[wid].insert(0, s)
                return s
    raise AssertionError(f"no request {request_id}")


def refuse(request_id, reason, detail):
    with lock:
        for list_ in requests.values():
            for r in list_:
                if r["id"] == request_id:
                    r.update(state="refused", reason=reason, detail=detail, at=now())
                    return
    raise AssertionError(f"no request {request_id}")


def exit_agent(session_id, ended_ago=0):
    """The agent exits by itself."""
    with lock:
        _, s = owner_of(session_id)
        s["status"], s["ended_at"] = "exited", now(ended_ago)


# ---- the control plane --------------------------------------------------------


class MockControlPlaneHandler(http.server.BaseHTTPRequestHandler):
    def log_message(self, format, *args):
        pass

    def json(self, status, body):
        self.send_response(status)
        self.send_header("Content-Type", "application/json")
        self.end_headers()
        self.wfile.write(json.dumps(body).encode())

    def public(self, w, detail=False):
        out = {k: v for k, v in w.items() if not k.startswith("_")}
        if detail:
            online = w["status"] == "online"
            out["terminal_requests"] = requests[w["id"]]
            out["projects"] = PROJECTS if online and w["_parallel"] else None
            out["max_terminal_sessions"] = w["_max"] if online else None
        return out

    def do_GET(self):
        path = urlparse(self.path).path
        with lock:
            if path == "/api/v1/auth/me":
                return self.json(200, {"id": "acct_01", "email": "owner@example.com"})
            if path == "/api/v1/system/status":
                return self.json(200, {
                    "control_plane": {"status": "ok"},
                    "database": {"status": "ok"},
                    "context_engine": {"status": "ok"},
                    "workers": {"total": len(workers), "online": len(workers)},
                })
            if path == "/api/v1/workers":
                return self.json(200, {"workers": [self.public(w) for w in workers.values()]})
            parts = path.split("/")
            if path.startswith("/api/v1/workers/") and len(parts) >= 5 and parts[4] in workers:
                wid = parts[4]
                if path.endswith("/files") or path.endswith("/files/content"):
                    # The file browser is test_file_browser_ui's; these workers predate it.
                    self.send_response(409)
                    self.send_header("Content-Type", "application/problem+json")
                    self.end_headers()
                    self.wfile.write(json.dumps({"type": "about:blank", "title": "Conflict", "status": 409, "code": "not_supported"}).encode())
                    return
                if path.endswith("/sessions"):
                    ordered = sorted(sessions[wid], key=lambda s: s["started_at"], reverse=True)
                    return self.json(200, {"sessions": ordered})
                return self.json(200, self.public(workers[wid], detail=True))
        self.send_response(404)
        self.end_headers()

    def do_POST(self):
        path = urlparse(self.path).path
        length = int(self.headers.get("Content-Length", 0) or 0)
        body = json.loads(self.rfile.read(length) or b"{}") if length else None
        parts = path.split("/")
        with lock:
            posts.append((path, body))
            if path.startswith("/api/v1/workers/") and path.endswith("/terminals"):
                return self.start(parts[4], body)
            if path.startswith("/api/v1/sessions/") and path.endswith("/restart"):
                return self.restart(parts[4], body)
            if path.startswith("/api/v1/sessions/") and path.endswith("/end"):
                return self.end(parts[4])
        self.send_response(404)
        self.end_headers()

    def ready(self, wid, agent):
        w = workers[wid]
        if w["status"] != "online":
            return problem(self, 409, "worker_offline", "the worker is not connected") or False
        if not w["_parallel"]:
            return problem(self, 409, "not_supported", "update it") or False
        if agent not in w["capabilities"]["agents"]:
            return problem(self, 422, "agent_not_installed", "not installed") or False
        return True

    def folder_free(self, wid, directory, except_id=""):
        if directory.startswith("/"):
            for s in live(wid):
                if s["id"] != except_id and overlaps(s["workspace_dir"], directory):
                    problem(self, 409, "folder_in_use", f"{s['agent_type']} runs in {s['workspace_dir']}")
                    return False
        return True

    def start(self, wid, body):
        if wid not in workers:
            return problem(self, 404, "not_found")
        directory, agent = body.get("directory", ""), body.get("agent_type", "")
        if not valid_directory(directory):
            return problem(self, 422, "invalid_directory", "the folder must be absolute or start with ~/")
        if not self.ready(wid, agent) or not self.folder_free(wid, directory):
            return
        if any(r["state"] == "pending" and r["tmux_name"] == "" for r in requests[wid]):
            return problem(self, 409, "busy")
        if len(live(wid)) + pending_creates(wid) >= workers[wid]["_max"]:
            return problem(self, 409, "limit_reached")
        self.json(202, {"request": new_request(wid, "start", agent, directory)})

    def restart(self, sid, body):
        wid, s = owner_of(sid)
        if s is None:
            return problem(self, 404, "not_found")
        agent, directory = body.get("agent_type", ""), body.get("directory", "")
        if directory and not valid_directory(directory):
            return problem(self, 422, "invalid_directory")
        if not self.ready(wid, agent):
            return
        if s["status"] != "running" and latest_in(wid, s["tmux_name"])["id"] != sid:
            return problem(self, 409, "not_live")
        if any(r["state"] == "pending" and r["tmux_name"] == s["tmux_name"] for r in requests[wid]):
            return problem(self, 409, "busy")
        if not self.folder_free(wid, expand(directory) if directory else s["workspace_dir"], sid):
            return
        creates = s["status"] != "running"
        if creates and len(live(wid)) + pending_creates(wid) >= workers[wid]["_max"]:
            return problem(self, 409, "limit_reached")
        sent = directory or (s["workspace_dir"] if creates else "")
        self.json(202, {"request": new_request(wid, "restart", agent, sent, sid, s["tmux_name"])})

    def end(self, sid):
        wid, s = owner_of(sid)
        if s is None:
            return problem(self, 404, "not_found")
        if s["status"] != "running":
            return problem(self, 409, "not_live")
        if workers[wid]["status"] != "online":
            return problem(self, 409, "worker_offline")
        if any(r["state"] == "pending" and r["tmux_name"] == s["tmux_name"] for r in requests[wid]):
            return problem(self, 409, "busy")
        self.json(202, {"request": new_request(wid, "end", "", "", sid, s["tmux_name"])})


def run_mock_server():
    server = http.server.ThreadingHTTPServer(("127.0.0.1", MOCK_PORT), MockControlPlaneHandler)
    server.serve_forever()


# The streams run_stream_server accepted (open to the page) and saw closed, by path.
streams = {"opened": [], "closed": []}
stream_server_up = threading.Event()
stream_server_error = []


def run_stream_server():
    """Holds each terminal stream open, sending nothing, until the page closes it."""

    async def hold(conn):
        path = conn.request.path
        with lock:
            streams["opened"].append(path)
        try:
            await conn.wait_closed()
        finally:
            with lock:
                streams["closed"].append(path)

    async def forever():
        async with serve(hold, "127.0.0.1", STREAM_PORT):
            stream_server_up.set()
            await asyncio.Future()

    try:
        asyncio.run(forever())
    except Exception as e:  # a taken port, say: main() stops the test
        stream_server_error.append(e)
        stream_server_up.set()


def start_stream_server():
    threading.Thread(target=run_stream_server, daemon=True).start()
    stream_server_up.wait(10)
    if stream_server_error or not stream_server_up.is_set():
        sys.exit(f"The stream server could not listen on 127.0.0.1:{STREAM_PORT}: {stream_server_error}")


# Points the page's terminal sockets at run_stream_server, so a stream stays
# open until the page closes it, as with a real control plane.
REDIRECT_STREAM = """(() => {
  const Real = window.WebSocket;
  window.WebSocket = class extends Real {
    constructor(url, protocols) {
      super(String(url).replace(/^wss?:\\/\\/[^/]+\\/api\\/v1\\/sessions\\//,
        "ws://127.0.0.1:%d/api/v1/sessions/"), protocols);
    }
  };
})()""" % STREAM_PORT


# ---- the checks ------------------------------------------------------------------

BASE = f"http://127.0.0.1:{WEB_PORT}"
POLL = 15000  # ms: a 5 s poll, twice over, with room


def tab(page, folder):
    return page.locator(f"[data-testid=agent-tab]:has-text('{folder}')")


def selected_key(page):
    return page.get_attribute("[data-testid=agent-tab][aria-selected=true]", "data-tab-key")


def wait_mounted(page, sess, ws_urls, since):
    """The panel shows this session's terminal, and its stream was opened."""
    page.wait_for_selector(f"[data-testid=agent-panel][data-session-id='{sess['id']}'] .xterm", timeout=POLL)
    deadline = time.time() + 10
    while not any(sess["id"] in u for u in ws_urls[since:]):
        assert time.time() < deadline, f"no stream opened for {sess['id']}: {ws_urls[since:]}"
        page.wait_for_timeout(100)


def wait_closed(page, sess, ws_urls, ws_closed):
    """
    The session's stream was open, and every stream this page opened for it
    has been closed by the page, and stays closed.
    """
    def count(urls):
        return sum(sess["id"] in u for u in urls)

    def served(kind):
        with lock:
            return count(streams[kind])

    assert served("opened") >= 1, f"no stream for {sess['id']} was ever open, so its closing proves nothing"
    deadline = time.time() + 10
    while count(ws_closed) < count(ws_urls) or served("closed") < served("opened"):
        assert time.time() < deadline, (
            f"a stream for {sess['id']} is still open: page {count(ws_urls)} opened, {count(ws_closed)} closed;"
            f" server {served('opened')} opened, {served('closed')} closed"
        )
        page.wait_for_timeout(100)
    opened = count(ws_urls)
    page.wait_for_timeout(1500)
    assert count(ws_urls) == opened, f"a stream for {sess['id']} was opened again after its tab was left"


def last_post():
    with lock:
        return posts[-1]


def check_desktop(browser):
    ctx = browser.new_context(
        viewport={"width": 1280, "height": 800},
        extra_http_headers={"Cookie": "ro_session=valid_session"},
    )
    page = ctx.new_page()
    ws_urls = []
    ws_closed = []
    page.add_init_script(REDIRECT_STREAM)

    def opened(ws):
        ws_urls.append(ws.url)
        ws.on("close", lambda _: ws_closed.append(ws.url))

    page.on("websocket", opened)
    errors = []
    page.on("pageerror", lambda e: errors.append(str(e)))
    main = sessions["worker_tabs"][0]

    print("  1. The main tab, and the + Agent dialog...")
    page.goto(f"{BASE}/workers/worker_tabs")
    wait_mounted(page, main, ws_urls, 0)
    assert page.get_attribute("[data-testid=agent-tab][aria-selected=true]", "data-tab-key") == "ro-main"
    assert "shop-api · Claude Code" in page.inner_text("[data-testid=agent-tab][aria-selected=true]")
    assert page.get_attribute("[data-testid=agent-tab][aria-selected=true]", "title") == f"Claude Code in {SHOP}"
    assert page.get_by_role("button", name="Start another agent", exact=True).count() == 1
    page.click("[data-testid=add-agent-button]")
    page.wait_for_selector("[data-testid=start-agent-dialog]")
    print("  ✓ One tab per live agent, the folder's last segment shown, its path in the tooltip")

    # An agent that is not installed is offered, disabled, with where to get it.
    opencode = page.locator("[data-testid=agent-option-opencode]")
    assert opencode.locator("input").is_disabled()
    assert "Not installed on this machine" in opencode.inner_text()
    assert opencode.locator("a").get_attribute("href") == "/install#agents"
    with ctx.expect_page() as guide:
        opencode.locator("a").click()
    guide.value.wait_for_selector("#agents:has-text('restart the worker daemon')")
    assert "systemctl --user -M ro-agent@ restart ro-worker" in guide.value.inner_text("#agents")
    guide.value.close()
    assert page.is_visible("[data-testid=start-agent-dialog]"), "the dialog stays open"
    print("  ✓ OpenCode, not installed, is disabled and links to /install#agents, in a new tab")

    # Git repositories first, the free ones before the taken; a folder in use,
    # or around one, is disabled and names the agent.
    paths = page.eval_on_selector_all("[data-testid=folder-option]", "els => els.map(e => e.dataset.path)")
    assert paths == [BLOG, WEBSITE, SHOP, f"{HOME}/ro-workspace", f"{HOME}/notes", f"{HOME}/projects"], paths
    shop = page.locator(f"[data-testid=folder-option][data-path='{SHOP}']")
    assert shop.locator("input").is_disabled()
    assert "Claude Code is running here" in shop.inner_text()
    around = page.locator(f"[data-testid=folder-option][data-path='{HOME}/projects']")
    assert "Claude Code is running in shop-api" in around.inner_text()
    shop.click(force=True)  # Playwright itself refuses: the radio is disabled.
    assert not shop.locator("input").is_checked()
    assert page.is_disabled("[data-testid=start-agent-submit]"), "a busy folder cannot be chosen"
    # Enter in the search box never starts the agent, even with a folder
    # chosen that the search has filtered out of view; one free match is chosen.
    page.click("[data-testid=agent-option-codex]")
    page.click(f"[data-testid=folder-option][data-path='{BLOG}']")
    count = len(posts)
    page.fill("[data-testid=folder-search]", "web")
    assert page.eval_on_selector_all("[data-testid=folder-option]", "els => els.map(e => e.dataset.path)") == [WEBSITE]
    page.press("[data-testid=folder-search]", "Enter")
    page.wait_for_timeout(500)
    assert len(posts) == count, f"Enter in the search box sent {posts[count:]}"
    assert page.is_visible("[data-testid=start-agent-dialog]"), "the dialog stays open"
    assert page.locator(f"[data-testid=folder-option][data-path='{WEBSITE}'] input").is_checked()
    page.fill("[data-testid=folder-search]", "projects")
    page.press("[data-testid=folder-search]", "Enter")
    page.wait_for_timeout(300)
    assert len(posts) == count and page.is_visible("[data-testid=start-agent-dialog]")
    page.fill("[data-testid=folder-search]", "web")
    print("  ✓ Git repositories first, free before taken; the busy folder and the one around it are disabled and named")
    print("  ✓ Enter in Search folders never starts the agent; it chooses the one free match")

    print("  2. Start Codex in website, then switch tabs...")
    page.click("[data-testid=agent-option-codex]")
    page.click(f"[data-testid=folder-option][data-path='{WEBSITE}']")
    page.click("[data-testid=start-agent-submit]")
    page.wait_for_selector("[data-testid=start-agent-dialog]", state="hidden")
    assert last_post() == ("/api/v1/workers/worker_tabs/terminals", {"agent_type": "codex", "directory": WEBSITE}), last_post()
    pending = page.locator("[data-testid=agent-tab][aria-selected=true]")
    assert pending.get_attribute("data-state") == "pending"
    page.wait_for_selector("[data-testid=agent-starting]:has-text('Starting Codex in website…')")
    assert page.inner_text("[data-testid=header-agent-note]") == "starting…", "not idle: not running yet"
    assert page.is_disabled("[data-testid=add-agent-button]"), "one new tab at a time"
    # "+ Agent" comes right after the tabs, not at the far end.
    last = page.locator("[data-testid=agent-tab]").last.bounding_box()
    add = page.locator("[data-testid=add-agent-button]").bounding_box()
    assert 0 < add["x"] - (last["x"] + last["width"]) < 60, (last, add)
    start = request_by(lambda r: r["kind"] == "start" and r["directory"] == WEBSITE)
    since = len(ws_urls)
    codex = complete(start["id"])
    page.wait_for_selector("[data-testid=agent-tab][data-state=live]:has-text('website')", timeout=POLL)
    assert selected_key(page) == codex["tmux_name"], "the new tab stays selected"
    wait_mounted(page, codex, ws_urls, since)
    keys = page.eval_on_selector_all("[data-testid=agent-tab]", "els => els.map(e => e.dataset.tabKey)")
    assert keys == ["ro-main", codex["tmux_name"]], keys
    print("  ✓ Starting… until the worker reports it; then its own tab, selected, with its terminal")

    since = len(ws_urls)
    tab(page, "shop-api").click()
    wait_mounted(page, main, ws_urls, since)
    wait_closed(page, codex, ws_urls, ws_closed)
    assert page.inner_text("[data-testid=workspace-header]").count("Claude Code") >= 1
    since = len(ws_urls)
    tab(page, "website").click()
    wait_mounted(page, codex, ws_urls, since)
    wait_closed(page, main, ws_urls, ws_closed)
    assert "Codex" in page.inner_text("[data-testid=workspace-header]")
    # A tab in the background has no terminal open here, so no fresh activity:
    # a neutral running dot, not a stale idle or working one.
    assert tab(page, "shop-api").locator("[data-testid=agent-tab-running]").count() == 1
    print("  ✓ Selecting a tab mounts that session's terminal and closes the other's stream; the header follows it")

    # The tablist holds only tabs; arrows move between them, Enter selects.
    roles = page.eval_on_selector_all("[data-testid=agent-tabs] > *", "els => els.map(e => e.getAttribute('role'))")
    assert roles == ["tab", "tab"], roles
    assert page.locator("[data-testid=agent-tabs] [data-testid=agent-menu-button]").count() == 0
    tab(page, "website").focus()
    page.keyboard.press("ArrowLeft")
    assert page.evaluate("document.activeElement.dataset.tabKey") == "ro-main"
    assert selected_key(page) == codex["tmux_name"], "arrowing does not select"
    page.keyboard.press("ArrowLeft")
    assert page.evaluate("document.activeElement.dataset.tabKey") == codex["tmux_name"], "it wraps"
    page.keyboard.press("Home")
    since = len(ws_urls)
    page.keyboard.press("Enter")
    wait_mounted(page, main, ws_urls, since)
    since = len(ws_urls)
    tab(page, "website").click()
    wait_mounted(page, codex, ws_urls, since)
    print("  ✓ Only tabs in the tablist; arrow keys move, Enter selects")

    print("  3. A typed path refused inline...")
    page.click("[data-testid=add-agent-button]")
    page.click("[data-testid=agent-option-codex]")
    page.click("[data-testid=folder-option-typed]")
    page.fill("[data-testid=typed-path-input]", "projects/nope")
    assert page.inner_text("[data-testid=typed-path-help]") == "Use an absolute path, or one starting with ~/"
    assert page.is_disabled("[data-testid=start-agent-submit]")
    page.fill("[data-testid=typed-path-input]", "~/projects/nope")
    page.click("[data-testid=start-agent-submit]")
    page.wait_for_selector("[data-testid=start-agent-dialog]", state="hidden")
    assert last_post()[1] == {"agent_type": "codex", "directory": "~/projects/nope"}, last_post()
    nope = request_by(lambda r: r["directory"] == "~/projects/nope")
    refuse(nope["id"], "bad_directory", NOPE_DETAIL)
    page.wait_for_selector("[data-testid=agent-tab][data-state=refused]", timeout=POLL)
    assert selected_key(page) == f"new:{nope['id']}"
    assert page.inner_text("[data-testid=agent-refusal-detail]") == NOPE_DETAIL
    assert "Codex could not start in nope" in page.inner_text("[data-testid=agent-refusal]")
    assert page.inner_text("[data-testid=header-agent-note]") == "not started"
    print("  ✓ The worker's refusal shows inline where the terminal would be, in its own words")

    # A malformed path the control plane refuses stays in the dialog.
    page.click("[data-testid=agent-retry]")
    page.wait_for_selector("[data-testid=start-agent-dialog]")
    assert page.input_value("[data-testid=typed-path-input]") == "~/projects/nope", "Try again keeps the path"
    assert page.locator("[data-testid=agent-tab][data-state=refused]").count() == 0, "the refused tab closed"
    page.fill("[data-testid=typed-path-input]", f"{WEBSITE}/src")
    page.click("[data-testid=start-agent-submit]")
    page.wait_for_selector("[data-testid=start-agent-error]")
    assert "Another agent is already running in that folder" in page.inner_text("[data-testid=start-agent-error]")
    assert page.is_visible("[data-testid=start-agent-dialog]")
    page.keyboard.press("Escape")
    page.wait_for_selector("[data-testid=start-agent-dialog]", state="hidden")
    print("  ✓ Try again reopens the dialog with the path; a 409 from the control plane stays in it")

    # The control plane still lists the refusal; dismissed here, it stays dismissed.
    page.reload()
    page.wait_for_selector("[data-testid=agent-tab][data-state=live]:has-text('website')", timeout=POLL)
    page.wait_for_timeout(500)
    assert page.locator("[data-testid=agent-tab][data-state=refused]").count() == 0
    print("  ✓ A dismissed refusal stays dismissed after a reload")

    print("  4. Change an agent...")
    tab(page, "website").click()
    page.click("[data-testid=agent-menu-button]")
    page.click("[data-testid=agent-menu-change-agent]")
    item = page.locator("[data-testid=agent-menu-agent-opencode]")
    assert item.get_attribute("aria-disabled") == "true"
    assert "Not installed on this machine" in item.inner_text()
    assert page.get_attribute("[data-testid=agent-menu-agent-codex]", "aria-disabled") == "true"
    page.click("[data-testid=agent-menu-agent-claude-code]")
    page.wait_for_selector("[data-testid=confirm-agent-dialog]")
    assert page.is_visible("text=Switch this tab to Claude Code?")
    assert page.inner_text("[data-testid=confirm-agent-text]") == (
        "The current Codex conversation and its terminal history end. "
        f"Files in {WEBSITE}, including uncommitted changes, stay. "
        "To carry context over, ask the agent to write a handoff note first."
    ), page.inner_text("[data-testid=confirm-agent-text]")
    page.click("[data-testid=confirm-agent-button]")
    page.wait_for_selector("[data-testid=confirm-agent-dialog]", state="hidden")
    assert last_post() == (f"/api/v1/sessions/{codex['id']}/restart", {"agent_type": "claude-code"}), last_post()
    page.wait_for_selector("[data-testid=agent-pending]:has-text('Switching to Claude Code…')")
    # While it is pending, every item in the menu is disabled; the keyboard
    # still gets into the menu and out of it with Escape.
    page.focus("[data-testid=agent-menu-button]")
    page.keyboard.press("Enter")
    page.wait_for_selector("[data-testid=agent-menu]")
    assert page.eval_on_selector_all(
        "[data-testid=agent-menu] [role=menuitem]:not([aria-disabled=true])", "els => els.length"
    ) == 0
    page.wait_for_function("document.querySelector('[data-testid=agent-menu]')?.contains(document.activeElement)")
    # With no item to show it, the menu itself shows where focus is (WCAG 2.4.7).
    assert page.evaluate("document.activeElement.dataset.testid") == "agent-menu"
    # The ring is a 2px box-shadow with no offset or blur; the menu's own
    # drop shadow is blurred, so it does not count.
    assert page.evaluate("document.activeElement.matches(':focus-visible')")
    ring = page.evaluate("getComputedStyle(document.activeElement).boxShadow")
    assert "0px 0px 0px 2px" in ring, f"the focused menu shows no focus ring: {ring!r}"
    page.keyboard.press("ArrowDown")
    page.keyboard.press("Escape")
    page.wait_for_selector("[data-testid=agent-menu]", state="detached")
    assert page.evaluate("document.activeElement.dataset.testid") == "agent-menu-button"
    print("  ✓ A menu with every item disabled takes focus, and Escape closes it")
    since = len(ws_urls)
    switched = complete(request_by(lambda r: r["kind"] == "restart" and r["session_id"] == codex["id"])["id"])
    page.wait_for_selector("[data-testid=agent-tab][aria-selected=true]:has-text('website · Claude Code')", timeout=POLL)
    wait_mounted(page, switched, ws_urls, since)
    assert page.locator("[data-testid=agent-pending]").count() == 0
    keys = page.eval_on_selector_all("[data-testid=agent-tab]", "els => els.map(e => e.dataset.tabKey)")
    assert keys == ["ro-main", codex["tmux_name"]], "the tab keeps its place"
    print("  ✓ Asked first with the spec's words; the same tab now runs Claude Code, remounted")

    print("  5. Change folder and Restart ask first and send the right body...")
    count = len(posts)
    page.click("[data-testid=agent-menu-button]")
    page.click("[data-testid=agent-menu-restart]")
    page.wait_for_selector("text=Restart Claude Code?")
    page.click("button:has-text('Cancel')")
    page.wait_for_selector("[data-testid=confirm-agent-dialog]", state="hidden")
    page.click("[data-testid=agent-menu-button]")
    page.click("[data-testid=agent-menu-change-folder]")
    page.wait_for_selector("[data-testid=start-agent-dialog]")
    own = page.locator(f"[data-testid=folder-option][data-path='{WEBSITE}']")
    assert "Its current folder" in own.inner_text() and own.locator("input").is_disabled()
    page.click(f"[data-testid=folder-option][data-path='{BLOG}']")
    page.click("[data-testid=start-agent-submit]")
    page.wait_for_selector("[data-testid=confirm-agent-dialog]")
    assert page.is_visible("text=Switch this tab to blog?")
    assert f"Files in {WEBSITE}, including uncommitted changes, stay." in page.inner_text("[data-testid=confirm-agent-text]")
    page.click("button:has-text('Cancel')")
    page.wait_for_selector("[data-testid=confirm-agent-dialog]", state="hidden")
    assert len(posts) == count, "cancelling sends nothing"

    page.click("[data-testid=agent-menu-button]")
    page.click("[data-testid=agent-menu-change-folder]")
    page.click(f"[data-testid=folder-option][data-path='{BLOG}']")
    page.click("[data-testid=start-agent-submit]")
    page.click("[data-testid=confirm-agent-button]")
    page.wait_for_selector("[data-testid=confirm-agent-dialog]", state="hidden")
    assert last_post() == (
        f"/api/v1/sessions/{switched['id']}/restart",
        {"agent_type": "claude-code", "directory": BLOG},
    ), last_post()
    page.wait_for_selector("[data-testid=agent-pending]:has-text('Moving Claude Code to blog…')")
    since = len(ws_urls)
    moved = complete(request_by(lambda r: r["kind"] == "restart" and r["session_id"] == switched["id"])["id"])
    page.wait_for_selector("[data-testid=agent-tab][aria-selected=true]:has-text('blog')", timeout=POLL)
    wait_mounted(page, moved, ws_urls, since)
    assert selected_key(page) == codex["tmux_name"], "the same tab, in another folder"

    page.click("[data-testid=agent-menu-button]")
    page.click("[data-testid=agent-menu-restart]")
    page.wait_for_selector("text=Restart Claude Code?")
    assert f"Files in {BLOG}, including uncommitted changes, stay." in page.inner_text("[data-testid=confirm-agent-text]")
    page.click("[data-testid=confirm-agent-button]")
    page.wait_for_selector("[data-testid=confirm-agent-dialog]", state="hidden")
    assert last_post() == (f"/api/v1/sessions/{moved['id']}/restart", {"agent_type": "claude-code"}), last_post()
    since = len(ws_urls)
    switched = complete(request_by(lambda r: r["kind"] == "restart" and r["session_id"] == moved["id"])["id"])
    wait_mounted(page, switched, ws_urls, since)
    assert switched["workspace_dir"] == BLOG
    print("  ✓ Change folder and Restart confirm, send {agent_type, directory} and {agent_type}; cancelling sends nothing")

    print("  6. End one...")
    page.click("[data-testid=agent-menu-button]")
    page.click("[data-testid=agent-menu-end]")
    page.wait_for_selector("[data-testid=confirm-agent-dialog]")
    assert page.is_visible("text=End Claude Code?")
    assert page.inner_text("[data-testid=confirm-agent-text]") == (
        f"Its conversation and terminal history end. Files in {BLOG} stay."
    )
    page.click("[data-testid=confirm-agent-button]")
    page.wait_for_selector("[data-testid=confirm-agent-dialog]", state="hidden")
    assert last_post() == (f"/api/v1/sessions/{switched['id']}/end", None), last_post()
    page.wait_for_selector("[data-testid=agent-pending]:has-text('Ending Claude Code…')")
    complete(request_by(lambda r: r["kind"] == "end")["id"])
    page.wait_for_function(
        "document.querySelectorAll('[data-testid=agent-tab]').length === 1", timeout=POLL
    )
    assert selected_key(page) == "ro-main", "the main tab is selected again"
    print("  ✓ Ending asks, says the files stay; the tab closes")

    print("  7. An agent that exits by itself keeps its tab, with Start again...")
    page.click("[data-testid=add-agent-button]")
    page.click("[data-testid=agent-option-codex]")
    page.click(f"[data-testid=folder-option][data-path='{BLOG}']")
    page.click("[data-testid=start-agent-submit]")
    # Started two minutes ago and ended one minute ago, so Start again is
    # clearly not a replacement (agent-activity's 5 s window).
    blog = complete(request_by(lambda r: r["kind"] == "start" and r["directory"] == BLOG)["id"], 120)
    page.wait_for_selector("[data-testid=agent-tab][data-state=live]:has-text('blog')", timeout=POLL)
    exit_agent(blog["id"], 60)
    page.wait_for_selector("[data-testid=agent-tab][data-state=exited]:has-text('blog')", timeout=POLL)
    page.wait_for_selector("[data-testid=exited-state]:has-text('Codex has ended.')")
    page.click("[data-testid=start-again-button]")
    page.wait_for_selector("[data-testid=agent-starting]:has-text('Starting Codex again in blog…')")
    assert last_post() == (f"/api/v1/sessions/{blog['id']}/restart", {"agent_type": "codex"}), last_post()
    blog = complete(request_by(lambda r: r["kind"] == "restart" and r["session_id"] == blog["id"])["id"])
    page.wait_for_selector("[data-testid=agent-tab][data-state=live]:has-text('blog')", timeout=POLL)
    print("  ✓ Exited, not removed; Start again restarts it in the same tab")

    print("  8. The limit: three agents, the most this machine allows...")
    page.click("[data-testid=add-agent-button]")
    page.click("[data-testid=agent-option-codex]")
    page.click(f"[data-testid=folder-option][data-path='{WEBSITE}']")
    page.click("[data-testid=start-agent-submit]")
    third = complete(request_by(lambda r: r["kind"] == "start" and r["directory"] == WEBSITE)["id"])
    page.wait_for_selector("[data-testid=agent-tab][data-state=live]:has-text('website')", timeout=POLL)
    page.wait_for_selector("[data-testid=add-agent-reason]", timeout=POLL)
    assert page.is_disabled("[data-testid=add-agent-button]")
    assert page.inner_text("[data-testid=add-agent-reason]") == "3 of 3 agents running, the most this machine allows"
    print("  ✓ + Agent is disabled at the limit, and says why on the page")

    print("  9. The Sessions tab starts an ended agent again; Activity lines...")
    exit_agent(third["id"])
    page.wait_for_selector("[data-testid=agent-tab][data-state=exited]:has-text('website')", timeout=POLL)
    page.click("[data-testid=tab-sessions]")
    row = page.locator(f"tr[data-testid=session-row][data-session-id='{third['id']}']")
    row.locator("[data-testid=session-start-again]").click()
    page.wait_for_url(f"{BASE}/workers/worker_tabs")
    assert selected_key(page) == third["tmux_name"]
    complete(request_by(lambda r: r["kind"] == "restart" and r["session_id"] == third["id"])["id"])
    page.wait_for_selector("[data-testid=agent-tab][data-state=live]:has-text('website')", timeout=POLL)
    page.click("[data-testid=tab-activity]")
    lines = page.inner_text("[data-testid=activity-lines]")
    for line in (
        "Codex started in website by you",
        "Agent changed to Claude Code in website",
        "Claude Code moved from website to blog",
        "Claude Code restarted in blog",
        "Claude Code ended in blog",
        "Codex could not start in nope",
        NOPE_DETAIL,
        "Codex ended in blog",
        "Codex started again in blog by you",
        "Claude Code started in shop-api",
    ):
        assert line in lines, f"{line!r} not in Activity:\n{lines}"
    assert "Claude Code started in shop-api by you" not in lines, "the main tab starts with the worker"
    print("  ✓ Start again from Sessions; Activity names starts by you, changes, ends and refusals")

    print("  10. The main tab, ended, offers to start it again...")
    page.click("[data-testid=tab-terminal]")
    tab(page, "shop-api").click()
    exit_agent(main["id"])
    page.wait_for_selector("[data-testid=main-empty-state]", timeout=POLL)
    page.wait_for_selector("[data-testid=start-again-button]:has-text('Start Claude Code in shop-api')")
    page.click("[data-testid=start-again-button]")
    page.wait_for_selector("[data-testid=agent-starting]")
    assert last_post() == (f"/api/v1/sessions/{main['id']}/restart", {"agent_type": "claude-code"}), last_post()
    main2 = complete(request_by(lambda r: r["kind"] == "restart" and r["session_id"] == main["id"])["id"])
    since = len(ws_urls)
    page.wait_for_selector("[data-testid=agent-tab][data-state=live]:has-text('shop-api')", timeout=POLL)
    wait_mounted(page, main2, ws_urls, since)
    keys = page.eval_on_selector_all("[data-testid=agent-tab]", "els => els.map(e => e.dataset.tabKey)")
    assert keys[0] == "ro-main", keys
    print("  ✓ Start Claude Code in shop-api puts it back in the main tab, first")

    print("  11. Offline: + Agent and the tab menu are disabled...")
    workers["worker_tabs"]["status"] = "offline"
    page.wait_for_selector("[data-testid=offline-panel]", timeout=POLL)
    assert page.is_disabled("[data-testid=add-agent-button]")
    assert page.inner_text("[data-testid=add-agent-reason]") == "This machine is offline"
    assert page.is_disabled("[data-testid=agent-menu-button]")
    workers["worker_tabs"]["status"] = "online"
    page.wait_for_selector("[data-testid=agent-panel][data-state=live]", timeout=POLL)
    print("  ✓ Offline: disabled, with the reason; back online, the tabs work again")

    assert not errors, errors
    ctx.close()
    return third


def check_worker_navigation(browser):
    print("  12. Client-side navigation resets the agent-tab scope...")
    ctx = browser.new_context(
        viewport={"width": 1280, "height": 800},
        extra_http_headers={"Cookie": "ro_session=valid_session"},
    )
    page = ctx.new_page()
    errors = []
    page.on("pageerror", lambda e: errors.append(str(e)))
    page.on(
        "console",
        lambda message: errors.append(message.text)
        if message.type == "error" and "hydration" in message.text.lower()
        else None,
    )
    page.goto(f"{BASE}/workers/worker_tabs")
    page.wait_for_selector("[data-testid=agent-panel][data-state=live] .xterm", timeout=POLL)
    tab(page, "blog").wait_for()
    expected_tabs = page.locator("[data-testid=agent-tab]").count()
    page.evaluate("window.__zustandNavigationMarker = 'same-document'")
    tab(page, "blog").click()
    assert selected_key(page) != "ro-main"

    page.click("[data-testid=worker-switcher-button]")
    page.locator("[data-testid=worker-switcher-menu] a[href='/workers/worker_old']").click()
    page.wait_for_url(f"{BASE}/workers/worker_old")
    page.wait_for_function("document.querySelectorAll('[data-testid=agent-tab]').length === 1", timeout=POLL)
    assert selected_key(page) == "ro-main"
    assert page.evaluate("window.__zustandNavigationMarker") == "same-document"

    page.click("[data-testid=worker-switcher-button]")
    page.locator("[data-testid=worker-switcher-menu] a[href='/workers/worker_tabs']").click()
    page.wait_for_url(f"{BASE}/workers/worker_tabs")
    page.wait_for_function(
        f"document.querySelectorAll('[data-testid=agent-tab]').length === {expected_tabs}", timeout=POLL
    )
    assert selected_key(page) == "ro-main", "the other worker's selection did not survive the scope reset"
    assert page.evaluate("window.__zustandNavigationMarker") == "same-document"

    # Leaving the workspace unmounts its provider. Returning through client
    # navigation must not resurrect the previous in-memory selection.
    tab(page, "blog").click()
    assert selected_key(page) != "ro-main"
    page.click("[data-testid=worker-switcher-button]")
    page.get_by_role("link", name="Fleet Overview").click()
    page.wait_for_url(f"{BASE}/")
    page.click("[data-testid=worker-switcher-button]")
    # The fleet grid's card also links here; the switcher's entry is the one
    # whose accessible name is the worker and its platform.
    page.get_by_role("link", name="build-box linux/arm64").click()
    page.wait_for_url(f"{BASE}/workers/worker_tabs")
    page.wait_for_function(
        f"document.querySelectorAll('[data-testid=agent-tab]').length === {expected_tabs}", timeout=POLL
    )
    assert selected_key(page) == "ro-main", "unmount did not reset the workspace's in-memory scope"
    assert page.evaluate("window.__zustandNavigationMarker") == "same-document"
    assert not errors, errors
    print("  ✓ Worker links and unmount stay client-side; selection and hydration stay isolated")
    ctx.close()


def check_not_supported(browser):
    print("  13. A worker without parallel_terminals...")
    ctx = browser.new_context(
        viewport={"width": 1280, "height": 800},
        extra_http_headers={"Cookie": "ro_session=valid_session"},
    )
    page = ctx.new_page()
    page.goto(f"{BASE}/workers/worker_old")
    page.wait_for_selector("[data-testid=agent-panel][data-state=live] .xterm", timeout=POLL)
    assert page.is_disabled("[data-testid=add-agent-button]")
    assert page.inner_text("[data-testid=add-agent-reason]") == "Update this worker to run agents in parallel"
    assert page.is_disabled("[data-testid=agent-menu-button]")
    print("  ✓ + Agent is disabled: \"Update this worker to run agents in parallel\"")
    ctx.close()


def check_narrow(browser):
    print("  14. Three tabs at 390 px, with no horizontal scroll...")
    ctx = browser.new_context(
        viewport={"width": 390, "height": 844},
        extra_http_headers={"Cookie": "ro_session=valid_session"},
        is_mobile=True,
        has_touch=True,
    )
    page = ctx.new_page()
    page.goto(f"{BASE}/workers/worker_tabs")
    page.wait_for_selector("[data-testid=agent-panel][data-state=live] .xterm", timeout=POLL)
    # Another browser: the refusal dismissed on the desktop is still listed, as
    # its own tab, until closed here or forgotten by the control plane.
    refused = page.locator("[data-testid=agent-tab][data-state=refused]")
    refused.wait_for()
    assert "nope" in refused.inner_text()
    # The tablist holds only tabs: a tab's actions, Close among them, apply to the selected one.
    refused.click()
    page.locator("[data-testid=agent-tab-close]").click()
    page.wait_for_function("document.querySelectorAll('[data-testid=agent-tab]').length === 3")
    for i in range(3):
        box = page.locator("[data-testid=agent-tab]").nth(i).bounding_box()
        assert box["x"] >= 0 and box["x"] + box["width"] <= 390, f"tab {i} off screen: {box}"
    add = page.locator("[data-testid=add-agent-button]").bounding_box()
    assert add["x"] + add["width"] <= 390, add
    overflow = page.evaluate("document.documentElement.scrollWidth - window.innerWidth")
    assert overflow <= 0, f"{overflow}px of horizontal scroll"
    # The menu and the dialogs fit too.
    page.click("[data-testid=agent-menu-button]")
    menu = page.locator("[data-testid=agent-menu]").bounding_box()
    assert menu["x"] >= 0 and menu["x"] + menu["width"] <= 390, menu
    page.keyboard.press("Escape")
    page.locator("[data-testid=agent-tab]").nth(1).click()
    page.wait_for_selector("[data-testid=agent-panel][data-state=live] .xterm", timeout=POLL)
    assert page.evaluate("document.documentElement.scrollWidth - window.innerWidth") <= 0
    page.click("[data-testid=tab-sessions]")
    page.wait_for_selector("[data-testid=sessions-tab-content]")
    assert page.evaluate("document.documentElement.scrollWidth - window.innerWidth") <= 0
    print("  ✓ All three tabs, + Agent and the menu on screen; the page never scrolls sideways")
    ctx.close()


def main():
    print(f"[1/4] Starting mock control plane on 127.0.0.1:{MOCK_PORT}...")
    threading.Thread(target=run_mock_server, daemon=True).start()
    start_stream_server()

    print(f"[2/4] Starting Next.js app on port {WEB_PORT}...")
    web_dir = os.path.abspath(os.path.join(os.path.dirname(__file__), ".."))
    manifest_path = os.path.join(web_dir, ".next", "routes-manifest.json")
    original = pathlib.Path(manifest_path).read_text()
    manifest = json.loads(original)
    for rw in manifest.get("rewrites", {}).get("afterFiles", []):
        if rw.get("source") == "/api/v1/:path*":
            rw["destination"] = f"http://127.0.0.1:{MOCK_PORT}/api/v1/:path*"
    pathlib.Path(manifest_path).write_text(json.dumps(manifest, indent=2))
    # Put the build's own destination back however the test ends.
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

        print(f"[3/4] Running Playwright P8 checks against {BASE}...")
        with sync_playwright() as p:
            browser = p.chromium.launch(headless=True)
            check_desktop(browser)
            check_worker_navigation(browser)
            check_not_supported(browser)
            check_narrow(browser)
            browser.close()
        print("[4/4] ALL PLAYWRIGHT P8 AGENT TAB CHECKS PASSED")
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
