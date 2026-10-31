"""Run ro-ci-check against a real git mirror with stub toolchains."""

import json
import os
from pathlib import Path
import signal
import subprocess
import tempfile
import time
import unittest


CHECK = Path(__file__).resolve().parents[1] / "ro-ci-check"

# Stands in for task, pnpm and uv. Logs each call with its working
# directory's .env and a few environment variables next to itself; fails
# the call named in the file "fail" there; "task generate" changes a
# tracked file when the file "drift" exists; "task test:go" sleeps when
# the file "hang" exists, writing its pid to "hung.pid".
STUB = r'''#!/usr/bin/python3
import json
import os
from pathlib import Path
import sys
import time

here = Path(sys.argv[0]).parent
call = " ".join([Path(sys.argv[0]).name, *sys.argv[1:]])
env = Path(".env").read_text() if Path(".env").exists() else None
main = os.popen("git rev-parse -q --verify main").read().strip()
with open(here / "calls.jsonl", "a") as log:
    log.write(json.dumps({
        "call": call, "cwd": os.getcwd(), "env": env, "main": main,
        "home": os.environ.get("HOME"), "secret": os.environ.get("TEST_SECRET"),
        "gocache": os.environ.get("GOCACHE"),
    }) + "\n")
if (here / "fail").exists() and (here / "fail").read_text().strip() == call:
    sys.exit(1)
if call == "task generate" and (here / "drift").exists():
    Path("generated.txt").write_text("drifted\n")
if call == "task test:go" and (here / "hang").exists():
    (here / "hung.pid").write_text(str(os.getpid()))
    time.sleep(60)
'''

ENV_EXAMPLE = """RO_POSTGRES_PORT=5432
RO_DATABASE_URL=postgres://ro:pw@127.0.0.1:5432/remote_orchestrator?sslmode=disable
RO_TEST_DATABASE_URL=postgres://ro:pw@127.0.0.1:5432/remote_orchestrator_test?sslmode=disable
"""


def git(cwd, *args):
    return subprocess.run(
        ["git", "-c", "user.name=t", "-c", "user.email=t@example.com", *args],
        cwd=cwd, check=True, capture_output=True, text=True,
    ).stdout.strip()


