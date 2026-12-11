# Headless modes

Headless modes let a script get one answer and exit (`-p`), consume a JSONL event stream (`--mode json`), or hold a request/response conversation over stdio (`--mode rpc`) without the interactive TUI.

## Sub-features

- `headless-print` answers one prompt with `-p` and exits.
- `headless-json` emits parseable JSONL events with `--mode json`.
- `headless-rpc` services stdin request/response frames with `--mode rpc` until stdin closes.

## How to get to it (user POV)

- Run `ompig-slim -p "review this diff"` for a single answer.
- Run `ompig-slim --mode json "prompt"` when a script needs machine-readable events.
- Run `ompig-slim --mode rpc` and write protocol frames to its stdin (as Pi launchers such as T3 Code do).

## Driving it with the repository smoke harness

Preconditions:

- `./bin/ompig-slim` built from this checkout (`make build`) and Doctor passes.
- An isolated temp profile per run and a deterministic provider fixture: the faux provider or a loopback model server. No real provider login or external network.
- Python 3 available.

- **Print mode.** Send one prompt and require the answer on stdout with exit code `0`. Run `python3 scripts/smoke-test-streaming-rules.py ./bin/ompig-slim`; it drives print mode against a loopback model and checks the next provider request, saved reminders, and the files actually written. Observable result: the script prints its PASS lines.
- **JSON mode.** Start `--mode json`, send one prompt, and parse every stdout line as JSON. Run `make smoke-built` (which includes the streaming-rules, provider-recovery, and model-discovery scenarios); observable result: each scenario's PASS lines and no protocol parse errors.
- **RPC mode.** Start `--mode rpc`, write a request frame, read the response frame, close stdin, and require clean exit. Run `python3 scripts/smoke-test-t3-compat.py ./bin/ompig-slim`; observable result: the Pi-facing probe/version and RPC framing check pass.
- **Provider recovery (headless-adjacent).** Confirm quota waits, bounded retries, and permanent-failure handling. Run `python3 scripts/smoke-test-provider-recovery.py ./bin/ompig-slim`; observable result: PASS lines for OpenAI-compatible, Anthropic, and Gemini fixtures, including the TUI waiting border and Escape cancellation.
- **Proof.** Capture the exact command, stdout/stderr, and exit code to `../evidence/headless-modes.txt`, e.g. `python3 scripts/smoke-test-streaming-rules.py ./bin/ompig-slim 2>&1 | tee .agents/skills/verify-ompig-slim/evidence/headless-modes.txt`. The artifact must show protocol output, not just exit code `0`.

## Gotchas

- A provider/model fixture is required for deterministic no-network runs; without one the journey cannot run and must be reported as such, not weakened.
- Protocol framing and process lifecycle are part of the feature: do not replace a mode with direct Go calls.
- `--mode rpc` stays alive until stdin closes; a "hang" with stdin open is correct behavior, not a failure.
- Print mode with no fixture model still needs an isolated profile or it will read the operator's real `~/.pi` credentials.
