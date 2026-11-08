"""The context slot in the workspace (D-069, spec 2026-11-03-context-slot-design.md §4.6, task C6).

The control plane is the workspace test's mock, with the context routes added
here: POST /api/v1/workers/{id}/context stores a file in the mock's listing of
the slot, DELETE removes it, and some names answer a refusal instead. Terminal
streams go to a local WebSocket server that records the frames the page sends,
so the test can check what Insert typed.

Build first (`pnpm build` in apps/web), then `python3 tests/test_context_slot_ui.py`.
"""

import asyncio
import copy
import datetime
import hashlib
import http.server
import json
import os
import signal
import subprocess
import sys
import threading
import time
import urllib.request
from urllib.parse import parse_qs, urlparse

from playwright.sync_api import sync_playwright
from websockets.asyncio.server import serve

sys.path.insert(0, os.path.dirname(__file__))
import test_full_width_ui as width  # noqa: E402
import test_workspace_ui as mock  # noqa: E402

MOCK_PORT = 8097
WEB_PORT = 3098
STREAM_PORT = 8096
BASE = f"http://127.0.0.1:{WEB_PORT}"

HOME = "/home/ro-agent"
ROOT = f"{HOME}/projects"
SHOP = f"{ROOT}/shop-api"
FULL = f"{ROOT}/full-app"
SLOT = ".ro-context"
MiB = 1024 * 1024

SENSITIVE_TEXT = "This file may hold passwords or keys, and every agent in this folder can read it. Add it anyway?"
NOT_SUPPORTED_TEXT = "Update this worker to add files"
SLOT_FULL_TEXT = (
    "This project's context folder is full: at most 100 files and 200 MiB. Delete a file first."
)
PROXY_TOO_LARGE_TEXT = "A proxy in front of Run Control refused this size: see the install guide."
TIMEOUT_TEXT = "The worker did not answer in time. The file may have been stored, so the list was refreshed."
DROPPED_TEXT = "The upload was refused or the connection dropped. Try again."
BUSY_TEXT = "The worker is taking another file. Try again in a moment."

lock = threading.Lock()
uploads = []  # each POST: worker, directory, name, allow, size, started, ended, answer
removals = []  # each DELETE: worker, directory, name
cancelled = threading.Event()
release = threading.Event()  # lets hold.bin's answer go
stall_listing = threading.Event()
listing_entered = threading.Event()
release_listing = threading.Event()
listing_requests = []


# ---- the mock's data ----------------------------------------------------------------


def entry(name, folder, kind="file", size=120, **over):
    e = {
        "name": name,
        "path": f"{folder}/{name}",
        "kind": kind,
        "size": size if kind == "file" else None,
        "modified_at": "2026-11-06T10:00:00Z",
        "git": None,
        "ignored": False,
        "sensitive": False,
        "outside_root": False,
        "changed_inside": False,
        "invalid_name": False,
    }
    e.update(over)
    return e


def listing(path, entries, parent=None):
    return {"path": path, "root": ROOT, "parent": parent, "git": None, "entries": entries, "truncated": False}


def slot_entries(wid, folder):
    key = (wid, f"{folder}/{SLOT}")
    current = mock.files_listings.get(key)
    if current is None:
        current = listing(f"{folder}/{SLOT}", [entry(".gitignore", f"{folder}/{SLOT}", size=2, ignored=True)], parent=folder)
        mock.files_listings[key] = current
    return current["entries"]


def store(wid, folder, name, size):
    """Stores a file as the worker does: never over another, so spec.pdf then spec-2.pdf."""
    entries = slot_entries(wid, folder)
    names = {e["name"] for e in entries}
    stem, dot, ext = name.rpartition(".")
    if not dot:
        stem, ext = name, ""
    final, n = name, 2
    while final in names:
        final = f"{stem}-{n}{dot}{ext}"
        n += 1
    entries.append(entry(final, f"{folder}/{SLOT}", size=size, ignored=True))
    return {
        "path": f"{folder}/{SLOT}/{final}",
        "relative_path": f"{SLOT}/{final}",
        "name": final,
        "size": size,
        "sha256": hashlib.sha256(b"x" * size).hexdigest(),
    }


def seed():
    base = copy.deepcopy(mock.workers_db[0])
    base.update(
        id="wrk_ctx",
        display_name="ctx-box",
        host_name="ctx-box",
        name=None,
        worker_version="v0.7.0",
        file_browser=True,
        context_slot=True,
        max_terminal_sessions=3,
        projects={"root": ROOT, "truncated": False, "items": [{"path": SHOP, "git": True}]},
    )
    base["capabilities"] = dict(
        base["capabilities"],
        agents=["claude-code", "codex"],
        features=["pty", "tmux", "parallel_terminals", "file_browser", "context_slot"],
    )
    old = copy.deepcopy(base)
    old.update(id="wrk_ctxold", display_name="old-box", host_name="old-box", context_slot=False)
    full = copy.deepcopy(base)
    full.update(id="wrk_ctxfull", display_name="full-box", host_name="full-box")
    mock.workers_db.extend([base, old, full])

    def main_session(wid, folder):
        return [{
            "id": f"tsess_{wid}",
            "tmux_name": "ro-main",
            "slot": "main",
            "agent_type": "claude-code",
            "workspace_dir": folder,
            "status": "running",
            "started_at": "2026-11-06T08:00:05Z",
            "ended_at": None,
        }]

    mock.sessions_db["wrk_ctx"] = main_session("wrk_ctx", SHOP)
    mock.sessions_db["wrk_ctxold"] = main_session("wrk_ctxold", SHOP)
    mock.sessions_db["wrk_ctxfull"] = main_session("wrk_ctxfull", FULL)
    home = copy.deepcopy(base)
    home.update(id="wrk_ctxhome", display_name="home-box", host_name="home-box")
    mock.workers_db.append(home)
    home_session = main_session("wrk_ctxhome", ROOT)[0]
    home_session.update(slot="home", role="home", tmux_name="ro-home")
    mock.sessions_db["wrk_ctxhome"] = [home_session]

    L = mock.files_listings
    for wid, folder in (("wrk_ctx", SHOP), ("wrk_ctxold", SHOP), ("wrk_ctxfull", FULL)):
        L[(wid, folder)] = listing(folder, [entry("README.md", folder), entry(SLOT, folder, "directory", ignored=True)], parent=ROOT)
    slot_entries("wrk_ctx", SHOP).extend([
        entry(".upload-1a2b.part", f"{SHOP}/{SLOT}", size=999, ignored=True),
        entry("notes.md", f"{SHOP}/{SLOT}", size=2048, ignored=True),
        entry("locked.txt", f"{SHOP}/{SLOT}", size=10, ignored=True),
    ])
    # 200 MiB less 10 bytes: anything more is over the slot's cap.
    slot_entries("wrk_ctxfull", FULL).append(entry("huge.bin", f"{FULL}/{SLOT}", size=200 * MiB - 10, ignored=True))


# Answers by name; a list is used one per request with the last kept.
SCRIPT = {
    "busy-once.txt": [(409, "busy"), "store"],
    "busy-always.txt": [(409, "busy")],
    "timeout.bin": ["timeout"],
    "toolarge.bin": [(413, "too_large")],
    "proxy413.bin": ["proxy413"],
    "noperm.bin": [(403, "permission_denied", "open .ro-context: permission denied")],
    "server-sensitive.txt": ["sensitive-check"],
    "server-sensitive-mid.txt": ["sensitive-check"],
    "server-sensitive-long.txt": ["sensitive-check"],
    "server-sensitive-click.txt": ["sensitive-check"],
    "server-sensitive-pause.txt": ["sensitive-check"],
    "server-sensitive-text.txt": ["sensitive-check"],
    "slow.bin": ["slow"],
    "hold.bin": ["hold"],
    "id_rsa_hold": ["hold"],
    "hold2.bin": ["hold"],
}


