"""Worker controls (D-057): the auto-update switch, Restart worker, End all agents.

The control plane is the workspace test's mock, with update state on its
workers, parallel terminals on the online one, and the three routes
(PUT /update/auto, POST /restart, POST /terminals/end-all). Terminal streams
are not served. The controls are checked in the terminal tab's rail, in the
Details tab at phone width, and with the keyboard.

Build first (`pnpm build` in apps/web), then `python3 tests/test_worker_controls_ui.py`.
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

MOCK_PORT = 8798
WEB_PORT = 3798
BASE = f"http://127.0.0.1:{WEB_PORT}"
ONLINE = "wrk_online01"
OFFLINE = "wrk_offline02"
CONNECTED = "2026-10-18T10:00:00Z"

lock = threading.Lock()
calls = []  # (method, worker id, route, body), as the page sent them
# What the next call to a route does, by route ("auto", "restart", "end-all"):
# {"status", "body", "headers", "delay", "then"}; "then" runs after answering.
answers = {}


def update_info(state="up_to_date", **over):
    info = {
        "supported": True,
        "state": state,
        "current_version": "v0.4.0",
        "offered_version": "v0.4.0",
        "reason": "",
        "auto_update": True,
        "auto_update_locked": False,
        "can_set_auto_update": True,
        "can_restart": True,
        "reported_at": "2026-10-30T10:00:00Z",
    }
    info.update(over)
    return info


def find(worker_id):
    return next(w for w in mock.workers_db if w["id"] == worker_id)


def set_worker(worker_id, **fields):
    with lock:
        find(worker_id).update(fields)


def set_update(worker_id, update):
    set_worker(worker_id, update=update)


def problem(status, code, detail="", headers=None):
    return {
        "status": status,
        "body": {"type": "about:blank", "title": code, "status": status, "code": code, "detail": detail},
        "headers": {"Content-Type": "application/problem+json", **(headers or {})},
    }


class Handler(mock.MockControlPlaneHandler):
    def route(self, method):
        parts = urlparse(self.path).path.split("/")
        if parts[:4] != ["", "api", "v1", "workers"] or len(parts) < 6:
            return None
        worker_id, rest = parts[4], "/".join(parts[5:])
        name = {("PUT", "update/auto"): "auto", ("POST", "restart"): "restart",
                ("POST", "terminals/end-all"): "end-all"}.get((method, rest))
        return (worker_id, name) if name else None

    def answer(self, method):
        worker_id, name = self.route(method)
        length = int(self.headers.get("Content-Length", 0) or 0)
        body = json.loads(self.rfile.read(length) or b"null") if length else None
        with lock:
            calls.append((method, worker_id, name, body))
            plan = answers.pop(name, None)
        if plan is None and name == "auto":
            # The worker saves it and answers with its status.
            with lock:
                info = dict(find(worker_id)["update"], auto_update=body["enabled"])
                find(worker_id)["update"] = info
            plan = {"status": 200, "body": info}
        if plan is None:
            plan = {"status": 500, "body": {"title": "unplanned"}}
        time.sleep(plan.get("delay", 0))
        self.send_response(plan["status"])
        for k, v in plan.get("headers", {"Content-Type": "application/json"}).items():
            self.send_header(k, v)
        self.end_headers()
        self.wfile.write(json.dumps(plan["body"]).encode())
        if plan.get("then"):
            plan["then"]()

    def do_PUT(self):
        if self.route("PUT"):
            return self.answer("PUT")
        self.send_response(404)
        self.end_headers()

    def do_POST(self):
        if self.route("POST"):
            return self.answer("POST")
        super().do_POST()


def seed():
    with lock:
        w = find(ONLINE)
        w["capabilities"]["features"] = ["tmux", "parallel_terminals"]
        w["last_connected_at"] = CONNECTED
        w["update"] = update_info()
        find(OFFLINE)["update"] = None
        sessions = mock.sessions_db[ONLINE]
        extra = copy.deepcopy(sessions[0])
        extra.update(id="tsess_shop", tmux_name="ro-shop", slot="extra", agent_type="codex",
                     workspace_dir="/home/ro-agent/projects/shop-api")
        sessions.insert(1, extra)


def text(page, testid):
    return page.inner_text(f"[data-testid={testid}]").strip()


def wait_text(page, testid, needle, timeout=15000):
    page.wait_for_function(
        "([id, needle]) => document.querySelector(`[data-testid=${id}]`)?.textContent?.includes(needle)",
        arg=[testid, needle],
        timeout=timeout,
    )


def new_page(browser, width_px, clock=False):
    ctx = browser.new_context(viewport={"width": width_px, "height": 900},
                              extra_http_headers={"Cookie": "ro_session=valid_session"})
    page = ctx.new_page()
    if clock:
        page.clock.install()
    return page


SWITCH = "[data-testid=worker-update-auto-switch]"


def check_switch(browser):
    print("  1. The auto-update switch in the rail...")
    page = new_page(browser, 1500)
    page.goto(f"{BASE}/workers/{ONLINE}")
    page.wait_for_selector("[data-testid=rail-update]")
    assert "worker control" in page.inner_text("[data-testid=rail-update]").lower()
    assert text(page, "worker-update-auto-state") == "On"
    assert page.get_attribute(SWITCH, "aria-checked") == "true"
    assert page.get_attribute(SWITCH, "role") == "switch"

    # Saving, and one request at a time: Check for update waits too.
    answers["auto"] = {"status": 200, "delay": 1.5,
                       "body": update_info(auto_update=False),
                       "then": lambda: set_update(ONLINE, update_info(auto_update=False))}
    page.click(SWITCH)
    wait_text(page, "worker-update-auto-state", "Saving…")
    assert page.get_attribute(SWITCH, "aria-busy") == "true"
    assert page.is_disabled("[data-testid=worker-update-check]")
    assert page.is_disabled("[data-testid=worker-update-install]")
    wait_text(page, "worker-update-outcome", "Auto-update is off")
    assert text(page, "worker-update-auto-state") == "Off"
    assert page.get_attribute(SWITCH, "aria-checked") == "false"
    assert "Update now still works" in text(page, "worker-update-auto-why")
    assert calls[-1] == ("PUT", ONLINE, "auto", {"enabled": False}), calls[-1]
    print("  ✓ PUT {enabled:false}; Saving… blocks the other update buttons; Off, in words")

    print("  2. With the keyboard...")
    page.focus(SWITCH)
    page.keyboard.press("Space")
    wait_text(page, "worker-update-outcome", "Auto-update is on")
    assert calls[-1] == ("PUT", ONLINE, "auto", {"enabled": True}), calls[-1]
    assert text(page, "worker-update-auto-state") == "On"
    assert page.evaluate("document.activeElement?.dataset?.testid") == "worker-update-auto-switch"
    print("  ✓ Space toggles it, and the focus stays on the switch")

    print("  3. Refusals in words...")
    for plan, needle in [
        (problem(409, "locked"), "RO_AUTO_UPDATE=off"),
        (problem(502, "not_saved"), "could not save the setting"),
        (problem(409, "busy"), "waiting for its answer"),
        (problem(504, "worker_timeout"), "did not answer in time"),
        (problem(409, "worker_offline"), "went offline"),
    ]:
        answers["auto"] = plan
        page.wait_for_function(f"() => !document.querySelector('{SWITCH}').disabled")
        page.click(SWITCH)
        wait_text(page, "worker-update-outcome", needle)
        assert text(page, "worker-update-auto-state") == "On", "a refusal changed the switch"
    print("  ✓ 409 locked, 502 not_saved, 409 busy, 504, offline; the switch stays as it was")

    print("  4. Locked on the machine, an older worker, a running download...")
    set_update(ONLINE, update_info(auto_update=False, auto_update_locked=True))
    page.reload()
    page.wait_for_selector(SWITCH)
    assert text(page, "worker-update-auto-state") == "Off — set on the machine"
    assert page.is_disabled(SWITCH)
    assert "RO_AUTO_UPDATE=off" in text(page, "worker-update-auto-why")
    set_update(ONLINE, update_info(can_set_auto_update=False))
    page.reload()
    page.wait_for_selector(SWITCH)
    assert page.is_disabled(SWITCH)
    assert "Update this worker first" in text(page, "worker-update-auto-why")
    set_update(ONLINE, update_info("downloading", auto_update=False, offered_version="v0.5.0"))
    page.reload()
    page.wait_for_selector("[data-testid=worker-update-auto-downloading]")
    assert text(page, "worker-update-auto-downloading") == "downloading"
    assert "does not stop it" in text(page, "worker-update-auto-why")
    assert page.is_enabled(SWITCH)
    print("  ✓ Off — set on the machine (disabled); update this worker first; downloading beside it")
    set_update(ONLINE, update_info())
    page.context.close()


def check_restart(browser):
    print("  5. Restart worker: ask first, Restarting…, then Restarted...")
    page = new_page(browser, 1500)
    page.goto(f"{BASE}/workers/{ONLINE}")
    page.wait_for_selector("[data-testid=worker-restart]")
    assert page.is_enabled("[data-testid=worker-restart]")
    before = len(calls)
    page.click("[data-testid=worker-restart]")
    page.wait_for_selector("[data-testid=worker-control-dialog]")
    assert "Restart my-vps?" in page.inner_text("[data-testid=worker-control-dialog]")
    assert "agents keep running" in text(page, "worker-control-dialog-text")
    page.keyboard.press("Escape")
    page.wait_for_selector("[data-testid=worker-control-dialog]", state="detached")
    assert len(calls) == before, "Escape sent a restart"

    def reconnect():
        time.sleep(1.5)
        set_worker(ONLINE, last_connected_at="2026-10-18T10:00:05Z")

    answers["restart"] = {"status": 202, "body": {"request_id": "ureq_01"},
                          "then": lambda: threading.Thread(target=reconnect, daemon=True).start()}
    page.click("[data-testid=worker-restart]")
    page.click("[data-testid=worker-control-confirm]")
    wait_text(page, "worker-restart-status", "Restarting…")
    assert page.is_disabled("[data-testid=worker-restart]")
    assert text(page, "worker-restart") == "Restarting…"
    assert calls[-1][:3] == ("POST", ONLINE, "restart")
    wait_text(page, "worker-restart-status", "Restarted.", timeout=12000)
    assert page.is_disabled("[data-testid=worker-restart]")
    assert "less than a minute ago" in text(page, "worker-restart-why")
    print("  ✓ Escape cancels; Restarting… until last_connected_at moves on, then Restarted; the limit")
    page.context.close()
    set_worker(ONLINE, last_connected_at=CONNECTED)

    print("  6. Not back after 60 s...")
    page = new_page(browser, 1500, clock=True)
    page.goto(f"{BASE}/workers/{ONLINE}")
    page.wait_for_selector("[data-testid=worker-restart]")
    answers["restart"] = {"status": 202, "body": {"request_id": "ureq_02"}}
    page.click("[data-testid=worker-restart]")
    page.click("[data-testid=worker-control-confirm]")
    wait_text(page, "worker-restart-status", "Restarting…")
    page.clock.run_for(61_000)
    wait_text(page, "worker-restart-status", "Not back after 60 s; it may need a look on the machine.")
    print("  ✓ after 60 s without a newer connection: not back, may need a look on the machine")
    page.context.close()

    print("  7. Refusals in words...")
    page = new_page(browser, 1500)
    page.goto(f"{BASE}/workers/{ONLINE}")
    page.wait_for_selector("[data-testid=worker-restart]")
    for plan, needle in [
        (problem(409, "busy", "a run is active"), "did not restart: a run is active"),
        (problem(409, "busy", "an update is being installed"), "an update is being installed"),
        (problem(504, "worker_timeout"), "did not answer within 10 s"),
        (problem(409, "worker_offline"), "offline"),
        (problem(429, "too_soon", headers={"Retry-After": "42"}), "Try again in 42 s"),
    ]:
        answers["restart"] = plan
        page.click("[data-testid=worker-restart]")
        page.click("[data-testid=worker-control-confirm]")
        wait_text(page, "worker-restart-outcome", needle)
        assert page.locator("[data-testid=worker-restart-status]").count() == 0
    assert page.is_disabled("[data-testid=worker-restart]")
    wait_text(page, "worker-restart-why", "less than a minute ago")
    print("  ✓ 409 busy with the worker's reason, 504, offline, 429 with Retry-After (then disabled)")
    page.context.close()

    print("  8. An older worker, a Windows one, one updating, one offline...")
    page = new_page(browser, 1500)
    for update, os_name, needle in [
        (update_info(can_restart=False), "linux", "Update this worker first"),
        (update_info(can_restart=False), "windows", "On Windows"),
        (update_info("downloading"), "linux", "installing an update"),
    ]:
        set_worker(ONLINE, update=update, os=os_name)
        page.goto(f"{BASE}/workers/{ONLINE}")
        page.wait_for_selector("[data-testid=worker-restart]")
        assert page.is_disabled("[data-testid=worker-restart]")
        wait_text(page, "worker-restart-why", needle)
    set_worker(ONLINE, update=update_info(), os="linux")
    page.goto(f"{BASE}/workers/{OFFLINE}?tab=details")
    page.wait_for_selector("[data-testid=worker-restart]")
    assert page.is_disabled("[data-testid=worker-restart]")
    assert page.is_disabled("[data-testid=worker-end-all]")
    assert page.is_disabled(SWITCH)
    assert "offline" in text(page, "worker-restart-why")
    assert "offline" in text(page, "worker-end-all-why")
    print("  ✓ each disabled with its reason")
    page.context.close()


def check_end_all(browser):
    print("  9. End all agents at phone width, with the keyboard...")
    page = new_page(browser, 390)
    page.goto(f"{BASE}/workers/{ONLINE}?tab=details")
    page.wait_for_selector("[data-testid=worker-end-all]")
    assert text(page, "worker-end-all") == "End all agents (2)", text(page, "worker-end-all")
    page.focus("[data-testid=worker-end-all]")
    page.keyboard.press("Enter")
    page.wait_for_selector("[data-testid=worker-control-dialog]")
    dialog = page.inner_text("[data-testid=worker-control-dialog]")
    assert "End 2 agents on my-vps?" in dialog, dialog
    assert "Their terminals close; the folders are not touched." in dialog, dialog
    answers["end-all"] = {"status": 202, "body": {
        "ended": ["treq_01"], "skipped": [{"session_id": "tsess_shop", "reason": "busy"}]}}
    page.click("[data-testid=worker-control-confirm]")
    wait_text(page, "worker-end-all-outcome", "Ending 1 agent; 1 skipped.")
    assert "Codex in shop-api: skipped, a request for it is still waiting." in text(page, "worker-end-all-outcome")
    assert calls[-1][:3] == ("POST", ONLINE, "end-all")
    scroll = page.evaluate("document.documentElement.scrollWidth - document.documentElement.clientWidth")
    assert scroll <= 0, f"horizontal scroll {scroll}px"
    print("  ✓ Enter opens the question with the spec's words; the result names the skipped tab; no sideways scroll")

    answers["end-all"] = problem(409, "worker_offline")
    page.click("[data-testid=worker-end-all]")
    page.click("[data-testid=worker-control-confirm]")
    wait_text(page, "worker-end-all-outcome", "The worker is offline; nothing was sent.")
    print("  ✓ 409 worker_offline in words")

    with lock:
        saved = mock.sessions_db[ONLINE][:]
        mock.sessions_db[ONLINE][:] = [s for s in saved if s["ended_at"] is not None]
    page.reload()
    page.wait_for_selector("[data-testid=worker-end-all]")
    assert text(page, "worker-end-all") == "End all agents (0)"
    assert page.is_disabled("[data-testid=worker-end-all]")
    assert "No agents are running." in text(page, "worker-end-all-why")
    with lock:
        mock.sessions_db[ONLINE][:] = saved
    print("  ✓ N = 0: disabled, in words")
    page.context.close()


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
            check_switch(browser)
            check_restart(browser)
            check_end_all(browser)
            browser.close()
        print("ALL WORKER CONTROLS CHECKS PASSED")
    finally:
        try:
            os.killpg(web.pid, signal.SIGTERM)
            web.wait(timeout=5)
        except Exception:
            os.killpg(web.pid, signal.SIGKILL)


if __name__ == "__main__":
    main()
