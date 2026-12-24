"""Unit tests for deploy/backup.py (standard library only, no boto3 required)."""

from __future__ import annotations

import contextlib
from datetime import datetime, timedelta, timezone
from pathlib import Path
import sqlite3
import tarfile
import tempfile
import unittest

import backup


class FakeS3Client:
    """In-memory S3 stub supporting paginated list_objects_v2, upload_file, and delete_object."""

    def __init__(
        self,
        objects: list[dict[str, object]] | None = None,
        page_size: int = 2,
        upload_time: datetime | None = None,
    ) -> None:
        self.objects: dict[str, dict[str, object]] = {}
        for obj in objects or []:
            self.objects[str(obj["Key"])] = dict(obj)
        self.page_size = page_size
        self.upload_time = upload_time or datetime.now(timezone.utc)
        self.uploaded: list[tuple[str, str, bytes]] = []
        self.deleted: list[tuple[str, str]] = []

    def upload_file(
        self,
        filename: str,
        bucket: str,
        key: str,
        ExtraArgs: dict[str, str] | None = None,  # noqa: N803
    ) -> None:
        data = Path(filename).read_bytes()
        self.uploaded.append((bucket, key, data))
        self.objects[key] = {
            "Key": key,
            "LastModified": self.upload_time,
            "Size": len(data),
        }

    def list_objects_v2(
        self,
        Bucket: str,  # noqa: N803
        Prefix: str = "",  # noqa: N803
        ContinuationToken: str | None = None,  # noqa: N803
    ) -> dict[str, object]:
        matching = [
            obj
            for key, obj in sorted(self.objects.items())
            if key.startswith(Prefix)
        ]
        start = int(ContinuationToken) if ContinuationToken is not None else 0
        page = matching[start : start + self.page_size]
        next_index = start + self.page_size
        is_truncated = next_index < len(matching)
        resp: dict[str, object] = {
            "Contents": page,
            "IsTruncated": is_truncated,
        }
        if is_truncated:
            resp["NextContinuationToken"] = str(next_index)
        return resp

    def delete_object(self, Bucket: str, Key: str) -> None:  # noqa: N803
        self.deleted.append((Bucket, Key))
        self.objects.pop(Key, None)


def _base_env(db_path: Path, data_dir: Path) -> dict[str, str]:
    return {
        "BACKUP_DB_PATH": str(db_path),
        "BACKUP_DATA_DIR": str(data_dir),
        "BACKUP_S3_ENDPOINT": "https://account.r2.cloudflarestorage.com",
        "BACKUP_S3_REGION": "auto",
        "BACKUP_S3_BUCKET": "gitly-prod",
        "BACKUP_S3_PREFIX": "backups/",
        "BACKUP_S3_ACCESS_KEY": "test-access-key",
        "BACKUP_S3_SECRET_KEY": "test-secret-key",
        "BACKUP_RETENTION_DAYS": "2",
    }


