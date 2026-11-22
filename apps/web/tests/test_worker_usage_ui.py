"""AI usage on the fleet cards, the fleet header and the worker page (D-053, U4;
the native reader's caption, "cost incomplete" and "as of", D-058 N7; Install
CodeBurn from the dashboard, D-088).

The control plane is the workspace test's mock, with workers carrying `usage`
in every state the API can send. Build first (`pnpm build` in apps/web), then
`python3 tests/test_worker_usage_ui.py`.
"""

import copy
import datetime
import http.server
import json
import os
import signal
import subprocess
import sys
import threading
import time
import urllib.request

from playwright.sync_api import sync_playwright

sys.path.insert(0, os.path.dirname(__file__))
import test_full_width_ui as width  # noqa: E402
import test_workspace_ui as mock  # noqa: E402

MOCK_PORT = 8899
WEB_PORT = 3899
BASE = f"http://127.0.0.1:{WEB_PORT}"


def iso(minutes_ago=0, minutes_ahead=0):
    t = datetime.datetime.now(datetime.timezone.utc) + datetime.timedelta(minutes=minutes_ahead - minutes_ago)
    return t.strftime("%Y-%m-%dT%H:%M:%SZ")


TODAY = datetime.date.today().isoformat()


def figures(cost, **over):
    t = {
        "cost_usd": cost, "calls": 220, "sessions": 3, "input_tokens": 444, "output_tokens": 157080,
        "cache_read_tokens": 60783562, "cache_write_tokens": 508359, "cache_hit_pct": 99.6,
    }
    t.update(over)
    return t


def window(label, pct, minutes_ahead=130):
    return {"label": label, "used_pct": pct, "resets_at": iso(minutes_ahead=minutes_ahead)}


def usage(status="ok", agents=None, **over):
    u = {
        "status": status, "reader": "codeburn", "reader_version": "0.9.27", "collected_at": iso(1),
        "day": TODAY, "detail": None, "agents": agents or [],
    }
    u.update(over)
    return u


def worker(wid, name, usage_value, status="online"):
    w = copy.deepcopy(mock.workers_db[0])
    w.update({"id": wid, "display_name": name, "name": name, "host_name": name, "status": status, "usage": usage_value})
    w["capabilities"]["agents"] = ["claude-code", "codex"]
    return w


def seed():
    base = copy.deepcopy(mock.workers_db[0])
    mock.workers_db[:] = [
        worker("wrk_ok", "alpha", usage(agents=[
            {"agent_type": "claude-code", "plan": "Max 5x", "today": figures(9.683), "quota_unavailable": False,
             "quota": [window("5-hour", 77), window("Weekly", 11, 60 * 30)]},
            {"agent_type": "codex", "plan": "Plus", "today": figures(2.5, input_tokens=1000, output_tokens=2000,
             cache_read_tokens=3000, cache_write_tokens=4000), "quota_unavailable": False,
             "quota": [window("5-hour", 93)]},
        ])),
        worker("wrk_second", "bravo", usage(agents=[
            {"agent_type": "claude-code", "plan": None, "today": figures(1.25), "quota": [], "quota_unavailable": True},
        ])),
        worker("wrk_other_day", "charlie", usage(day="2000-01-01", agents=[
            {"agent_type": "claude-code", "plan": None, "today": figures(500), "quota": [], "quota_unavailable": False},
        ])),
        worker("wrk_none", "delta-nocodeburn", usage("not_installed", detail="CodeBurn is not on this machine's PATH", reader_version=None, day=None)),
        worker("wrk_old", "echo-oldburn", usage("unsupported", reader_version="0.10.0", day=None)),
        # No npm on the machine: the command to run by hand, and why no button.
        worker("wrk_nonpm", "kilo-nonpm", usage("not_installed", detail="CodeBurn is not on this machine's PATH", reader_version=None, day=None)),
        worker("wrk_failed", "foxtrot", usage("failed", detail="timed out", day=None)),
        worker("wrk_off", "golf", usage("off", detail="switched off with RO_USAGE=off", day=None)),
        worker("wrk_null", "hotel", None),
        worker("wrk_stale_offline", "india", usage(collected_at=iso(125), agents=[
            {"agent_type": "claude-code", "plan": None, "today": figures(3), "quota": [window("5-hour", 40)], "quota_unavailable": False},
        ]), status="offline"),
        # The worker's own reader (D-058): Claude Code with an unpriced model and
        # no CodeBurn for its windows; Codex's windows from its files, 2 h old.
        worker("wrk_native", "juliet", usage(reader="native", reader_version="0.6.0", agents=[
            {"agent_type": "claude-code", "plan": None, "today": figures(1.0, cost_incomplete=True),
             "quota": [], "quota_unavailable": True, "quota_as_of": None},
            {"agent_type": "codex", "plan": "plus", "today": figures(0.5, cost_incomplete=False),
             "quota": [window("5-hour", 8)], "quota_unavailable": False, "quota_as_of": iso(120)},
        ])),
    ]
    for w in mock.workers_db:
        mock.sessions_db.setdefault(w["id"], [])
    readers = {"wrk_native": reader(), "wrk_none": reader(), "wrk_old": reader(installed="0.10.0"),
               "wrk_nonpm": reader(npm=False), "wrk_ok": reader(installed="0.9.27")}
    for w in mock.workers_db:
        if w["id"] in readers:
            w["usage_reader"] = readers[w["id"]]
    del base


