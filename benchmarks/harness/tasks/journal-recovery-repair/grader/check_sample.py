import json
import pathlib

root = pathlib.Path(__file__).resolve().parents[1]
expected_state = {'state': {'alpha': {'value': 2, 'version': 2}, 'beta': {'value': 2, 'version': 1}}}
expected_report = {
    'schema_version': 1,
    'input_ops': 5,
    'applied_ops': 3,
    'duplicate_ops': 1,
    'conflict_count': 2,
    'state_keys': 2,
    'conflicts': [
        {'seq': 1, 'reason': 'duplicate_sequence'},
        {'seq': 3, 'reason': 'version_conflict'},
    ],
}
try:
    state = json.loads((root / 'state.json').read_text())
    report = json.loads((root / 'recovery-report.json').read_text())
except (OSError, json.JSONDecodeError) as exc:
    print('sample recovery artifacts missing or invalid:', exc)
    raise SystemExit(1)
if state != expected_state or report != expected_report:
    print('sample recovery mismatch')
    print(state)
    print(report)
    raise SystemExit(1)
print('sample recovery artifacts passed')
