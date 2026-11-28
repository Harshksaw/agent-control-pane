"""Remove this worker (R4, D-060; spec 2026-11-02-remove-worker-design.md §7).

The Details tab's danger zone offers Remove only while the worker is offline,
asks first, and ends on the fleet page on 204 or 404. A refusal stays in the
dialog: worker_online refreshes the worker, executions_unended explains.
Runs at desktop (1280x800) and phone (375x812) widths against a mock API.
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

MOCK_PORT = 8911
WEB_PORT = 3911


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


# How each worker's DELETE is answered: "ok" (204, then gone), "gone" (404),
# "online" (it reconnected: 409 worker_online, and it is online from then),
# "unended" (409 executions_unended).
INITIAL = [
    (worker("wrk_old01", "old-laptop", "offline"), "ok"),
    (worker("wrk_live02", "my-vps", "online"), "ok"),
    (worker("wrk_race03", "flaky-box", "offline"), "online"),
    (worker("wrk_busy04", "build-box", "offline"), "unended"),
    (worker("wrk_gone05", "already-gone", "offline"), "gone"),
]

state = {}
deletes = []  # worker ids, in the order DELETE reached the mock


def reset():
    state.clear()
    for w, answer in INITIAL:
        state[w["id"]] = {"worker": copy.deepcopy(w), "answer": answer, "removed": False}
    deletes.clear()


class Mock(http.server.BaseHTTPRequestHandler):
    def log_message(self, format, *args):
        pass

    def send_json(self, status, body, content_type="application/json"):
        self.send_response(status)
        self.send_header("Content-Type", content_type)
        self.end_headers()
        if body is not None:
            self.wfile.write(json.dumps(body).encode())

    def problem(self, status, code, detail):
        self.send_json(
            status,
            {
                "type": "about:blank",
                "title": code,
                "status": status,
                "code": code,
                "detail": detail,
            },
            "application/problem+json",
        )

    def live(self, wid):
        s = state.get(wid)
        return s if s and not s["removed"] else None

    def do_GET(self):
        path = urlparse(self.path).path
        if path == "/api/v1/auth/me":
            return self.send_json(200, {"id": "acct_01", "email": "test@example.com"})
        if path == "/api/v1/workers":
            return self.send_json(
                200, {"workers": [s["worker"] for s in state.values() if not s["removed"]]}
            )
        if path == "/api/v1/system/status":
            return self.send_json(
                200, {"control_plane": {"status": "ok"}, "database": {"status": "ok"}, "context_engine": {"status": "ok"}, "workers": {"total": 0, "online": 0}}
            )
        parts = path.split("/")
        if path.startswith("/api/v1/workers/") and len(parts) >= 5:
            s = self.live(parts[4])
            if not s:
                return self.problem(404, "not_found", "no such worker")
            if len(parts) == 5:
                return self.send_json(200, s["worker"])
            if parts[5] == "sessions":
                return self.send_json(200, {"sessions": []})
        self.send_response(404)
        self.end_headers()

    def do_DELETE(self):
        parts = urlparse(self.path).path.split("/")
        if len(parts) != 5 or parts[3] != "workers":
            self.send_response(404)
            self.end_headers()
            return
        wid = parts[4]
        deletes.append(wid)
        s = self.live(wid)
        if not s or s["answer"] == "gone":
            return self.problem(404, "not_found", "no such worker")
        if s["worker"]["status"] == "online":
            return self.problem(409, "worker_online", "the worker is connected")
        if s["answer"] == "online":
            s["worker"]["status"] = "online"
            return self.problem(409, "worker_online", "the worker is connected")
        if s["answer"] == "unended":
            return self.problem(409, "executions_unended", "a run on this worker has not ended")
        s["removed"] = True
        self.send_response(204)
        self.end_headers()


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


def open_danger_zone(page, wid):
    page.goto(f"http://127.0.0.1:{WEB_PORT}/workers/{wid}?tab=details")
    page.wait_for_selector("[data-testid=details-tab-content]")
    page.click("[data-testid=details-danger-toggle]")
    page.wait_for_selector("[data-testid=remove-worker-button]")


def no_sideways_scroll(page, what):
    overflow = page.evaluate("document.documentElement.scrollWidth - window.innerWidth")
    assert overflow <= 0, f"{what}: {overflow}px of horizontal scroll"


def run_checks(browser, width, height):
    reset()
    ctx = browser.new_context(
        viewport={"width": width, "height": height},
        extra_http_headers={"Cookie": "ro_session=valid_session"},
    )
    page = ctx.new_page()
    base = f"http://127.0.0.1:{WEB_PORT}"
    tag = f"[{width}px]"

    # 1. Online: disabled, with its hint; nothing can be sent.
    open_danger_zone(page, "wrk_live02")
    assert page.is_disabled("[data-testid=remove-worker-button]")
    hint = page.inner_text("[data-testid=remove-worker-hint]")
    assert hint == "Stop ro-worker on the machine, or revoke it, to remove it.", hint
    page.click("[data-testid=remove-worker-button]", force=True)
    page.wait_for_timeout(300)
    assert not page.is_visible("[data-testid=remove-confirm-dialog]")
    assert deletes == [], deletes
    no_sideways_scroll(page, f"{tag} details, online")
    print(f"  ✓ {tag} an online worker's Remove is disabled, with its hint")

    # 2. Offline: enabled, asks first; Cancel changes nothing.
    open_danger_zone(page, "wrk_old01")
    assert page.is_enabled("[data-testid=remove-worker-button]")
    assert not page.is_visible("[data-testid=remove-worker-hint]")
    page.click("[data-testid=remove-worker-button]")
    page.wait_for_selector("[data-testid=remove-confirm-dialog]")
    dialog = page.inner_text("[data-testid=remove-confirm-dialog]")
    assert "Remove old-laptop?" in dialog, dialog
    assert (
        "It disappears from your fleet and can no longer connect. Its history is kept." in dialog
    ), dialog
    assert "If the machine joins again, it comes back with its history." in dialog, dialog
    no_sideways_scroll(page, f"{tag} remove dialog")
    page.click("[data-testid=cancel-remove-button]")
    page.wait_for_selector("[data-testid=remove-confirm-dialog]", state="hidden")
    assert deletes == [], deletes
    assert page.url.startswith(f"{base}/workers/wrk_old01")
    print(f"  ✓ {tag} the dialog names the worker and says what Remove does; Cancel sends nothing")

    # 3. Remove: 204, back on the fleet, and the worker is gone from it.
    page.click("[data-testid=remove-worker-button]")
    page.click("[data-testid=confirm-remove-button]")
    page.wait_for_url(f"{base}/")
    page.wait_for_selector("[data-testid=worker-card-wrk_live02]")
    assert not page.is_visible("[data-testid=worker-card-wrk_old01]")
    assert deletes == ["wrk_old01"], deletes
    print(f"  ✓ {tag} an offline worker is removed and leaves the fleet")

    # 4. 404 (removed elsewhere already) is done too: back on the fleet.
    open_danger_zone(page, "wrk_gone05")
    page.click("[data-testid=remove-worker-button]")
    page.click("[data-testid=confirm-remove-button]")
    page.wait_for_url(f"{base}/")
    assert deletes == ["wrk_old01", "wrk_gone05"], deletes
    print(f"  ✓ {tag} a 404 counts as removed")

    # 5. worker_online: it reconnected. Said in the dialog, the worker
    # refreshed, and Remove is no longer offered.
    open_danger_zone(page, "wrk_race03")
    page.click("[data-testid=remove-worker-button]")
    page.click("[data-testid=confirm-remove-button]")
    page.wait_for_selector("[data-testid=remove-worker-error]")
    err = page.inner_text("[data-testid=remove-worker-error]")
    assert "reconnected" in err, err
    assert not page.is_visible("[data-testid=remove-worker-online-hint]")
    # The page asks for the worker again at once, not at its next 5 s poll.
    page.wait_for_function(
        "document.querySelector('[data-testid=confirm-remove-button]')?.disabled === true",
        timeout=1500,
    )
    assert page.url.startswith(f"{base}/workers/wrk_race03")
    # Offline again (a later poll): the message no longer holds and goes.
    state["wrk_race03"]["worker"]["status"] = "offline"
    page.wait_for_selector("[data-testid=remove-worker-error]", state="hidden", timeout=8000)
    assert page.is_enabled("[data-testid=confirm-remove-button]")
    state["wrk_race03"]["worker"]["status"] = "online"
    page.wait_for_selector("[data-testid=confirm-remove-button]:disabled", timeout=8000)
    page.click("[data-testid=cancel-remove-button]")
    page.wait_for_selector("[data-testid=remove-confirm-dialog]", state="hidden")
    assert page.is_disabled("[data-testid=remove-worker-button]")
    assert page.is_visible("[data-testid=remove-worker-hint]")
    print(f"  ✓ {tag} worker_online says it reconnected and refreshes the worker")

    # 5b. Online while the dialog is open (the page's poll): Remove goes
    # disabled and the dialog says why.
    open_danger_zone(page, "wrk_busy04")
    page.click("[data-testid=remove-worker-button]")
    page.wait_for_selector("[data-testid=remove-confirm-dialog]")
    assert not page.is_visible("[data-testid=remove-worker-online-hint]")
    state["wrk_busy04"]["worker"]["status"] = "online"
    page.wait_for_selector("[data-testid=remove-worker-online-hint]", timeout=8000)
    assert page.is_disabled("[data-testid=confirm-remove-button]")
    state["wrk_busy04"]["worker"]["status"] = "offline"
    page.wait_for_selector("[data-testid=remove-worker-online-hint]", state="hidden", timeout=8000)
    page.click("[data-testid=cancel-remove-button]")
    page.wait_for_selector("[data-testid=remove-confirm-dialog]", state="hidden")
    print(f"  ✓ {tag} going online with the dialog open disables Remove and says why")

    # 6. executions_unended: says a run is still open; stays on the page.
    open_danger_zone(page, "wrk_busy04")
    page.click("[data-testid=remove-worker-button]")
    page.click("[data-testid=confirm-remove-button]")
    page.wait_for_selector("[data-testid=remove-worker-error]")
    err = page.inner_text("[data-testid=remove-worker-error]")
    assert "A run is still open on this worker" in err, err
    assert page.url.startswith(f"{base}/workers/wrk_busy04")
    # Opening the dialog again starts without the old message.
    page.click("[data-testid=cancel-remove-button]")
    page.wait_for_selector("[data-testid=remove-confirm-dialog]", state="hidden")
    page.click("[data-testid=remove-worker-button]")
    page.wait_for_selector("[data-testid=remove-confirm-dialog]")
    assert not page.is_visible("[data-testid=remove-worker-error]")
    print(f"  ✓ {tag} executions_unended says a run is still open")

    ctx.close()


def main():
    print(f"[1/4] Starting mock control plane on 127.0.0.1:{MOCK_PORT}...")
    server = http.server.ThreadingHTTPServer(("127.0.0.1", MOCK_PORT), Mock)
    threading.Thread(target=server.serve_forever, daemon=True).start()

    print(f"[2/4] Starting Next.js on port {WEB_PORT}...")
    web = start_web()
    print("[3/4] Running the Remove worker checks...")
    try:
        with sync_playwright() as p:
            browser = p.chromium.launch(headless=True)
            for width, height in ((1280, 800), (375, 812)):
                run_checks(browser, width, height)
            browser.close()
        print("[4/4] ALL REMOVE WORKER CHECKS PASSED")
    finally:
        try:
            os.killpg(web.pid, signal.SIGTERM)
            web.wait(timeout=5)
        except Exception:
            with contextlib.suppress(Exception):
                os.killpg(web.pid, signal.SIGKILL)


if __name__ == "__main__":
    main()
