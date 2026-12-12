"""Best-effort control of isolated OMP daemon processes used by benchmarks."""
import json
import os
import pathlib
import socket
import sys
import time


def shutdown(root, timeout=5.0):
    """Ask an isolated OMP daemon under root to exit before its directory disappears."""
    daemon_dir = pathlib.Path(root) / "omp-daemon"
    endpoint = daemon_dir / "daemon.sock"
    token_path = daemon_dir / "token"
    if not endpoint.exists() or not token_path.exists():
        return
    try:
        token = token_path.read_text().strip()
        with socket.socket(socket.AF_UNIX, socket.SOCK_STREAM) as client:
            client.settimeout(timeout)
            client.connect(str(endpoint))
            hello = {"v": 1, "token": token,
                     "client": {"pid": os.getpid(), "build": "benchmark", "exe": [sys.executable]}}
            client.sendall((json.dumps(hello) + "\n").encode())
            stream = client.makefile("r", encoding="utf-8", newline="\n")
            welcome = json.loads(stream.readline())
            pid = welcome.get("daemon", {}).get("pid")
            client.sendall((json.dumps({"id": "shutdown", "op": "shutdown"}) + "\n").encode())
            stream.readline()
        if isinstance(pid, int):
            deadline = time.monotonic() + timeout
            while time.monotonic() < deadline and pathlib.Path(f"/proc/{pid}").exists():
                time.sleep(0.025)
    except (OSError, ValueError, KeyError):
        return
