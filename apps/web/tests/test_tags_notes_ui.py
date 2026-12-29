"""Tags and notes (N3, D-034; spec 2026-10-18-dashboard-and-worker-workspace-design.md §13.3).

Add tags and notes in the workspace (the rail on a wide screen, Details on a
phone), see them on the fleet card, filter the fleet by a chip and by the tag
row with ?tag=, clear both, and see a refused save explained inline. A fleet
that fails to load shows an error card, not the onboarding text, and Retry now
reads it again at once. Runs at 1500x900 (the rail starts open from 1440 px)
and 390x844 against a mock API.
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
from urllib.parse import quote, urlparse

from playwright.sync_api import sync_playwright

MOCK_PORT = 8977
WEB_PORT = 3977
BASE = f"http://127.0.0.1:{WEB_PORT}"


def worker(wid, name, status, tags, notes):
    return {
        "id": wid,
        "display_name": name,
        "host_name": name,
        "name": None,
        "icon": None,
        "tags": tags,
        "notes": notes,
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
    worker("wrk_a", "acme-box", "online", [], None),
    worker("wrk_b", "gpu-rig", "online", ["client/acme", "gpu"], "Training box.\nCUDA 12."),
    worker("wrk_c", "old-laptop", "offline", ["gpu", "a1", "b2", "c3", "d4"], None),
]

lock = threading.Lock()
state = {"workers": {}, "refuse": False, "fail_list": False}
patches = []  # (worker id, body) of every PATCH, in order


def reset():
    with lock:
        state["workers"] = {w["id"]: copy.deepcopy(w) for w in INITIAL}
        state["refuse"] = False
        state["fail_list"] = False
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

    def problem(self, status, code, detail):
        self.send_json(
            status,
            {"type": "about:blank", "title": code, "status": status, "code": code, "detail": detail},
            "application/problem+json",
        )

    def do_GET(self):
        path = urlparse(self.path).path
        parts = path.split("/")
        with lock:
            if path == "/api/v1/auth/me":
                return self.send_json(200, {"id": "acct_01", "email": "test@example.com"})
            if path == "/api/v1/workers":
                if state["fail_list"]:
                    return self.problem(500, "internal", "")
                return self.send_json(200, {"workers": list(state["workers"].values())})
            if path == "/api/v1/system/status":
                return self.send_json(
                    200, {"control_plane": {"status": "ok"}, "database": {"status": "ok"}, "context_engine": {"status": "ok"}, "workers": {"total": 0, "online": 0}}
                )
            if path.startswith("/api/v1/workers/") and len(parts) >= 5:
                w = state["workers"].get(parts[4])
                if not w:
                    return self.problem(404, "not_found", "no such worker")
                if len(parts) == 5:
                    return self.send_json(200, dict(w, terminal_requests=[]))
                if parts[5] == "sessions":
                    return self.send_json(200, {"sessions": []})
                if parts[5] == "files":
                    return self.problem(409, "not_supported", "")
        self.send_response(404)
        self.end_headers()

    def do_PUT(self):
        # The workspace saves its tab and panel (D-078); nothing to check here.
        self.rfile.read(int(self.headers.get("Content-Length", 0) or 0))
        self.send_response(204)
        self.end_headers()

    def do_PATCH(self):
        parts = urlparse(self.path).path.split("/")
        body = json.loads(self.rfile.read(int(self.headers.get("Content-Length", 0) or 0)))
        with lock:
            w = state["workers"].get(parts[4]) if len(parts) == 5 else None
            if not w:
                return self.problem(404, "not_found", "no such worker")
            patches.append((parts[4], body))
            if state["refuse"]:
                return self.problem(
                    400,
                    "invalid_notes",
                    "notes must be at most 4000 characters with no control characters other than newline and tab",
                )
            if "tags" in body:
                w["tags"] = body["tags"] or []
            if "notes" in body:
                w["notes"] = body["notes"] or None
            return self.send_json(200, w)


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


def wait_for(predicate, what, timeout_s=10):
    end = time.time() + timeout_s
    while time.time() < end:
        if predicate():
            return
        time.sleep(0.1)
    raise AssertionError(f"timed out waiting for {what}")


def no_sideways_scroll(page, what):
    overflow = page.evaluate("document.documentElement.scrollWidth - window.innerWidth")
    assert overflow <= 0, f"{what}: {overflow}px of horizontal scroll"


def chips(page, selector):
    return page.eval_on_selector_all(
        f"{selector} [data-tag]", "els => els.map(e => e.getAttribute('data-tag'))"
    )


def visible_cards(page):
    return page.eval_on_selector_all(
        "[data-testid^=worker-card-]",
        "els => els.map(e => e.getAttribute('data-testid').replace('worker-card-', ''))",
    )


def open_fleet(page, query=""):
    page.goto(f"{BASE}/{query}")
    page.wait_for_selector("[data-testid^=worker-card-]")


def open_notes(page, wide):
    """The worker's Notes section: the rail on a wide screen, atop Details on a phone."""
    if wide:
        page.goto(f"{BASE}/workers/wrk_a")
        page.wait_for_selector("[data-testid=rail-notes]")
        return "[data-testid=rail-notes]"
    page.goto(f"{BASE}/workers/wrk_a?tab=details")
    page.wait_for_selector("[data-testid=details-notes]")
    assert not page.is_visible("[data-testid=workspace-rail]")
    return "[data-testid=details-notes]"


