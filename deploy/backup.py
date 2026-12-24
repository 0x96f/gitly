#!/usr/bin/env python3
"""Daily Gitly backup script for Cloudflare R2 and S3-compatible buckets.

Takes a WAL-consistent SQLite snapshot, archives it together with bare Git
repositories and the SSH host key, uploads the archive to S3/R2, and prunes
expired backups under the configured prefix.
"""

from __future__ import annotations

import contextlib
from dataclasses import dataclass
from datetime import datetime, timedelta, timezone
import os
from pathlib import Path
import re
import shutil
import sqlite3
import sys
import tarfile
import tempfile
from typing import Any, Mapping
from urllib.parse import urlparse


BACKUP_FILENAME_RE = re.compile(
    r"^gitly-backup-\d{4}-\d{2}-\d{2}T\d{6}Z\.tar\.gz$"
)


@dataclass(frozen=True)
class BackupConfig:
    db_path: Path
    data_dir: Path
    s3_endpoint: str
    s3_region: str
    s3_bucket: str
    s3_prefix: str
    s3_access_key: str
    s3_secret_key: str
    retention_days: int


def normalize_prefix(raw: str) -> str:
    """Validate and normalize an S3 key prefix to have no leading '/' and one trailing '/'."""
    prefix = raw.strip()
    if not prefix:
        raise ValueError("BACKUP_S3_PREFIX must not be empty")
    if "\x00" in prefix or "\\" in prefix:
        raise ValueError("BACKUP_S3_PREFIX contains invalid characters")

    stripped = prefix.lstrip("/")
    if not stripped:
        raise ValueError("BACKUP_S3_PREFIX must not be empty")

    segments = stripped.rstrip("/").split("/")
    for seg in segments:
        if seg in ("", ".", ".."):
            raise ValueError(
                "BACKUP_S3_PREFIX must not contain empty, '.', or '..' segments"
            )

    return "/".join(segments) + "/"


def _validate_endpoint(raw: str) -> str:
    endpoint = raw.strip().rstrip("/")
    if not endpoint:
        raise ValueError("BACKUP_S3_ENDPOINT is required")
    parsed = urlparse(endpoint)
    if parsed.scheme not in ("http", "https") or not parsed.netloc:
        raise ValueError(
            "BACKUP_S3_ENDPOINT must be an absolute http:// or https:// URL"
        )
    return endpoint


def load_config(env: Mapping[str, str] | None = None) -> BackupConfig:
    """Load and validate backup configuration from environment variables."""
    source = os.environ if env is None else env

    raw_db_path = source.get("BACKUP_DB_PATH", "/opt/gitly/db/gitly.db").strip()
    if not raw_db_path:
        raise ValueError("BACKUP_DB_PATH must not be empty")

    raw_data_dir = source.get("BACKUP_DATA_DIR", "/opt/gitly/data").strip()
    if not raw_data_dir:
        raise ValueError("BACKUP_DATA_DIR must not be empty")

    s3_endpoint = _validate_endpoint(source.get("BACKUP_S3_ENDPOINT", ""))

    s3_region = source.get("BACKUP_S3_REGION", "auto").strip()
    if not s3_region:
        raise ValueError("BACKUP_S3_REGION must not be empty")

    s3_bucket = source.get("BACKUP_S3_BUCKET", "").strip()
    if not s3_bucket:
        raise ValueError("BACKUP_S3_BUCKET is required")

    raw_prefix = source["BACKUP_S3_PREFIX"] if "BACKUP_S3_PREFIX" in source else "backups/"
    s3_prefix = normalize_prefix(raw_prefix)

    s3_access_key = source.get("BACKUP_S3_ACCESS_KEY", "").strip()
    if not s3_access_key:
        raise ValueError("BACKUP_S3_ACCESS_KEY is required")

    s3_secret_key = source.get("BACKUP_S3_SECRET_KEY", "")
    if not s3_secret_key:
        raise ValueError("BACKUP_S3_SECRET_KEY is required")

    raw_retention = (
        source["BACKUP_RETENTION_DAYS"] if "BACKUP_RETENTION_DAYS" in source else "2"
    )
    try:
        retention_days = int(raw_retention.strip())
    except ValueError as exc:
        raise ValueError("BACKUP_RETENTION_DAYS must be an integer >= 1") from exc
    if retention_days < 1:
        raise ValueError("BACKUP_RETENTION_DAYS must be an integer >= 1")

    return BackupConfig(
        db_path=Path(raw_db_path),
        data_dir=Path(raw_data_dir),
        s3_endpoint=s3_endpoint,
        s3_region=s3_region,
        s3_bucket=s3_bucket,
        s3_prefix=s3_prefix,
        s3_access_key=s3_access_key,
        s3_secret_key=s3_secret_key,
        retention_days=retention_days,
    )


