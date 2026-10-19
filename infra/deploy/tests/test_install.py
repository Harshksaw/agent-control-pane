"""Run installer stages with temporary config files and fake host services."""

import json
import os
from pathlib import Path
import subprocess
import tempfile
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

    def run_stage(self, stage, *args, host="app.review.invalid", extra="", **settings):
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
        script += "\nfetch_and_build() { :; }\nmigrate() { :; }\ninstall() { :; }\n"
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
        return subprocess.run(
            ["bash"], input=script, text=True, capture_output=True,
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

    # install copies files into out/ under their final names, so the test
    # can read what deploy-access would install.
    COPYING_INSTALL = r'''
install() {
    local src="${@: -2:1}" dst="${@: -1}"
    [ -f "$src" ] && cp "$src" "$TEST_OUT/$(basename "$dst")"
    return 0
}
'''

    def test_deploy_access_writes_a_forced_command_key_and_narrow_sudoers(self):
        out = self.root / "out"
        out.mkdir()
        (self.root / "etc/remote-orchestrator").mkdir(parents=True)  # install -d is stubbed
        key = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl ci-deploy"
        result = self.run_stage(
            "deploy-access", key, extra=self.COPYING_INSTALL, TEST_OUT=str(out),
        )
        self.assertEqual(result.returncode, 0, result.stderr + result.stdout)
        authorized = (out / "authorized_keys").read_text()
        self.assertEqual(
            authorized,
            'restrict,command="sudo -n /usr/local/sbin/ro-deploy \\"$SSH_ORIGINAL_COMMAND\\"" ' + key + "\n",
        )
        check = subprocess.run(
            ["ssh-keygen", "-l", "-f", str(out / "authorized_keys")],
            capture_output=True, text=True,
        )
        self.assertEqual(check.returncode, 0, check.stderr)
        self.assertEqual(
            (out / "ro-deploy").read_text(),
            "ro-deploy ALL=(root) NOPASSWD: /usr/local/sbin/ro-deploy\n",
        )
        self.assertIn(["passwd", "-l", "ro-deploy"], self.commands())
        self.assertEqual(
            (self.root / "etc/remote-orchestrator/deploy.env").read_text(),
            "RO_HOST=app.review.invalid\n",
        )

    def test_deploy_access_refuses_anything_but_one_ed25519_key(self):
        for key in ("ssh-rsa AAAAB3Nza x", 'ssh-ed25519 AAAAC3 x" ,command="id', "ssh-ed25519 AAAAC3 a\\b"):
            with self.subTest(key=key):
                result = self.run_stage("deploy-access", key)
                self.assertNotEqual(result.returncode, 0)
        self.assertFalse(any(c[0] in ("useradd", "passwd", "visudo") for c in self.commands()))


if __name__ == "__main__":
    unittest.main()
