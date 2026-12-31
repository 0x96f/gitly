#!/usr/bin/env python3
"""Regression tests for infra/scripts/sync-and-deploy.sh."""

from __future__ import annotations

import io
import os
from pathlib import Path
import re
import shutil
import subprocess
import tarfile
import tempfile
import unittest


SCRIPT_PATH = Path(__file__).resolve().parent / "sync-and-deploy.sh"

# On macOS this is bash 3.2, the oldest version the scripts must support.
BASH = "/bin/bash" if Path("/bin/bash").exists() else "bash"

# Throwaway public keys. They only need the right shape.
HOST_KEY = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAI" + "H" * 43
OLD_HOST_KEY = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAI" + "O" * 43
ADMIN_KEY = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAI" + "A" * 43
SECRET = "fake-secret-value"

# Records each call: the arguments, stdin, and the known_hosts file at that moment.
FAKE_SSH = r"""#!/bin/bash
n=$(ls "$FAKE_LOG" | grep -c '\.args$')
printf '%s\n' "$@" > "$FAKE_LOG/$n.args"
for arg in "$@"; do
  case "$arg" in
    UserKnownHostsFile=*)
      file="${arg#*=}"
      file="${file#\"}"
      cat "${file%\"}" > "$FAKE_LOG/$n.known_hosts"
      ;;
  esac
done
cat > "$FAKE_LOG/$n.stdin"
if [ -n "$FAKE_SSH_ERROR" ]; then
  printf '%s\n' "$FAKE_SSH_ERROR" >&2
  exit 255
fi
"""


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