def create_backup_archive(
    db_path: Path,
    data_dir: Path,
    tmpdir: Path,
    now: datetime | None = None,
) -> Path:
    """Create a compressed backup tarball inside tmpdir and return its path."""
    if not db_path.is_file():
        raise FileNotFoundError(f"SQLite database not found: {db_path}")

    timestamp = (now or datetime.now(timezone.utc)).astimezone(timezone.utc)
    archive_name = f"gitly-backup-{timestamp.strftime('%Y-%m-%dT%H%M%SZ')}.tar.gz"
    snapshot_path = tmpdir / "gitly.db"
    archive_path = tmpdir / archive_name

    # SQLite's online backup API copies a consistent snapshot even while WAL
    # writes are active and uncommitted frames sit in gitly.db-wal.
    with contextlib.closing(sqlite3.connect(str(db_path), timeout=30.0)) as src:
        with contextlib.closing(sqlite3.connect(str(snapshot_path))) as dst:
            src.backup(dst)

    repos_dir = data_dir / "repos"
    host_key_path = data_dir / "ssh_host_ed25519_key"

    with tarfile.open(archive_path, mode="w:gz", dereference=False) as tar:
        tar.add(snapshot_path, arcname="gitly.db")
        if repos_dir.exists():
            tar.add(repos_dir, arcname="repos", recursive=True)
        if host_key_path.exists() and not host_key_path.is_dir():
            tar.add(host_key_path, arcname="ssh_host_ed25519_key")

    return archive_path


def create_s3_client(cfg: BackupConfig) -> Any:
    """Build a boto3 S3 client configured for Cloudflare R2 compatibility."""
    import boto3
    from botocore.config import Config

    base_kwargs: dict[str, Any] = {
        "signature_version": "s3v4",
        "s3": {"addressing_style": "path"},
    }
    try:
        client_config = Config(
            **base_kwargs,
            request_checksum_calculation="when_required",
            response_checksum_validation="when_required",
        )
    except TypeError:
        client_config = Config(**base_kwargs)

    return boto3.client(
        "s3",
        endpoint_url=cfg.s3_endpoint,
        region_name=cfg.s3_region,
        aws_access_key_id=cfg.s3_access_key,
        aws_secret_access_key=cfg.s3_secret_key,
        config=client_config,
    )


def upload_and_prune(
    s3_client: Any,
    cfg: BackupConfig,
    archive_path: Path,
    now: datetime | None = None,
) -> tuple[str, list[str]]:
    """Upload archive_path to S3/R2 and delete expired backup archives."""
    uploaded_key = f"{cfg.s3_prefix}{archive_path.name}"
    s3_client.upload_file(
        str(archive_path),
        cfg.s3_bucket,
        uploaded_key,
        ExtraArgs={"ContentType": "application/gzip"},
    )

    now_utc = (now or datetime.now(timezone.utc)).astimezone(timezone.utc)
    cutoff = now_utc - timedelta(days=cfg.retention_days)

    deleted_keys: list[str] = []
    continuation_token: str | None = None

    while True:
        list_kwargs: dict[str, Any] = {
            "Bucket": cfg.s3_bucket,
            "Prefix": cfg.s3_prefix,
        }
        if continuation_token is not None:
            list_kwargs["ContinuationToken"] = continuation_token

        response = s3_client.list_objects_v2(**list_kwargs)
        for obj in response.get("Contents") or []:
            key = obj.get("Key")
            last_modified = obj.get("LastModified")
            if not key or last_modified is None:
                continue
            if not key.startswith(cfg.s3_prefix):
                continue

            filename = key[len(cfg.s3_prefix) :]
            if not BACKUP_FILENAME_RE.match(filename):
                continue
            if key == uploaded_key:
                continue

            if last_modified.tzinfo is None:
                last_modified_utc = last_modified.replace(tzinfo=timezone.utc)
            else:
                last_modified_utc = last_modified.astimezone(timezone.utc)

            if last_modified_utc < cutoff:
                s3_client.delete_object(Bucket=cfg.s3_bucket, Key=key)
                deleted_keys.append(key)

        if not response.get("IsTruncated"):
            break
        continuation_token = response.get("NextContinuationToken")
        if not continuation_token:
            break

    return uploaded_key, deleted_keys


def run_backup(
    cfg: BackupConfig,
    s3_client: Any | None = None,
    now: datetime | None = None,
) -> tuple[str, list[str]]:
    """Run a full backup cycle using a private temporary directory."""
    if not cfg.db_path.is_file():
        raise FileNotFoundError(f"SQLite database not found: {cfg.db_path}")

    tmpdir = Path(tempfile.mkdtemp(prefix="gitly-backup-"))
    try:
        os.chmod(tmpdir, 0o700)
        archive_path = create_backup_archive(
            cfg.db_path, cfg.data_dir, tmpdir, now=now
        )
        client = s3_client if s3_client is not None else create_s3_client(cfg)
        return upload_and_prune(client, cfg, archive_path, now=now)
    finally:
        shutil.rmtree(tmpdir, ignore_errors=True)


def main() -> int:
    try:
        cfg = load_config()
        uploaded_key, deleted_keys = run_backup(cfg)
    except Exception as exc:  # noqa: BLE001
        print(f"backup failed: {exc}", file=sys.stderr)
        return 1

    print(
        f"uploaded s3://{cfg.s3_bucket}/{uploaded_key} "
        f"(pruned {len(deleted_keys)} old backup(s))"
    )
    return 0


if __name__ == "__main__":
    sys.exit(main())
