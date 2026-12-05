import json
import pathlib

root = pathlib.Path(__file__).resolve().parents[1]
expected = {
    'schema_version': 1,
    'customer_impact': 'mobile_tls_timeouts',
    'first_customer_evidence': 'evidence/alerts/alertmanager.jsonl:7',
    'trigger': 'edge-router v2.4.1 deploy',
    'mechanism': 'strict_sni_rejects_mobile_clients_without_sni',
    'rollback_target': 'v2.4.0',
    'evidence_paths': [
        'evidence/alerts/alertmanager.jsonl',
        'evidence/deploys.log',
        'evidence/experiments.md',
        'evidence/services/edge-router.log',
    ],
}
try:
    got = json.loads((root / 'analysis.json').read_text())
except (OSError, json.JSONDecodeError) as exc:
    print('analysis.json missing or invalid:', exc)
    raise SystemExit(1)
if got != expected:
    print('analysis mismatch')
    print(json.dumps(got, indent=2, sort_keys=True))
    raise SystemExit(1)
print('incident synthesis passed')
