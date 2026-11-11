"""ro-heartbeat with fake curl and systemctl, and checks on what may leave the
machine (D-070): nginx's traffic format and Vector's allowlists."""

import json
import re
import shutil
import subprocess
import tempfile
import unittest
from pathlib import Path

HERE = Path(__file__).resolve().parents[1]
REPO = HERE.parents[2]
HEARTBEAT = HERE / "ro-heartbeat"

# curl: records its argv and stdin. A local check (an http:// URL on the
# command line) is answered from TEST_READY_BODY / TEST_DASH_CODE; with -K -
# the URL is in the config on stdin, which is what a heartbeat must use.
FAKE_CURL = r"""#!/usr/bin/python3
import json, os, sys
args = sys.argv[1:]
stdin = "" if sys.stdin.isatty() else sys.stdin.read() if "-K" in args else ""
with open(os.environ["TEST_CALLS"], "a") as log:
    log.write(json.dumps({"argv": args, "stdin": stdin}) + "\n")
url = next((a for a in args if a.startswith("http://")), "")
if url.endswith("/ready"):
    body = os.environ.get("TEST_READY_BODY")
    if body is None:
        sys.exit(7)
    sys.stdout.write(body)
elif url.endswith("/login"):
    sys.stdout.write(os.environ.get("TEST_DASH_CODE", "200"))
"""

FAKE_SYSTEMCTL = r"""#!/usr/bin/python3
import os, sys
down = os.environ.get("TEST_DOWN_UNITS", "").split()
unit = sys.argv[-1]
if "--quiet" not in sys.argv:
    print("failed" if unit in down else "active")
sys.exit(3 if unit in down else 0)
"""

URL = "https://uptime.betterstack.com/api/v1/heartbeat/SECRETTOKEN"


class Heartbeat(unittest.TestCase):
    def setUp(self):
        self.dir = tempfile.TemporaryDirectory()
        d = Path(self.dir.name)
        (d / "bin").mkdir()
        for name, body in (("curl", FAKE_CURL), ("systemctl", FAKE_SYSTEMCTL)):
            p = d / "bin" / name
            p.write_text(body)
            p.chmod(0o755)
        self.calls = d / "calls"
        self.env = {
            "PATH": f"{d / 'bin'}:/usr/bin:/bin",
            "TEST_CALLS": str(self.calls),
        }

    def tearDown(self):
        self.dir.cleanup()

    def run_hb(self, *args, **env):
        e = dict(self.env, **env)
        r = subprocess.run(
            ["bash", str(HEARTBEAT), *args],
            env=e,
            capture_output=True,
            check=False,
            text=True,
            timeout=30,
        )
        calls = (
            [json.loads(l) for l in self.calls.read_text().splitlines()]
            if self.calls.exists()
            else []
        )
        return r, calls

    def heartbeats(self, calls):
        return [c for c in calls if "-K" in c["argv"]]

    def test_a_ping_keeps_the_url_out_of_argv(self):
        r, calls = self.run_hb("ping", "backup", "success", RO_HEARTBEAT_BACKUP_URL=URL)
        self.assertEqual(r.returncode, 0, r.stderr)
        hb = self.heartbeats(calls)
        self.assertEqual(len(hb), 1)
        self.assertEqual(hb[0]["stdin"], f'url = "{URL}"\n')
        for c in calls:
            self.assertNotIn("SECRETTOKEN", " ".join(c["argv"]))

    def test_a_failed_unit_reports_fail_with_a_plain_reason(self):
        _, calls = self.run_hb(
            "ping", "backup", 'exit-code"; rm -rf /', RO_HEARTBEAT_BACKUP_URL=URL
        )
        stdin = self.heartbeats(calls)[0]["stdin"]
        self.assertIn(f'url = "{URL}/fail"', stdin)
        data = re.search(r'data = "(.*)"', stdin).group(1)
        self.assertNotIn('"', data)
        self.assertNotIn(";", data)
        self.assertTrue(data.startswith("backup ended with exit-code"))

    def test_no_url_sends_nothing(self):
        r, calls = self.run_hb("ping", "backup")
        self.assertEqual(r.returncode, 0)
        self.assertEqual(self.heartbeats(calls), [])

    def test_a_non_https_url_is_never_used(self):
        _, calls = self.run_hb(
            "ping", "backup", RO_HEARTBEAT_BACKUP_URL="http://example.com/x"
        )
        self.assertEqual(self.heartbeats(calls), [])

    def test_check_reports_each_piece_on_its_own(self):
        _, calls = self.run_hb(
            "check",
            RO_HEARTBEAT_CONTROL_PLANE_URL=URL + "cp",
            RO_HEARTBEAT_DASHBOARD_URL=URL + "dash",
            RO_HEARTBEAT_RO_CI_URL=URL + "ci",
            RO_HEARTBEAT_RO_RELEASE_URL=URL + "rel",
            TEST_READY_BODY='{"status":"ready","checks":{"database":"ok"}}',
            TEST_DASH_CODE="502",
            TEST_DOWN_UNITS="ro-release.service",
        )
        sent = {
            re.search(r'url = "([^"]+)"', c["stdin"]).group(1): c["stdin"]
            for c in self.heartbeats(calls)
        }
        self.assertIn(URL + "cp", sent)
        self.assertIn(URL + "ci", sent)
        self.assertIn(URL + "dash/fail", sent)
        self.assertIn("dashboard answered HTTP 502", sent[URL + "dash/fail"])
        self.assertIn(URL + "rel/fail", sent)
        self.assertIn("ro-release.service is failed", sent[URL + "rel/fail"])

    def test_a_database_down_fails_the_control_plane_heartbeat(self):
        _, calls = self.run_hb(
            "check",
            RO_HEARTBEAT_CONTROL_PLANE_URL=URL,
            TEST_READY_BODY='{"status":"not_ready","checks":{"database":"unavailable"}}',
        )
        hb = self.heartbeats(calls)
        self.assertEqual(len(hb), 1)
        self.assertIn("/fail", hb[0]["stdin"])
        self.assertIn("database unavailable", hb[0]["stdin"])

    def test_a_silent_control_plane_fails_too(self):
        _, calls = self.run_hb(
            "check", RO_HEARTBEAT_CONTROL_PLANE_URL=URL
        )  # no TEST_READY_BODY: curl fails
        self.assertIn(
            "control plane did not answer", self.heartbeats(calls)[0]["stdin"]
        )


