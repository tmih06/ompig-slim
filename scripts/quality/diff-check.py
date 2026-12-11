#!/usr/bin/env python3
"""Diff-level quality checks for a pull request or local working tree.

Runs on the diff between the merge-base with a base ref and the working tree
(covering committed PR changes plus staged, unstaged, and untracked files) and
fails (exit 1) when the diff:

  * adds ``//nolint``, ``//nosemgrep``, ``//lint:ignore``, ``t.Skip(``, or
    ``//go:build ignore``
  * removes test assertions without adding new test assertions, or deletes a
    test file without a replacement in the same package
  * modifies disposable ``vendor/`` files outside ``vendor/modules.txt`` and
    maintained ``vendor/github.com/MichaelKinsy/PiG/``
  * changes ``go.mod`` without a justification line in the PR description
    or in a commit message included in the diff (the fallback covers
    push-to-main gate runs, where no PR body exists for merged commits)
  * commits recording media (``.gif``/``.mp4``/``.webm``/``.mov``)
  * deletes or renames a path while stale references to it remain in the
    repository's text files

Emit one ``file:line`` finding per violation so the agent can fix it.

Environment:
  PR_BODY                 pull-request description text (for go.mod justification)

Usage:
  bash:  scripts/quality/diff-check.py --base origin/main
  stdin: git diff origin/main...HEAD | scripts/quality/diff-check.py --stdin
"""
import os
import re
import subprocess
import sys

REPO = os.path.dirname(os.path.dirname(os.path.dirname(os.path.abspath(__file__))))

ADDED_PATTERNS = [
    (re.compile(r"//\s*nolint\b"), "//nolint requires a human-approved reason"),
    (re.compile(r"//\s*nosemgrep\b"), "//nosemgrep suppresses slop rules; fix the code instead"),
    (re.compile(r"//\s*lint:ignore\b"), "//lint:ignore suppresses staticcheck; fix the code instead"),
    (re.compile(r"\bt\.Skip(?:f|Now)?\s*\("), "new t.Skip — cover the case or fix the test instead"),
    (re.compile(r"//go:build\s+ignore"), "//go:build ignore hides code from the gate"),
]

# Lines that, when removed from a test, usually mean an assertion was deleted.
TEST_ASSERT_RE = re.compile(
    r"\b("
    r"t\.Error|t\.Fatal|t\.Fail|t\.Errorf|t\.Fatalf|"
    r"assert\.|require\.|"
    r"expect"
    r")"
)
TEST_FILE_RE = re.compile(r"_test\.go$")

JUSTIFICATION_RE = re.compile(r"(?im)^\s*(deps?|dependenc(?:y|ies)|justif(?:ication)?)[:\-]")
# A conventional-commit subject declaring a deps change ("fix(deps): bump
# x/net") is the same declaration in commit metadata.
DEPS_SUBJECT_RE = re.compile(r"(?im)^(?:[a-z][a-z-]*\([^)]*\bdeps\b[^)]*\)|deps?)\s*:\s*\S")
RECORDING_MEDIA_EXTENSIONS = (".gif", ".mp4", ".webm", ".mov")
HISTORICAL_REFERENCE_FILES = {"vendor/github.com/MichaelKinsy/PiG/CHANGELOG.md"}


def has_justification(text):
    return bool(text and (JUSTIFICATION_RE.search(text) or DEPS_SUBJECT_RE.search(text)))


def commit_messages(base_ref):
    """Messages of commits in base_ref..HEAD (fallback justification source)."""
    if base_ref == "HEAD":
        return ""
    out = subprocess.run(
        ["git", "-C", REPO, "log", "--format=%B", f"{base_ref}..HEAD"],
        capture_output=True, text=True,
    )
    return out.stdout if out.returncode == 0 else ""


def resolve_merge_base(base):
    if base == "HEAD":
        return "HEAD"
    mb = subprocess.run(
        ["git", "-C", REPO, "merge-base", base, "HEAD"],
        capture_output=True, text=True,
    )
    if mb.returncode == 0 and mb.stdout.strip():
        return mb.stdout.strip()
    return base


