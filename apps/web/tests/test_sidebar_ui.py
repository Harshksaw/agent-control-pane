"""The sidebar (dashboard spec §11.1, U13; D-031).

From 1280 px it starts expanded, from 1024 px collapsed, and the choice
(button or ⌘B/Ctrl-B) is kept per browser. Workers are listed online
first, by name; the current one is marked. A row's ⋯ menu opens Details,
renames, and revokes only after asking. Below 1024 px there is no column:
the top bar's menu button opens the sidebar as a drawer that closes on
navigation and on Escape. No width scrolls sideways. Runs against a mock
API.
"""

import atexit
import contextlib
import copy
import http.server
import json
import os
import pathlib
import signal
import subprocess
import sys
import threading
import time
import urllib.request
from urllib.parse import urlparse

from playwright.sync_api import sync_playwright

MOCK_PORT = 8921
WEB_PORT = 3921


def worker(wid, name, status):
    return {
        "id": wid,
        "display_name": name,
        "host_name": name,
        "name": None,
        "icon": None,
        "tags": [],
        "notes": None,
        "status": status,
        "os": "linux",
        "architecture": "arm64",
        "worker_version": "v0.7.0",
        "capabilities": {
            "agents": ["claude-code"],
            "features": ["tmux"],
            "cpu_count": 4,
            "memory_bytes": 8589934592,
        },
        "first_seen_at": "2026-11-01T08:00:00Z",
        "last_connected_at": "2026-11-07T10:00:00Z",
        "session": None,
    }


INITIAL = [
    worker("wrk_zed01", "zed-box", "online"),
    worker("wrk_old02", "Old-laptop", "offline"),
    worker("wrk_app03", "alpha-vps", "online"),
]

state = {}
revokes = []  # worker ids, in the order POST /revoke reached the mock
patches = []  # (worker id, body)


def reset():
    state.clear()
    for w in INITIAL:
        state[w["id"]] = copy.deepcopy(w)
    revokes.clear()
    patches.clear()


class Mock(http.server.BaseHTTPRequestHandler):
    def log_message(self, format, *args):
        pass

    def send_json(self, status, body, content_type="application/json"):
        self.send_response(status)
        self.send_header("Content-Type", content_type)
        self.end_headers()
        if body is not None:
            self.wfile.write(json.dumps(body).encode())

    def not_found(self):
        self.send_json(
            404,
            {"type": "about:blank", "title": "not_found", "status": 404, "code": "not_found"},
            "application/problem+json",
        )

    def body(self):
        n = int(self.headers.get("Content-Length") or 0)
        return json.loads(self.rfile.read(n) or b"{}")

    def do_GET(self):
        path = urlparse(self.path).path
        if path == "/api/v1/auth/me":
            return self.send_json(200, {"id": "acct_01", "email": "test@example.com"})
        if path == "/api/v1/workers":
            return self.send_json(200, {"workers": list(state.values())})
        if path == "/api/v1/system/status":
            return self.send_json(
                200,
                {
                    "control_plane": {"status": "ok"},
                    "database": {"status": "ok"},
                    "context_engine": {"status": "ok"},
                    "workers": {"total": 0, "online": 0},
                },
            )
        parts = path.split("/")
        if path.startswith("/api/v1/workers/") and len(parts) >= 5:
            w = state.get(parts[4])
            if not w:
                return self.not_found()
            if len(parts) == 5:
                return self.send_json(200, w)
            if parts[5] == "sessions":
                return self.send_json(200, {"sessions": []})
        return self.not_found()

    def do_PATCH(self):
        parts = urlparse(self.path).path.split("/")
        w = state.get(parts[4]) if len(parts) == 5 else None
        if not w:
            return self.not_found()
        body = self.body()
        patches.append((parts[4], body))
        if "name" in body:
            w["name"] = body["name"]
            w["display_name"] = body["name"] or w["host_name"]
        if "icon" in body:
            w["icon"] = body["icon"]
        return self.send_json(200, w)

    def do_POST(self):
        parts = urlparse(self.path).path.split("/")
        if len(parts) == 6 and parts[3] == "workers" and parts[5] == "revoke":
            revokes.append(parts[4])
            state.pop(parts[4], None)
            self.send_response(204)
            self.end_headers()
            return
        return self.not_found()


