#!/usr/bin/env python3
"""Prove single-account /logout and cancellation through the compiled TUI."""
import argparse
import base64
import fcntl
import http.server
import json
import os
from pathlib import Path
import pty
import select
import signal
import sqlite3
import struct
import subprocess
import tempfile
import termios
import threading
import time


def isolated_agent_env(root, agent, extra_env=None):
    """Build an isolated environment targeting root/agent without caller overrides."""
    env = dict(os.environ, PIG_TEST_FAUX="1", PIG_STARTUP_TRACE="1",
               PI_OFFLINE="1", PI_SKIP_VERSION_CHECK="1", PI_TELEMETRY="0",
               PIG_HOME=str(root), PI_HOME=str(root), TERM="xterm-256color")
    for key in ("PIG_CODING_AGENT_DIR", "PI_CODING_AGENT_DIR", "OMPIG_SLIM_CODING_AGENT_DIR"):
        env[key] = str(agent)
    # A caller's remote connection must never redirect an isolated fixture.
    for key in ("OMPIG_BROKER_URL", "OMPIG_BROKER_TOKEN", "OMPIG_BROKER_TOKEN_FILE"):
        env.pop(key, None)
    if extra_env:
        env.update(extra_env)
    return env


def run_pty_session(binary, root, agent, drive, extra_env=None, quit_on_done=True):
    """Run ompig-slim in an isolated PTY and drain output through exit."""
    env = isolated_agent_env(root, agent, extra_env)
    master, slave = pty.openpty()
    fcntl.ioctl(slave, termios.TIOCSWINSZ, struct.pack("HHHH", 40, 120, 0, 0))
    process = subprocess.Popen([str(binary), "-ne", "--model", "test-faux/model"],
                               stdin=slave, stdout=slave, stderr=slave,
                               cwd=root, env=env, start_new_session=True)
    os.close(slave)
    captured = bytearray()

    def drain(duration=0.05):
        end = time.monotonic() + duration
        while time.monotonic() < end:
            if select.select([master], [], [], 0.03)[0]:
                try:
                    captured.extend(os.read(master, 262144))
                except OSError:
                    break

    def wait_for(text):
        """Wait for new rendered output, failing with the terminal tail."""
        observed = bytearray()
        deadline = time.monotonic() + 20
        while time.monotonic() < deadline:
            if select.select([master], [], [], 0.05)[0]:
                try:
                    data = os.read(master, 262144)
                except OSError:
                    break
                captured.extend(data)
                observed.extend(data)
            if text in observed:
                return
            if process.poll() is not None:
                break
        raise AssertionError(f"missing {text!r}; exit={process.poll()}; tail={captured[-3000:]!r}")

    def wait_captured(text):
        """Wait until the accumulated output holds text, wherever it arrived.

        wait_for only matches output read after its own call, and the TUI
        may paint one screen across several PTY writes. Content of the same
        frame can therefore precede or follow the bytes wait_for matched on,
        so neither a fresh wait_for nor a point-in-time membership test can
        observe it reliably; the monotonic capture can.
        """
        deadline = time.monotonic() + 20
        while text not in captured and time.monotonic() < deadline:
            if select.select([master], [], [], 0.05)[0]:
                try:
                    captured.extend(os.read(master, 262144))
                except OSError:
                    break
        if text not in captured:
            raise AssertionError(f"missing {text!r}; exit={process.poll()}; tail={captured[-3000:]!r}")

    def wait_exiting(timeout=5):
        deadline = time.monotonic() + timeout
        while time.monotonic() < deadline:
            drain(0.05)
            if process.poll() is not None:
                return True
        return process.poll() is not None

    try:
        wait_for(b"interactive-ready")
        drive(master, captured, wait_for, wait_captured)
        if quit_on_done:
            os.write(master, b"/quit\r")
            if not wait_exiting(timeout=10):
                os.killpg(process.pid, signal.SIGTERM)
                if not wait_exiting(timeout=5):
                    os.killpg(process.pid, signal.SIGKILL)
                    process.wait(timeout=2)
            assert process.returncode == 0, f"unexpected exit {process.returncode}; tail={captured[-3000:]!r}"
        else:
            if process.poll() is None:
                process.terminate()
            if not wait_exiting(timeout=5):
                process.kill()
                process.wait(timeout=2)
    finally:
        if process.poll() is None:
            try:
                os.killpg(process.pid, signal.SIGKILL)
            except ProcessLookupError:
                pass
            process.wait()
        os.close(master)