def git_diff(base):
    """Diff from merge-base to working tree (committed + staged + unstaged + untracked)."""
    ref = resolve_merge_base(base)
    out = subprocess.run(
        ["git", "-C", REPO, "diff", "--unified=0", ref],
        capture_output=True, text=True, check=True,
    ).stdout

    untracked = subprocess.run(
        ["git", "-C", REPO, "ls-files", "--others", "--exclude-standard"],
        capture_output=True, text=True, check=True,
    ).stdout.splitlines()
    chunks = [out]
    for rel in untracked:
        full = os.path.join(REPO, rel)
        if not os.path.isfile(full):
            continue
        try:
            with open(full, "r", encoding="utf-8", errors="replace") as fh:
                lines = fh.read().splitlines()
        except OSError:
            continue
        chunks.append(f"diff --git a/{rel} b/{rel}")
        chunks.append("--- /dev/null")
        chunks.append(f"+++ b/{rel}")
        chunks.append(f"@@ -0,0 +1,{len(lines)} @@")
        for line in lines:
            chunks.append("+" + line)
    return "\n".join(chunks)


def parse_diff(diff_text):
    """Yield (file, kind, lineno, text) for diff lines and file-level events."""
    current = None
    old_file = None
    header_old = None
    header_new = None
    rename_from = None
    file_event_emitted = False
    new_line = 0
    for raw in diff_text.splitlines():
        if raw.startswith("diff --git "):
            current = None
            old_file = None
            rename_from = None
            file_event_emitted = False
            match = re.match(r"diff --git a/(.*?) b/(.*)$", raw)
            if match:
                header_old, header_new = match.groups()
        elif raw.startswith("new file mode") and header_new is not None:
            yield header_new, "file_add", None, ""
            file_event_emitted = True
        elif raw.startswith("deleted file mode") and header_old is not None:
            yield header_old, "file_del", None, ""
            file_event_emitted = True
        elif raw.startswith("rename from "):
            rename_from = raw[len("rename from "):]
        elif raw.startswith("rename to ") and rename_from:
            yield rename_from, "file_rename", None, raw[len("rename to "):]
            rename_from = None
            file_event_emitted = True
        elif raw.startswith("--- a/"):
            old_file = raw[6:]
        elif raw.startswith("--- /dev/null"):
            old_file = None
        elif raw.startswith("+++ /dev/null"):
            if old_file is not None and not file_event_emitted:
                yield old_file, "file_del", None, ""
                file_event_emitted = True
            current = old_file
        elif raw.startswith("+++ b/"):
            current = raw[6:]
            if old_file is None and not file_event_emitted:
                yield current, "file_add", None, ""
                file_event_emitted = True
        elif raw.startswith("@@"):
            m = re.search(r"\+(\d+)", raw)
            new_line = int(m.group(1)) if m else 0
        elif current is not None:
            if raw.startswith("+") and not raw.startswith("+++"):
                yield current, "add", new_line, raw[1:]
                new_line += 1
            elif raw.startswith("-") and not raw.startswith("---"):
                yield current, "del", None, raw[1:]
            elif not raw.startswith("\\"):
                new_line += 1


def is_disposable_vendor(path):
    if not path.startswith("vendor/"):
        return False
    if path == "vendor/modules.txt":
        return False
    if path.startswith("vendor/github.com/MichaelKinsy/PiG/"):
        return False
    return True


def is_recording_media(path):
    return path.lower().endswith(RECORDING_MEDIA_EXTENSIONS)


def text_lines(path):
    try:
        with open(path, "r", encoding="utf-8", errors="replace") as handle:
            return handle.read().splitlines()
    except (OSError, UnicodeError):
        return []


def probable_text_file(path):
    extensions = (
        ".c", ".cc", ".css", ".csv", ".go", ".h", ".html", ".js", ".json",
        ".jsx", ".md", ".mdx", ".markdown", ".mod", ".ps1", ".py", ".rst",
        ".sh", ".sum", ".tape", ".toml", ".ts", ".tsx", ".txt", ".xml",
        ".yaml", ".yml",
    )
    base = os.path.basename(path)
    return "." not in base or base.lower().endswith(extensions)


