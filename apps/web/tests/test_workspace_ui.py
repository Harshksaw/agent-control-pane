import atexit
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

MOCK_PORT = 8299
WEB_PORT = 3299

workers_db = [
    {
        "id": "wrk_online01",
        "display_name": "my-vps",
        "host_name": "ip-10-0-0-5",
        "name": "my-vps",
        "icon": {"glyph": "rocket", "color": "violet"},
        "status": "online",
        "os": "linux",
        "architecture": "arm64",
        "worker_version": "v0.2.1",
        "capabilities": {
            "agents": ["claude-code", "shell"],
            "features": ["tmux"],
            "cpu_count": 4,
            "memory_bytes": 8589934592,
        },
        "first_seen_at": "2026-10-18T08:00:00Z",
        "last_connected_at": "2026-10-18T10:00:00Z",
        "session": {
            "id": "wsess_01",
            "protocol_version": "1",
            "started_at": "2026-10-18T10:00:00Z",
            "last_heartbeat_at": "2026-10-18T10:45:00Z",
            "ended_at": None,
        },
    },
    {
        "id": "wrk_offline02",
        "display_name": "gpu-box",
        "host_name": "gpu-box",
        "name": None,
        "icon": None,
        "status": "offline",
        "os": "linux",
        "architecture": "x86_64",
        "worker_version": "v0.2.0",
        "capabilities": {
            "agents": ["codex"],
            "features": ["tmux"],
            "cpu_count": 16,
            "memory_bytes": 34359738368,
        },
        "first_seen_at": "2026-10-17T12:00:00Z",
        "last_connected_at": "2026-10-18T08:00:00Z",
        "session": {
            "id": "wsess_02",
            "protocol_version": "1",
            "started_at": "2026-10-18T06:00:00Z",
            "last_heartbeat_at": "2026-10-18T08:00:00Z",
            "ended_at": "2026-10-18T08:02:00Z",
            "end_reason": "heartbeat_timeout",
        },
    },
]

sessions_db = {
    "wrk_online01": [
        {
            "id": "tsess_live",
            "tmux_name": "ro-main",
            "slot": "main",
            "agent_type": "claude-code",
            "workspace_dir": "/home/ro-agent/ro-workspace",
            "status": "running",
            "start_request_id": "",
            "started_at": "2026-10-18T10:05:00Z",
            "ended_at": None,
        },
        {
            "id": "tsess_old",
            "tmux_name": "ro-old",
            "slot": "main",
            "agent_type": "claude-code",
            "workspace_dir": "/home/ro-agent/ro-workspace",
            "status": "exited",
            "start_request_id": "",
            "started_at": "2026-10-18T09:00:00Z",
            "ended_at": "2026-10-18T09:45:00Z",
        },
    ],
    "wrk_offline02": [],
}

revoked_workers = set()
patches = []  # PATCH bodies, in order, as the UI sent them

# The file browser (D-047, spec §4.5). Answers by (worker id, path): a body
# for 200, files_problem(...) for an error, or a list of those, used one
# per request with the last one kept. A path with no answer is 404 not_found.
files_listings = {
    ("wrk_online01", "/home/ro-agent/ro-workspace"): {
        "path": "/home/ro-agent/ro-workspace",
        "root": "/home/ro-agent/projects",
        "parent": None,
        "git": None,
        "entries": [
            {
                "name": "notes.md",
                "path": "/home/ro-agent/ro-workspace/notes.md",
                "kind": "file",
                "size": 12,
                "modified_at": "2026-10-18T10:00:00Z",
                "git": None,
                "ignored": False,
                "sensitive": False,
                "outside_root": False,
                "changed_inside": False,
                "invalid_name": False,
            }
        ],
        "truncated": False,
    },
}
files_contents = {}
files_requests = []  # (worker id, "list" or "read", query dict), as the page sent them
files_answered = []  # one worker id per answer sent, so a test can wait for none in flight


def files_problem(status, code, detail=None):
    return {"_problem": True, "status": status, "code": code, "detail": detail}


def files_answer(table, key):
    answer = table.get(key)
    if isinstance(answer, list):
        answer = answer.pop(0) if len(answer) > 1 else answer[0]
    if answer is None:
        return files_problem(404, "not_found", "no such file or directory")
    return answer


