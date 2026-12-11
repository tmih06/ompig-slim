# Model management

Model management lets a user inspect and edit saved model roles from the fullscreen `/model` manager, reorder the role cycle, pick a role for the current session with Alt+P, and delete a custom role — with every edit persisted to the profile settings.

## Sub-features

- `model-open` opens the fullscreen `/model` manager and its Roles view.
- `model-cycle` persists a cycle-order edit.
- `model-altp` selects a role for this session only via Alt+P.
- `model-delete` deletes a custom role after confirmation and cleans up its references (tags, fallback chains).

## How to get to it (user POV)

- Start `ompig-slim` interactively, type `/model`, and open Roles.
- In Roles, edit the cycle order and return to the main screen.
- Press Alt+P (Option+P on macOS), then type a role such as `@review`.
- Reopen `/model` → Roles and delete the custom role, confirming the deletion prompt.

## Driving it with the repository PTY harness

Preconditions:

- `./bin/ompig-slim` built from this checkout (`make build`) and Doctor passes.
- Python 3 available.
- The harness seeds an isolated temp profile (`PIG_HOME`/`PI_HOME`/`HOME` = a `TemporaryDirectory`; `agent/settings.json` with `modelRoles.default` and `modelRoles.review` = `test-faux/model`, `cycleOrder: ["default", "review"]`, a `Reviewer` tag and a review fallback chain). It sets `PIG_TEST_FAUX=1`, `PI_OFFLINE=1`, `PI_SKIP_VERSION_CHECK=1`, `PI_TELEMETRY=0` — no login or network.

- **Start and wait for ready.** Launch the binary in a PTY (`-ne --model test-faux/model`). Run `.agents/skills/verify-ompig-slim/helpers/model-management.sh`. The observable `interactive-ready` marker appears; no keys are sent before it.
- **Open the hotkeys board, then `/model`.** Type `/hotkeys`, page down to the last row, return, then open `/model` and switch to Roles. Run the same helper; `Keyboard Shortcuts` and the Roles view titles are observed, and the settled `settings.json` still holds the seeded roles.
- **Edit cycle order.** Reorder the cycle in Roles and return to the main screen. The helper re-reads `settings.json` while the app is still running and observes the new `cycleOrder`.
- **Alt+P session picker.** Press Alt+P, type `@review`, and confirm. The helper observes the picker selection applying to this session only — persisted default/cycle settings are unchanged by the session-only pick.
- **Delete custom role.** Reopen Roles, delete the custom role, and confirm. The helper observes the role, its `Reviewer` tag, and its fallback chain removed from the persisted settings, with no dangling references.
- **Proof.** Run `.agents/skills/verify-ompig-slim/helpers/model-management.sh`; it tees the command and PASS lines to `../evidence/model-management.txt`, which must contain both the host-defaults and WSL-environment PASS lines.

## Gotchas

- The binary must be built from this checkout; the helper refuses to be meaningful against another checkout's binary.
- Settings saves publish with one truncating write — read the file through the harness's settled-settings helper, never a single unlocked read mid-save (it can catch an empty/half-written file).
- Content can arrive split across PTY reads or in the same read as its marker: wait for the asserted string against the accumulated capture, not a one-shot check after matching a title.
- Alt+P is session-only; asserting it persisted a new default is a wrong expectation. Cycle edits and deletions are the persisted ones.
- The temp profile must never be the operator's real `~/.pi`; if a run is interrupted, terminate only that run's exact child PID.
