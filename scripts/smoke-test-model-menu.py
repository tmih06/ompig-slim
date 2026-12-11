#!/usr/bin/env python3
"""Exercise model-management PTY flows with a fixture profile and no model calls."""
import argparse
import fcntl
import json
import os
import re
from pathlib import Path
import pty
import select
import struct
import subprocess
import sys
import tempfile
import termios
import time

import settings_fixture


def run(binary, label, wsl_environment):
    """Mount real fullscreen/compact menus and assert durable edits in isolation."""
    with tempfile.TemporaryDirectory(prefix="omp-model-menu-") as directory:
        root = Path(directory)
        agent = root / "agent"
        agent.mkdir()
        settings = agent / "settings.json"
        settings.write_text(json.dumps({
            "quietStartup": True,
            "tuiMode": "regular",
            "modelRoles": {"default": "test-faux/model", "review": "test-faux/model"},
            "cycleOrder": ["default", "review"],
            "modelTags": {"review": {"name": "Reviewer"}},
            "retry": {"fallbackChains": {"review": ["test-faux/model"]}},
        }))
        env = dict(os.environ, PIG_TEST_FAUX="1", PIG_STARTUP_TRACE="1",
                   PI_OFFLINE="1", PI_SKIP_VERSION_CHECK="1", PI_TELEMETRY="0",
                   PIG_HOME=directory, PI_HOME=directory, TERM="xterm-256color")
        for key in ("WSL_DISTRO_NAME", "WSL_INTEROP", "WSLENV"):
            env.pop(key, None)
        if wsl_environment:
            env["WSL_DISTRO_NAME"] = "Ubuntu"
        for key in ("PIG_CODING_AGENT_DIR", "PI_CODING_AGENT_DIR", "OMPIG_SLIM_CODING_AGENT_DIR"):
            env[key] = str(agent)
        master, slave = pty.openpty()
        fcntl.ioctl(slave, termios.TIOCSWINSZ, struct.pack("HHHH", 40, 120, 0, 0))
        process = subprocess.Popen([str(binary), "-ne", "--model", "test-faux/model"],
                                   stdin=slave, stdout=slave, stderr=slave,
                                   cwd=root, env=env, start_new_session=True)
        os.close(slave)
        captured = bytearray()

        def saved_settings():
            """Return the profile's settings, waiting out a save in progress.

            The assertions below run while this process is still editing the
            file, and the runtime publishes a save with one truncating write, so
            an unlocked read can catch it empty or half-written. See
            settings_fixture.settled_settings.
            """
            return settings_fixture.settled_settings(settings)

        def read_until(predicate, label, timeout=15):
            """Pump output until an observable condition, not a guessed render delay."""
            end = time.monotonic() + timeout
            observed = bytearray()
            while time.monotonic() < end:
                if select.select([master], [], [], 0.05)[0]:
                    try:
                        # Exercise readiness checks across fragmented terminal output.
                        data = os.read(master, 256)
                    except OSError:
                        break
                    observed.extend(data)
                    captured.extend(data)
                if predicate(bytes(observed)):
                    return bytes(observed)
                if process.poll() is not None:
                    break
            raise AssertionError(f"{label} did not settle; exit={process.poll()}\n"
                                 f"terminal tail: {bytes(captured[-3000:])!r}")

        def send(data):
            """Write an input packet through the same terminal path as user typing."""
            os.write(master, data)

        try:
            read_until(lambda data: b"interactive-ready" in data, "startup")
            send(b"/hotkeys\r")
            # /hotkeys opens a scrollable board, so page down until the last row
            # shows. The footer's N/total position says when a page has landed.
            shortcuts = visible_text(read_until(
                lambda data: b"Keyboard Shortcuts" in visible_text(data) and board_position(data) > 0,
                "shortcuts board"))
            while b"Paste files on macOS" not in shortcuts:
                shown = board_position(shortcuts)
                send(b"\x1b[6~")  # Page Down
                page = read_until(lambda data: board_position(data) > shown, "next shortcuts page")
                shortcuts += visible_text(page)
            alt = b"Option" if sys.platform == "darwin" else b"Alt"
            for key in (b"Ctrl+-", b"Ctrl+Z", alt + b"+M", alt + b"+Q", b"Ctrl+V", alt + b"+P/Ctrl+L"):
                assert key in shortcuts, f"{label}: missing shared shortcut {key!r}"
            send(b"\x1b")
            read_until(lambda data: b"\x1b[?1049l" in data, "restore main screen after shortcuts")
            send(b"/model\r")
            read_until(lambda data: b"All models" in data and b"Models" in data, "model hub")
            send(b"\x1b[A")
            read_until(lambda data: b"DEFAULT" in data, "Roles view")
            send(b"\x1b[C")
            send(b"c")
            read_until(lambda _: saved_settings().get("cycleOrder") == ["review"],
                       "cycle order persistence")
            saved_roles = saved_settings()["modelRoles"]
            send(b"\x1b")
            read_until(lambda data: b"\x1b[?1049l" in data, "restore main screen")
            send(b"\x1bp")
            read_until(lambda data: b"Switch Model" in data, "compact picker")
            send(b"@review")
            read_until(lambda data: b"@review" in data, "quick-role search")
            send(b"\r")
            # Both fixture roles use the same model, so only the footer's role identifies the selection.
            read_until(lambda data: b"@review model" in visible_text(data), "active @review footer")
            assert saved_settings()["modelRoles"] == saved_roles, "picker changed saved roles"
            send(b"/model\r")
            read_until(lambda data: b"All models" in data, "reopen manager")
            send(b"\x1b[A")
            read_until(lambda data: b"Model roles" in data, "reopen Roles")
            send(b"\x1b[C")
            # The stable built-in chat-role order has twelve rows; compact is
            # the last built-in chat role and review is the first custom chat
            # role, before the kind-role separator.
            send(b"\x1bf")  # Alt+Right selects the chat-only role tab.
            for _ in range(12):
                send(b"\x1b[B")
            send(b"D")
            read_until(lambda data: b"Delete @review (global)" in data, "delete confirmation")
            send(b"\r")  # Cancel is selected by default.
            assert "review" in saved_settings()["modelRoles"], "default confirmation deleted"
            send(b"D")
            read_until(lambda data: b"Delete @review (global)" in data, "second delete confirmation")
            send(b"\x1b[C\r")
            read_until(lambda _: "review" not in saved_settings().get("modelRoles", {}),
                       "delete role persistence")
            deleted = saved_settings()
            assert "review" not in deleted.get("modelTags", {}), "role tag survived"
            assert "review" not in deleted.get("cycleOrder", []), "role cycle survived"
            assert "review" not in deleted.get("retry", {}).get("fallbackChains", {}), "role fallback survived"
            assert deleted["modelRoles"]["default"] == saved_roles["default"], "unrelated role changed"
            print(f"PASS [{label}]: shared /hotkeys, fullscreen hub, Roles, cycle edit, main-screen restore, session-only Alt+P @role picker, confirmed custom-role deletion")
        finally:
            if process.poll() is None:
                process.terminate()
            try:
                process.wait(timeout=5)
            except subprocess.TimeoutExpired:
                process.kill()
                process.wait()
            os.close(master)


def board_position(data):
    """Last scroll position (the N of the footer's N/total) in the output, 0 if none."""
    found = re.findall(rb"(\d+)/\d+ \xc2\xb7 ", visible_text(data))
    return int(found[-1]) if found else 0


def visible_text(data):
    """Return terminal output with escape sequences removed.

    Assertions about what a user sees must strip escapes first: the footer paints
    the role and the model name with separate theme tokens, so words that appear
    side by side on screen are separated by SGR sequences on the wire. The pattern
    is the one scripts/smoke-test-info-widgets.py already uses, so both read the same
    subset of control sequences.
    """
    return re.sub(rb"\x1b\[[0-?]*[ -/]*[@-~]", b"", data)


def main():
    """Resolve a caller-selected binary; tests never modify the real user profile."""
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("binary", type=Path)
    args = parser.parse_args()
    binary = args.binary.resolve()
    run(binary, "host defaults", wsl_environment=False)
    if sys.platform == "linux":
        run(binary, "WSL environment, shared defaults", wsl_environment=True)


if __name__ == "__main__":
    main()