def run(binary):
    """Use fixture accounts in an isolated profile; never contact a provider."""
    with tempfile.TemporaryDirectory(prefix="omp-logout-") as directory:
        root = Path(directory)
        agent = root / "agent"
        agent.mkdir()
        (agent / "settings.json").write_text(json.dumps({
            "quietStartup": True, "tuiMode": "regular",
            "modelRoles": {"default": "test-faux/model"},
        }))
        database = agent / "agent.db"
        with sqlite3.connect(database) as db:
            db.execute("""CREATE TABLE auth_credentials (
                id INTEGER PRIMARY KEY AUTOINCREMENT, provider TEXT NOT NULL,
                credential_type TEXT NOT NULL, data TEXT NOT NULL,
                disabled_cause TEXT, identity_key TEXT,
                created_at INTEGER NOT NULL DEFAULT 0,
                updated_at INTEGER NOT NULL DEFAULT 0)""")
            for provider, key in (("openai", None), ("openai", "remove-me"),
                                  ("openai", "keep-me"), ("anthropic", "other")):
                db.execute("""INSERT INTO auth_credentials
                    (provider, credential_type, data, identity_key)
                    VALUES (?, 'api_key', ?, ?)""",
                           (provider, json.dumps({"key": "fixture-secret"}), key))

        def accounts():
            """Read the observable durable enabled identities after an interaction."""
            with sqlite3.connect(database) as db:
                return db.execute("""SELECT provider, identity_key FROM auth_credentials
                    WHERE disabled_cause IS NULL ORDER BY id""").fetchall()

        def drive(master, captured, wait_for, wait_captured):
            def open_accounts():
                """Drive the real provider picker into the account picker."""
                os.write(master, b"/logout\r")
                wait_for(b"Select provider to logout:")
                os.write(master, b"openai\r")
                wait_for(b"Select account to log out of")

            original = accounts()
            open_accounts()
            os.write(master, b"\x1b")
            # Wait for Escape decoding and the restored editor before typing:
            # sending immediately would encode Alt+/ rather than a new command.
            wait_for(b"Widgets")
            open_accounts()
            assert accounts() == original, "cancelling removed credentials"
            os.write(master, b"\x1b[B\r")  # Choose the non-active named account.
            wait_for(b"Removed one stored account")
            assert accounts() == [("openai", None), ("openai", "keep-me"),
                                  ("anthropic", "other")], "logout changed siblings"
            open_accounts()
            os.write(master, b"\r")  # The NULL identity is active and listed first.
            wait_for(b"Removed one stored account")
            assert accounts() == [("openai", "keep-me"), ("anthropic", "other")], \
                "identity-less logout removed a sibling"
            profile = {"https://api.openai.com/profile": {"email": "Correct@Example.invalid"}}
            payload = base64.urlsafe_b64encode(json.dumps(profile).encode()).decode().rstrip("=")
            with sqlite3.connect(database) as db:
                for key in ("codex-a", "codex-b"):
                    db.execute("""INSERT INTO auth_credentials
                        (provider, credential_type, data, identity_key)
                        VALUES ('codex-json', 'oauth', ?, ?)""",
                               (json.dumps({"access": f"e30.{payload}.fixture", "accountId": key,
                                            "email": "stale@example.invalid"}), key))
            os.write(master, b"/logout\r")
            wait_for(b"Select provider to logout:")
            os.write(master, b"Codex JSON\r")
            wait_for(b"Select account to log out of")
            # Rows of the picker frame can land in the same PTY read as its
            # title or in a later one; wait against everything captured so far.
            wait_captured(b"correct@example.invalid")
            assert b"stale@example.invalid" not in captured, "Codex picker displayed stale imported email"
            assert b"fixture-secret" not in captured, "picker leaked an API key"
            assert f"e30.{payload}.fixture".encode() not in captured, "picker leaked an access token"
            print("PASS: account picker, Escape cancellation, named/NULL logout, sibling preservation, Codex token email, no secret display")

        run_pty_session(binary, root, agent, drive, quit_on_done=False)


