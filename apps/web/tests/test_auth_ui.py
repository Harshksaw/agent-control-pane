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
from datetime import datetime, timedelta, timezone
from urllib.parse import parse_qs, urlparse

from playwright.sync_api import sync_playwright

MOCK_PORT = 8199
WEB_PORT = 3199

state = {
    "setup_needed": True,
    "signup": False,
    "user_email": "admin@example.com",
    "authenticated": False,
}

class MockControlPlaneHandler(http.server.BaseHTTPRequestHandler):
    def log_message(self, format, *args):
        print(f"MOCK CP {self.command} {self.path} -> {args[0] if args else ''}")

    def do_GET(self):
        parsed = urlparse(self.path)
        cookie = self.headers.get("Cookie", "")
        is_authed = "ro_session=valid_session" in cookie or state["authenticated"]

        if parsed.path == "/api/v1/auth/setup":
            self.send_response(200)
            self.send_header("Content-Type", "application/json")
            self.end_headers()
            self.wfile.write(
                json.dumps({
                    "needed": state["setup_needed"],
                    "signup": state.get("signup", False),
                }).encode()
            )
            return

        if parsed.path == "/api/v1/auth/me":
            if is_authed:
                self.send_response(200)
                self.send_header("Content-Type", "application/json")
                self.end_headers()
                self.wfile.write(json.dumps({"id": "acct_0192a6b4", "email": state["user_email"]}).encode())
            else:
                self.send_response(401)
                self.send_header("Content-Type", "application/json")
                self.end_headers()
                self.wfile.write(json.dumps({"title": "Unauthorized", "detail": "not signed in"}).encode())
            return

        if parsed.path == "/api/v1/workers":
            self.send_response(200)
            self.send_header("Content-Type", "application/json")
            self.end_headers()
            self.wfile.write(json.dumps({"workers": []}).encode())
            return

        if parsed.path == "/api/v1/system/status":
            self.send_response(200)
            self.send_header("Content-Type", "application/json")
            self.end_headers()
            self.wfile.write(json.dumps({
                "control_plane": {"status": "ok"},
                "database": {"status": "ok"},
                "workers": {"online": 0, "total": 0},
                "context_engine": {"status": "ok"}
            }).encode())
            return

        self.send_response(404)
        self.end_headers()

    def do_POST(self):
        parsed = urlparse(self.path)
        content_len = int(self.headers.get("Content-Length", 0))
        body = self.rfile.read(content_len).decode() if content_len > 0 else ""

        if parsed.path == "/api/v1/auth/setup":
            data = json.loads(body) if body else {}
            state["setup_needed"] = False
            state["authenticated"] = True
            state["user_email"] = data.get("email", "admin@example.com")

            self.send_response(200)
            self.send_header("Content-Type", "application/json")
            self.send_header("Set-Cookie", "ro_session=valid_session; Path=/; HttpOnly; SameSite=Lax")
            self.end_headers()
            self.wfile.write(json.dumps({"id": "acct_0192a6b4", "email": state["user_email"]}).encode())
            return

        if parsed.path == "/api/v1/auth/login":
            data = json.loads(body) if body else {}
            state["authenticated"] = True
            state["user_email"] = data.get("email", "admin@example.com")

            self.send_response(200)
            self.send_header("Content-Type", "application/json")
            self.send_header("Set-Cookie", "ro_session=valid_session; Path=/; HttpOnly; SameSite=Lax")
            self.end_headers()
            self.wfile.write(json.dumps({"id": "acct_0192a6b4", "email": state["user_email"]}).encode())
            return

        if parsed.path == "/api/v1/auth/logout":
            state["authenticated"] = False
            self.send_response(204)
            self.send_header("Set-Cookie", "ro_session=; Path=/; Max-Age=0")
            self.end_headers()
            return

        if parsed.path == "/api/v1/join-codes":
            self.send_response(200)
            self.send_header("Content-Type", "application/json")
            self.end_headers()
            resp = {
                "code": "7Q4M-2XRA",
                "expires_at": (datetime.now(timezone.utc) + timedelta(minutes=15))
                .isoformat()
                .replace("+00:00", "Z"),
                "command": f"ro-worker join --server http://127.0.0.1:{MOCK_PORT} --code 7Q4M-2XRA"
            }
            self.wfile.write(json.dumps(resp).encode())
            return

        self.send_response(404)
        self.end_headers()

def run_mock_server():
    server = http.server.HTTPServer(("127.0.0.1", MOCK_PORT), MockControlPlaneHandler)
    server.serve_forever()