def run_checks(browser, width, height):
    reset()
    wide = width >= 1440
    tag = f"[{width}px]"
    ctx = browser.new_context(
        viewport={"width": width, "height": height},
        extra_http_headers={"Cookie": "ro_session=valid_session"},
    )
    page = ctx.new_page()

    # 1. No worker has tags: no tag row.
    with lock:
        saved = {wid: w["tags"] for wid, w in state["workers"].items()}
        for w in state["workers"].values():
            w["tags"] = []
    open_fleet(page)
    assert not page.is_visible("[data-testid=tag-filter]")
    with lock:
        for wid, tags in saved.items():
            state["workers"][wid]["tags"] = tags
    print(f"  ✓ {tag} the tag row is hidden when no worker has tags")

    # 2. The cards: the notes' first line, 3 chips and +N.
    open_fleet(page)
    page.wait_for_selector("[data-testid=tag-filter]")
    assert page.inner_text("[data-testid=worker-summary-wrk_b]") == "Training box."
    assert chips(page, "[data-testid=worker-tags-wrk_c]") == ["gpu", "a1", "b2"]
    assert page.inner_text("[data-testid=worker-more-tags-wrk_c]") == "+2"
    assert not page.is_visible("[data-testid=worker-summary-wrk_a]")
    assert not page.is_visible("[data-testid=worker-tags-wrk_a]")
    row = page.inner_text("[data-testid=tag-filter]")
    for expect in ("a1", "client/acme", "gpu"):
        assert expect in row, row
    assert chips(page, "[data-testid=tag-filter]") == ["a1", "b2", "c3", "client/acme", "d4", "gpu"]
    no_sideways_scroll(page, f"{tag} fleet with tags")
    print(f"  ✓ {tag} cards show the notes' first line, 3 tags and +N; the row lists tags in use")

    # 3. Add tags and notes in the workspace.
    section = open_notes(page, wide)
    page.click(f"{section} [data-testid=notes-add-button]")
    page.wait_for_selector("[data-testid=notes-editor]")
    focused = page.evaluate("document.activeElement?.getAttribute('data-testid')")
    assert focused == "notes-textarea", focused
    tag_input = "[data-testid=notes-tag-input]"
    page.fill(tag_input, "Acme API")
    page.press(tag_input, "Enter")
    page.type(tag_input, "gpu,")
    assert chips(page, "[data-testid=notes-editor-tags]") == ["acme-api", "gpu"]
    page.type(tag_input, "x")
    page.press(tag_input, "Backspace")  # deletes the typed x
    page.press(tag_input, "Backspace")  # the input is empty: removes gpu
    assert chips(page, "[data-testid=notes-editor-tags]") == ["acme-api"]
    # Suggestions are the tags in use, not those already chosen.
    page.wait_for_selector("[data-testid=notes-tag-suggestions]")
    sugg = chips(page, "[data-testid=notes-tag-suggestions]")
    assert "gpu" in sugg and "client/acme" in sugg and "acme-api" not in sugg, sugg
    page.click("[data-testid=notes-tag-suggestions] [data-tag=gpu]")
    assert chips(page, "[data-testid=notes-editor-tags]") == ["acme-api", "gpu"]
    # A tag the server would refuse is explained and not added.
    page.fill(tag_input, "-bad")
    page.press(tag_input, "Enter")
    problem = page.inner_text("[data-testid=notes-tag-problem]")
    assert problem.startswith('"-bad": Tags are up to 32 characters'), problem
    assert chips(page, "[data-testid=notes-editor-tags]") == ["acme-api", "gpu"]
    page.fill(tag_input, "")
    notes = "Runs the Acme API agent.\nRepo in ~/src/acme."
    page.fill("[data-testid=notes-textarea]", notes)
    assert page.inner_text("[data-testid=notes-count]") == f"{len(notes)}/4000"
    assert "Don't paste secrets here." in page.inner_text("[data-testid=notes-hint]")
    no_sideways_scroll(page, f"{tag} notes editor")
    page.press("[data-testid=notes-textarea]", "Control+Enter")
    page.wait_for_selector("[data-testid=notes-editor]", state="detached")
    assert patches == [("wrk_a", {"tags": ["acme-api", "gpu"], "notes": notes})], patches
    assert page.inner_text(f"{section} [data-testid=notes-text]") == notes
    assert chips(page, f"{section} [data-testid=notes-tags]") == ["acme-api", "gpu"]
    print(f"  ✓ {tag} tags (Enter, comma, Backspace, a suggestion) and notes save with Ctrl+Enter")

    # 4. A refused save stays in the editor and says why.
    with lock:
        state["refuse"] = True
    page.click(f"{section} [data-testid=notes-edit-button]")
    page.fill("[data-testid=notes-textarea]", "Something else.")
    page.click("[data-testid=notes-save-button]")
    page.wait_for_selector("[data-testid=notes-error]")
    err = page.inner_text("[data-testid=notes-error]")
    assert err.startswith("notes must be at most 4000 characters"), err
    assert page.input_value("[data-testid=notes-textarea]") == "Something else."
    with lock:
        state["refuse"] = False
    page.click("[data-testid=notes-cancel-button]")
    page.wait_for_selector("[data-testid=notes-editor]", state="detached")
    assert page.inner_text(f"{section} [data-testid=notes-text]") == notes
    print(f"  ✓ {tag} a 400 is shown inline and Cancel keeps the saved notes")

    # 5. The fleet: the card, a chip filters, the row and the status filter combine.
    open_fleet(page)
    assert page.inner_text("[data-testid=worker-summary-wrk_a]") == "Runs the Acme API agent."
    assert chips(page, "[data-testid=worker-tags-wrk_a]") == ["acme-api", "gpu"]
    page.click("[data-testid=worker-tags-wrk_a] [data-tag=acme-api]")
    page.wait_for_url(f"{BASE}/?tag=acme-api")
    wait_for(lambda: visible_cards(page) == ["wrk_a"], "only wrk_a")
    page.click("[data-testid=tag-filter] [data-tag=gpu]")
    page.wait_for_url(f"{BASE}/?tag=gpu")
    wait_for(lambda: sorted(visible_cards(page)) == ["wrk_a", "wrk_b", "wrk_c"], "the gpu workers")
    assert page.get_attribute("[data-testid=tag-filter] [data-tag=gpu]", "aria-pressed") == "true"
    page.click("[data-testid=filter-offline]")
    wait_for(lambda: visible_cards(page) == ["wrk_c"], "the offline gpu worker")
    page.click("[data-testid=tag-filter] [data-tag=acme-api]")
    page.wait_for_selector("[data-testid=fleet-filter-empty]")
    assert page.inner_text("[data-testid=fleet-filter-empty]") == "No offline workers tagged acme-api"
    page.click("[data-testid=filter-all]")
    # A bookmarked filter loads as it was, and clicking its chip clears it.
    open_fleet(page, "?tag=" + quote("client/acme", safe=""))
    wait_for(lambda: visible_cards(page) == ["wrk_b"], "only wrk_b")
    page.click("[data-testid=tag-filter] [data-tag='client/acme']")
    page.wait_for_url(f"{BASE}/")
    wait_for(lambda: len(visible_cards(page)) == 3, "every worker")
    no_sideways_scroll(page, f"{tag} fleet filtered")
    print(f"  ✓ {tag} chips and the tag row filter by ?tag=, with the status filter; a bookmark works")

    # 6. Clear both: Backspace removes the tags, an empty textarea clears the notes.
    section = open_notes(page, wide)
    page.click(f"{section} [data-testid=notes-edit-button]")
    page.press(tag_input, "Backspace")
    page.press(tag_input, "Backspace")
    page.wait_for_selector("[data-testid=notes-editor-tags]", state="detached")
    page.fill("[data-testid=notes-textarea]", "  \n ")
    page.click("[data-testid=notes-save-button]")
    page.wait_for_selector(f"{section} [data-testid=notes-add-button]")
    assert patches[-1] == ("wrk_a", {"tags": [], "notes": None}), patches[-1]
    open_fleet(page)
    assert not page.is_visible("[data-testid=worker-summary-wrk_a]")
    assert not page.is_visible("[data-testid=worker-tags-wrk_a]")
    print(f"  ✓ {tag} clearing sends tags [] and notes null; the card shows neither")

    # 7. A failed load is not an empty fleet: an error card with Retry now, and
    # no onboarding text. Retry now reads the list at once: the page's own poll
    # is every 5 s (WORKERS_POLL_MS) from the first load, so cards within 2.5 s
    # of a click made right after that load can only come from Retry now.
    with lock:
        state["fail_list"] = True
    page.goto(f"{BASE}/")
    page.wait_for_selector("[data-testid=fleet-load-error]")
    error = page.locator("[data-testid=fleet-load-error]")
    assert error.locator("h2").inner_text() == "Could not load your machines"
    assert not page.is_visible("text=Connect your first machine")
    assert visible_cards(page) == []
    no_sideways_scroll(page, f"{tag} fleet load error")
    with lock:
        state["fail_list"] = False
    error.get_by_role("button", name="Retry now").click()
    wait_for(lambda: len(visible_cards(page)) == 3, "every worker after Retry now", timeout_s=2.5)
    assert not page.is_visible("[data-testid=fleet-load-error]")
    print(f"  ✓ {tag} a failed load shows the error card; Retry now loads the fleet at once")

    ctx.close()


def main():
    print(f"[1/4] Starting mock control plane on 127.0.0.1:{MOCK_PORT}...")
    server = http.server.ThreadingHTTPServer(("127.0.0.1", MOCK_PORT), Mock)
    threading.Thread(target=server.serve_forever, daemon=True).start()

    print(f"[2/4] Starting Next.js on port {WEB_PORT}...")
    web = start_web()
    print("[3/4] Running the tags and notes checks...")
    try:
        with sync_playwright() as p:
            browser = p.chromium.launch(headless=True)
            for width, height in ((1500, 900), (390, 844)):
                run_checks(browser, width, height)
            browser.close()
        print("[4/4] ALL TAGS AND NOTES CHECKS PASSED")
    finally:
        try:
            os.killpg(web.pid, signal.SIGTERM)
            web.wait(timeout=5)
        except Exception:
            with contextlib.suppress(Exception):
                os.killpg(web.pid, signal.SIGKILL)


if __name__ == "__main__":
    main()
