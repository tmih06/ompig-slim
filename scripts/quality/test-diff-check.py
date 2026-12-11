#!/usr/bin/env python3
"""Regression tests for diff-check.py go.mod justification logic.

Incident: push-to-main CI sets PR_BASE to the pre-merge SHA but has no
PR_BODY (only PR events provide one), so merged commit 2d22d07
("fix(deps): update Go toolchain ... (#181)") re-failed diff-check on
main despite its PR body carrying a `Deps:` line. The check now also
accepts a justification from the diff's own commit messages.
"""
import importlib.util
import os
import subprocess
import sys
import unittest

HERE = os.path.dirname(os.path.abspath(__file__))
SPEC = importlib.util.spec_from_file_location("diff_check", os.path.join(HERE, "diff-check.py"))
diff_check = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(diff_check)

GOMOD_DIFF = (
    "diff --git a/go.mod b/go.mod\n"
    "--- a/go.mod\n"
    "+++ b/go.mod\n"
    "@@ -1,1 +1,2 @@\n"
    " module example.com/x\n"
    "+require example.com/y v1.0.0\n"
)


class HasJustificationTest(unittest.TestCase):
    def test_pr_body_deps_line(self):
        self.assertTrue(diff_check.has_justification("Deps: bump x/net for GO-2026-7038\n"))

    def test_pr_body_justification_line(self):
        self.assertTrue(diff_check.has_justification("Justification: needed for the CVE fix\n"))

    def test_empty_is_not_justified(self):
        self.assertFalse(diff_check.has_justification(""))
        self.assertFalse(diff_check.has_justification(None))

    def test_merged_deps_subject(self):
        # The exact regression: squash commit on main, no PR_BODY available.
        self.assertTrue(diff_check.has_justification(
            "fix(deps): update Go toolchain and modules for govulncheck (#181)\n"))

    def test_commit_body_deps_line(self):
        self.assertTrue(diff_check.has_justification(
            "feat(auth): add login\n\nDeps: golang.org/x/oauth2 for token exchange\n"))

    def test_unrelated_commit_is_not_justified(self):
        self.assertFalse(diff_check.has_justification("feat(auth): add login\n"))

    def test_deps_subject_without_reason(self):
        self.assertFalse(diff_check.has_justification("fix(deps):\n"))

    def test_prose_mention_is_not_justified(self):
        self.assertFalse(diff_check.has_justification("update dependencies for auth\n"))


class MainGomodTest(unittest.TestCase):
    def run_stdin(self, pr_body):
        env = dict(os.environ)
        env.pop("PR_BODY", None)
        if pr_body is not None:
            env["PR_BODY"] = pr_body
        return subprocess.run(
            [sys.executable, os.path.join(HERE, "diff-check.py"), "--stdin"],
            input=GOMOD_DIFF, capture_output=True, text=True, env=env,
        )

    def test_gomod_without_justification_fails(self):
        result = self.run_stdin(None)
        self.assertEqual(result.returncode, 1)
        self.assertIn("go.mod", result.stderr)

    def test_gomod_with_pr_body_justification_passes(self):
        result = self.run_stdin("Deps: bump example.com/y for the CVE fix\n")
        self.assertEqual(result.returncode, 0, result.stderr)


if __name__ == "__main__":
    unittest.main(verbosity=2)
