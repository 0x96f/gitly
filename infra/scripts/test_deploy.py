#!/usr/bin/env python3
"""Tests for the admin SSH key choice in infra/scripts/deploy.sh."""

from __future__ import annotations

import os
from pathlib import Path
import pty
import shutil
import subprocess
import tempfile
import unittest


SCRIPTS = Path(__file__).resolve().parent

# On macOS this is bash 3.2, the oldest version the scripts must support.
BASH = "/bin/bash" if Path("/bin/bash").exists() else "bash"

FAKE_BUN = """#!/bin/bash
printf '%s|%s|%s\\n' "${0##*/}" "$*" "${HCLOUD_SSH_PUBLIC_KEY-unset}" >> "$FAKE_LOG"
"""


class TestAdminKeyChoice(unittest.TestCase):
    @classmethod
    def setUpClass(cls) -> None:
        tmp = tempfile.TemporaryDirectory()
        cls.addClassCleanup(tmp.cleanup)
        cls.keys = Path(tmp.name)
        for name in ("one", "two"):
            subprocess.run(
                ["ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-C", f"{name}@test",
                 "-f", str(cls.keys / name)],
                check=True,
            )
        # Creates one-cert.pub.
        subprocess.run(
            ["ssh-keygen", "-q", "-s", str(cls.keys / "two"), "-I", "id", "-n", "root",
             str(cls.keys / "one.pub")],
            check=True,
        )

    def setUp(self) -> None:
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        root = Path(tmp.name)
        # The spaces check that the paths are quoted.
        self.home = root / "home dir"
        self.ssh_dir = self.home / ".ssh"
        self.ssh_dir.mkdir(parents=True)
        infra = root / "repo dir" / "infra"
        (infra / "scripts").mkdir(parents=True)
        for name in ("deploy.sh", "select-admin-key.sh"):
            shutil.copy(SCRIPTS / name, infra / "scripts" / name)
        self.script = infra / "scripts" / "deploy.sh"
        self.log = root / "log"
        self.log.touch()
        fake_bin = root / "bin"
        fake_bin.mkdir()
        for name in ("bun", "bunx"):
            (fake_bin / name).write_text(FAKE_BUN, encoding="utf-8")
            (fake_bin / name).chmod(0o755)
        self.env = {
            "PATH": f"{fake_bin}:{os.environ['PATH']}",
            "HOME": str(self.home),
            "FAKE_LOG": str(self.log),
        }

    def add_key(self, source: str, name: str) -> Path:
        return Path(shutil.copy(self.keys / source, self.ssh_dir / name))

    def public_key(self, name: str) -> str:
        """The key as deploy.sh exports it: type and data, no comment."""
        return " ".join((self.keys / f"{name}.pub").read_text(encoding="utf-8").split()[:2])

    def deploy(self, *args: str, key: str | None = None) -> subprocess.CompletedProcess[str]:
        env = dict(self.env)
        if key is not None:
            env["HCLOUD_SSH_PUBLIC_KEY"] = key
        return subprocess.run(
            [BASH, str(self.script), *args],
            env=env,
            stdin=subprocess.DEVNULL,
            capture_output=True,
            text=True,
            check=False,
        )

    def assert_deployed_with(self, name: str, action: str = "deploy") -> None:
        self.assertEqual(
            self.log.read_text(encoding="utf-8").splitlines()[-1],
            f"bunx|sst {action} --stage production|{self.public_key(name)}",
        )

    def assert_failed_early(self, res: subprocess.CompletedProcess[str]) -> None:
        self.assertNotEqual(res.returncode, 0, res.stdout)
        self.assertEqual(self.log.read_text(encoding="utf-8"), "", "bun ran before the key check")

    def test_no_key(self) -> None:
        # A private key, a certificate, and a broken file do not count.
        self.add_key("one", "one")
        self.add_key("one", "private.pub")
        self.add_key("one-cert.pub", "one-cert.pub")
        (self.ssh_dir / "broken.pub").write_text("ssh-ed25519 AAAAbroken\n", encoding="utf-8")
        for action in ("deploy", "diff"):
            with self.subTest(action):
                res = self.deploy(action)
                self.assert_failed_early(res)
                self.assertIn("no SSH public key found", res.stderr)
                self.assertIn("ssh-keygen -t ed25519", res.stderr)
                self.assertIn("HCLOUD_SSH_PUBLIC_KEY", res.stderr)

    def test_no_ssh_directory(self) -> None:
        self.ssh_dir.rmdir()
        self.assert_failed_early(self.deploy())

    def test_one_key_is_used(self) -> None:
        path = self.add_key("one.pub", "my key.pub")
        self.add_key("one-cert.pub", "one-cert.pub")
        for action in ("deploy", "diff"):
            with self.subTest(action):
                res = self.deploy(action)
                self.assertEqual(res.returncode, 0, res.stderr)
                self.assertIn(str(path), res.stdout)
                self.assert_deployed_with("one", action)

    def test_several_keys_without_terminal(self) -> None:
        paths = [self.add_key("one.pub", "a.pub"), self.add_key("two.pub", "b c.pub")]
        res = self.deploy()
        self.assert_failed_early(res)
        for path in paths:
            self.assertIn(str(path), res.stderr)
        self.assertIn("HCLOUD_SSH_PUBLIC_KEY", res.stderr)

    def run_in_terminal(self, typed: bytes) -> tuple[int, str]:
        master, slave = pty.openpty()
        proc = subprocess.Popen(
            [BASH, str(self.script)], env=self.env, stdin=slave, stdout=slave, stderr=slave
        )
        os.close(slave)
        os.write(master, typed)
        output = b""
        while True:
            try:
                chunk = os.read(master, 4096)
            except OSError:  # Linux reports the closed terminal as an error.
                break
            if not chunk:
                break
            output += chunk
        os.close(master)
        return proc.wait(timeout=30), output.decode("utf-8", "replace")

    def test_several_keys_in_terminal(self) -> None:
        self.add_key("one.pub", "a.pub")
        path = self.add_key("two.pub", "b c.pub")
        # Invalid answers, including an empty one, must ask again.
        code, output = self.run_in_terminal(b"\n0\n3\nx\n2\n")
        self.assertEqual(code, 0, output)
        self.assertEqual(output.count("That is not one of the choices."), 4, output)
        self.assertIn("SHA256:", output)
        self.assertIn(f"HCLOUD_SSH_PUBLIC_KEY='{path}'", output)
        self.assert_deployed_with("two")

    def test_no_answer_in_terminal(self) -> None:
        self.add_key("one.pub", "a.pub")
        self.add_key("two.pub", "b.pub")
        code, output = self.run_in_terminal(b"\x04")  # Ctrl-D
        self.assertNotEqual(code, 0, output)
        self.assertEqual(self.log.read_text(encoding="utf-8"), "")

    def test_configured_key(self) -> None:
        # The configured key wins over the keys in ~/.ssh.
        self.add_key("one.pub", "a.pub")
        self.add_key("one.pub", "b.pub")
        other = self.home / "other keys"
        other.mkdir()
        path = other / "k.pub"
        text = (self.keys / "two.pub").read_text(encoding="utf-8")
        path.write_text(text.rstrip("\n") + "\r\n", encoding="utf-8", newline="")
        for key in (str(path), "~/other keys/k.pub", text.strip(), self.public_key("two")):
            with self.subTest(key):
                res = self.deploy(key=key)
                self.assertEqual(res.returncode, 0, res.stderr)
                self.assert_deployed_with("two")

    def test_configured_key_missing_or_invalid(self) -> None:
        bad = self.home / "bad.pub"
        one = (self.keys / "one.pub").read_text(encoding="utf-8")
        two = (self.keys / "two.pub").read_text(encoding="utf-8")
        bad.write_text(one + two, encoding="utf-8")
        for key, message in (
            ("~/nope.pub", f"file not found: {self.home}/nope.pub"),
            (str(self.ssh_dir), "file not found"),
            (str(bad), "not a valid SSH public key"),
            (one + two, "not a valid SSH public key"),
            ("ssh-ed25519 AAAA$(touch pwned)", "not a valid SSH public key"),
            (str(self.keys / "one-cert.pub"), "not a valid SSH public key"),
        ):
            with self.subTest(key):
                res = self.deploy(key=key)
                self.assert_failed_early(res)
                self.assertIn(message, res.stderr)

    def test_private_key_is_rejected_and_not_printed(self) -> None:
        private = (self.keys / "one").read_text(encoding="utf-8")
        for key in (str(self.keys / "one"), private):
            with self.subTest(key[:20]):
                res = self.deploy(key=key)
                self.assert_failed_early(res)
                self.assertIn("private key", res.stderr)
                self.assertIn(".pub", res.stderr)
                for line in private.splitlines():
                    self.assertNotIn(line, res.stdout + res.stderr)

    def test_remove_and_help_need_no_key(self) -> None:
        res = self.deploy("remove")
        self.assertEqual(res.returncode, 0, res.stderr)
        self.assertEqual(
            self.log.read_text(encoding="utf-8").splitlines()[-1],
            "bunx|sst remove --stage production|unset",
        )
        self.log.write_text("", encoding="utf-8")
        res = self.deploy("--help")
        self.assertEqual(res.returncode, 0, res.stderr)
        self.assertIn("Usage:", res.stdout)
        self.assertEqual(self.log.read_text(encoding="utf-8"), "")


if __name__ == "__main__":
    unittest.main()
