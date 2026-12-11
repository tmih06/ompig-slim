---
name: pr
description: "Author, create, or revise a pull request using Markdown and the native gh CLI."
metadata:
  credits:
    skill: show-me
    author: Dex Horthy
    organisation: Humanlayer
    url: "https://github.com/humanlayer/skills/blob/main/plugins/show-me/skills/show-me/SKILL.md"
---

# Pull requests

1. **Scope:** Use the requested base branch, otherwise the remote default. Fetch it and inspect the shipping diff against its merge-base:

   ```bash
   git fetch origin <base>
   git diff "origin/<base>...HEAD"
   ```

   Keep unrelated working-tree edits out of the PR. Commit and push only when authorized. Describe what the branch ships, not pending plans.

2. **Evidence:** Follow the repository's completion gate when it defines one (the documented definition of done and required checks). Otherwise, run the checks the change can affect and record the exact command and observed result for each. Reuse passing checks for unchanged code, but re-run anything the final diff could invalidate. Report failures, skipped checks, and unavailable environments as blockers, never as passes. Add manual QA with expected outcomes only when useful.

2b. **Demo recording (mandatory, `vhs`):** Record the change with [VHS](https://github.com/charmbracelet/vhs) before opening or updating any PR, using `helpers/record-pr-demo.sh` (see Helpers below). Record the **after** state on this branch, and the **before** state on the base branch (e.g. a `git worktree` of `origin/<base>` with its own build) whenever the same tape can drive both — paired, labelled Before/After attachments are the comparison. Keep recordings **outside the repo** (the helper defaults to `$TMPDIR/ompig-pr-media/<branch>-<sha>/` and refuses in-repo output); **never commit** `.gif`/`.mp4`/`.webm`/`.mov` media (`.gitignore` blocks it, and `.tape` sources may be committed for reproducibility). Attach with GitHub media upload — `gh pr create --attach '<file>#<alt text>'` or `gh pr edit <n> --attach '<file>#<alt text>'` (repeat `--attach` per file; a `![Before](./before.gif)` reference in the body file is rewritten to the uploaded asset). If `vhs` is unavailable, or the change genuinely has no recordable surface, say so in Evidence as a blocker/skip with the reason — never claim a recording that does not exist. For driving the real app in a tape, follow the repository's verify skill (e.g. `.agents/skills/verify-ompig-slim/`) for isolated profiles and stable markers.

2c. **Glanceable body:** The PR must be reviewable at a glance. Order: one-line TL;DR → Demo (Before/After recordings, above the fold) → Added/removed diff → Evidence table → Merge Danger. No preamble, no wall of prose before the demo; details live in the evidence table and linked docs, not the opening screen.

3. **Body:** Follow the repository's PR template when one exists, keeping its required sections and adding any of the sections below that it lacks; otherwise use the template below as written. Explain the change, verification, and relevant risks and rollback. Use the user's domain language from `GLOSSARY.md` (or the per-context glossary that `GLOSSARY-MAP.md` points at). When the repository asks for agent attribution, record the actual tool and exact model identifier from the active session, one pair per contributor, and mark unavailable identities explicitly rather than guessing or using a generic AI-assistance footer.

4. **Submit only when asked:** Require passing checks and an authorized pushed branch. Write the finished body to a file outside the repository, such as `/tmp/pr.md`. Check `gh pr list --head <branch>` first. For a new PR:

   ```bash
   gh pr create --base <base> --head <branch> --title '<title>' --body-file /tmp/pr.md
   ```

   Match the repository's title convention, often `<type>(<scope>): <change>`. For an existing PR, use `gh pr edit <number> --body-file /tmp/pr.md`; add `--title` when the title needs updating. Never create a duplicate, push directly to `master`/`main`, or merge the PR yourself.

## Helpers

- `helpers/record-pr-demo.sh` — executable. Records one tape, or a Before/After pair, with `vhs` into a media directory outside the repo and prints the exact `gh --attach` commands for it. Run `helpers/record-pr-demo.sh --doctor` first (read-only: checks `vhs`, `ffmpeg`, and `gh --attach` support, with install hints).

  ```bash
  # one recording (after state)
  .agents/skills/pr/helpers/record-pr-demo.sh --tape path/to/demo.tape --label "After"

  # compare: same tape (or two tapes) on base and branch, attached as a labelled pair
  .agents/skills/pr/helpers/record-pr-demo.sh --before base.tape --after after.tape
  ```

  Tape contract: the tape contains an `Output <name>.gif` line; the helper copies the tape into the media dir, rewrites `Output` to the absolute media path, and records there. Reference the result from the PR body file as `![After](./after.gif)` (placed next to the body file, or simply use the printed `gh pr edit --attach` command, which appends it). Media stays in `$TMPDIR/ompig-pr-media/<branch>-<sha>/` — outside the repo, surviving cleanup of scratch worktrees.

Done: the body matches the final shipping diff and observed evidence, every template placeholder is resolved, any required attribution records the observed tool and model or marks those identities unavailable, and unrelated edits remain untouched. Do not open a second PR for the same branch.

## Body template

````markdown
## Summary

<one-line TL;DR: what changed and why it matters, in plain domain language>

## Demo

![Before](./before.gif)
![After](./after.gif)

<recorded with vhs via helpers/record-pr-demo.sh, attached with gh --attach; never committed. If only one recording exists, keep the matching label and say why the other is missing.>

## Added / removed

```diff
- Previous behavior or capability
+ Replacement behavior or capability
```

## Evidence

| Check | Result |
|---|---|
| `<exact command>` | <pass/fail/skip + observed output> |
| Demo recording | <before/after vhs attachments, or the blocker if none> |

**Before:** <output on the base branch>
**After:** <output on this branch>

## Merge Danger

**Door:** <one-way or two-way>

<optional: description>

**Blast Radius:** <one-word description>

**Rollback:** <how to undo, or why none exists>

<optional: potential ramifications of merge>
````

## Sections

Skip all preambles and keep prose brief.

### Summary

One line, plain domain language: what changed and why it matters. The visual proof lives in Demo (the vhs Before/After recordings) — do not bury the demo under explanation. A diagram, tree, or pseudocode sketch is welcome *in addition* when it makes a non-visual change graspable at a glance, placed next to the short text it supports:

```text
on(save)
  if content is unchanged
    return cached result
  write new content
  return fresh result
```

- Show runtime control flow as a call tree:

```text
submitForm
  createSession
    persistPrompt
    launchAgent
  navigateToSession
```

- Show UI structure as a component tree, including state and module boundaries that matter:

```text
<SessionPage> (apps/example/src/routes/session.tsx)
  useSessionEvents()
  <SessionToolbar>
    <RunSkillButton> (packages/ui)
```

- Show file responsibility or a broad refactor as a shallow file tree:

```text
src/
├── commands/       # parses user actions
├── sessions/       # owns session state
└── transport/      # sends API requests
```

- Show component interaction, control flow, or data flow with Mermaid:

```mermaid
sequenceDiagram
    participant User
    participant UI
    participant Daemon
    User->>UI: choose command
    UI->>Daemon: send expanded prompt
    Daemon-->>UI: stream result
```

- Use `diff` when the point is what changes and the surrounding shape already exists. Match the diff shape to the topic.

For a component change:

```diff
 <SessionPage>
   useSessionEvents()
   <SessionToolbar>
+    <RunSkillButton />
   <SessionTimeline>
+    <SkillResultCard />
```

For a file-layout change:

```diff
 src/
 ├── commands/
+│   └── show-me.ts       # expands the slash command
 ├── sessions/
-└── transport.ts
+└── transport/
+    ├── client.ts
+    └── stream.ts
```

For a call-tree or call-stack change:

```diff
 submitForm
   createSession
     persistPrompt
+    expandSkillMention
     launchAgent
-  navigateToSession
+  navigateToSession
+    subscribeToEvents
```

For a state or control-flow change:

```diff
 on(save)
-  write content
+  if content is unchanged
+    return cached result
+  write new content
+  invalidate cache
```

- Show the whole block when most of it is new, when omitted context would hide ownership or order, or when the user needs a copyable target shape:

```ts
function expandSkill(command: string): string {
  const skillName = command.slice(1);
  return `use the ${skillName} skill`;
}
```

#### Guidance

Place each visual next to the short text it supports. Keep only the calls, files, props, states, and boundaries needed to answer the user's current question or the options to resolve the current discussion point.

You may use one of these, you may use several, it is unlikely you will use all of them. Use your judgement and don't overwhelm the user. For a behavior-only change, put the detailed before and after in Added / removed instead of repeating the diff here.

### Added / removed

Use a fenced `diff` block to describe the shipping change in plain language. Pair each `-` line describing removed or previous behavior with a `+` line describing its replacement. Use standalone `+` or `-` lines for genuinely one-sided changes; do not invent prior behavior. Summarize behavior or capabilities, not file counts, line counts, or raw code hunks. GitHub highlights additions green and removals red.

### Evidence

Concrete evidence that the change works. Start with the vhs Before/After demo (step 2b), then checks as a table of exact command → observed result. Screenshots are S-tier - when the environment is set up for it and the change is visual; a `vhs` recording is the terminal equivalent and is mandatory for this repository. Execution-based evidence is A-tier. Test results, console output. Show the exact test that now fails and passes, using pseudocode. Record failures and unavailable environments (including a missing `vhs`) as blockers, never as passes. Manual QA is optional; list expected outcomes when included.

### Merge Danger

Describe whether it's a one-way or two-way door. You can walk back through two-way doors, but not one-way doors. A PR that is cheap to roll back is lower risk. Changes that involve destructive actions or hard-to-reverse decisions are one-way doors.

The blast radius is the potential impact or scope of the changes introduced by this PR. Consider all possibilities. Examples are layout shift, breakages for consumers, mobile responsiveness, etc.

State the concrete rollback path, or why none exists. A one-way door still needs a recovery plan, such as restoring from backup or rolling forward.
