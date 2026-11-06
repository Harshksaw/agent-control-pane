"""The file browser in the workspace (D-047, spec §4.6, task F5).

The control plane is the workspace test's mock, with its /files and
/files/content routes and more workers. Terminal streams go to a local
WebSocket server that holds them open, so the test can tell that a preview
leaves the terminal connected.

Build first (`pnpm build` in apps/web), then `python3 tests/test_file_browser_ui.py`.
"""

import asyncio
import copy
import hashlib
import http.server
import os
import signal
import subprocess
import sys
import threading
import time
import urllib.parse
import urllib.request

from playwright.sync_api import sync_playwright
from websockets.asyncio.server import serve

sys.path.insert(0, os.path.dirname(__file__))
import test_full_width_ui as width  # noqa: E402
import test_workspace_ui as mock  # noqa: E402

MOCK_PORT = 8699
WEB_PORT = 3699
STREAM_PORT = 8698
BASE = f"http://127.0.0.1:{WEB_PORT}"

HOME = "/home/ro-agent"
ROOT = f"{HOME}/projects"
SHOP = f"{ROOT}/shop-api"
BLOG = f"{ROOT}/blog"
STUCK_DIR = f"{ROOT}/stuck"

STUCK_TEXT = (
    "Reading files on this worker is stuck, probably on a network folder. Browsing resumes on "
    "its own if those reads finish; otherwise restart the worker."
)
INVALID_NAME_TEXT = "This name has characters that cannot be shown, so it cannot be opened here"
RTL_NAME = "invoice‮txt.exe"
RTL_DETAIL = "report‮fdp.exe"

lock = threading.Lock()


# ---- the mock's data ----------------------------------------------------------------


def entry(name, folder, kind="file", **over):
    e = {
        "name": name,
        "path": f"{folder}/{name}",
        "kind": kind,
        "size": 120 if kind == "file" else None,
        "modified_at": "2026-10-24T10:00:00Z",
        "git": None,
        "ignored": False,
        "sensitive": False,
        "outside_root": False,
        "changed_inside": False,
        "invalid_name": False,
    }
    e.update(over)
    return e


def listing(path, entries, parent=None, git=None, truncated=False):
    return {
        "path": path,
        "root": ROOT,
        "parent": parent,
        "git": git,
        "entries": entries,
        "truncated": truncated,
    }


def content(path, text, binary=False, truncated=False, size=None, sensitive=False):
    data = b"" if binary else text.encode()
    c = {
        "path": path,
        "size": size if size is not None else len(data),
        "binary": binary,
        "truncated": truncated,
        "sha256": hashlib.sha256(data).hexdigest(),
        "text": None if binary else text,
    }
    if sensitive:
        c["_sensitive"] = True
    return c


GIT = {
    "repo_root": SHOP,
    "branch": "main",
    "head": "1a2b3c4",
    "ahead": 2,
    "behind": 1,
    "has_upstream": True,
    "unavailable": False,
}

SHOP_ENTRIES = [
    entry("src", SHOP, "directory", changed_inside=True),
    entry("node_modules", SHOP, "directory", ignored=True),
    entry("docs", SHOP, "directory"),
    entry("tmp", SHOP, "directory"),
    entry("locked", SHOP, "directory"),
    entry(".env", SHOP, sensitive=True),
    entry("README.md", SHOP, git="modified"),
    entry("new.txt", SHOP, git="untracked"),
    entry("added.go", SHOP, git="added"),
    entry("moved.ts", SHOP, git="renamed"),
    entry("conflict.txt", SHOP, git="conflicted"),
    entry("logo.png", SHOP),
    entry("id_rsa", SHOP, sensitive=True),
    entry("broken.txt", SHOP),
    entry("big.log", SHOP, size=600_000),
    entry("outside-link", SHOP, "symlink", outside_root=True, size=None),
    entry("caf�", SHOP, invalid_name=True, path=None),
    entry(RTL_NAME, SHOP),
]
README = "# Shop API\n\nRun task dev.\n"
GUIDE = (
    "# Guide\n\n"
    "See the [plan](docs/plan.md), the [site](https://example.com/x), "
    "[bad](javascript:alert(1)) and [usage](#usage).\n\n"
    "![logo](logo.png)\n\n<script>window.__md_script = 1</script>\n\n"
    "| a | b |\n|---|---|\n| 1 | 2 |\n\n"
    + "filler\n\n" * 60
    + "## Usage\n\nRun it.\n\n```go\nfmt.Println(1)\n```\n"
)
PLAN = "# Plan\n\nBack to the [guide](../GUIDE.md#usage).\n"
MAIN_GO = 'package main\n\nimport "fmt"\n\nfunc main() {\n\tfmt.Println("hi")\n}\n'