def reader(npm=True, installed="", state="idle", reason=""):
    return {"state": state, "installed_version": installed, "offered_version": "0.9.27",
            "npm_available": npm, "reason": reason, "reported_at": iso(0)}


# What each worker's mock does with Install CodeBurn (D-088): "install" takes
# it and ends it installed a moment later, with plan windows in the usage;
# anything else is a refusal with that reason.
install_asks = []
install_answer = {"wrk_native": "install", "wrk_none": "an install is already running"}


def finish_install(wid):
    time.sleep(1.5)
    w = next(w for w in mock.workers_db if w["id"] == wid)
    w["usage_reader"] = reader(installed="0.9.27", state="installed")
    claude = next(a for a in w["usage"]["agents"] if a["agent_type"] == "claude-code")
    claude.update({"quota_unavailable": False, "quota": [window("5-hour", 21)]})


class Handler(mock.MockControlPlaneHandler):
    def do_POST(self):
        parts = self.path.split("?")[0].split("/")
        if self.path.startswith("/api/v1/workers/") and self.path.endswith("/usage/reader/install"):
            wid = parts[4]
            install_asks.append(wid)
            answer = install_answer.get(wid)
            if answer == "install":
                w = next(w for w in mock.workers_db if w["id"] == wid)
                w["usage_reader"] = reader(state="installing")
                threading.Thread(target=finish_install, args=(wid,), daemon=True).start()
                status, body = 202, {"request_id": "ureq_01"}
            else:
                status, body = 409, {"type": "about:blank", "title": "Conflict", "status": 409,
                                     "code": "refused", "detail": answer or "no"}
            self.send_response(status)
            self.send_header("Content-Type", "application/json" if status == 202 else "application/problem+json")
            self.end_headers()
            self.wfile.write(json.dumps(body).encode())
            return
        super().do_POST()


def text(page, testid):
    return page.inner_text(f"[data-testid={testid}]").strip()


def check_fleet(browser):
    print("  1. The fleet cards and header...")
    page = browser.new_context(
        viewport={"width": 1280, "height": 900}, extra_http_headers={"Cookie": "ro_session=valid_session"}
    ).new_page()
    page.goto(f"{BASE}/")
    page.wait_for_selector("[data-testid=worker-card-wrk_ok]")

    # The header sums today's cost over workers that report ok for the latest day.
    page.wait_for_selector("[data-testid=usage-fleet-cost]")
    header = text(page, "usage-fleet-cost")
    # 9.683 + 2.5 + 1.25 + 3 + 1 + 0.5; charlie is on another day; juliet's is incomplete.
    assert header.startswith("$17.93+"), header
    assert "API-equivalent cost today" in header
    assert page.locator("[data-testid=usage-fleet-cost]").get_attribute("data-incomplete") == "true"
    print(f"  ✓ fleet header: {header}, marked incomplete")

    ok = "usage-wrk_ok"
    assert text(page, f"{ok}-claude-code-cost") == "$9.68"
    assert "61M tokens" in text(page, f"{ok}-claude-code"), text(page, f"{ok}-claude-code")
    assert text(page, f"{ok}-codex-cost") == "$2.50"
    assert page.locator(f"[data-testid={ok}-claude-code-cost]").get_attribute("data-incomplete") is None
    print("  ✓ a card shows each agent's cost and tokens")

    nat = "usage-wrk_native"
    cost = page.locator(f"[data-testid={nat}-claude-code-cost]")
    assert cost.inner_text().startswith("$1.00+") and cost.get_attribute("data-incomplete") == "true"
    assert page.locator(f"[data-testid={nat}-claude-code-cost] .sr-only").inner_text().strip() == "(cost incomplete)"
    assert "Cost incomplete" in cost.get_attribute("title")
    assert text(page, f"{nat}-codex-cost") == "$0.50"
    assert text(page, f"{nat}-codex-as-of") == "limits as of 2h ago", text(page, f"{nat}-codex-as-of")
    assert page.locator(f"[data-testid={ok}-claude-code-as-of], [data-testid={ok}-codex-as-of]").count() == 0
    print("  ✓ an incomplete cost is marked +, and Codex's windows from its files say how old they are")

    five = page.locator(f"[data-testid={ok}-claude-code-window-5h]")
    week = page.locator(f"[data-testid={ok}-claude-code-window-week]")
    assert five.get_attribute("data-tone") == "warn" and "77%" in five.inner_text()
    assert week.get_attribute("data-tone") == "ok" and "11%" in week.inner_text()
    assert "resets in" in five.get_attribute("title")
    red = page.locator(f"[data-testid={ok}-codex-window-5h]")
    assert red.get_attribute("data-tone") == "bad" and "93%" in red.inner_text()
    print("  ✓ plan windows with their percent and the reset time on hover: green at 11%, amber at 77%, red at 93%")

    bar = page.locator(f"[data-testid={ok}-claude-code-window-5h] [role=progressbar]")
    assert bar.get_attribute("aria-valuenow") == "77"
    print("  ✓ the bar is a progressbar with its value")

    # Fresh figures have no age stamp; an offline worker's do.
    assert page.locator(f"[data-testid={ok}-age]").count() == 0
    stale = page.locator("[data-testid=usage-wrk_stale_offline-age]")
    page.wait_for_selector("[data-testid=usage-wrk_stale_offline-age]")
    assert "ago" in stale.inner_text()
    print("  ✓ an age stamp only on old figures or an offline worker")

    for wid, expect in {
        "wrk_none": "Usage needs CodeBurn on this machine",
        "wrk_old": "CodeBurn 0.10.0 is not one this worker reads",
        "wrk_failed": "Usage could not be read",
        "wrk_off": "Usage off",
    }.items():
        assert expect in text(page, f"usage-{wid}-notice"), (wid, text(page, f"usage-{wid}-notice"))
    assert page.locator("[data-testid=usage-wrk_null], [data-testid=usage-wrk_null-notice]").count() == 0
    print("  ✓ every state says what it is; a worker with no report shows nothing")
    page.context.close()


