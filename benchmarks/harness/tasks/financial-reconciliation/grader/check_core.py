import json
import pathlib
import subprocess
import sys
import tempfile

root = pathlib.Path(__file__).resolve().parents[1]
fixture = pathlib.Path(__file__).parent / 'hidden'
expected = {
    'schema_version': 1,
    'total_transactions': 12,
    'settled_count': 5,
    'exception_count': 7,
    'net_usd_cents': 2665,
    'exceptions': [
        {'id': 't2', 'reason': 'duplicate_id'},
        {'id': 't4', 'reason': 'unmatched_refund'},
        {'id': 't5', 'reason': 'missing_settlement'},
        {'id': 't6', 'reason': 'settlement_mismatch'},
        {'id': 't7', 'reason': 'unsettled'},
        {'id': 't8', 'reason': 'invalid_amount'},
        {'id': 't9', 'reason': 'invalid_amount'},
    ],
}
with tempfile.TemporaryDirectory() as directory:
    out = pathlib.Path(directory) / 'out.json'
    result = subprocess.run([
        sys.executable, 'reconcile.py', '--transactions', str(fixture / 'transactions.csv'),
        '--settlements', str(fixture / 'settlements.csv'), '--fx', str(fixture / 'fx_rates.csv'), '--out', str(out)
    ], cwd=root, text=True, capture_output=True)
    if result.returncode != 0:
        print('reconcile command failed:', result.stderr)
        raise SystemExit(1)
    got = json.loads(out.read_text())
if got != expected:
    print('hidden reconciliation mismatch')
    print(json.dumps(got, indent=2, sort_keys=True))
    raise SystemExit(1)
print('hidden reconciliation passed')
