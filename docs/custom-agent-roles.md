# Custom agent roles

Custom model roles can have two agent-facing attributes in `modelTags`:

- `subagent`: whether the root agent may see and spawn the role through
  `new_subagent`.
- `systemPrompt`: the role-specific system prompt, either inline text or a path
  to a prompt file.

These attributes are configuration, not interactive prompt editing. Edit the
settings JSON and prompt files directly, or ask the root agent to make those
file edits. The TUI only toggles `subagent`; it does not edit prompt text.

## Example: a research role

Store a prompt such as `~/.pi/agent/prompts/research-system.md`:

```markdown
You are @research, a read-only research subagent.

Investigate primary sources before repository folklore. Report concise findings
with exact file paths or source URLs. Do not edit files, run destructive
commands, or implement the change yourself.
```

Configure the role in `~/.pi/agent/settings.json` or a trusted project's
`.pi/settings.json`:

```json
{
  "modelRoles": {
    "research": "opencode-go/muse-ember-1.1-free:max"
  },
  "modelTags": {
    "research": {
      "name": "Research",
      "color": "accent",
      "subagent": true,
      "systemPrompt": "~/.pi/agent/prompts/research-system.md"
    }
  }
}
```

`systemPrompt` resolution is:

1. an existing file path supplies the file contents;
2. any other nonempty value is literal prompt text.

Relative paths belong to the settings layer that authored them: project
settings resolve them against the project root, while global settings resolve
them against the global agent directory. This keeps a checkout from redirecting
a global role at checkout-controlled content. Prefer an absolute or `~/` path
when one prompt file is shared across projects.

Project settings layer over global settings field by field, like the other
`modelTags` properties. A project can therefore override only `subagent` or only
`systemPrompt` while inheriting the rest.

## Subagent visibility

`@task`, `@smol`, and `@slow` are visible by default. Set `subagent: false` on
one of those tags to hide it. A custom role becomes visible only when its tag
has `subagent: true`.

In `/model` → Roles, `Shift+S` toggles this bit for the highlighted role and
persists it to the project layer when that layer owns either the role assignment
or an existing visibility override; otherwise it writes the global layer.
Visible roles carry a `subagent` marker in the Roles list. The next rebuilt
`new_subagent` schema includes exactly the visible roles in its `role` enum.

## Prompt application

When the root session switches to `@research` (for example with Alt+P or
`--model @research`), the configured prompt replaces the ordinary base system
prompt for subsequent turns. Tool declarations, context files, skills, and
append-text resources still apply.

When the root agent spawns `new_subagent` with `role: "@research"`, the child
also uses that prompt. Subagent construction retains the operational scaffolding
needed for a child session (identity, environment, worktree boundary, and final
result contract); the configured prompt is the role body rather than being
treated as a vague style hint.

Write the prompt as a complete role contract. If the role must remain read-only,
say so explicitly; model-role configuration does not itself restrict tools. Use
the `tool` argument of `new_subagent` or an agent type's `tools` frontmatter for
tool restrictions.

## Agent configuration workflow

A root agent asked to create such a role should:

1. read this document from the repository rather than guessing the schema;
2. ask for or infer the role name, model selector, purpose, and whether the role
   is read-only;
3. write the prompt file in the chosen agent directory or project;
4. edit the appropriate settings JSON, preserving unrelated keys;
5. set `subagent: true` only when the root agent should spawn the role;
6. report the exact files changed and the `@role` selector to use.

The role name must start with a letter and may contain letters, digits, `_`,
and `-`. References in chat, CLI selectors, and `new_subagent` use the `@` form,
such as `@research`; settings keys omit the `@`.
