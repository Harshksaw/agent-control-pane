"""Run infra/ci/install.sh with temporary directories and fake host commands."""

import hashlib
import io
import json
import os
from pathlib import Path
import subprocess
import tarfile
import tempfile
import unittest


INSTALL = Path(__file__).resolve().parents[1] / "install.sh"

# Logs every call. curl serves files from TEST_FILES by the URL's last part;
# install and chown drop owners (the test is not root); runuser pretends to
# be the user: ro-ci and ro-release may read the token, only ro-release the
# signing key, ro-ci may run ro-ci-check (exit 2, its usage); TEST_RUN_READS
# lets ro-ci-run read both. go "builds" a script; ro-release-sign's prints a
# key pair.
FAKE = r'''#!/usr/bin/python3
import json
import os
from pathlib import Path
import sys

name = Path(sys.argv[0]).name
args = sys.argv[1:]
if "TEST_CALLS" in os.environ:  # not under env -i (the go build)
    with open(os.environ["TEST_CALLS"], "a") as log:
        log.write(json.dumps([name, *args]) + "\n")
if name == "id":
    sys.exit(0 if args == ["-u"] and print("0") is None else 1)
if name == "getent":
    sys.exit(2)
if name == "curl":
    url = args[-1]
    out = args[args.index("-o") + 1] if "-o" in args else None
    path = Path(os.environ["TEST_FILES"]) / url.rsplit("/", 1)[-1]
    if not path.exists():
        sys.exit(22)
    if out:
        Path(out).write_bytes(path.read_bytes())
    else:
        sys.stdout.write(path.read_text())
if name == "install":
    clean, skip = [], False
    for a in args:
        if skip:
            skip = False
        elif a in ("-o", "-g"):
            skip = True
        else:
            clean.append(a)
    os.execv("/usr/bin/install", ["install", *clean])
if name == "docker":
    if args[0] == "inspect":
        sys.exit(1)
if name == "runuser":
    user, rest = args[1], args[args.index("--") + 1:]
    if rest[:2] == ["test", "-r"]:
        readers = {"github-token": ("ro-ci", "ro-release"), "signing.key": ("ro-release",),
                   "deploy-key": ("ro-release",)}
        allowed = readers[Path(rest[2]).name]
        sys.exit(0 if user in allowed or (user == "ro-ci-run" and os.environ.get("TEST_RUN_READS")) else 1)
    if rest[0] == "sudo":
        sys.exit(2)
if name == "ssh-keygen" and "-y" in args:
    print("ssh-ed25519 DEPLOYPUB again")
    sys.exit(0)
if name == "ssh-keygen":
    key = Path(args[args.index("-f") + 1])
    key.write_text("DEPLOYKEY\n")
    Path(str(key) + ".pub").write_text("ssh-ed25519 DEPLOYPUB " + args[args.index("-C") + 1] + "\n")
if name == "go":
    out = Path(args[args.index("-o") + 1])
    if out.name == "ro-release-sign":
        out.write_text("#!/bin/sh\necho 'private (secret RELEASE_SIGNING_KEY): PRIVKEY'\n"
                       "echo 'public  (go/internal/worker/update/keys.go): PUBKEY'\n")
    else:
        # Records what git would trust, for the test to read back.
        trusted = [os.environ.get(f"GIT_CONFIG_{k}_0") for k in ("KEY", "VALUE")]
        out.write_text("#!/bin/sh\n# " + json.dumps([os.environ.get("GIT_CONFIG_COUNT"), *trusted]) + "\n")
    out.chmod(0o755)
'''


def tarball(members):
    buf = io.BytesIO()
    with tarfile.open(fileobj=buf, mode="w:gz") as tar:
        for path, body in members.items():
            info = tarfile.TarInfo(path)
            info.size, info.mode = len(body), 0o755
            tar.addfile(info, io.BytesIO(body))
    return buf.getvalue()