class TestSyncAndDeployRun(unittest.TestCase):
    """Run a copy of the script in a temp tree with a fake ssh."""

    def setUp(self) -> None:
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        # The space checks that the paths are quoted.
        self.root = Path(tmp.name) / "repo dir"
        scripts = self.root / "infra" / "scripts"
        scripts.mkdir(parents=True)
        self.script = scripts / "sync-and-deploy.sh"
        shutil.copy(SCRIPT_PATH, self.script)
        for name in ("backend", "web", "deploy"):
            (self.root / name).mkdir()
        for name in ("Dockerfile.backend", "Dockerfile.web"):
            (self.root / name).write_text("FROM scratch\n", encoding="utf-8")

        self.known_hosts = self.root / "infra" / ".sst" / "known_hosts-42"
        self.log = Path(tmp.name) / "log"
        self.log.mkdir()
        self.bin = Path(tmp.name) / "bin"
        self.bin.mkdir()
        for name, body in (("ssh", FAKE_SSH), ("sleep", "#!/bin/bash\n")):
            (self.bin / name).write_text(body, encoding="utf-8")
            (self.bin / name).chmod(0o755)

    def run_script(self, **overrides: str | None) -> subprocess.CompletedProcess[str]:
        env: dict[str, str | None] = {
            "PATH": f"{self.bin}:{os.environ['PATH']}",
            "HOME": str(self.root),
            "FAKE_LOG": str(self.log),
            "FAKE_SSH_ERROR": "",
            "SERVER_ID": "42",
            "SERVER_IP": "192.0.2.10",
            "SERVER_HOST_PUBLIC_KEY": HOST_KEY,
            "DEPLOY_SSH_PRIVATE_KEY": "fake-deploy-key",
            "GITLY_DOMAIN": "git.example.com",
            "GITLY_SSH_PORT": "2222",
            "GITLY_S3_ENDPOINT": "https://r2.example.com",
            "GITLY_S3_BUCKET": "bucket",
            "GITLY_S3_ACCESS_KEY": SECRET,
            "GITLY_S3_SECRET_KEY": SECRET,
            "GITLY_SECRET_KEY": SECRET,
            "BACKUP_RETENTION_DAYS": "2",
            "BACKUP_CALENDAR": "*-*-* 03:00:00 UTC",
        }
        env.update(overrides)
        return subprocess.run(
            [BASH, str(self.script)],
            env={k: v for k, v in env.items() if v is not None},
            stdin=subprocess.DEVNULL,
            capture_output=True,
            text=True,
            check=False,
        )

    def calls(self, kind: str) -> list[str]:
        files = sorted(self.log.glob(f"*.{kind}"), key=lambda p: int(p.stem))
        return [p.read_bytes().decode("utf-8", "replace") for p in files]

    def test_generated_host_key_is_pinned_before_first_connection(self) -> None:
        for existing in (None, ""):
            with self.subTest(existing=existing):
                shutil.rmtree(self.known_hosts.parent, ignore_errors=True)
                if existing is not None:
                    self.known_hosts.parent.mkdir()
                    self.known_hosts.write_text(existing, encoding="utf-8")
                for old in self.log.iterdir():
                    old.unlink()

                res = self.run_script()

                self.assertEqual(res.returncode, 0, res.stderr)
                expected = f"192.0.2.10 {HOST_KEY}\n"
                self.assertEqual(self.calls("known_hosts")[0], expected)
                self.assertEqual(self.known_hosts.read_text(encoding="utf-8"), expected)
                self.assertEqual(self.known_hosts.stat().st_mode & 0o777, 0o600)
                for args in self.calls("args"):
                    self.assertIn("StrictHostKeyChecking=yes\n", args)

    def test_existing_pin_is_kept(self) -> None:
        self.known_hosts.parent.mkdir()
        pin = f"192.0.2.10 {OLD_HOST_KEY}\n"
        self.known_hosts.write_text(pin, encoding="utf-8")
        res = self.run_script()
        self.assertEqual(res.returncode, 0, res.stderr)
        self.assertEqual(self.calls("known_hosts")[0], pin)
        self.assertEqual(self.known_hosts.read_text(encoding="utf-8"), pin)

    def test_host_key_is_required(self) -> None:
        for value in (None, ""):
            with self.subTest(value=value):
                res = self.run_script(SERVER_HOST_PUBLIC_KEY=value)
                self.assertNotEqual(res.returncode, 0)
                self.assertIn("SERVER_HOST_PUBLIC_KEY", res.stderr)
                self.assertEqual(self.calls("args"), [])

    def test_hostile_host_keys_are_rejected(self) -> None:
        for value in (
            f"{HOST_KEY}\n* {OLD_HOST_KEY}",
            f"{HOST_KEY}\n",
            f"{HOST_KEY}\r",
            f"{HOST_KEY} $(touch pwned)",
            f"@cert-authority * {HOST_KEY}",
            "ssh-ed25519 AAAA;id",
            "ssh-rsa AAAAB3NzaC1yc2EAAAADAQABAAAAgQ==",
        ):
            with self.subTest(value=value):
                res = self.run_script(SERVER_HOST_PUBLIC_KEY=value)
                self.assertNotEqual(res.returncode, 0)
                self.assertIn("SERVER_HOST_PUBLIC_KEY must be", res.stderr)
                self.assertEqual(self.calls("args"), [])
                self.assertFalse(self.known_hosts.exists())

    def test_host_key_mismatch_sends_nothing(self) -> None:
        res = self.run_script(
            FAKE_SSH_ERROR="Host key verification failed.", ADMIN_SSH_PUBLIC_KEY=ADMIN_KEY
        )
        self.assertNotEqual(res.returncode, 0)
        self.assertIn("does not match the pinned key", res.stderr)
        self.assertIn("before it sent any secrets", res.stderr)
        self.assertIn(str(self.known_hosts), res.stderr)
        self.assertIn("docs/deployment.md", res.stderr)
        # Every call was the harmless connection test, and it kept retrying.
        self.assertEqual(len(self.calls("args")), 36)
        for args in self.calls("args"):
            self.assertTrue(args.endswith("\nroot@192.0.2.10\ntrue\n"), args)
            self.assertNotIn(SECRET, args)
        self.assertEqual("".join(self.calls("stdin")), "")

    def test_other_ssh_failures_show_the_ssh_error(self) -> None:
        res = self.run_script(FAKE_SSH_ERROR="Connection refused")
        self.assertNotEqual(res.returncode, 0)
        self.assertIn("timed out waiting for SSH", res.stderr)
        self.assertIn("Connection refused", res.stderr)
        self.assertNotIn("pinned key", res.stderr)

    def test_admin_key_is_sent_on_stdin_with_marker(self) -> None:
        res = self.run_script(ADMIN_SSH_PUBLIC_KEY=f"{ADMIN_KEY} me@laptop $(touch pwned)")
        self.assertEqual(res.returncode, 0, res.stderr)
        self.assertIn(f"{ADMIN_KEY} gitly-admin-key\n", self.calls("stdin"))
        for args in self.calls("args"):
            self.assertNotIn(ADMIN_KEY, args)
            self.assertNotIn("pwned", args)

    def test_empty_admin_key_changes_nothing(self) -> None:
        for value in (None, ""):
            with self.subTest(value=value):
                res = self.run_script(ADMIN_SSH_PUBLIC_KEY=value)
                self.assertEqual(res.returncode, 0, res.stderr)
                self.assertNotIn("authorized_keys", "".join(self.calls("args")))

    def test_hostile_admin_keys_are_rejected(self) -> None:
        for value in (
            f"{ADMIN_KEY}\n{OLD_HOST_KEY}",
            f"{ADMIN_KEY}\r{OLD_HOST_KEY}",
            f'command="id" {ADMIN_KEY}',
            "ssh-ed25519 AAAA$(touch pwned)",
            "ssh-ed25519 AAAA';touch pwned;'",
            "ssh-ed25519",
            "not a key",
        ):
            with self.subTest(value=value):
                res = self.run_script(ADMIN_SSH_PUBLIC_KEY=value)
                self.assertNotEqual(res.returncode, 0)
                self.assertIn("ADMIN_SSH_PUBLIC_KEY must be", res.stderr)
                self.assertEqual(self.calls("args"), [])


