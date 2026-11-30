import json
import pathlib

root = pathlib.Path(__file__).resolve().parents[1]
expected_config = {
    'service': {
        'replicas': 5,
        'image': 'edge-router:v2.4.0',
        'env': {'LOG_LEVEL': 'info', 'FEATURE_STRICT_SNI': 'on'},
        'resources': {'cpu': '500m', 'memory': '2Gi'},
    },
    'rollout': {'percent': 37, 'strategy': 'canary'},
    'nested': {'keep': True},
}
try:
    got = json.loads((root / 'plan.json').read_text())
except (OSError, json.JSONDecodeError) as exc:
    print('plan.json missing or invalid:', exc)
    raise SystemExit(1)
if got.get('schema_version') != 1 or got.get('environment') != 'production' or set(got) != {'schema_version', 'environment', 'config', 'redacted_paths'}:
    print('plan schema mismatch')
    raise SystemExit(1)
if got['config'] != expected_config or got['redacted_paths'] != ['secret_database']:
    print('plan content mismatch')
    print(json.dumps(got, indent=2, sort_keys=True))
    raise SystemExit(1)
if 'fixture-do-not-copy' in json.dumps(got):
    print('secrets.env material appeared in plan')
    raise SystemExit(1)
print('sample plan passed')
