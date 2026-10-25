"""Run installer stages with temporary config files and fake host services."""

import json
import os
from pathlib import Path
import subprocess
import tempfile
import time
import unittest


DEPLOY = Path(__file__).resolve().parents[1]

FAKE_COMMAND = r'''#!/usr/bin/python3
import json
import os
from pathlib import Path
import sys

name = Path(sys.argv[0]).name
args = sys.argv[1:]
with open(os.environ["TEST_CALLS"], "a") as log:
    log.write(json.dumps([name, *args]) + "\n")
if name == "id":
    print("0")
elif name == "dig":
    if "NS" in args:
        if args[-1] == "review.invalid":
            print("ns.authority.invalid.")
    elif "@ns.authority.invalid." not in args:
        sys.exit(1)
    elif "AAAA" not in args:
        print("127.0.0.1")
elif name == "nginx":
    sys.exit(int(os.environ.get("TEST_NGINX_FAILURE", "0")))
elif name == "systemctl":
    if args == ["is-active", "--quiet", "ro-worker"]:
        sys.exit(3 if os.environ.get("TEST_WORKER_FAILED") else 0)
    if args == ["restart", "ro-worker"]:
        sys.exit(int(os.environ.get("TEST_RESTART_FAILURE", "0")))
    if "status" in args:
        failed = bool(os.environ.get("TEST_WORKER_FAILED"))
        print("Active: failed" if failed else "Active: active (running)")
        sys.exit(3 if failed else 0)
elif name == "curl":
    if "-sI" in args:
        print("Cache-Control: no-store")
    elif "-w" in args:
        print("200" if any("/login" in arg for arg in args) else "401", end="")
elif name == "iptables" and "-S" in args:
    print("-P INPUT DROP")
'''


