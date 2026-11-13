"""The approvals inbox in the header (plan B4; Run UI design §5).

A button beside "Runs" counts the approvals waiting across the account's
runs (GET /api/v1/approvals?state=pending) and opens a panel: each request
with its run, the tool call, its paths, a countdown, Allow once and Deny. An
answered request stays in the server's list until its worker applies the
answer, so the inbox leaves what it answered out of the count. Nothing shows
while nothing waits.

Build first (`pnpm build` in apps/web), then
`python3 tests/test_approvals_inbox_ui.py`.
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

MOCK_PORT = 8167
WEB_PORT = 3167
BASE = f"http://127.0.0.1:{WEB_PORT}"
POLL = 15000

lock = threading.Lock()
PENDING = []  # what GET /approvals?state=pending answers
DECISIONS = []  # every POST /approvals/{id} body, with its id
REFUSE = {}  # approval id -> (status, code, detail) to answer instead
UNDELIVERED = set()  # approval ids whose answer reaches no connected worker
LIST_CALLS = []


def iso(seconds_from_now):
    t = datetime.datetime.now(datetime.timezone.utc) + datetime.timedelta(seconds=seconds_from_now)
    return t.strftime("%Y-%m-%dT%H:%M:%SZ")


def pending(aid, title, task, expires_in=1800, paths=(), kind="execute", run_id="arun_01one"):
    return {
        "id": aid,
        "execution_id": "exec_01one",
        "title": title,
        "kind": kind,
        "paths": list(paths),
        "asked_at": iso(-60),
        "expires_at": iso(expires_in),
        "outcome": None,
        "decided_by": None,
        "decided_at": None,
        "run_id": run_id,
        "run_task": task,
    }


def seed(*items):
    with lock:
        PENDING[:] = list(items)
        DECISIONS.clear()
        REFUSE.clear()
        UNDELIVERED.clear()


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
        self.wfile.write(
            json.dumps({"type": "about:blank", "title": title, "status": status, "code": code, "detail": detail}).encode()
        )

    def do_GET(self):
        u = urlparse(self.path)
        path, q = u.path, parse_qs(u.query)
        with lock:
            if path == "/api/v1/auth/me":
                return self.json(200, {"id": "acct_01", "email": "owner@example.com"})
            if path == "/api/v1/workers":
                return self.json(200, {"workers": []})
            if path == "/api/v1/runs":
                return self.json(200, {"runs": [], "next_cursor": None})
            if path == "/api/v1/approvals":
                if q.get("state") != ["pending"]:
                    return self.problem(400, "bad_request", "state must be pending")
                LIST_CALLS.append(time.time())
                return self.json(200, {"approvals": list(PENDING), "has_more": False})
        self.send_response(404)
        self.end_headers()

    def do_POST(self):
        path = urlparse(self.path).path
        n = int(self.headers.get("Content-Length", 0) or 0)
        body = json.loads(self.rfile.read(n) or b"null") if n else None
        m = re.fullmatch(r"/api/v1/approvals/([a-z0-9_]+)", path)
        if not m:
            self.send_response(404)
            self.end_headers()
            return
        aid = m.group(1)
        with lock:
            DECISIONS.append({"id": aid, **(body or {})})
            if aid in REFUSE:
                status, code, detail = REFUSE[aid]
                return self.problem(status, code, detail)
            if not any(a["id"] == aid for a in PENDING):
                return self.problem(404, "not_found", "no approval request with that id")
            return self.json(
                202, {"approval_id": aid, "decision": body["decision"], "delivered": aid not in UNDELIVERED}
            )


def wait_for(predicate, what, timeout_s=10):
    end = time.time() + timeout_s
    while time.time() < end:
        if predicate():
            return
        time.sleep(0.1)
    raise AssertionError(f"timed out waiting for {what}")


def open_page(browser, width):
    ctx = browser.new_context(viewport={"width": width, "height": 900})
    page = ctx.new_page()
    page.goto(BASE + "/runs")
    page.wait_for_selector("[data-testid=header-runs-link]", timeout=POLL)
    return ctx, page


def item(page, aid):
    return page.locator(f"[data-testid=approvals-inbox-item][data-approval-id='{aid}']")


def count_text(page):
    return page.locator("[data-testid=approvals-inbox-count]").inner_text()


def calls_since(t):
    with lock:
        return len([c for c in LIST_CALLS if c > t])


def check_nothing_waiting(browser, width):
    seed()
    ctx, page = open_page(browser, width)
    try:
        t = time.time()
        wait_for(lambda: calls_since(t - 5) >= 1, "the inbox's first read")
        page.wait_for_timeout(500)
        assert page.locator("[data-testid=approvals-inbox-button]").count() == 0, "a button shows with nothing waiting"
        print(f"  ok [{width}] nothing waiting: no button")
    finally:
        ctx.close()


def check_answering(browser, width):
    seed(
        pending("appr_01aa", "npm test", "Fix the failing date test\nin lib/format.test.ts", paths=["lib/format.test.ts"]),
        pending("appr_01bb", "rm -rf build", "Clean the build", kind="delete", run_id="arun_01two"),
        pending("appr_01cc", "git push", "Ship it", expires_in=-5, run_id="arun_01three"),
        pending("appr_01dd", "curl example.com", "Fetch a page", run_id="arun_01four"),
    )
    with lock:
        UNDELIVERED.add("appr_01bb")
        REFUSE["appr_01dd"] = (409, "already_decided", "This request was already answered.")
    ctx, page = open_page(browser, width)
    try:
        button = page.locator("[data-testid=approvals-inbox-button]")
        button.wait_for(timeout=POLL)
        assert count_text(page) == "4", count_text(page)
        assert button.get_attribute("aria-label") == "4 approvals waiting", button.get_attribute("aria-label")
        print(f"  ok [{width}] the button counts 4 waiting")

        button.click()
        panel = page.locator("[data-testid=approvals-inbox-panel]")
        panel.wait_for()
        assert page.locator("[data-testid=approvals-inbox-item]").count() == 4
        a = item(page, "appr_01aa")
        text = a.inner_text()
        assert "npm test" in text and "Fix the failing date test" in text and "in lib/format.test.ts" not in text, text
        assert "lib/format.test.ts" in text and "execute" in text, text
        assert re.search(r"\d+m \d\ds left", a.locator("[data-testid=approvals-inbox-left]").inner_text())
        assert a.get_by_role("link").get_attribute("href") == "/runs/arun_01one"
        print(f"  ok [{width}] a row shows the run's first line, the call, its paths, kind and countdown")

        expired = item(page, "appr_01cc")
        assert expired.locator("[data-testid=approvals-inbox-left]").inner_text() == "Expired"
        assert expired.locator("[data-testid=approvals-inbox-allow]").is_disabled()
        assert expired.locator("[data-testid=approvals-inbox-deny]").is_disabled()
        print(f"  ok [{width}] an expired request cannot be answered")

        if width <= 400:
            sw = page.evaluate("document.documentElement.scrollWidth")
            assert sw <= width, f"the page scrolls sideways with the panel open: {sw} > {width}"
            box = panel.bounding_box()
            assert box["x"] >= 0 and box["x"] + box["width"] <= width + 1, box
            print(f"  ok [{width}] the panel fits the screen")

        a.locator("[data-testid=approvals-inbox-allow]").click()
        wait_for(lambda: any(d["id"] == "appr_01aa" for d in DECISIONS), "the allow decision")
        with lock:
            assert DECISIONS[-1] == {"id": "appr_01aa", "decision": "allow_once"}, DECISIONS[-1]
        a.locator("[data-testid=approvals-inbox-note]").wait_for()
        assert a.locator("[data-testid=approvals-inbox-note]").inner_text() == "Allowed once: sent to the worker"
        assert a.locator("[data-testid=approvals-inbox-allow]").count() == 0
        wait_for(lambda: count_text(page) == "3", "the count to drop to 3")
        print(f"  ok [{width}] Allow once sends allow_once, says so, and leaves the count")

        b = item(page, "appr_01bb")
        b.locator("[data-testid=approvals-inbox-deny]").click()
        b.locator("[data-testid=approvals-inbox-note]").wait_for()
        assert b.locator("[data-testid=approvals-inbox-note]").inner_text() == "Denied: sent when the worker reconnects"
        wait_for(lambda: count_text(page) == "2", "the count to drop to 2")
        print(f"  ok [{width}] Deny to an offline worker says it is sent when the worker reconnects")

        d = item(page, "appr_01dd")
        d.locator("[data-testid=approvals-inbox-allow]").click()
        d.locator("[data-testid=approvals-inbox-note]").wait_for()
        assert d.locator("[data-testid=approvals-inbox-note]").inner_text() == "This request was already answered."
        assert d.locator("[data-testid=approvals-inbox-allow]").is_visible(), "a refused answer hides the buttons"
        assert count_text(page) == "2", count_text(page)
        print(f"  ok [{width}] a refused answer shows the server's detail and keeps the buttons")

        # The worker has not applied the answers yet: the server still lists
        # them, and the next reads must not bring them back into the count.
        t = time.time()
        wait_for(lambda: calls_since(t) >= 1, "a poll", timeout_s=8)
        page.wait_for_timeout(300)
        assert count_text(page) == "2", count_text(page)
        assert item(page, "appr_01aa").locator("[data-testid=approvals-inbox-allow]").count() == 0
        print(f"  ok [{width}] answered requests stay out of the count while the server still lists them")

        # The worker applied everything: the list empties.
        with lock:
            PENDING.clear()
        t = time.time()
        wait_for(lambda: calls_since(t) >= 1, "a poll", timeout_s=8)
        page.locator("[data-testid=approvals-inbox-empty]").wait_for(timeout=POLL)
        page.keyboard.press("Escape")
        wait_for(lambda: page.locator("[data-testid=approvals-inbox-button]").count() == 0, "the button to go")
        print(f"  ok [{width}] once nothing waits, the panel says so and the button goes when closed")
    finally:
        ctx.close()


def check_click_outside(browser, width):
    seed(pending("appr_01ee", "ls", "Look around"))
    ctx, page = open_page(browser, width)
    try:
        page.locator("[data-testid=approvals-inbox-button]").click()
        page.locator("[data-testid=approvals-inbox-panel]").wait_for()
        page.mouse.click(5, 880)
        wait_for(lambda: page.locator("[data-testid=approvals-inbox-panel]").count() == 0, "the panel to close")
        print(f"  ok [{width}] a click outside closes the panel")
    finally:
        ctx.close()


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

        print(f"[3/4] Running approvals inbox checks against {BASE}...")
        with sync_playwright() as p:
            browser = p.chromium.launch(headless=True)
            for width in (1280, 390):
                check_nothing_waiting(browser, width)
                check_answering(browser, width)
                check_click_outside(browser, width)
            browser.close()
        print("[4/4] ALL APPROVALS INBOX CHECKS PASSED")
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
