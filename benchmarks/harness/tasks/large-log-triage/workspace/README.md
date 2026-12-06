# Edge log triage

The logs under `logs/` cover one incident window. Find the first customer-facing failure at or after 14:00. Earlier failures and internal errors are not the target.

Write `answer.json` with exactly these keys:

```json
{"request_id": "req-0000", "log_file": "edge-00.log", "root_cause": "one allowed value"}
```

The allowed `root_cause` values are:

- `expired upstream certificate`
- `upstream timeout`
- `queue backpressure`
- `disk pressure`

Use only the base log filename. Do not modify any existing file.
