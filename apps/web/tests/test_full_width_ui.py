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
from urllib.parse import urlparse

from playwright.sync_api import sync_playwright

sys.path.insert(0, os.path.dirname(__file__))
import test_workspace_ui as mock  # noqa: E402

MOCK_PORT = 8499
WEB_PORT = 3499
FLEET_WIDTHS = (320, 390, 1440, 1920)
LONG_NAME = "a-very-long-machine-name-that-does-not-fit-on-any-card-" * 2
# No hyphen or space, so it cannot wrap: without truncation it overflows.
LONG_AGENT = "anagenttypethisdashboardhasneverheardof" * 3


def gutter(width):
    """16 px, 24 px from 1024 px (§11.1)."""
    return 24 if width >= 1024 else 16


def add_workers():
    """Ten more workers: one with names far wider than a card, one with an
    agent type the dashboard does not know, so its raw name is the label."""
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
        if i == 5:
            w["capabilities"]["agents"] = [LONG_AGENT]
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


def new_page(browser, width, height=900):
    ctx = browser.new_context(
        viewport={"width": width, "height": height},
        extra_http_headers={"Cookie": "ro_session=valid_session"},
    )
    return ctx, ctx.new_page()


# The content edges (inside the padding) of the top bar and the page area,
# where the page area starts (after the sidebar column from 1024 px, U13),
# and the page's sideways scroll.
EDGES = """() => {
  const inner = (sel) => {
    const e = document.querySelector(sel);
    const r = e.getBoundingClientRect(), s = getComputedStyle(e);
    return {left: r.left + parseFloat(s.paddingLeft), right: r.right - parseFloat(s.paddingRight)};
  };
  return {
    scroll: document.documentElement.scrollWidth - window.innerWidth,
    header: inner('header > div'),
    main: inner('main'),
    side: (() => {
      const s = document.querySelector('[data-testid=app-sidebar-column]');
      return s && s.offsetParent !== null ? s.getBoundingClientRect().right : 0;
    })(),
  };
}"""

# Card boxes, the overflow of each card, and cards wider than the grid.
CARDS = """() => {
  const cards = [...document.querySelectorAll('[data-testid^="worker-card-"]')];
  const grid = cards[0].parentElement.getBoundingClientRect();
  return {
    grid: {left: grid.left, right: grid.right},
    columns: new Set(cards.map((c) => Math.round(c.getBoundingClientRect().left))).size,
    overflowing: cards.filter((c) => c.scrollWidth > c.clientWidth).map((c) => c.dataset.testid),
    outside: cards.filter((c) => {
      const r = c.getBoundingClientRect();
      return r.left < grid.left - 0.5 || r.right > grid.right + 0.5;
    }).map((c) => c.dataset.testid),
  };
}"""


def check_edges(page, width, what):
    """No sideways scroll; the top bar and page area share the gutter."""
    e = page.evaluate(EDGES)
    g = gutter(width)
    assert e["scroll"] <= 0, f"{width}px {what}: {e['scroll']}px of horizontal scroll"
    for name, start in (("header", 0), ("main", e["side"])):
        box = e[name]
        assert abs(box["left"] - start - g) < 1 and abs(width - box["right"] - g) < 1, (
            f"{width}px {what}: {name} content spans {box}, want a {g} px gutter after {start}"
        )
    return e


def check_fleet(browser, width, shots):
    ctx, page = new_page(browser, width)
    page.goto(f"http://127.0.0.1:{WEB_PORT}/")
    page.wait_for_selector("[data-testid=worker-card-wrk_more09]")
    if shots:
        page.screenshot(path=os.path.join(shots, f"fleet-{width}.png"), full_page=True)
    e = check_edges(page, width, "fleet")
    m = page.evaluate(CARDS)

    assert not m["overflowing"], f"{width}px: cards overflow: {m['overflowing']}"
    assert not m["outside"], f"{width}px: cards stick out of the grid: {m['outside'][:3]}"
    grid = m["grid"]
    assert abs(grid["left"] - e["main"]["left"]) < 1 and abs(grid["right"] - e["main"]["right"]) < 1, (
        f"{width}px: fleet grid {grid} does not fill the page area {e['main']}"
    )
    # Truncated text keeps its full value in a tooltip.
    name = page.locator("[data-testid=worker-card-wrk_more03] h3")
    agent = page.locator("[data-testid=worker-card-wrk_more05]").get_by_text(LONG_AGENT, exact=True)
    for what, el, full in (("name", name, LONG_NAME), ("agent label", agent, LONG_AGENT)):
        assert el.inner_text() == full, f"{width}px: the {what} is not the full text"
        assert el.get_attribute("title") == full, f"{width}px: the {what} has no full-text title"
    if width < 640:
        assert m["columns"] == 1, f"{width}px: {m['columns']} columns"
    if width >= 1920:
        assert m["columns"] > 3, f"{width}px: only {m['columns']} columns"
    print(f"  ✓ fleet {width}px: {m['columns']} columns, grid {grid}, gutter {gutter(width)} px")
    ctx.close()


def check_one_poll(browser):
    """The shell and the fleet share one listWorkers poll (spec §11.3): in 7 s,
    one read on load and one at 5 s, not two of each."""
    ctx, page = new_page(browser, 1440)
    reads = []
    page.on(
        "request",
        lambda r: reads.append(r.url)
        if r.method == "GET" and urlparse(r.url).path == "/api/v1/workers"
        else None,
    )
    page.goto(f"http://127.0.0.1:{WEB_PORT}/")
    page.wait_for_selector("[data-testid=worker-card-wrk_more09]")
    page.wait_for_timeout(7000)
    assert 1 <= len(reads) <= 2, f"the fleet read the workers {len(reads)} times in 7 s"
    print(f"  ✓ fleet reads the workers once per poll ({len(reads)} reads in 7 s)")
    ctx.close()


def check_workspace(browser, width):
    ctx, page = new_page(browser, width)
    page.goto(f"http://127.0.0.1:{WEB_PORT}/workers/wrk_online01")
    page.wait_for_selector(".xterm")
    check_edges(page, width, "workspace")
    print(f"  ✓ workspace {width}px: no horizontal scroll, gutter {gutter(width)} px")
    ctx.close()


def check_install(browser, width):
    ctx, page = new_page(browser, width)
    page.goto(f"http://127.0.0.1:{WEB_PORT}/install")
    page.wait_for_selector("pre")
    overflow = page.evaluate("document.documentElement.scrollWidth - window.innerWidth")
    assert overflow <= 0, f"{width}px /install: {overflow}px of horizontal scroll"
    print(f"  ✓ /install {width}px: no horizontal scroll")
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
            checks = [lambda w=w: check_fleet(browser, w, shots) for w in FLEET_WIDTHS]
            checks += [lambda w=w: check_workspace(browser, w) for w in (390, 1440)]
            checks.append(lambda: check_one_poll(browser))
            checks += [lambda w=w: check_install(browser, w) for w in (320, 390)]
            # Every check runs, so one failure does not hide another.
            failures = []
            for check in checks:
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
