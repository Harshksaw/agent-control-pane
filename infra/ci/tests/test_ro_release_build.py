"""Run ro-release-build and ro-deploy-request with a real tagged repository
and stub build, signing and download tools."""

import os
from pathlib import Path
import subprocess
import tempfile
import time
import unittest


CI = Path(__file__).resolve().parents[1]
URL = "https://dl.review.invalid/downloads"

# The tag's own release scripts, as committed in the repository.
BUILD = """#!/bin/sh
set -e
mkdir -p "$3/$1"
echo "tarball for $1" >"$3/$1/remote-orchestrator_$1_linux_arm64.tar.gz"
(cd "$3/$1" && sha256sum remote-orchestrator_$1_linux_arm64.tar.gz >SHA256SUMS)
echo "installer for $2" >"$3/install.sh"
echo "$1" >>"$HOME/builds"
"""
# The smoke test runs on the signed release, so install.sh checks the real
# signature (D-084).
SMOKE = """#!/bin/sh
[ -e "$2/$1/SHA256SUMS.sig" ] || { echo "smoke test before signing" >&2; exit 1; }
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

    def run_build(self, tag, sha=None, wait="3", answer=None, **settings):
        """Runs ro-release-build; answer ("ok", "failed", "retry", or a list
        of them, one per request) plays ro-deploy-request, writing the
        result once each request comes."""
        env = {
            "PATH": os.environ["PATH"], "TEST_DOWNLOADS": str(self.downloads),
            "RO_RELEASE_HOME": str(self.home), "RO_RELEASE_MIRROR": str(self.mirror),
            "RO_CI_TOOLCHAIN": str(self.tools), "RO_RELEASE_DOWNLOADS": str(self.downloads),
            "RO_RELEASE_ETC": str(self.etc), "RO_DEPLOY_RESULT": str(self.result),
            "RO_RELEASE_DEPLOY_WAIT": wait, "RO_RELEASE_DEPLOY_BACKOFF": "0",
            **settings,
        }
        request = self.home / "deploy-request"
        before = request.stat().st_mtime_ns if request.exists() else 0
        proc = subprocess.Popen(
            [str(CI / "ro-release-build"), tag, sha or self.sha],
            env=env, stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True,
        )
        answers = [answer] if isinstance(answer, str) else list(answer or [])
        deadline = time.time() + 30
        while answers and proc.poll() is None and time.time() < deadline:
            if request.exists() and request.stat().st_mtime_ns > before:
                time.sleep(0.05)
                # The shell's redirect truncates and then writes: two times,
                # if a clock tick falls between them. Taken after the wait, so
                # one request never counts as two; the next comes only after
                # this answer.
                before = request.stat().st_mtime_ns
                self.result.write_text(f"{answers.pop(0)} {tag}\n")
                continue
            time.sleep(0.02)
        out, err = proc.communicate(timeout=60)
        return subprocess.CompletedProcess(proc.args, proc.returncode, out, err)

    def builds(self):
        path = self.home / "builds"
        return path.read_text().split() if path.exists() else []

    def request(self):
        path = self.home / "deploy-request"
        return path.read_text() if path.exists() else None

    def test_a_final_release_is_published_then_deployed(self):
        result = self.run_build("v0.4.0", answer="ok")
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

    def test_a_failed_deploy_fails_the_release_and_a_retry_carries_on(self):
        result = self.run_build("v0.4.0", answer="failed")
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("the previous release was put back", result.stderr)
        self.assertEqual((self.downloads / "LATEST").read_text(), "v0.4.0\n")
        published = {p.name: p.read_bytes() for p in (self.downloads / "v0.4.0").iterdir()}

        # The retry checks what is published, keeps it as it is, and asks
        # for the deploy again; the earlier "failed" result does not count.
        result = self.run_build("v0.4.0", answer="ok")
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        self.assertIn("already published", result.stdout)
        self.assertEqual({p.name: p.read_bytes() for p in (self.downloads / "v0.4.0").iterdir()}, published)
        self.assertEqual(self.result.read_text(), "ok v0.4.0\n")

    def test_a_deploy_that_could_not_start_is_asked_for_again(self):
        result = self.run_build("v0.4.0", answer=["retry", "retry", "ok"])
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        self.assertIn("try 3 of 4", result.stdout)
        self.assertIn("nothing changed", result.stdout)

    def test_a_deploy_that_never_starts_gives_up_after_its_tries(self):
        result = self.run_build("v0.4.0", answer=["retry", "retry"], RO_RELEASE_DEPLOY_TRIES="2")
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("could not start after 2 tries", result.stderr)
        self.assertIn("release-retry v0.4.0", result.stderr)

    def test_a_stale_result_is_not_taken_for_this_deploy(self):
        self.result.write_text("ok v0.4.0\n")
        time.sleep(0.02)
        result = self.run_build("v0.4.0", wait="1")
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("did not finish", result.stderr)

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

    def test_a_published_version_that_does_not_check_out_is_left_alone(self):
        self.assertEqual(self.run_build("v0.4.0-rc1").returncode, 0)
        tarball = self.downloads / "v0.4.0-rc1/remote-orchestrator_v0.4.0-rc1_linux_arm64.tar.gz"
        tarball.write_text("tampered\n")
        result = self.run_build("v0.4.0-rc1")
        self.assertNotEqual(result.returncode, 0)
        self.assertEqual(tarball.read_text(), "tampered\n")
        self.assertEqual(self.builds(), ["v0.4.0-rc1"], "a published version was rebuilt")

        (self.tools / "verify-fails").touch()
        tarball.unlink()
        self.assertNotEqual(self.run_build("v0.4.0-rc1").returncode, 0)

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
        # Exits with the number in rc, if there is one.
        deploy.write_text(
            f'#!/bin/sh\necho "$@" >>{self.calls}\n'
            f'[ -e {self.root}/rc ] && exit "$(cat {self.root}/rc)"\n'
            f'[ ! -e {self.root}/fail ]\n'
        )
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

    def test_deploys_a_full_commit_and_reports(self):
        sha = "0123456789abcdef0123456789abcdef01234567"
        self.request.write_text(sha + "\n")
        self.assertEqual(self.run_request().returncode, 0)
        self.assertEqual(self.calls.read_text(), sha + "\n")
        self.assertEqual(self.result.read_text(), f"ok {sha}\n")

        # 75: ro-deploy did nothing on purpose (off, or main moved on).
        (self.root / "rc").write_text("75")
        self.assertEqual(self.run_request().returncode, 0)
        self.assertEqual(self.result.read_text(), f"skipped {sha}\n")

        # 76: nothing changed; ro-release asks again later.
        (self.root / "rc").write_text("76")
        self.assertEqual(self.run_request().returncode, 0)
        self.assertEqual(self.result.read_text(), f"retry {sha}\n")

        (self.root / "rc").write_text("1")
        self.assertNotEqual(self.run_request().returncode, 0)
        self.assertEqual(self.result.read_text(), f"failed {sha}\n")
        self.assertEqual(self.result.stat().st_mode & 0o777, 0o644)
        self.assertEqual([p.name for p in self.root.glob(".result.*")], [])

    def test_a_symlink_at_the_result_is_replaced_not_followed(self):
        victim = self.root / "victim"
        victim.write_text("precious\n")
        self.result.symlink_to(victim)
        self.request.write_text("v1.2.3\n")
        self.assertEqual(self.run_request().returncode, 0)
        self.assertEqual(victim.read_text(), "precious\n")
        self.assertFalse(self.result.is_symlink())
        self.assertEqual(self.result.read_text(), "ok v1.2.3\n")

    def test_refuses_a_result_folder_it_does_not_own_or_that_is_a_symlink(self):
        real = self.root / "real"
        real.mkdir()
        link = self.root / "link"
        link.symlink_to(real)
        self.request.write_text("v1.2.3\n")
        for folder in (link, Path("/")):
            with self.subTest(folder=folder):
                result = subprocess.run(
                    [str(CI / "ro-deploy-request"), str(self.request), str(folder / "result")],
                    env=self.env, capture_output=True, text=True, timeout=30,
                )
                self.assertNotEqual(result.returncode, 0)
                self.assertIn("is not a folder owned by", result.stderr)
        self.assertFalse(self.calls.exists())
        self.assertFalse((real / "result").exists())

    def test_refuses_a_result_folder_others_can_write_to(self):
        for mode in (0o775, 0o757, 0o1777):
            with self.subTest(mode=oct(mode)):
                answers = self.root / f"answers-{mode:o}"
                answers.mkdir()
                answers.chmod(mode)
                self.request.write_text("v1.2.3\n")
                result = subprocess.run(
                    [str(CI / "ro-deploy-request"), str(self.request), str(answers / "result")],
                    env=self.env, capture_output=True, text=True, timeout=30,
                )
                self.assertEqual(result.returncode, 1)
                self.assertIn("writable only by it", result.stderr)
                self.assertFalse(self.calls.exists())
                self.assertEqual(list(answers.iterdir()), [])

    def test_an_answer_that_cannot_be_written_fails_loudly(self):
        answers = self.root / "answers"
        answers.mkdir(mode=0o555)
        self.request.write_text("v1.2.3\n")
        try:
            result = subprocess.run(
                [str(CI / "ro-deploy-request"), str(self.request), str(answers / "result")],
                env=self.env, capture_output=True, text=True, timeout=30,
            )
        finally:
            answers.chmod(0o755)
        self.assertEqual(result.returncode, 1)
        self.assertIn("ERROR: could not write 'ok v1.2.3'", result.stderr)
        self.assertEqual(self.calls.read_text(), "v1.2.3\n")  # deployed, but unanswered: said so
        self.assertEqual(list(answers.iterdir()), [])

    def test_term_waits_for_ro_deploy_and_still_answers(self):
        deploy = self.root / "slow-deploy"
        deploy.write_text(f'#!/bin/bash\ntrap "" TERM\necho "$@" >>{self.calls}\nsleep 1\nexit 1\n')
        deploy.chmod(0o755)
        self.request.write_text("v1.2.3\n")
        proc = subprocess.Popen(
            [str(CI / "ro-deploy-request"), str(self.request), str(self.result)],
            env=dict(self.env, RO_DEPLOY=str(deploy)), stderr=subprocess.PIPE, text=True,
        )
        deadline = time.time() + 10
        while not self.calls.exists():
            self.assertLess(time.time(), deadline)
            time.sleep(0.02)
        proc.terminate()
        _, err = proc.communicate(timeout=30)
        self.assertIn("waiting for ro-deploy", err)
        self.assertEqual(self.result.read_text(), "failed v1.2.3\n")

    def test_passes_on_nothing_else_and_echoes_nothing_it_read(self):
        secret = "root:$6$secret-hash:19000:0:99999:7:::"
        sha = "0123456789abcdef0123456789abcdef01234567"
        for content in (
            "v1.2.3-rc1\n", "v1.2.3 --force\n", "", secret + "\n", "../v1.2.3\n",
            sha[:39] + "\n", sha + "0\n", sha.upper() + "\n", sha + " --force\n",
            "origin/main\n", "HEAD\n", "-" + sha[1:] + "\n",
        ):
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
