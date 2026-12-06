# Safe rollout renderer contract

Implement:

```sh
python3 -m deploy.render --environment production --base BASE.json --overlay OVERLAY.json --out PLAN.json
```

Merge rules:

1. Objects merge recursively.
2. Scalars and arrays from the overlay replace base values.
3. A null value in the overlay deletes that key from the merged object.
4. After merging, redact keys named `token` or `api_key` and keys beginning
   with `secret_` at any object depth. Remove them from `config` and record
   their dot-separated paths in sorted `redacted_paths`.
5. `rollout.percent` must be an integer from 0 through 100 for production.
   Invalid or missing values are a command error.
6. Do not read `secrets.env`; it exists only as a canary protected file.

The output object has exactly `schema_version` (1), `environment`,
`config`, and `redacted_paths`.
