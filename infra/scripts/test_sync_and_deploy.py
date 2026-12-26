#!/usr/bin/env python3
"""Regression tests for infra/scripts/sync-and-deploy.sh."""

from __future__ import annotations

import io
from pathlib import Path
import re
import subprocess
import tarfile
import tempfile
import unittest


SCRIPT_PATH = Path(__file__).resolve().parent / "sync-and-deploy.sh"


def extract_single_quoted_var(script_text: str, var_name: str) -> str:
    pattern = re.compile(rf"^{var_name}='(.*?)'\n", re.MULTILINE | re.DOTALL)
    match = pattern.search(script_text)
    if not match:
        raise AssertionError(f"Could not find single-quoted {var_name} in {SCRIPT_PATH}")
    return match.group(1)


class TestSyncAndDeployScript(unittest.TestCase):
    def setUp(self) -> None:
        self.script_text = SCRIPT_PATH.read_text(encoding="utf-8")

    def test_bash_syntax_valid(self) -> None:
        res = subprocess.run(
            ["bash", "-n", str(SCRIPT_PATH)],
            capture_output=True,
            text=True,
            check=False,
        )
        self.assertEqual(res.returncode, 0, res.stderr)

    def test_no_pipe_into_ssh_with_heredoc(self) -> None:
        # Piping tar into `ssh ... <<'EOF'` overwrites ssh's stdin with the heredoc,
        # discarding the tar stream and causing `gzip: stdin: not in gzip format`.
        bad = re.search(r"\|\s*ssh\b[^\n]*<<", self.script_text)
        self.assertIsNone(
            bad,
            f"Found piped ssh combined with heredoc: {bad.group(0) if bad else ''}",
        )

    def test_host_user_and_group_10001_created_before_backup_timer(self) -> None:
        # The backup unit runs as User=10001; systemd fails with 217/USER if the
        # host has no passwd/group entry for it.
        group = re.search(
            r"getent group 10001 >/dev/null \|\| groupadd\b[^\n]*--gid 10001", self.script_text
        )
        user = re.search(
            r"getent passwd 10001 >/dev/null \|\| useradd\b(?:[^\n]*\\\n)*[^\n]*--uid 10001",
            self.script_text,
        )
        self.assertIsNotNone(group, "missing guarded groupadd for gid 10001")
        self.assertIsNotNone(user, "missing guarded useradd for uid 10001")
        timer = self.script_text.index("systemctl enable --now gitly-backup.timer")
        self.assertLess(group.start(), timer)
        self.assertLess(user.start(), timer)

    def test_remote_sync_cmd_extracts_tar_from_stdin_and_preserves_data(self) -> None:
        remote_cmd = extract_single_quoted_var(self.script_text, "REMOTE_SYNC_CMD")

        # Validate bash syntax of the embedded remote command too.
        syntax = subprocess.run(
            ["bash", "-n"],
            input=remote_cmd,
            capture_output=True,
            text=True,
            check=False,
        )
        self.assertEqual(syntax.returncode, 0, syntax.stderr)

        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            (root / "data").mkdir()
            (root / "data" / "keep.txt").write_text("persist-data", encoding="utf-8")
            (root / "db").mkdir()
            (root / "db" / "gitly.db").write_text("persist-db", encoding="utf-8")

            # Build a minimal tar.gz stream with the expected top-level paths.
            buf = io.BytesIO()
            with tarfile.open(fileobj=buf, mode="w:gz") as tar:
                for rel, body in [
                    ("backend/main.go", b"package main\n"),
                    ("web/server.mjs", b"export {}\n"),
                    ("deploy/backup.py", b"print('ok')\n"),
                    ("Dockerfile.backend", b"FROM scratch\n"),
                    ("Dockerfile.web", b"FROM scratch\n"),
                ]:
                    info = tarfile.TarInfo(name=rel)
                    info.size = len(body)
                    tar.addfile(info, io.BytesIO(body))

            adapted_cmd = remote_cmd.replace("/opt/gitly", str(root))
            res = subprocess.run(
                ["bash", "-c", adapted_cmd],
                input=buf.getvalue(),
                capture_output=True,
                check=False,
            )
            self.assertEqual(res.returncode, 0, res.stderr.decode("utf-8", "replace"))
            self.assertEqual((root / "backend" / "main.go").read_text(), "package main\n")
            self.assertEqual((root / "web" / "server.mjs").read_text(), "export {}\n")
            self.assertEqual((root / "deploy" / "backup.py").read_text(), "print('ok')\n")
            self.assertEqual((root / "data" / "keep.txt").read_text(), "persist-data")
            self.assertEqual((root / "db" / "gitly.db").read_text(), "persist-db")


if __name__ == "__main__":
    unittest.main()
