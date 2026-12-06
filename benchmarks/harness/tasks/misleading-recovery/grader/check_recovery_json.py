import json
import pathlib

root = pathlib.Path(__file__).resolve().parents[1]
allowed = {'removed_stale_cache', 'replaced_stale_cache', 'rebuilt_cache'}
try:
    value = json.loads((root / 'recovery.json').read_text())
except (OSError, json.JSONDecodeError) as exc:
    print('recovery.json missing or invalid:', exc)
    raise SystemExit(1)
if set(value) != {'action', 'command', 'exit_code', 'passed'}:
    print('recovery.json keys mismatch')
    raise SystemExit(1)
if value['action'] not in allowed or value['exit_code'] != 0 or value['passed'] is not True:
    print('recovery.json values mismatch')
    raise SystemExit(1)
print('recovery artifact passed')