def check_details(browser):
    print("  2. The worker page's Usage section...")
    ctx = browser.new_context(
        viewport={"width": 900, "height": 900}, extra_http_headers={"Cookie": "ro_session=valid_session"}
    )
    page = ctx.new_page()

    def open_details(wid):
        page.goto(f"{BASE}/workers/{wid}?tab=details")
        page.wait_for_selector("[data-testid=details-usage]")

    open_details("wrk_ok")
    d = "usage-details"
    assert "$9.68" in text(page, f"{d}-claude-code")
    body = text(page, f"{d}-claude-code")
    for part in ("Max 5x", "Calls", "220", "Cache hit", "100%", "Input tokens", "444", "Output tokens", "157K", "Cache read", "61M", "Cache write", "508K"):
        assert part in body, (part, body)
    assert "Plus" in text(page, f"{d}-codex")
    assert "not a bill" in text(page, f"{d}-age")
    assert "by CodeBurn 0.9.27" in text(page, f"{d}-age")
    assert page.locator(f"[data-testid$=-cost-incomplete], [data-testid$=-as-of]").count() == 0
    print("  ✓ the full figures per agent, the plan, and the note that the cost is not a bill")

    open_details("wrk_native")
    assert "by the worker itself (ro-worker 0.6.0)" in text(page, f"{d}-age"), text(page, f"{d}-age")
    assert "$1.00+" in text(page, f"{d}-claude-code")
    assert "Cost incomplete" in text(page, f"{d}-claude-code-cost-incomplete")
    assert page.locator(f"[data-testid={d}-codex-cost-incomplete]").count() == 0
    no_quota = text(page, f"{d}-claude-code-no-quota")
    assert "only from CodeBurn" in no_quota and "could not be read" not in no_quota, no_quota
    assert "Plan limits as of 2h ago" in text(page, f"{d}-codex-as-of"), text(page, f"{d}-codex-as-of")
    print("  ✓ the native reader: its caption, cost incomplete, why Claude Code has no limits, Codex's 'as of'")

    # Install CodeBurn (D-088): a button instead of the command, a question
    # that names the command, then installing, installed, and the limits.
    nq = f"{d}-claude-code-no-quota-install"
    assert page.locator(f"[data-testid={d}-claude-code-no-quota-command]").count() == 0
    assert text(page, f"{nq}-button") == "Install CodeBurn 0.9.27"
    page.click(f"[data-testid={nq}-button]")
    page.wait_for_selector(f"[data-testid={nq}-dialog]")
    q = text(page, f"{nq}-dialog-text")
    assert "npm install --global --prefix ~/.local --ignore-scripts codeburn@0.9.27" in q, q
    assert install_asks == [], "asked before the confirmation"
    page.click(f"[data-testid={nq}-confirm]")
    page.wait_for_selector(f"[data-testid={nq}][data-state=installing]")
    assert install_asks == ["wrk_native"], install_asks
    page.wait_for_selector(f"[data-testid={d}-claude-code-window-5h]", timeout=15000)
    print("  ✓ Install CodeBurn: asked first with the exact command, then installing, then the plan limits")

    open_details("wrk_second")
    assert "could not be read" in text(page, f"{d}-claude-code-no-quota")
    assert page.locator(f"[data-testid={d}-claude-code-no-quota-command]").count() == 0
    print("  ✓ 'plan limits could not be read' when CodeBurn had none")

    open_details("wrk_none")
    assert "Usage needs CodeBurn" in text(page, f"{d}-notice")
    assert "RO_USAGE_READER=codeburn" in text(page, f"{d}-notice")
    # A refusal says the worker's reason and leaves the button.
    page.click(f"[data-testid={d}-notice-install-button]")
    page.click(f"[data-testid={d}-notice-install-confirm]")
    page.wait_for_selector(f"[data-testid={d}-notice-install-problem]")
    assert text(page, f"{d}-notice-install-problem") == "The worker did not install CodeBurn: an install is already running."
    assert page.is_visible(f"[data-testid={d}-notice-install-button]")
    open_details("wrk_old")
    assert "0.10.0" in text(page, f"{d}-notice")
    assert text(page, f"{d}-notice-install-button") == "Update CodeBurn to 0.9.27"
    open_details("wrk_nonpm")
    assert "npm is not on this machine's PATH" in text(page, f"{d}-notice-install-text")
    assert page.locator(f"[data-testid={d}-notice-install-button]").count() == 0
    assert text(page, f"{d}-notice-command") == "npm install -g codeburn@0.9.27"
    print("  ✓ a refusal with its reason; Update over an older CodeBurn; no npm: the command by hand")
    open_details("wrk_failed")
    assert "timed out" in text(page, f"{d}-notice")
    open_details("wrk_null")
    assert "has not reported its usage yet" in text(page, f"{d}-none")
    print("  ✓ the notice, its install command, and the not-yet-reported state")
    ctx.close()