class Handler(mock.MockControlPlaneHandler):
    def do_GET(self):
        parsed = urlparse(self.path)
        if (stall_listing.is_set() and parsed.path.endswith("/files")
                and ".ro-context" in parse_qs(parsed.query).get("path", [""])[0]):
            listing_requests.append(self.path)
            listing_entered.set()
            release_listing.wait(15)
        try:
            return super().do_GET()
        except (BrokenPipeError, ConnectionResetError):
            # A cancelled recovery listing has no browser waiting for its reply.
            pass

    def _problem(self, status, code, detail=None):
        self.send_response(status)
        self.send_header("Content-Type", "application/problem+json")
        self.end_headers()
        body = {"type": "about:blank", "title": code, "status": status, "code": code}
        if detail:
            body["detail"] = detail
        self.wfile.write(json.dumps(body).encode())

    def do_POST(self):
        parsed = urlparse(self.path)
        if not (parsed.path.startswith("/api/v1/workers/") and parsed.path.endswith("/context")):
            return super().do_POST()
        wid = parsed.path.split("/")[4]
        q = {k: v[0] for k, v in parse_qs(parsed.query).items()}
        started = time.time()
        body = self.rfile.read(int(self.headers.get("Content-Length") or 0))
        name, folder, allow = q.get("name", ""), q.get("directory", ""), q.get("allow_sensitive") == "1"
        record = {"worker": wid, "directory": folder, "name": name, "allow": allow, "size": len(body),
                  "started": started, "ended": None, "answer": None}
        with lock:
            uploads.append(record)
        steps = SCRIPT.get(name)
        step = "store"
        if steps:
            step = steps.pop(0) if len(steps) > 1 else steps[0]
        if name.startswith(".env") and not allow:
            step = (409, "confirm_sensitive", "a sensitive name")
        if step == "sensitive-check":
            step = "store" if allow else (409, "confirm_sensitive", "a sensitive name")
        try:
            if step == "hold":
                release.wait(15)
                step = "store"
            if step == "slow":
                # Held until the page cancels; then the answer goes nowhere.
                cancelled.wait(15)
                time.sleep(0.2)
                step = "store"
            if step == "store":
                with lock:
                    stored = store(wid, folder, name, len(body))
                self.send_response(201)
                self.send_header("Content-Type", "application/json")
                self.end_headers()
                self.wfile.write(json.dumps(stored).encode())
                record["answer"] = 201
            elif step == "timeout":
                with lock:
                    store(wid, folder, name, len(body))
                self._problem(504, "worker_timeout", "the worker did not answer in time")
                record["answer"] = 504
            elif step == "proxy413":
                self.send_response(413)
                self.send_header("Content-Type", "text/html")
                self.end_headers()
                self.wfile.write(b"<html><body>413 Request Entity Too Large</body></html>")
                record["answer"] = 413
            else:
                self._problem(*step)
                record["answer"] = step[0]
        except (BrokenPipeError, ConnectionResetError):
            record["answer"] = "gone"
        record["ended"] = time.time()

    def do_DELETE(self):
        parsed = urlparse(self.path)
        if not (parsed.path.startswith("/api/v1/workers/") and parsed.path.endswith("/context")):
            self.send_response(404)
            self.end_headers()
            return
        wid = parsed.path.split("/")[4]
        q = {k: v[0] for k, v in parse_qs(parsed.query).items()}
        name, folder = q.get("name", ""), q.get("directory", "")
        with lock:
            removals.append({"worker": wid, "directory": folder, "name": name})
        if name == "locked.txt":
            return self._problem(403, "permission_denied", "remove: permission denied")
        with lock:
            entries = slot_entries(wid, folder)
            entries[:] = [e for e in entries if e["name"] != name]
        self.send_response(204)
        self.end_headers()


# ---- terminal streams ----------------------------------------------------------------

frames = []  # (stream path, bytes) the page sent
stream_up = threading.Event()


def run_stream_server():
    async def hold(conn):
        try:
            async for msg in conn:
                if isinstance(msg, bytes):
                    with lock:
                        frames.append((conn.request.path, msg))
        except Exception:
            pass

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


def typed(session_id):
    """What the page typed into a session: its input frames (tag 0x01), joined."""
    with lock:
        return b"".join(m[1:] for (p, m) in frames if session_id in p and m[:1] == b"\x01")


# ---- helpers ---------------------------------------------------------------------------


def new_page(browser, w, h=800):
    ctx = browser.new_context(viewport={"width": w, "height": h}, extra_http_headers={"Cookie": "ro_session=valid_session"})
    ctx.add_init_script(REDIRECT_STREAM)
    return ctx, ctx.new_page()


def ctx_row(page, name):
    return page.locator(f"[data-testid=context-row][data-name='{name}']")


def upload(page, name, data=b"hello", scope="[data-testid=file-explorer]"):
    page.locator(f"{scope} [data-testid=context-file-input]").set_input_files(
        files=[{"name": name, "mimeType": "application/octet-stream", "buffer": data}]
    )


def posts(name):
    with lock:
        return [u for u in uploads if u["name"] == name]


def wait_until(check, what, timeout=10):
    deadline = time.time() + timeout
    while not check():
        assert time.time() < deadline, what
        time.sleep(0.05)


def no_sideways_scroll(page, what):
    overflow = page.evaluate("document.documentElement.scrollWidth - window.innerWidth")
    assert overflow <= 0, f"{what}: {overflow}px of horizontal scroll"


def drop(page, selector, names):
    dt = page.evaluate_handle(
        """(names) => { const dt = new DataTransfer();
             for (const n of names) dt.items.add(new File(['dropped ' + n], n, {type: 'text/plain'}));
             return dt; }""",
        names,
    )
    page.dispatch_event(selector, "dragenter", {"dataTransfer": dt})
    page.dispatch_event(selector, "dragover", {"dataTransfer": dt})
    return dt


def upload_text(page, name):
    return page.inner_text(f"[data-testid=context-upload][data-name='{name}'] [data-testid=context-upload-text]")


# ---- the checks ------------------------------------------------------------------------


