#!/usr/bin/env python3
"""OpenAI-compatible deterministic fixture for adapter smoke tests.

The first request without a tool result emits one bash tool call whose command is
read from /tmp/arena-fixture-command.txt. After that tool result appears in the
conversation, the fixture emits a final stop response. This fixture proves the
adapter's transport, tool execution, log capture, and verifier path; it is not a
model and must never be used for a measured benchmark run.
"""

import http.server
import json
import os
import pathlib

PORT = int(os.environ.get("ARENA_FIXTURE_PORT", "18081"))
COMMAND_PATH = pathlib.Path("/tmp/arena-fixture-command.txt")


class Handler(http.server.BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"
    sent_action = False

    def log_message(self, *_):
        pass

    def do_POST(self):
        try:
            body = json.loads(self.rfile.read(int(self.headers.get("Content-Length", "0"))))
        except (ValueError, KeyError):
            self.send_error(400)
            return
        if not self.path.endswith("/chat/completions"):
            self.send_error(404)
            return
        saw_tool_result = any(message.get("role") == "tool" for message in body.get("messages", []))
        if not saw_tool_result and not type(self).sent_action:
            command = COMMAND_PATH.read_text()
            delta = {
                "role": "assistant",
                "tool_calls": [{
                    "index": 0,
                    "id": "call_smoke_fixture",
                    "type": "function",
                    "function": {"name": "bash", "arguments": json.dumps({"command": command})},
                }],
            }
            finish_reason = "tool_calls"
            type(self).sent_action = True
        else:
            delta = {"role": "assistant", "content": "done"}
            finish_reason = "stop"
        chunks = [
            {
                "id": "arena-adapter-fixture",
                "object": "chat.completion.chunk",
                "created": 0,
                "model": "fixture",
                "choices": [{"index": 0, "delta": delta, "finish_reason": None}],
            },
            {
                "id": "arena-adapter-fixture",
                "choices": [{"index": 0, "delta": {}, "finish_reason": finish_reason}],
                "usage": {"prompt_tokens": 10, "completion_tokens": 4},
            },
        ]
        wire = "".join("data: " + json.dumps(chunk) + "\n\n" for chunk in chunks) + "data: [DONE]\n\n"
        payload = wire.encode()
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.send_header("Content-Length", str(len(payload)))
        self.end_headers()
        self.wfile.write(payload)


class Server(http.server.ThreadingHTTPServer):
    daemon_threads = True
    allow_reuse_address = True


if __name__ == "__main__":
    server = Server(("127.0.0.1", PORT), Handler)
    server.serve_forever()
