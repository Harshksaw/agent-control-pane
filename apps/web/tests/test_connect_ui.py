"""Headless check of the /connect approval page (D-029) against a mock
control plane. Needs a production build (`pnpm --filter @ro/web build`), then:

    python3 apps/web/tests/test_connect_ui.py
"""

import atexit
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
from datetime import datetime, timedelta, timezone
from urllib.parse import unquote, urlparse

from playwright.sync_api import sync_playwright

MOCK_PORT = 8198
WEB_PORT = 3198

NOW = datetime.now(timezone.utc)
REQUESTS = {
    "AAAA-1111": {"display_name": "laptop", "os": "darwin", "architecture": "arm64", "replaces": None},
    "BBBB-2222": {
        "display_name": "new box",
        "os": "linux",
        "architecture": "amd64",
        "replaces": {"worker_id": "worker_01m5000000000000000000000a", "display_name": "build box"},
    },
}
state = {"authenticated": False, "decisions": [], "signup": False, "signups": []}


def normalize(code):
    c = "".join(ch for ch in code.upper() if ch not in " -")
    return c[:4] + "-" + c[4:] if len(c) == 8 else code


class MockControlPlane(http.server.BaseHTTPRequestHandler):
    def log_message(self, *args):
        pass

    def reply(self, status, body=None, problem=False):
        self.send_response(status)
        if body is not None:
            self.send_header("Content-Type", "application/problem+json" if problem else "application/json")
        self.end_headers()
        if body is not None:
            self.wfile.write(json.dumps(body).encode())

    def lookup(self, raw):
        code = normalize(unquote(raw))
        if not state["authenticated"]:
            return None, (401, {"title": "Unauthorized", "detail": "not signed in"})
        if code not in REQUESTS:
            return None, (404, {"title": "Not Found", "detail": "connect request is unknown, expired or already decided"})
        return code, None

    def do_GET(self):
        path = urlparse(self.path).path
        if path == "/api/v1/auth/setup":
            return self.reply(200, {"needed": False, "signup": state["signup"]})
        if path == "/api/v1/auth/me":
            if state["authenticated"]:
                return self.reply(200, {"id": "acct_1", "email": "owner@example.com"})
            return self.reply(401, {"title": "Unauthorized", "detail": "not signed in"}, problem=True)
        if path == "/api/v1/workers":
            return self.reply(200, {"workers": []})
        if path == "/api/v1/system/status":
            return self.reply(200, {"control_plane": {"status": "ok"}, "database": {"status": "ok"},
                                    "context_engine": {"status": "unavailable"}, "workers": {"total": 0, "online": 0}})
        if path.startswith("/api/v1/connect-requests/"):
            code, err = self.lookup(path.rsplit("/", 1)[1])
            if err:
                return self.reply(err[0], err[1], problem=True)
            r = REQUESTS[code]
            return self.reply(200, {
                "user_code": code, "display_name": r["display_name"], "os": r["os"],
                "architecture": r["architecture"], "ip": "203.0.113.7",
                "created_at": (NOW - timedelta(minutes=2)).isoformat(),
                "expires_at": (NOW + timedelta(minutes=13)).isoformat(),
                "replaces": r["replaces"],
            })
        self.reply(404, {"title": "Not Found"}, problem=True)

    def do_POST(self):
        path = urlparse(self.path).path
        length = int(self.headers.get("Content-Length") or 0)
        body = json.loads(self.rfile.read(length) or b"{}") if length else {}
        if path == "/api/v1/auth/signup" and body.get("email") == "taken@example.com":
            return self.reply(409, {"title": "Conflict", "detail": "an account with this email already exists"}, problem=True)
        if path == "/api/v1/auth/signup":
            if not state["signup"]:
                return self.reply(403, {"title": "Forbidden", "detail": "sign-up is closed on this server"}, problem=True)
            state["signups"].append(True)
            path = "/api/v1/auth/login"  # same answer: account, cookie
        if path == "/api/v1/auth/login":
            state["authenticated"] = True
            self.send_response(200)
            self.send_header("Content-Type", "application/json")
            self.send_header("Set-Cookie", "ro_session=valid; Path=/; HttpOnly; SameSite=Lax")
            self.end_headers()
            self.wfile.write(json.dumps({"id": "acct_1", "email": "owner@example.com"}).encode())
            return
        if path.startswith("/api/v1/connect-requests/"):
            parts = path.split("/")
            code, err = self.lookup(parts[-2])
            if err:
                return self.reply(err[0], err[1], problem=True)
            state["decisions"].append((code, parts[-1]))
            REQUESTS.pop(code)  # decided once
            return self.reply(204)
        self.reply(404, {"title": "Not Found"}, problem=True)


