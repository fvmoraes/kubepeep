import os
from pathlib import Path
import subprocess
import tempfile
import unittest


class ProvenanceTest(unittest.TestCase):
    def test_source_pin_is_mandatory(self):
        for ref in ["", "main", "deadbee", "z" * 40, "a" * 41]:
            result = subprocess.run(
                ["sh", "scripts/release/verify-pilot.sh", "package.zip", "bundle.json", ref, "root.jsonl"],
                env={"PATH": "/usr/bin:/bin"}, capture_output=True, check=False,
            )
            self.assertEqual(result.returncode, 2)

    def test_offline_policy_and_failure_propagation(self):
        with tempfile.TemporaryDirectory() as folder:
            gh = Path(folder) / "gh"
            gh.write_text('#!/bin/sh\nprintf "%s\\n" "$@"\nexit "$RESULT"\n')
            gh.chmod(0o755)
            for code in [0, 1]:
                result = subprocess.run(
                    ["sh", "scripts/release/verify-pilot.sh", "package.zip", "bundle.json", "a" * 40, "root.jsonl"],
                    env=dict(os.environ, PATH=folder + ":" + os.environ["PATH"], RESULT=str(code)),
                    text=True, capture_output=True, check=False,
                )
                self.assertEqual(result.returncode, code, result.stderr)
                self.assertEqual(result.stdout.splitlines(), [
                    "attestation", "verify", "package.zip", "--bundle", "bundle.json",
                    "--repo", "fvmoraes/kubepeep", "--signer-workflow",
                    "fvmoraes/kubepeep/.github/workflows/provenance-pilot.yml",
                    "--source-digest", "a" * 40, "--deny-self-hosted-runners",
                    "--custom-trusted-root", "root.jsonl",
                ])

    def test_only_manual_sandbox_can_sign(self):
        workflow = Path(".github/workflows/provenance-pilot.yml").read_text()
        self.assertIn("workflow_dispatch:", workflow)
        self.assertNotIn("contents: write", workflow)
        self.assertNotIn("gh release", workflow)
        build, sign = workflow.split("\n  attest:\n")
        self.assertNotIn("id-token: write", build)
        self.assertNotIn("checkout@", sign)
        for target in ["linux", "darwin", "windows"]:
            self.assertIn(target, build)
        self.assertIn("id-token: write", sign)
        self.assertIn("attestations: write", sign)
        self.assertIn("verify-pilot.sh", build)
