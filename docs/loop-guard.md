# Loop guard

The primary agent's loop guard adds hidden corrective messages at turn and
settlement boundaries. Messages reach the next provider request and the saved
session together, including with extensions disabled. It does not block tools,
retry calls, force writes, or terminate the run.

## Same-file edit thrashing

Six edit or write turns targeting the same file path since the last passing
shell check — accompanied by at least two failing `bash`/`powershell` runs
(including nested `codemode` calls) — trigger an advisory `edit-thrash-redirect`
message asking the model to pause patching symptoms, re-read the specification
and recent failures, and target the root cause. Healthy incremental building
without failing shell runs does not fire, a passing shell check resets the
counters, and the counter also resets after steering so it does not repeat on
every subsequent edit.

## Unverified-edit pre-completion check

When a multi-step run (at least three tool-using turns, or any run that already
invoked `bash`/`powershell`) modifies non-documentation files (`edit`/`write`,
excluding `.md`, `.markdown`, `.txt`, `.rst`, `.adoc`) and attempts to finish
without a successful shell verification command (`bash`/`powershell`) afterward,
the settlement hook injects one hidden `unverified-edits-reminder` message and
continues the run so the model can run checks before finishing. Quick one- or
two-turn file writes with no prior shell command settle immediately. It also
skips runs that end with a question to the user, skips when another handler
already continues the run, and nudges at most once per unverified edit batch
(capped at two nudges per run) so it never loops.

## Identical calls

Five consecutive turns with the same whole-turn tool-call set trigger a steer.
Comparison ignores call IDs, batch order, JSON object key order, and harness
intent fields. Duplicate calls and array order still matter. Changed arguments,
no-call turns, and all-`wait` turns reset this counter.

## Deterministic failures

Three failing turns with the same tool, target, and recognized error class
trigger a recovery steer even when arguments change. The supported classes are:

| Tool | Class | Recovery steer |
|---|---|---|
| `edit` | Unmatched exact text | Re-read the target and use an exact anchor from the fresh content, or change approach |
| `edit` | Ambiguous text with multiple occurrences | Re-read the target and provide a unique exact anchor, or change approach |
| `grep` | Ripgrep regex parse error | Correct the regex, use `literal: true`, or change approach |

The guard classifies existing tool errors, not arbitrary output text. A
successful result that quotes an error does not count as a failure. Expected
search nonmatches, successful polling, failing tests, provider or network errors,
and cancellation are not recognized deterministic classes. The separate
five-identical-turn detector still applies to repeated calls of these kinds.

Targets use lexically cleaned `path` arguments. A missing or empty `grep` path
means `.`. The guard does not resolve symlinks or equate relative and absolute
paths. It retains one fingerprint, with a hashed target, rather than a growing
map of failures. A different failure class or target starts a new streak.

Each completed batch counts at most once. Multiple failures count only when
all have the same recognized fingerprint. A successful operation with the same
target clears the streak, even when that success and a failure occur in the
same batch. Success on an unrelated target preserves the streak. Mixed failure
fingerprints, unrecognized errors, or missing result identity clear the streak
without counting that batch. Result identity comes from tool-call IDs, not
result order or a shared error string.

For `codemode`, only complete structured nested-call records count. Each record
must supply its own tool name, complete arguments, settled status, and enough
error text to recognize the class. Missing, unfinished, oversized, or truncated
records with insufficient failure identity cannot establish a streak. Script text, printed errors, and
display previews are not used to infer which nested tool failed. Same-target
success overrides failure regardless of nested-call completion order. This is
a turn-boundary detector, not a detector for loops inside one script.

## State and diagnostics

Both detectors start fresh on every agent run. Aborted or errored turns,
no-call turns, and all-`wait` turns clear their state. The one errored turn that
earns a steer is a stopped [thinking loop](#devin-thinking-loops). State is not reconstructed
from history or shared with another session or child agent.

Continued failures can earn another steer. The deterministic counter saturates
at three. Its saved diagnostic includes the tool, class, count, and a target
summary capped at 200 Unicode characters plus an ellipsis. It stores no edit
anchors, search patterns, or result bodies. The identical-call diagnostic keeps
its existing argument and result summary bounds.

`internal/loopguard` tests cover batch and lifecycle behavior. Its loopback
provider fixtures drive real Session tools, inspect the next provider request
and saved session, recover through a fresh read, and check polling, expected
nonmatches, and a red-test/fix cycle without deterministic-error steers.

## Devin thinking loops

The tool-call detectors above only see completed turns. They cannot see a model
that loops inside one response's reasoning, which the Devin `swe-*` models can
do until the output limit. The Devin transport handles that while the response
streams. It is part of the vendored runtime, not of the `internal/loopguard`
extension.

The repetition comes from the model. Frames captured from `swe-2-flash-max`
carried only new fragments: no cumulative snapshots and no resent text, even
when most sentences of a 690,000-character response were repeats. Because it is
real output, it is shown and saved as received, never filtered.

The transport detects three loop shapes while streaming:

1. **Exact suffix cycles:** a repeated unit of 30–1,024 bytes repeated back-to-back covering at least 2 KiB (or a single-line cycle ≤ 60 bytes repeated ≥ 4× covering ≥ 180 bytes).
2. **Sliding-window repeated sentences:** at least 85% of the last 4 KiB of completed sentences (≥ 25 bytes) repeating sentences already emitted in the same response.
3. **Fallback stall bound:** 16 KiB of reasoning with no new sentence.

When a loop trips on a tool-bearing turn before any visible text or tool call has been emitted, the transport first attempts one **in-turn continuation** on the same `cascade_id`: it preserves the clean pre-loop reasoning (capped to the trailing 64 KiB) as assistant context, appends a short redirect notice, and sets `tool_choice` to `required`. If that continuation emits at least one tool call, the turn finishes cleanly without spending a session retry (and works in child subagents too).

If the continuation emits no tool calls, loops again, or fails, the transport stops the turn with a retryable `thinking_loop` error. The normal [retry settings](provider-recovery.md) then apply: the failed attempt stays in the saved session with a `provider_failure` diagnostic (`code: "thinking_loop"`) and is omitted from the retried request.

Leaving the attempt out would make the session retry identical to the request that just looped. The `internal/loopguard` extension therefore adds a hidden `thinking-loop-redirect` message when it sees the `thinking_loop` code. The message tells the model its reasoning repeated, to stop that analysis, and to take one small step with a tool call. It is saved in the session and reaches the retried request. It adds no retries of its own: when they run out, the message stays in context for the next prompt.

Separately, a thinking fragment that repeats all earlier reasoning and adds to it is treated as a cumulative snapshot, and only the addition is shown and saved. This matches how tool-call arguments are handled.

`internal/devinstream` checks the fast stop, the progress-preserving in-turn continuation, the fallback steered retry, and the snapshot handling through a real Session against a loopback provider. The vendored `ai` package tests cover fragment shapes and loop detectors.