def main():
    server = http.server.ThreadingHTTPServer(("127.0.0.1", MOCK_PORT), MockControlPlane)
    threading.Thread(target=server.serve_forever, daemon=True).start()

    env = os.environ.copy()
    env["RO_CONTROL_PLANE_URL"] = f"http://127.0.0.1:{MOCK_PORT}"
    web_dir = os.path.abspath(os.path.join(os.path.dirname(__file__), ".."))
    manifest_path = os.path.join(web_dir, ".next", "routes-manifest.json")
    if os.path.exists(manifest_path):
        try:
            with open(manifest_path, "r") as f:
                original = f.read()
            manifest = json.loads(original)
            modified = False
            for rw in manifest.get("rewrites", {}).get("afterFiles", []):
                if rw.get("source") == "/api/v1/:path*":
                    dest = f"http://127.0.0.1:{MOCK_PORT}/api/v1/:path*"
                    if rw.get("destination") != dest:
                        rw["destination"] = dest
                        modified = True
            if modified:
                with open(manifest_path, "w") as f:
                    json.dump(manifest, f, indent=2)
                # Put the build's own destination back however the test ends,
                # or a later `pnpm start` of this build proxies to the mock.
                atexit.register(pathlib.Path(manifest_path).write_text, original)
        except Exception:
            pass

    # Its own process group: pnpm starts next-server as a child, which must
    # stop with it, or the next run finds the port taken by a stale server.
    web = subprocess.Popen(["pnpm", "start", "--port", str(WEB_PORT)], cwd=web_dir, env=env,
                           stdout=subprocess.DEVNULL, stderr=subprocess.STDOUT, start_new_session=True)
    base = f"http://127.0.0.1:{WEB_PORT}"
    try:
        for _ in range(60):
            try:
                urllib.request.urlopen(base + "/login", timeout=1)
                break
            except Exception:
                time.sleep(0.5)
        else:
            sys.exit("Next.js did not start")

        with sync_playwright() as p:
            browser = p.chromium.launch(headless=True)
            page = browser.new_context().new_page()
            errors = []
            page.on("pageerror", lambda e: errors.append(str(e)))
            shots = os.environ.get("SHOT_DIR")  # set to save screenshots there

            def shot(name):
                if shots:
                    page.screenshot(path=os.path.join(shots, name + ".png"), full_page=True)

            print("1. signed out: /connect sends you to login and back")
            page.goto(base + "/connect?code=AAAA-1111")
            page.wait_for_url("**/login?next=%2Fconnect%3Fcode%3DAAAA-1111")
            page.fill("#email", "owner@example.com")
            page.fill("#password", "correct horse battery")
            page.click("button[type=submit]")
            page.wait_for_url("**/connect?code=AAAA-1111")
            page.get_by_text("AAAA-1111").wait_for()
            assert page.get_by_text("laptop").is_visible()
            assert page.get_by_text("darwin/arm64").is_visible()
            assert page.get_by_text("203.0.113.7").is_visible()
            assert page.get_by_text("a new key").count() == 0, "no warning for a new machine"
            shot("connect-new-machine")
            page.get_by_role("button", name="Approve").click()
            page.get_by_text("Connected.").wait_for()
            shot("connect-approved")
            assert state["decisions"][-1] == ("AAAA-1111", "approve"), state["decisions"]

            print("2. a request for an owned worker warns, and can be denied")
            page.goto(base + "/connect?code=BBBB-2222")
            page.get_by_text("a new key").wait_for()
            assert page.get_by_text("build box").is_visible()
            assert page.get_by_role("button", name="Replace key and connect").is_visible()
            shot("connect-replaces")
            page.get_by_role("button", name="Deny").click()
            page.get_by_text("Denied.").wait_for()
            assert state["decisions"][-1] == ("BBBB-2222", "deny"), state["decisions"]

            print("3. a decided or unknown code says to run the command again")
            page.goto(base + "/connect?code=AAAA-1111")
            page.get_by_text("unknown or has expired").wait_for()

            print("4. no code: type it by hand")
            REQUESTS["CCCC-3333"] = {"display_name": "pi", "os": "linux", "architecture": "arm64", "replaces": None}
            page.goto(base + "/connect")
            page.fill("#code", "cccc 3333")
            page.get_by_role("button", name="Continue").click()
            page.get_by_text("CCCC-3333").wait_for()
            assert "code=cccc" in page.url, page.url

            print("5. a crafted ?next= cannot leave the site")
            state["authenticated"] = False
            page.goto(base + "/login?next=https%3A%2F%2Fevil.example")
            page.fill("#email", "owner@example.com")
            page.fill("#password", "correct horse battery")
            page.click("button[type=submit]")
            page.wait_for_load_state("networkidle")
            assert page.url.startswith(base), page.url

            print("6. sign-up closed: /signup says so")
            state["authenticated"] = False
            page.goto(base + "/signup")
            page.get_by_text("Sign-up is closed").wait_for()

            print("7. sign-up open: link -> login -> Sign up -> back to approve")
            state["signup"] = True
            REQUESTS["DDDD-4444"] = {"display_name": "vps", "os": "linux", "architecture": "amd64", "replaces": None}
            page.goto(base + "/connect?code=DDDD-4444")
            page.wait_for_url("**/login?next=**")
            page.get_by_role("link", name="Sign up").click()
            page.wait_for_url("**/signup?next=%2Fconnect%3Fcode%3DDDDD-4444")
            page.fill("#email", "taken@example.com")
            page.fill("#password", "correct horse battery")
            page.fill("#confirm", "correct horse battery")
            page.get_by_role("button", name="Create account").click()
            page.get_by_text("already exists").wait_for()
            page.fill("#email", "new@example.com")
            page.get_by_role("button", name="Create account").click()
            page.wait_for_url("**/connect?code=DDDD-4444")
            page.get_by_text("DDDD-4444").wait_for()
            shot("signup-then-connect")
            page.get_by_role("button", name="Approve").click()
            page.get_by_text("Connected.").wait_for()
            assert state["signups"] and state["decisions"][-1] == ("DDDD-4444", "approve"), state

            print("8. sign-up open: /setup forwards to /signup")
            state["authenticated"] = False
            page.goto(base + "/setup")
            page.wait_for_url("**/signup")
            shot("signup")

            assert not errors, errors
            browser.close()
        print("ALL CONNECT PAGE CHECKS PASSED")
    finally:
        os.killpg(web.pid, signal.SIGTERM)
        try:
            web.wait(timeout=5)
        except subprocess.TimeoutExpired:
            os.killpg(web.pid, signal.SIGKILL)
        server.shutdown()


if __name__ == "__main__":
    main()