class TestBackupArchive(unittest.TestCase):
    def test_archive_captures_wal_db_repos_and_ssh_host_key(self) -> None:
        with tempfile.TemporaryDirectory() as root_str:
            root = Path(root_str)
            db_path = root / "db" / "gitly.db"
            db_path.parent.mkdir(parents=True)
            data_dir = root / "data"
            repo_dir = data_dir / "repos" / "1.git"
            repo_dir.mkdir(parents=True)
            (repo_dir / "HEAD").write_text("ref: refs/heads/main\n", encoding="utf-8")

            # Add an internal symlink inside repos/ to confirm dereference=False
            # preserves symlinks without following targets outside the repo.
            symlink_path = repo_dir / "external-link"
            symlink_path.symlink_to("/etc/passwd")

            host_key = data_dir / "ssh_host_ed25519_key"
            host_key.write_text("FAKE-ED25519-PRIVATE-KEY\n", encoding="utf-8")

            # Create a WAL-mode database and keep an active reader open so newly
            # written rows stay in the WAL file (uncheckpointed) while we back up.
            with contextlib.closing(sqlite3.connect(str(db_path))) as writer:
                writer.execute("PRAGMA journal_mode=WAL")
                writer.execute("PRAGMA wal_autocheckpoint=0")
                writer.execute("CREATE TABLE items (id INTEGER PRIMARY KEY, name TEXT)")
                writer.execute("INSERT INTO items (name) VALUES ('initial')")
                writer.commit()

                with contextlib.closing(sqlite3.connect(str(db_path))) as reader:
                    reader.execute("BEGIN")
                    reader.execute("SELECT COUNT(*) FROM items").fetchone()

                    writer.execute("INSERT INTO items (name) VALUES ('in-wal-1')")
                    writer.execute("INSERT INTO items (name) VALUES ('in-wal-2')")
                    writer.commit()

                    wal_path = Path(f"{db_path}-wal")
                    self.assertTrue(
                        wal_path.exists() and wal_path.stat().st_size > 0,
                        "expected uncheckpointed WAL frames before backup",
                    )

                    now = datetime(2026, 4, 10, 3, 15, 0, tzinfo=timezone.utc)
                    work_dir = root / "work"
                    work_dir.mkdir()
                    archive_path = backup.create_backup_archive(
                        db_path, data_dir, work_dir, now=now
                    )

            self.assertEqual(
                archive_path.name, "gitly-backup-2026-04-10T031500Z.tar.gz"
            )

            extract_dir = root / "extracted"
            extract_dir.mkdir()
            with tarfile.open(archive_path, "r:gz") as tar:
                members = {m.name: m for m in tar.getmembers()}
                self.assertIn("gitly.db", members)
                self.assertIn("repos/1.git/HEAD", members)
                self.assertIn("repos/1.git/external-link", members)
                self.assertTrue(members["repos/1.git/external-link"].issym())
                self.assertEqual(
                    members["repos/1.git/external-link"].linkname, "/etc/passwd"
                )
                self.assertIn("ssh_host_ed25519_key", members)

                for name in ("gitly.db", "repos/1.git/HEAD", "ssh_host_ed25519_key"):
                    tar.extract(members[name], path=extract_dir)

            with contextlib.closing(
                sqlite3.connect(str(extract_dir / "gitly.db"))
            ) as restored:
                rows = [
                    row[0]
                    for row in restored.execute(
                        "SELECT name FROM items ORDER BY id"
                    ).fetchall()
                ]
            self.assertEqual(rows, ["initial", "in-wal-1", "in-wal-2"])
            self.assertEqual(
                (extract_dir / "repos" / "1.git" / "HEAD").read_text(encoding="utf-8"),
                "ref: refs/heads/main\n",
            )
            self.assertEqual(
                (extract_dir / "ssh_host_ed25519_key").read_text(encoding="utf-8"),
                "FAKE-ED25519-PRIVATE-KEY\n",
            )


