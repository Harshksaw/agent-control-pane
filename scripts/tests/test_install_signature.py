"""Run scripts/install.sh --no-join against a release on disk (file://),
signed with a test key, and check the signature check (D-084).

Needs OpenSSL 3 on PATH, as the CI host has."""

import base64
import os
from pathlib import Path
import platform
import re
import shutil
import subprocess
import tarfile
import tempfile
import unittest


SCRIPT = Path(__file__).resolve().parents[1] / "install.sh"
VERSION = "v9.9.9"
ARCH = {"x86_64": "amd64", "amd64": "amd64", "aarch64": "arm64", "arm64": "arm64"}[platform.machine().lower()]
OS = {"Linux": "linux", "Darwin": "darwin"}[platform.system()]
PKG = f"remote-orchestrator_{VERSION}_{OS}_{ARCH}"


def openssl(*args, data=None):
    return subprocess.run(["openssl", *args], input=data, check=True, capture_output=True).stdout


class Key:
    """An ed25519 key made by openssl, signing as cmd/ro-release-sign does."""

    def __init__(self, folder):
        self.pem = Path(folder) / "key.pem"
        self.pem.write_bytes(openssl("genpkey", "-algorithm", "ed25519"))
        der = openssl("pkey", "-in", str(self.pem), "-pubout", "-outform", "DER")
        self.public = base64.b64encode(der[-32:]).decode()

    def sign(self, version, sums):
        msg = self.pem.parent / "msg"
        msg.write_bytes(b"ro-release-v1\n" + version.encode() + b"\n" + sums)
        sig = openssl("pkeyutl", "-sign", "-inkey", str(self.pem), "-rawin", "-in", str(msg))
        return base64.b64encode(sig).decode() + "\n"


def stub(folder, name, body):
    p = Path(folder) / name
    p.write_text("#!/bin/sh\n" + body)
    p.chmod(0o755)