class WhatLeaves(unittest.TestCase):
    def test_the_traffic_log_never_writes_a_query_string_or_headers(self):
        text = (HERE / "nginx-ro-traffic.conf").read_text()
        fmt = text[text.index("log_format") : text.index(";", text.index("log_format"))]
        for banned in (
            "$request ",
            '$request"',
            "$request_uri",
            "$args",
            "$query_string",
            "$arg_",
            "$http_cookie",
            "$cookie_",
            "$http_referer",
            "$http_authorization",
            "$request_body",
        ):
            self.assertNotIn(banned, fmt, banned)
        self.assertIn('"path":"$uri"', fmt)
        # D-082: no request header of any kind, the user agent included.
        self.assertNotIn("$http_", fmt)
        self.assertNotIn("$cookie_", fmt)
        vec = (HERE / "vector.yaml").read_text()
        self.assertNotIn('"agent"', vec)
        self.assertNotIn("r.upgrade", vec)

    def test_vector_placeholders_are_the_env_files_names(self):
        placeholders = set(
            re.findall(r"@@([A-Z_]+)@@", (HERE / "vector.yaml").read_text())
        )
        env_names = set(
            re.findall(
                r"^(RO_BETTERSTACK_[A-Z_]+)=",
                (HERE / "betterstack.env.example").read_text(),
                re.MULTILINE,
            )
        )
        self.assertEqual(placeholders, env_names)
        script = (HERE / "install.sh").read_text()
        for p in placeholders:
            self.assertIn(p, script)

    def test_a_rendered_config_passes_the_installers_leftover_check(self):
        # install.sh refuses a render that still holds a placeholder. Its
        # check must not trip on vector.yaml's comments (it did on 10 Nov).
        script = (HERE / "install.sh").read_text()
        m = re.search(r"grep -nE '([^']+)' \"\$tmp\"", script)
        self.assertIsNotNone(m, "install.sh's leftover check not found")
        rendered = re.sub(r"@@[A-Z_]+@@", "value", (HERE / "vector.yaml").read_text())
        found = subprocess.run(
            ["grep", "-nE", m.group(1)], input=rendered, text=True, capture_output=True
        )
        self.assertEqual(found.returncode, 1, found.stdout)
        unrendered = subprocess.run(
            ["grep", "-nE", m.group(1)],
            input=(HERE / "vector.yaml").read_text(),
            text=True,
            capture_output=True,
        )
        self.assertEqual(unrendered.returncode, 0)

    @unittest.skipUnless(shutil.which("vector"), "Vector is not installed here")
    def test_vector_accepts_the_rendered_config_as_the_installer_checks_it(self):
        # Rendered with harmless values and validated with install.sh's own
        # flags, under a name without a .yaml ending, as install.sh does.
        script = (HERE / "install.sh").read_text()
        m = re.search(r"vector validate ([^\"]+)\"\$tmp\"", script)
        self.assertIsNotNone(m, "install.sh's vector validate not found")
        rendered = re.sub(
            r"@@([A-Z_]+)@@",
            lambda v: "in.example.com" if v.group(1).endswith("_HOST") else "token",
            (HERE / "vector.yaml").read_text(),
        )
        with tempfile.TemporaryDirectory() as d:
            conf = Path(d) / ".vector.yaml.AbC123"
            conf.write_text(rendered)
            out = subprocess.run(
                ["vector", "validate", *m.group(1).split(), str(conf)],
                capture_output=True,
                text=True,
            )
        self.assertEqual(out.returncode, 0, out.stdout + out.stderr)

    def test_the_journal_source_starts_on_this_hosts_systemd(self):
        # Vector refuses current_boot_only: false on systemd 250-257 (Ubuntu
        # 24.04 has 255), and the unit then never starts (10 Nov).
        vec = (HERE / "vector.yaml").read_text()
        self.assertNotRegex(vec, r"(?m)^\s*current_boot_only:\s*false")
        self.assertRegex(vec, r"(?m)^\s*since_now:\s*true")

    def test_the_app_allowlist_matches_the_error_reports(self):
        go = (REPO / "go/internal/platform/observability/observability.go").read_text()
        block = go[go.index("var reportedAttrs") :]
        block = block[: block.index("\n}\n")]
        consts = dict(
            re.findall(
                r'^\s*(\w+)\s*=\s*"(\w+)"',
                (REPO / "go/internal/platform/logging/logging.go").read_text(),
                re.MULTILINE,
            )
        )
        go_keys = {consts[k] for k in re.findall(r"logging\.(\w+):", block)}
        go_keys |= set(re.findall(r'"(\w+)":\s*true', block))
        go_keys.discard("service")  # Vector ships the service as its own field

        vec = (HERE / "vector.yaml").read_text()
        keep = vec[vec.index("keep = [") :]
        keep = keep[: keep.index("]")]
        vec_keys = set(re.findall(r'"(\w+)"', keep))
        self.assertEqual(go_keys, vec_keys)

    def test_vector_no_longer_logs_in_to_postgres(self):
        # D-079: the control plane reports Postgres's statistics; Vector has
        # no database login, and install.sh only drops the old role.
        vec = (HERE / "vector.yaml").read_text()
        self.assertNotIn("postgresql_metrics", vec)
        script = (HERE / "install.sh").read_text()
        self.assertNotIn("CREATE ROLE", script)
        self.assertNotIn("GRANT", script)

    def test_metrics_are_scraped_from_loopback(self):
        vec = (HERE / "vector.yaml").read_text()
        self.assertIn('endpoints: ["http://127.0.0.1:9180/metrics"]', vec)
        self.assertIn("inputs: [host, control_plane]", vec)
        self.assertIn("metrics_addr=127.0.0.1:9180", (HERE / "install.sh").read_text())

    def test_the_backup_dropin_cannot_fail_the_backup(self):
        text = (HERE / "ro-backup-betterstack.conf").read_text()
        self.assertIn(
            "ExecStopPost=-/usr/local/bin/ro-heartbeat ping backup ${SERVICE_RESULT}",
            text,
        )
        self.assertIn("EnvironmentFile=-", text)

    def test_the_timer_runs_as_a_fixed_user_that_can_ask_systemd(self):
        # dbus-daemon drops a DynamicUser it cannot resolve, and the ro-ci and
        # ro-release checks then report "unknown" (seen on production, 6 Nov).
        unit = (HERE / "ro-heartbeat.service").read_text()
        self.assertNotRegex(unit, r"(?m)^DynamicUser=")
        self.assertIn("\nUser=ro-heartbeat\n", unit)
        script = (HERE / "install.sh").read_text()
        install = script[script.index("install_heartbeats() {") :]
        install = install[: install.index("\n}\n")]
        self.assertIn("useradd --system", install)
        self.assertIn("--shell /usr/sbin/nologin", install)
        self.assertIn("userdel ro-heartbeat", script)


if __name__ == "__main__":
    unittest.main()
