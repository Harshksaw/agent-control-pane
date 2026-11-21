"""Terminal copy and links in a real browser.

The control plane is the workspace test's mock. The terminal's WebSocket goes
to a real local server sending the frames a worker would. Playwright's own
WebSocket mock delivers each frame as a user gesture, which would hide
whether an OSC 52 nobody asked for waits on the Copy button.
Build first (`pnpm build` in apps/web), then `python3 tests/test_terminal_ui.py`.
"""

import asyncio
import base64
import http.server
import json
import os
import re
import signal
import struct
import subprocess
import sys
import threading
import time
import urllib.request

from playwright.sync_api import sync_playwright
from websockets.asyncio.server import serve

sys.path.insert(0, os.path.dirname(__file__))
import test_full_width_ui as width  # noqa: E402
from test_workspace_ui import MockControlPlaneHandler  # noqa: E402

MOCK_PORT = 8399
WEB_PORT = 3399
STREAM_PORT = 8398
LONG_URL = "https://example.com/" + "a" * 60 + "/" + "b" * 60 + "/end"


def snapshot(text):
    return bytes([0x03]) + text.encode()


def output(seq, data):
    return bytes([0x01]) + struct.pack(">Q", seq) + data


def status():
    body = {"state": "STATE_RUNNING", "lastOutputUnixMs": int(time.time() * 1000)}
    return bytes([0x04]) + json.dumps(body).encode()


def osc52(text):
    return b"\x1b]52;c;" + base64.b64encode(text.encode()) + b"\x07"


def wrapped_osc8():
    # Claude Code hard-wraps a long URL with real newlines, so only OSC 8
    # carries the whole of it.
    half = len(LONG_URL) // 2
    start, end = b"\x1b]8;;" + LONG_URL.encode() + b"\x1b\\", b"\x1b]8;;\x1b\\"
    return (b"see " + start + LONG_URL[:half].encode() + end + b"\r\n"
            + start + LONG_URL[half:].encode() + end + b"\r\n")


class StreamServer:
    """Serves the terminal stream: a snapshot, a status, then what push sends."""

    def __init__(self):
        self.loop = asyncio.new_event_loop()
        self.conn = None
        self.connected = threading.Event()
        self.received = []
        self.seq = 0
        threading.Thread(target=self.loop.run_forever, daemon=True).start()
        asyncio.run_coroutine_threadsafe(self.start(), self.loop).result()

    async def start(self):
        self.server = await serve(self.handle, "127.0.0.1", STREAM_PORT)

    async def handle(self, conn):
        self.conn, self.seq = conn, 0
        await conn.send(snapshot("agent$ ready\r\n"))
        await conn.send(status())
        self.connected.set()
        async for msg in conn:
            self.received.append(msg)

    def push(self, data):
        self.seq += 1
        asyncio.run_coroutine_threadsafe(self.conn.send(output(self.seq, data)), self.loop).result()


# Points the page's terminal socket at the StreamServer.
REDIRECT_STREAM = """(() => {
  const Real = window.WebSocket;
  window.WebSocket = class extends Real {
    constructor(url, protocols) {
      super(String(url).replace(/^wss?:\\/\\/[^/]+\\/api\\/v1\\/sessions\\//,
        "ws://127.0.0.1:%d/api/v1/sessions/"), protocols);
    }
  };
})()""" % STREAM_PORT


def main():
    server = http.server.ThreadingHTTPServer(("127.0.0.1", MOCK_PORT), MockControlPlaneHandler)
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
                urllib.request.urlopen(f"http://127.0.0.1:{WEB_PORT}/login", timeout=1)
                break
            except Exception:
                time.sleep(0.5)
        else:
            sys.exit("Next.js did not start within 30 seconds")
        run_checks()
        print("ALL TERMINAL COPY AND LINK CHECKS PASSED")
    finally:
        os.killpg(web.pid, signal.SIGTERM)
        server.shutdown()


