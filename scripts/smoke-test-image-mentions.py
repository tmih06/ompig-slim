#!/usr/bin/env python3
"""Verify interactive image mentions reach the model and survive a session resume."""
import base64
from contextlib import contextmanager
import fcntl
import http.server
import json
import os
from pathlib import Path
import pty
import queue
import re
import select
import struct
import subprocess
import sys
import tempfile
import termios
import threading
import time
import zlib

from benchmark import isolated_env
from pty_harness import wait_exiting

PROMPT = 'Describe @"sample image.png" with @notes.txt'
ATTACHED = "sample image.png (image attached)"
READ = "notes.txt (1 line)"
REPLY = "IMAGE-MENTION-REPLY"


def png_chunk(kind, body):
    return struct.pack(">I", len(body)) + kind + body + struct.pack(">I", zlib.crc32(kind + body))


IMAGE = (b"\x89PNG\r\n\x1a\n" + png_chunk(b"IHDR", struct.pack(">IIBBBBB", 1, 1, 8, 2, 0, 0, 0))
         + png_chunk(b"IDAT", zlib.compress(b"\0\x00\x80\xff")) + png_chunk(b"IEND", b""))


class Model(http.server.BaseHTTPRequestHandler):
    def log_message(self, *_):
        pass

    def do_POST(self):
        self.server.requests.put(json.loads(self.rfile.read(int(self.headers["Content-Length"]))))
        chunks = [{"choices": [{"index": 0, "delta": {"role": "assistant", "content": REPLY}}]},
                  {"choices": [{"index": 0, "delta": {}, "finish_reason": "stop"}]}]
        body = ("".join("data: " + json.dumps(c) + "\n\n" for c in chunks) + "data: [DONE]\n\n").encode()
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)


@contextmanager
def terminal(binary, cwd, env, *session_flags, model="chat"):
    master, slave = pty.openpty()
    fcntl.ioctl(slave, termios.TIOCSWINSZ, struct.pack("HHHH", 40, 120, 0, 0))
    try:
        process = subprocess.Popen(
            [str(binary), "--offline", "--no-extensions", "--no-context-files", "--no-skills",
             "--model", f"image-fixture/{model}", *session_flags], cwd=cwd, env=env,
            stdin=slave, stdout=slave, stderr=slave, start_new_session=True)
    finally:
        os.close(slave)
    captured = bytearray()

    def pump():
        if not select.select([master], [], [], 0.05)[0]:
            return
        try:
            data = os.read(master, 65536)
        except OSError:
            return
        for _ in range((captured[-2:] + data).count(b"\x1b[c")):
            os.write(master, b"\x1b[?1;2c")
        captured.extend(data)

    def wait_for(*markers):
        deadline = time.monotonic() + 20
        while time.monotonic() < deadline:
            visible = re.sub(rb"\x1b\[[0-?]*[ -/]*[@-~]", b"", captured).decode(errors="replace")
            if all(marker in visible for marker in markers):
                return visible
            if process.poll() is not None:
                break
            pump()
        raise AssertionError(f"missing {markers}; exit={process.poll()}; terminal tail={visible[-3000:]!r}")

    try:
        wait_for("interactive-ready")
        yield lambda text: os.write(master, text.encode()), wait_for
    finally:
        if process.poll() is None:
            process.terminate()
            deadline = time.monotonic() + 5
            while process.poll() is None and time.monotonic() < deadline:
                pump()
            if process.poll() is None:
                process.kill()
                wait_exiting(process, master, 5, captured)
        os.close(master)


def run(binary, root, server):
    agent = root / "agent"
    agent.mkdir()
    sessions = root / "sessions"
    sessions.mkdir()
    image = root / "sample image.png"
    image.write_bytes(IMAGE)
    (root / "notes.txt").write_text("the text mention reached the model")
    (agent / "models.json").write_text(json.dumps({"providers": {"image-fixture": {
        "api": "openai-completions", "baseUrl": f"http://127.0.0.1:{server.server_port}/v1",
        "apiKey": "fixture", "models": [{"id": "chat", "input": ["text", "image"]},
                                         {"id": "text", "input": ["text"]}]}}}))
    (agent / "settings.json").write_text(json.dumps({"quietStartup": True, "tuiMode": "regular"}))
    env = isolated_env(root, agent)
    env.update(TERM="xterm-256color", PIG_STARTUP_TRACE="1")
    with terminal(binary, root, env, "--session-dir", str(sessions)) as (send, wait_for):
        send(PROMPT + "\r")
        wait_for(REPLY)
        messages = server.requests.get_nowait()["messages"]
        payload = base64.b64encode(IMAGE).decode()
        prompt, = (message for message in messages if message["role"] == "user"
                   and isinstance(message["content"], list)
                   and any(PROMPT in part.get("text", "") for part in message["content"]))
        parts = prompt["content"]
        images = [part["image_url"]["url"] for part in parts if part["type"] == "image_url"]
        assert images == ["data:image/png;base64," + payload], "expected one image block in the user prompt"
        wire = json.dumps(messages)
        assert "the text mention reached the model" in wire
        assert wire.count(payload) == 1, "image data appeared outside the image block"
        visible = wait_for(ATTACHED, READ)
        assert visible.index(ATTACHED) < visible.index(READ), "mention rows out of order"

    session, = sessions.rglob("*.jsonl")
    entries = [json.loads(line) for line in session.read_text().splitlines()]
    rows, = (entry for entry in entries if entry.get("customType") == "file-mentions")
    assert payload not in json.dumps(rows), "image data was duplicated into the mention entry"
    user, = (entry["message"] for entry in entries if entry.get("message", {}).get("role") == "user")
    assert [part["data"] for part in user["content"] if part["type"] == "image"] == [payload]
    image.unlink()
    with terminal(binary, root, env, "--session", str(session)) as (_, wait_for):
        wait_for(ATTACHED, READ, REPLY)
    assert server.requests.empty(), "resume should rebuild the card without making a request"

    image.write_bytes(IMAGE)
    with terminal(binary, root, env, "--no-session", model="text") as (send, wait_for):
        send(PROMPT + "\r")
        visible = wait_for(REPLY, "sample image.png (skipped: image processing)")
        assert ATTACHED not in visible
        wire = json.dumps(server.requests.get_nowait()["messages"])
        assert "model does not support images" in wire
        assert payload not in wire


def main():
    binary = Path(sys.argv[1]).resolve()
    with http.server.ThreadingHTTPServer(("127.0.0.1", 0), Model) as server:
        server.requests = queue.Queue()
        worker = threading.Thread(target=server.serve_forever, daemon=True)
        worker.start()
        try:
            with tempfile.TemporaryDirectory(prefix="ompig-image-mentions-") as directory:
                run(binary, Path(directory), server)
        finally:
            server.shutdown()
            worker.join()
    print("PASS: typing a quoted @image sends one image block, keeps text mentions, and restores the card after resume")


if __name__ == "__main__":
    main()