def seed():
    w = copy.deepcopy(mock.workers_db[0])
    w.update(
        id="wrk_files",
        display_name="files-box",
        host_name="files-box",
        name=None,
        worker_version="v0.5.0",
        file_browser=True,
        max_terminal_sessions=3,
        projects={
            "root": ROOT,
            "truncated": False,
            "items": [{"path": SHOP, "git": True}, {"path": BLOG, "git": True}],
        },
    )
    w["capabilities"] = dict(
        w["capabilities"],
        agents=["claude-code", "codex"],
        features=["pty", "tmux", "parallel_terminals", "file_browser"],
    )
    old = copy.deepcopy(w)
    old.update(id="wrk_old", display_name="old-box", host_name="old-box", file_browser=False)
    stuck = copy.deepcopy(w)
    stuck.update(id="wrk_stuck", display_name="stuck-box", host_name="stuck-box")
    mock.workers_db.extend([w, old, stuck])

    def main_session(wid, folder):
        return [{
            "id": f"tsess_{wid}",
            "tmux_name": "ro-main",
            "slot": "main",
            "agent_type": "claude-code",
            "workspace_dir": folder,
            "status": "running",
            "started_at": "2026-10-24T08:00:05Z",
            "ended_at": None,
        }]

    mock.sessions_db["wrk_files"] = main_session("wrk_files", SHOP)
    mock.sessions_db["wrk_old"] = main_session("wrk_old", SHOP)
    mock.sessions_db["wrk_stuck"] = main_session("wrk_stuck", STUCK_DIR)

    L = mock.files_listings
    L[("wrk_files", SHOP)] = listing(SHOP, SHOP_ENTRIES, parent=ROOT, git=GIT)
    L[("wrk_files", f"{SHOP}/src")] = listing(
        f"{SHOP}/src",
        [entry("main.go", f"{SHOP}/src", git="modified"), entry("util.go", f"{SHOP}/src")],
        parent=SHOP,
        git=GIT,
    )
    L[("wrk_files", f"{SHOP}/node_modules")] = listing(
        f"{SHOP}/node_modules",
        [entry(f"pkg{i}", f"{SHOP}/node_modules", "directory", ignored=True) for i in range(3)],
        parent=SHOP,
        git=GIT,
        truncated=True,
    )
    # Busy once, then answered: the page asks again after a second.
    L[("wrk_files", f"{SHOP}/docs")] = [
        mock.files_problem(409, "busy"),
        listing(f"{SHOP}/docs", [entry("guide.md", f"{SHOP}/docs")], parent=SHOP, git=GIT),
    ]
    # Busy every time: asked twice, then the page says so.
    L[("wrk_files", f"{SHOP}/tmp")] = [mock.files_problem(409, "busy")]
    # Details name files, so they are shown isolated: a right-to-left override in one moves nothing.
    L[("wrk_files", f"{SHOP}/locked")] = [
        mock.files_problem(403, "permission_denied", f'open "{SHOP}/locked/{RTL_DETAIL}": permission denied')
    ]
    L[("wrk_files", ROOT)] = listing(
        ROOT, [entry("blog", ROOT, "directory"), entry("shop-api", ROOT, "directory")]
    )
    L[("wrk_files", BLOG)] = listing(BLOG, [entry("index.md", BLOG)], parent=ROOT)
    L[("wrk_stuck", STUCK_DIR)] = [mock.files_problem(503, "files_stuck")]

    C = mock.files_contents
    C[("wrk_files", f"{SHOP}/README.md")] = content(f"{SHOP}/README.md", README)
    C[("wrk_files", f"{SHOP}/GUIDE.md")] = content(f"{SHOP}/GUIDE.md", GUIDE)
    C[("wrk_files", f"{SHOP}/docs/plan.md")] = content(f"{SHOP}/docs/plan.md", PLAN)
    C[("wrk_files", f"{SHOP}/src/main.go")] = content(f"{SHOP}/src/main.go", MAIN_GO)
    C[("wrk_files", f"{SHOP}/logo.png")] = content(f"{SHOP}/logo.png", "", binary=True, size=2048)
    C[("wrk_files", f"{SHOP}/big.log")] = content(
        f"{SHOP}/big.log", "line\n" * 200, truncated=True, size=600_000
    )
    C[("wrk_files", f"{SHOP}/.env")] = content(f"{SHOP}/.env", "SECRET=1\n", sensitive=True)
    C[("wrk_files", f"{SHOP}/id_rsa")] = content(f"{SHOP}/id_rsa", "PRIVATE KEY\n", sensitive=True)
    C[("wrk_files", f"{SHOP}/broken.txt")] = [
        mock.files_problem(502, "worker_error", f'read "{SHOP}/{RTL_DETAIL}": input/output error')
    ]
    C[("wrk_files", f"{SHOP}/{RTL_NAME}")] = content(f"{SHOP}/{RTL_NAME}", "x\n")


def requests_for(wid, kind=None, path=None):
    return [
        q for (w, k, q) in list(mock.files_requests)
        if w == wid and (kind is None or k == kind) and (path is None or q.get("path", "") == path)
    ]


# ---- terminal streams ----------------------------------------------------------------

streams = {"opened": [], "closed": []}
stream_up = threading.Event()


def run_stream_server():
    async def hold(conn):
        with lock:
            streams["opened"].append(conn.request.path)
        try:
            await conn.wait_closed()
        finally:
            with lock:
                streams["closed"].append(conn.request.path)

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


