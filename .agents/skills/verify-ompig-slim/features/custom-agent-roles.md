# Custom agent roles

Custom model roles can be exposed to the root agent for `new_subagent`, carry a role-specific system prompt, and become the root session role when the user cycles or selects them.

## Sub-features

- `role-prompt-startup` starts a root session in a custom role and uses its configured system prompt.
- `role-prompt-switch` switches the interactive root session to the custom role with Ctrl+P and rebuilds subsequent root turns with its prompt.
- `role-prompt-child` uses the same custom role prompt in a foreground `new_subagent` child.
- `role-subagent-toggle` toggles the role's persisted `subagent` visibility bit with Shift+S in `/model` Roles.

## How to get to it (user POV)

- Configure `modelRoles.research` plus `modelTags.research.systemPrompt` and `subagent` in an isolated profile.
- Start `ompig-slim --model @research` for a startup-role turn, or start in `@default` and press Ctrl+P until the footer shows `@research`.
- Ask the root agent to spawn `new_subagent` with `role: "@research"`.
- Type `/model`, open Roles, highlight the role, and press Shift+S.

## Driving it with the repository PTY/loopback harness

Preconditions:

- `./bin/ompig-slim` built from this checkout (`make build`) and Doctor passes.
- Python 3 available.
- The harness creates an isolated temp profile and loopback OpenAI-compatible provider. It needs no login or external network.

- **Startup root and child prompts.** Run `python3 scripts/smoke-test-custom-agent-role.py ./bin/ompig-slim`. The first proof launches print mode in `@research`, observes the custom prompt on the root provider request, drives `new_subagent`, and observes the same prompt on the child request. It prints `custom role schema, root prompt, child prompt, and goal built-in: OK`.
- **Interactive Ctrl+P root prompt.** The same command starts interactively in `@default`, sends Ctrl+P, waits for `@research`, submits a real prompt, and observes the role prompt in the root and child provider requests. It prints `interactive Ctrl+P root role prompt and child prompt: OK`.
- **Shift+S persistence.** The same command opens `/model` Roles in a PTY, presses Shift+S twice, and re-reads the settled `settings.json` while the app is running to observe `subagent` true and then false. It prints `model hub Shift+S persistence: OK`.
- **Proof.** Capture stdout under `../evidence/custom-agent-roles.txt` when recording manual verification.

## Gotchas

- The harness requires a freshly built binary; `make gate` and `go test` do not refresh `bin/ompig-slim`.
- Ctrl+P cycles only roles present in the fixture's `cycleOrder`; a missing role there is a fixture error, not proof that role cycling failed.
- The loopback provider asserts the provider-visible system prompt. Terminal footer text alone is not proof of prompt replacement.
- Do not reuse a profile between drives; each harness owns its temporary directory.
