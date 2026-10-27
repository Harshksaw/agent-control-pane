"""Signed-in pages use the full width (§11.1, U18).

The control plane is the workspace test's mock, with more workers. Build
first (`pnpm build` in apps/web), then `python3 tests/test_full_width_ui.py`.
Set SCREENSHOTS=<dir> to save the fleet page at each width.
"""

import atexit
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

from playwright.sync_api import sync_playwright

sys.path.insert(0, os.path.dirname(__file__))
import test_workspace_ui as mock  # noqa: E402

MOCK_PORT = 8499
WEB_PORT = 3499
GUTTER = 24  # the widest gutter (§11.1): 16 px, 24 px from 1024 px
LONG_NAME = "a-very-long-machine-name-that-does-not-fit-on-any-card-" * 2


def add_workers():
    """Ten more workers, one with names far wider than a card."""
    online, offline = mock.workers_db
    for i in range(10):
        w = copy.deepcopy(online if i % 2 == 0 else offline)
        w["id"] = f"wrk_more{i:02d}"
        w["display_name"] = w["host_name"] = f"box-{i:02d}"
        w["name"] = None
        if i == 3:
            w["display_name"] = w["name"] = LONG_NAME
            w["host_name"] = "host-" + LONG_NAME
            w["worker_version"] = "v0.2.1-" + "rc" * 40
        mock.workers_db.append(w)
        mock.sessions_db[w["id"]] = []


def point_build_at_mock(web_dir):
    """Proxies the build's /api/v1 to the mock; restores it on exit."""
    manifest = pathlib.Path(web_dir, ".next", "routes-manifest.json")
    if not manifest.exists():
        return
    original = manifest.read_text()
    data = json.loads(original)
    for rw in data.get("rewrites", {}).get("afterFiles", []):
        if rw.get("source") == "/api/v1/:path*":
            rw["destination"] = f"http://127.0.0.1:{MOCK_PORT}/api/v1/:path*"
    manifest.write_text(json.dumps(data, indent=2))
    atexit.register(manifest.write_text, original)


# Card boxes, the overflow of each card, and the page's sideways scroll.
MEASURE = """() => {
  const cards = [...document.querySelectorAll('[data-testid^="worker-card-"]')];
  const grid = cards[0].parentElement.getBoundingClientRect();
  return {
    scroll: document.documentElement.scrollWidth - window.innerWidth,
    grid: {left: grid.left, right: grid.right},
    columns: new Set(cards.map((c) => Math.round(c.getBoundingClientRect().left))).size,
    overflowing: cards.filter((c) => c.scrollWidth > c.clientWidth).map((c) => c.dataset.testid),
    header: (() => {
      const r = document.querySelector('header > div').getBoundingClientRect();
      return {left: r.left, right: r.right};
    })(),
  };
}"""


def check_fleet(browser, width, shots):
    ctx = browser.new_context(
        viewport={"width": width, "height": 900},
        extra_http_headers={"Cookie": "ro_session=valid_session"},
    )
    page = ctx.new_page()
    page.goto(f"http://127.0.0.1:{WEB_PORT}/")
    page.wait_for_selector("[data-testid=worker-card-wrk_more09]")
    m = page.evaluate(MEASURE)
    if shots:
        page.screenshot(path=os.path.join(shots, f"fleet-{width}.png"), full_page=True)

    assert m["scroll"] <= 0, f"{width}px: {m['scroll']}px of horizontal scroll"
    assert not m["overflowing"], f"{width}px: cards overflow: {m['overflowing']}"
    long_title = page.locator("[data-testid=worker-card-wrk_more03] h3")
    assert long_title.evaluate("e => e.scrollWidth > e.clientWidth"), "the long name truncates"
    if width < 640:
        assert m["columns"] == 1, f"{width}px: {m['columns']} columns"
    if width >= 1024:
        for name, box in (("fleet grid", m["grid"]), ("top bar", m["header"])):
            assert box["left"] <= GUTTER, f"{width}px: {name} starts at {box['left']}"
            assert width - box["right"] <= GUTTER, f"{width}px: {name} ends at {box['right']}"
    if width >= 1920:
        assert m["columns"] > 3, f"{width}px: only {m['columns']} columns"
    print(f"  ✓ {width}px: {m['columns']} columns, grid {m['grid']}, no horizontal scroll")
    ctx.close()


def check_workspace(browser):
    ctx = browser.new_context(
        viewport={"width": 390, "height": 844},
        extra_http_headers={"Cookie": "ro_session=valid_session"},
    )
    page = ctx.new_page()
    page.goto(f"http://127.0.0.1:{WEB_PORT}/workers/wrk_online01")
    page.wait_for_selector(".xterm")
    overflow = page.evaluate("document.documentElement.scrollWidth - window.innerWidth")
    assert overflow <= 0, f"390px workspace: {overflow}px of horizontal scroll"
    print("  ✓ 390px workspace: no horizontal scroll")
    ctx.close()


def main():
    add_workers()
    server = http.server.ThreadingHTTPServer(("127.0.0.1", MOCK_PORT), mock.MockControlPlaneHandler)
    threading.Thread(target=server.serve_forever, daemon=True).start()
    web_dir = os.path.abspath(os.path.join(os.path.dirname(__file__), ".."))
    point_build_at_mock(web_dir)
    env = dict(os.environ, RO_CONTROL_PLANE_URL=f"http://127.0.0.1:{MOCK_PORT}")
    web = subprocess.Popen(["pnpm", "start", "--port", str(WEB_PORT)], cwd=web_dir, env=env,
                           stdout=subprocess.DEVNULL, stderr=subprocess.STDOUT, start_new_session=True)
    shots = os.environ.get("SCREENSHOTS")
    if shots:
        os.makedirs(shots, exist_ok=True)
    try:
        for _ in range(60):
            try:
                urllib.request.urlopen(f"http://127.0.0.1:{WEB_PORT}/login", timeout=1)
                break
            except Exception:
                time.sleep(0.5)
        else:
            sys.exit("Next.js did not start within 30 seconds")
        with sync_playwright() as p:
            browser = p.chromium.launch(headless=True)
            # Every width runs, so one failure does not hide another.
            failures = []
            checks = [lambda w=w: check_fleet(browser, w, shots) for w in (390, 1440, 1920)]
            for check in checks + [lambda: check_workspace(browser)]:
                try:
                    check()
                except AssertionError as e:
                    print(f"  ✗ {e}")
                    failures.append(e)
            browser.close()
        if failures:
            sys.exit(f"{len(failures)} full-width check(s) failed")
        print("ALL FULL-WIDTH CHECKS PASSED")
    finally:
        try:
            os.killpg(web.pid, signal.SIGTERM)
            web.wait(timeout=5)
        except Exception:
            os.killpg(web.pid, signal.SIGKILL)


if __name__ == "__main__":
    main()