class TestUploadAndPrune(unittest.TestCase):
    def test_upload_and_prune_respects_retention_and_unrelated_keys(self) -> None:
        now = datetime(2026, 4, 10, 4, 0, 0, tzinfo=timezone.utc)
        existing = [
            {
                "Key": "backups/gitly-backup-2026-04-06T040000Z.tar.gz",
                "LastModified": now - timedelta(days=4),
            },
            {
                "Key": "backups/gitly-backup-2026-04-07T040000Z.tar.gz",
                "LastModified": now - timedelta(days=3),
            },
            {
                # Exactly at retention boundary (2 days old) must be kept.
                "Key": "backups/gitly-backup-2026-04-08T040000Z.tar.gz",
                "LastModified": now - timedelta(days=2),
            },
            {
                "Key": "backups/gitly-backup-2026-04-09T040000Z.tar.gz",
                "LastModified": now - timedelta(days=1),
            },
            {
                "Key": "backups/keep-me.txt",
                "LastModified": now - timedelta(days=30),
            },
            {
                "Key": "backups/nested/gitly-backup-2026-04-01T040000Z.tar.gz",
                "LastModified": now - timedelta(days=9),
            },
            {
                "Key": "attachments/abc",
                "LastModified": now - timedelta(days=30),
            },
        ]

        with tempfile.TemporaryDirectory() as root_str:
            root = Path(root_str)
            db_path = root / "gitly.db"
            data_dir = root / "data"
            data_dir.mkdir()
            with contextlib.closing(sqlite3.connect(str(db_path))) as conn:
                conn.execute("CREATE TABLE t (x INTEGER)")
                conn.commit()

            cfg = backup.load_config(_base_env(db_path, data_dir))
            fake_s3 = FakeS3Client(objects=existing, page_size=2, upload_time=now)

            uploaded_key, deleted_keys = backup.run_backup(
                cfg, s3_client=fake_s3, now=now
            )

        self.assertEqual(
            uploaded_key, "backups/gitly-backup-2026-04-10T040000Z.tar.gz"
        )
        self.assertEqual(len(fake_s3.uploaded), 1)
        self.assertEqual(
            deleted_keys,
            [
                "backups/gitly-backup-2026-04-06T040000Z.tar.gz",
                "backups/gitly-backup-2026-04-07T040000Z.tar.gz",
            ],
        )

        remaining_keys = set(fake_s3.objects.keys())
        self.assertIn("backups/gitly-backup-2026-04-10T040000Z.tar.gz", remaining_keys)
        self.assertIn("backups/gitly-backup-2026-04-09T040000Z.tar.gz", remaining_keys)
        self.assertIn("backups/gitly-backup-2026-04-08T040000Z.tar.gz", remaining_keys)
        self.assertIn("backups/keep-me.txt", remaining_keys)
        self.assertIn(
            "backups/nested/gitly-backup-2026-04-01T040000Z.tar.gz", remaining_keys
        )
        self.assertIn("attachments/abc", remaining_keys)
        self.assertNotIn(
            "backups/gitly-backup-2026-04-06T040000Z.tar.gz", remaining_keys
        )
        self.assertNotIn(
            "backups/gitly-backup-2026-04-07T040000Z.tar.gz", remaining_keys
        )


class TestValidation(unittest.TestCase):
    def test_rejects_missing_db_file(self) -> None:
        with tempfile.TemporaryDirectory() as root_str:
            root = Path(root_str)
            missing_db = root / "does-not-exist.db"
            data_dir = root / "data"
            data_dir.mkdir()
            cfg = backup.load_config(_base_env(missing_db, data_dir))
            fake_s3 = FakeS3Client()

            with self.assertRaises(FileNotFoundError):
                backup.run_backup(cfg, s3_client=fake_s3)

            self.assertFalse(missing_db.exists())
            self.assertEqual(fake_s3.uploaded, [])

    def test_prefix_normalization_and_hostile_prefixes(self) -> None:
        self.assertEqual(backup.normalize_prefix("backups"), "backups/")
        self.assertEqual(backup.normalize_prefix("/backups/daily"), "backups/daily/")
        self.assertEqual(backup.normalize_prefix("backups/"), "backups/")

        for bad_prefix in ("", "   ", "/", "///", "..", "../backups", "backups/../x", "./backups", "a//b", "a\\b"):
            with self.subTest(prefix=bad_prefix):
                env = _base_env(Path("/tmp/gitly.db"), Path("/tmp/data"))
                env["BACKUP_S3_PREFIX"] = bad_prefix
                with self.assertRaises(ValueError):
                    backup.load_config(env)

    def test_rejects_non_http_endpoint(self) -> None:
        for bad_endpoint in ("", "ftp://example.com", "file:///tmp/bucket", "s3://bucket", "https://", "not-a-url"):
            with self.subTest(endpoint=bad_endpoint):
                env = _base_env(Path("/tmp/gitly.db"), Path("/tmp/data"))
                env["BACKUP_S3_ENDPOINT"] = bad_endpoint
                with self.assertRaises(ValueError):
                    backup.load_config(env)

    def test_rejects_invalid_retention_days(self) -> None:
        for bad_retention in ("0", "-1", "abc", "", "1.5"):
            with self.subTest(retention=bad_retention):
                env = _base_env(Path("/tmp/gitly.db"), Path("/tmp/data"))
                env["BACKUP_RETENTION_DAYS"] = bad_retention
                with self.assertRaises(ValueError):
                    backup.load_config(env)


if __name__ == "__main__":
    unittest.main()
