# Background tasks

`bash`, `powershell`, and `codemode` can run with `run_in_background` so the agent receives a task receipt immediately, continues other work, and is woken by a completion notification; print mode waits for that follow-up before exiting.

## Sub-features

- `background-receipt` — a background shell call returns a `bg_*` task id without waiting for process exit.
- `completion-wakeup` — task completion injects a notification that triggers a follow-up turn.
- `print-settlement` — print mode waits for completion work, subject to `OMPIG_PRINT_BG_WAIT_CEILING_MS`.
- `task-control` — `background_task` lists, inspects output, and cancels session tasks; interactive cards hide machine envelopes/raw metadata and fold long output.
- `work-tree` — the footer counts jobs with Down guidance, and Down on an empty prompt shows background jobs in the combined tree beside subagents.
- `jobs-hub` — Alt+J opens the full-screen Background Jobs hub with running jobs first, retained finished jobs, timing, command, output preview, keyboard navigation, and `x` cancellation.

## How to get to it (user POV)

- Ask the agent to run a long shell command in the background in interactive or print mode.
- Press Down on an empty prompt to open the combined subagent/background-job tree.
- Press Alt+J (or Enter on a tree job row) to open the Background Jobs hub; use `j`/`k` or arrows to navigate and `x` to cancel a running job.
- Use `--print` for the headless settlement path.
- Set `OMPIG_PRINT_BG_WAIT_CEILING_MS` in the environment to change the print-mode wait ceiling.

## Driving it with scripts/smoke-test-background-tasks.py

Preconditions: baseline build and Doctor from `../SKILL.md`; no provider login or network beyond loopback.

- Action: run `python3 scripts/smoke-test-background-tasks.py ./bin/ompig-slim`.
- Observable result: the harness prints `background bash: immediate receipt, completion notification follow-up, print-mode wait, side effect`, the loopback model receives the background receipt and then a turn containing `background-task-notification`, and `bg-proof.txt` contains `done` in the isolated working directory.

## Gotchas

- Do not drive the operator's real profile; the harness owns its temporary `HOME`, `PIG_HOME`, and `OMPIG_SLIM_CODING_AGENT_DIR`.
- A foreground timeout is still a kill, not automatic background promotion; the smoke deliberately passes `run_in_background`.
- Completion notification is asynchronous. Assert the follow-up request and final side effect through the harness rather than a fixed sleep.
- Finished jobs expire from the footer tree after the same short TTL as subagents, but they must remain visible in the Background Jobs hub. Long-running fixture jobs and held subagent streams must outlive slow recorded interaction paths.
- Enter in the Jobs hub intentionally does not open a nested inspector; proof should assert that navigation stays in the hub.