class MockControlPlaneHandler(http.server.BaseHTTPRequestHandler):
    def log_message(self, format, *args):
        pass

    def do_GET(self):
        parsed = urlparse(self.path)

        if parsed.path == "/api/v1/auth/me":
            self.send_response(200)
            self.send_header("Content-Type", "application/json")
            self.end_headers()
            self.wfile.write(json.dumps({"id": "acct_01", "email": "test@example.com"}).encode())
            return

        if parsed.path == "/api/v1/workers":
            self.send_response(200)
            self.send_header("Content-Type", "application/json")
            self.end_headers()
            active = [w for w in workers_db if w["id"] not in revoked_workers]
            self.wfile.write(json.dumps({"workers": active}).encode())
            return

        if parsed.path.startswith("/api/v1/workers/") and (
            parsed.path.endswith("/files") or parsed.path.endswith("/files/content")
        ):
            worker_id = parsed.path.split("/")[4]
            query = {k: v[0] for k, v in parse_qs(parsed.query).items()}
            reading = parsed.path.endswith("/content")
            files_requests.append((worker_id, "read" if reading else "list", query))
            path = query.get("path", "")
            if reading:
                answer = files_answer(files_contents, (worker_id, path))
                # A body marked _sensitive needs allow_sensitive=1, as the worker's does.
                if answer.get("_sensitive") and query.get("allow_sensitive") != "1":
                    answer = files_problem(409, "confirm_sensitive", "a sensitive name")
            else:
                answer = files_answer(files_listings, (worker_id, path))
            if answer.get("_problem"):
                self.send_response(answer["status"])
                self.send_header("Content-Type", "application/problem+json")
                self.end_headers()
                body = {"type": "about:blank", "title": answer["code"], "status": answer["status"], "code": answer["code"]}
                if answer["detail"]:
                    body["detail"] = answer["detail"]
                self.wfile.write(json.dumps(body).encode())
                files_answered.append(worker_id)
                return
            self.send_response(200)
            self.send_header("Content-Type", "application/json")
            self.end_headers()
            self.wfile.write(json.dumps({k: v for k, v in answer.items() if not k.startswith("_")}).encode())
            files_answered.append(worker_id)
            return

        if parsed.path.startswith("/api/v1/workers/") and parsed.path.endswith("/sessions"):
            worker_id = parsed.path.split("/")[4]
            if worker_id in revoked_workers:
                self.send_response(404)
                self.send_header("Content-Type", "application/json")
                self.end_headers()
                self.wfile.write(json.dumps({"title": "Not Found", "status": 404}).encode())
                return
            sessions = sessions_db.get(worker_id, [])
            self.send_response(200)
            self.send_header("Content-Type", "application/json")
            self.end_headers()
            self.wfile.write(json.dumps({"sessions": sessions}).encode())
            return

        if parsed.path.startswith("/api/v1/workers/"):
            worker_id = parsed.path.split("/")[4]
            if worker_id in revoked_workers:
                self.send_response(404)
                self.send_header("Content-Type", "application/json")
                self.end_headers()
                self.wfile.write(json.dumps({"title": "Not Found", "status": 404}).encode())
                return
            match = next((w for w in workers_db if w["id"] == worker_id), None)
            if not match:
                self.send_response(404)
                self.send_header("Content-Type", "application/json")
                self.end_headers()
                self.wfile.write(json.dumps({"title": "Not Found", "status": 404}).encode())
                return
            self.send_response(200)
            self.send_header("Content-Type", "application/json")
            self.end_headers()
            self.wfile.write(json.dumps(match).encode())
            return

        if parsed.path == "/api/v1/system/status":
            self.send_response(200)
            self.send_header("Content-Type", "application/json")
            self.end_headers()
            self.wfile.write(
                json.dumps({
                    "control_plane": {"status": "ok", "version": "v0.8.0-test"},
                    "database": {"status": "ok"},
                    "context_engine": {"status": "ok"},
                    "workers": {"total": 2, "online": 1},
                }).encode()
            )
            return

        self.send_response(404)
        self.end_headers()

    def do_POST(self):
        parsed = urlparse(self.path)

        if parsed.path.startswith("/api/v1/workers/") and parsed.path.endswith("/revoke"):
            worker_id = parsed.path.split("/")[4]
            revoked_workers.add(worker_id)
            self.send_response(200)
            self.send_header("Content-Type", "application/json")
            self.end_headers()
            self.wfile.write(json.dumps({"revoked": True}).encode())
            return

        self.send_response(404)
        self.end_headers()


    def do_PATCH(self):
        parsed = urlparse(self.path)
        worker_id = parsed.path.split("/")[4] if parsed.path.startswith("/api/v1/workers/") else ""
        match = next((w for w in workers_db if w["id"] == worker_id), None)
        if not match:
            self.send_response(404)
            self.end_headers()
            return
        body = json.loads(self.rfile.read(int(self.headers.get("Content-Length", 0))) or b"{}")
        patches.append(body)
        if body.get("name") == "taken":
            self.send_response(400)
            self.send_header("Content-Type", "application/problem+json")
            self.end_headers()
            self.wfile.write(json.dumps({"title": "Bad Request", "status": 400, "detail": "that name is not allowed here"}).encode())
            return
        if "name" in body:
            match["name"] = body["name"].strip() if body["name"] is not None else None
            match["display_name"] = match["name"] or match["host_name"]
        if "icon" in body:
            match["icon"] = body["icon"]
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.end_headers()
        self.wfile.write(json.dumps(match).encode())