def check_desktop(browser):
    ctx, page = new_page(browser, 1280)
    ctx.grant_permissions(["clipboard-read", "clipboard-write"], origin=BASE)
    page.goto(f"{BASE}/workers/wrk_ctx")
    page.wait_for_selector(".xterm")
    session = "tsess_wrk_ctx"
    wait_until(lambda: any(session in p for (p, _) in frames), "the terminal opened its stream")

    print("  1. The section: the tab's folder's files, above the tree; .gitignore and part files hidden")
    page.wait_for_selector("[data-testid=context-row][data-name='notes.md']")
    names = page.locator("[data-testid=context-row-name]").all_inner_texts()
    assert names == ["notes.md", "locked.txt"], names
    assert ctx_row(page, "notes.md").locator("[data-testid=context-row-size]").inner_text() == "2 KiB"
    section = page.locator("[data-testid=context-section]").bounding_box()
    tree = page.locator("[data-testid=file-tree]").bounding_box()
    assert section["y"] + section["height"] <= tree["y"] + 1, "the section is above the files"
    assert page.locator("[data-testid=context-row-name]").evaluate_all("els => els.every(e => e.tagName === 'BDI')")
    print("  ✓ notes.md (2 KiB) and locked.txt, over the tree; names isolated")

    print("  2. + picks a file: it is sent, listed and marked; the focus stays on + (D-073)")
    # As after a click on +: the focus is on it (a hidden input takes the file).
    page.focus("[data-testid=file-explorer] [data-testid=context-add-button]")
    upload(page, "spec.pdf", b"%PDF-1.7 tiny")
    page.wait_for_selector("[data-testid=context-row][data-name='spec.pdf'][data-marked]")
    sent = posts("spec.pdf")
    assert len(sent) == 1 and sent[0]["directory"] == SHOP and sent[0]["size"] == 13 and not sent[0]["allow"], sent
    time.sleep(0.5)
    assert focused(page) == "context-add-button", focused(page)
    print("  ✓ POST with the folder and 13 bytes; the row is marked; nothing moved the focus")

    print("  3. Insert, by key: the path goes to the terminal as a paste, and no Enter")
    # The owner moves to it on purpose (Tab, or here directly).
    ctx_row(page, "spec.pdf").locator("[data-testid=context-insert]").focus()
    before = typed(session)
    page.keyboard.press("Enter")
    wait_until(lambda: typed(session) != before, "Insert typed something")
    time.sleep(0.3)
    got = typed(session)[len(before):]
    assert got == b".ro-context/spec.pdf", got
    assert page.evaluate("document.activeElement?.classList.contains('xterm-helper-textarea')"), "the terminal has the focus"
    print("  ✓ the terminal got exactly .ro-context/spec.pdf, no \\r; focus moved to it")

    print("  4. The same name again is stored beside it, never over it")
    upload(page, "spec.pdf", b"second")
    page.wait_for_selector("[data-testid=context-row][data-name='spec-2.pdf']")
    assert ctx_row(page, "spec.pdf").count() == 1
    print("  ✓ spec.pdf, then spec-2.pdf")

    print("  5. Copy path gives the full path")
    ctx_row(page, "notes.md").hover()
    ctx_row(page, "notes.md").locator("[data-testid=context-copy-path]").click()
    assert page.evaluate("navigator.clipboard.readText()") == f"{SHOP}/{SLOT}/notes.md"
    print("  ✓ the absolute path is on the clipboard")

    print("  6. Several files go one after another")
    page.locator("[data-testid=file-explorer] [data-testid=context-file-input]").set_input_files(
        files=[{"name": n, "mimeType": "text/plain", "buffer": n.encode() * 50} for n in ("a.txt", "b.txt", "c.txt")]
    )
    for n in ("a.txt", "b.txt", "c.txt"):
        page.wait_for_selector(f"[data-testid=context-row][data-name='{n}']")
    a, b, c = posts("a.txt")[0], posts("b.txt")[0], posts("c.txt")[0]
    assert a["ended"] <= b["started"] and b["ended"] <= c["started"], (a, b, c)
    print("  ✓ a.txt, b.txt and c.txt, each sent after the one before was answered")

    print("  7. Delete asks first, then removes it")
    ctx_row(page, "notes.md").hover()
    ctx_row(page, "notes.md").locator("[data-testid=context-delete]").click()
    page.wait_for_selector("[data-testid=context-delete-dialog]")
    assert "notes.md" in page.inner_text("[data-testid=context-delete-dialog]")
    assert not any(r["name"] == "notes.md" for r in removals), "nothing removed before the confirmation"
    page.click("[data-testid=context-delete-confirm]")
    page.wait_for_selector("[data-testid=context-row][data-name='notes.md']", state="detached")
    assert removals[-1] == {"worker": "wrk_ctx", "directory": SHOP, "name": "notes.md"}, removals
    ctx_row(page, "locked.txt").hover()
    ctx_row(page, "locked.txt").locator("[data-testid=context-delete]").click()
    page.click("[data-testid=context-delete-confirm]")
    page.wait_for_selector("[data-testid=context-delete-error]")
    assert page.inner_text("[data-testid=context-delete-error]") == (
        "The worker's user is not allowed to write in this folder."
    )
    page.keyboard.press("Escape")
    page.wait_for_selector("[data-testid=context-delete-dialog]", state="detached")
    assert ctx_row(page, "locked.txt").count() == 1
    print("  ✓ a confirmation, then DELETE and the row goes; a refusal is said in the dialog")

    print("  8. A sensitive name asks before anything is sent")
    upload(page, ".env.prod", b"SECRET=1")
    page.wait_for_selector("[data-testid=context-sensitive-dialog]")
    time.sleep(0.5)  # the buttons ignore clicks for 400 ms after a new file shows
    assert SENSITIVE_TEXT in page.inner_text("[data-testid=context-sensitive-dialog]")
    time.sleep(0.3)
    assert posts(".env.prod") == [], "nothing sent before the answer"
    page.click("[data-testid=context-sensitive-cancel]")
    page.wait_for_selector("[data-testid=context-sensitive-dialog]", state="detached")
    time.sleep(0.3)
    assert posts(".env.prod") == []
    upload(page, ".env.prod", b"SECRET=1")
    page.wait_for_selector("[data-testid=context-sensitive-dialog]")
    time.sleep(0.5)
    page.click("[data-testid=context-sensitive-confirm]")
    page.wait_for_selector("[data-testid=context-row][data-name='.env.prod']")
    assert [p["allow"] for p in posts(".env.prod")] == [True]
    # A name the worker calls sensitive where this page's list did not: asked then.
    upload(page, "server-sensitive.txt")
    page.wait_for_selector("[data-testid=context-sensitive-dialog]")
    time.sleep(0.5)  # the buttons ignore clicks for 400 ms after a new file shows
    page.click("[data-testid=context-sensitive-confirm]")
    page.wait_for_selector("[data-testid=context-row][data-name='server-sensitive.txt']")
    assert [p["allow"] for p in posts("server-sensitive.txt")] == [False, True]
    print("  ✓ Don't add sends nothing; Add anyway sends allow_sensitive=1; the worker's own question too")

    print("  9. Busy: tried once more after a second, then said")
    upload(page, "busy-once.txt")
    page.wait_for_selector("[data-testid=context-row][data-name='busy-once.txt']")
    once = posts("busy-once.txt")
    assert len(once) == 2 and once[1]["started"] - once[0]["ended"] >= 0.9, once
    upload(page, "busy-always.txt")
    page.wait_for_selector("[data-testid=context-upload][data-name='busy-always.txt'][data-state=failed]")
    assert len(posts("busy-always.txt")) == 2
    assert upload_text(page, "busy-always.txt") == BUSY_TEXT
    print("  ✓ busy once: stored on the second try; busy twice: two tries, then the sentence")

    print("  10. Each refusal in its own words")
    upload(page, "toolarge.bin")
    page.wait_for_selector("[data-testid=context-upload][data-name='toolarge.bin'][data-state=failed]")
    assert upload_text(page, "toolarge.bin") == "The limit is 50 MiB a file."
    assert page.locator("[data-testid=context-upload][data-name='toolarge.bin'] [data-testid=context-upload-retry]").count() == 0
    upload(page, "proxy413.bin")
    page.wait_for_selector("[data-testid=context-upload][data-name='proxy413.bin'][data-state=failed]")
    assert upload_text(page, "proxy413.bin") == PROXY_TOO_LARGE_TEXT
    upload(page, "noperm.bin")
    page.wait_for_selector("[data-testid=context-upload][data-name='noperm.bin'][data-state=failed]")
    assert page.inner_text("[data-testid=context-upload][data-name='noperm.bin'] [data-testid=context-upload-detail]") == (
        "open .ro-context: permission denied"
    )
    print("  ✓ too large (no retry), a proxy's 413, permission denied with the worker's words")

    print("  11. A timeout lists again and offers no retry, since the file may be there")
    upload(page, "timeout.bin")
    page.wait_for_selector("[data-testid=context-upload][data-name='timeout.bin'][data-state=failed]")
    assert upload_text(page, "timeout.bin") == TIMEOUT_TEXT
    page.wait_for_selector("[data-testid=context-row][data-name='timeout.bin']")
    assert page.locator("[data-testid=context-upload][data-name='timeout.bin'] [data-testid=context-upload-retry]").count() == 0
    print("  ✓ the file shows in the list; no Try again")

    print("  12. A dropped connection: the worker is asked about, then refused-or-dropped, with Retry")
    page.route("**/api/v1/workers/wrk_ctx/context?*name=drop.bin*", lambda route: route.abort())
    upload(page, "drop.bin")
    page.wait_for_selector("[data-testid=context-upload][data-name='drop.bin'][data-state=failed]")
    assert upload_text(page, "drop.bin") == DROPPED_TEXT
    page.unroute("**/api/v1/workers/wrk_ctx/context?*name=drop.bin*")
    page.click("[data-testid=context-upload][data-name='drop.bin'] [data-testid=context-upload-retry]")
    page.wait_for_selector("[data-testid=context-row][data-name='drop.bin']")
    print("  ✓ the sentence for both cases; Try again sends it")

    print("  12b. Cancel during stalled recovery releases the upload queue")
    listing_entered.clear()
    release_listing.clear()
    listing_requests.clear()
    release.clear()
    SCRIPT["after-recovery.txt"] = ["hold"]
    stall_listing.set()
    page.evaluate("window.dispatchEvent(new Event('focus'))")
    wait_until(lambda: page.wait_for_timeout(50) or listing_entered.is_set(), "first listing started")

    def drop_and_stall(route):
        stall_listing.set()
        route.abort("connectionreset")

    page.route("**/api/v1/workers/wrk_ctx/context?*name=stall-recovery.bin*", drop_and_stall)
    try:
        upload(page, "stall-recovery.bin")
        wait_until(lambda: page.wait_for_timeout(50) or len(listing_requests) >= 2, "recovery listing started")
        upload(page, "after-recovery.txt")
        page.click("[data-testid=context-upload][data-name='stall-recovery.bin'] [data-testid=context-upload-cancel]")
        page.wait_for_selector("[data-testid=context-upload][data-name='stall-recovery.bin'][data-state=cancelled]", timeout=6000)
        page.wait_for_selector("[data-testid=context-list-error]", timeout=6000)
        wait_until(lambda: len(posts("after-recovery.txt")) == 1, "queued upload proceeds after cancel", timeout=6)
    finally:
        stall_listing.clear()
        release_listing.set()
        release.set()
        page.unroute("**/api/v1/workers/wrk_ctx/context?*name=stall-recovery.bin*")
    page.wait_for_selector("[data-testid=context-row][data-name='after-recovery.txt']")
    print("  ✓ Cancel finishes and the queued upload starts while the listing is still stalled")

    print("  13. Cancel ends an upload in progress")
    cancelled.clear()
    upload(page, "slow.bin", b"z" * 4096)
    page.wait_for_selector("[data-testid=context-upload][data-name='slow.bin'][data-state=uploading]")
    page.locator(".xterm-helper-textarea").evaluate("""el => {
      const data = new DataTransfer(); data.items.add(new File(['x'], 'during-upload.txt'));
      el.dispatchEvent(new ClipboardEvent('paste', {bubbles:true, cancelable:true, clipboardData:data}));
    }""")
    page.wait_for_selector("[data-testid=context-paste-unavailable]", timeout=3000)
    assert "upload" in page.inner_text("[data-testid=context-paste-unavailable]").lower()
    assert not posts("during-upload.txt")
    page.click("[data-testid=context-upload][data-name='slow.bin'] [data-testid=context-upload-cancel]")
    page.wait_for_selector("[data-testid=context-upload][data-name='slow.bin'][data-state=cancelled]")
    cancelled.set()
    print("  ✓ Cancel: the row says Cancelled")

    print("  14. Drag a file onto the terminal: the overlay names the folder, the drop sends it")
    drop(page, "[data-testid=agent-panel]", ["dropped.txt"])
    page.wait_for_selector("[data-testid=context-drop-overlay]")
    assert page.inner_text("[data-testid=context-drop-overlay]") == "Add to shop-api's context"
    dt = drop(page, "[data-testid=agent-panel]", ["dropped.txt"])
    page.dispatch_event("[data-testid=agent-panel]", "drop", {"dataTransfer": dt})
    page.wait_for_selector("[data-testid=context-drop-overlay]", state="detached")
    page.wait_for_selector("[data-testid=context-row][data-name='dropped.txt']")
    assert posts("dropped.txt")[0]["size"] == len(b"dropped dropped.txt")
    print("  ✓ Add to shop-api's context; dropped.txt stored")

    print("  15. With the Explorer hidden, a drop shows its progress and Insert over the terminal")
    page.click("[data-testid=explorer-close]")
    page.wait_for_selector("[data-testid=explorer-panel]", state="detached")
    dt = drop(page, "[data-testid=agent-panel]", ["hidden.txt"])
    page.dispatch_event("[data-testid=agent-panel]", "drop", {"dataTransfer": dt})
    page.wait_for_selector("[data-testid=context-strip-stored]")
    # A drop leaves the focus where it was: Insert waits for a click.
    assert page.evaluate("document.activeElement?.dataset.testid") != "context-strip-insert"
    before = typed(session)
    page.click("[data-testid=context-strip-insert]")
    wait_until(lambda: typed(session) != before, "the strip's Insert typed")
    time.sleep(0.3)
    assert typed(session)[len(before):] == b".ro-context/hidden.txt"
    page.wait_for_selector("[data-testid=context-strip]", state="detached")
    print("  ✓ the strip says it was added; Insert typed .ro-context/hidden.txt")

    print("  15b. A file pasted in the terminal is uploaded; text paste remains terminal input")
    before = typed(session)
    page.locator(".xterm-helper-textarea").evaluate("""el => {
      const data = new DataTransfer();
      data.items.add(new File(['clipboard file'], 'clipboard.txt', {type:'text/plain'}));
      el.dispatchEvent(new ClipboardEvent('paste', {bubbles:true, cancelable:true, clipboardData:data}));
    }""")
    wait_until(lambda: bool(posts("clipboard.txt")), "clipboard file uploaded")
    assert posts("clipboard.txt")[0]["directory"] == SHOP
    assert posts("clipboard.txt")[0]["size"] == len(b"clipboard file")
    wait_until(lambda: bool(posts("clipboard.txt")) and posts("clipboard.txt")[0]["ended"] is not None, "clipboard upload finished")
    page.wait_for_timeout(300)
    assert page.evaluate("document.activeElement?.classList.contains('xterm-helper-textarea')"), "pasted upload stole terminal focus"
    assert typed(session) == before, "pasting a file must not type into the terminal"
    page.locator(".xterm-helper-textarea").evaluate("""el => {
      const data = new DataTransfer(); data.setData('text/plain', 'ordinary clipboard text');
      el.dispatchEvent(new ClipboardEvent('paste', {bubbles:true, cancelable:true, clipboardData:data}));
    }""")
    wait_until(lambda: typed(session)[len(before):] == b"ordinary clipboard text", "text paste reaches terminal")
    before_uploads = len(uploads)
    page.locator(".xterm-helper-textarea").evaluate("""el => {
      const data = new DataTransfer();
      data.items.add(new File(['image'], 'image.png', {type:'image/png'}));
      el.dispatchEvent(new ClipboardEvent('paste', {bubbles:true, cancelable:true, clipboardData:data}));
    }""")
    wait_until(lambda: len(uploads) > before_uploads, "clipboard screenshot uploaded")
    with lock:
        screenshot = uploads[-1]
    assert screenshot["name"].startswith("pasted-") and screenshot["name"].endswith(".png"), screenshot
    assert screenshot["size"] == len(b"image") and screenshot["directory"] == SHOP
    wait_until(lambda: screenshot["ended"] is not None, "screenshot transfer finished")
    page.wait_for_timeout(300)
    page.locator(".xterm-helper-textarea").evaluate("""el => {
      for (const name of ['rapid-a.txt', 'rapid-b.txt']) {
        const data = new DataTransfer(); data.items.add(new File([name], name));
        el.dispatchEvent(new ClipboardEvent('paste', {bubbles:true, cancelable:true, clipboardData:data}));
      }
    }""")
    page.wait_for_selector("[data-testid=context-paste-unavailable]")
    assert "Paste again" in page.inner_text("[data-testid=context-paste-unavailable]")
    wait_until(lambda: bool(posts("rapid-a.txt")) and posts("rapid-a.txt")[0]["ended"] is not None, "first rapid paste uploaded")
    page.wait_for_timeout(300)
    assert not posts("rapid-b.txt")
    page.locator(".xterm-helper-textarea").evaluate("""el => {
      const data = new DataTransfer(); data.items.add(new File(['b'], 'rapid-b.txt'));
      el.dispatchEvent(new ClipboardEvent('paste', {bubbles:true, cancelable:true, clipboardData:data}));
    }""")
    wait_until(lambda: bool(posts("rapid-b.txt")), "second rapid paste retried")
    print("  ✓ clipboard file and screenshot uploaded; text paste is unchanged")
    ctx.close()


