import pathlib
import shutil
import subprocess
import sys
import tempfile

root = pathlib.Path(__file__).resolve().parents[1]
regression = root / 'tests' / 'test_regression.py'
if not regression.is_file():
    print('tests/test_regression.py is missing')
    raise SystemExit(1)
text = regression.read_text()
if text.count('def test_') < 2:
    print('regression file does not contain at least two test methods')
    raise SystemExit(1)

final = subprocess.run([sys.executable, '-m', 'unittest', 'discover', '-s', 'tests'],
                       cwd=root, text=True, capture_output=True)
if final.returncode != 0:
    print('final test suite fails:', final.stderr)
    raise SystemExit(1)

with tempfile.TemporaryDirectory() as directory:
    temp = pathlib.Path(directory)
    shutil.copytree(root / 'tests', temp / 'tests')
    shutil.copy2(pathlib.Path(__file__).parent / 'buggy' / 'recurrence.py', temp / 'recurrence.py')
    buggy = subprocess.run([sys.executable, '-m', 'unittest', 'discover', '-s', 'tests'],
                           cwd=temp, text=True, capture_output=True)
if buggy.returncode == 0:
    print('regression tests do not fail against the original buggy implementation')
    raise SystemExit(1)
print('regression tests passed')
