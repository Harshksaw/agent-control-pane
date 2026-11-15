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
    # id -u: root. id -u USER, id -nG USER, id USER: a system user, in the
    # groups TEST_GROUPS_<USER> names.
    if args == ["-u"]:
        print("0")
    elif args[:1] == ["-u"]:
        print("990")
    elif args[:1] == ["-nG"]:
        print(os.environ.get("TEST_GROUPS_" + args[1].replace("-", "_"), args[1]))
    else:
        print(f"uid=990({args[-1]})")
elif name == "getent":
    sys.exit(0 if args[-1] in os.environ.get("TEST_USERS", "").split() else 2)
elif name == "docker":
    if "-i" in args:
        with open(os.environ["TEST_SQL"], "a") as sql:
            sql.write(sys.stdin.read())
    sys.exit(int(os.environ.get("TEST_DOCKER_FAILURE", "0")))
elif name == "apt-get":
    if "install" in args:
        dump = Path(os.environ["TEST_PG_BIN"]) / "pg_dump"
        dump.parent.mkdir(parents=True, exist_ok=True)
        dump.write_text("#!/bin/sh\n")
        dump.chmod(0o755)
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
    if args[:2] == ["show", "-p"]:
        print("4242")
    if "status" in args:
        failed = bool(os.environ.get("TEST_WORKER_FAILED"))
        print("Active: failed" if failed else "Active: active (running)")
        sys.exit(3 if failed else 0)
elif name == "curl":
    if "-sI" in args:
        print("Cache-Control: no-store")
    elif "-w" in args:
        login = any("/login" in arg for arg in args)
        down = os.environ.get("TEST_WEB_DOWN") and login
        print("502" if down else "200" if login else "401", end="")
    elif "-o" in args:
        out = Path(args[args.index("-o") + 1])
        if args[-1].endswith("/downloads/install.sh"):
            # The worker's installer: records its arguments and exits as told.
            out.write_text('echo "installer $*" >>"$TEST_CALLS.installer"\n'
                           'exit ${TEST_INSTALLER_EXIT:-0}\n')
        else:
            out.write_text("key\n")
