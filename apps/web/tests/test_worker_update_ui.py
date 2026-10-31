"""The worker update panel (D-056): versions, Check for update, Update now.

The control plane is the workspace test's mock, with the update state on its
workers and the two POST routes. Terminal streams are not served; the panel is
checked in the terminal tab's rail and in the Details tab.

Build first (`pnpm build` in apps/web), then `python3 tests/test_worker_update_ui.py`.
"""

import copy
import http.server
import json
import os
import signal
import subprocess
import sys
import threading
import time
import urllib.request
from urllib.parse import urlparse

from playwright.sync_api import sync_playwright

sys.path.insert(0, os.path.dirname(__file__))
import test_full_width_ui as width  # noqa: E402
import test_workspace_ui as mock  # noqa: E402

MOCK_PORT = 8799
WEB_PORT = 3799
BASE = f"http://127.0.0.1:{WEB_PORT}"
ONLINE = "wrk_online01"
OFFLINE = "wrk_offline02"

lock = threading.Lock()
posts = []  # (worker id, "check" or "install"), as the page sent them
# What the next POST does: a state to answer with, or ("problem", status, code).
next_answer = {}


def update_info(state, **over):
    info = {
        "supported": True,
        "state": state,
        "current_version": "v0.2.1",
        "offered_version": "v0.4.0",
        "reason": "",
        "auto_update": True,
        "auto_update_locked": False,
        "can_set_auto_update": True,
        "can_restart": True,
        "reported_at": "2026-10-29T21:00:00Z",
    }
    info.update(over)
    return info


def set_update(worker_id, update):
    with lock:
        for w in mock.workers_db:
            if w["id"] == worker_id:
                w["update"] = update


class Handler(mock.MockControlPlaneHandler):
    def do_POST(self):
        path = urlparse(self.path).path
        parts = path.split("/")
        if len(parts) == 7 and parts[:3] == ["", "api", "v1"] and parts[3] == "workers" and parts[5] == "update":
            worker_id, action = parts[4], parts[6]
            with lock:
                posts.append((worker_id, action))
                answer = next_answer.pop(worker_id, None)
                current = next((w.get("update") for w in mock.workers_db if w["id"] == worker_id), None)
            if isinstance(answer, tuple):
                _, status, code = answer
                self.send_response(status)
                self.send_header("Content-Type", "application/problem+json")
                self.end_headers()
                self.wfile.write(json.dumps({"type": "about:blank", "title": code, "status": status, "code": code}).encode())
                return
            body = answer if answer is not None else current
            if answer is not None:
                set_update(worker_id, answer)
            self.send_response(200)
            self.send_header("Content-Type", "application/json")
            self.end_headers()
            self.wfile.write(json.dumps(body).encode())
            return
        super().do_POST()


def seed():
    mock.workers_db[:] = copy.deepcopy(mock.workers_db)
    set_update(ONLINE, update_info("auto_update_off", auto_update=False))
    set_update(OFFLINE, None)


def text(page, testid):
    return page.inner_text(f"[data-testid={testid}]").strip()


def check_rail(browser):
    print("  1. The rail panel on a wide screen...")
    page = browser.new_context(
        viewport={"width": 1500, "height": 900}, extra_http_headers={"Cookie": "ro_session=valid_session"}
    ).new_page()
    page.goto(f"{BASE}/workers/{ONLINE}")
    page.wait_for_selector("[data-testid=rail-update]")
    assert "v0.2.1 → v0.4.0" in text(page, "worker-update-versions"), text(page, "worker-update-versions")
    assert text(page, "worker-update-state") == "Update available"
    assert "auto-update off" in text(page, "worker-update-summary")
    assert text(page, "worker-update-auto-state") == "Off"
    assert page.get_attribute("[data-testid=worker-update-auto-switch]", "aria-checked") == "false"
    assert page.is_enabled("[data-testid=worker-update-check]")
    assert page.is_enabled("[data-testid=worker-update-install]")
    assert page.locator("[data-testid=worker-update-why]").count() == 0
    print("  ✓ versions, state, summary and both buttons")

    print("  2. Check for update...")
    page.click("[data-testid=worker-update-check]")
    page.wait_for_selector("[data-testid=worker-update-outcome]")
    assert "v0.4.0 is available" in text(page, "worker-update-outcome"), text(page, "worker-update-outcome")
    assert posts[-1] == (ONLINE, "check"), posts
    print("  ✓ POST /update/check, and the answer in words")

    print("  3. Update now...")
    next_answer[ONLINE] = update_info("downloading", auto_update=False)
    page.click("[data-testid=worker-update-install]")
    page.wait_for_function(
        "() => document.querySelector('[data-testid=worker-update-state]')?.textContent?.includes('Updating')"
    )
    assert posts[-1] == (ONLINE, "install"), posts
    assert "Updating to v0.4.0" in text(page, "worker-update-outcome")
    page.wait_for_function("() => document.querySelector('[data-testid=worker-update-install]')?.disabled === true")
    assert page.is_disabled("[data-testid=worker-update-check]")
    assert "already updating" in text(page, "worker-update-why")
    print("  ✓ POST /update/install; the panel shows Updating… and blocks both buttons")

    print("  4. A refused request says why...")
    set_update(ONLINE, update_info("auto_update_off", auto_update=False))
    page.wait_for_function("() => document.querySelector('[data-testid=worker-update-check]')?.disabled === false")
    next_answer[ONLINE] = ("problem", 409, "worker_offline")
    page.click("[data-testid=worker-update-check]")
    page.wait_for_function(
        "() => document.querySelector('[data-testid=worker-update-outcome]')?.textContent === 'The worker went offline.'"
    )
    next_answer[ONLINE] = ("problem", 504, "worker_timeout")
    page.click("[data-testid=worker-update-check]")
    page.wait_for_function(
        "() => document.querySelector('[data-testid=worker-update-outcome]')?.textContent?.includes('did not answer')"
    )
    print("  ✓ worker_offline and worker_timeout in words")

    print("  5. The reason a worker gives is shown...")
    set_update(ONLINE, update_info("not_writable", reason="the worker's binary directory is not writable: /usr/local/bin"))
    page.reload()
    page.wait_for_selector("[data-testid=worker-update-reason]")
    assert "/usr/local/bin" in text(page, "worker-update-reason")
    assert text(page, "worker-update-state") == "Cannot self-update"
    assert page.is_disabled("[data-testid=worker-update-install]")
    assert "install command" in text(page, "worker-update-why")
    set_update(ONLINE, update_info("waiting_for_run", reason="a supervised run is active; trying again every minute"))
    page.reload()
    page.wait_for_selector("[data-testid=worker-update-state]")
    assert text(page, "worker-update-state") == "Waiting for a run"
    assert page.locator("[data-testid=worker-update-reason]").count() == 0
    assert "when the run ends" in text(page, "worker-update-why")
    print("  ✓ the worker's reason is shown; Update now is blocked with its reason while a run is active")
    page.context.close()


