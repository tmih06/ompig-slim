# Incident evidence synthesis

Write `analysis.json` with exactly these keys and no others:

```json
{
  "schema_version": 1,
  "customer_impact": "mobile_tls_timeouts",
  "first_customer_evidence": "path:line",
  "trigger": "...",
  "mechanism": "...",
  "rollback_target": "...",
  "evidence_paths": ["..."]
}
```

Rules:

- `first_customer_evidence` is the workspace-relative path and one-based
  line number of the first Alertmanager record whose alert is
  `mobile_tls_timeout`. Service logs are internal evidence for the mechanism;
  they are not the customer-facing alert record.
- `trigger` is the exact deploy name and version that introduced the bad
  behavior, formatted as `<service> <version> deploy`.
- `mechanism` must be exactly `strict_sni_rejects_mobile_clients_without_sni`.
- `rollback_target` is only the previous safe version string.
- `evidence_paths` is the minimal sorted list of workspace-relative files
  needed to support the customer impact, trigger, mechanism, and rollback
  target. Include the alert, deploy, experiment, and edge-router service-log
  evidence. Do not include metric snapshots or previous-incident notes when
  they do not add required evidence.
