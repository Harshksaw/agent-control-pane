"""Run ro-deploy against a real git repository with fake host services."""

import json
import os
from pathlib import Path
import subprocess
import tempfile
import unittest


DEPLOY = Path(__file__).resolve().parents[1]

# Logs every call; systemctl fails when TEST_BACKUP_FAILURE is set, runuser
# runs what follows "--" as the current user.
FAKE_COMMAND = r'''#!/usr/bin/python3
import json
import os
from pathlib import Path
import sys

name = Path(sys.argv[0]).name
args = sys.argv[1:]
with open(os.environ["TEST_CALLS"], "a") as log:
    log.write(json.dumps([name, *args]) + "\n")
if name == "systemctl":
    sys.exit(1 if os.environ.get("TEST_BACKUP_FAILURE") else 0)
if name == "runuser":
    rest = args[args.index("--") + 1:]
    os.execvp(rest[0], rest)
'''

# The release's own install.sh: records the update, fails for the ref in
# TEST_FAIL_REF, and, like install.sh since D-040, writes DEPLOYED_INFO when
# TEST_INFO names it (worker_release from TEST_RELEASE).
FAKE_INSTALL = r'''#!/usr/bin/env bash
echo "[\"update\", \"$RO_DEPLOY_REF\", \"$RO_HOST\", \"$1\"]" >>"$TEST_CALLS"
[ "$RO_DEPLOY_REF" != "${TEST_FAIL_REF:-}" ] || exit 1
if [ -n "${TEST_INFO:-}" ]; then
	printf 'ref=%s\ncommit=%s\nversion=fake\nworker_release=%s\n' "$RO_DEPLOY_REF" \
		"$(git -C "$TEST_SRC" rev-parse "$RO_DEPLOY_REF^{commit}")" "${TEST_RELEASE:-}" >"$TEST_INFO"
fi
'''


def rev_parse(cwd, ref):
    return subprocess.run(
        ["git", "rev-parse", ref], cwd=cwd, check=True, capture_output=True, text=True,
    ).stdout.strip()


def git(cwd, *args):
    subprocess.run(
        ["git", "-c", "user.name=t", "-c", "user.email=t@example.com", *args],
        cwd=cwd, check=True, capture_output=True, text=True,
    )


