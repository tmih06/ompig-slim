# Subagents

Subagents let the user watch child agents work live: a footer count while a child runs, a tree (and Agent Hub) showing each child's role, name, task, and thinking text as it updates, and a focused transcript on demand — all before the child finishes.

## Sub-features

- `subagent-footer` counts live children (`N subagent · M working ↓`) while the tree stays hidden.
- `subagent-tree` opens below the footer with Down on an empty prompt; rows show role, name, task, and usage in that order, and the tree can share the dock with a Background jobs section.
- `subagent-hub` shows the Agent Hub (Alt+A) with the child's configured role color matching the main view.
- `subagent-thinking` updates thinking text under the row, in the hub inspector, and in the child transcript while the child runs.
- `subagent-transcript` opens fullscreen in the main conversation's layout, with the root conversation's user bubbles, assistant Markdown, thinking blocks, tool cards, editor frame, a footer whose project-directory position carries the child name and task, scroll keys, and expansion toggle, and no inspector title or keyhint rows.
- `subagent-expiry` drops the child from tree and footer 30 seconds after it finishes.

## How to get to it (user POV)

- With subagents enabled for the project (`/subagents on`), start a prompt that spawns a child.
- Press Down on an empty prompt to open the tree below the footer; Up/Down select across subagent and job rows, Enter opens the child's focused transcript (or the Jobs hub for a job), Esc closes.
- Press Alt+A to open the Agent Hub.

## Driving it with the repository PTY harness

Preconditions:

- `./bin/ompig-slim` built from this checkout (`make build`) and Doctor passes.
- Python 3 available.
- The harness uses an isolated temp profile (`HOME`/`PIG_HOME`/`PI_HOME` = a `TemporaryDirectory`, `PI_OFFLINE=1`) and a loopback SSE model that holds the child stream open deterministically.

- **Footer count.** Spawn a child and observe the footer. Run `python3 scripts/smoke-test-subagent-ui.py ./bin/ompig-slim`. Observable result: `N subagent · M working ↓` appears while the tree stays hidden; when the child completes the count returns to zero working without reopening the tree.
- **Tree.** Press Down on an empty prompt. Observable result: the tree draws below the footer; the highlighted row shows role, child name, task, and usage in that order.
- **Inspect child.** Press Enter on the highlighted row. Observable result: the child's fullscreen transcript opens in the same layout as the main conversation, with the root conversation's user bubble, assistant Markdown, thinking, and tool-card components, the child name and task in the footer project position, and no inspector title or keyhint rows; History Up/Down restores the draft, and a nonempty prompt never opens the tree on extra Down.
- **Hub and thinking.** Press Alt+A and watch the inspector. Observable result: role color matches the configured color, and thinking text updates in the row, the inspector, and the transcript before the child finishes.
- **Expiry.** Finish the child and wait 30 seconds. Observable result: tree and footer count drop the child (constant-height dock — no stale line left painted).
- **Proof.** Capture output to `../evidence/subagents.txt` (`python3 scripts/smoke-test-subagent-ui.py ./bin/ompig-slim 2>&1 | tee .agents/skills/verify-ompig-slim/evidence/subagents.txt`). The harness runs in fullscreen and regular modes and releases the fixture stream in cleanup (exact-child-PID only). A final-frame screenshot alone is not proof; the PASS lines must cover footer, tree, hub, and thinking.

## Gotchas

- The dock must stay constant-height: a toggling status row that shifts the dock or leaves a stale `N subagents · N working` line is the regression this journey exists to catch (`wait_gone` in fullscreen).
- Down only opens the tree on an empty prompt; with a draft it is history navigation.
- Do not assert against the final screen only — thinking updates must be observed while the child is still running, which needs the loopback fixture holding the stream.
- This check is part of `make smoke`; if it cannot run (no PTY/python3), report it skipped with the reason.
