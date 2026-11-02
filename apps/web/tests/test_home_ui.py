"""The Home tab on a worker's page (D-046, spec §4.7, task H5).

The mock control plane answers as the real one does: role home starts the
Home tab in ro-home (409 home_exists for a second), and allow and deny answer
the Home agent's end requests (409 not_awaiting once one is over). The test
plays the worker and the Home agent: it starts sessions, adds the Home
agent's requests to terminal_requests, and the page sees them in its next
poll, as it would for real. Terminal streams go to a local WebSocket server
that holds them open.

Build first (`pnpm build` in apps/web), then `python3 tests/test_home_ui.py`.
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

MOCK_PORT = 8999
WEB_PORT = 3999
STREAM_PORT = 8998
HOME = "/home/ro-agent"
ROOT = f"{HOME}/projects"
SHOP = f"{ROOT}/shop-api"
WEBSITE = f"{ROOT}/website"
BLOG = f"{ROOT}/blog"

lock = threading.Lock()


def now(ago=0):
    return datetime.fromtimestamp(time.time() - ago, timezone.utc).isoformat().replace("+00:00", "Z")


def new_id(prefix):
    return prefix + "".join(random.choices(string.digits + string.ascii_lowercase, k=26))


def worker(wid, name, home):
    return {
        "id": wid,
        "display_name": name,
        "host_name": name,
        "name": None,
        "icon": {"glyph": "server", "color": "sky"},
        "tags": [],
        "notes": None,
        "status": "online",
        "os": "linux",
        "architecture": "arm64",
        "worker_version": "v0.6.0",
        "capabilities": {
            "agents": ["claude-code", "codex"],
            "features": ["pty", "tmux", "parallel_terminals"] + (["home_agent"] if home else []),
            "cpu_count": 4,
            "memory_bytes": 8589934592,
        },
        "first_seen_at": "2026-10-20T08:00:00Z",
        "last_connected_at": "2026-10-31T08:00:00Z",
        "session": {
            "id": new_id("wsess_"),
            "protocol_version": "1",
            "started_at": "2026-10-31T08:00:00Z",
            "last_heartbeat_at": now(),
            "ended_at": None,
        },
        "_home": home,
    }


def session(tmux, slot, agent, folder, request_id="", started=None):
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


workers = {
    "worker_home": worker("worker_home", "home-box", True),
    "worker_nohome": worker("worker_nohome", "old-box", False),
}
sessions = {
    "worker_home": [
        session("ro-main", "main", "claude-code", SHOP, started="2026-10-31T08:00:05Z"),
        session("ro-webs", "extra", "codex", WEBSITE, started="2026-10-31T08:01:00Z"),
    ],
    "worker_nohome": [session("ro-main", "main", "claude-code", SHOP, started="2026-10-31T08:00:05Z")],
}
requests = {"worker_home": [], "worker_nohome": []}
posts = []  # (path, body) as the page sent them
# Answers the mock refuses with not_awaiting, as for a request that expired meanwhile.
expire_on_answer = set()


def new_request(wid, kind, agent="", directory="", session_id="", tmux="", by="owner", state="pending", end_reason=""):
    r = {
        "id": new_id("treq_"),
        "kind": kind,
        "agent_type": agent,
        "directory": directory,
        "session_id": session_id,
        "tmux_name": tmux,
        "state": state,
        "reason": "",
        "detail": "",
        "at": now(),
        "requested_by": by,
        "end_reason": end_reason,
    }
    requests[wid].append(r)
    return r


def problem(handler, status, code, detail=""):
    body = {"type": "about:blank", "title": "x", "status": status, "code": code, "detail": detail}
    handler.send_response(status)
    handler.send_header("Content-Type", "application/problem+json")
    handler.end_headers()
    handler.wfile.write(json.dumps(body).encode())


def find_request(request_id):
    for wid, list_ in requests.items():
        for r in list_:
            if r["id"] == request_id:
                return wid, r
    return None, None


# ---- the worker and the Home agent, played by the test -------------------------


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


def complete(request_id):
    """Carries out a request as the worker would, and announces the result."""
    with lock:
        wid, r = find_request(request_id)
        assert r is not None, f"no request {request_id}"
        requests[wid].remove(r)
        if r["kind"] == "start":
            if r["tmux_name"] == "ro-home":
                s = session("ro-home", "home", r["agent_type"], ROOT, r["id"])
            else:
                tmux = "ro-" + "".join(random.choices("abcdefghijklmnopqrstuvwxyz234567", k=4))
                s = session(tmux, "extra", r["agent_type"], r["directory"], r["id"])
            sessions[wid].insert(0, s)
            return s
        for s in sessions[wid]:
            if s["id"] == r["session_id"]:
                s["status"], s["ended_at"] = "exited", now()
                return s
    raise AssertionError(f"no session for {request_id}")


def live(wid, tmux):
    return next(s for s in sessions[wid] if s["tmux_name"] == tmux and s["status"] == "running")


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
            out["terminal_requests"] = requests[w["id"]]
            out["projects"] = {"root": ROOT, "truncated": False, "items": [
                {"path": BLOG, "git": True}, {"path": SHOP, "git": True}, {"path": WEBSITE, "git": True},
            ]}
            out["max_terminal_sessions"] = 6
            out["home_agent"] = w["_home"]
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
                    return problem(self, 409, "not_supported")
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
            if path.startswith("/api/v1/terminal-requests/") and parts[-1] in ("allow", "deny"):
                return self.answer(parts[4], parts[-1] == "allow")
        self.send_response(404)
        self.end_headers()

    def start(self, wid, body):
        agent = body.get("agent_type", "")
        if body.get("role") != "home":
            return self.json(202, {"request": new_request(wid, "start", agent, body.get("directory", ""))})
        if not workers[wid]["_home"]:
            return problem(self, 409, "not_supported")
        if any(s["slot"] == "home" and s["status"] == "running" for s in sessions[wid]):
            return problem(self, 409, "home_exists")
        self.json(202, {"request": new_request(wid, "start", agent, "", "", "ro-home")})

    def answer(self, request_id, allow):
        wid, r = find_request(request_id)
        if r is None:
            return problem(self, 404, "not_found")
        if request_id in expire_on_answer:
            requests[wid].remove(r)
            return problem(self, 409, "not_awaiting", "that request is not waiting for the owner's answer")
        if r["state"] != "awaiting_owner":
            return problem(self, 409, "not_awaiting")
        if allow:
            r.update(state="pending", at=now())
            return self.json(202, {"request": r})
        requests[wid].remove(r)
        self.json(200, {"request": dict(r, state="denied")})


def run_mock_server():
    server = http.server.ThreadingHTTPServer(("127.0.0.1", MOCK_PORT), MockControlPlaneHandler)
    server.serve_forever()


stream_server_up = threading.Event()
stream_server_error = []


def run_stream_server():
    """Holds each terminal stream open, sending nothing, until the page closes it."""

    async def hold(conn):
        await conn.wait_closed()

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


def tab_keys(page):
    return page.eval_on_selector_all("[data-testid=agent-tab]", "els => els.map(e => e.dataset.tabKey)")


def last_post():
    with lock:
        return posts[-1]


def new_page(browser, width, height, mobile=False):
    ctx = browser.new_context(
        viewport={"width": width, "height": height},
        extra_http_headers={"Cookie": "ro_session=valid_session"},
        is_mobile=mobile,
        has_touch=mobile,
    )
    page = ctx.new_page()
    page.add_init_script(REDIRECT_STREAM)
    errors = []
    page.on("pageerror", lambda e: errors.append(str(e)))
    return ctx, page, errors


def check_desktop(browser):
    ctx, page, errors = new_page(browser, 1280, 800)
    wid = "worker_home"

    print("  1. Start Home, offered with a line on what it is...")
    page.goto(f"{BASE}/workers/{wid}")
    page.wait_for_selector("[data-testid=agent-panel][data-state=live] .xterm", timeout=POLL)
    assert page.is_visible("[data-testid=start-home-button]")
    assert "projects root" in page.inner_text("[data-testid=start-home-hint]")
    page.click("[data-testid=start-home-button]")
    page.wait_for_selector("[data-testid=start-home-dialog]")
    assert page.locator("[data-testid=home-agent-option-claude-code] input").is_checked()
    assert page.locator("[data-testid=home-agent-option-opencode] input").is_disabled()
    assert ROOT in page.inner_text("[data-testid=start-home-dialog]")
    page.click("[data-testid=home-agent-option-codex]")
    page.click("[data-testid=start-home-submit]")
    page.wait_for_selector("[data-testid=start-home-dialog]", state="detached")
    path, body = last_post()
    assert path == f"/api/v1/workers/{wid}/terminals" and body == {"agent_type": "codex", "role": "home"}, (path, body)
    # A Starting tab, pinned first and selected, before the worker answers.
    page.wait_for_selector("[data-testid=agent-tab][data-tab-key=ro-home][data-state=pending]")
    assert tab_keys(page)[0] == "ro-home", tab_keys(page)
    assert page.get_attribute("[data-testid=agent-tab][aria-selected=true]", "data-tab-key") == "ro-home"
    assert "Starting Home · Codex" in page.inner_text("[data-testid=agent-panel]")
    print("  ✓ The dialog names the root and sends role home; a Starting Home tab is first")

    start = request_by(lambda r: r["tmux_name"] == "ro-home")
    complete(start["id"])
    page.wait_for_selector("[data-testid=agent-tab][data-tab-key=ro-home][data-state=live]", timeout=POLL)
    home_tab = page.locator("[data-testid=agent-tab][data-tab-key=ro-home]")
    assert "Home · Codex" in home_tab.inner_text(), home_tab.inner_text()
    assert home_tab.locator("[data-testid=home-tab-icon]").count() == 1
    assert tab_keys(page)[:2] == ["ro-home", "ro-main"], tab_keys(page)
    assert page.locator("[data-testid=start-home-button]").count() == 0
    # Its menu has no folder to change.
    page.click("[data-testid=agent-menu-button]")
    page.wait_for_selector("[data-testid=agent-menu]")
    assert page.locator("[data-testid=agent-menu-change-folder]").count() == 0
    assert page.locator("[data-testid=agent-menu-restart]").count() == 1
    page.keyboard.press("Escape")
    print("  ✓ The Home tab: Home · Codex with a house, first; Start Home gone; no Change folder")

    print("  2. An agent Home opens says so...")
    with lock:
        opened = new_request(wid, "start", "claude-code", BLOG, by="home")
    page.wait_for_selector(f"[data-testid=agent-tab][data-tab-key='new:{opened['id']}']", timeout=POLL)
    assert "by Home" in page.inner_text(f"[data-testid=agent-tab][data-tab-key='new:{opened['id']}']")
    started = complete(opened["id"])
    blog_tab = f"[data-testid=agent-tab][data-tab-key={started['tmux_name']}]"
    page.wait_for_selector(f"{blog_tab}[data-state=live]", timeout=POLL)
    assert "by Home" in page.inner_text(blog_tab)
    assert "opened by Home" in page.get_attribute(blog_tab, "title")
    page.click("[data-testid=tab-activity]")
    page.wait_for_selector("text=Claude Code started in blog by Home", timeout=POLL)
    page.click("[data-testid=tab-terminal]")
    print("  ✓ by Home on its Starting tab, its tab once it runs, and its Activity line")

    print("  3. Home asks to end an agent: Keep...")
    website = live(wid, "ro-webs")
    with lock:
        ask = new_request(wid, "end", session_id=website["id"], tmux="ro-webs", by="home",
                          state="awaiting_owner", end_reason="the site is deployed")
    banner = page.locator(f"[data-testid=home-end-request][data-request-id={ask['id']}]")
    banner.wait_for(timeout=POLL)
    assert "Home wants to end Codex · website" in banner.inner_text(), banner.inner_text()
    assert "“the site is deployed”" in banner.inner_text()
    # It shows on the other tabs too.
    page.click("[data-testid=tab-sessions]")
    banner.wait_for()
    page.click("[data-testid=tab-terminal]")
    banner.locator("[data-testid=home-end-deny]").click()
    banner.wait_for(state="detached")
    assert last_post() == (f"/api/v1/terminal-requests/{ask['id']}/deny", None), last_post()
    page.wait_for_timeout(6000)  # a poll later the agent still runs, and no banner comes back
    assert page.locator("[data-testid=home-end-request]").count() == 0
    assert page.locator("[data-testid=agent-tab][data-tab-key=ro-webs][data-state=live]").count() == 1
    print("  ✓ The banner names the agent and the reason, on every tab; Keep sends deny and keeps it")

    print("  4. ...End it...")
    with lock:
        ask = new_request(wid, "end", session_id=website["id"], tmux="ro-webs", by="home",
                          state="awaiting_owner", end_reason="done")
    banner = page.locator(f"[data-testid=home-end-request][data-request-id={ask['id']}]")
    banner.wait_for(timeout=POLL)
    banner.locator("[data-testid=home-end-allow]").click()
    banner.wait_for(state="detached")
    assert last_post() == (f"/api/v1/terminal-requests/{ask['id']}/allow", None), last_post()
    complete(ask["id"])
    page.wait_for_function(
        "!document.querySelector('[data-testid=agent-tab][data-tab-key=ro-webs]')", timeout=POLL)
    print("  ✓ End it sends allow; once the agent ends its tab closes, as for the owner's own End")

    print("  5. ...and an answer that comes too late...")
    blog = live(wid, started["tmux_name"])
    with lock:
        ask = new_request(wid, "end", session_id=blog["id"], tmux=blog["tmux_name"], by="home",
                          state="awaiting_owner", end_reason="idle")
        expire_on_answer.add(ask["id"])
    banner = page.locator(f"[data-testid=home-end-request][data-request-id={ask['id']}]")
    banner.wait_for(timeout=POLL)
    banner.locator("[data-testid=home-end-allow]").click()
    page.wait_for_selector("[data-testid=home-end-error]:has-text('no longer waiting')")
    banner.wait_for(state="detached", timeout=POLL)
    assert page.locator(f"[data-testid=agent-tab][data-tab-key={blog['tmux_name']}][data-state=live]").count() == 1
    print("  ✓ not_awaiting is explained, and the banner goes once the control plane drops it")

    assert errors == [], errors
    ctx.close()


def check_no_home(browser):
    print("  6. A worker that cannot run Home does not offer it...")
    ctx, page, errors = new_page(browser, 1280, 800)
    page.goto(f"{BASE}/workers/worker_nohome")
    page.wait_for_selector("[data-testid=agent-panel][data-state=live] .xterm", timeout=POLL)
    page.wait_for_timeout(500)
    assert page.locator("[data-testid=start-home-button]").count() == 0
    assert page.locator("[data-testid=start-home-hint]").count() == 0
    assert errors == [], errors
    print("  ✓ No Start Home where home_agent is false")
    ctx.close()


def check_narrow(browser):
    print("  7. At 390 px: the Home tab, the tabs and the banner fit...")
    ctx, page, errors = new_page(browser, 390, 844, mobile=True)
    wid = "worker_home"
    blog = next(s for s in sessions[wid] if s["status"] == "running" and s["workspace_dir"] == BLOG)
    with lock:
        ask = new_request(wid, "end", session_id=blog["id"], tmux=blog["tmux_name"], by="home",
                          state="awaiting_owner", end_reason="a long reason " * 12)
    page.goto(f"{BASE}/workers/{wid}")
    page.wait_for_selector("[data-testid=agent-panel][data-state=live] .xterm", timeout=POLL)
    banner = page.locator(f"[data-testid=home-end-request][data-request-id={ask['id']}]")
    banner.wait_for(timeout=POLL)
    home_tab = page.locator("[data-testid=agent-tab][data-tab-key=ro-home]")
    # Only "Home" on screen; the agent is read out, not shown.
    assert home_tab.inner_text().startswith("Home"), home_tab.inner_text()
    agent = home_tab.locator("[data-testid=home-tab-agent]").bounding_box()
    assert agent["width"] <= 1 and agent["height"] <= 1, agent
    for sel in ["[data-testid=agent-tab][data-tab-key=ro-home]", "[data-testid=home-end-allow]",
                "[data-testid=home-end-deny]", "[data-testid=add-agent-button]"]:
        box = page.locator(sel).first.bounding_box()
        assert box["x"] >= 0 and box["x"] + box["width"] <= 390, f"{sel} off screen: {box}"
    overflow = page.evaluate("document.documentElement.scrollWidth - window.innerWidth")
    assert overflow <= 0, f"{overflow}px of horizontal scroll"
    banner.locator("[data-testid=home-end-deny]").click()
    banner.wait_for(state="detached")
    assert errors == [], errors
    print("  ✓ Home first as 'Home', the banner's buttons on screen, no sideways scroll")

    print("  8. ...and so does Start Home with its dialog...")
    with lock:
        home = live(wid, "ro-home")
        home["status"], home["ended_at"] = "exited", now()
        sessions[wid].remove(home)  # as on a worker where Home never ran
    page.wait_for_selector("[data-testid=start-home-button]", timeout=POLL)
    box = page.locator("[data-testid=start-home-button]").bounding_box()
    assert box["x"] + box["width"] <= 390, box
    page.click("[data-testid=start-home-button]")
    dialog = page.locator("[data-testid=start-home-dialog]").bounding_box()
    assert dialog["x"] >= 0 and dialog["x"] + dialog["width"] <= 390, dialog
    assert page.evaluate("document.documentElement.scrollWidth - window.innerWidth") <= 0
    page.keyboard.press("Escape")
    assert errors == [], errors
    print("  ✓ Start Home and its dialog on screen")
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

        print(f"[3/4] Running Playwright H5 checks against {BASE}...")
        with sync_playwright() as p:
            browser = p.chromium.launch(headless=True)
            check_desktop(browser)
            check_no_home(browser)
            check_narrow(browser)
            browser.close()
        print("[4/4] ALL PLAYWRIGHT H5 HOME CHECKS PASSED")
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
