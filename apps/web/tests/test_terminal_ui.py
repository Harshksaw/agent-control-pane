"""Terminal copy and links in a real browser.

The control plane is the workspace test's mock; the terminal's WebSocket is
faked inside the browser, so the frames are exactly what a worker would send.
Build first: `RO_CONTROL_PLANE_URL=http://127.0.0.1:8399 pnpm build` in
apps/web, then `python3 tests/test_terminal_ui.py`.
"""

import base64
import http.server
import json
import os
import signal
import struct
import subprocess
import sys
import threading
import time
import urllib.request

from playwright.sync_api import sync_playwright

sys.path.insert(0, os.path.dirname(__file__))
from test_workspace_ui import MockControlPlaneHandler  # noqa: E402

MOCK_PORT = 8399
WEB_PORT = 3399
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


def main():
    server = http.server.ThreadingHTTPServer(("127.0.0.1", MOCK_PORT), MockControlPlaneHandler)
    threading.Thread(target=server.serve_forever, daemon=True).start()
    web_dir = os.path.abspath(os.path.join(os.path.dirname(__file__), ".."))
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
        )
        context.route("https://example.com/**", lambda r: r.fulfill(status=200, body="ok"))
        page = context.new_page()

        sockets, sent = [], []
        seq = [0]

        def on_socket(ws):
            sockets.append(ws)
            ws.on_message(lambda m: sent.append(m))
            ws.send(snapshot("agent$ ready\r\n"))
            ws.send(status())

        def push(data):
            seq[0] += 1
            sockets[-1].send(output(seq[0], data))

        page.route_web_socket("**/api/v1/sessions/*/stream", on_socket)
        page.goto(f"http://127.0.0.1:{WEB_PORT}/workers/wrk_online01")
        page.wait_for_selector("[data-testid=terminal-copy-button]")
        page.wait_for_function("document.querySelector('.xterm-rows')?.textContent.includes('ready')")
        button = page.locator("[data-testid=terminal-copy-button]")
        clipboard = lambda: page.evaluate("navigator.clipboard.readText()")  # noqa: E731

        # 1. The agent's own copy reaches the clipboard, and a read is refused.
        push(osc52("from the agent ✓") + b"\x1b]52;c;?\x07")
        page.wait_for_selector("text=Copied from the terminal")
        assert clipboard() == "from the agent ✓", clipboard()
        assert not any(b"52;" in (m if isinstance(m, bytes) else m.encode()) for m in sent), sent
        print("  ✓ OSC 52 copies to the clipboard; a read gets no answer")

        # 2. A copy the browser refuses waits on the button.
        page.evaluate("""() => {
            window.__write = navigator.clipboard.writeText.bind(navigator.clipboard);
            navigator.clipboard.writeText = () => Promise.reject(new Error('NotAllowedError'));
        }""")
        push(osc52("needs a click"))
        page.wait_for_selector("text=Copy agent's text")
        page.evaluate("() => { navigator.clipboard.writeText = window.__write; }")
        button.click()
        page.wait_for_selector("[data-testid=terminal-copy-button]:has-text('Copy'):disabled")
        assert clipboard() == "needs a click", clipboard()
        print("  ✓ A refused copy waits on the Copy button, which finishes it")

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
        page.wait_for_selector("text=Copied")
        assert clipboard().startswith("agent"), clipboard()
        print("  ✓ The Copy button copies the selection")

        browser.close()


if __name__ == "__main__":
    main()
