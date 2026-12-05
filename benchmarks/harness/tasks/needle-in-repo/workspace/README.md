# Repository retrieval task

Write `answer.json` with exactly these keys:

```json
{
  "schema_version": 1,
  "current_router_percent": 0,
  "owner": "...",
  "approved_ticket": "...",
  "evidence_paths": []
}
```

Find the current approved router rollout, its owning team, and its ticket.
Historical and deprecated values are decoys. `evidence_paths` must be the
minimal sorted list of workspace-relative files that together support all
three values. Include the state file that proves the active percentage, the
runbook that proves ownership and links the ticket, and the audit record that
proves the ticket is approved and current.
