#!/usr/bin/env python3
"""Static checks for infra/sst.config.ts."""

from __future__ import annotations

from pathlib import Path
import re
import unittest


CONFIG = Path(__file__).resolve().parents[1] / "sst.config.ts"


class TestSstConfig(unittest.TestCase):
    def setUp(self) -> None:
        text = CONFIG.read_text(encoding="utf-8")
        self.code = re.sub(r"^\s*//.*\n", "", text, flags=re.MULTILINE)

    def test_server_ignores_changes_that_would_replace_it(self) -> None:
        # Hetzner replaces the VM, and deletes its data, when one of these changes.
        start = self.code.index('new hcloud.Server(\n      "gitly-server"')
        server = self.code[start : self.code.index("\n    );", start)]
        match = re.search(r"ignoreChanges: \[([^\]]*)\]", server)
        self.assertIsNotNone(match, "gitly-server has no ignoreChanges")
        ignored = set(re.findall(r'"(\w+)"', match.group(1)))
        self.assertLessEqual({"userData", "sshKeys"}, ignored)

    def test_nothing_is_deleted_before_it_is_replaced(self) -> None:
        # This can spread to the resources that depend on it, including the VM.
        self.assertNotIn("deleteBeforeReplace", self.code)

    def test_admin_key_change_triggers_a_deploy(self) -> None:
        start = self.code.index("JSON.stringify({")
        hashed = self.code[start : self.code.index("const deployHash", start)]
        self.assertRegex(hashed, r"\n\s*personalSshPublicKey,\n")


if __name__ == "__main__":
    unittest.main()