def run_mock_server():
    server = http.server.ThreadingHTTPServer(("127.0.0.1", MOCK_PORT), MockControlPlaneHandler)
    server.serve_forever()


def main():
    print(f"[1/4] Starting mock control plane on 127.0.0.1:{MOCK_PORT}...")
    mock_thread = threading.Thread(target=run_mock_server, daemon=True)
    mock_thread.start()

    print(f"[2/4] Starting Next.js app on port {WEB_PORT}...")
    env = os.environ.copy()
    env["RO_CONTROL_PLANE_URL"] = f"http://127.0.0.1:{MOCK_PORT}"
    env["RO_WEB_PORT"] = str(WEB_PORT)
    worktree_apps_web = os.path.abspath(os.path.join(os.path.dirname(__file__), ".."))

    # Rewrite proxy destination in manifest if needed
    manifest_path = os.path.join(worktree_apps_web, ".next", "routes-manifest.json")
    if os.path.exists(manifest_path):
        try:
            with open(manifest_path, "r") as f:
                original = f.read()
            manifest = json.loads(original)
            modified = False
            for rw in manifest.get("rewrites", {}).get("afterFiles", []):
                if rw.get("source") == "/api/v1/:path*":
                    dest = f"http://127.0.0.1:{MOCK_PORT}/api/v1/:path*"
                    if rw.get("destination") != dest:
                        rw["destination"] = dest
                        modified = True
            if modified:
                with open(manifest_path, "w") as f:
                    json.dump(manifest, f, indent=2)
                # Put the build's own destination back however the test ends,
                # or a later `pnpm start` of this build proxies to the mock.
                atexit.register(pathlib.Path(manifest_path).write_text, original)
        except Exception as e:
            print(f"Warning: could not inspect routes-manifest.json: {e}")

    web_proc = subprocess.Popen(
        ["pnpm", "start", "--port", str(WEB_PORT)],
        cwd=worktree_apps_web,
        env=env,
        # Nothing reads a pipe once the server is up, and a full one would
        # block next start mid-test.
        stdout=subprocess.DEVNULL,
        stderr=subprocess.STDOUT,
        start_new_session=True,
    )

    ready = False
    for _ in range(60):
        try:
            urllib.request.urlopen(f"http://127.0.0.1:{WEB_PORT}/login", timeout=1)
            ready = True
            break
        except Exception:
            time.sleep(0.5)

    if not ready:
        os.killpg(web_proc.pid, signal.SIGKILL)
        sys.exit("Next.js did not start within 30 seconds")

    print(f"[3/4] Running Playwright U7 tests against http://127.0.0.1:{WEB_PORT}...")
    try:
        with sync_playwright() as p:
            browser = p.chromium.launch(headless=True)
            context = browser.new_context(
                viewport={"width": 1280, "height": 800},
                extra_http_headers={"Cookie": "ro_session=valid_session"},
            )
            page = context.new_page()

            # 1. Fleet Dashboard: Two workers render as two cards
            print("  1. Checking fleet dashboard renders two cards...")
            page.goto(f"http://127.0.0.1:{WEB_PORT}/")
            page.wait_for_selector("[data-testid=worker-card-wrk_online01]")
            page.wait_for_selector("[data-testid=worker-card-wrk_offline02]")
            assert page.is_visible("text=my-vps")
            assert page.is_visible("text=gpu-box")
            assert page.is_visible("text=Claude Code")
            assert page.is_visible("text=Codex")
            print("  ✓ Two worker cards visible with agent labels")

            # 1b. The top bar counts by the cards' rule (§11.4.2, §11.1): my-vps
            # is online with a running session; gpu-box is offline. It says
            # "running", not "working", until B1.
            page.wait_for_function(
                "document.querySelector('[data-testid=fleet-running-count]')?.textContent === '1 running'",
                timeout=8000,
            )
            print("  ✓ The top bar says 1 running, matching the cards")

            # 2. Offline end reason on card (§6.3)
            print("  2. Checking offline card shows end reason in words...")
            assert page.is_visible("text=stopped responding")
            print("  ✓ Offline card displays end reason 'stopped responding'")

            # 3. Filter buttons: all, online, offline
            print("  3. Testing filter buttons...")
            page.click("[data-testid=filter-offline]")
            page.wait_for_selector("[data-testid=worker-card-wrk_offline02]")
            assert not page.is_visible("[data-testid=worker-card-wrk_online01]")
            print("  ✓ Offline filter shows only offline worker")

            page.click("[data-testid=filter-online]")
            page.wait_for_selector("[data-testid=worker-card-wrk_online01]")
            assert not page.is_visible("[data-testid=worker-card-wrk_offline02]")
            print("  ✓ Online filter shows only online worker")

            page.click("[data-testid=filter-all]")
            page.wait_for_selector("[data-testid=worker-card-wrk_online01]")
            page.wait_for_selector("[data-testid=worker-card-wrk_offline02]")
            print("  ✓ All filter restores both workers")

            # 3b. The top bar (§11.1, U12): each fleet number links to its filter.
            print("  3b. Checking the top bar's fleet numbers and service health...")
            assert page.inner_text("[data-testid=fleet-online-count]").strip() == "1/2 online"
            assert page.inner_text("[data-testid=fleet-offline-count]").strip() == "1 offline"
            page.click("[data-testid=fleet-offline-count]")
            page.wait_for_function("location.search === '?filter=offline'")
            page.wait_for_function("!document.querySelector('[data-testid=worker-card-wrk_online01]')")
            assert page.is_visible("[data-testid=worker-card-wrk_offline02]")
            assert "bg-blue-600" in page.get_attribute("[data-testid=filter-offline]", "class")
            page.click("[data-testid=fleet-running-count]")
            page.wait_for_function("location.search === '?filter=running'")
            page.wait_for_function("!document.querySelector('[data-testid=worker-card-wrk_offline02]')")
            assert page.is_visible("[data-testid=worker-card-wrk_online01]")
            page.click("[data-testid=filter-all]")
            page.wait_for_function("location.search === ''")
            page.wait_for_selector("[data-testid=worker-card-wrk_offline02]")
            print("  ✓ 1/2 online · 1 running · 1 offline, each filtering the fleet through the URL")

            # Service health: green when every component is ok; the popover
            # lists the components with versions, and the account menu no
            # longer has its own service status.
            page.wait_for_selector("[data-testid=service-health-button][data-health=ok]")
            page.click("[data-testid=service-health-button]")
            panel = page.inner_text("[data-testid=service-status-panel]")
            assert "Database" in panel and "connected · v0.8.0-test" in panel, panel
            page.keyboard.press("Escape")
            page.wait_for_selector("[data-testid=service-status-panel]", state="detached")
            page.click("[data-testid=account-menu-button]")
            page.wait_for_selector("[data-testid=sign-out-button]")
            assert page.locator("text=Service status").count() == 0
            page.keyboard.press("Escape")
            print("  ✓ Service health dot is green; its popover lists components and versions")

            # 3c. Onboarding Tour button in header and modal dialog
            print("  3c. Testing Onboarding Tour on fleet...")
            page.wait_for_selector("[data-testid=nav-tour-button]")
            assert page.is_visible("[data-testid=nav-tour-button]")
            page.click("[data-testid=nav-tour-button]")
            page.wait_for_selector("[data-testid=onboarding-tour-dialog]")
            assert "Machine Switcher" in page.inner_text("[data-testid=tour-step-title]")
            page.click("[data-testid=tour-next-button]")
            page.wait_for_selector("[data-testid=tour-step-title]:has-text('Connect Remote Machines')")
            page.keyboard.press("Escape")
            page.wait_for_selector("[data-testid=onboarding-tour-modal]", state="hidden")
            print("  ✓ Onboarding tour opens, advances step, and closes on Escape")

            # 4. Open workspace for online worker
            print("  4. Opening workspace for online worker...")
            page.click("[data-testid=worker-card-wrk_online01] a:has-text('Open workspace')")
            page.wait_for_url("**/workers/wrk_online01")
            page.wait_for_selector("text=my-vps")
            page.wait_for_selector("[data-testid=tab-terminal]")
            page.wait_for_selector("[data-testid=tab-sessions]")
            page.wait_for_selector("[data-testid=tab-details]")
            print("  ✓ Navigated to /workers/wrk_online01 workspace with tabs")

            # 5. Workspace space (§11.2, U14)
            print("  5. Checking the one-row header, terminal height, rail and focus mode...")
            header = page.locator("[data-testid=workspace-header]").bounding_box()
            name = page.locator("[data-testid=workspace-worker-name]").bounding_box()
            tabs = page.locator("[data-testid=tab-terminal]").bounding_box()
            assert abs((name["y"] + name["height"] / 2) - (tabs["y"] + tabs["height"] / 2)) < 12, "tabs share the name's row"
            assert tabs["y"] + tabs["height"] <= header["y"] + header["height"]
            page.wait_for_selector(".xterm")
            frame = page.locator(".xterm").locator("xpath=../..").bounding_box()
            assert frame["height"] >= 360, frame
            bottom = frame["y"] + frame["height"]
            assert 800 - 40 <= bottom <= 800, f"terminal fills the height: {frame}"
            assert page.evaluate("document.documentElement.scrollHeight") <= 800, "no page scroll"
            print("  ✓ Tabs on the header row; the terminal fills the height")

            # From 1024 to 1439 px the rail starts closed; the choice persists.
            assert page.is_visible("[data-testid=rail-toggle]")
            assert not page.is_visible("[data-testid=workspace-rail]")
            page.click("[data-testid=rail-toggle]")
            page.wait_for_selector("[data-testid=workspace-rail]")
            assert page.is_visible("[data-testid=workspace-rail] >> text=Machine")
            assert page.is_visible("[data-testid=workspace-rail] >> text=Recent Activity")
            page.reload()
            page.wait_for_selector("[data-testid=workspace-rail]")
            print("  ✓ Rail opens from the header and stays open after a reload")

            page.click("[data-testid=rail-machine-toggle]")
            assert page.get_attribute("[data-testid=rail-machine-toggle]", "aria-expanded") == "false"
            assert not page.is_visible("[data-testid=workspace-rail] >> text=Platform")
            page.click("[data-testid=rail-machine-toggle]")
            assert page.is_visible("[data-testid=workspace-rail] >> text=Platform")
            print("  ✓ Rail sections collapse and expand")

            page.evaluate("document.activeElement && document.activeElement.blur()")
            page.keyboard.press("Control+.")
            page.wait_for_selector("[data-testid=workspace-rail]", state="hidden")
            page.reload()
            page.wait_for_selector(".xterm")
            assert not page.is_visible("[data-testid=workspace-rail]")
            print("  ✓ Ctrl-. closes the rail, and that persists too")

            # Keys typed into the terminal belong to the agent.
            # xterm consumes most Ctrl keys itself; Meta (⌘) ones reach the page.
            page.click(".xterm")
            # One key at a time: a pair of rail toggles would cancel out.
            for combo in ("Control+.", "Control+K", "Meta+.", "Meta+K"):
                page.keyboard.press(combo)
                page.wait_for_timeout(100)
                assert not page.is_visible("[data-testid=workspace-rail]"), combo
                assert not page.is_visible("input[placeholder='Search machines…']"), combo
            assert not page.is_visible("[data-testid=workspace-rail]")
            assert not page.is_visible("input[placeholder='Search machines…']")
            print("  ✓ Shortcuts do nothing while the terminal has focus")

            # Focus mode: only the terminal and a slim exit bar, same terminal.
            page.evaluate("document.querySelector('.xterm').dataset.mark = 'kept'")
            page.click("[data-testid=focus-mode-button]")
            page.wait_for_selector("[data-testid=focus-bar]")
            assert not page.is_visible("[data-testid=workspace-header]")
            assert not page.is_visible("[data-testid=header-add-worker-button]")
            frame = page.locator(".xterm").locator("xpath=../..").bounding_box()
            assert frame["y"] < 60 and 800 - 4 <= frame["y"] + frame["height"] <= 800, frame
            # Esc belongs to the terminal; the shortcut is ignored there too.
            page.click(".xterm")
            page.keyboard.press("Escape")
            page.keyboard.press("Control+Shift+F")
            assert page.is_visible("[data-testid=focus-bar]")
            page.click("[data-testid=focus-exit-button]")
            page.wait_for_selector("[data-testid=workspace-header]")
            assert page.is_visible("[data-testid=header-add-worker-button]")
            assert page.evaluate("document.querySelector('.xterm').dataset.mark") == "kept"
            page.evaluate("document.activeElement && document.activeElement.blur()")
            page.keyboard.press("Control+Shift+F")
            page.wait_for_selector("[data-testid=focus-bar]")
            page.click("[data-testid=focus-exit-button]")
            page.wait_for_selector("[data-testid=workspace-header]")
            assert page.evaluate("document.querySelector('.xterm').dataset.mark") == "kept"
            print("  ✓ Focus mode enters and exits by button and shortcut without a remount")

            # Focus mode ends with the terminal; a reconnect does not bring it back.
            page.click("[data-testid=focus-mode-button]")
            page.wait_for_selector("[data-testid=focus-bar]")
            workers_db[0]["status"] = "offline"
            page.wait_for_selector("[data-testid=offline-panel]", timeout=15000)
            assert not page.is_visible("[data-testid=focus-bar]")
            workers_db[0]["status"] = "online"
            page.wait_for_selector(".xterm", timeout=15000)
            page.wait_for_timeout(500)
            assert not page.is_visible("[data-testid=focus-bar]")
            assert page.is_visible("[data-testid=workspace-header]")
            print("  ✓ Focus mode ends when the worker goes offline and stays off")

            # 6. Sessions tab
            print("  6. Checking Sessions tab...")
            page.click("[data-testid=tab-sessions]")
            page.wait_for_selector("[data-testid=sessions-tab-content]")
            # Below sm the same sessions render as cards; at 1280px the table shows.
            assert page.is_visible("[data-testid=sessions-tab-content] table >> text=ro-main")
            assert page.is_visible("[data-testid=sessions-tab-content] table >> text=ro-old")
            print("  ✓ Sessions tab lists running and exited sessions")

            # 7. Details tab and Revoke dialog
            print("  7. Checking Details tab and Revoke confirmation dialog...")
            page.click("[data-testid=tab-details]")
            page.wait_for_selector("[data-testid=details-tab-content]")
            assert page.is_visible("text=Machine Facts")
            assert page.is_visible("text=arm64")
            # The danger zone starts closed (§11.2).
            assert not page.is_visible("[data-testid=revoke-worker-button]")
            page.click("[data-testid=details-danger-toggle]")
            assert page.is_visible("[data-testid=revoke-worker-button]")

            # Revoke asks first (§5.2, U7)
            page.click("[data-testid=revoke-worker-button]")
            page.wait_for_selector("[data-testid=revoke-confirm-dialog]")
            assert page.is_visible("text=Revoke this worker?")
            assert page.is_visible("text=The machine must be joined again with a new code to reconnect.")
            print("  ✓ Revoke dialog opened with warning before proceeding")

            # Cancel dialog
            page.click("button:has-text('Cancel')")
            page.wait_for_selector("[data-testid=revoke-confirm-dialog]", state="hidden")
            print("  ✓ Revoke cancelled cleanly")

            # 7b. Rename and icon from the workspace (D-032)
            print("  7b. Renaming the worker and picking an icon...")
            assert page.inner_text("[data-testid=details-host-name]") == "ip-10-0-0-5"
            page.click("[data-testid=details-rename-button]")
            page.wait_for_selector("[data-testid=rename-worker-dialog]")
            assert page.input_value("[data-testid=rename-name-input]") == "my-vps"
            assert page.is_disabled("[data-testid=rename-save-button]"), "nothing changed yet"
            page.click("[data-testid=rename-random-button]")
            rolled = page.input_value("[data-testid=rename-name-input]")
            assert re.fullmatch(r"[a-z]+-[a-z]+", rolled), rolled
            assert page.inner_text("[data-testid=rename-preview-name]") == rolled
            page.fill("[data-testid=rename-name-input]", "   ")
            assert page.is_visible("text=Enter a name, or reset to the host name.")
            assert page.is_disabled("[data-testid=rename-save-button]")
            page.fill("[data-testid=rename-name-input]", "  build-box ")
            page.click("[data-testid=rename-glyph-cat]")
            page.click("[data-testid=rename-color-pink]")
            page.click("[data-testid=rename-save-button]")
            page.wait_for_selector("[data-testid=rename-worker-dialog]", state="hidden")
            assert patches[-1] == {"name": "build-box", "icon": {"glyph": "cat", "color": "pink"}}, patches[-1]
            assert page.inner_text("[data-testid=workspace-worker-name]") == "build-box"
            assert page.get_attribute("h1[data-testid=workspace-worker-name] >> xpath=.. >> [data-testid=worker-avatar]", "data-icon") == "cat:pink"
            print("  ✓ Renamed to build-box with a pink cat; only the changed fields were sent")

            print("  7c. A server error stays in the dialog...")
            page.click("[data-testid=workspace-rename-button]")
            page.fill("[data-testid=rename-name-input]", "taken")
            page.click("[data-testid=rename-save-button]")
            page.wait_for_selector("[data-testid=rename-error]")
            assert page.inner_text("[data-testid=rename-error]") == "that name is not allowed here"
            assert page.is_visible("[data-testid=rename-worker-dialog]")
            print("  ✓ The problem detail is shown and the dialog stays open")

            print("  7d. Reset to host name...")
            page.click("[data-testid=rename-reset-button]")
            assert page.inner_text("[data-testid=rename-preview-name]") == "ip-10-0-0-5"
            page.click("[data-testid=rename-save-button]")
            page.wait_for_selector("[data-testid=rename-worker-dialog]", state="hidden")
            assert patches[-1] == {"name": None}, patches[-1]
            assert page.inner_text("[data-testid=workspace-worker-name]") == "ip-10-0-0-5"
            print("  ✓ Name cleared; the host name is shown")

            print("  7e. Renaming from a fleet card...")
            page.goto(f"http://127.0.0.1:{WEB_PORT}/")
            page.wait_for_selector("[data-testid=worker-card-wrk_offline02]")
            page.click("[data-testid=rename-worker-wrk_offline02]")
            page.wait_for_selector("[data-testid=rename-worker-dialog]")
            assert page.input_value("[data-testid=rename-name-input]") == ""
            page.click("[data-testid=rename-glyph-turtle]")
            page.click("[data-testid=rename-save-button]")
            page.wait_for_selector("[data-testid=rename-worker-dialog]", state="hidden")
            assert list(patches[-1]) == ["icon"] and patches[-1]["icon"]["glyph"] == "turtle", patches[-1]
            card_icon = page.get_attribute("[data-testid=worker-card-wrk_offline02] [data-testid=worker-avatar]", "data-icon")
            assert card_icon.startswith("turtle:"), card_icon
            print("  ✓ Card rename sent only the icon and the card shows it")

            # 8. Check Offline worker workspace shows offline panel (§5.2)
            print("  8. Checking offline worker workspace shows end reason and offline notice...")
            page.goto(f"http://127.0.0.1:{WEB_PORT}/workers/wrk_offline02")
            page.wait_for_selector("[data-testid=offline-panel]")
            assert page.is_visible("text=Worker is Offline")
            assert page.is_visible("text=stopped responding")
            assert page.is_visible("text=keeps running in tmux on the machine; this reconnects by itself")
            print("  ✓ Offline panel displays end reason and reconnection explanation")

            # 9. Perform Revoke on offline worker
            print("  9. Performing revoke on offline worker...")
            page.click("[data-testid=tab-details]")
            page.click("[data-testid=details-danger-toggle]")
            page.wait_for_selector("[data-testid=revoke-worker-button]")
            page.click("[data-testid=revoke-worker-button]")
            page.wait_for_selector("[data-testid=confirm-revoke-button]")
            page.click("[data-testid=confirm-revoke-button]")
            page.wait_for_url(f"http://127.0.0.1:{WEB_PORT}/")
            print("  ✓ Revoke confirmed, redirected to /")

            # Verify wrk_offline02 is no longer on dashboard
            page.wait_for_selector("[data-testid=worker-card-wrk_online01]")
            assert not page.is_visible("[data-testid=worker-card-wrk_offline02]")
            print("  ✓ Revoked worker removed from fleet dashboard")

            # 10. Check 404 page for missing or revoked worker (§5.4)
            print("  10. Checking 404 page for unknown worker...")
            page.goto(f"http://127.0.0.1:{WEB_PORT}/workers/wrk_offline02")
            page.wait_for_selector("text=This worker does not exist or is not yours.")
            assert page.is_visible("text=Return to fleet dashboard")
            print("  ✓ 404 message correctly shown for missing worker")

            # 11. Rail default at 1440 px, and no sideways scroll at 390 px (§11.2, §11.4)
            print("  11. Checking the rail default at 1440px and no horizontal scroll at 390px...")
            for width, height in ((1440, 900), (390, 844)):
                ctx = browser.new_context(
                    viewport={"width": width, "height": height},
                    extra_http_headers={"Cookie": "ro_session=valid_session"},
                )
                pg = ctx.new_page()
                pg.goto(f"http://127.0.0.1:{WEB_PORT}/workers/wrk_online01")
                pg.wait_for_selector(".xterm")
                if width >= 1440:
                    pg.wait_for_selector("[data-testid=workspace-rail]")
                    assert pg.is_visible("[data-testid=breadcrumb-fleet]")
                    assert not pg.is_visible("[data-testid=combined-status-button]")
                else:
                    assert not pg.is_visible("[data-testid=workspace-rail]")
                    assert not pg.is_visible("[data-testid=rail-toggle]")
                    # One dot below 1024 px, with the fleet numbers and the
                    # service in its popover (§11.1). Step 9 revoked the offline
                    # worker, so it is green; lib/status.test.ts covers amber.
                    assert not pg.is_visible("[data-testid=service-health-button]")
                    pg.wait_for_selector("[data-testid=combined-status-button][data-health=ok]")
                    pg.click("[data-testid=combined-status-button]")
                    pg.wait_for_selector("[data-testid=service-status-panel]")
                    # The lg copy of fleet-numbers is in the DOM too (hidden); read the popover's.
                    nums = pg.inner_text("[data-testid=combined-status-button] ~ div [data-testid=fleet-numbers]")
                    assert "1/1 online" in nums and "offline" not in nums, nums
                    overflow = pg.evaluate("document.documentElement.scrollWidth - window.innerWidth")
                    assert overflow <= 0, f"390px status popover: {overflow}px of horizontal scroll"
                    pg.keyboard.press("Escape")
                for tab in ("terminal", "sessions", "details"):
                    pg.click(f"[data-testid=tab-{tab}]")
                    overflow = pg.evaluate("document.documentElement.scrollWidth - window.innerWidth")
                    assert overflow <= 0, f"{width}px {tab}: {overflow}px of horizontal scroll"
                ctx.close()
            print("  ✓ Rail open by default at 1440px; no horizontal scroll at 390px; one status dot at 390px")

            browser.close()

        print("[4/4] ALL PLAYWRIGHT U7 FLEET & WORKSPACE CHECKS PASSED! 🎉")

    finally:
        try:
            os.killpg(web_proc.pid, signal.SIGTERM)
            web_proc.wait(timeout=5)
        except Exception:
            try:
                os.killpg(web_proc.pid, signal.SIGKILL)
            except Exception:
                pass


if __name__ == "__main__":
    main()
