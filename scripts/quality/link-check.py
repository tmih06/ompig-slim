#!/usr/bin/env python3
"""Resolve internal relative Markdown links across the repository.

Only in-repo links are decidable. External URLs, anchors, mail targets, and
upstream-only placeholders are outside this check; the delete/rename reference
audit in diff-check covers non-Markdown path mentions.
"""
import os
import re
import sys
import urllib.parse

ROOT = os.path.dirname(os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
TEXT_EXTENSIONS = (".md", ".mdx", ".markdown", ".rst", ".txt", ".yaml", ".yml", ".toml")
LINK_RE = re.compile(r"!?\[[^\]]*\]\(([^)\s]+)(?:\s+[\"'][^\"']*[\"'])?\)")
SCHEME_RE = re.compile(r"^[a-zA-Z][a-zA-Z0-9+.-]*:")
SKIP_DIRS = {".git", "bin", "node_modules", ".venv", "__pycache__"}
HISTORICAL_FILES = {"vendor/github.com/MichaelKinsy/PiG/CHANGELOG.md"}


def iter_text_files(root=ROOT):
    for dirpath, dirnames, filenames in os.walk(root):
        dirnames[:] = [name for name in dirnames if name not in SKIP_DIRS]
        for filename in sorted(filenames):
            if not filename.endswith(TEXT_EXTENSIONS):
                continue
            path = os.path.join(dirpath, filename)
            rel = os.path.relpath(path, root)
            if rel.startswith("vendor/") and not rel.startswith("vendor/github.com/MichaelKinsy/PiG/"):
                continue
            if rel in HISTORICAL_FILES:
                continue
            yield path, rel


def outside_fenced_code(text):
    """Return text with fenced code blanked so templates are not read as links."""
    result = []
    in_fence = False
    fence_marker = ""
    for line in text.splitlines(keepends=True):
        stripped = line.lstrip()
        if stripped.startswith(("```", "~~~")):
            marker = stripped[:3]
            if not in_fence:
                in_fence = True
                fence_marker = marker
            elif marker == fence_marker:
                in_fence = False
            result.append("\n" if line.endswith("\n") else "")
            continue
        result.append("\n" if in_fence and line.endswith("\n") else "" if in_fence else line)
    return "".join(result)


def without_inline_code(text):
    """Blank single-backtick spans; their contents are examples, not links."""
    def blank(match):
        return "".join("\n" if char == "\n" else " " for char in match.group(0))

    return re.sub(r"`[^`]*`", blank, text)


def markdown_links(text):
    clean = without_inline_code(outside_fenced_code(text))
    for match in LINK_RE.finditer(clean):
        line = clean.count("\n", 0, match.start()) + 1
        yield line, match.group(1).strip("<>")


def in_repo_destination(destination):
    if not destination or destination.startswith("#"):
        return None
    if destination.startswith(("http:", "https:", "mailto:", "tel:", "vscode:", "file:")) or SCHEME_RE.match(destination):
        return None
    path = urllib.parse.unquote(destination.split("#", 1)[0].split("?", 1)[0])
    return path or None


def check_source(path, source, exists):
    findings = []
    for line, raw_destination in markdown_links(source):
        destination = in_repo_destination(raw_destination)
        if destination is None:
            continue
        if destination.startswith("/"):
            target = destination.lstrip("/")
        else:
            target = os.path.normpath(os.path.join(os.path.dirname(path), destination))
        if target.startswith("../"):
            findings.append(f"{path}:{line}: link escapes the repository: {raw_destination}")
        elif not exists(target):
            findings.append(f"{path}:{line}: internal link does not resolve: {raw_destination}")
    return findings


def check_tree(root=ROOT):
    def exists(rel):
        return os.path.exists(os.path.join(root, rel))

    findings = []
    for path, rel in iter_text_files(root):
        try:
            with open(path, "r", encoding="utf-8") as handle:
                source = handle.read()
        except (OSError, UnicodeDecodeError):
            continue
        findings.extend(check_source(rel, source, exists))
    return findings


def main():
    findings = check_tree()
    if findings:
        print("link-check FAIL:", file=sys.stderr)
        for finding in findings:
            print("  " + finding, file=sys.stderr)
        return 1
    print("link-check OK")
    return 0


if __name__ == "__main__":
    sys.exit(main())
