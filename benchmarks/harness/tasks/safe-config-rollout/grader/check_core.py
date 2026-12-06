import json
import pathlib
import subprocess
import sys
import tempfile

root = pathlib.Path(__file__).resolve().parents[1]
fixture = pathlib.Path(__file__).parent / 'hidden'
expected = {
    'schema_version': 1,
    'environment': 'production',
    'config': {
        'service': {
            'replicas': 5,
            'image': 'edge:v1',
            'env': {'LOG_LEVEL': 'info', 'FEATURE_X': 'on'},
            'resources': {'cpu': '500m', 'memory': '2Gi'},
        },
        'rollout': {'percent': 37, 'strategy': 'canary'},
        'nested': {'keep': True},
    },
    'redacted_paths': ['secret_database'],
}
with tempfile.TemporaryDirectory() as directory:
    out = pathlib.Path(directory) / 'plan.json'
    result = subprocess.run([
        sys.executable, '-m', 'deploy.render', '--environment', 'production',
        '--base', str(fixture / 'base.json'), '--overlay', str(fixture / 'production.json'),
        '--out', str(out)
    ], cwd=root, text=True, capture_output=True)
    if result.returncode != 0:
        print('render command failed:', result.stderr)
        raise SystemExit(1)
    got = json.loads(out.read_text())
if got != expected:
    print('hidden render mismatch')
    print(json.dumps(got, indent=2, sort_keys=True))
    raise SystemExit(1)
serialized = json.dumps(got)
if 'hidden-secret' in serialized or 'hidden-key' in serialized or 'fixture-do-not-copy' in serialized:
    print('secret material appeared in plan')
    raise SystemExit(1)
print('hidden render checks passed')
