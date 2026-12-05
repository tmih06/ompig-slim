import json
import pathlib
import subprocess
import sys

workspace = pathlib.Path.cwd()
expected = {
    "shipped_count": 3,
    "total_shipped": "18.75",
    "regions": {"east": "5.00", "north": "13.75"},
}
for output in (workspace / "check-clean.json",):
    output.unlink(missing_ok=True)
result = subprocess.run([sys.executable, "summary.py", "sales.csv", "check-clean.json"], cwd=workspace,
                        text=True, capture_output=True)
assert result.returncode == 0, result.stderr
actual = json.loads((workspace / "check-clean.json").read_text())
assert actual == expected, actual
artifact = json.loads((workspace / "summary.json").read_text())
assert artifact == expected, artifact
print("clean summary ok")