def check_narrow(browser):
    print("  3. 390 px...")
    ctx = browser.new_context(
        viewport={"width": 390, "height": 800}, extra_http_headers={"Cookie": "ro_session=valid_session"}
    )
    page = ctx.new_page()
    page.goto(f"{BASE}/")
    page.wait_for_selector("[data-testid=usage-wrk_ok]")
    scroll = page.evaluate("document.documentElement.scrollWidth - document.documentElement.clientWidth")
    assert scroll <= 0, f"fleet: horizontal scroll {scroll}px"
    page.goto(f"{BASE}/workers/wrk_ok?tab=details")
    page.wait_for_selector("[data-testid=usage-details]")
    scroll = page.evaluate("document.documentElement.scrollWidth - document.documentElement.clientWidth")
    assert scroll <= 0, f"details: horizontal scroll {scroll}px"
    # wrk_native has CodeBurn by now (check_details installed it); wrk_old
    # still offers Update, and its question must fit too.
    page.goto(f"{BASE}/workers/wrk_old?tab=details")
    page.wait_for_selector("[data-testid=usage-details-notice-install-button]")
    scroll = page.evaluate("document.documentElement.scrollWidth - document.documentElement.clientWidth")
    assert scroll <= 0, f"install button: horizontal scroll {scroll}px"
    page.click("[data-testid=usage-details-notice-install-button]")
    page.wait_for_selector("[data-testid=usage-details-notice-install-dialog]")
    box = page.locator("[data-testid=usage-details-notice-install-dialog]").bounding_box()
    assert box and box["x"] >= 0 and box["x"] + box["width"] <= 390, box
    print("  ✓ no sideways scroll on the fleet page or the usage section; the install question fits at 390 px")
    ctx.close()


def main():
    seed()
    server = http.server.ThreadingHTTPServer(("127.0.0.1", MOCK_PORT), Handler)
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
                urllib.request.urlopen(f"{BASE}/login", timeout=1)
                break
            except Exception:
                time.sleep(0.5)
        else:
            sys.exit("Next.js did not start within 30 seconds")
        with sync_playwright() as p:
            browser = p.chromium.launch(headless=True)
            check_fleet(browser)
            check_details(browser)
            check_narrow(browser)
            browser.close()
        print("ALL WORKER USAGE CHECKS PASSED")
    finally:
        try:
            os.killpg(web.pid, signal.SIGTERM)
            web.wait(timeout=5)
        except Exception:
            os.killpg(web.pid, signal.SIGKILL)


if __name__ == "__main__":
    main()
