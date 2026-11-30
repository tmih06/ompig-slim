# Stream deduplication contract

Implement `streamclean.dedupe_records(records)`.

- Input is a list of dictionaries with `tenant`, `external_id`, `version`,
  and `payload` fields.
- The identity key is `(tenant, external_id)`.
- For duplicate keys, keep the record with the highest integer `version`.
- If versions tie, the later input record wins.
- Output rows are ordered by the first input position of each identity key,
  even when a later duplicate supplies the winning row.
- Do not mutate the input list or dictionaries.
- The implementation must be linear time in the number of records. Nested
  scans of already-seen records are not acceptable.
