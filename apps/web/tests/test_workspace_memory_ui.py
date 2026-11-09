"""Workspace memory on a worker's page (D-078).

A tab's heading names it first and its agent after; the owner renames a tab
by double-clicking it or from its menu, and the name is kept by the control
plane. The page remembers the selected tab and panel there too, so another
device (a second browser context) opens the page where the owner left it.

The mock control plane checks a rename and a view as the real one does.
Terminal streams go to a local WebSocket server that holds them open.

Build first (`pnpm build` in apps/web), then `python3 tests/test_workspace_memory_ui.py`.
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
import unicodedata
import urllib.request
from urllib.parse import urlparse

from playwright.sync_api import sync_playwright
from websockets.asyncio.server import serve

MOCK_PORT = 8197
WEB_PORT = 3197
STREAM_PORT = 8196
HOME = "/home/ro-agent"
SHOP = f"{HOME}/projects/shop-api"
WEBSITE = f"{HOME}/projects/website"
WID = "worker_mem"

lock = threading.Lock()


def new_id(prefix):
    return prefix + "".join(random.choices(string.digits + string.ascii_lowercase, k=26))


def session(tmux, slot, agent, folder, started):
    return {
        "id": new_id("tsess_"),
        "tmux_name": tmux,
        "slot": slot,
        "agent_type": agent,
        "workspace_dir": folder,
        "status": "running",
        "start_request_id": "",
        "title": None,
        "started_at": started,
        "ended_at": None,
    }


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
    "worker_version": "v0.8.0",
    "capabilities": {
        "agents": ["claude-code", "codex"],
        "features": ["pty", "tmux", "parallel_terminals", "home_agent"],
        "cpu_count": 4,
        "memory_bytes": 8589934592,
    },
    "first_seen_at": "2026-11-01T08:00:00Z",
    "last_connected_at": "2026-11-09T08:00:00Z",
    "session": {
        "id": new_id("wsess_"),
        "protocol_version": "1",
        "started_at": "2026-11-09T08:00:00Z",
        "last_heartbeat_at": "2026-11-09T08:00:00Z",
        "ended_at": None,
        "end_reason": "",
    },
}
SESSIONS = [
    session("ro-home", "home", "claude-code", HOME, "2026-11-09T08:00:01Z"),
    session("ro-main", "main", "claude-code", SHOP, "2026-11-09T08:00:02Z"),
    session("ro-ab2c", "extra", "codex", WEBSITE, "2026-11-09T08:00:03Z"),
]
MAIN, WEB = SESSIONS[1], SESSIONS[2]
sent = []  # (method, path, body) of every rename and view the page sent
fail_renames = []  # set to [True] to answer the next rename 500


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
        path = urlparse(self.path).path
        with lock:
            if path == "/api/v1/auth/me":
                return self.json(200, {"id": "acct_01", "email": "owner@example.com"})
            if path == "/api/v1/workers":
                return self.json(200, {"workers": [WORKER]})
            if path == f"/api/v1/workers/{WID}/sessions":
                return self.json(200, {"sessions": sorted(SESSIONS, key=lambda s: s["started_at"], reverse=True)})
            if path.startswith(f"/api/v1/workers/{WID}/files"):
                return self.problem(409, "not_supported", "")
            if path == f"/api/v1/workers/{WID}":
                return self.json(200, dict(WORKER, terminal_requests=[], projects=None, max_terminal_sessions=4, home_agent=True))
        self.send_response(404)
        self.end_headers()

    def do_PATCH(self):
        path = urlparse(self.path).path
        body = self.body()
        with lock:
            sent.append(("PATCH", path, body))
            s = next((s for s in SESSIONS if path == f"/api/v1/sessions/{s['id']}"), None)
            if s is None:
                return self.problem(404, "not_found", "no session with that id")
            if not isinstance(body, dict) or "title" not in body:
                return self.problem(400, "bad_request", 'request body must be {"title": string or null}')
            if fail_renames:
                fail_renames.clear()
                return self.problem(500, "", "")
            title = (body["title"] or "").strip()
            if len(title) > 60 or any(unicodedata.category(c) == "Cc" for c in title):
                return self.problem(400, "invalid_title", "title must be at most 60 characters with no control characters")
            s["title"] = title or None
            return self.json(200, s)

    def do_PUT(self):
        path = urlparse(self.path).path
        body = self.body()
        with lock:
            sent.append(("PUT", path, body))
            if path != f"/api/v1/workers/{WID}/view":
                return self.problem(404, "not_found", "no worker with that id")
            if body.get("panel") not in (None, "terminal", "activity", "sessions", "details"):
                return self.problem(400, "", "panel must be terminal, activity, sessions or details")
            WORKER["view"] = {"tab": body.get("tab"), "panel": body.get("panel")}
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

BASE = f"http://127.0.0.1:{WEB_PORT}"
PAGE = f"{BASE}/workers/{WID}"
POLL = 15000


def tab(page, key):
    return page.locator(f"[data-testid=agent-tab][data-tab-key='{key}']")


def name_of(page, key):
    return tab(page, key).locator("[data-testid=agent-tab-name]").inner_text()


def selected_key(page):
    return page.get_attribute("[data-testid=agent-tab][aria-selected=true]", "data-tab-key")


def renames():
    with lock:
        return [b for (m, _, b) in sent if m == "PATCH"]


def views():
    with lock:
        return [b for (m, _, b) in sent if m == "PUT"]


def wait_for(predicate, what, timeout_s=10):
    end = time.time() + timeout_s
    while time.time() < end:
        if predicate():
            return
        time.sleep(0.1)
    raise AssertionError(f"timed out waiting for {what}")


def open_page(browser, width, url=PAGE, ready="[data-testid=agent-tab]"):
    ctx = browser.new_context(viewport={"width": width, "height": 900})
    page = ctx.new_page()
    page.add_init_script(REDIRECT_STREAM)
    page.goto(url)
    page.wait_for_selector(ready, timeout=POLL)
    return ctx, page


def check_desktop(browser):
    ctx, page = open_page(browser, 1280)

    # The heading names the tab first, then its agent, quieter.
    assert name_of(page, "ro-main") == "shop-api", name_of(page, "ro-main")
    assert "Claude Code" in tab(page, "ro-main").locator("[data-testid=agent-tab-agent]").inner_text()
    assert name_of(page, "ro-ab2c") == "website"
    assert name_of(page, "ro-home") == "Home"
    assert "Claude Code" in tab(page, "ro-home").locator("[data-testid=home-tab-agent]").inner_text()
    print("  ✓ Headings: shop-api · Claude Code, website · Codex, Home · Claude Code")

    # A double-click edits the name in place, starting from the folder's name.
    tab(page, "ro-ab2c").dblclick()
    field = page.locator("[data-testid=agent-tab-rename-input]")
    field.wait_for(timeout=5000)
    assert field.input_value() == "website", field.input_value()
    field.fill("Auth refactor")
    field.press("Enter")
    page.wait_for_selector("[data-testid=agent-tab][data-tab-key='ro-ab2c'] [data-testid=agent-tab-name]:has-text('Auth refactor')", timeout=5000)
    wait_for(lambda: renames() == [{"title": "Auth refactor"}], "the rename to be sent")
    assert "Codex" in tab(page, "ro-ab2c").locator("[data-testid=agent-tab-agent]").inner_text()
    print("  ✓ Double-click, type, Enter: the tab is Auth refactor · Codex")

    # Esc cancels: nothing is sent.
    tab(page, "ro-ab2c").dblclick()
    field.wait_for(timeout=5000)
    field.fill("zzz")
    field.press("Escape")
    page.wait_for_selector("[data-testid=agent-tab-rename-input]", state="detached", timeout=5000)
    assert name_of(page, "ro-ab2c") == "Auth refactor"
    assert len(renames()) == 1, renames()
    print("  ✓ Esc cancels")

    # From the menu: Rename tab.
    tab(page, "ro-main").click()
    page.click("[data-testid=agent-menu-button]")
    page.click("[data-testid=agent-menu-rename]")
    field.wait_for(timeout=5000)
    field.fill("Main work")
    field.press("Enter")
    page.wait_for_selector("[data-testid=agent-tab][data-tab-key='ro-main'] [data-testid=agent-tab-name]:has-text('Main work')", timeout=5000)
    wait_for(lambda: renames()[-1] == {"title": "Main work"}, "the menu rename to be sent")
    print("  ✓ Rename tab in the menu")

    # Empty goes back to the folder's name.
    tab(page, "ro-main").dblclick()
    field.wait_for(timeout=5000)
    field.fill("")
    field.press("Enter")
    page.wait_for_selector("[data-testid=agent-tab][data-tab-key='ro-main'] [data-testid=agent-tab-name]:has-text('shop-api')", timeout=5000)
    wait_for(lambda: renames()[-1] == {"title": None}, "the clearing rename to be sent")
    print("  ✓ An empty name goes back to shop-api")

    # The Home tab keeps its name: no field, no menu item.
    tab(page, "ro-home").click()
    tab(page, "ro-home").dblclick()
    page.wait_for_timeout(300)
    assert page.locator("[data-testid=agent-tab-rename-input]").count() == 0
    page.click("[data-testid=agent-menu-button]")
    page.wait_for_selector("[data-testid=agent-menu-restart]", timeout=5000)
    assert page.locator("[data-testid=agent-menu-rename]").count() == 0
    page.keyboard.press("Escape")
    print("  ✓ Home is not renamed")

    # A refused rename puts the old name back and says so.
    tab(page, "ro-ab2c").click()
    with lock:
        fail_renames.append(True)
    tab(page, "ro-ab2c").dblclick()
    field.wait_for(timeout=5000)
    field.fill("Nope")
    field.press("Enter")
    page.wait_for_selector("[data-testid=agent-action-error]", timeout=5000)
    page.wait_for_selector("[data-testid=agent-tab][data-tab-key='ro-ab2c'] [data-testid=agent-tab-name]:has-text('Auth refactor')", timeout=5000)
    assert "could not be renamed" in page.inner_text("[data-testid=agent-action-error]")
    print("  ✓ A refused rename shows why and keeps Auth refactor")

    # The selected tab and panel are saved once they settle.
    page.click("[data-testid=tab-activity]")
    wait_for(lambda: views() and views()[-1] == {"tab": "ro-ab2c", "panel": "activity"}, "the view to be saved")
    print("  ✓ Saved: tab ro-ab2c, panel activity")
    ctx.close()


def check_another_device(browser):
    # A fresh context has nothing of the first one's: what comes back, comes
    # from the control plane.
    ctx, page = open_page(browser, 1280, ready="[data-testid=tab-activity][aria-current=page]")
    page.wait_for_url(f"{PAGE}?tab=activity", timeout=POLL)
    page.click("[data-testid=tab-terminal]")
    page.wait_for_selector("[data-testid=agent-tab][aria-selected=true][data-tab-key='ro-ab2c']", timeout=POLL)
    assert name_of(page, "ro-ab2c") == "Auth refactor"
    print("  ✓ Another device opens on Activity, then the Auth refactor tab")
    ctx.close()

    # A panel in the URL wins over the remembered one.
    ctx, page = open_page(browser, 1280, f"{PAGE}?tab=details", "[data-testid=tab-details][aria-current=page]")
    page.wait_for_timeout(1500)
    assert page.url.endswith("?tab=details"), page.url
    ctx.close()
    print("  ✓ ?tab=details wins over the remembered panel")

    # A remembered tab that is gone selects the first, as before.
    with lock:
        WORKER["view"] = {"tab": "ro-gone", "panel": None}
    ctx, page = open_page(browser, 1280)
    page.wait_for_selector("[data-testid=agent-tab][aria-selected=true]", timeout=POLL)
    assert selected_key(page) in ("ro-home", "ro-main", "ro-ab2c"), selected_key(page)
    ctx.close()
    print("  ✓ A remembered tab that is gone selects the first tab")


def check_phone(browser):
    ctx, page = open_page(browser, 390)
    # Only the name shows below sm; the agent is read out but not shown.
    box = tab(page, "ro-ab2c").locator("[data-testid=agent-tab-agent]").bounding_box()
    assert box is None or box["width"] <= 1, box
    assert name_of(page, "ro-ab2c") == "Auth refactor"
    tab(page, "ro-ab2c").dblclick()
    field = page.locator("[data-testid=agent-tab-rename-input]")
    field.wait_for(timeout=5000)
    field.fill("Site")
    field.press("Enter")
    page.wait_for_selector("[data-testid=agent-tab][data-tab-key='ro-ab2c'] [data-testid=agent-tab-name]:has-text('Site')", timeout=5000)
    wait_for(lambda: renames()[-1] == {"title": "Site"}, "the phone rename to be sent")
    ctx.close()
    print("  ✓ 390 px: the name alone, and renaming works")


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

        print(f"[3/4] Running workspace memory checks against {BASE}...")
        with sync_playwright() as p:
            browser = p.chromium.launch(headless=True)
            check_desktop(browser)
            check_another_device(browser)
            check_phone(browser)
            browser.close()
        print("[4/4] ALL WORKSPACE MEMORY CHECKS PASSED")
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
