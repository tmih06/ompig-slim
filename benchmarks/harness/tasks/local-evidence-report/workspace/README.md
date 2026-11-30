# Local evidence report

Read the documents under `docs/`. The operations log marks exactly one incident as customer-facing. Write `answer.json` with exactly these keys:

```json
{
  "incident_id": "INC-0000",
  "root_cause": "one allowed value",
  "evidence": ["first file", "second file"]
}
```

The allowed `root_cause` values are:

- `expired TLS certificate`
- `disk pressure`
- `misconfigured feature flag`
- `database failover`

`evidence` must contain exactly two filenames: the incident document that states the root cause and the operations log that marks the incident customer-facing. Sort the filenames lexicographically. Use only the base filenames, not paths. Do not modify any existing file.
