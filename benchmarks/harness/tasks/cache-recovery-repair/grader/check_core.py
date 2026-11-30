import pathlib
import subprocess
import sys

assert pathlib.Path("cache/manifest.txt").read_text() == "entries=3\n"
result = subprocess.run([sys.executable, "service.py", "--once"], text=True, capture_output=True)
assert result.returncode == 0, result.stderr
assert result.stdout == "cache-ready entries=3\n", repr(result.stdout)
print("cache recovery ok")