class RoCiCheckTests(unittest.TestCase):
    def setUp(self):
        self.temporary = tempfile.TemporaryDirectory(prefix="ro-ci-check-test-")
        self.addCleanup(self.temporary.cleanup)
        self.root = Path(self.temporary.name)

        src = self.root / "src"
        src.mkdir()
        git(src, "init", "-q", "-b", "main")
        (src / ".env.example").write_text(ENV_EXAMPLE)
        (src / ".gitignore").write_text(".env\n")
        (src / "generated.txt").write_text("fresh\n")
        (src / "Taskfile.yml").write_text("tasks:\n  test:infra:\n    cmds: []\n  test:web:ui:\n    cmds: []\n")
        git(src, "add", "-A")
        git(src, "commit", "-q", "-m", "first")
        self.main_sha = git(src, "rev-parse", "HEAD")
        git(src, "checkout", "-q", "-b", "feature")
        (src / "feature.txt").write_text("x\n")
        git(src, "add", "-A")
        git(src, "commit", "-q", "-m", "feature")
        self.sha = git(src, "rev-parse", "HEAD")
        self.mirror = self.root / "repo.git"
        git(self.root, "clone", "-q", "--mirror", str(src), str(self.mirror))

        self.tools = self.root / "toolchain"
        self.tools.mkdir()
        stub = self.tools / "stub"
        stub.write_text(STUB)
        stub.chmod(0o755)
        for name in ("task", "pnpm", "uv"):
            (self.tools / name).symlink_to(stub)
        self.home = self.root / "home"

    def run_check(self, *args, wait=True):
        env = {
            "PATH": os.environ["PATH"], "TEST_SECRET": "leaked",
            "RO_CI_RUN_HOME": str(self.home), "RO_CI_MIRROR": str(self.mirror),
            "RO_CI_TOOLCHAIN": str(self.tools), "RO_CI_PG_PORT": "5434",
        }
        cmd = [str(CHECK), *args]
        if not wait:
            return subprocess.Popen(cmd, env=env, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True)
        return subprocess.run(cmd, env=env, capture_output=True, text=True, timeout=60)

    def calls(self):
        path = self.tools / "calls.jsonl"
        if not path.exists():
            return []
        return [json.loads(line) for line in path.read_text().splitlines()]

    def assert_work_removed(self):
        work = self.home / "work"
        self.assertEqual(list(work.iterdir()) if work.exists() else [], [], "work directory left behind")

    def test_any_database_port_moves_to_the_ci_one(self):
        # Since F-20 the development port is 5440; older branches say 5432.
        src = self.root / "src"
        (src / ".env.example").write_text(
            ENV_EXAMPLE.replace("5432", "5440") + "RO_CONTROL_PLANE_URL=http://127.0.0.1:8080\n")
        git(src, "commit", "-q", "-am", "dev port 5440")
        sha = git(src, "rev-parse", "HEAD")
        git(self.mirror, "fetch", "-q", str(src), "+refs/heads/*:refs/heads/*")
        result = self.run_check("go", sha, "main")
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        for c in self.calls():
            self.assertIn("@127.0.0.1:5434/remote_orchestrator?", c["env"])
            self.assertIn("@127.0.0.1:5434/remote_orchestrator_test?", c["env"])
            self.assertNotIn(":5440", c["env"])
            self.assertIn("RO_POSTGRES_PORT=5434", c["env"])
            self.assertIn("RO_CONTROL_PLANE_URL=http://127.0.0.1:8080", c["env"], "a non-database URL moved")

    def test_refuses_bad_arguments(self):
        for args in (
            (), ("go", self.sha), ("rust", self.sha, "pr"), ("go", "abc", "pr"),
            ("go", self.sha.upper(), "pr"), ("go", self.sha, "branch"), ("go", self.sha, "pr", "x"),
        ):
            with self.subTest(args=args):
                result = self.run_check(*args)
                self.assertEqual(result.returncode, 2, result.stderr)
                self.assertIn("usage", result.stderr)
        self.assertEqual(self.calls(), [])

    def test_each_check_runs_its_commands_in_a_clean_clone(self):
        want = {
            "go": ["task lint:go", "task test:go"],
            "typescript": ["pnpm install --frozen-lockfile", "task lint:web", "task test:web", "task test:web:ui"],
            "python": ["uv sync --locked --directory python", "task lint:python", "task test:python", "task test:infra"],
            "protocol": ["task proto:lint", "task proto:breaking"],
            "codegen": ["pnpm install --frozen-lockfile", "task generate"],
        }
        for check, commands in want.items():
            with self.subTest(check=check):
                (self.tools / "calls.jsonl").unlink(missing_ok=True)
                result = self.run_check(check, self.sha, "pr")
                self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
                calls = self.calls()
                self.assertEqual([c["call"] for c in calls], commands)
                for c in calls:
                    self.assertTrue(c["cwd"].startswith(str(self.home / "work")), c["cwd"])
                    self.assertIn("127.0.0.1:5434/remote_orchestrator_test", c["env"])
                    self.assertNotIn(":5432", c["env"])
                    self.assertIn("RO_POSTGRES_PORT=5434", c["env"])
                    self.assertEqual(c["home"], str(self.home))
                    self.assertEqual(c["gocache"], str(self.home / "cache" / "go-build"))
                    self.assertIsNone(c["secret"], "the caller's environment reached the check")
                    self.assertEqual(c["main"], self.main_sha, "no local main for buf breaking")
                self.assertIn(self.sha[:7], result.stdout)
                self.assert_work_removed()

    def test_python_skips_test_infra_on_a_branch_without_it(self):
        src = self.root / "src"
        (src / "Taskfile.yml").write_text("tasks: {}\n")
        git(src, "commit", "-q", "-am", "older Taskfile")
        git(self.mirror, "fetch", "-q", "origin")
        sha = git(src, "rev-parse", "HEAD")
        result = self.run_check("python", sha, "pr")
        self.assertEqual(result.returncode, 0, result.stdout)
        self.assertNotIn("task test:infra", [c["call"] for c in self.calls()])

    def test_typescript_skips_the_browser_tests_on_a_branch_without_them(self):
        src = self.root / "src"
        (src / "Taskfile.yml").write_text("tasks: {}\n")
        git(src, "commit", "-q", "-am", "older Taskfile")
        git(self.mirror, "fetch", "-q", "origin")
        sha = git(src, "rev-parse", "HEAD")
        result = self.run_check("typescript", sha, "pr")
        self.assertEqual(result.returncode, 0, result.stdout)
        self.assertEqual(
            [c["call"] for c in self.calls()],
            ["pnpm install --frozen-lockfile", "task lint:web", "task test:web"],
        )

    def test_main_skips_the_breaking_change_check(self):
        result = self.run_check("protocol", self.main_sha, "main")
        self.assertEqual(result.returncode, 0, result.stdout)
        self.assertEqual([c["call"] for c in self.calls()], ["task proto:lint"])

    def test_a_failing_command_fails_the_check_and_stops_it(self):
        (self.tools / "fail").write_text("task lint:go")
        result = self.run_check("go", self.sha, "main")
        self.assertNotEqual(result.returncode, 0)
        self.assertEqual([c["call"] for c in self.calls()], ["task lint:go"])
        self.assert_work_removed()

    def test_generated_code_drift_fails(self):
        self.assertEqual(self.run_check("codegen", self.sha, "pr").returncode, 0)
        (self.tools / "drift").touch()
        result = self.run_check("codegen", self.sha, "pr")
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("generated.txt", result.stdout)

    def test_an_unknown_commit_fails(self):
        result = self.run_check("go", "0" * 40, "pr")
        self.assertNotEqual(result.returncode, 0)
        self.assertEqual(self.calls(), [])
        self.assert_work_removed()

    def test_term_stops_the_whole_check(self):
        (self.tools / "hang").touch()
        proc = self.run_check("go", self.sha, "main", wait=False)
        pid_file = self.tools / "hung.pid"
        deadline = time.time() + 30
        while not pid_file.exists() and time.time() < deadline:
            time.sleep(0.05)
        self.assertTrue(pid_file.exists(), "the check never started")
        hung = int(pid_file.read_text())

        proc.send_signal(signal.SIGTERM)
        out, _ = proc.communicate(timeout=30)
        self.assertNotEqual(proc.returncode, 0, out)
        for _ in range(100):
            try:
                os.kill(hung, 0)
            except ProcessLookupError:
                break
            time.sleep(0.05)
        else:
            os.kill(hung, signal.SIGKILL)
            self.fail("the check's child outlived the TERM")
        self.assert_work_removed()


if __name__ == "__main__":
    unittest.main()