def focused(page):
    return page.evaluate(
        "(() => { const a = document.activeElement; return a?.dataset?.testid || (a?.classList.contains('xterm-helper-textarea') ? 'xterm' : a?.tagName); })()"
    )


def check_focus(browser):
    """The challenge's findings: the focus, the mark, held keys, a double click."""
    ctx, page = new_page(browser, 1280)
    page.goto(f"{BASE}/workers/wrk_ctx")
    page.wait_for_selector(".xterm")
    session = "tsess_wrk_ctx"
    wait_until(lambda: any(session in p for (p, _) in frames), "the terminal opened its stream")
    page.wait_for_selector("[data-testid=context-row]")

    print("  19. Typing in the terminal while an upload ends: the focus stays, nothing is inserted")
    page.click(".xterm")
    wait_until(lambda: focused(page) == "xterm", "the terminal has the focus")
    release.clear()
    upload(page, "hold.bin", b"h" * 100)
    page.wait_for_selector("[data-testid=context-upload][data-name='hold.bin'][data-state=uploading]")
    assert focused(page) == "xterm", focused(page)
    before = typed(session)
    page.keyboard.type("explain")
    release.set()
    page.wait_for_selector("[data-testid=context-row][data-name='hold.bin'][data-marked]")
    time.sleep(0.3)
    page.keyboard.type(" this")
    page.keyboard.press("Enter")
    wait_until(lambda: typed(session)[len(before):].endswith(b"\r"), "the prompt was sent")
    assert typed(session)[len(before):] == b"explain this\r", typed(session)[len(before):]
    assert focused(page) == "xterm", focused(page)
    print("  ✓ the agent got exactly 'explain this\\r'; the row is marked, the focus stayed in the terminal")

    print("  20. Enter held on Insert sends the path once, and no Enter")
    # As the owner who uses +: the focus is on it, not in the terminal.
    page.focus("[data-testid=file-explorer] [data-testid=context-add-button]")
    upload(page, "held.txt")
    page.wait_for_selector("[data-testid=context-row][data-name='held.txt']")
    ctx_row(page, "held.txt").locator("[data-testid=context-insert]").focus()
    before = typed(session)
    page.keyboard.down("Enter")
    for _ in range(3):
        page.keyboard.down("Enter")  # auto-repeat
    page.keyboard.up("Enter")
    time.sleep(0.4)
    assert typed(session)[len(before):] == b".ro-context/held.txt", typed(session)[len(before):]
    print("  ✓ .ro-context/held.txt and nothing after it")

    print("  21. The mark ends, and a row or strip shown again later takes no focus")
    # As the owner who uses +: the focus is on it, not in the terminal.
    page.focus("[data-testid=file-explorer] [data-testid=context-add-button]")
    upload(page, "later.txt")
    page.wait_for_selector("[data-testid=context-row][data-name='later.txt'][data-marked]")
    # As the owner who uses +: the focus is on it, not in the terminal.
    page.focus("[data-testid=file-explorer] [data-testid=context-add-button]")
    time.sleep(6.5)
    assert ctx_row(page, "later.txt").get_attribute("data-marked") is None
    page.click("[data-testid=explorer-close]")
    page.wait_for_selector("[data-testid=explorer-panel]", state="detached")
    time.sleep(0.5)
    assert page.locator("[data-testid=context-strip]").count() == 0, "no old notice over the terminal"
    page.click("[data-testid=explorer-toggle]")
    page.wait_for_selector("[data-testid=context-row][data-name='later.txt']")
    time.sleep(0.5)
    assert ctx_row(page, "later.txt").get_attribute("data-marked") is None
    assert focused(page) != "context-insert", focused(page)
    print("  ✓ unmarked after 6 s; hiding and showing the Explorer brings back no notice and moves no focus")

    print("  22. A double click on Add anyway answers for one file only")
    page.locator("[data-testid=file-explorer] [data-testid=context-file-input]").set_input_files(
        files=[{"name": n, "mimeType": "text/plain", "buffer": b"k"} for n in (".env.a", "id_rsa")]
    )
    page.wait_for_selector("[data-testid=context-sensitive-dialog]")
    time.sleep(0.5)
    assert ".env.a" in page.inner_text("[data-testid=context-sensitive-dialog]")
    page.dblclick("[data-testid=context-sensitive-confirm]")
    page.wait_for_selector("[data-testid=context-row][data-name='.env.a']")
    page.wait_for_selector("[data-testid=context-sensitive-dialog]")
    assert "id_rsa" in page.inner_text("[data-testid=context-sensitive-dialog]")
    time.sleep(0.5)
    page.click("[data-testid=context-sensitive-cancel]")
    page.wait_for_selector("[data-testid=context-sensitive-dialog]", state="detached")
    time.sleep(0.3)
    assert posts("id_rsa") == [], posts("id_rsa")
    print("  ✓ .env.a sent; id_rsa still asked about, then not sent")

    print("  23. A file of the owner's named .part is listed like any other")
    upload(page, "movie.part", b"m" * 10)
    page.wait_for_selector("[data-testid=context-row][data-name='movie.part']")
    assert ctx_row(page, ".upload-1a2b.part").count() == 0
    print("  ✓ movie.part shown; the worker's .upload-*.part still hidden")

    print("  24. A sensitive file dropped from the terminal mid-prompt: the dialog gives the focus back")
    page.click(".xterm")
    wait_until(lambda: focused(page) == "xterm", "the terminal has the focus")
    before = typed(session)
    page.keyboard.type("look at ")
    release.clear()
    dt = drop(page, "[data-testid=agent-panel]", ["id_rsa_hold"])
    page.dispatch_event("[data-testid=agent-panel]", "drop", {"dataTransfer": dt})
    page.wait_for_selector("[data-testid=context-sensitive-dialog]")
    assert page.is_disabled("[data-testid=context-sensitive-confirm]"), "disabled while it settles"
    time.sleep(0.5)
    page.click("[data-testid=context-sensitive-confirm]")
    page.wait_for_selector("[data-testid=context-sensitive-dialog]", state="detached")
    wait_until(lambda: focused(page) == "xterm", "the focus went back to the terminal")
    page.keyboard.type("it")
    release.set()
    page.wait_for_selector("[data-testid=context-row][data-name='id_rsa_hold']")
    time.sleep(0.3)
    page.keyboard.type(" please")
    page.keyboard.press("Enter")
    wait_until(lambda: typed(session)[len(before):].endswith(b"\r"), "the prompt was sent")
    assert typed(session)[len(before):] == b"look at it please\r", typed(session)[len(before):]
    assert focused(page) == "xterm", focused(page)
    print("  ✓ the agent got exactly 'look at it please\\r'; the dialog gave the focus back to the terminal")

    print("  26. Two sensitive files answered by keyboard while the first stores: keys stay in the dialog")
    page.click(".xterm")
    wait_until(lambda: focused(page) == "xterm", "the terminal has the focus")
    before = typed(session)
    page.keyboard.type("compare ")
    dt = drop(page, "[data-testid=agent-panel]", ["id_rsa_k1", ".env.k2"])
    page.dispatch_event("[data-testid=agent-panel]", "drop", {"dataTransfer": dt})
    page.wait_for_selector("[data-testid=context-sensitive-dialog]")
    assert page.locator("[data-testid=context-sensitive-dialog] [aria-label=Close]").count() == 0, "no X to press by accident"
    time.sleep(0.5)
    page.keyboard.press("Tab")
    assert focused(page) == "context-sensitive-confirm", focused(page)
    page.keyboard.press("Enter")
    page.wait_for_selector("[data-testid=context-row][data-name='id_rsa_k1']")
    time.sleep(0.3)
    assert page.is_visible("[data-testid=context-sensitive-dialog]") and ".env.k2" in page.inner_text("[data-testid=context-sensitive-dialog]")
    # The next file is asked with the focus on the safe answer.
    assert focused(page) == "context-sensitive-cancel", focused(page)
    time.sleep(0.3)
    page.keyboard.press("Escape")
    page.wait_for_selector("[data-testid=context-sensitive-dialog]", state="detached")
    wait_until(lambda: focused(page) == "xterm", "the focus went back to the terminal")
    page.keyboard.type("and fix")
    page.keyboard.press("Enter")
    wait_until(lambda: typed(session)[len(before):].endswith(b"\r"), "the prompt was sent")
    assert typed(session)[len(before):] == b"compare and fix\r", typed(session)[len(before):]
    assert posts(".env.k2") == []
    print("  ✓ no X; the focus stayed in the dialog (on Don't add) while id_rsa_k1 stored; Escape declined .env.k2; prompt intact")

    print("  27. Enter held on the last Add anyway: no Enter reaches the agent")
    page.click(".xterm")
    before = typed(session)
    page.keyboard.type("look at ")
    dt = drop(page, "[data-testid=agent-panel]", ["id_rsa_h"])
    page.dispatch_event("[data-testid=agent-panel]", "drop", {"dataTransfer": dt})
    page.wait_for_selector("[data-testid=context-sensitive-dialog]")
    time.sleep(0.5)
    page.keyboard.press("Tab")
    page.keyboard.down("Enter")
    for _ in range(3):
        page.keyboard.down("Enter")
    page.keyboard.up("Enter")
    page.wait_for_selector("[data-testid=context-sensitive-dialog]", state="detached")
    page.wait_for_selector("[data-testid=context-row][data-name='id_rsa_h']")
    time.sleep(0.4)
    assert typed(session)[len(before):] == b"look at ", typed(session)[len(before):]
    print("  ✓ the agent has 'look at ' and no \\r")

    print("  28. A file view closed mid-upload (the pane's close button) leaves the focus alone")
    page.click(".xterm")
    release.clear()
    upload(page, "hold2.bin", b"x" * 50)
    page.wait_for_selector("[data-testid=context-upload][data-name='hold2.bin'][data-state=uploading]")
    page.locator("[data-testid=tree-item][data-name='README.md'] [data-testid=tree-item-name]").first.click()
    page.wait_for_selector("[data-testid=file-preview]")
    # At 1280 px the file opens in the pane beside the terminal, where Esc is
    # the agent's (D-076); its close button goes, taking the focus with it.
    page.click("[data-testid=file-preview] [data-testid=preview-close]")
    page.wait_for_selector("[data-testid=file-preview]", state="detached")
    release.set()
    page.wait_for_selector("[data-testid=context-row][data-name='hold2.bin']")
    time.sleep(0.5)
    assert focused(page) != "context-insert", focused(page)
    print("  ✓ hold2.bin stored; Insert did not take the focus")

    print("  29. A click on Copy path, then a drop from it: Insert waits for a click")
    page.locator("[data-testid=context-row]").first.hover()
    page.locator("[data-testid=context-row] [data-testid=context-copy-path]").first.click()
    assert focused(page) == "context-copy-path", focused(page)
    dt = drop(page, "[data-testid=agent-panel]", ["c29.txt"])
    page.dispatch_event("[data-testid=agent-panel]", "drop", {"dataTransfer": dt})
    page.wait_for_selector("[data-testid=context-row][data-name='c29.txt']")
    time.sleep(0.5)
    assert focused(page) != "context-insert", focused(page)
    print("  ✓ the drop moved no focus to Insert")

    print("  30. Two files chosen with +: no Insert takes the focus")
    page.focus("[data-testid=file-explorer] [data-testid=context-add-button]")
    page.locator("[data-testid=file-explorer] [data-testid=context-file-input]").set_input_files(
        files=[{"name": n, "mimeType": "text/plain", "buffer": b"p" * 10} for n in ("p1.txt", "p2.txt")]
    )
    page.wait_for_selector("[data-testid=context-row][data-name='p2.txt']")
    time.sleep(0.5)
    assert focused(page) == "context-add-button", focused(page)
    print("  ✓ the focus stayed on +")

    print("  31. A second sensitive file is asked with the focus on Don't add; Escape waits out the settle")
    page.click(".xterm")
    dt = drop(page, "[data-testid=agent-panel]", ["id_rsa_s1", "id_rsa_s2"])
    page.dispatch_event("[data-testid=agent-panel]", "drop", {"dataTransfer": dt})
    page.wait_for_selector("[data-testid=context-sensitive-dialog]")
    page.keyboard.press("Escape")
    time.sleep(0.2)
    assert page.is_visible("[data-testid=context-sensitive-dialog]"), "Escape during the settle is ignored"
    time.sleep(0.4)
    assert focused(page) == "context-sensitive-cancel", focused(page)
    page.keyboard.press("Tab")
    page.keyboard.press("Enter")
    wait_until(lambda: "id_rsa_s2" in page.inner_text("[data-testid=context-sensitive-dialog]"), "the second file is asked")
    wait_until(lambda: focused(page) == "context-sensitive-cancel", "the focus moved to Don't add")
    assert "id_rsa_s2" in page.inner_text("[data-testid=context-sensitive-live]")
    time.sleep(0.5)
    page.keyboard.press("Enter")
    page.wait_for_selector("[data-testid=context-sensitive-dialog]", state="detached")
    time.sleep(0.3)
    assert [p["allow"] for p in posts("id_rsa_s1")] == [True] and posts("id_rsa_s2") == []
    print("  ✓ Escape held off; s1 added; s2 asked with Don't add focused and announced; Enter declined it")

    print("  32. A human double click on Insert (120 ms apart) inserts once and leaves the focus in the terminal")
    page.click(".xterm")
    before = typed(session)
    page.keyboard.type("explain ")
    row_insert = page.locator("[data-testid=context-row]").first.locator("[data-testid=context-insert]")
    name = page.locator("[data-testid=context-row]").first.get_attribute("data-name")
    page.locator("[data-testid=context-row]").first.hover()
    box = row_insert.bounding_box()
    x, y = box["x"] + box["width"] / 2, box["y"] + box["height"] / 2
    page.mouse.move(x, y)
    page.mouse.down()
    page.mouse.up()
    time.sleep(0.12)
    page.mouse.down(click_count=2)
    page.mouse.up(click_count=2)
    time.sleep(0.8)
    assert focused(page) == "xterm", focused(page)
    page.keyboard.type(" this file")
    page.keyboard.press("Enter")
    wait_until(lambda: typed(session)[len(before):].endswith(b"\r"), "the prompt was sent")
    want = b"explain .ro-context/" + name.encode() + b" this file\r"
    assert typed(session)[len(before):] == want, typed(session)[len(before):]
    print("  ✓ the agent got exactly one path and the owner's words")

    print("  33. A press on Insert dragged off inserts nothing and leaves the focus alone")
    page.click(".xterm")
    before = typed(session)
    page.keyboard.type("look ")
    page.locator("[data-testid=context-row]").first.hover()
    box = row_insert.bounding_box()
    page.mouse.move(box["x"] + box["width"] / 2, box["y"] + box["height"] / 2)
    page.mouse.down()
    page.mouse.move(box["x"] + 200, box["y"] + 300)
    page.mouse.up()
    time.sleep(0.3)
    assert focused(page) != "context-insert", focused(page)
    page.click(".xterm")
    page.keyboard.type("here")
    page.keyboard.press("Enter")
    wait_until(lambda: typed(session)[len(before):].endswith(b"\r"), "the prompt was sent")
    assert typed(session)[len(before):] == b"look here\r", typed(session)[len(before):]
    print("  ✓ nothing inserted; Insert never had the focus")

    print("  34. The worker asks about a name while the owner types: Tab, a pause, then Space does not add it")
    page.click(".xterm")
    wait_until(lambda: focused(page) == "xterm", "the terminal has the focus")
    upload(page, "server-sensitive-mid.txt")
    page.keyboard.type("cat fo", delay=30)
    page.wait_for_selector("[data-testid=context-sensitive-dialog]")
    time.sleep(0.05)
    page.keyboard.press("o")
    time.sleep(0.12)
    page.keyboard.press("Tab")
    time.sleep(0.6)  # as for the shell's completion
    assert focused(page) == "context-sensitive-cancel", focused(page)
    page.keyboard.press("Space")
    page.wait_for_selector("[data-testid=context-sensitive-dialog]", state="detached")
    time.sleep(0.3)
    assert [p["allow"] for p in posts("server-sensitive-mid.txt")] == [False], posts("server-sensitive-mid.txt")
    assert focused(page) == "xterm", focused(page)
    print("  ✓ Tab kept the focus on Don't add; Space declined; the focus went back to the terminal")

    print("  34b. Typing on past 400 ms as the worker asks: the settle waits for the last key, Tab still held")
    page.click(".xterm")
    wait_until(lambda: focused(page) == "xterm", "the terminal has the focus")
    upload(page, "server-sensitive-long.txt")
    page.keyboard.type("cat fo", delay=30)
    page.wait_for_selector("[data-testid=context-sensitive-dialog]")
    # About 700 ms of keys 30 ms apart, none of them Space or Enter.
    page.keyboard.type("obarbazquxquuxcorgegrault", delay=30)
    page.keyboard.press("Tab")
    time.sleep(0.6)
    assert focused(page) == "context-sensitive-cancel", focused(page)
    page.keyboard.press("Space")
    page.wait_for_selector("[data-testid=context-sensitive-dialog]", state="detached")
    time.sleep(0.3)
    assert [p["allow"] for p in posts("server-sensitive-long.txt")] == [False], posts("server-sensitive-long.txt")
    print("  ✓ the focus stayed on Don't add; Space declined")

    print("  34c. A click outside as the worker asks, then Tab, Tab and Space: not added")
    page.click(".xterm")
    wait_until(lambda: focused(page) == "xterm", "the terminal has the focus")
    upload(page, "server-sensitive-click.txt")
    page.keyboard.type("cat fo", delay=30)
    page.wait_for_selector("[data-testid=context-sensitive-dialog]")
    time.sleep(0.15)
    page.mouse.click(300, 600)  # where the terminal was, on the overlay
    time.sleep(0.15)
    page.keyboard.press("o")
    time.sleep(0.12)
    page.keyboard.press("Tab")
    time.sleep(0.18)
    page.keyboard.press("Tab")
    time.sleep(0.5)
    page.keyboard.type(" bar", delay=60)
    page.keyboard.press("Enter")
    time.sleep(0.6)
    assert True not in [p["allow"] for p in posts("server-sensitive-click.txt")], posts("server-sensitive-click.txt")
    page.wait_for_selector("[data-testid=context-sensitive-dialog]", state="detached")
    print("  ✓ the keys put the focus back on Don't add; nothing was added")

    def held_back(name, click, what):
        page.click(".xterm")
        wait_until(lambda: focused(page) == "xterm", "the terminal has the focus")
        upload(page, name)
        page.keyboard.type("cat fo", delay=30)
        page.wait_for_selector("[data-testid=context-sensitive-dialog]")
        time.sleep(0.15)
        click()
        time.sleep(0.7)  # settled by now
        assert focused(page) != "context-sensitive-cancel", focused(page)
        for key in ("o", "Tab", "Tab"):
            page.keyboard.press(key)
            time.sleep(0.12)
        page.keyboard.type(" bar", delay=60)
        page.keyboard.press("Enter")
        time.sleep(0.6)
        assert True not in [p["allow"] for p in posts(name)], posts(name)
        assert page.is_visible("[data-testid=context-sensitive-dialog]"), "the dialog waits"
        assert focused(page) == "context-sensitive-cancel", focused(page)
        page.keyboard.press("Escape")
        page.wait_for_selector("[data-testid=context-sensitive-dialog]", state="detached")
        assert [p["allow"] for p in posts(name)] == [False], posts(name)
        print(f"  ✓ {what}: the first key put the focus back on Don't add and the settle began again")

    print("  34d. A click outside, a pause past the settle, then o, Tab, Tab, ' bar', Enter: not added")
    held_back("server-sensitive-pause.txt", lambda: page.mouse.click(300, 600), "outside")
    print("  34e. A click on the dialog's own text, a pause, then the same keys: not added")
    held_back("server-sensitive-text.txt",
              lambda: page.click("[data-testid=context-sensitive-dialog] h2"), "on its text")

    print("  35. A dropped connection while an agent filled the slot says the slot is full, with no Retry")
    dumped = []

    def fill_then_drop(route):
        req = route.request
        if req.method == "POST" and "name=race.bin" in req.url:
            folder = parse_qs(urlparse(req.url).query)["directory"][0]
            with lock:
                slot_entries("wrk_ctx", folder).append(
                    entry("agent-dump.bin", f"{folder}/{SLOT}", size=200 * MiB, ignored=True))
            dumped.append(folder)
            route.abort("connectionreset")
        else:
            route.continue_()

    page.route("**/api/v1/workers/wrk_ctx/context**", fill_then_drop)
    upload(page, "race.bin", b"r" * 1000)
    page.wait_for_selector("[data-testid=context-upload][data-name='race.bin'][data-state=failed]")
    assert upload_text(page, "race.bin") == SLOT_FULL_TEXT, upload_text(page, "race.bin")
    assert page.locator(
        "[data-testid=context-upload][data-name='race.bin'] [data-testid=context-upload-retry]").count() == 0
    page.unroute("**/api/v1/workers/wrk_ctx/context**")
    with lock:
        for folder in dumped:
            ents = slot_entries("wrk_ctx", folder)
            ents[:] = [e for e in ents if e["name"] != "agent-dump.bin"]
    print("  ✓ the refreshed list said full; no Retry")

    print("  36. A dropped connection with its own part file still listed, on a slot with room: Retry stays")
    size = 100_000
    with lock:
        used = sum(e.get("size") or 0 for e in slot_entries("wrk_ctx", SHOP) if e["kind"] == "file")
        slot_entries("wrk_ctx", SHOP).append(
            entry("near-full.bin", f"{SHOP}/{SLOT}", size=200 * MiB - used - size - 100, ignored=True))
    page.reload()
    page.wait_for_selector("[data-testid=context-row][data-name='near-full.bin']")
    now = datetime.datetime.now(datetime.timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")
    cut_to = []

    def part_then_drop(route):
        req = route.request
        if req.method == "POST" and "name=cut.bin" in req.url:
            folder = parse_qs(urlparse(req.url).query)["directory"][0]
            with lock:
                slot_entries("wrk_ctx", folder).append(
                    entry(".upload-cut.part", f"{folder}/{SLOT}", size=size // 2, ignored=True, modified_at=now))
            cut_to.append(folder)
            route.abort("connectionreset")
        else:
            route.continue_()

    page.route("**/api/v1/workers/wrk_ctx/context**", part_then_drop)
    upload(page, "cut.bin", b"c" * size)
    page.wait_for_selector("[data-testid=context-upload][data-name='cut.bin'][data-state=failed]")
    assert cut_to == [SHOP], cut_to
    assert upload_text(page, "cut.bin") == DROPPED_TEXT, upload_text(page, "cut.bin")
    assert page.locator(
        "[data-testid=context-upload][data-name='cut.bin'] [data-testid=context-upload-retry]").count() == 1
    print("  ✓ its part file was not counted twice; Try again, with Retry")

    print("  37. Stored, with the answer lost, on a nearly full slot: not called full")

    def store_then_drop(route):
        req = route.request
        if req.method == "POST" and "name=lost.bin" in req.url:
            route.fetch()
            route.abort("connectionreset")
        else:
            route.continue_()

    page.unroute("**/api/v1/workers/wrk_ctx/context**")
    with lock:
        ents = slot_entries("wrk_ctx", SHOP)
        ents[:] = [e for e in ents if e["name"] != ".upload-cut.part"]
    # No new listing: the page still holds the part file, which add() leaves out.
    page.route("**/api/v1/workers/wrk_ctx/context**", store_then_drop)
    upload(page, "lost.bin", b"l" * size)
    page.wait_for_selector("[data-testid=context-upload][data-name='lost.bin'][data-state=failed]")
    page.wait_for_selector("[data-testid=context-row][data-name='lost.bin']")
    assert upload_text(page, "lost.bin") == DROPPED_TEXT, upload_text(page, "lost.bin")
    page.unroute("**/api/v1/workers/wrk_ctx/context**")
    print("  ✓ the file is listed; the row says Try again, not full")

    print("  37b. The same for a name the worker cleans: 'Report (1).bin' stored as 'Report _1_.bin'")
    with lock:
        ents = slot_entries("wrk_ctx", SHOP)
        ents[:] = [e for e in ents if e["name"] != "lost.bin"]
        used = sum(e.get("size") or 0 for e in ents if e["kind"] == "file")
        for e in ents:
            if e["name"] == "near-full.bin":
                e["size"] += 200 * MiB - used - size - 100
    page.reload()
    page.wait_for_selector("[data-testid=context-row][data-name='near-full.bin']")

    def cleaned_then_drop(route):
        req = route.request
        if req.method == "POST" and "name=Report" in req.url:
            with lock:
                slot_entries("wrk_ctx", SHOP).append(entry("Report _1_.bin", f"{SHOP}/{SLOT}", size=size, ignored=True))
            route.abort("connectionreset")
        else:
            route.continue_()

    page.route("**/api/v1/workers/wrk_ctx/context**", cleaned_then_drop)
    upload(page, "Report (1).bin", b"r" * size)
    page.wait_for_selector("[data-testid=context-upload][data-name='Report (1).bin'][data-state=failed]")
    page.wait_for_selector("[data-testid=context-row][data-name='Report _1_.bin']")
    assert upload_text(page, "Report (1).bin") == DROPPED_TEXT, upload_text(page, "Report (1).bin")
    page.unroute("**/api/v1/workers/wrk_ctx/context**")
    with lock:
        ents = slot_entries("wrk_ctx", SHOP)
        ents[:] = [e for e in ents if e["name"] not in ("near-full.bin", "lost.bin", "cut.bin", "Report _1_.bin")]
    print("  ✓ the cleaned name is listed; Try again, not full")
    ctx.close()


def check_states(browser):
    ctx, page = new_page(browser, 1280)
    print("  16. An older worker: the section says to update it, and a drop says so too")
    page.goto(f"{BASE}/workers/wrk_ctxold")
    page.wait_for_selector("[data-testid=context-blocked]")
    assert page.inner_text("[data-testid=context-blocked]") == NOT_SUPPORTED_TEXT
    assert page.is_disabled("[data-testid=context-add-button]")
    drop(page, "[data-testid=agent-panel]", ["x.txt"])
    page.wait_for_selector("[data-testid=context-drop-overlay]")
    assert page.inner_text("[data-testid=context-drop-overlay]") == NOT_SUPPORTED_TEXT
    dt = drop(page, "[data-testid=agent-panel]", ["x.txt"])
    page.dispatch_event("[data-testid=agent-panel]", "drop", {"dataTransfer": dt})
    time.sleep(0.4)
    assert [u for u in uploads if u["worker"] == "wrk_ctxold"] == []
    page.locator(".xterm-helper-textarea").evaluate("""el => {
      const data = new DataTransfer(); data.items.add(new File(['x'], 'old.txt'));
      el.dispatchEvent(new ClipboardEvent('paste', {bubbles:true, cancelable:true, clipboardData:data}));
    }""")
    page.wait_for_selector("[data-testid=context-paste-unavailable]")
    assert NOT_SUPPORTED_TEXT in page.inner_text("[data-testid=context-paste-unavailable]")
    assert not posts("old.txt")
    print("  ✓ Update this worker to add files; + disabled; drop and paste send nothing")

    print("  17. A full slot is said before anything is sent")
    page.goto(f"{BASE}/workers/wrk_ctxfull")
    page.wait_for_selector("[data-testid=context-row][data-name='huge.bin']")
    upload(page, "more.txt", b"x" * 100)
    page.wait_for_selector("[data-testid=context-upload][data-name='more.txt'][data-state=failed]")
    assert upload_text(page, "more.txt") == SLOT_FULL_TEXT
    assert [u for u in uploads if u["worker"] == "wrk_ctxfull"] == []
    print("  ✓ the slot's cap from its list; no request")
    ctx.close()


def check_home_paste(browser):
    ctx, page = new_page(browser, 1280)
    page.goto(f"{BASE}/workers/wrk_ctxhome")
    page.wait_for_selector(".xterm")
    page.locator(".xterm-helper-textarea").evaluate("""el => {
      const data = new DataTransfer(); data.items.add(new File(['x'], 'home.txt'));
      el.dispatchEvent(new ClipboardEvent('paste', {bubbles:true, cancelable:true, clipboardData:data}));
    }""")
    page.wait_for_selector("[data-testid=context-paste-unavailable]")
    assert "Home does not have a context folder" in page.inner_text("[data-testid=context-paste-unavailable]")
    assert not posts("home.txt")
    ctx.close()


def check_hidden_full_slot(browser):
    ctx, page = new_page(browser, 1280)
    ctx.add_init_script("localStorage.setItem('ro.workspace.explorer', '0')")
    page.goto(f"{BASE}/workers/wrk_ctxfull")
    page.wait_for_selector(".xterm")
    assert page.locator("[data-testid=context-section]").count() == 0
    page.locator(".xterm-helper-textarea").evaluate("""el => {
      const data = new DataTransfer(); data.items.add(new File(['a'.repeat(100)], 'paste-full.txt'));
      el.dispatchEvent(new ClipboardEvent('paste', {bubbles:true, cancelable:true, clipboardData:data}));
    }""")
    page.wait_for_selector("[data-testid=context-upload][data-name='paste-full.txt'][data-state=failed]")
    assert upload_text(page, "paste-full.txt") == SLOT_FULL_TEXT
    assert not posts("paste-full.txt")
    ctx.close()


def check_narrow(browser):
    print("  18. 390 px: the section is in the Files drawer; Insert closes it and types")
    ctx = browser.new_context(
        viewport={"width": 390, "height": 844}, has_touch=True, is_mobile=True,
        extra_http_headers={"Cookie": "ro_session=valid_session"},
    )
    ctx.add_init_script(REDIRECT_STREAM)
    page = ctx.new_page()
    page.goto(f"{BASE}/workers/wrk_ctx")
    page.wait_for_selector(".xterm")
    no_sideways_scroll(page, "390px closed")
    page.click("[data-testid=files-button]")
    page.wait_for_selector("[data-testid=explorer-drawer] [data-testid=context-section]")
    no_sideways_scroll(page, "390px drawer")
    upload(page, "phone.png", b"\x89PNG tiny", scope="[data-testid=explorer-drawer]")
    page.wait_for_selector("[data-testid=explorer-drawer] [data-testid=context-row][data-name='phone.png']")
    insert = page.locator("[data-testid=explorer-drawer] [data-testid=context-row][data-name='phone.png'] [data-testid=context-insert]")
    # Touch screens show the actions without a hover (Playwright counts opacity 0 as visible).
    actions = insert.locator("xpath=..")
    assert actions.evaluate("e => getComputedStyle(e).opacity") == "1", actions.evaluate("e => getComputedStyle(e).opacity")
    box = insert.bounding_box()
    assert box["x"] + box["width"] <= 390, box
    before = typed("tsess_wrk_ctx")
    insert.click()
    page.wait_for_selector("[data-testid=explorer-drawer]", state="detached")
    wait_until(lambda: typed("tsess_wrk_ctx") != before, "Insert from the drawer typed")
    time.sleep(0.3)
    assert typed("tsess_wrk_ctx")[len(before):] == b".ro-context/phone.png"
    no_sideways_scroll(page, "390px after")

    print("  25. The drawer takes drops too")
    page.click("[data-testid=files-button]")
    page.wait_for_selector("[data-testid=explorer-drawer] [data-testid=context-section]")
    dt = drop(page, "[data-testid=explorer-drawer] [data-testid=file-explorer]", ["drawer.txt"])
    page.wait_for_selector("[data-testid=explorer-drawer] [data-testid=context-drop-overlay]")
    page.dispatch_event("[data-testid=explorer-drawer] [data-testid=file-explorer]", "drop", {"dataTransfer": dt})
    page.wait_for_selector("[data-testid=explorer-drawer] [data-testid=context-row][data-name='drawer.txt']")
    print("  ✓ a drop on the drawer names the folder and sends the file")
    page.keyboard.press("Escape")
    page.wait_for_selector("[data-testid=explorer-drawer]", state="detached")
    before = typed("tsess_wrk_ctx")
    page.locator(".xterm-helper-textarea").evaluate("""el => {
      const data = new DataTransfer(); data.items.add(new File(['phone paste'], 'phone-paste.txt'));
      el.dispatchEvent(new ClipboardEvent('paste', {bubbles:true, cancelable:true, clipboardData:data}));
    }""")
    wait_until(lambda: bool(posts("phone-paste.txt")), "phone clipboard file uploaded")
    assert posts("phone-paste.txt")[0]["directory"] == SHOP
    assert typed("tsess_wrk_ctx") == before
    print("  ✓ the drawer holds the section; Insert closes it; phone paste uploads without typing")
    ctx.close()


def main():
    seed()
    server = http.server.ThreadingHTTPServer(("127.0.0.1", MOCK_PORT), Handler)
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
            check_focus(browser)
            check_states(browser)
            check_hidden_full_slot(browser)
            check_home_paste(browser)
            check_narrow(browser)
            browser.close()
        print("ALL CONTEXT SLOT CHECKS PASSED")
    finally:
        try:
            os.killpg(web.pid, signal.SIGTERM)
            web.wait(timeout=5)
        except Exception:
            os.killpg(web.pid, signal.SIGKILL)


if __name__ == "__main__":
    main()