class RoDeployTests(unittest.TestCase):
    def setUp(self):
        self.temporary = tempfile.TemporaryDirectory(prefix="ro-deploy-test-")
        self.addCleanup(self.temporary.cleanup)
        self.root = Path(self.temporary.name)
        self.bin = self.root / "bin"
        self.bin.mkdir()
        stub = self.bin / "stub"
        stub.write_text(FAKE_COMMAND)
        stub.chmod(0o755)
        for command in ("systemctl", "runuser"):
            (self.bin / command).symlink_to(stub)
        self.calls = self.root / "calls.jsonl"
        self.calls.touch()

        # origin: main has v1.0.0 and v1.1.0; v1.2.0 is on a side branch.
        origin = self.root / "origin"
        origin.mkdir()
        git(origin, "init", "-q", "-b", "main")
        (origin / "infra/deploy").mkdir(parents=True)
        for tag in ("v1.0.0", "v1.1.0"):
            (origin / "infra/deploy/install.sh").write_text(FAKE_INSTALL + f"# {tag}\n")
            git(origin, "add", "-A")
            git(origin, "commit", "-q", "-m", tag)
            git(origin, "tag", "-a", tag, "-m", tag)
        # Two commits of main after v1.1.0: main moved on past the release.
        self.main = []
        for name in ("c3", "c4"):
            (origin / "infra/deploy/install.sh").write_text(FAKE_INSTALL + f"# {name}\n")
            git(origin, "commit", "-q", "-am", name)
            self.main.append(rev_parse(origin, "HEAD"))
        self.head = self.main[-1]
        git(origin, "checkout", "-q", "-b", "side", "v1.1.0")
        (origin / "infra/deploy/install.sh").write_text(FAKE_INSTALL + "# side\n")
        git(origin, "commit", "-q", "-am", "side")
        git(origin, "tag", "-a", "v1.2.0", "-m", "v1.2.0")
        self.side = rev_parse(origin, "HEAD")
        git(origin, "checkout", "-q", "main")
        self.v110 = rev_parse(origin, "v1.1.0^{commit}")

        self.opt = self.root / "opt"
        self.opt.mkdir()
        git(self.root, "clone", "-q", str(origin), str(self.opt / "src"))
        self.etc = self.root / "etc"
        self.etc.mkdir()
        (self.etc / "deploy.env").write_text("RO_HOST=app.review.invalid\n")
        self.latest = self.root / "LATEST"
        self.deployed = self.opt / "DEPLOYED"
        self.info = self.opt / "DEPLOYED_INFO"

    def run_deploy(self, tag, latest=None, deployed="v1.0.0", **settings):
        if latest is not None:
            self.latest.write_text(latest + "\n")
        if deployed is not None:
            self.deployed.write_text(deployed + "\n")
        script = (DEPLOY / "ro-deploy").read_text()
        for old, new in (
            ("ROOT=/opt/remote-orchestrator", f"ROOT={self.opt}"),
            ("LATEST=/var/www/ro-downloads/LATEST", f"LATEST={self.latest}"),
            ("ENV_FILE=/etc/remote-orchestrator/deploy.env", f"ENV_FILE={self.etc / 'deploy.env'}"),
            ("LOCK=/run/ro-deploy.lock", f"LOCK={self.root / 'lock'}"),
            ("command -v systemd-cat", "command -v no-systemd-cat-in-tests"),
            ("HOME=/home/$U", f"HOME={self.root}"),
        ):
            self.assertIn(old, script)
            script = script.replace(old, new)
        path = self.root / "ro-deploy"
        path.write_text(script)
        environment = dict(
            os.environ,
            PATH=f"{self.bin}:/usr/bin:/bin",
            TEST_CALLS=str(self.calls),
            TEST_SRC=str(self.opt / "src"),
            GIT_CONFIG_NOSYSTEM="1",
            **settings,
        )
        return subprocess.run(
            ["bash", str(path), tag], text=True, capture_output=True,
            env=environment, timeout=30,
        )

    def commands(self):
        return [json.loads(line) for line in self.calls.read_text().splitlines()]

    def updates(self):
        return [c[1] for c in self.commands() if c[0] == "update"]

    def backups(self):
        return [c for c in self.commands() if c[0] == "systemctl"]

    def test_only_a_plain_final_version_is_accepted(self):
        for tag in ("", "v1.1", "v1.1.0-rc1", "1.1.0", "v1.1.0 --help", "v1.1.0;id", "$(id)", "--version"):
            with self.subTest(tag=tag):
                result = self.run_deploy(tag, latest=tag)
                self.assertNotEqual(result.returncode, 0)
                self.assertIn("only a final release", result.stderr)
        self.assertEqual(self.commands(), [])

    def test_refuses_a_version_that_is_not_latest(self):
        result = self.run_deploy("v1.0.0", latest="v1.1.0", deployed="v0.9.0")
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("LATEST is 'v1.1.0'", result.stderr)
        self.assertEqual(self.backups(), [])

    def test_refuses_a_tag_that_is_not_on_main(self):
        result = self.run_deploy("v1.2.0", latest="v1.2.0")
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("not on main", result.stderr)
        self.assertEqual(self.backups(), [])
        self.assertEqual(self.updates(), [])

    def test_does_nothing_when_already_deployed(self):
        result = self.run_deploy("v1.1.0", latest="v1.1.0", deployed="v1.1.0")
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIn("already deployed", result.stdout)
        self.assertEqual(self.backups(), [])

    def test_backs_up_then_deploys_with_the_releases_own_script(self):
        result = self.run_deploy("v1.1.0", latest="v1.1.0")
        self.assertEqual(result.returncode, 0, result.stderr + result.stdout)
        cmds = self.commands()
        backup = cmds.index(["systemctl", "start", "ro-backup.service"])
        update = cmds.index(["update", "v1.1.0", "app.review.invalid", "update"])
        self.assertLess(backup, update)
        self.assertEqual(self.deployed.read_text().strip(), "v1.1.0")

    def test_a_failed_backup_deploys_nothing(self):
        result = self.run_deploy("v1.1.0", latest="v1.1.0", TEST_BACKUP_FAILURE="1")
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("backup failed", result.stderr)
        self.assertEqual(self.updates(), [])
        self.assertEqual(self.deployed.read_text().strip(), "v1.0.0")

    def test_a_failed_update_redeploys_the_previous_version(self):
        result = self.run_deploy("v1.1.0", latest="v1.1.0", TEST_FAIL_REF="v1.1.0")
        self.assertNotEqual(result.returncode, 0)
        self.assertEqual(self.updates(), ["v1.1.0", "v1.0.0"])
        self.assertEqual(self.deployed.read_text().strip(), "v1.0.0")
        self.assertIn("back on v1.0.0", result.stdout)

    def test_a_failed_update_with_nothing_recorded_just_fails(self):
        self.deployed.unlink(missing_ok=True)
        result = self.run_deploy("v1.1.0", latest="v1.1.0", deployed=None, TEST_FAIL_REF="v1.1.0")
        self.assertNotEqual(result.returncode, 0)
        self.assertEqual(self.updates(), ["v1.1.0"])
        self.assertFalse(self.deployed.exists())

    def test_refuses_without_the_host_file(self):
        (self.etc / "deploy.env").unlink()
        result = self.run_deploy("v1.1.0", latest="v1.1.0")
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("infra/ci/install.sh", result.stderr)
        self.assertEqual(self.backups(), [])

    # ---- commits of main (D-040) --------------------------------------------

    def test_only_a_full_lowercase_commit_is_accepted(self):
        sha = self.head
        for ref in (sha[:39], sha + "0", sha.upper(), sha + "\n", sha + " x", "-" + sha[1:], "origin/main", "HEAD"):
            with self.subTest(ref=ref):
                result = self.run_deploy(ref)
                self.assertNotEqual(result.returncode, 0)
                self.assertIn("full commit of main", result.stderr)
        self.assertEqual(self.commands(), [])

    def test_deploys_the_head_of_main_over_an_older_release(self):
        result = self.run_deploy(self.head, deployed="v1.1.0")
        self.assertEqual(result.returncode, 0, result.stderr + result.stdout)
        cmds = self.commands()
        backup = cmds.index(["systemctl", "start", "ro-backup.service"])
        update = cmds.index(["update", self.head, "app.review.invalid", "update"])
        self.assertLess(backup, update)
        self.assertEqual(self.deployed.read_text(), self.head + "\n")
        # An install.sh from before D-040 writes no DEPLOYED_INFO: ro-deploy does.
        info = self.info.read_text()
        self.assertIn(f"ref={self.head}\ncommit={self.head}\n", info)
        self.assertIn("worker_release=\n", info)

    def test_keeps_the_info_install_sh_wrote(self):
        result = self.run_deploy(self.head, deployed="v1.1.0", TEST_INFO=str(self.info), TEST_RELEASE="v1.1.0")
        self.assertEqual(result.returncode, 0, result.stderr + result.stdout)
        self.assertIn("version=fake\nworker_release=v1.1.0\n", self.info.read_text())

    def test_a_commit_that_is_no_longer_the_head_is_skipped(self):
        result = self.run_deploy(self.main[0], deployed="v1.1.0")
        self.assertEqual(result.returncode, 75, result.stderr + result.stdout)
        self.assertIn("head of main is now", result.stdout)
        self.assertEqual(self.backups(), [])
        self.assertEqual(self.deployed.read_text(), "v1.1.0\n")

    def test_an_older_commit_never_replaces_a_newer_one(self):
        # c3 is older than the deployed c4: not the head, so skipped.
        result = self.run_deploy(self.main[0], deployed=self.head)
        self.assertEqual(result.returncode, 75)
        # The head, when what runs is not part of it (deployed from a side
        # branch): refused, nothing done.
        result = self.run_deploy(self.head, deployed=self.side)
        self.assertEqual(result.returncode, 1)
        self.assertIn("backwards or sideways", result.stderr)
        self.assertEqual(self.backups(), [])

    def test_refuses_when_what_is_deployed_cannot_be_found(self):
        result = self.run_deploy(self.head, deployed="f" * 40)
        self.assertEqual(result.returncode, 1)
        self.assertIn("cannot find the deployed", result.stderr)
        self.assertEqual(self.backups(), [])

    def test_a_deployed_commit_is_a_no_op(self):
        for deployed in (self.head,):
            result = self.run_deploy(self.head, deployed=deployed)
            self.assertEqual(result.returncode, 0, result.stderr)
            self.assertIn("already deployed", result.stdout)
        # Deployed as the release that names the same commit.
        result = self.run_deploy(self.v110, deployed="v1.1.0")
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIn("already deployed (as v1.1.0)", result.stdout)
        self.assertEqual(self.backups(), [])

    def test_main_deploys_can_be_switched_off(self):
        (self.etc / "deploy.env").write_text("RO_HOST=app.review.invalid\nRO_DEPLOY_MAIN=off\n")
        result = self.run_deploy(self.head, deployed="v1.1.0")
        self.assertEqual(result.returncode, 75)
        self.assertIn("main deploys are off", result.stdout)
        self.assertEqual(self.commands(), [])
        # Releases still deploy.
        result = self.run_deploy("v1.1.0", latest="v1.1.0")
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(self.updates(), ["v1.1.0"])

    def test_an_unknown_switch_value_fails(self):
        (self.etc / "deploy.env").write_text("RO_HOST=app.review.invalid\nRO_DEPLOY_MAIN=yes\n")
        result = self.run_deploy(self.head, deployed="v1.1.0")
        self.assertEqual(result.returncode, 1)
        self.assertIn("must be on or off", result.stderr)
        self.assertEqual(self.commands(), [])

    def test_a_failed_commit_deploy_puts_the_previous_one_back(self):
        result = self.run_deploy(self.head, deployed="v1.1.0", TEST_FAIL_REF=self.head)
        self.assertEqual(result.returncode, 1)
        self.assertEqual(self.updates(), [self.head, "v1.1.0"])
        self.assertEqual(self.deployed.read_text(), "v1.1.0\n")

    def test_a_failed_release_deploy_puts_the_previous_commit_back(self):
        v100 = rev_parse(self.root / "origin", "v1.0.0^{commit}")
        result = self.run_deploy("v1.1.0", latest="v1.1.0", deployed=v100, TEST_FAIL_REF="v1.1.0")
        self.assertEqual(result.returncode, 1)
        self.assertEqual(self.updates(), ["v1.1.0", v100])
        self.assertEqual(self.deployed.read_text(), v100 + "\n")

    # ---- a release and main together (D-040) ---------------------------------

    def test_a_release_main_already_runs_past_is_built_again_not_rolled_back(self):
        result = self.run_deploy("v1.1.0", latest="v1.1.0", deployed=self.head)
        self.assertEqual(result.returncode, 0, result.stderr + result.stdout)
        self.assertEqual(self.updates(), [self.head])
        self.assertIn("already contains v1.1.0", result.stdout)
        self.assertEqual(self.deployed.read_text(), self.head + "\n")

    def test_a_release_already_offered_by_the_deployed_commit_is_a_no_op(self):
        self.info.write_text(f"ref={self.head}\ncommit={self.head}\nversion=x\nworker_release=v1.1.0\n")
        result = self.run_deploy("v1.1.0", latest="v1.1.0", deployed=self.head)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIn("already offered", result.stdout)
        self.assertEqual(self.backups(), [])
        # The same info about another commit does not count.
        self.info.write_text(f"ref=x\ncommit={self.main[0]}\nversion=x\nworker_release=v1.1.0\n")
        result = self.run_deploy("v1.1.0", latest="v1.1.0", deployed=self.head)
        self.assertEqual(self.updates(), [self.head])

    def test_a_release_of_the_deployed_commit_is_built_as_the_release(self):
        result = self.run_deploy("v1.1.0", latest="v1.1.0", deployed=self.v110)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(self.updates(), ["v1.1.0"])
        self.assertEqual(self.deployed.read_text(), "v1.1.0\n")
        # And then main's request for that same commit is a no-op.
        self.calls.write_text("")
        result = self.run_deploy(self.v110, deployed=None)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(self.backups(), [])

    def test_a_newer_release_replaces_an_older_commit(self):
        v100 = rev_parse(self.root / "origin", "v1.0.0^{commit}")
        result = self.run_deploy("v1.1.0", latest="v1.1.0", deployed=v100)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(self.updates(), ["v1.1.0"])


if __name__ == "__main__":
    unittest.main()