def main():
    print(f"[1/4] Starting mock control plane on 127.0.0.1:{MOCK_PORT}...")
    mock_thread = threading.Thread(target=run_mock_server, daemon=True)
    mock_thread.start()

    print(f"[2/4] Starting Next.js app on port {WEB_PORT}...")
    env = os.environ.copy()
    env["RO_CONTROL_PLANE_URL"] = f"http://127.0.0.1:{MOCK_PORT}"
    env["RO_WEB_PORT"] = str(WEB_PORT)
    worktree_apps_web = os.path.abspath(os.path.join(os.path.dirname(__file__), ".."))

    # If the app was built against a different RO_CONTROL_PLANE_URL, update
    # the routes manifest rewrite destination so Next.js proxies to MOCK_PORT.
    manifest_path = os.path.join(worktree_apps_web, ".next", "routes-manifest.json")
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
        except Exception as e:
            print(f"Warning: could not inspect routes-manifest.json: {e}")

    web_proc = subprocess.Popen(
        ["pnpm", "start", "--port", str(WEB_PORT)],
        cwd=worktree_apps_web,
        env=env,
        stdout=subprocess.DEVNULL,
        stderr=subprocess.STDOUT,
        start_new_session=True,
    )

    # Wait for Next.js to be ready
    ready = False
    start_time = time.time()
    while time.time() - start_time < 30:
        try:
            import urllib.request
            resp = urllib.request.urlopen(f"http://127.0.0.1:{WEB_PORT}", timeout=1)
            if resp.status in (200, 307, 308, 404):
                ready = True
                break
        except Exception:
            time.sleep(0.5)

    if not ready:
        print("Failed to connect to Next.js within 30 seconds.")
        web_proc.kill()
        sys.exit(1)

    print(f"Next.js ready at http://127.0.0.1:{WEB_PORT}")

    try:
        print("[3/4] Running headless Chromium via Playwright...")
        with sync_playwright() as p:
            browser = p.chromium.launch(headless=True)
            context = browser.new_context()
            page = context.new_page()
            page.on("console", lambda msg: print(f"BROWSER CONSOLE [{msg.type}]: {msg.text}"))
            page.on("pageerror", lambda err: print(f"BROWSER ERROR: {err}"))
            page.on("response", lambda res: print(f"RESPONSE [{res.status}]: {res.url}"))

            # 1. Visit root -> the public landing page (setup is needed), whose
            #    primary call to action leads to first-run setup.
            print("  Testing initial visit (expecting the public landing page)...")
            page.goto(f"http://127.0.0.1:{WEB_PORT}/")
            page.wait_for_selector("[data-testid=landing-primary-cta]")
            assert (
                page.url.rstrip("/") == f"http://127.0.0.1:{WEB_PORT}"
            ), f"Expected the landing page at /, got {page.url}"
            assert page.is_visible("text=What runs today")
            assert page.is_visible("text=Where this is going")
            print("  ✓ Landing page shown to a signed-out visitor")

            # 1a. The public brand (D-044): the name in the navigation and the
            #     browser title, and the mark served as an SVG icon.
            print("  Checking the Run Control brand on the landing page...")
            assert page.is_visible("header >> text=Run Control")
            assert page.title() == "Run Control", f"Landing title is {page.title()!r}"
            assert page.is_visible("text=Run coding agents on your machines. Keep control.")
            assert page.locator("text=Remote Orchestrator").count() == 0
            icon = page.locator("link[rel=icon]").first
            assert icon.get_attribute("type") == "image/svg+xml"
            icon_res = page.request.get(f"http://127.0.0.1:{WEB_PORT}{icon.get_attribute('href')}")
            assert icon_res.status == 200, f"Icon returned {icon_res.status}"
            assert icon_res.headers["content-type"].startswith("image/svg+xml")
            assert b"<svg" in icon_res.body()
            print("  ✓ Run Control name, title, tagline and SVG icon")

            # 1b. The landing offers the install guide, which must show this
            #     deployment's own address in the join command.
            print("  Following the landing's install link to /install...")
            page.click("[data-testid=landing-install-link]")
            page.wait_for_url("**/install", timeout=10000)
            assert "/install" in page.url, f"Expected /install, got {page.url}"
            page.wait_for_selector("text=Add a machine as a worker")
            assert page.is_visible("text=What you need")
            assert page.is_visible(f"text=http://127.0.0.1:{WEB_PORT}/downloads/install.sh")
            assert page.is_visible("text=tmux")
            assert page.is_visible("header >> text=Run Control")
            assert page.title() == "Install and use · Run Control", f"Install title is {page.title()!r}"
            print("  ✓ Install guide shown, with this deployment's join command")
            page.go_back()
            page.wait_for_selector("[data-testid=landing-primary-cta]")

            # 1c. Visiting /login while setup is still open redirects to /setup
            print("  Testing /login redirects to /setup while setup is open...")
            page.goto(f"http://127.0.0.1:{WEB_PORT}/login")
            page.wait_for_url("**/setup", timeout=10000)
            assert "/setup" in page.url, f"Expected /setup, got {page.url}"
            page.wait_for_selector("text=Initial Setup")
            assert page.is_visible("text=Run Control")
            print("  ✓ /login redirected to /setup while setup is open")

            # 2. Fill setup form
            print("  Filling setup form...")
            page.fill("input#setupToken", "7Q4M-TEST")
            page.fill("input#email", "admin@example.com")
            page.fill("input#password", "correct-horse-battery-staple")
            page.fill("input#confirmPassword", "correct-horse-battery-staple")
            page.click("button[type=submit]")

            # 3. Should land on home page "/"
            page.wait_for_url(f"http://127.0.0.1:{WEB_PORT}/", timeout=10000)
            assert page.url == f"http://127.0.0.1:{WEB_PORT}/", f"Expected home, got {page.url}"
            page.wait_for_selector("text=admin@example.com")
            assert page.is_visible("text=admin@example.com")
            assert page.is_visible("header >> text=Run Control")
            assert page.title() == "Run Control", f"Home title is {page.title()!r}"
            assert page.is_visible("text=+ Add Worker")
            # Empty dashboard state card
            page.wait_for_selector("text=Connect your first machine")
            assert page.is_visible("text=Connect your first machine")
            assert page.is_visible("text=curl -fsSL")
            print("  ✓ Setup completed, landed on home page with account email badge and connect command card")

            # 3b. The header's product link: named "Run Control" and drawn
            #     with the mark, at desktop and at phone width (where the
            #     visible name is hidden and the link keeps it as its label).
            for width in (1280, 375):
                page.set_viewport_size({"width": width, "height": 800})
                brand = page.locator("header").get_by_role("link", name="Run Control", exact=True)
                assert brand.count() == 1, f"No header link named Run Control at {width}px"
                assert brand.is_visible(), f"Header product link hidden at {width}px"
                mark = brand.locator("svg[aria-hidden=true]")
                assert mark.count() == 1 and mark.is_visible(), f"No mark in the header link at {width}px"
            page.set_viewport_size({"width": 1280, "height": 800})
            print("  ✓ Header product link named Run Control, with its mark, at 1280px and 375px")

            # 4. Open Add Worker Modal from Header
            print("  Testing '+ Add Worker' modal from header...")
            page.click("[data-testid=header-add-worker-button]")
            page.wait_for_selector("text=Add a Worker Machine")
            page.wait_for_selector("text=7Q4M-2XRA")
            assert page.is_visible("text=7Q4M-2XRA")
            assert page.is_visible("text=ro-worker join")
            print("  ✓ Join code and copy command visible in modal")
            # A long command must scroll inside its own box, not push Copy
            # and Done out of the dialog (at desktop and phone widths).
            for width in (1280, 375):
                page.set_viewport_size({"width": width, "height": 800})
                fits = page.evaluate(
                    """() => {
                        const d = document.querySelector('[role=dialog]');
                        const r = d.getBoundingClientRect();
                        const inside = (el) => {
                            const b = el.getBoundingClientRect();
                            return b.left >= r.left && b.right <= r.right;
                        };
                        const btn = (t) => [...d.querySelectorAll('button')]
                            .find((b) => b.textContent.trim() === t);
                        return d.scrollWidth <= d.clientWidth
                            && inside(btn('Copy')) && inside(btn('Done'));
                    }"""
                )
                assert fits, f"Add Worker dialog overflows at {width}px"
            page.set_viewport_size({"width": 1280, "height": 800})
            print("  ✓ Dialog content fits at 1280px and 375px")
            page.click("button:has-text('Done')")
            page.wait_for_selector("text=Add a Worker Machine", state="hidden")
            print("  ✓ Modal closed cleanly")

            # 5. Open Add Worker Modal from Empty Terminal State Link
            print("  Testing 'Or use a one-time code' link from empty state...")
            page.click("[data-testid=terminal-add-worker-button]")
            page.wait_for_selector("text=Add a Worker Machine")
            assert page.is_visible("text=7Q4M-2XRA")
            page.click("button[aria-label=Close]")
            page.wait_for_selector("text=Add a Worker Machine", state="hidden")
            print("  ✓ Empty state button opened modal, closed via ✕")

            # 6. Sign out, from the account menu (the header has no separate button)
            print("  Testing 'Sign out' in the account menu...")
            page.click("[data-testid=account-menu-button]")
            page.click("[data-testid=sign-out-button]")
            page.wait_for_url("**/login", timeout=10000)
            assert "/login" in page.url, f"Expected /login, got {page.url}"
            page.wait_for_selector("text=Sign In")
            assert page.is_visible("text=Sign In")
            assert page.is_visible("text=Run Control")
            print("  ✓ Successfully signed out and redirected to /login")

            # 7. Sign in again
            print("  Signing in again via /login...")
            page.fill("input#email", "admin@example.com")
            page.fill("input#password", "correct-horse-battery-staple")
            page.click("button[type=submit]")
            page.wait_for_url(f"http://127.0.0.1:{WEB_PORT}/", timeout=10000)
            assert page.url == f"http://127.0.0.1:{WEB_PORT}/"
            page.wait_for_selector("text=admin@example.com")
            print("  ✓ Re-authenticated, back on home page")

            browser.close()

        print("[4/4] ALL HEADLESS CHROMIUM VERIFICATION CHECKS PASSED! 🎉")

    finally:
        try:
            os.killpg(web_proc.pid, signal.SIGTERM)
            web_proc.wait(timeout=5)
        except Exception:
            try:
                os.killpg(web_proc.pid, signal.SIGKILL)
            except Exception:
                pass

if __name__ == "__main__":
    main()