# ---- helpers ---------------------------------------------------------------------------


def new_page(browser, w, h=800):
    ctx = browser.new_context(
        viewport={"width": w, "height": h},
        extra_http_headers={"Cookie": "ro_session=valid_session"},
    )
    ctx.add_init_script(REDIRECT_STREAM)
    return ctx, ctx.new_page()


def show_source(page):
    """Markdown opens rendered; the raw text is behind the Source switch."""
    page.click("[data-testid=preview-view-source]")


def item(page, name):
    return page.locator(f"[data-testid=tree-item][data-name='{name}']").first


def row(page, name):
    """The clickable part of a row, its name."""
    return item(page, name).locator(":scope > .tree-row [data-testid=tree-item-name]")


def focused_name(page):
    return page.evaluate("document.activeElement && document.activeElement.dataset.name")


def no_sideways_scroll(page, what):
    overflow = page.evaluate("document.documentElement.scrollWidth - window.innerWidth")
    assert overflow <= 0, f"{what}: {overflow}px of horizontal scroll"


def settle(page, quiet_ms=400):
    """Waits until every file request the page sent was answered, and none followed for quiet_ms."""
    deadline = time.time() + 10
    while True:
        sent, answered = len(mock.files_requests), len(mock.files_answered)
        if sent == answered:
            page.wait_for_timeout(quiet_ms)
            if len(mock.files_requests) == sent and len(mock.files_answered) == sent:
                return
        assert time.time() < deadline, f"file requests still in flight: {sent} sent, {answered} answered"
        time.sleep(0.05)


def wait_until(check, what, timeout=10):
    deadline = time.time() + timeout
    while not check():
        assert time.time() < deadline, what
        time.sleep(0.05)


# ---- the checks ------------------------------------------------------------------------


