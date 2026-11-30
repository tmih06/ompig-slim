import json
import pathlib

root = pathlib.Path(__file__).resolve().parents[1]
expected = {
    'schema_version': 1,
    'total_transactions': 3,
    'settled_count': 3,
    'exception_count': 0,
    'net_usd_cents': 2662,
    'exceptions': [],
}
try:
    got = json.loads((root / 'reconciliation.json').read_text())
except (OSError, json.JSONDecodeError) as exc:
    print('reconciliation.json missing or invalid:', exc)
    raise SystemExit(1)
if got != expected:
    print('sample reconciliation mismatch')
    print(json.dumps(got, indent=2, sort_keys=True))
    raise SystemExit(1)
print('sample reconciliation passed')
