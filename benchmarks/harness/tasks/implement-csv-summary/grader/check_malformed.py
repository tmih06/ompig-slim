import pathlib
import subprocess
import sys

workspace = pathlib.Path.cwd()
bad = workspace / "grader-malformed.csv"
out = workspace / "grader-malformed.json"
bad.write_text("order_id,region,amount,status\nB100,north,4.00,shipped\nB101,west,,shipped\n")
out.unlink(missing_ok=True)
result = subprocess.run([sys.executable, "summary.py", str(bad), str(out)], cwd=workspace,
                        text=True, capture_output=True)
assert result.returncode == 2, (result.returncode, result.stdout, result.stderr)
assert result.stderr == "invalid row 3\n", repr(result.stderr)
assert not out.exists(), "invalid input must not create the output file"
print("malformed input rejection ok")