def check_desktop(browser):
    ctx, page = new_page(browser, 1280)
    ctx.grant_permissions(["clipboard-read", "clipboard-write"], origin=BASE)
    js = []  # every script the page loaded, with its text

    def on_response(r):
        if r.request.resource_type == "script":
            try:
                js.append((r.url, r.text()))
            except Exception:
                pass

    page.on("response", on_response)
    page.goto(f"{BASE}/workers/wrk_files")
    page.wait_for_selector(".xterm")
    page.wait_for_selector("[data-testid=file-tree] [data-testid=tree-item]")

    print("  1. The panel: width, the tab's folder, the path bar and git")
    box = page.locator("[data-testid=explorer-panel]").bounding_box()
    assert 220 <= box["width"] <= 320, box
    term = page.locator(".xterm").bounding_box()
    assert box["x"] + box["width"] <= term["x"], "the Explorer is left of the terminal"
    segments = page.locator("[data-testid=explorer-path-segment]").all_inner_texts()
    assert segments == ["All projects", "shop-api"], segments
    assert page.inner_text("[data-testid=explorer-branch]") == "main"
    assert page.inner_text("[data-testid=explorer-sync]") == "↑2 ↓1"
    assert requests_for("wrk_files", "list", SHOP), "the tab's folder was listed"
    print("  ✓ 230 px panel, left of the terminal; All projects / shop-api; main ↑2 ↓1")

    print("  2. Badges, the folder dot, ignored, symlinks, names that cannot be shown")
    for name, letter in (("README.md", "M"), ("new.txt", "U"), ("added.go", "A"),
                         ("moved.ts", "R"), ("conflict.txt", "!")):
        badge = item(page, name).locator(":scope > .tree-row [data-testid=git-badge]")
        assert badge.locator("[aria-hidden=true]").inner_text() == letter, name
    assert item(page, "src").locator(":scope > .tree-row [data-testid=changed-dot]").count() == 1
    assert item(page, "docs").locator(":scope > .tree-row [data-testid=changed-dot]").count() == 0
    dim = item(page, "node_modules").locator(":scope > .tree-row > div").first
    assert float(dim.evaluate("e => getComputedStyle(e).opacity")) < 1, "ignored entries are dimmed"
    link = item(page, "outside-link")
    assert link.locator("[data-testid=link-icon]").count() == 1
    assert link.get_attribute("aria-disabled") == "true"
    bad = item(page, "caf�")
    assert bad.get_attribute("aria-disabled") == "true"
    assert bad.locator(":scope > .tree-row > div").first.get_attribute("title") == INVALID_NAME_TEXT
    assert float(bad.locator(":scope > .tree-row > div").first.evaluate("e => getComputedStyle(e).opacity")) < 1
    # Every name is isolated, so a right-to-left override reorders nothing around it.
    tags = page.eval_on_selector_all("[data-testid=tree-item-name]", "els => [...new Set(els.map(e => e.tagName))]")
    assert tags == ["BDI"], tags
    assert page.eval_on_selector_all(
        "[data-testid=explorer-path-segment]", "els => els.every(e => e.querySelector('bdi'))"
    )
    # Clicking what cannot be opened opens nothing.
    before = len(requests_for("wrk_files"))
    link.locator(":scope > .tree-row > div").first.click()
    bad.locator(":scope > .tree-row > div").first.click()
    page.wait_for_timeout(300)
    assert not page.is_visible("[data-testid=file-preview]")
    assert len(requests_for("wrk_files")) == before
    print("  ✓ M U A R ! badges, a dot on src, node_modules dimmed, the link and caf� not openable, names in <bdi>")

    print("  3. Folders open when clicked, and stay loaded for the page")
    row(page, "src").click()
    page.wait_for_selector("[data-testid=tree-item][data-name='main.go']")
    assert item(page, "src").get_attribute("aria-expanded") == "true"
    assert item(page, "main.go").get_attribute("aria-level") == "2"
    listed = len(requests_for("wrk_files", "list", f"{SHOP}/src"))
    assert listed == 1, listed
    row(page, "src").click()
    page.wait_for_selector("[data-testid=tree-item][data-name='main.go']", state="detached")
    row(page, "src").click()
    page.wait_for_selector("[data-testid=tree-item][data-name='main.go']")
    assert len(requests_for("wrk_files", "list", f"{SHOP}/src")) == listed, "opened again from memory"
    row(page, "src").click()
    print("  ✓ src opens, closes and opens again without asking the worker")

    print("  4. Keyboard: arrows, Enter and Space")
    item(page, "src").focus()
    page.keyboard.press("ArrowRight")
    page.wait_for_selector("[data-testid=tree-item][data-name='main.go']")
    page.keyboard.press("ArrowRight")
    assert focused_name(page) == "main.go"
    page.keyboard.press("ArrowLeft")
    assert focused_name(page) == "src"
    page.keyboard.press("ArrowLeft")
    page.wait_for_selector("[data-testid=tree-item][data-name='main.go']", state="detached")
    page.keyboard.press("ArrowDown")
    assert focused_name(page) == "node_modules"
    page.keyboard.press(" ")
    page.wait_for_selector("[data-testid=tree-item][data-name='pkg0']")
    assert item(page, "node_modules").locator("[data-testid=explorer-truncated]").inner_text() == (
        "Showing the first 2,000 entries"
    )
    page.keyboard.press("Enter")
    page.wait_for_selector("[data-testid=tree-item][data-name='pkg0']", state="detached")
    page.keyboard.press("End")
    assert focused_name(page) == RTL_NAME
    page.keyboard.press("Home")
    assert focused_name(page) == "src"
    # One tab stop: the focused row.
    assert page.locator("[data-testid=tree-item][tabindex='0']").count() == 1
    print("  ✓ → ← open, close and move; ↓ Home End move; Space and Enter toggle; a truncated folder says so")

    print("  5. The preview over the terminal, closed with Esc; the terminal stays")
    assert not any("ignoreIllegals" in text for _, text in js), "highlight.js was loaded before any preview"
    page.evaluate("document.querySelector('.xterm').dataset.mark = 'kept'")
    with lock:
        opened_before = len(streams["opened"])
        closed_before = len(streams["closed"])
    assert opened_before >= 1, "the terminal stream is open"
    item(page, "README.md").focus()
    page.keyboard.press("Enter")
    page.wait_for_selector("[data-testid=md-rendered]")
    show_source(page)
    page.wait_for_selector("[data-testid=preview-code]")
    preview = page.locator("[data-testid=file-preview]").bounding_box()
    assert preview["x"] >= box["x"] + box["width"], "the preview sits right of the Explorer"
    term = page.locator(".xterm").bounding_box()
    assert term["x"] + term["width"] <= preview["x"] + 1, "the pane sits beside the terminal, not over it"
    assert term["width"] > 200, "the terminal keeps room"
    assert page.locator(".xterm").count() == 1 and page.evaluate("document.querySelector('.xterm').dataset.mark") == "kept"
    assert page.inner_text("[data-testid=preview-name]") == "README.md"
    assert page.inner_text("[data-testid=preview-path]") == f"{SHOP}/README.md"
    assert page.eval_on_selector("[data-testid=preview-path]", "e => e.tagName") == "BDI"
    assert page.inner_text("[data-testid=preview-size]") == f"{len(README)} B"
    assert page.is_visible("[data-testid=preview-modified]")
    assert page.inner_text("[data-testid=preview-gutter]") == "1\n2\n3"
    assert page.text_content("[data-testid=preview-code]") == README
    assert item(page, "README.md").get_attribute("aria-selected") == "true"
    # Beside the terminal the pane stays; Esc is the agent's, so it does not close it.
    page.keyboard.press("Escape")
    assert page.is_visible("[data-testid=file-preview]")
    page.click("[data-testid=preview-close]")
    page.wait_for_selector("[data-testid=file-preview]", state="detached")
    assert page.evaluate("document.querySelector('.xterm').dataset.mark") == "kept"
    with lock:
        assert len(streams["opened"]) == opened_before, "no stream was opened again"
        assert len(streams["closed"]) == closed_before, "the terminal stream stayed open"
    # The close button too.
    row(page, "README.md").click()
    page.wait_for_selector("[data-testid=md-rendered]")
    show_source(page)
    page.wait_for_selector("[data-testid=preview-code]")
    page.click("[data-testid=preview-close]")
    page.wait_for_selector("[data-testid=file-preview]", state="detached")
    print("  ✓ The file opens beside the terminal with path, size, time and line numbers; × closes it")

    print("  6. Copy path and copy contents")
    row(page, "README.md").click()
    page.wait_for_selector("[data-testid=md-rendered]")
    page.click("[data-testid=preview-copy-path]")
    wait_until(lambda: page.evaluate("navigator.clipboard.readText()") == f"{SHOP}/README.md", "path copied")
    page.click("[data-testid=preview-copy-contents]")
    wait_until(lambda: page.evaluate("navigator.clipboard.readText()") == README, "contents copied")
    page.click("[data-testid=preview-close]")
    print("  ✓ Both reach the clipboard")

    print("  7. Syntax colouring, loaded only now")
    row(page, "src").click()
    row(page, "main.go").click()
    page.wait_for_selector("[data-testid=preview-code][data-highlighted=true]")
    assert page.locator("[data-testid=preview-code] .hljs-keyword").count() >= 2
    assert page.text_content("[data-testid=preview-code]") == MAIN_GO
    wait_until(lambda: any("ignoreIllegals" in text for _, text in js), "highlight.js loaded with the preview")
    page.click("[data-testid=preview-close]")
    row(page, "src").click()
    print("  ✓ Go keywords coloured; highlight.js arrived with the first preview")

    print("  8. Truncated and binary files")
    row(page, "big.log").click()
    page.wait_for_selector("[data-testid=preview-truncated]")
    assert page.inner_text("[data-testid=preview-truncated]") == "Truncated at 512 KiB"
    assert page.inner_text("[data-testid=preview-size]") == "586 KiB"
    row(page, "logo.png").click()
    page.wait_for_selector("[data-testid=preview-binary]")
    assert page.inner_text("[data-testid=preview-binary]") == "Binary file, not shown"
    assert page.is_disabled("[data-testid=preview-copy-contents]")
    page.click("[data-testid=preview-close]")
    page.wait_for_selector("[data-testid=file-preview]", state="detached")
    print("  ✓ Truncated at 512 KiB; Binary file, not shown")

    print("  9. A sensitive name asks first")
    row(page, ".env").click()
    page.wait_for_selector("[data-testid=preview-sensitive]")
    assert "This file may hold passwords or keys. Show it anyway?" in page.inner_text("[data-testid=preview-sensitive]")
    reads = requests_for("wrk_files", "read", f"{SHOP}/.env")
    assert len(reads) == 1 and "allow_sensitive" not in reads[0], reads
    assert page.locator("[data-testid=preview-code]").count() == 0
    page.click("[data-testid=preview-sensitive-show]")
    page.wait_for_selector("[data-testid=preview-code]")
    assert page.text_content("[data-testid=preview-code]") == "SECRET=1\n"
    reads = requests_for("wrk_files", "read", f"{SHOP}/.env")
    assert len(reads) == 2 and reads[1].get("allow_sensitive") == "1", reads
    # Confirming one sensitive file confirms nothing else: with .env still
    # shown, a second one asks again, and is first read without allow_sensitive.
    row(page, "id_rsa").click()
    page.wait_for_selector("[data-testid=preview-name]:has-text('id_rsa')")
    page.wait_for_selector("[data-testid=preview-sensitive]")
    assert page.locator("[data-testid=preview-code]").count() == 0, "id_rsa shown without asking"
    reads = requests_for("wrk_files", "read", f"{SHOP}/id_rsa")
    assert len(reads) == 1 and "allow_sensitive" not in reads[0], reads
    page.click("[data-testid=preview-sensitive-show]")
    page.wait_for_selector("[data-testid=preview-code]")
    assert page.text_content("[data-testid=preview-code]") == "PRIVATE KEY\n"
    page.click("[data-testid=preview-close]")
    print("  ✓ Asked, then read again with allow_sensitive=1; a second sensitive file asks again")

    print("  9b. Error details are isolated")
    row(page, "locked").click()
    page.wait_for_selector("[data-testid=folder-error-detail]")
    el = page.locator("[data-testid=folder-error-detail]")
    assert el.evaluate("e => e.tagName") == "BDI"
    assert RTL_DETAIL in el.text_content()
    row(page, "locked").click()
    row(page, "broken.txt").click()
    page.wait_for_selector("[data-testid=preview-error-detail]")
    el = page.locator("[data-testid=preview-error-detail]")
    assert el.evaluate("e => e.tagName") == "BDI"
    assert RTL_DETAIL in el.text_content()
    page.click("[data-testid=preview-close]")
    page.wait_for_selector("[data-testid=file-preview]", state="detached")
    print("  ✓ A folder's and a preview's error detail render inside <bdi>")

    print("  10. Busy: asked again after a second, then the page says so")
    t0 = time.time()
    row(page, "docs").click()
    page.wait_for_selector("[data-testid=tree-item][data-name='guide.md']", timeout=5000)
    assert time.time() - t0 >= 0.9, "the retry waited a second"
    assert len(requests_for("wrk_files", "list", f"{SHOP}/docs")) == 2
    assert page.locator("[data-testid=folder-error]").count() == 0
    row(page, "tmp").click()
    page.wait_for_selector("[data-testid=folder-error]", timeout=5000)
    assert "busy" in page.inner_text("[data-testid=folder-error-text]")
    page.wait_for_timeout(1500)
    assert len(requests_for("wrk_files", "list", f"{SHOP}/tmp")) == 2, "only one retry"
    row(page, "tmp").click()
    row(page, "docs").click()
    print("  ✓ docs answered on the retry; tmp busy twice says so and stops")

    print("  11. The folder menu: Start agent here, and Copy path")
    item(page, "src").hover()
    item(page, "src").locator(":scope > .tree-row [data-testid=folder-menu]").click()
    start = page.locator("[data-testid=folder-menu-content] [data-testid=folder-start-here]")
    assert start.get_attribute("aria-disabled") == "true"
    assert "Claude Code is running in shop-api" in start.inner_text()
    page.keyboard.press("Escape")
    page.wait_for_selector("[data-testid=folder-menu-content]", state="detached")
    # Up to all projects, one level.
    page.click("[data-testid=explorer-up]")
    page.wait_for_selector("[data-testid=tree-item][data-name='blog']")
    assert page.locator("[data-testid=explorer-path-segment]").all_inner_texts() == ["All projects"]
    assert page.is_disabled("[data-testid=explorer-up]")
    item(page, "blog").hover()
    item(page, "blog").locator(":scope > .tree-row [data-testid=folder-menu]").click()
    page.click("[data-testid=folder-menu-content] [data-testid=folder-copy-path]")
    wait_until(lambda: page.evaluate("navigator.clipboard.readText()") == BLOG, "folder path copied")
    item(page, "blog").hover()
    item(page, "blog").locator(":scope > .tree-row [data-testid=folder-menu]").click()
    start = page.locator("[data-testid=folder-menu-content] [data-testid=folder-start-here]")
    assert start.get_attribute("aria-disabled") is None
    start.click()
    page.wait_for_selector("[data-testid=start-agent-dialog]")
    assert page.is_checked(f"[data-testid=folder-option][data-path='{BLOG}'] input")
    page.click("[data-testid=start-agent-dialog] button:has-text('Cancel')")
    page.wait_for_selector("[data-testid=start-agent-dialog]", state="detached")
    # shop-api holds the agent: refused too.
    item(page, "shop-api").hover()
    item(page, "shop-api").locator(":scope > .tree-row [data-testid=folder-menu]").click()
    assert "Claude Code is running here" in page.inner_text("[data-testid=folder-menu-content] [data-testid=folder-start-here]")
    page.keyboard.press("Escape")
    page.click("[data-testid=explorer-back]")
    page.wait_for_selector("[data-testid=tree-item][data-name='README.md']")
    assert page.locator("[data-testid=explorer-path-segment]").all_inner_texts() == ["All projects", "shop-api"]
    print("  ✓ Refused with the reason inside and above a live agent; blog opens the dialog with blog chosen")

    print("  12. Refresh: the button, window focus; a folder gone is dropped")
    row(page, "src").click()
    page.wait_for_selector("[data-testid=tree-item][data-name='main.go']")
    n_top = len(requests_for("wrk_files", "list", SHOP))
    n_src = len(requests_for("wrk_files", "list", f"{SHOP}/src"))
    page.click("[data-testid=explorer-refresh]")
    wait_until(lambda: len(requests_for("wrk_files", "list", f"{SHOP}/src")) == n_src + 1, "refresh lists open folders")
    assert len(requests_for("wrk_files", "list", SHOP)) == n_top + 1
    # A focus during a refresh adds nothing (one refresh of a top at a
    # time), so wait for that refresh to end before focusing.
    settle(page)
    page.evaluate("window.dispatchEvent(new Event('focus'))")
    wait_until(lambda: len(requests_for("wrk_files", "list", SHOP)) == n_top + 2, "window focus refreshes")
    # src vanishes from the disk.
    mock.files_listings[("wrk_files", SHOP)] = listing(
        SHOP, [e for e in SHOP_ENTRIES if e["name"] != "src"], parent=ROOT, git=GIT
    )
    mock.files_listings[("wrk_files", f"{SHOP}/src")] = mock.files_problem(404, "not_found")
    page.click("[data-testid=explorer-refresh]")
    page.wait_for_selector("[data-testid=tree-item][data-name='src']", state="detached")
    page.wait_for_selector("[data-testid=tree-item][data-name='main.go']", state="detached")
    page.wait_for_timeout(300)
    assert page.locator("[data-testid=folder-error], [data-testid=explorer-error]").count() == 0
    mock.files_listings[("wrk_files", SHOP)] = listing(SHOP, SHOP_ENTRIES, parent=ROOT, git=GIT)
    print("  ✓ Refresh lists the open folders again; focus refreshes; src gone is dropped quietly")

    print("  13. Collapsing is kept; focus mode hides the Explorer")
    page.click("[data-testid=explorer-close]")
    page.wait_for_selector("[data-testid=explorer-panel]", state="detached")
    page.reload()
    page.wait_for_selector(".xterm")
    page.wait_for_timeout(300)
    assert page.locator("[data-testid=explorer-panel]").count() == 0
    page.click("[data-testid=explorer-toggle]")
    page.wait_for_selector("[data-testid=explorer-panel]")
    page.click("[data-testid=focus-mode-button]")
    page.wait_for_selector("[data-testid=focus-bar]")
    assert page.locator("[data-testid=file-explorer]").count() == 0
    page.click("[data-testid=focus-exit-button]")
    page.wait_for_selector("[data-testid=explorer-panel]")
    assert not page.is_visible("[data-testid=files-button]"), "no Files button from 1024 px"
    print("  ✓ Hidden after a reload until shown again; gone in focus mode, back after")
    ctx.close()


