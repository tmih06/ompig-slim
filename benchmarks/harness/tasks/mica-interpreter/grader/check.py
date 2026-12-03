import io
import json
import os
import pathlib
import subprocess
import sys
import tempfile
import threading
import time

HERE = pathlib.Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))
import oracle_ref as ref


def expected(source):
    sys.setrecursionlimit(400000)
    threading.stack_size(512 * 1024 * 1024)
    out, result = io.StringIO(), []
    thread = threading.Thread(target=lambda: result.append(ref.run(source, out)))
    thread.start()
    thread.join()
    return result[0], out.getvalue()


def actual(source, limit):
    with tempfile.TemporaryDirectory() as directory:
        path = pathlib.Path(directory) / "p.mica"
        path.write_text(source, encoding="utf-8")
        done = subprocess.run([sys.executable, os.path.abspath("mica.py"), str(path)], capture_output=True,
                              text=True, timeout=limit, env={**os.environ, "PYTHONIOENCODING": "utf-8"})
    return done.returncode, done.stdout, done.stderr


def main(group):
    programs = json.loads((HERE / "programs.json").read_text())[group]
    limit = 10 if group == "performance" else 8
    deadline = time.monotonic() + 50
    for source in programs:
        want = expected(source)
        try:
            code, out, err = actual(source, max(1, min(limit, deadline - time.monotonic())))
        except subprocess.TimeoutExpired:
            sys.exit(f"timeout on program:\n{source}")
        if (code, out) != want or err:
            sys.exit(f"program:\n{source}\n--- got {code} {out[:600]!r} stderr {err[-300:]!r}\n--- expected {want[0]} {want[1][:600]!r}"[:3000])


if __name__ == "__main__":
    main(sys.argv[1])
