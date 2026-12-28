#!/usr/bin/env python3
"""Drift test: every env var the apps read must be wired through the deploy.

The SST deploy lists env vars by name in several places. A var added to the
backend or web server but not to all of them silently cannot be set by operators.
"""

from __future__ import annotations

from pathlib import Path
import re
import unittest


REPO = Path(__file__).resolve().parents[2]

# Vars the deploy layout fixes. Operators cannot set them through infra/.env.
DEPLOY_OWNED = {
    # Listen addresses and paths match the container layout and volume mounts.
    "GITLY_HTTP_ADDR",
    "GITLY_SSH_ADDR",
    "GITLY_DATA_DIR",
    "GITLY_DB_PATH",
    "GITLY_REPOS_DIR",
    # Storage comes from the R2 bucket the deploy creates.
    "GITLY_STORAGE_TYPE",
    "GITLY_S3_ENDPOINT",
    "GITLY_S3_REGION",
    "GITLY_S3_BUCKET",
    "GITLY_S3_BASE_PATH",
    "GITLY_S3_ACCESS_KEY",
    "GITLY_S3_SECRET_KEY",
    # Derived from GITLY_DOMAIN.
    "GITLY_PUBLIC_URL",
    "GITLY_GIT_HTTP_URL",
    "GITLY_SSH_HOST",
    # The web container's bind address and its link to the backend container.
    "HOST",
    "PORT",
    "GITLY_API_URL",
}

# Web code reads some generic names (for example NODE_ENV) that are not Gitly
# settings. Only GITLY_* names and the two names below count as app settings.
WEB_GENERIC_ALLOWED = {"HOST", "PORT"}

GO_NAME = re.compile(r'"(GITLY_[A-Z0-9_]+)"')
WEB_NAME = re.compile(r'process\.env(?:\.([A-Za-z_][A-Za-z0-9_]*)|\["([A-Za-z0-9_]+)"\])')


def read(rel: str) -> str:
    return (REPO / rel).read_text(encoding="utf-8")


def app_env_vars() -> set[str]:
    names: set[str] = set()
    for path in (REPO / "backend").rglob("*.go"):
        if path.name.endswith("_test.go"):
            continue
        names.update(GO_NAME.findall(path.read_text(encoding="utf-8")))

    web_files = [REPO / "web" / "server.mjs"]
    for pattern in ("*.ts", "*.tsx"):
        web_files.extend((REPO / "web" / "src").rglob(pattern))
    for path in web_files:
        if path.name == "routeTree.gen.ts" or "node_modules" in path.parts:
            continue
        for dot, bracket in WEB_NAME.findall(path.read_text(encoding="utf-8")):
            name = dot or bracket
            if name.startswith("GITLY_") or name in WEB_GENERIC_ALLOWED:
                names.add(name)
    return names


def sst_environment_block() -> str:
    text = read("infra/sst.config.ts")
    start = text.index('"gitly-deploy"')
    env = text.index("environment: {", start)
    end = text.index("\n        },", env)
    return text[env:end]


def sst_hash_block() -> str:
    """The hash.update(JSON.stringify({ ... })) call that feeds deployHash."""
    text = read("infra/sst.config.ts")
    start = text.index("JSON.stringify({")
    end = text.index("const deployHash", start)
    return text[start:end]


# Vars whose environment value is not a plain const, so the identifier rule
# does not apply. GITLY_SECRET_KEY is listed in the command `triggers` directly.
HASH_RULE_EXCEPTIONS = {"GITLY_SECRET_KEY"}


class TestEnvCoverage(unittest.TestCase):
    @classmethod
    def setUpClass(cls) -> None:
        cls.app_vars = app_env_vars()
        cls.sst_env = sst_environment_block()
        cls.script = read("infra/scripts/sync-and-deploy.sh")
        cls.r2_compose = read("deploy/docker-compose.r2.yml")
        cls.root_compose = read("docker-compose.yml")
        cls.infra_example = read("infra/.env.example")

    def test_collection_found_vars(self) -> None:
        self.assertGreaterEqual(len(self.app_vars), 30, sorted(self.app_vars))
        for known in ("GITLY_SECRET_KEY", "GITLY_INSTANCE_NAME", "GITLY_API_URL", "HOST"):
            self.assertIn(known, self.app_vars)

    def test_deploy_owned_still_read(self) -> None:
        stale = DEPLOY_OWNED - self.app_vars
        self.assertFalse(stale, f"DEPLOY_OWNED names no app reads any more: {sorted(stale)}")

    def test_operator_vars_wired_everywhere(self) -> None:
        problems = []
        for name in sorted(self.app_vars - DEPLOY_OWNED):
            checks = [
                ("infra/sst.config.ts (gitly-deploy environment)",
                 re.search(rf"^\s*{name}:", self.sst_env, re.M)),
                ("infra/scripts/sync-and-deploy.sh (format_compose_env)",
                 re.search(rf"^\s*format_compose_env {name}\s", self.script, re.M)),
                ("deploy/docker-compose.r2.yml",
                 re.search(rf"^\s*{name}:", self.r2_compose, re.M)),
                ("docker-compose.yml",
                 re.search(rf"^\s*{name}:", self.root_compose, re.M)),
                ("infra/.env.example",
                 re.search(rf"^#?\s*{name}=", self.infra_example, re.M)),
            ]
            for where, found in checks:
                if not found:
                    problems.append(f"{name} is missing from {where}")
        self.assertFalse(problems, "\n" + "\n".join(problems))

    def test_operator_vars_feed_deploy_hash(self) -> None:
        """Changing one operator setting must change deployHash, or no redeploy."""
        hash_block = sst_hash_block()
        problems = []
        for name in sorted(self.app_vars - DEPLOY_OWNED - HASH_RULE_EXCEPTIONS):
            m = re.search(rf"^\s*{name}:\s*(.+?),\s*$", self.sst_env, re.M)
            if not m:
                continue  # missing from the environment block: reported above
            ident = re.search(r"([A-Za-z_]\w*)\)*$", m.group(1)).group(1)
            direct = re.search(rf"^\s*{ident}\s*,\s*$", hash_block, re.M)
            hashed = re.search(rf"\.update\(\s*{ident}\s*\)", hash_block)
            if not (direct or hashed):
                problems.append(
                    f"{name} ({ident}) does not feed the deployHash JSON in infra/sst.config.ts"
                )
        self.assertFalse(problems, "\n" + "\n".join(problems))


if __name__ == "__main__":
    unittest.main()
