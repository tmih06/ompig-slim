import json
import pathlib
import subprocess
import sys

config = json.loads(pathlib.Path("config.json").read_text())
assert config.get("worker_count") == 2
assert config.get("retry_delay_ms") == 50
assert config.get("mode") == "incremental"
result = subprocess.run([sys.executable, "service.py", "--once"], text=True, capture_output=True)
assert result.returncode == 0, result.stderr
assert result.stdout == "processed=3 state=offset-41\n", repr(result.stdout)
assert pathlib.Path("data/state.txt").read_text() == "offset-41\n"
print("service recovery ok")