def start_web():
    env = os.environ.copy()
    env["RO_CONTROL_PLANE_URL"] = f"http://127.0.0.1:{MOCK_PORT}"
    env["RO_WEB_PORT"] = str(WEB_PORT)
    web_dir = os.path.abspath(os.path.join(os.path.dirname(__file__), ".."))
    manifest_path = os.path.join(web_dir, ".next", "routes-manifest.json")
    if os.path.exists(manifest_path):
        original = pathlib.Path(manifest_path).read_text()
        manifest = json.loads(original)
        modified = False
        for rw in manifest.get("rewrites", {}).get("afterFiles", []):
            if rw.get("source") == "/api/v1/:path*":
                dest = f"http://127.0.0.1:{MOCK_PORT}/api/v1/:path*"
                if rw.get("destination") != dest:
                    rw["destination"] = dest
                    modified = True
        if modified:
            pathlib.Path(manifest_path).write_text(json.dumps(manifest, indent=2))
            # Put the build's own destination back however the test ends.
            atexit.register(pathlib.Path(manifest_path).write_text, original)
    proc = subprocess.Popen(
        ["pnpm", "start", "--port", str(WEB_PORT)],
        cwd=web_dir,
        env=env,
        stdout=subprocess.DEVNULL,
        stderr=subprocess.STDOUT,
        start_new_session=True,
    )
    for _ in range(60):
        try:
            urllib.request.urlopen(f"http://127.0.0.1:{WEB_PORT}/login", timeout=1)
            return proc
        except Exception:
            time.sleep(0.5)
    os.killpg(proc.pid, signal.SIGKILL)
    sys.exit("Next.js did not start within 30 seconds")


def no_sideways_scroll(page, what):
    overflow = page.evaluate("document.documentElement.scrollWidth - window.innerWidth")
    assert overflow <= 0, f"{what}: {overflow}px of horizontal scroll"


def row_ids(page, root="[data-testid=app-sidebar-column]"):
    return page.eval_on_selector_all(
        f"{root} [data-testid^=sidebar-worker-wrk_]",
        "els => els.map(e => e.dataset.testid.replace('sidebar-worker-', ''))",
    )


def collapsed(page):
    return page.get_attribute(
        "[data-testid=app-sidebar-column] [data-testid=app-sidebar]", "data-collapsed"
    )


def wide_checks(browser):
    reset()
    ctx = browser.new_context(
        viewport={"width": 1440, "height": 900},
        extra_http_headers={"Cookie": "ro_session=valid_session"},
    )
    page = ctx.new_page()
    base = f"http://127.0.0.1:{WEB_PORT}"

    # 1. Expanded at 1440 px: online first, each by name (case aside); count.
    page.goto(f"{base}/")
    page.wait_for_selector("[data-testid=app-sidebar-column] [data-testid=sidebar-worker-wrk_zed01]")
    assert collapsed(page) == "false"
    assert row_ids(page) == ["wrk_app03", "wrk_zed01", "wrk_old02"], row_ids(page)
    assert page.inner_text("[data-testid=sidebar-worker-count]").strip() == "3"
    assert not page.is_visible("[data-testid=sidebar-drawer-button]")
    no_sideways_scroll(page, "1440 fleet")
    print("  ✓ [1440px] expanded; online first, by name; 3 workers")

    # 2. The current worker is marked in its workspace.
    page.click("[data-testid=app-sidebar-column] [data-testid=sidebar-worker-wrk_zed01] a")
    page.wait_for_url(f"{base}/workers/wrk_zed01")
    page.wait_for_selector(
        "[data-testid=app-sidebar-column] [data-testid=sidebar-worker-wrk_zed01] a[aria-current=page]"
    )
    assert page.locator("[data-testid=app-sidebar-column] a[aria-current=page]").count() == 1
    no_sideways_scroll(page, "1440 workspace")
    print("  ✓ [1440px] a row opens the workspace, which is marked current")

    # 3. Collapse persists across a reload; ⌘B/Ctrl-B expands it again.
    page.click("[data-testid=sidebar-collapse]")
    page.wait_for_function(
        "document.querySelector('[data-testid=app-sidebar-column] [data-testid=app-sidebar]').dataset.collapsed === 'true'"
    )
    width = page.eval_on_selector("[data-testid=app-sidebar-column]", "e => e.getBoundingClientRect().width")
    assert 50 <= width <= 60, width
    page.reload()
    page.wait_for_selector("[data-testid=app-sidebar-column] [data-testid=sidebar-worker-wrk_zed01]")
    assert collapsed(page) == "true"
    page.locator("body").click(position={"x": 700, "y": 20})
    page.keyboard.press("Control+b")
    page.wait_for_function(
        "document.querySelector('[data-testid=app-sidebar-column] [data-testid=app-sidebar]').dataset.collapsed === 'false'"
    )
    page.reload()
    page.wait_for_selector("[data-testid=app-sidebar-column] [data-testid=sidebar-worker-wrk_zed01]")
    assert collapsed(page) == "false"
    print("  ✓ [1440px] collapse (56 px) survives a reload; Ctrl-B expands it")

    # 4. ⋯ Details opens the Details tab.
    menu = "[data-testid=app-sidebar-column] [data-testid=sidebar-worker-wrk_app03] [data-testid=sidebar-worker-menu-button]"
    page.click(menu)
    page.click("[data-testid=sidebar-menu-details]")
    page.wait_for_url(f"{base}/workers/wrk_app03?tab=details")
    print("  ✓ [1440px] ⋯ Details opens the Details tab")

    # 5. ⋯ Rename: the new name shows in the sidebar at once.
    page.click(menu)
    page.click("[data-testid=sidebar-menu-rename]")
    page.wait_for_selector("[data-testid=rename-worker-dialog]")
    page.fill("[data-testid=rename-worker-dialog] input", "build-box")
    page.click("[data-testid=rename-worker-dialog] button[type=submit]")
    page.wait_for_selector("[data-testid=rename-worker-dialog]", state="hidden")
    page.wait_for_function(
        "document.querySelector('[data-testid=app-sidebar-column] [data-testid=sidebar-worker-wrk_app03]').innerText.includes('build-box')"
    )
    assert patches and patches[-1][0] == "wrk_app03" and patches[-1][1].get("name") == "build-box", patches
    print("  ✓ [1440px] ⋯ Rename renames, and the row shows it")

    # 6. ⋯ Revoke asks first; Cancel sends nothing; confirming revokes and
    # the row goes. Revoking the worker on screen ends on the fleet.
    page.click(menu)
    page.click("[data-testid=sidebar-menu-revoke]")
    page.wait_for_selector("[data-testid=revoke-confirm-dialog]")
    page.click("[data-testid=revoke-confirm-dialog] button:has-text('Cancel')")
    page.wait_for_selector("[data-testid=revoke-confirm-dialog]", state="hidden")
    assert revokes == [], revokes
    page.click(menu)
    page.click("[data-testid=sidebar-menu-revoke]")
    page.click("[data-testid=confirm-revoke-button]")
    page.wait_for_url(f"{base}/")
    page.wait_for_selector(
        "[data-testid=app-sidebar-column] [data-testid=sidebar-worker-wrk_app03]", state="detached"
    )
    assert revokes == ["wrk_app03"], revokes
    assert page.inner_text("[data-testid=sidebar-worker-count]").strip() == "2"
    print("  ✓ [1440px] ⋯ Revoke asks first, then revokes; the current worker's page ends on the fleet")
    ctx.close()


