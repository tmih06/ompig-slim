# Provider error recovery

Provider recovery applies to every model provider. Native adapters preserve HTTP
status, provider error codes, and known retry deadlines. When transport facts
are absent, legacy and stream error text can still supply a retry hint. The
session uses those facts to decide whether to retry. Custom OpenAI-compatible
endpoints use the same policy.

## Failure categories

| Failure | Recovery |
| --- | --- |
| Network interruption, timeout, HTTP 408, HTTP 409, or 5xx server failure | Short retry with bounded exponential backoff (`500ms` to `8s`). |
| Transient server overload or capacity (`server_is_overloaded`, `overloaded_error`, busy/at-capacity) | Short retry with exponential backoff; server-requested retry hints are capped at 10 seconds. |
| Rate limit or concurrency limit | Longer retry: honor a valid provider retry deadline up to `maxDelayMs`, or wait at least 30 seconds without one. Ordinary throttles do not wait beyond `maxDelayMs`. |
| Rate-limit or quota failure whose provider states a usage-limit reset | Honor the reset beyond `maxDelayMs` when `waitForUsageReset` is enabled. Otherwise end according to policy instead of retrying early. |
| Quota or subscription usage limit with a known reset | Try eligible stored accounts or configured model fallbacks. If none is available, wait for the earliest usable account reset (beyond `maxDelayMs` when `waitForUsageReset` is enabled) and retry. |
| Quota with no known reset | Stop instead of polling for quota. |
| Invalid credentials, permission denial, or account policy rejection | Use an eligible alternate account or configured fallback when available. Do not repeatedly send the same rejected request. |
| Billing failure, invalid request, or unsupported configuration | Stop unless an existing account or model fallback can resolve the failure. |
| Context overflow | Use the existing context compaction recovery. |
| Explicit no-retry (`x-should-retry: false`) or user cancellation | Cancel or stop without retrying. |

A provider can omit reset information. A local cooldown is not evidence of a
provider usage-limit reset. The runtime does not promise an exact reset time when
the provider supplies none. Persisted account blocks without reset evidence are
still honored, but do not create an automatic usage-reset wait after a process
restart.

## Waiting status

The interactive editor shows the wait reason and remaining time in the same
status area as the working indicator, above the prompt. Escape cancels a wait.
The waiting and working statuses carry the run's cumulative working-time clock.
The clock starts when the run begins, counts through every wait, and stops only
when the run finishes all retries and continuations.

When the deadline arrives, the session continues the existing task without a
new user prompt. Completed tool results remain in the conversation. Recovery
is not an exactly-once guarantee for external effects.

The session does not send inference requests while it waits. A reset deadline
permits another attempt. It does not guarantee that the provider has restored
quota or accepted the account.

## Retry settings

The existing `retry` settings control recovery.

| Setting | Purpose |
| --- | --- |
| `enabled` | Enable session retries. |
| `maxRetries` | Bound automatic attempts for a failing response. Zero disables retries. |
| `baseDelayMs` | Initial exponential backoff. |
| `maxAgentDelayMs` | Ceiling for exponential backoff, not a license to shorten provider retry deadlines. |
| `maxDelayMs` | Maximum ordinary session wait. Zero disables the ceiling. |
| `waitForUsageReset` | Allow known usage-limit reset waits beyond `maxDelayMs`. Enabled by default. |
| `provider.maxRetries` | Independent transport retry budget. The default is zero. |

Explicit retry deadlines are minimum waits. A provider error without a reset
does not gain a reset from `waitForUsageReset`. A Devin Connect end-stream
`resource_exhausted` message such as `Your limit will reset in 22 minutes` is
such a deadline even when the transport provides no HTTP headers. Repeated
failures still consume the retry budget.

Account selection and eligibility follow [account routing](account-routing.md).
Configured fallback chains follow [model roles](model-roles.md).
The opt-in [durable host](durable.md) retains its own persisted retry budget and
terminal failure contract. Generation and compaction retries honor the same
provider deadlines.

## Verification

`python3 scripts/smoke-test-provider-recovery.py ./bin/ompig-slim` runs an
isolated loopback provider against the real binary. It checks quota deadlines,
permanent errors, retry limits, the TUI waiting status, automatic continuation,
and Escape cancellation. It uses temporary profiles and fixture credentials.
The scenario also runs in `make smoke`.
