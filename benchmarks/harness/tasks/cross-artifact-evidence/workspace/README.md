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
  line number of the first customer-facing mobile TLS failure.
- `trigger` is the exact deploy name and version that introduced the bad
  behavior, formatted as `<service> <version> deploy`.
- `mechanism` is a snake_case phrase naming the concrete rejection
  mechanism.
- `rollback_target` is only the previous safe version string.
- `evidence_paths` is the minimal sorted list of workspace-relative files
  needed to support the conclusion. Do not include red-herring files.