def medium_checks(browser):
    reset()
    ctx = browser.new_context(
        viewport={"width": 1100, "height": 800},
        extra_http_headers={"Cookie": "ro_session=valid_session"},
    )
    page = ctx.new_page()
    page.goto(f"http://127.0.0.1:{WEB_PORT}/")
    page.wait_for_selector("[data-testid=app-sidebar-column] [data-testid=sidebar-worker-wrk_zed01]")
    assert collapsed(page) == "true"
    link = "[data-testid=app-sidebar-column] [data-testid=sidebar-worker-wrk_zed01] a"
    assert page.get_attribute(link, "aria-label") == "zed-box"
    assert "online" in page.get_attribute(link, "title")
    no_sideways_scroll(page, "1100 fleet")
    print("  ✓ [1100px] collapsed by default; names in tooltips")
    ctx.close()


def narrow_checks(browser):
    reset()
    ctx = browser.new_context(
        viewport={"width": 390, "height": 844},
        extra_http_headers={"Cookie": "ro_session=valid_session"},
    )
    page = ctx.new_page()
    base = f"http://127.0.0.1:{WEB_PORT}"
    page.goto(f"{base}/")
    page.wait_for_selector("[data-testid=worker-card-wrk_zed01]")
    assert not page.is_visible("[data-testid=app-sidebar-column]")
    no_sideways_scroll(page, "390 fleet")

    page.click("[data-testid=sidebar-drawer-button]")
    page.wait_for_selector("[data-testid=sidebar-drawer] [data-testid=sidebar-worker-wrk_zed01]")
    assert row_ids(page, "[data-testid=sidebar-drawer]") == ["wrk_app03", "wrk_zed01", "wrk_old02"]
    page.keyboard.press("Escape")
    page.wait_for_selector("[data-testid=sidebar-drawer]", state="detached")

    page.click("[data-testid=sidebar-drawer-button]")
    page.click("[data-testid=sidebar-drawer] [data-testid=sidebar-worker-wrk_zed01] a")
    page.wait_for_url(f"{base}/workers/wrk_zed01")
    page.wait_for_selector("[data-testid=sidebar-drawer]", state="detached")
    no_sideways_scroll(page, "390 workspace")
    print("  ✓ [390px] no column; the menu button opens a drawer that closes on Escape and on navigation")
    ctx.close()


def main():
    print(f"[1/4] Starting mock control plane on 127.0.0.1:{MOCK_PORT}...")
    server = http.server.ThreadingHTTPServer(("127.0.0.1", MOCK_PORT), Mock)
    threading.Thread(target=server.serve_forever, daemon=True).start()

    print(f"[2/4] Starting Next.js on port {WEB_PORT}...")
    web = start_web()
    print("[3/4] Running the sidebar checks...")
    try:
        with sync_playwright() as p:
            browser = p.chromium.launch(headless=True)
            wide_checks(browser)
            medium_checks(browser)
            narrow_checks(browser)
            browser.close()
        print("[4/4] ALL SIDEBAR CHECKS PASSED")
    finally:
        try:
            os.killpg(web.pid, signal.SIGTERM)
            web.wait(timeout=5)
        except Exception:
            with contextlib.suppress(Exception):
                os.killpg(web.pid, signal.SIGKILL)


if __name__ == "__main__":
    main()
