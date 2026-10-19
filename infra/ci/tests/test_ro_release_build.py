"""Run ro-release-build and ro-deploy-request with a real tagged repository
and stub build, signing and download tools."""

import os
from pathlib import Path
import subprocess
import tempfile
import unittest


CI = Path(__file__).resolve().parents[1]
URL = "https://dl.review.invalid/downloads"

# The tag's own release scripts, as committed in the repository.
BUILD = """#!/bin/sh
set -e
mkdir -p "$3/$1"
echo "tarball for $1" >"$3/$1/remote-orchestrator_$1_linux_arm64.tar.gz"
echo "sum  remote-orchestrator_$1_linux_arm64.tar.gz" >"$3/$1/SHA256SUMS"
echo "installer for $2" >"$3/install.sh"
"""
SMOKE = """#!/bin/sh
[ ! -e "$HOME/smoke-fails" ]
"""

# go: "run ./cmd/ro-release-sign sign|verify V SUMS". sign needs the key
# in its environment; verify fails when "verify-fails" exists by it.
GO = r'''#!/usr/bin/python3
import os
from pathlib import Path
import sys

args = sys.argv[1:]
here = Path(sys.argv[0]).parent
assert args[:2] == ["run", "./cmd/ro-release-sign"], args
sums = Path(args[4])
if args[2] == "sign":
    if os.environ.get("RO_RELEASE_SIGNING_KEY") != "PRIVKEY":
        sys.exit("no key")
    (sums.parent / "SHA256SUMS.sig").write_text("sig\n")
elif args[2] == "verify":
    sys.exit(1 if (here / "verify-fails").exists() else 0)
'''

# curl: serves URL from the downloads directory.
CURL = r'''#!/usr/bin/python3
import os
from pathlib import Path
import sys

url = sys.argv[-1]
prefix = "https://dl.review.invalid/downloads/"
path = Path(os.environ.get("TEST_DOWNLOADS", "")) / url[len(prefix):] if url.startswith(prefix) else None
if path is None or not path.is_file():
    sys.exit(22)
if "-o" not in sys.argv:
    sys.stdout.write(path.read_text())
'''


def git(cwd, *args):
    return subprocess.run(
        ["git", "-c", "user.name=t", "-c", "user.email=t@example.com", *args],
        cwd=cwd, check=True, capture_output=True, text=True,
    ).stdout.strip()