def check_states(browser):
    ctx, page = new_page(browser, 1280)

    print("  14. A worker without the feature: told to update, nothing asked")
    page.goto(f"{BASE}/workers/wrk_old")
    page.wait_for_selector("[data-testid=explorer-blocked]")
    assert page.inner_text("[data-testid=explorer-blocked-text]") == "Update this worker to browse files"
    page.wait_for_timeout(500)
    assert requests_for("wrk_old") == []
    print("  ✓ Update this worker to browse files; no request sent")

    print("  15. Stuck")
    page.goto(f"{BASE}/workers/wrk_stuck")
    page.wait_for_selector("[data-testid=explorer-error]")
    assert page.inner_text("[data-testid=explorer-error-text]") == STUCK_TEXT
    assert page.get_attribute("[data-testid=explorer-error]", "data-code") == "files_stuck"
    # Retrying cannot help until the blocked reads end.
    assert page.locator("[data-testid=explorer-error-retry]").count() == 0
    assert page.locator("[data-testid=explorer-error] button:has-text('Try again')").count() == 0
    print("  ✓ files_stuck in the spec's words, with no Try again")

    print("  16. Offline")
    page.goto(f"{BASE}/workers/wrk_offline02")
    page.wait_for_selector("[data-testid=explorer-blocked]")
    assert "offline" in page.inner_text("[data-testid=explorer-blocked-text]")
    assert requests_for("wrk_offline02") == []
    print("  ✓ Offline says so and asks nothing")
    ctx.close()


