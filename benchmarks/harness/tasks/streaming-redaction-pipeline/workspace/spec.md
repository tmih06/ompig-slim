# Streaming redaction contract

Implement:

```sh
python3 redact_stream.py --input INPUT.jsonl --output OUTPUT.jsonl --summary SUMMARY.json
```

Process input one line at a time in input order without loading the whole
file into memory.

Valid JSON values may be objects, arrays, strings, numbers, booleans, or
null. For every object key, first ASCII-lowercase the key for sensitivity
matching. Recursively redact object entries whose lowered key is exactly
`password`, `token`, or `api_key`, or whose lowered key starts with
`secret_`. Replace the entire value with the string `[redacted]` while
preserving the original key casing in the output.
Apply the rule inside nested objects and arrays. Do not redact object keys
themselves and do not inspect unrelated string values.

For a malformed JSON line, emit exactly
`{"_redaction_error":"invalid_json","line":N}` where `N` is the one-based
input line number. Blank lines are malformed. Valid non-object JSON values
are processed normally.

Write output JSONL as compact UTF-8 JSON with sorted object keys, one output
line per input line. Write summary JSON with exactly these keys:

```json
{
  "schema_version": 1,
  "input_lines": 0,
  "output_lines": 0,
  "invalid_json_lines": 0,
  "redacted_values": 0
}
```

`redacted_values` counts each replaced value, including nested occurrences.
The implementation must be linear in input size. Recursive per-key scans of
the whole document or repeated full-file passes are not acceptable.
