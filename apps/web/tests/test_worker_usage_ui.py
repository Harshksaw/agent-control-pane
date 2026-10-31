"""AI usage on the fleet cards, the fleet header and the worker page (D-053, U4;
the native reader's caption, "cost incomplete" and "as of", D-058 N7).

The control plane is the workspace test's mock, with workers carrying `usage`
in every state the API can send. Build first (`pnpm build` in apps/web), then
`python3 tests/test_worker_usage_ui.py`.
"""

import copy
import datetime
import http.server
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
    del base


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
    assert text(page, f"{d}-claude-code-no-quota-command") == "npm install -g codeburn@0.9.27"
    assert "Plan limits as of 2h ago" in text(page, f"{d}-codex-as-of"), text(page, f"{d}-codex-as-of")
    print("  ✓ the native reader: its caption, cost incomplete, why Claude Code has no limits, Codex's 'as of'")

    open_details("wrk_second")
    assert "could not be read" in text(page, f"{d}-claude-code-no-quota")
    assert page.locator(f"[data-testid={d}-claude-code-no-quota-command]").count() == 0
    print("  ✓ 'plan limits could not be read' when CodeBurn had none")

    open_details("wrk_none")
    assert "Usage needs CodeBurn" in text(page, f"{d}-notice")
    assert "RO_USAGE_READER=codeburn" in text(page, f"{d}-notice")
    assert text(page, f"{d}-notice-command") == "npm install -g codeburn@0.9.27"
    open_details("wrk_old")
    assert "0.10.0" in text(page, f"{d}-notice")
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
    page.goto(f"{BASE}/workers/wrk_native?tab=details")
    page.wait_for_selector("[data-testid=usage-details-claude-code-no-quota]")
    scroll = page.evaluate("document.documentElement.scrollWidth - document.documentElement.clientWidth")
    assert scroll <= 0, f"native details: horizontal scroll {scroll}px"
    print("  ✓ no sideways scroll on the fleet page or the usage section")
    ctx.close()


def main():
    seed()
    server = http.server.ThreadingHTTPServer(("127.0.0.1", MOCK_PORT), mock.MockControlPlaneHandler)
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