class TestAuthorizedKeys(unittest.TestCase):
    """Run the remote admin key command against a temp directory."""

    def install(self, before: str | None, line: str) -> str:
        cmd = extract_single_quoted_var(
            SCRIPT_PATH.read_text(encoding="utf-8"), "REMOTE_ADMIN_KEY_CMD"
        )
        with tempfile.TemporaryDirectory() as tmp:
            ssh_dir = Path(tmp) / "ssh"
            keys = ssh_dir / "authorized_keys"
            if before is not None:
                ssh_dir.mkdir()
                keys.write_text(before, encoding="utf-8")
                keys.chmod(0o644)
            res = subprocess.run(
                [BASH, "-c", cmd.replace("/root/.ssh", str(ssh_dir))],
                input=line + "\n",
                capture_output=True,
                text=True,
                check=False,
            )
            self.assertEqual(res.returncode, 0, res.stderr)
            self.assertEqual(keys.stat().st_mode & 0o777, 0o600)
            self.assertEqual([p.name for p in ssh_dir.iterdir()], ["authorized_keys"])
            return keys.read_text(encoding="utf-8")

    def test_other_lines_are_kept(self) -> None:
        new = f"{ADMIN_KEY} gitly-admin-key"
        deploy = "ssh-ed25519 AAAAdeploy"
        other = "# note about gitly-admin-key here\nssh-rsa AAAAother me@not-gitly-admin-key"
        cases = {
            "normal file": f"{deploy}\n{other}\n",
            "no newline at the end": f"{deploy}\n{other}",
            "earlier admin key": f"{deploy}\nssh-rsa AAAAold gitly-admin-key\n{other}\n",
            "same admin key": f"{deploy}\n{other}\n{new}\n",
            "earlier key without newline": f"{deploy}\n{other}\nssh-rsa AAAAold gitly-admin-key",
        }
        for name, before in cases.items():
            with self.subTest(name):
                self.assertEqual(self.install(before, new), f"{deploy}\n{other}\n{new}\n")

    def test_missing_file_is_created(self) -> None:
        new = f"{ADMIN_KEY} gitly-admin-key"
        self.assertEqual(self.install(None, new), f"{new}\n")
        self.assertEqual(self.install("", new), f"{new}\n")


if __name__ == "__main__":
    unittest.main()
