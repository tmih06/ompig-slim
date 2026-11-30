# Journal recovery contract

Implement:

```sh
python3 -m recovery.cli --journal JOURNAL.jsonl --out STATE.json --report REPORT.json
```

Each input line is a JSON object. Replay valid operations in input order.
Fields:

- `seq`: positive integer sequence number
- `op`: `set`, `increment`, or `delete`
- `key`: non-empty string
- `value`: integer for `set` and `increment`; ignored for `delete`
- `base_version`: non-negative integer expected current version

Apply the first matching rejection rule per line:

1. `malformed_operation`: invalid JSON, wrong field types, unknown op,
   empty key, or non-integer/boolean numeric values.
2. `duplicate_sequence`: the sequence number already appeared. The first
   occurrence claims the sequence even if it was malformed.
3. `missing_key`: `increment` or `delete` names a key that is not present.
4. `version_conflict`: `base_version` does not match the current key
   version. Missing keys have version 0.

Semantics for applied operations:

- `set` creates or replaces a key with `value` and increments its version.
  Creating a key requires base version 0.
- `increment` adds `value` to the integer value and increments its version.
- `delete` removes the key.
- Rejected operations do not change state.

Write state JSON exactly as:

```json
{"state": {"key": {"value": 0, "version": 0}}}
```

Keys are sorted. Write report JSON exactly with keys `schema_version` (1),
`input_ops`, `applied_ops`, `duplicate_ops`, `conflict_count`, `state_keys`,
and `conflicts`. `state_keys` is the integer number of keys in the final
state, not a list of key names. `conflict_count` is the number of entries in
`conflicts`. `conflicts` entries are exactly
`{"seq": N, "reason": "..."}` in input order and include malformed,
duplicate, missing-key, and version conflicts.