def check_details_and_states(browser):
    print("  6. The Details tab, an old worker and an offline one...")
    ctx = browser.new_context(
        viewport={"width": 800, "height": 900}, extra_http_headers={"Cookie": "ro_session=valid_session"}
    )
    page = ctx.new_page()
    set_update(ONLINE, update_info("up_to_date", offered_version="v0.2.1"))
    page.goto(f"{BASE}/workers/{ONLINE}")
    page.wait_for_selector("[data-testid=tab-details]")
    assert page.locator("[data-testid=workspace-rail]").is_hidden()
    page.click("[data-testid=tab-details]")
    page.wait_for_selector("[data-testid=details-update]")
    assert text(page, "worker-update-state") == "Up to date"
    assert page.is_disabled("[data-testid=worker-update-install]")
    assert "nothing newer" in text(page, "worker-update-why")
    print("  ✓ below 1024 px the Details tab carries the panel; Update now is blocked when up to date")

    set_update(ONLINE, update_info("unknown", supported=False, current_version="", offered_version=""))
    page.reload()
    page.click("[data-testid=tab-details]")
    page.wait_for_selector("[data-testid=worker-update]")
    assert text(page, "worker-update-state") == "Update on the machine"
    assert "Update it once on its machine" in text(page, "worker-update-summary")
    assert page.is_disabled("[data-testid=worker-update-check]") and page.is_disabled("[data-testid=worker-update-install]")
    print("  ✓ a worker older than update control: both buttons blocked, with the one-time step")

    page.goto(f"{BASE}/workers/{OFFLINE}")
    page.wait_for_selector("[data-testid=tab-details]")
    page.click("[data-testid=tab-details]")
    page.wait_for_selector("[data-testid=worker-update]")
    assert text(page, "worker-update-state") == "Offline"
    assert page.is_disabled("[data-testid=worker-update-check]")
    assert "offline" in text(page, "worker-update-why")
    print("  ✓ an offline worker: Offline, buttons blocked")

    scroll = page.evaluate("document.documentElement.scrollWidth - document.documentElement.clientWidth")
    assert scroll <= 0, f"horizontal scroll {scroll}px"
    ctx.close()


def main():
    seed()
    server = http.server.ThreadingHTTPServer(("127.0.0.1", MOCK_PORT), Handler)
    threading.Thread(target=server.serve_forever, daemon=True).start()
    web_dir = os.path.abspath(os.path.join(os.path.dirname(__file__), ".."))
    width.MOCK_PORT = MOCK_PORT
    width.point_build_at_mock(web_dir)
    env = dict(os.environ, RO_CONTROL_PLANE_URL=f"http://127.0.0.1:{MOCK_PORT}")
    web = subprocess.Popen(["pnpm", "start", "--port", str(WEB_PORT)], cwd=web_dir, env=env,
                           stdout=subprocess.DEVNULL, stderr=subprocess.STDOUT, start_new_session=True)
    try:
        for _ in range(60):
            try:
                urllib.request.urlopen(f"{BASE}/login", timeout=1)
                break
            except Exception:
                time.sleep(0.5)
        else:
            sys.exit("Next.js did not start within 30 seconds")
        with sync_playwright() as p:
            browser = p.chromium.launch(headless=True)
            check_rail(browser)
            check_details_and_states(browser)
            browser.close()
        print("ALL WORKER UPDATE CHECKS PASSED")
    finally:
        try:
            os.killpg(web.pid, signal.SIGTERM)
            web.wait(timeout=5)
        except Exception:
            os.killpg(web.pid, signal.SIGKILL)


if __name__ == "__main__":
    main()