class SignatureTests(unittest.TestCase):
    def setUp(self):
        self.tmp = Path(tempfile.mkdtemp())
        self.addCleanup(shutil.rmtree, self.tmp)
        (self.tmp / "k1").mkdir()
        (self.tmp / "k2").mkdir()
        self.key = Key(self.tmp / "k1")
        self.other = Key(self.tmp / "k2")
        self.www = self.tmp / "www"
        rel = self.www / VERSION
        rel.mkdir(parents=True)
        (self.www / "LATEST").write_text(VERSION + "\n")
        pkg = self.tmp / PKG
        pkg.mkdir()
        for b in ("ro", "ro-worker"):
            stub(pkg, b, f'echo "{b} {VERSION}"; exit 1\n')
        with tarfile.open(rel / f"{PKG}.tar.gz", "w:gz") as t:
            t.add(pkg, arcname=PKG)
        sums = subprocess.run(["sha256sum", f"{PKG}.tar.gz"], cwd=rel, check=True, capture_output=True).stdout
        (rel / "SHA256SUMS").write_bytes(sums)
        (rel / "SHA256SUMS.sig").write_text(self.key.sign(VERSION, sums))
        # The script as published, trusting the test key only.
        script = SCRIPT.read_text()
        script, n = re.subn(r'(?m)^release_keys=".*"$', f'release_keys="{self.other.public} {self.key.public}"', script)
        self.assertEqual(n, 1)
        self.script = self.tmp / "install.sh"
        self.script.write_text(script)
        self.bin = self.tmp / "bin"
        self.stubs = self.tmp / "stubs"
        self.stubs.mkdir()

    def install(self, **env):
        e = {
            "HOME": str(self.tmp),
            "PATH": f"{self.stubs}:{os.environ['PATH']}",
            "RO_DOWNLOAD_URL": f"file://{self.www}",
            "RO_INSTALL_DIR": str(self.bin),
            "NO_COLOR": "1",
            **env,
        }
        # A new session has no terminal, so no questions and no menus.
        return subprocess.run(
            ["sh", str(self.script), "--no-join"], env=e, capture_output=True, text=True,
            stdin=subprocess.DEVNULL, start_new_session=True, timeout=60,
        )

    def assertInstalled(self, r):
        self.assertEqual(r.returncode, 0, r.stdout + r.stderr)
        self.assertTrue((self.bin / "ro-worker").exists())

    def assertRefused(self, r, why):
        self.assertNotEqual(r.returncode, 0, r.stdout)
        self.assertIn(why, r.stderr)
        self.assertFalse((self.bin / "ro-worker").exists())

    def resign(self, key):
        rel = self.www / VERSION
        (rel / "SHA256SUMS.sig").write_text(key.sign(VERSION, (rel / "SHA256SUMS").read_bytes()))

    def test_a_signed_release_installs(self):
        r = self.install()
        self.assertInstalled(r)
        self.assertNotIn("signature", r.stdout)

    def test_any_listed_key_is_accepted(self):
        self.resign(self.other)
        self.assertInstalled(self.install())

    def test_a_key_not_listed_is_refused(self):
        (self.tmp / "k3").mkdir()
        self.resign(Key(self.tmp / "k3"))
        self.assertRefused(self.install(), "signature check failed")

    def test_altered_sums_are_refused_even_when_the_tarball_matches_them(self):
        rel = self.www / VERSION
        tgz = rel / f"{PKG}.tar.gz"
        tgz.write_bytes(tgz.read_bytes() + b"x")
        sums = subprocess.run(["sha256sum", tgz.name], cwd=rel, check=True, capture_output=True).stdout
        (rel / "SHA256SUMS").write_bytes(sums)
        self.assertRefused(self.install(), "signature check failed")

    def test_a_signature_for_another_version_is_refused(self):
        rel = self.www / VERSION
        (rel / "SHA256SUMS.sig").write_text(self.key.sign("v9.9.8", (rel / "SHA256SUMS").read_bytes()))
        self.assertRefused(self.install(), "signature check failed")

    def test_a_malformed_signature_is_refused(self):
        (self.www / VERSION / "SHA256SUMS.sig").write_text("not base64 at all!\n")
        self.assertRefused(self.install(), "signature check failed")

    def test_a_missing_signature_is_refused(self):
        (self.www / VERSION / "SHA256SUMS.sig").unlink()
        self.assertRefused(self.install(), "RO_SKIP_SIGNATURE=1 installs without it")

    def test_skip_installs_without_a_signature_and_says_so(self):
        (self.www / VERSION / "SHA256SUMS.sig").unlink()
        r = self.install(RO_SKIP_SIGNATURE="1")
        self.assertInstalled(r)
        self.assertIn("signature is not checked", r.stdout)

    def test_the_checksum_is_still_checked(self):
        tgz = self.www / VERSION / f"{PKG}.tar.gz"
        tgz.write_bytes(tgz.read_bytes() + b"x")
        self.assertRefused(self.install(), "checksum mismatch")

    def test_without_openssl_3_a_user_install_warns_and_goes_on(self):
        stub(self.stubs, "openssl", 'echo "LibreSSL 3.3.6"\n')
        r = self.install()
        self.assertInstalled(r)
        self.assertIn("cannot check the release's signature", r.stdout)

    def test_without_openssl_3_a_root_install_stops(self):
        stub(self.stubs, "openssl", 'echo "LibreSSL 3.3.6"\n')
        stub(self.stubs, "id", '[ "$*" = -u ] && { echo 0; exit 0; }\nexec /usr/bin/id "$@"\n')
        self.assertRefused(self.install(), "as root the install stops")

    def test_without_openssl_3_a_bad_signature_is_not_caught_as_a_user(self):
        # The limit the docs describe: without OpenSSL 3 only the checksum
        # stands, so this documents it rather than hides it.
        stub(self.stubs, "openssl", 'echo "LibreSSL 3.3.6"\n')
        (self.www / VERSION / "SHA256SUMS.sig").write_text("bad\n")
        self.assertInstalled(self.install())


if __name__ == "__main__":
    unittest.main()
