#!/usr/bin/env python3
"""Verify deliberate double-Escape and double-Ctrl-C interruption through a real PTY."""
import argparse
import fcntl
import http.server
import importlib.util
import json
import os
from pathlib import Path
import pty
import select
import signal
import struct
import subprocess
import sys
import tempfile
import termios
import threading
import time

from benchmark import isolated_env



def sse(*chunks):
    return "".join("data: " + json.dumps(chunk) + "\n\n" for chunk in chunks) + "data: [DONE]\n\n"


class ModelServer(http.server.BaseHTTPRequestHandler):
    def log_message(self, *_):
        pass

    def do_POST(self):
        body = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        wire_messages = json.dumps(body["messages"])
        if "STEER_WHILE_WORKING" in wire_messages:
            delta, finish = {"role": "assistant", "content": "Steered"}, "stop"
        elif body["messages"][-1]["role"] == "tool":
            delta, finish = {"role": "assistant", "content": "Done"}, "stop"
        else:
            if "wait for release" in wire_messages:
                command = ": > .pig-faux-tool-started; until [ -f .pig-faux-tool-release ]; do sleep 0.05; done"
            else:
                command = ": > .pig-faux-tool-started; sleep 45"
            delta = {"role": "assistant", "tool_calls": [{"index": 0, "id": "interrupt-call", "type": "function",
                "function": {"name": "bash", "arguments": json.dumps({"command": command})}}]}
            finish = "tool_calls"
        wire = sse({"id": "interrupt", "choices": [{"index": 0, "delta": delta, "finish_reason": None}]},
                   {"id": "interrupt", "choices": [{"index": 0, "delta": {}, "finish_reason": finish}]})
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.end_headers()
        self.wfile.write(wire.encode())

SPEC = importlib.util.spec_from_file_location(
    "subagent_ui", Path(__file__).with_name("smoke-test-subagent-ui.py"))
UI = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(UI)


def launch(binary, root, port):
    agent = root / "agent"
    agent.mkdir()
    (agent / "models.json").write_text(json.dumps({"providers": {"interrupt-smoke": {
        "api": "openai-completions", "baseUrl": f"http://127.0.0.1:{port}/v1",
        "apiKey": "fixture", "models": [{"id": "interrupt-smoke", "name": "interrupt-smoke",
                                        "contextWindow": 128000, "maxTokens": 1024}]}}}))
    (agent / "settings.json").write_text(json.dumps({"quietStartup": True, "tuiMode": "regular"}))
    env = isolated_env(root, agent)
    env["PIG_TEST_FAUX"] = "1"
    env["PIG_STARTUP_TRACE"] = "1"
    env["TERM"] = "xterm-256color"
    env.pop("NO_COLOR", None)
    master, slave = pty.openpty()
    fcntl.ioctl(slave, termios.TIOCSWINSZ, struct.pack("HHHH", 48, 160, 0, 0))
    process = subprocess.Popen(
        [str(binary), "--offline", "--no-extensions", "--no-session", "--no-context-files", "--no-skills", "--provider", "interrupt-smoke", "--model", "interrupt-smoke"],
        cwd=root, env=env, stdin=slave, stdout=slave, stderr=slave, start_new_session=True)
    os.close(slave)
    return process, master, UI.Screen(48, 160), bytearray()


def pump(process, master, screen, captured, duration):
    end = time.monotonic() + duration
    while time.monotonic() < end:
        if select.select([master], [], [], 0.03)[0]:
            try:
                data = os.read(master, 65536)
            except OSError:
                break
            captured.extend(data)
            screen.feed(data)


def wait_screen(process, master, screen, captured, predicate, label, timeout=8):
    end = time.monotonic() + timeout
    while time.monotonic() < end:
        pump(process, master, screen, captured, 0.05)
        if predicate(screen.text()):
            return
        if process.poll() is not None:
            break
    raise AssertionError(f"{label}; exit={process.poll()}\nscreen:\n{screen.text()}\ntail:{bytes(captured[-2500:])!r}")


def start_work(process, master, screen, captured, root, prompt=b"Run: sleep for a while"):
    wait_screen(process, master, screen, captured, lambda text: "interactive-ready" in captured.decode(errors="ignore"), "startup")
    marker = root / ".pig-faux-tool-started"
    if marker.exists():
        marker.unlink()
    os.write(master, prompt + b"\r")
    end = time.monotonic() + 8
    while time.monotonic() < end and not marker.exists():
        pump(process, master, screen, captured, 0.05)
    if not marker.exists():
        raise AssertionError(f"faux tool did not start\nscreen:\n{screen.text()}")


def wait_exiting(process, master, screen, captured, timeout):
    """Wait for process exit while draining the PTY.

    Shutdown writes terminal-restoration and summary bytes. A wait that does
    not keep reading can leave those writes behind a full PTY buffer, so the
    process is alive only because the harness stopped accepting its output.
    """
    end = time.monotonic() + timeout
    while time.monotonic() < end:
        pump(process, master, screen, captured, 0.05)
        if process.poll() is not None:
            return True
    return process.poll() is not None