elif name == "ps":
    print("ro-control-plane")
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
            "getent", "docker", "apt-get", "chown", "ps",
            "systemd-run", "pkill",
        ):
            (self.bin / command).symlink_to(stub)
        self.calls = self.root / "calls.jsonl"
        self.opt = self.root / "opt"
        self.opt.mkdir()
        self.downloads = self.root / "downloads"
        self.lock = self.root / "ro-deploy.lock"
        self.sql = self.root / "sql.txt"
        self.backups = self.root / "var/backups/remote-orchestrator"
        self.old_backups = self.root / "home/ubuntu/backups/remote-orchestrator"
        self.pg_bin = self.root / "usr/lib/postgresql/17/bin"
        self.etc = self.root / "etc"
        self.units = self.etc / "systemd/system"
        self.units.mkdir(parents=True)
        (self.etc / "os-release").write_text("VERSION_CODENAME=noble\n")
        self.build_home = self.root / "var/lib/ro-build"
        self.nvm = self.root / "nvm"

    def run_stage(self, stage, *args, host="app.review.invalid", extra="", parent_fd9=None, stub_build=True, **settings):
        """Runs a stage. stub_build False keeps the real fetch_and_build and
        migrate, for extra to call pieces of. parent_fd9 "lock" runs it as every ro-deploy does:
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
            ("BACKUPS=/var/backups/remote-orchestrator", f"BACKUPS={self.backups}"),
            ("OLD_BACKUPS=/home/$U/backups/remote-orchestrator", f"OLD_BACKUPS={self.old_backups}"),
            ("PG_BIN=/usr/lib/postgresql/$PG_MAJOR/bin", f"PG_BIN={self.pg_bin}"),
            ("PGDG_KEY=/usr/share/postgresql-common/pgdg/apt.postgresql.org.asc",
             f"PGDG_KEY={self.root}/usr/share/postgresql-common/pgdg/apt.postgresql.org.asc"),
            ("BUILD_HOME=/var/lib/ro-build", f"BUILD_HOME={self.build_home}"),
            ("NODEBIN=/home/ubuntu/.nvm/versions/node/v22.23.3/bin", f"NODEBIN={self.nvm}/bin"),
        ):
            self.assertIn(old, script)
            script = script.replace(old, new)
        if stub_build:
            script += (
                "\nfetch_and_build() { DEPLOY_COMMIT=" + "a" * 40
                + " DEPLOY_VERSION=0.0.0-dev+aaaaaaaaaaaa WORKER_RELEASE=v1.0.0;"
                # TEST_BUILD_FAILS_WITH_MARK: a build as ro-build fails.
                + ' if [ -n "${TEST_BUILD_FAILS_WITH_MARK:-}" ] && [ -f $BUILD_MARK ]; then echo "build failed" >&2; return 1; fi;'
                + ' if [ -f $BUILD_MARK ]; then echo ro-build; else echo ubuntu; fi >>"$TEST_CALLS.builds"; }'
                "\nmigrate() { :; }\n"
            )
        script += (
            # install(1) without owners: directories and copies.
            "\ninstall() { local d=0 a=(); while [ $# -gt 0 ]; do case $1 in -d) d=1 ;;"
            " -m|-o|-g) shift ;; *) a+=(\"$1\") ;; esac; shift; done;"
            " if [ $d = 1 ]; then mkdir -p \"${a[@]}\"; else cp \"${a[@]}\"; fi; }\n"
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
            TEST_SQL=str(self.sql),
            TEST_PG_BIN=str(self.pg_bin),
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
        result = self.run_stage("worker", TEST_INSTALLER_EXIT="1")
        self.assertNotEqual(result.returncode, 0, result.stdout)
        self.assertNotIn("done.", result.stdout)

    def test_worker_runs_the_root_installer(self):
        # CB6: the agent runs as ro-agent, never as ubuntu under a system unit.
        result = self.run_stage("worker", "ABCD-EFGH")
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIn("done.", result.stdout)
        self.assertIn(["curl", "-fsSL", "-o"], [c[:3] for c in self.commands()])
        self.assertTrue(any(c[0] == "curl" and c[-1] == "https://app.review.invalid/downloads/install.sh"
                            for c in self.commands()))
        self.assertEqual(Path(str(self.calls) + ".installer").read_text(), "installer --code ABCD-EFGH\n")
        self.assertFalse(any(c[0] == "runuser" for c in self.commands()))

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

    def test_update_leaves_the_units_until_the_users_stage(self):
        # A deploy never switches a service's user (CB6): before the owner
        # runs the users stage, the installed units stay.
        (self.units / "ro-web.service").write_text("[Service]\nUser=ubuntu\n")
        result = self.run_stage("update")
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIn("units unchanged", result.stdout)
        self.assertEqual((self.units / "ro-web.service").read_text(), "[Service]\nUser=ubuntu\n")
        self.assertNotIn(["systemctl", "daemon-reload"], self.commands())

    def test_update_installs_the_units_after_the_users_stage(self):
        (self.etc / "remote-orchestrator").mkdir()
        (self.etc / "remote-orchestrator/service-users").touch()
        result = self.run_stage("update")
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIn("User=ro-web\n", (self.units / "ro-web.service").read_text())
        self.assertIn(["systemctl", "daemon-reload"], self.commands())

    # ---- the build user (D-083) ------------------------------------------

    def users_done(self, mark=False):
        etc = self.etc / "remote-orchestrator"
        etc.mkdir(exist_ok=True)
        (etc / "service-users").touch()
        if mark:
            (etc / "build-user").touch()
        return etc

    def test_update_with_the_build_mark_runs_the_dashboard_standalone(self):
        self.users_done(mark=True)
        result = self.run_stage("update")
        self.assertEqual(result.returncode, 0, result.stderr)
        dropin = self.units / "ro-web.service.d/standalone.conf"
        self.assertIn("node apps/web/server.js", dropin.read_text())
        self.assertIn("WorkingDirectory=/opt/remote-orchestrator/web/current", dropin.read_text())

    def test_update_without_the_build_mark_removes_the_standalone_unit(self):
        self.users_done()
        dropin = self.units / "ro-web.service.d/standalone.conf"
        dropin.parent.mkdir()
        dropin.write_text("old\n")
        result = self.run_stage("update")
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertFalse(dropin.exists())
        self.assertIn("next start", (self.units / "ro-web.service").read_text())

    def test_build_user_needs_the_users_stage(self):
        result = self.run_stage("build-user")
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("run the users stage first", result.stderr)
        self.assertFalse((self.etc / "remote-orchestrator/build-user").exists())

    def test_build_user_creates_the_user_and_deploys_what_runs_built_by_it(self):
        etc = self.users_done()
        (self.opt / "DEPLOYED").write_text("b" * 40 + "\n")
        result = self.run_stage("build-user")
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIn(["useradd", "--system", "--user-group", "--home-dir", str(self.build_home),
                       "--no-create-home", "--shell", "/usr/sbin/nologin", "ro-build"], self.commands())
        self.assertTrue((etc / "build-user").exists())
        self.assertEqual(Path(f"{self.calls}.builds").read_text(), "ro-build\n")
        self.assertIn("deploy " + "b" * 40 + " built by ro-build", result.stdout)
        self.assertTrue((self.units / "ro-web.service.d/standalone.conf").exists())

    def test_build_user_refuses_a_build_user_that_reaches_root(self):
        etc = self.users_done()
        result = self.run_stage("build-user", TEST_GROUPS_ro_build="ro-build docker")
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("ro-build is in the group docker", result.stderr)
        self.assertFalse((etc / "build-user").exists())

    def test_build_user_goes_back_to_building_as_ubuntu_when_its_deploy_fails(self):
        etc = self.users_done()
        result = self.run_stage("build-user", TEST_BUILD_FAILS_WITH_MARK="1")
        self.assertNotEqual(result.returncode, 0, result.stdout)
        self.assertIn("building as ubuntu and deploying again", result.stderr)
        self.assertFalse((etc / "build-user").exists())
        # The failed build as ro-build is not recorded; the one as ubuntu is.
        self.assertEqual(Path(f"{self.calls}.builds").read_text(), "ubuntu\n")
        self.assertFalse((self.units / "ro-web.service.d/standalone.conf").exists())
        self.assertEqual((self.opt / "DEPLOYED").read_text(), "a" * 40 + "\n")

    def test_as_build_runs_in_a_sandboxed_unit_as_ro_build(self):
        result = self.run_stage("probe", extra="stage_probe() { as_build true; }\n")
        self.assertEqual(result.returncode, 0, result.stderr)
        run = next(c for c in self.commands() if c[0] == "systemd-run")
        for want in ("--uid=ro-build", "--wait", "ProtectSystem=strict", f"ReadWritePaths={self.build_home}",
                     "NoNewPrivileges=yes", "PrivateTmp=yes", f"HOME={self.build_home}"):
            self.assertTrue(any(want in a for a in run), f"{want} not in {run}")
        self.assertEqual(run[-2:], ["--", "true"])

    def test_migrate_runs_as_the_control_planes_user_with_the_build_mark(self):
        for mark, want in ((False, None), (True, "ro-control-plane")):
            with self.subTest(mark=mark):
                etc = self.users_done(mark=mark)
                (etc / "control-plane.env").write_text("RO_DATABASE_URL=postgres://x\n")
                if not mark:
                    (etc / "build-user").unlink(missing_ok=True)
                fake = self.opt / "bin/control-plane"
                fake.parent.mkdir(parents=True, exist_ok=True)
                fake.write_text('#!/bin/sh\necho "control-plane $* $RO_DATABASE_URL" >>"$TEST_CALLS.cp"\n')
                fake.chmod(0o755)
                self.calls.unlink(missing_ok=True)
                result = self.run_stage("probe", stub_build=False, extra="stage_probe() { migrate; }\n")
                self.assertEqual(result.returncode, 0, result.stderr)
                runusers = [c for c in self.commands() if c[0] == "runuser"]
                if want:
                    self.assertEqual(runusers, [["runuser", "-u", want, "--", str(fake), "migrate", "up"]])
                else:
                    self.assertEqual(runusers, [])
                    self.assertEqual(Path(f"{self.calls}.cp").read_text(), "control-plane migrate up postgres://x\n")

    def fake_build(self, out_bin_link=False, web_link_out=False):
        """go and pnpm that write what the real ones would, a source tree
        for git archive, and nvm's corepack."""
        (self.nvm / "bin").mkdir(parents=True)
        (self.nvm / "lib/node_modules/corepack/dist").mkdir(parents=True)
        (self.nvm / "lib/node_modules/corepack/dist/pnpm.js").write_text("// pnpm\n")
        src = self.root / "src-tree"
        (src / "go").mkdir(parents=True)
        (src / "apps/web/public").mkdir(parents=True)
        (src / "apps/web/public/logo.svg").write_text("<svg/>")
        link = 'ln -s /etc/shadow out/bin/shadow' if out_bin_link else ':'
        (self.bin / "go").write_text(
            "#!/bin/sh\nmkdir -p ../out/bin && cd .. && for b in control-plane ro ro-worker; do"
            f' echo "$*" >out/bin/$b; done; {link}\n')
        escape = "ln -s /etc/passwd $s/node_modules/next/escape" if web_link_out else ":"
        (self.bin / "pnpm").write_text(
            '#!/bin/sh\ncase "$*" in *build*) ;; *) exit 0 ;; esac\n'
            "w=apps/web/.next; s=$w/standalone\n"
            "mkdir -p $s/apps/web/.next $s/node_modules/.pnpm/next@16/node_modules/next $w/static/chunks\n"
            "echo server >$s/apps/web/server.js; echo chunk >$w/static/chunks/a.js\n"
            "ln -s .pnpm/next@16/node_modules/next $s/node_modules/next\n"
            f"{escape}\n")
        for f in ("go", "pnpm"):
            (self.bin / f).chmod(0o755)
        return (
            f'as_u() {{ tar -c -C {src} .; }}\n'
            'as_build() { "$@"; }\n'
            "stage_probe() { DEPLOY_COMMIT=$1 DEPLOY_VERSION=0.0.0-dev+$1 WORKER_RELEASE=;"
            " install -d $ROOT/bin $ROOT/node/bin; echo old >$ROOT/bin/ro-ci; build_as_build_user '-X v=1' ''; }\n"
        )

    def test_build_as_ro_build_installs_binaries_and_the_dashboard_root_owned(self):
        extra = self.fake_build()
        result = self.run_stage("probe", "c1", extra=extra)
        self.assertEqual(result.returncode, 0, result.stderr)
        bin_ = self.opt / "bin"
        self.assertEqual(sorted(p.name for p in bin_.iterdir()), ["control-plane", "ro", "ro-ci", "ro-worker"])
        self.assertIn("-ldflags -X v=1", (bin_ / "control-plane").read_text())
        self.assertIn(["chown", "-R", "root:root", str(bin_)], self.commands())
        web = self.opt / "web"
        self.assertEqual(os.readlink(web / "current"), "c1")
        self.assertEqual((web / "current/apps/web/server.js").read_text(), "server\n")
        self.assertEqual((web / "c1/apps/web/.next/static/chunks/a.js").read_text(), "chunk\n")
        self.assertEqual((web / "c1/apps/web/public/logo.svg").read_text(), "<svg/>")
        self.assertTrue((web / "c1/node_modules/next").is_symlink())
        self.assertIn(["chown", "-R", "root:root", f"{web}/c1.new"], self.commands())
        # pnpm runs from corepack, copied out of nvm's, root-owned.
        self.assertEqual(os.readlink(self.opt / "node/bin/pnpm"), "../lib/corepack/dist/pnpm.js")
        self.assertTrue((self.opt / "node/lib/corepack/dist/pnpm.js").exists())
        self.assertFalse((self.build_home / "work/c1").exists(), "the work folder is left behind")
        self.assertIn(["pkill", "-KILL", "-u", "ro-build"], self.commands())

    def test_build_as_ro_build_keeps_the_newest_three_dashboards(self):
        extra = self.fake_build()
        for i, commit in enumerate(("c1", "c2", "c3", "c4", "c5")):
            result = self.run_stage("probe", commit, extra=extra)
            self.assertEqual(result.returncode, 0, result.stderr)
            stamp = 1_700_000_000 + i
            os.utime(self.opt / "web" / commit, (stamp, stamp))
        self.assertEqual(sorted(os.listdir(self.opt / "web")), ["c3", "c4", "c5", "current"])
        self.assertEqual(os.readlink(self.opt / "web/current"), "c5")

    def test_build_as_ro_build_refuses_a_link_among_the_binaries(self):
        extra = self.fake_build(out_bin_link=True)
        result = self.run_stage("probe", "c1", extra=extra)
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("shadow is not a plain file", result.stderr)

    def test_build_as_ro_build_refuses_a_dashboard_link_out_of_the_build(self):
        extra = self.fake_build(web_link_out=True)
        result = self.run_stage("probe", "c1", extra=extra)
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("links out of the dashboard build", result.stderr)
        self.assertFalse((self.opt / "web/current").exists())
        self.assertEqual(os.listdir(self.opt / "web"), [])

    def pre_cb6_host(self):
        """A host as installed before CB6: everything as ubuntu."""
        etc = self.etc / "remote-orchestrator"
        etc.mkdir()
        (etc / "control-plane.env").write_text(
            "RO_ENV=production\nRO_DATABASE_URL=postgres://ro_prod:secret@127.0.0.1:5432/ro_prod?sslmode=disable\n")
        (etc / "web.env").write_text("RO_WEB_HOST=127.0.0.1\nRO_WEB_PORT=3000\nPATH=/home/ubuntu/.nvm/versions/node/v22.23.3/bin:/usr/bin:/bin\n")
        (etc / "backup.env").write_text(
            "RO_BACKUP_DIR=/home/ubuntu/backups/remote-orchestrator\nRO_BACKUP_KEEP_DAYS=9\n"
            "RO_BACKUP_CONTAINER=remote-orchestrator-postgres-1\nRO_BACKUP_DB_USER=ro_prod\n")
        (etc / "worker.env").write_text("RO_AGENT=claude-code\n")
        for f in (etc / "web.env", etc / "backup.env", etc / "worker.env"):
            f.chmod(0o640)
        for unit in ("ro-control-plane.service", "ro-web.service", "ro-backup.service", "ro-backup.timer", "ro-worker.service"):
            (self.units / unit).write_text(f"old {unit}\n")
        self.old_backups.mkdir(parents=True)
        for day in ("01", "02"):
            dump = self.old_backups / f"remote-orchestrator-2026-11-{day}T03-30-00Z.dump"
            dump.write_text("x" * 2048)
            os.utime(dump, (1_700_000_000, 1_700_000_000))
        node = self.opt / "node/bin/node"
        node.parent.mkdir(parents=True)
        node.write_text("")
        node.chmod(0o755)
        self.pg_bin.mkdir(parents=True)
        (self.pg_bin / "pg_dump").write_text("#!/bin/sh\n")
        (self.pg_bin / "pg_dump").chmod(0o755)
        return etc

    def test_users_moves_the_services_to_their_own_users(self):
        etc = self.pre_cb6_host()
        result = self.run_stage("users", TEST_WORKER_FAILED="1")
        self.assertEqual(result.returncode, 0, result.stderr + result.stdout)
        calls = self.commands()
        for user in ("ro-control-plane", "ro-web", "ro-backup"):
            self.assertIn(["useradd", "--system", "--user-group", "--no-create-home", "--home-dir",
                           "/nonexistent", "--shell", "/usr/sbin/nologin", user], calls)
        # The units from the repository, each service as its user.
        for unit, user in (("ro-control-plane", "ro-control-plane"), ("ro-web", "ro-web"), ("ro-backup", "ro-backup")):
            self.assertIn(f"\nUser={user}\n", (self.units / f"{unit}.service").read_text())
        self.assertTrue((etc / "service-users").exists())
        # The backup: the read-only role over TCP, no docker; settings kept.
        backup = (etc / "backup.env").read_text()
        self.assertRegex(backup, r"RO_DATABASE_URL=postgres://ro_backup:[0-9a-f]{48}@127\.0\.0\.1:5432/ro_prod\?sslmode=disable\n")
        self.assertIn("RO_BACKUP_KEEP_DAYS=9\n", backup)
        self.assertIn(f"RO_BACKUP_DIR={self.backups}\n", backup)
        self.assertNotIn("RO_BACKUP_CONTAINER", backup)
        sql = self.sql.read_text()
        self.assertIn("ALTER ROLE ro PASSWORD", sql)
        self.assertIn("GRANT SELECT ON ALL TABLES IN SCHEMA public TO ro_backup;", sql)
        self.assertIn("ALTER DEFAULT PRIVILEGES FOR ROLE ro_prod IN SCHEMA public GRANT SELECT ON TABLES TO ro_backup;", sql)
        self.assertIn("default_transaction_read_only = on", sql)
        superuser = etc / "postgres-superuser.env"
        self.assertRegex(superuser.read_text(), r"RO_POSTGRES_SUPERUSER_PASSWORD=[0-9a-f]{48}\n")
        # Root only, and the dashboard on the deploy's node.
        for f in ("control-plane.env", "web.env", "backup.env", "worker.env", "postgres-superuser.env"):
            self.assertEqual((etc / f).stat().st_mode & 0o777, 0o600, f)
        web = (etc / "web.env").read_text()
        self.assertIn(f"PATH={self.opt}/node/bin:/usr/bin:/bin\n", web)
        self.assertNotIn("/home/", web)
        self.assertIn("NEXT_TELEMETRY_DISABLED=1\n", web)
        # The old dumps are copied with their age; the old ones stay.
        copied = sorted(self.backups.iterdir())
        self.assertEqual(len(copied), 2)
        self.assertEqual(copied[0].stat().st_mtime, 1_700_000_000)
        self.assertEqual(len(list(self.old_backups.iterdir())), 2)
        # The stopped worker unit as ubuntu is gone; a backup ran.
        self.assertFalse((self.units / "ro-worker.service").exists())
        self.assertIn(["systemctl", "start", "ro-backup.service"], calls)
        self.assertIn(["systemctl", "restart", "ro-control-plane", "ro-web"], calls)
        self.assertEqual((etc / "before-service-users/ro-web.service").read_text(), "old ro-web.service\n")

    def test_users_again_keeps_the_superuser_password(self):
        etc = self.pre_cb6_host()
        self.assertEqual(self.run_stage("users", TEST_WORKER_FAILED="1").returncode, 0)
        first = (etc / "postgres-superuser.env").read_text()
        backup = (etc / "backup.env").read_text()
        self.sql.unlink()
        self.calls.unlink()
        result = self.run_stage("users", TEST_WORKER_FAILED="1", TEST_USERS="ro-control-plane ro-web ro-backup")
        self.assertEqual(result.returncode, 0, result.stderr + result.stdout)
        self.assertEqual((etc / "postgres-superuser.env").read_text(), first)
        self.assertNotIn("ALTER ROLE ro PASSWORD", self.sql.read_text())
        self.assertNotEqual((etc / "backup.env").read_text(), backup)
        self.assertFalse(any(c[0] == "useradd" for c in self.commands()))
        # Still the first run's copy of what ran before.
        self.assertEqual((etc / "before-service-users/ro-web.service").read_text(), "old ro-web.service\n")

    def test_users_refuses_a_user_in_a_group_that_reaches_root(self):
        etc = self.pre_cb6_host()
        result = self.run_stage("users", TEST_GROUPS_ro_web="ro-web docker")
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("ro-web is in the group docker", result.stderr)
        self.assertFalse(self.sql.exists())
        self.assertFalse((etc / "service-users").exists())
        self.assertEqual((self.units / "ro-web.service").read_text(), "old ro-web.service\n")

    def test_users_puts_everything_back_when_a_service_does_not_come_up(self):
        etc = self.pre_cb6_host()
        before = {f: (etc / f).read_text() for f in ("web.env", "backup.env")}
        result = self.run_stage("users", TEST_WEB_DOWN="1")
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("they run as ubuntu again", result.stderr)
        self.assertFalse((etc / "service-users").exists())
        for unit in ("ro-control-plane.service", "ro-web.service", "ro-backup.service", "ro-backup.timer"):
            self.assertEqual((self.units / unit).read_text(), f"old {unit}\n")
        for f, text in before.items():
            self.assertEqual((etc / f).read_text(), text)

    def test_users_undo(self):
        etc = self.pre_cb6_host()
        self.assertEqual(self.run_stage("users", TEST_WORKER_FAILED="1").returncode, 0)
        result = self.run_stage("users-undo")
        self.assertEqual(result.returncode, 0, result.stderr + result.stdout)
        self.assertFalse((etc / "service-users").exists())
        self.assertEqual((self.units / "ro-web.service").read_text(), "old ro-web.service\n")
        self.assertIn("RO_BACKUP_CONTAINER", (etc / "backup.env").read_text())

    def test_users_needs_a_deploy_with_cb6_first(self):
        etc = self.pre_cb6_host()
        (self.opt / "node/bin/node").unlink()
        result = self.run_stage("users")
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("deploy a commit with CB6 first", result.stderr)
        self.assertFalse((etc / "service-users").exists())

    def test_users_installs_pg_dump_from_postgresql_apt(self):
        self.pre_cb6_host()
        (self.pg_bin / "pg_dump").unlink()
        (self.etc / "apt/sources.list.d").mkdir(parents=True)
        result = self.run_stage("users", TEST_WORKER_FAILED="1")
        self.assertEqual(result.returncode, 0, result.stderr + result.stdout)
        self.assertIn(["apt-get", "install", "-y", "-q", "postgresql-client-17"], self.commands())
        sources = (self.etc / "apt/sources.list.d/pgdg.list").read_text()
        self.assertIn("https://apt.postgresql.org/pub/repos/apt noble-pgdg main", sources)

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