def run_broker_logout(binary):
    """Prove /logout broker disconnect, env-only exclusion, cancellation, and restart."""
    settings_bytes = json.dumps({
        "quietStartup": True, "tuiMode": "regular",
        "modelRoles": {"default": "test-faux/model"},
    }).encode()
    broker_secret = "smoke-broker-secret-xyz"
    requests_log = []
    mutations_log = []
    lock = threading.Lock()

    class BrokerHandler(http.server.BaseHTTPRequestHandler):
        def log_message(self, *_):
            pass

        def _authorized(self):
            return self.headers.get("Authorization") == f"Bearer {broker_secret}"

        def _send_json(self, code, payload):
            raw = json.dumps(payload).encode()
            self.send_response(code)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(raw)))
            self.end_headers()
            self.wfile.write(raw)

        def do_GET(self):
            if not self._authorized():
                self.send_error(401)
                return
            with lock:
                requests_log.append(("GET", self.path))
            if self.path == "/v1/items/settings.json":
                self._send_json(200, {
                    "revision": "rev-1",
                    "data": base64.b64encode(settings_bytes).decode(),
                })
            elif self.path.startswith("/v1/items/"):
                self._send_json(200, {"revision": ""})
            elif self.path == "/v1/themes":
                self._send_json(200, [])
            elif self.path == "/v1/snapshot":
                self._send_json(200, [{
                    "info": {
                        "providerId": "mistral", "type": "api_key",
                        "active": True, "label": "hosted-only",
                    },
                    "credential": {"type": "api_key", "key": "hosted-secret-xyz"},
                }])
            elif self.path == "/v1/accounts":
                self._send_json(200, [{
                    "providerId": "mistral", "type": "api_key",
                    "active": True, "label": "hosted-only",
                }])
            elif self.path == "/v1/account-count":
                self._send_json(200, 1)
            elif self.path.startswith("/v1/provider"):
                self._send_json(200, "mistral" in self.path)
            else:
                self.send_error(404)

        def do_PUT(self):
            if not self._authorized():
                self.send_error(401)
                return
            length = int(self.headers.get("Content-Length", "0"))
            _ = self.rfile.read(length)
            with lock:
                requests_log.append(("PUT", self.path))
            self._send_json(200, {})

        def do_POST(self):
            if not self._authorized():
                self.send_error(401)
                return
            length = int(self.headers.get("Content-Length", "0"))
            body = self.rfile.read(length).decode(errors="replace")
            with lock:
                requests_log.append(("POST", self.path))
                mutations_log.append(("POST", self.path, body))
            self._send_json(200, True)

    server = http.server.ThreadingHTTPServer(("127.0.0.1", 0), BrokerHandler)
    thread = threading.Thread(target=server.serve_forever, daemon=True)
    thread.start()
    broker_url = f"http://127.0.0.1:{server.server_port}"

    try:
        with tempfile.TemporaryDirectory(prefix="omp-broker-logout-") as directory:
            root = Path(directory)
            agent = root / "agent"
            agent.mkdir()
            (agent / "settings.json").write_bytes(settings_bytes)
            database = agent / "agent.db"
            with sqlite3.connect(database) as db:
                db.execute("""CREATE TABLE auth_credentials (
                    id INTEGER PRIMARY KEY AUTOINCREMENT, provider TEXT NOT NULL,
                    credential_type TEXT NOT NULL, data TEXT NOT NULL,
                    disabled_cause TEXT, identity_key TEXT,
                    created_at INTEGER NOT NULL DEFAULT 0,
                    updated_at INTEGER NOT NULL DEFAULT 0)""")
                db.execute("""INSERT INTO auth_credentials
                    (provider, credential_type, data, identity_key)
                    VALUES ('openai', 'api_key', ?, 'local-only')""",
                           (json.dumps({"key": "local-fixture-secret"}),))

            # 1. Env-only connection must not appear in /logout.
            def check_env_only(master, captured, wait_for, wait_captured):
                os.write(master, b"/logout\r")
                wait_for(b"Select provider to logout:")
                wait_captured(b"Mistral")
                assert b"Remote ompig-slim broker" not in captured, \
                    "env-only broker connection appeared in /logout"
                os.write(master, b"\x1b")
                wait_for(b"Widgets")

            run_pty_session(binary, root, agent, check_env_only, extra_env={
                "OMPIG_BROKER_URL": broker_url,
                "OMPIG_BROKER_TOKEN": broker_secret,
            })

            # 2. Saved connection appears as [profile sync], supports Esc cancel,
            # disconnects cleanly without printing secret or touching hosted state.
            subprocess.run(
                [str(binary), "broker", "setup", "--url", broker_url, "--token-stdin", "--verify"],
                input=broker_secret.encode(),
                env=isolated_agent_env(root, agent),
                cwd=root,
                check=True,
                stdout=subprocess.DEVNULL,
            )
            conn_file = agent / "remote-broker.json"
            assert conn_file.exists(), "broker setup did not write remote-broker.json"

            def check_saved_disconnect(master, captured, wait_for, wait_captured):
                os.write(master, b"/logout\r")
                wait_for(b"Select provider to logout:")
                wait_captured(b"Remote ompig-slim broker")
                wait_captured(b"[profile sync]")
                os.write(master, b"\x1b")
                wait_for(b"Widgets")
                assert conn_file.exists(), "cancelling /logout deleted remote-broker.json"

                os.write(master, b"/logout\r")
                wait_for(b"Select provider to logout:")
                os.write(master, b"Remote ompig-slim broker\r")
                wait_for(b"Disconnected Remote ompig-slim broker")
                wait_captured(b"credential-store discovery")
                assert not conn_file.exists(), "disconnect did not delete remote-broker.json"
                assert broker_secret.encode() not in captured, "disconnect leaked broker secret"
                assert (agent / "settings.json").exists(), "disconnect deleted synchronized settings"

            run_pty_session(binary, root, agent, check_saved_disconnect)
            assert mutations_log == [], f"disconnect mutated hosted broker state: {mutations_log}"

            # 3. Restarted session no longer contacts broker or imports hosted creds.
            with lock:
                requests_log.clear()

            def check_post_restart(master, captured, wait_for, wait_captured):
                with lock:
                    assert requests_log == [], f"post-restart contacted broker: {requests_log}"
                os.write(master, b"/logout\r")
                wait_for(b"Select provider to logout:")
                wait_captured(b"OpenAI")
                assert b"Remote ompig-slim broker" not in captured, \
                    "disconnected broker still listed after restart"
                assert b"Mistral" not in captured, \
                    "hosted-only credential copied to local storage after restart"
                os.write(master, b"\x1b")
                wait_for(b"Widgets")

            run_pty_session(binary, root, agent, check_post_restart)
            with sqlite3.connect(database) as db:
                rows = db.execute("""SELECT provider, identity_key FROM auth_credentials
                    WHERE disabled_cause IS NULL""").fetchall()
                assert rows == [("openai", "local-only")], f"local credentials changed: {rows}"
            print("PASS: /logout Remote broker visibility, [profile sync] label, Esc cancel, disconnect, secret redaction, restart discovery")
    finally:
        server.shutdown()
        server.server_close()


def main():
    """Resolve the caller's compiled binary; fixtures live only in a temp profile."""
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("binary", type=Path)
    args = parser.parse_args()
    binary = args.binary.resolve()
    run(binary)
    run_broker_logout(binary)


if __name__ == "__main__":
    main()