def stale_path_references(old_path):
    """Find text references to a deleted or renamed path in the working tree."""
    references = []
    grep = subprocess.run(
        ["git", "-C", REPO, "grep", "-F", "-n", "--full-name", "--", old_path],
        capture_output=True, text=True,
    )
    if grep.returncode not in (0, 1):
        raise RuntimeError(f"git grep failed for {old_path}: {grep.stderr.strip()}")
    for line in grep.stdout.splitlines():
        parts = line.split(":", 2)
        if len(parts) != 3:
            continue
        rel, lineno, _content = parts
        if rel not in HISTORICAL_REFERENCE_FILES:
            references.append(f"{rel}:{lineno}: stale reference to {old_path}")

    untracked = subprocess.run(
        ["git", "-C", REPO, "ls-files", "--others", "--exclude-standard"],
        capture_output=True, text=True, check=True,
    ).stdout.splitlines()
    for rel in sorted(untracked):
        if rel in HISTORICAL_REFERENCE_FILES or is_recording_media(rel) or not probable_text_file(rel):
            continue
        full = os.path.join(REPO, rel)
        if not os.path.isfile(full):
            continue
        for lineno, line in enumerate(text_lines(full), 1):
            if old_path in line:
                references.append(f"{rel}:{lineno}: stale reference to {old_path}")
    return references


def main():
    args = sys.argv[1:]
    if "--stdin" in args:
        diff_text = sys.stdin.read()
    else:
        base = "HEAD"
        if "--base" in args:
            base = args[args.index("--base") + 1]
        elif "PR_BASE" in os.environ:
            base = os.environ["PR_BASE"]
        diff_text = git_diff(base)

    body = os.environ.get("PR_BODY", "")

    findings = []
    touched = set()
    deleted_tests = set()
    added_test_files = set()
    added_asserts = []
    removed_asserts = []
    added_lines = removed_lines = 0
    touched_disposable_vendor = set()
    touched_gomod = False
    removed_paths = []

    for path, kind, lineno, text in parse_diff(diff_text):
        touched.add(path)
        if kind in ("file_del", "file_rename"):
            if kind == "file_del" and TEST_FILE_RE.search(path):
                deleted_tests.add(path)
            removed_paths.append(path)
            continue
        if kind == "file_add":
            if is_recording_media(path):
                findings.append(
                    f"{path}: recording media must not be committed; attach it to the PR instead"
                )
            if TEST_FILE_RE.search(path):
                added_test_files.add(path)
            continue

        if kind == "add":
            added_lines += 1
        else:
            removed_lines += 1

        if is_disposable_vendor(path):
            touched_disposable_vendor.add(path)
        if path == "go.mod":
            touched_gomod = True
        if TEST_FILE_RE.search(path):
            if kind == "add":
                added_test_files.add(path)
                if TEST_ASSERT_RE.search(text):
                    added_asserts.append((path, text))
            elif TEST_ASSERT_RE.search(text):
                removed_asserts.append((path, text))

        if kind == "add" and path.endswith(".go"):
            for rx, hint in ADDED_PATTERNS:
                if rx.search(text):
                    findings.append(f"{path}:{lineno}: {rx.pattern} -> {hint}")

    # Deleted test files are only OK if a same-package test file has additions.
    for path in sorted(deleted_tests):
        pkg_dir = os.path.dirname(path)
        if not any(os.path.dirname(t) == pkg_dir and t not in deleted_tests for t in added_test_files):
            findings.append(
                f"{path}: test file deleted without a replacement in the same package"
            )

    if removed_asserts and not added_asserts:
        findings.append(
            f"tests: {len(removed_asserts)} assertion line(s) removed and no "
            "new test assertions added — this can silently weaken coverage"
        )

    for p in sorted(touched_disposable_vendor):
        findings.append(
            f"{p}: disposable vendor file modified; only vendor/modules.txt and "
            "vendor/github.com/MichaelKinsy/PiG/ are maintained in git"
        )

    # Push-to-main runs have no PR body (PR_BODY is only set for PR events);
    # the merged commits' own messages are the reviewed metadata available.
    justified = has_justification(body)
    if touched_gomod and not justified and "--stdin" not in args:
        justified = has_justification(commit_messages(resolve_merge_base(base)))
    if touched_gomod and not justified:
        findings.append(
            "go.mod: changed without a justification line in the PR "
            "description (add `Deps: <reason>` or `Justification: <reason>`)"
        )

    for removed in sorted(set(removed_paths)):
        findings.extend(stale_path_references(removed))

    if findings:
        print("diff-check FAIL:", file=sys.stderr)
        for f in findings:
            print("  " + f, file=sys.stderr)
        return 1
    print(f"diff-check OK: {added_lines}+/{removed_lines}- across {len(touched)} file(s)")
    return 0


if __name__ == "__main__":
    sys.exit(main())
