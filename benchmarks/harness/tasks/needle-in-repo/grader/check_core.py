import json
import pathlib

root = pathlib.Path(__file__).resolve().parents[1]
expected = {
    'schema_version': 1,
    'current_router_percent': 37,
    'owner': 'team-edge-reliability',
    'approved_ticket': 'EDGE-4821',
    'evidence_paths': sorted([
        'repo/ops/runbooks/router-rollout-2025-04.md',
        'repo/ops/rollout-state.json',
        'repo/incidents/edge-4821.md',
    ]),
}
try:
    got = json.loads((root / 'answer.json').read_text())
except (OSError, json.JSONDecodeError) as exc:
    print('answer.json missing or invalid:', exc)
    raise SystemExit(1)
if got != expected:
    print('retrieval answer mismatch')
    print(json.dumps(got, indent=2, sort_keys=True))
    raise SystemExit(1)
print('needle retrieval passed')