def run_checks():
    with sync_playwright() as p:
        browser = p.chromium.launch(headless=True)
        context = browser.new_context(
            viewport={"width": 1280, "height": 800},
            extra_http_headers={"Cookie": "ro_session=valid_session"},
            permissions=["clipboard-read", "clipboard-write"],
            # en-US is where toLocaleTimeString() would say "2:55:07 PM".
            locale="en-US",
        )
        context.route("https://example.com/**", lambda r: r.fulfill(status=200, body="ok"))
        page = context.new_page()

        stream = StreamServer()
        push, sent = stream.push, stream.received
        page.add_init_script(REDIRECT_STREAM)
        page.goto(f"http://127.0.0.1:{WEB_PORT}/workers/wrk_online01")
        page.wait_for_selector("[data-testid=terminal-copy-button]")
        page.wait_for_function("document.querySelector('.xterm-rows')?.textContent.includes('ready')")
        button = page.locator("[data-testid=terminal-copy-button]")
        clipboard = lambda: page.evaluate("navigator.clipboard.readText()")  # noqa: E731

        # 0. The footer's last-output time is lib/time.ts's 24-hour clock with
        # seconds, and its tooltip is the full timestamp.
        last = page.locator("[data-testid=terminal-last-output]")
        last.wait_for()
        shown, tip = last.inner_text(), last.get_attribute("title") or ""
        assert re.fullmatch(r"\d{2}:\d{2}:\d{2}", shown), shown
        assert shown in tip and re.search(r"\d{4}", tip), tip
        print(f"  ✓ The footer shows last output as {shown}, the full time on hover")

        # 1. An OSC 52 with no key or click just before it waits on the button:
        # with a permissive tmux.conf any program can send one this far.
        page.evaluate("navigator.clipboard.writeText('sentinel')")
        # Playwright's calls into the page count as user gestures; let the
        # last one lapse (about 5 s in Chrome) and let the frame land before
        # touching the page again.
        time.sleep(8)
        push(osc52("parked text\nline two"))
        time.sleep(1)
        page.wait_for_selector("text=Copy agent's text")
        assert clipboard() == "sentinel", clipboard()
        assert '"parked text" (2 lines)' in button.get_attribute("title"), button.get_attribute("title")
        button.click()
        page.wait_for_selector("[data-testid=terminal-copy-button]:has-text('Copy'):disabled")
        assert clipboard() == "parked text\nline two", clipboard()
        print("  ✓ An unprompted OSC 52 waits on the Copy button, which shows and copies it")

        # 2. Straight after a key press, as when the user runs the agent's copy
        # command, it is copied at once, and a read gets no answer.
        page.keyboard.press("Enter")
        push(osc52("from the agent ✓") + b"\x1b]52;c;?\x07")
        page.wait_for_selector("text=Copied from the terminal")
        assert clipboard() == "from the agent ✓", clipboard()
        assert not any(b"52;" in (m if isinstance(m, bytes) else m.encode()) for m in sent), sent
        print("  ✓ After a key press OSC 52 copies at once; a read gets no answer")

        # 3. A URL wrapped over two rows opens whole on Ctrl+click of its second row.
        push(wrapped_osc8())
        page.wait_for_function("document.querySelector('.xterm-rows')?.textContent.includes('/end')")
        rows = page.locator(".xterm-rows > div")
        row = next(i for i in range(rows.count()) if "/end" in rows.nth(i).inner_text())
        box = rows.nth(row).bounding_box()
        page.mouse.move(box["x"] + 20, box["y"] + box["height"] / 2)
        page.wait_for_timeout(200)
        dialogs = []
        page.once("dialog", lambda d: (dialogs.append(d.message), d.accept()))
        with context.expect_page() as popup:
            page.keyboard.down("Control")
            page.mouse.click(box["x"] + 20, box["y"] + box["height"] / 2)
            page.keyboard.up("Control")
        assert dialogs and LONG_URL in dialogs[0], dialogs
        assert popup.value.url == LONG_URL, popup.value.url
        popup.value.close()
        print("  ✓ Ctrl+click on a wrapped OSC 8 link opens the whole URL, after asking")

        # 4. The button copies a selection.
        first = rows.nth(0).bounding_box()
        page.mouse.move(first["x"] + 2, first["y"] + first["height"] / 2)
        page.mouse.down()
        page.mouse.move(first["x"] + 60, first["y"] + first["height"] / 2, steps=5)
        page.mouse.up()
        page.wait_for_selector("[data-testid=terminal-copy-button]:enabled")
        button.click()
        page.wait_for_function("navigator.clipboard.readText().then(t => t.startsWith('agent'))")
        print("  ✓ The Copy button copies the selection")

        browser.close()


if __name__ == "__main__":
    main()