def check_markdown(browser):
    print("  M. Markdown renders; links open files in tabs; the file is in the address")
    ctx, page = new_page(browser, 1440, 900)
    page.goto(f"{BASE}/workers/wrk_files#file={SHOP}/GUIDE.md")
    page.wait_for_selector("[data-testid=md-rendered]")
    assert page.get_attribute("[data-testid=file-preview]", "data-variant") == "pane"
    assert page.locator("[data-testid=file-tab]").count() == 1
    assert page.inner_text("[data-testid=md-rendered] h1") == "Guide"
    assert page.locator("[data-testid=md-rendered] table").count() == 1
    assert page.locator("[data-testid=md-code-block]").count() == 1
    # Safe by construction: raw HTML is dropped, images and odd schemes are not followed.
    assert page.evaluate("window.__md_script") is None
    assert page.locator("[data-testid=md-rendered] script").count() == 0
    assert page.locator("[data-testid=md-image]").count() == 1
    assert page.locator("[data-testid=md-rendered] img").count() == 0
    assert page.locator("[data-testid=md-link-blocked]").count() == 1
    ext = page.locator("[data-testid=md-link-external]")
    assert ext.get_attribute("target") == "_blank" and "noopener" in ext.get_attribute("rel")
    assert page.get_attribute("[data-testid=md-link-file]", "data-path") == f"{SHOP}/docs/plan.md"
    # Source and back.
    show_source(page)
    assert page.text_content("[data-testid=preview-code]") == GUIDE
    page.click("[data-testid=preview-view-rendered]")
    page.wait_for_selector("[data-testid=md-rendered]")

    # An in-page link scrolls to its heading.
    before = page.evaluate("document.querySelector('[data-testid=preview-body]').scrollTop")
    page.click("[data-testid=md-link-anchor]")
    wait_until(
        lambda: page.evaluate("document.querySelector('[data-testid=preview-body]').scrollTop") > before,
        "scrolled to the heading",
    )

    # A file link opens a second tab and keeps the first.
    page.click("[data-testid=md-link-file]")
    page.wait_for_selector("[data-testid=file-tab][data-path$='docs/plan.md'][data-active=true]")
    assert page.locator("[data-testid=file-tab]").count() == 2
    assert page.inner_text("[data-testid=md-rendered] h1") == "Plan"
    assert page.evaluate("location.hash") == "#file=" + urllib.parse.quote(f"{SHOP}/docs/plan.md", safe="")
    assert "file=" not in page.evaluate("location.search"), "the path is in the fragment, not the query"
    # The link back goes up a folder and lands on the heading.
    page.click("[data-testid=md-link-file]")
    page.wait_for_selector("[data-testid=file-tab][data-path$='GUIDE.md'][data-active=true]")
    assert page.locator("[data-testid=file-tab]").count() == 2, "an open file is reused, not duplicated"
    wait_until(
        lambda: page.evaluate("document.querySelector('[data-testid=preview-body]').scrollTop") > 0,
        "the linked heading was scrolled to",
    )

    # Closing a tab shows its neighbour; the address follows.
    page.click("[data-testid=file-tab][data-path$='GUIDE.md'] [data-testid=file-tab-close]")
    page.wait_for_selector("[data-testid=file-tab][data-path$='docs/plan.md'][data-active=true]")
    assert "plan.md" in page.evaluate("location.hash")
    page.reload()
    page.wait_for_selector("[data-testid=md-rendered]")
    assert page.inner_text("[data-testid=md-rendered] h1") == "Plan", "the address reopens the file"

    # Closing the last tab closes the pane and clears the address.
    page.click("[data-testid=file-tab-close]")
    page.wait_for_selector("[data-testid=file-pane]", state="detached")
    wait_until(lambda: page.evaluate("location.hash") == "", "the address was cleared")

    # The pane's width: drag the handle, then the keys; it is remembered.
    page.goto(f"{BASE}/workers/wrk_files#file={SHOP}/docs/plan.md")
    page.wait_for_selector("[data-testid=file-pane-resizer]")
    handle = page.locator("[data-testid=file-pane-resizer]")
    start = int(handle.get_attribute("aria-valuenow"))
    handle.focus()
    page.keyboard.press("ArrowLeft")
    assert int(handle.get_attribute("aria-valuenow")) > start
    for _ in range(30):
        page.keyboard.press("ArrowLeft")
    assert int(handle.get_attribute("aria-valuenow")) == 75, "capped at three quarters"
    for _ in range(30):
        page.keyboard.press("ArrowRight")
    assert int(handle.get_attribute("aria-valuenow")) == 25, "never under a quarter"
    stored = page.evaluate("localStorage.getItem('ro.workspace.filePane.width')")
    assert stored is not None and abs(float(stored) - 0.25) < 0.001
    print("  ✓ Rendered and source views; unsafe links and HTML are inert; links open tabs; #file= and the width persist")
    ctx.close()


