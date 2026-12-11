#!/usr/bin/env python3
"""Positive and negative fixtures for link-check.py."""
import importlib.util
import os
import unittest

HERE = os.path.dirname(os.path.abspath(__file__))
SPEC = importlib.util.spec_from_file_location("link_check", os.path.join(HERE, "link-check.py"))
link_check = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(link_check)


def exists_any(_path):
    return True


def exists_none(_path):
    return False


class LinkCheckTest(unittest.TestCase):
    def test_missing_relative_link_fails(self):
        findings = link_check.check_source("docs/guide.md", "[missing](missing-file.md)", exists_none)
        self.assertTrue(any("does not resolve" in finding for finding in findings), findings)

    def test_resolving_relative_link_passes(self):
        self.assertEqual(link_check.check_source("docs/guide.md", "[present](present-file.md)", exists_any), [])

    def test_external_and_anchor_links_pass(self):
        source = "[site](https://example.com/x) [anchor](#local) [mail](mailto:a@example.com)"
        self.assertEqual(link_check.check_source("docs/guide.md", source, exists_none), [])

    def test_markdown_in_fenced_code_is_not_a_link(self):
        source = "```markdown\n![Before](./before.gif)\n```\n"
        self.assertEqual(link_check.check_source("docs/guide.md", source, exists_none), [])

    def test_markdown_in_inline_code_is_not_a_link(self):
        source = "Use `![After](./after.gif)` in the body file.\n"
        self.assertEqual(link_check.check_source("docs/guide.md", source, exists_none), [])

    def test_repo_absolute_link_is_resolved_from_root(self):
        findings = link_check.check_source("docs/deep/guide.md", "[root](/docs/root.md)", exists_none)
        self.assertTrue(any("does not resolve" in finding for finding in findings), findings)


if __name__ == "__main__":
    unittest.main(verbosity=2)