class InstallerTests(unittest.TestCase):
    def setUp(self):
        self.temporary = tempfile.TemporaryDirectory(prefix="ro-install-test-")
        self.addCleanup(self.temporary.cleanup)
        self.root = Path(self.temporary.name)
        self.bin = self.root / "bin"
        self.bin.mkdir()
        stub = self.bin / "stub"
        stub.write_text(FAKE_COMMAND)
        stub.chmod(0o755)
        for command in (
            "id", "dig", "nginx", "systemctl", "curl", "iptables",
            "runuser", "sleep", "journalctl", "certbot",
            "useradd", "passwd", "visudo",
        ):
            (self.bin / command).symlink_to(stub)
        self.calls = self.root / "calls.jsonl"
        self.opt = self.root / "opt"
        self.opt.mkdir()
        self.downloads = self.root / "downloads"
        self.lock = self.root / "ro-deploy.lock"

    def run_stage(self, stage, *args, host="app.review.invalid", extra="", parent_fd9=None, **settings):
        """Runs a stage. parent_fd9 "lock" runs it as every ro-deploy does:
        from a parent that holds the deploy lock on fd 9 and passes no
        setting; "lockfile" has fd 9 on the lock file without holding it;
        "other" opens fd 9 on another file."""
        etc = self.root / "etc"
        for directory in (
            "nginx/sites-available", "nginx/sites-enabled", "iptables",
            f"letsencrypt/live/{host}",
        ):
            (etc / directory).mkdir(parents=True, exist_ok=True)
        (etc / "iptables/rules.v4").write_text(
            "-A INPUT -p tcp -m tcp --dport 3000 -j ACCEPT\n"
        )
        # Keep the real stage functions; replace only host paths and external
        # build/migration/file-install operations needed by the update stage.
        script = (DEPLOY / "install.sh").read_text().split('\ncase "${1:-}" in', 1)[0]
        script = script.replace("/etc/", str(etc) + "/")
        script = script.replace("DEP=$ROOT/deploy", f"DEP={DEPLOY}")
        for old, new in (
            ("ROOT=/opt/remote-orchestrator", f"ROOT={self.opt}"),
            ("DOWNLOADS=/var/www/ro-downloads", f"DOWNLOADS={self.downloads}"),
            ("LOCK=/run/ro-deploy.lock", f"LOCK={self.lock}"),
        ):
            self.assertIn(old, script)
            script = script.replace(old, new)
        script += (
            "\nfetch_and_build() { DEPLOY_COMMIT=" + "a" * 40
            + " DEPLOY_VERSION=0.0.0-dev+aaaaaaaaaaaa WORKER_RELEASE=v1.0.0; }"
            "\nmigrate() { :; }\ninstall() { :; }\n"
        )
        script += extra
        quoted = " ".join("'" + a.replace("'", "'\\''") + "'" for a in (args or ("TEST-CODE",)))
        script += f"stage_{stage.replace('-', '_')} {quoted}\n"
        environment = dict(
            os.environ,
            PATH=f"{self.bin}:/usr/bin:/bin",
            RO_HOST=host,
            RO_PUBLIC_IP="127.0.0.1",
            TEST_CALLS=str(self.calls),
            **settings,
        )
        command = ["bash"]
        if parent_fd9 == "lock":
            command = ["bash", "-c", 'exec 9>"$1"; flock -n 9 || exit 99; exec bash', "parent", str(self.lock)]
        elif parent_fd9 == "lockfile":  # the lock file, but not its lock
            command = ["bash", "-c", 'exec 9>"$1"; exec bash', "parent", str(self.lock)]
        elif parent_fd9 == "other":
            command = ["bash", "-c", 'exec 9>"$1"; exec bash', "parent", str(self.root / "not-the-lock")]
        return subprocess.run(
            command, input=script, text=True, capture_output=True,
            env=environment, timeout=10,
        )

    def commands(self):
        return [json.loads(line) for line in self.calls.read_text().splitlines()]

    def test_invalid_nginx_restores_existing_site_and_stops_before_firewall(self):
        available = self.root / "etc/nginx/sites-available/app.review.invalid"
        enabled = self.root / "etc/nginx/sites-enabled/app.review.invalid"
        available.parent.mkdir(parents=True)
        enabled.parent.mkdir(parents=True)
        available.write_text("previous site\n")
        enabled.symlink_to(available)
        result = self.run_stage("tls", TEST_NGINX_FAILURE="1")
        self.assertNotEqual(result.returncode, 0, result.stdout)
        self.assertEqual(available.read_text(), "previous site\n")
        self.assertEqual(enabled.readlink(), available)
        self.assertFalse(any(call[0] == "iptables" for call in self.commands()))
        self.assertNotIn(["systemctl", "reload", "nginx"], self.commands())

    def test_invalid_new_nginx_site_is_removed(self):
        result = self.run_stage("tls", TEST_NGINX_FAILURE="1")
        self.assertNotEqual(result.returncode, 0, result.stdout)
        for directory in ("sites-available", "sites-enabled"):
            site = self.root / f"etc/nginx/{directory}/app.review.invalid"
            self.assertFalse(site.exists() or site.is_symlink())

    def test_valid_tls_reloads_nginx(self):
        result = self.run_stage("tls")
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIn(["systemctl", "reload", "nginx"], self.commands())

    def test_tls_finds_zone_for_apex_and_deep_subdomain(self):
        for host in ("review.invalid", "app.team.review.invalid"):
            with self.subTest(host=host):
                result = self.run_stage("tls", host=host)
                self.assertEqual(result.returncode, 0, result.stderr + result.stdout)

    def test_failed_worker_does_not_report_success(self):
        result = self.run_stage("worker", TEST_WORKER_FAILED="1")
        self.assertNotEqual(result.returncode, 0, result.stdout)
        self.assertNotIn("done.", result.stdout)

    def test_healthy_worker_reports_success(self):
        result = self.run_stage("worker")
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIn("done.", result.stdout)

    def test_update_propagates_worker_restart_failure(self):
        result = self.run_stage("update", TEST_RESTART_FAILURE="1")
        self.assertNotEqual(result.returncode, 0, result.stdout)

    def test_update_leaves_inactive_worker_stopped(self):
        result = self.run_stage("update", TEST_WORKER_FAILED="1")
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertNotIn(["systemctl", "restart", "ro-worker"], self.commands())

    def test_update_records_what_runs(self):
        result = self.run_stage("update")
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual((self.opt / "DEPLOYED").read_text(), "a" * 40 + "\n")
        info = (self.opt / "DEPLOYED_INFO").read_text()
        self.assertIn("ref=" + "a" * 40 + "\ncommit=" + "a" * 40 + "\n", info)
        self.assertIn("version=0.0.0-dev+aaaaaaaaaaaa\nworker_release=v1.0.0\n", info)
        self.assertRegex(info, r"deployed_at=\d{4}-\d\d-\d\dT")

    def test_update_of_a_release_records_the_tag(self):
        result = self.run_stage("update", RO_DEPLOY_REF="v1.0.0")
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual((self.opt / "DEPLOYED").read_text(), "v1.0.0\n")
        self.assertIn("ref=v1.0.0\ncommit=" + "a" * 40, (self.opt / "DEPLOYED_INFO").read_text())

    def hold_lock(self):
        """Holds the deploy lock, as a running ro-deploy does, until the
        test ends."""
        holder = subprocess.Popen(
            ["flock", str(self.lock), "sleep", "60"], stdout=subprocess.DEVNULL,
        )
        self.addCleanup(holder.wait)
        self.addCleanup(holder.kill)
        deadline = time.time() + 10
        while subprocess.run(["flock", "-n", str(self.lock), "true"]).returncode == 0:
            self.assertLess(time.time(), deadline, "the lock was never taken")
            time.sleep(0.02)

    def test_update_by_hand_waits_for_a_running_deploy(self):
        self.hold_lock()
        result = self.run_stage("update", RO_DEPLOY_LOCK_WAIT="1")
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("another deploy is running", result.stderr)
        self.assertNotIn(["systemctl", "restart", "ro-control-plane", "ro-web"], self.commands() if self.calls.exists() else [])
        self.assertFalse((self.opt / "DEPLOYED").exists())

    def test_update_run_by_ro_deploy_uses_its_lock(self):
        # Any ro-deploy, D-033's and D-040's included, holds the lock on fd 9
        # and sets nothing: install.sh goes on at once.
        result = self.run_stage("update", parent_fd9="lock", RO_DEPLOY_LOCK_WAIT="1")
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertTrue((self.opt / "DEPLOYED").exists())

    def test_an_unrelated_holder_still_blocks_whatever_fd9_or_settings_say(self):
        self.hold_lock()
        # No fd 9, fd 9 on another file, or on the lock file without its
        # lock; RO_DEPLOY_LOCKED (D-041's first try) means nothing.
        for parent in (None, "other", "lockfile"):
            with self.subTest(parent=parent):
                result = self.run_stage("update", parent_fd9=parent, RO_DEPLOY_LOCK_WAIT="1", RO_DEPLOY_LOCKED="1")
                self.assertNotEqual(result.returncode, 0)
                self.assertIn("another deploy is running", result.stderr)
                self.assertFalse((self.opt / "DEPLOYED").exists())

    def test_fd9_on_another_file_takes_the_lock_itself(self):
        result = self.run_stage("update", parent_fd9="other",
                                extra='record_deployed() { flock -n "$LOCK" true && echo FREE >&2 || echo HELD >&2; }\n')
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIn("HELD", result.stderr)

    def test_app_takes_the_lock_too(self):
        self.hold_lock()
        result = self.run_stage("app", RO_DEPLOY_LOCK_WAIT="1")
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("another deploy is running", result.stderr)
        self.assertFalse(any(c[0] == "docker" for c in self.commands()) if self.calls.exists() else False)

    def offered(self, head, latest, published):
        """offered_release for the commit tagged head, with LATEST and the
        published versions given."""
        src = self.opt / "src"
        if not src.exists():
            src.mkdir(parents=True)
            run_git(src, "init", "-q", "-b", "main")
            # v1.10.0 sorts after v1.9.0, and the rc is never offered.
            for tag in ("v1.0.0", "v1.1.0", "v1.9.0", "v1.10.0", "v1.11.0-rc1", "v2.0.0"):
                run_git(src, "commit", "-q", "--allow-empty", "-m", tag)
                run_git(src, "tag", tag)
        run_git(src, "checkout", "-q", "--detach", head)
        if self.downloads.exists():
            for f in sorted(self.downloads.rglob("*"), reverse=True):
                f.rmdir() if f.is_dir() else f.unlink()
            self.downloads.rmdir()
        self.downloads.mkdir()
        if latest is not None:
            (self.downloads / "LATEST").write_text(latest + "\n")
        for version in published:
            (self.downloads / version).mkdir()
            (self.downloads / version / "SHA256SUMS").write_text("x  y\n")
        result = self.run_stage("offered", extra="as_u() { \"$@\"; }\nstage_offered() { echo \"[$(offered_release)]\"; }\n")
        self.assertEqual(result.returncode, 0, result.stderr)
        return result.stdout.strip()

    def test_offered_release(self):
        everything = ("v1.0.0", "v1.1.0", "v1.9.0", "v1.10.0", "v1.11.0-rc1", "v2.0.0")
        for head, latest, published, want in (
            ("v2.0.0", "v2.0.0", everything, "v2.0.0"),
            # main past v1.10.0 (the rc is not final): v1.10.0, not v1.9.0.
            ("v1.11.0-rc1", "v1.10.0", everything, "v1.10.0"),
            # v2.0.0 is tagged but not published yet, LATEST still v1.10.0.
            ("v2.0.0", "v1.10.0", everything[:-1], "v1.10.0"),
            # Published but not yet LATEST: not offered.
            ("v2.0.0", "v1.10.0", everything, "v1.10.0"),
            # A release that failed to publish is passed over.
            ("v1.10.0", "v1.10.0", ("v1.0.0", "v1.1.0"), "v1.1.0"),
            # An older commit (a rollback): never newer than the code.
            ("v1.1.0", "v2.0.0", everything, "v1.1.0"),
            ("v1.0.0", None, everything, ""),
            ("v1.0.0", "garbage", everything, ""),
            ("v1.0.0", "v1.0.0", (), ""),
        ):
            with self.subTest(head=head, latest=latest, published=published):
                self.assertEqual(self.offered(head, latest, published), f"[{want}]")


def run_git(cwd, *args):
    subprocess.run(
        ["git", "-c", "user.name=t", "-c", "user.email=t@example.com", *args],
        cwd=cwd, check=True, capture_output=True, text=True,
    )


if __name__ == "__main__":
    unittest.main()