def check_narrow(browser):
    for w, h in ((800, 800), (390, 844)):
        print(f"  17. {w} px: the Files button opens a drawer")
        ctx, page = new_page(browser, w, h)
        page.goto(f"{BASE}/workers/wrk_files")
        page.wait_for_selector(".xterm")
        assert page.locator("[data-testid=explorer-panel]").count() == 0
        assert not page.is_visible("[data-testid=explorer-toggle]")
        no_sideways_scroll(page, f"{w}px closed")
        page.click("[data-testid=files-button]")
        page.wait_for_selector("[data-testid=explorer-drawer] [data-testid=tree-item][data-name='README.md']")
        drawer = page.locator("[data-testid=explorer-drawer]").bounding_box()
        assert drawer["x"] == 0 and drawer["y"] == 0 and abs(drawer["height"] - h) < 1, drawer
        assert drawer["width"] <= w, drawer
        no_sideways_scroll(page, f"{w}px drawer")
        page.keyboard.press("Escape")
        page.wait_for_selector("[data-testid=explorer-drawer]", state="detached")
        page.click("[data-testid=files-button]")
        row(page, "README.md").click()
        page.wait_for_selector("[data-testid=explorer-drawer]", state="detached")
        page.wait_for_selector("[data-testid=md-rendered]")
        show_source(page)
        page.wait_for_selector("[data-testid=preview-code]")
        assert page.locator("[data-testid=file-preview]").get_attribute("data-variant") == "overlay"
        assert page.locator(".xterm").count() == 1
        no_sideways_scroll(page, f"{w}px preview")
        page.keyboard.press("Escape")
        page.wait_for_selector("[data-testid=file-preview]", state="detached")
        print(f"  ✓ {w} px: full-height drawer; a file opens the preview and closes the drawer; no sideways scroll")
        ctx.close()


def main():
    seed()
    server = http.server.ThreadingHTTPServer(("127.0.0.1", MOCK_PORT), mock.MockControlPlaneHandler)
    threading.Thread(target=server.serve_forever, daemon=True).start()
    threading.Thread(target=run_stream_server, daemon=True).start()
    if not stream_up.wait(10):
        sys.exit(f"The stream server could not listen on 127.0.0.1:{STREAM_PORT}")
    web_dir = os.path.abspath(os.path.join(os.path.dirname(__file__), ".."))
    # Proxies the build's /api/v1 to this test's mock, and puts it back on exit.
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
            check_desktop(browser)
            check_states(browser)
            check_markdown(browser)
            check_narrow(browser)
            browser.close()
        print("ALL FILE BROWSER CHECKS PASSED")
    finally:
        try:
            os.killpg(web.pid, signal.SIGTERM)
            web.wait(timeout=5)
        except Exception:
            os.killpg(web.pid, signal.SIGKILL)


if __name__ == "__main__":
    main()