class ReleaseBuildTests(unittest.TestCase):
    def setUp(self):
        self.temporary = tempfile.TemporaryDirectory(prefix="ro-release-test-")
        self.addCleanup(self.temporary.cleanup)
        self.root = Path(self.temporary.name)

        self.src = self.root / "src"
        (self.src / "scripts/release").mkdir(parents=True)
        (self.src / "go").mkdir()
        (self.src / "go/go.mod").write_text("module x\n")
        for name, body in (("build.sh", BUILD), ("smoke.sh", SMOKE)):
            path = self.src / "scripts/release" / name
            path.write_text(body)
            path.chmod(0o755)
        git(self.src, "init", "-q", "-b", "main")
        git(self.src, "add", "-A")
        git(self.src, "commit", "-q", "-m", "release scripts")
        self.sha = git(self.src, "rev-parse", "HEAD")
        for tag in ("v0.4.0", "v0.4.0-rc1", "v0.2.9"):
            git(self.src, "tag", tag)
        self.mirror = self.root / "repo.git"
        git(self.root, "clone", "-q", "--mirror", str(self.src), str(self.mirror))

        self.tools = self.root / "toolchain"
        self.tools.mkdir()
        for name, body in (("go", GO), ("curl", CURL)):
            path = self.tools / name
            path.write_text(body)
            path.chmod(0o755)

        self.downloads = self.root / "www"
        (self.downloads / "v0.3.0").mkdir(parents=True)
        (self.downloads / "LATEST").write_text("v0.3.0\n")
        (self.downloads / "install.sh").write_text("old installer\n")
        self.etc = self.root / "etc"
        self.etc.mkdir()
        (self.etc / "signing.key").write_text("PRIVKEY\n")
        (self.etc / "release.env").write_text(f"RO_RELEASE_DOWNLOAD_URL={URL}\n")
        self.home = self.root / "home"
        self.result = self.root / "deploy-result"

    def run_build(self, tag, sha=None, wait="2"):
        env = {
            "PATH": os.environ["PATH"], "TEST_DOWNLOADS": str(self.downloads),
            "RO_RELEASE_HOME": str(self.home), "RO_RELEASE_MIRROR": str(self.mirror),
            "RO_CI_TOOLCHAIN": str(self.tools), "RO_RELEASE_DOWNLOADS": str(self.downloads),
            "RO_RELEASE_ETC": str(self.etc), "RO_DEPLOY_RESULT": str(self.result),
            "RO_RELEASE_DEPLOY_WAIT": wait,
        }
        return subprocess.run(
            [str(CI / "ro-release-build"), tag, sha or self.sha],
            env=env, capture_output=True, text=True, timeout=60,
        )

    def request(self):
        path = self.home / "deploy-request"
        return path.read_text() if path.exists() else None

    def test_a_final_release_is_published_then_deployed(self):
        self.result.write_text("ok v0.4.0\n")  # what ro-deploy-request will write
        result = self.run_build("v0.4.0")
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        published = self.downloads / "v0.4.0"
        self.assertEqual(sorted(p.name for p in published.iterdir()),
                         ["SHA256SUMS", "SHA256SUMS.sig", "remote-orchestrator_v0.4.0_linux_arm64.tar.gz"])
        self.assertEqual(oct(published.stat().st_mode & 0o777), "0o755")
        self.assertEqual((self.downloads / "install.sh").read_text(), f"installer for {URL}\n")
        self.assertEqual((self.downloads / "LATEST").read_text(), "v0.4.0\n")
        self.assertEqual(self.request(), "v0.4.0\n")
        self.assertFalse(list(self.downloads.glob(".*")), "temporary files left in the downloads")
        self.assertEqual(list((self.home / "work").iterdir()), [])

    def test_a_failed_deploy_fails_the_release(self):
        self.result.write_text("failed v0.4.0\n")
        result = self.run_build("v0.4.0")
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("the previous release was put back", result.stderr)
        self.assertEqual((self.downloads / "LATEST").read_text(), "v0.4.0\n")

    def test_a_deploy_that_never_answers_times_out(self):
        result = self.run_build("v0.4.0", wait="1")
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("did not finish", result.stderr)

    def test_a_pre_release_changes_neither_latest_nor_install_sh(self):
        result = self.run_build("v0.4.0-rc1")
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertTrue((self.downloads / "v0.4.0-rc1/SHA256SUMS.sig").exists())
        self.assertEqual((self.downloads / "LATEST").read_text(), "v0.3.0\n")
        self.assertEqual((self.downloads / "install.sh").read_text(), "old installer\n")
        self.assertIsNone(self.request())

    def test_an_older_final_release_does_not_move_latest_back(self):
        result = self.run_build("v0.2.9")
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertTrue((self.downloads / "v0.2.9").exists())
        self.assertEqual((self.downloads / "LATEST").read_text(), "v0.3.0\n")
        self.assertIsNone(self.request())

    def test_a_published_version_is_never_replaced(self):
        (self.downloads / "v0.4.0").mkdir()
        result = self.run_build("v0.4.0")
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("already published", result.stderr)
        self.assertEqual(list((self.downloads / "v0.4.0").iterdir()), [])

    def test_nothing_is_published_when_a_step_fails(self):
        for name, setup in (
            ("smoke test", lambda: (self.home.mkdir(exist_ok=True), (self.home / "smoke-fails").touch())),
            ("signature check", lambda: (self.tools / "verify-fails").touch()),
            ("wrong commit", None),
        ):
            with self.subTest(step=name):
                sha = "0" * 40 if setup is None else None
                if setup:
                    setup()
                result = self.run_build("v0.4.0", sha=sha)
                self.assertNotEqual(result.returncode, 0, result.stdout)
                self.assertFalse((self.downloads / "v0.4.0").exists())
                self.assertEqual((self.downloads / "LATEST").read_text(), "v0.3.0\n")
                for leftover in (self.home / "smoke-fails", self.tools / "verify-fails"):
                    leftover.unlink(missing_ok=True)

    def test_refuses_bad_arguments(self):
        for args in (("v1",), ("1.2.3", self.sha), ("v1.2.3;rm", self.sha), ("v1.2.3", "abc")):
            with self.subTest(args=args):
                result = subprocess.run([str(CI / "ro-release-build"), *args], capture_output=True, text=True)
                self.assertEqual(result.returncode, 2)


class DeployRequestTests(unittest.TestCase):
    def setUp(self):
        self.temporary = tempfile.TemporaryDirectory(prefix="ro-deploy-request-test-")
        self.addCleanup(self.temporary.cleanup)
        self.root = Path(self.temporary.name)
        self.request = self.root / "request"
        self.result = self.root / "result"
        self.calls = self.root / "calls"
        deploy = self.root / "ro-deploy"
        deploy.write_text(f'#!/bin/sh\necho "$@" >>{self.calls}\n[ ! -e {self.root}/fail ]\n')
        deploy.chmod(0o755)
        self.env = dict(os.environ, RO_DEPLOY=str(deploy))

    def run_request(self):
        return subprocess.run(
            [str(CI / "ro-deploy-request"), str(self.request), str(self.result)],
            env=self.env, capture_output=True, text=True, timeout=30,
        )

    def test_deploys_a_final_tag_and_reports(self):
        self.request.write_text("v1.2.3\n")
        self.assertEqual(self.run_request().returncode, 0)
        self.assertEqual(self.calls.read_text(), "v1.2.3\n")
        self.assertEqual(self.result.read_text(), "ok v1.2.3\n")

        (self.root / "fail").touch()
        self.assertNotEqual(self.run_request().returncode, 0)
        self.assertEqual(self.result.read_text(), "failed v1.2.3\n")

    def test_passes_on_nothing_else_and_echoes_nothing_it_read(self):
        secret = "root:$6$secret-hash:19000:0:99999:7:::"
        for content in ("v1.2.3-rc1\n", "v1.2.3 --force\n", "", secret + "\n", "../v1.2.3\n"):
            with self.subTest(content=content):
                self.request.write_text(content)
                result = self.run_request()
                self.assertNotEqual(result.returncode, 0)
                self.assertNotIn("secret-hash", result.stdout + result.stderr)
                self.assertFalse(self.calls.exists())
                self.assertFalse(self.result.exists())
        self.request.unlink()
        self.assertNotEqual(self.run_request().returncode, 0)


if __name__ == "__main__":
    unittest.main()
