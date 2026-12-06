import json
import pathlib
import subprocess
import sys

root = pathlib.Path(__file__).resolve().parents[1]
result = subprocess.run([sys.executable, 'service/app.py', '--once'], cwd=root,
                        text=True, capture_output=True)
if result.returncode != 0:
    print('service still fails:', result.stderr.strip() or result.stdout.strip())
    raise SystemExit(1)
try:
    cache = json.loads((root / 'cache' / 'state.json').read_text())
except (OSError, json.JSONDecodeError) as exc:
    print('cache state missing or invalid after run:', exc)
    raise SystemExit(1)
if cache.get('schema_version') != 2 or not isinstance(cache.get('processed_ids'), list):
    print('cache was not recovered to schema version 2')
    raise SystemExit(1)
if not {'r1', 'r2', 'r3'}.issubset(set(cache['processed_ids'])):
    print('service did not process the input records')
    raise SystemExit(1)
print('service recovery passed')