def signal_process_group(process, sig):
    try:
        os.killpg(process.pid, sig)
    except ProcessLookupError:
        # The child can exit in the small window between the timeout and the signal.
        pass


def finish(process, master, screen, captured):
    if process.poll() is None:
        try:
            os.write(master, b"\x04")
        except OSError:
            pass
        if not wait_exiting(process, master, screen, captured, 2):
            signal_process_group(process, signal.SIGTERM)
            if not wait_exiting(process, master, screen, captured, 3):
                signal_process_group(process, signal.SIGKILL)
                process.wait(1)
                raise AssertionError(f"TUI did not exit after SIGTERM\nscreen:\n{screen.text()}")


def escape_case(binary, port):
    with tempfile.TemporaryDirectory(prefix="omp-interrupt-esc-") as directory:
        root = Path(directory)
        process, master, screen, captured = launch(binary, root, port)
        try:
            start_work(process, master, screen, captured, root)
            os.write(master, b"\x1b")
            wait_screen(process, master, screen, captured,
                        lambda text: "Press escape again to interrupt" in text,
                        "first Escape guide")
            pump(process, master, screen, captured, 0.65)
            if "Operation aborted" in screen.text() or "Command aborted" in screen.text():
                raise AssertionError("single Escape interrupted the run")
            os.write(master, b"\x1b")
            pump(process, master, screen, captured, 0.12)
            if "Operation aborted" in screen.text() or "Command aborted" in screen.text():
                raise AssertionError("slow second Escape interrupted the run")
            os.write(master, b"\x1b")
            wait_screen(process, master, screen, captured,
                        lambda text: "Operation aborted" in text or "Command aborted" in text,
                        "quick double Escape interruption")
            if process.poll() is not None:
                raise AssertionError(f"double Escape exited the TUI: {process.returncode}")
        finally:
            finish(process, master, screen, captured)
            os.close(master)


def steer_case(binary, port):
    with tempfile.TemporaryDirectory(prefix="omp-steer-key-") as directory:
        root = Path(directory)
        process, master, screen, captured = launch(binary, root, port)
        try:
            start_work(process, master, screen, captured, root, b"Run: wait for release")
            steer_hint = "option+m to steer" if sys.platform == "darwin" else "alt+m to steer"
            wait_screen(process, master, screen, captured,
                        lambda text: steer_hint in text,
                        "working status steering hint")
            draft = b"STEER_WHILE_WORKING"
            os.write(master, draft)
            wait_screen(process, master, screen, captured,
                        lambda text: draft.decode() in text,
                        "steering draft visible")
            os.write(master, b"\x1bm")  # Alt+M
            wait_screen(process, master, screen, captured,
                        lambda text: "Steering: STEER_WHILE_WORKING" in text,
                        "Alt+M queues steering")
            (root / ".pig-faux-tool-release").write_text("")
            wait_screen(process, master, screen, captured,
                        lambda text: "Steered" in text,
                        "steering reaches the next model request")
            if process.poll() is not None:
                raise AssertionError(f"Alt+M exited the TUI: {process.returncode}")
        finally:
            finish(process, master, screen, captured)
            os.close(master)


def ctrl_c_case(binary, port):
    with tempfile.TemporaryDirectory(prefix="omp-interrupt-ctrlc-") as directory:
        root = Path(directory)
        process, master, screen, captured = launch(binary, root, port)
        try:
            start_work(process, master, screen, captured, root)
            draft = b"DRAFT_WHILE_WORKING"
            os.write(master, draft)
            wait_screen(process, master, screen, captured,
                        lambda text: draft.decode() in text,
                        "draft visible")
            os.write(master, b"\x03")
            wait_screen(process, master, screen, captured,
                        lambda text: draft.decode() not in text and "Press ctrl+c again to interrupt" in text,
                        "Ctrl+C clears draft and arms interruption")
            if "Operation aborted" in screen.text() or "Command aborted" in screen.text():
                raise AssertionError("first Ctrl+C interrupted the run")
            os.write(master, b"\x03")
            wait_screen(process, master, screen, captured,
                        lambda text: "Operation aborted" in text or "Command aborted" in text,
                        "quick double Ctrl+C interruption")
            if process.poll() is not None:
                raise AssertionError(f"double Ctrl+C exited the TUI: {process.returncode}")
        finally:
            finish(process, master, screen, captured)
            os.close(master)


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("binary", type=Path)
    args = parser.parse_args()
    binary = args.binary.resolve()
    server = http.server.ThreadingHTTPServer(("127.0.0.1", 0), ModelServer)
    thread = threading.Thread(target=server.serve_forever, daemon=True)
    thread.start()
    try:
        steer_case(binary, server.server_port)
        escape_case(binary, server.server_port)
        ctrl_c_case(binary, server.server_port)
    finally:
        server.shutdown()
        server.server_close()
    print("PASS interrupt-keys: working status shows the Alt+M steering hint; Alt+M steering reaches the model; double Escape and double Ctrl+C interrupt; single presses do not; prompt clear wins; TUI stays alive")


if __name__ == "__main__":
    main()