class InstallTests(unittest.TestCase):
    def setUp(self):
        self.temporary = tempfile.TemporaryDirectory(prefix="ro-ci-install-test-")
        self.addCleanup(self.temporary.cleanup)
        self.root = Path(self.temporary.name)
        self.bin = self.root / "bin"
        self.bin.mkdir()
        stub = self.bin / "stub"
        stub.write_text(FAKE)
        stub.chmod(0o755)
        for command in (
            "id", "getent", "groupadd", "useradd", "usermod", "passwd", "curl", "install",
            "chown", "docker", "visudo", "systemctl", "runuser", "chmod", "ssh-keygen",
        ):
            (self.bin / command).symlink_to(stub)
        self.calls = self.root / "calls.jsonl"

        # The task release, as GitHub serves it.
        self.files = self.root / "files"
        self.files.mkdir()
        arch = {"aarch64": "arm64", "arm64": "arm64", "x86_64": "amd64"}[os.uname().machine]
        self.task_tgz = f"task_linux_{arch}.tar.gz"
        body = tarball({"task": b"#!/bin/sh\necho task\n", "LICENSE": b"MIT"})
        (self.files / self.task_tgz).write_bytes(body)
        digest = hashlib.sha256(body).hexdigest()
        host_keys = ["ssh-ed25519 GITHUBHOST", "ecdsa-sha2-nistp256 GH2"]
        (self.files / "meta").write_text(json.dumps({"ssh_keys": host_keys}))
        (self.files / "task_checksums.txt").write_text(f"{'0' * 64}  other.tar.gz\n{digest}  {self.task_tgz}\n")

        self.opt = self.root / "opt"
        go = self.opt / "toolchain/bin/go"  # stands in for the go install
        go.parent.mkdir(parents=True)
        go.symlink_to(stub)

    def run_install(self, stdin="ghp_test\n", **env):
        environment = dict(
            os.environ,
            PATH=f"{self.bin}:/usr/bin:/bin",
            TEST_CALLS=str(self.calls), TEST_FILES=str(self.files),
            RO_CI_TOOLS="task",
            RO_CI_ETC=str(self.root / "etc/ro-ci"), RO_CI_OPT=str(self.opt),
            RO_CI_STATE=str(self.root / "var/ro-ci"), RO_CI_RUN_HOME=str(self.root / "var/ro-ci-run"),
            RO_CI_UNIT_DIR=str(self.root / "systemd"), RO_CI_SUDOERS=str(self.root / "sudoers-ro-ci"),
            RO_RELEASE_STATE=str(self.root / "var/ro-release"), RO_RELEASE_ETC=str(self.root / "etc/ro-release"),
            RO_RELEASE_DOWNLOADS=str(self.root / "www"), RO_DEPLOY_STATE=str(self.root / "var/ro-deploy"),
            RO_DEPLOY_ETC=str(self.root / "etc/remote-orchestrator"), RO_CI_SBIN=str(self.root / "sbin"),
            **{"RO_HOST": "ci.review.invalid", **env},
        )
        (self.root / "systemd").mkdir(exist_ok=True)
        (self.root / "sbin").mkdir(exist_ok=True)
        return subprocess.run(
            ["bash", str(INSTALL)], input=stdin, text=True, capture_output=True, env=environment, timeout=60,
        )

    def commands(self):
        return [json.loads(line) for line in self.calls.read_text().splitlines()] if self.calls.exists() else []

    def git_config(self, path):
        result = subprocess.run(["git", "config", "--file", str(path), "--get-all", "safe.directory"],
                                capture_output=True, text=True, check=True)
        return result.stdout.splitlines()

    def test_fresh_install(self):
        result = self.run_install()
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        calls = self.commands()

        for user, home in (("ro-ci", "var/ro-ci"), ("ro-ci-run", "var/ro-ci-run")):
            self.assertIn(["useradd", "--system", "--user-group", "--home-dir", str(self.root / home),
                           "--shell", "/usr/sbin/nologin", user], calls)
        self.assertIn(["usermod", "-a", "-G", "ro-gh,ro-ci-run", "ro-ci"], calls)
        self.assertFalse(any(c[0] == "usermod" and "ro-ci-run" == c[-1] for c in calls), "ro-ci-run joined a group")

        task = self.opt / "toolchain/bin/task"
        self.assertTrue(task.is_symlink())
        self.assertEqual(task.resolve(), (self.opt / "toolchain/task-3.54.0/bin/task").resolve())
        self.assertTrue((self.opt / "bin/ro-ci").exists())
        self.assertEqual((self.opt / "bin/ro-ci-check").read_text(), (INSTALL.parent / "ro-ci-check").read_text())
        # The build trusts the checkout: env -i dropped sudo's SUDO_UID.
        self.assertEqual((self.opt / "bin/ro-ci").read_text().splitlines()[1],
                         "# " + json.dumps(["1", "safe.directory", str(INSTALL.parents[2])]))
        # ro-ci-run trusts ro-ci's mirror; `git -c` would not reach upload-pack.
        gitconfig = self.root / "var/ro-ci-run/.gitconfig"
        self.assertEqual(self.git_config(gitconfig), [str(self.root / "var/ro-ci/repo.git")])
        self.assertIn(["chown", "ro-ci-run:ro-ci-run", str(gitconfig)], calls)

        token = self.root / "etc/ro-ci/github-token"
        self.assertEqual(token.read_text(), "ghp_test\n")
        self.assertEqual(oct(token.stat().st_mode & 0o777), "0o640")
        self.assertIn(["chown", "root:ro-gh", str(token)], calls)

        run = next(c for c in calls if c[:2] == ["docker", "run"])
        for want in ("--tmpfs", "/var/lib/postgresql/data", "127.0.0.1:5434:5432", "postgres:17-alpine",
                     "org.remote-orchestrator.role=ci-postgres",
                     f"{self.opt}/postgres-init:/docker-entrypoint-initdb.d:ro"):
            self.assertIn(want, run)
        self.assertTrue((self.opt / "postgres-init/01-test-database.sql").exists())

        sudoers = (self.root / "sudoers-ro-ci").read_text()
        self.assertEqual(sudoers, f"ro-ci ALL=(ro-ci-run) NOPASSWD: {self.opt}/bin/ro-ci-check\n")
        unit = (self.root / "systemd/ro-ci.service").read_text()
        for want in ("User=ro-ci", "ExecStart=/opt/ro-ci/bin/ro-ci watch", "ProtectHome=yes", "MemoryMax=8G"):
            self.assertIn(want, unit)
        for want in (["systemctl", "daemon-reload"], ["systemctl", "enable", "--quiet", "ro-ci"],
                     ["systemctl", "restart", "ro-ci"],
                     ["systemctl", "enable", "--quiet", "ro-release", "ro-deploy-request.path"]):
            self.assertIn(want, calls)

        # Releases.
        self.assertIn(["usermod", "-a", "-G", "ro-gh", "ro-release"], calls)
        etc = self.root / "etc/ro-release"
        self.assertEqual((etc / "signing.key").read_text(), "PRIVKEY\n")
        self.assertEqual((etc / "signing.pub").read_text(), "PUBKEY\n")
        self.assertIn(["chown", "root:ro-release", str(etc / "signing.key")], calls)
        self.assertIn(["chmod", "0640", str(etc / "signing.key")], calls)
        self.assertIn("PUBKEY", result.stdout)
        # Automatic releases (D-085): the deploy key, and GitHub's host keys.
        self.assertEqual((etc / "deploy-key").read_text(), "DEPLOYKEY\n")
        self.assertIn(["chown", "root:ro-release", str(etc / "deploy-key")], calls)
        self.assertIn(["chmod", "0640", str(etc / "deploy-key")], calls)
        self.assertIn("ssh-ed25519 DEPLOYPUB ro-release@ci.review.invalid", result.stdout)
        self.assertIn("Allow write access", result.stdout)
        self.assertEqual((etc / "github_known_hosts").read_text(),
                         "github.com ssh-ed25519 GITHUBHOST\ngithub.com ecdsa-sha2-nistp256 GH2\n")
        self.assertEqual((etc / "release.env").read_text(), "RO_RELEASE_DOWNLOAD_URL=https://ci.review.invalid/downloads\n")
        self.assertEqual((self.root / "etc/remote-orchestrator/deploy.env").read_text(),
                         "RO_HOST=ci.review.invalid\nRO_DEPLOY_MAIN=on\n")
        for program in ("ro-deploy", "ro-deploy-request"):
            self.assertTrue((self.root / "sbin" / program).exists(), program)
        self.assertTrue((self.opt / "bin/ro-release-build").exists())
        for unit in ("ro-release.service", "ro-deploy-request.path", "ro-deploy-request.service"):
            self.assertTrue((self.root / "systemd" / unit).exists(), unit)

    def test_a_second_run_keeps_the_token_and_reuses_the_toolchain(self):
        self.assertEqual(self.run_install().returncode, 0)
        self.calls.unlink()
        result = self.run_install(stdin="")
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual((self.root / "etc/ro-ci/github-token").read_text(), "ghp_test\n")
        self.assertEqual((self.root / "etc/ro-release/signing.key").read_text(), "PRIVKEY\n")
        calls = self.commands()
        downloads = [c for c in calls if c[0] == "curl" and c[-1] != "https://api.github.com/meta"]
        self.assertFalse(downloads, "the toolchain was downloaded again")
        self.assertFalse(any(c[0] == "ssh-keygen" for c in calls), "a new deploy key was made")
        self.assertEqual((self.root / "etc/ro-release/deploy-key").read_text(), "DEPLOYKEY\n")

    def test_a_lost_public_key_is_made_again_from_the_private_one(self):
        self.assertEqual(self.run_install().returncode, 0)
        (self.root / "etc/ro-release/deploy-key.pub").unlink()
        result = self.run_install(stdin="")
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual((self.root / "etc/ro-release/deploy-key").read_text(), "DEPLOYKEY\n")
        self.assertIn("DEPLOYPUB again", (self.root / "etc/ro-release/deploy-key.pub").read_text())

    def test_github_out_of_reach_keeps_the_host_keys_and_installs(self):
        self.assertEqual(self.run_install().returncode, 0)
        (self.files / "meta").unlink()
        result = self.run_install(stdin="")
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIn("could not read GitHub's ssh host keys", result.stderr)
        self.assertIn("GITHUBHOST", (self.root / "etc/ro-release/github_known_hosts").read_text())

    def test_the_mirror_is_trusted_once_and_other_git_settings_are_kept(self):
        gitconfig = self.root / "var/ro-ci-run/.gitconfig"
        gitconfig.parent.mkdir(parents=True)
        gitconfig.write_text("[user]\n\tname = kept\n")
        self.assertEqual(self.run_install().returncode, 0)
        self.assertEqual(self.run_install(stdin="").returncode, 0)
        self.assertEqual(self.git_config(gitconfig), [str(self.root / "var/ro-ci/repo.git")])
        self.assertIn("name = kept", gitconfig.read_text())

    def test_no_token_fails(self):
        result = self.run_install(stdin="\n")
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("no token given", result.stderr)
        self.assertFalse((self.root / "etc/ro-ci/github-token").exists())

    def test_a_bad_checksum_installs_nothing(self):
        host_keys = ["ssh-ed25519 GITHUBHOST", "ecdsa-sha2-nistp256 GH2"]
        (self.files / "meta").write_text(json.dumps({"ssh_keys": host_keys}))
        (self.files / "task_checksums.txt").write_text(f"{'f' * 64}  {self.task_tgz}\n")
        result = self.run_install()
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("checksum mismatch", result.stderr)
        self.assertFalse((self.opt / "toolchain/task-3.54.0").exists())
        self.assertFalse((self.opt / "toolchain/bin/task").exists())

    def test_fails_when_the_runner_can_read_the_token(self):
        result = self.run_install(TEST_RUN_READS="1")
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("ro-ci-run can read the token", result.stderr)

    def test_leaves_the_shared_deploy_folder_as_it_is(self):
        shared = self.root / "etc/remote-orchestrator"
        self.assertEqual(self.run_install().returncode, 0)
        self.assertIn(["install", "-d", "-m", "0750", "-o", "root", "-g", "root", str(shared)], self.commands())

        (shared / "deploy.env").write_text("RO_HOST=kept.invalid\n")
        self.calls.unlink()
        self.assertEqual(self.run_install(stdin="").returncode, 0)
        self.assertFalse(any(c[0] == "install" and str(shared) in c for c in self.commands()),
                         "an existing shared folder was re-owned")
        # The main-deploy switch is added once; a value already there is kept.
        self.assertEqual((shared / "deploy.env").read_text(), "RO_HOST=kept.invalid\nRO_DEPLOY_MAIN=on\n")
        (shared / "deploy.env").write_text("RO_HOST=kept.invalid\nRO_DEPLOY_MAIN=off\n")
        self.assertEqual(self.run_install(stdin="").returncode, 0)
        self.assertEqual((shared / "deploy.env").read_text(), "RO_HOST=kept.invalid\nRO_DEPLOY_MAIN=off\n")

    def test_the_switch_goes_on_a_line_of_its_own(self):
        shared = self.root / "etc/remote-orchestrator"
        shared.mkdir(parents=True)
        (shared / "deploy.env").write_text("RO_HOST=kept.invalid")  # no newline at the end
        self.assertEqual(self.run_install().returncode, 0)
        self.assertEqual((shared / "deploy.env").read_text(), "RO_HOST=kept.invalid\nRO_DEPLOY_MAIN=on\n")

    def test_the_deploy_answers_folder_is_made_afresh(self):
        state = self.root / "var/ro-deploy"
        state.mkdir(parents=True)
        (state / "result").write_text("ok v9.9.9\n")  # left by someone else
        (state / "planted").write_text("x\n")
        self.assertEqual(self.run_install().returncode, 0)
        self.assertTrue(state.is_dir() and not state.is_symlink())
        self.assertEqual(list(state.iterdir()), [])

        # A symlink there is removed, not followed.
        elsewhere = self.root / "elsewhere"
        elsewhere.mkdir()
        (elsewhere / "keep").write_text("x\n")
        state.rmdir()
        state.symlink_to(elsewhere)
        self.assertEqual(self.run_install(stdin="").returncode, 0)
        self.assertTrue(state.is_dir() and not state.is_symlink())
        self.assertEqual((elsewhere / "keep").read_text(), "x\n")

    def test_needs_the_host(self):
        result = self.run_install(RO_HOST="")
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("RO_HOST", result.stderr)


if __name__ == "__main__":
    unittest.main()
