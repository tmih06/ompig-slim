# Decision log — whole-codebase refactor

Goal: untangle the codebase in one pass so a typical change lands in one
place, every import is reasonable, and as few special cases remain as
possible — with intended behavior unchanged.

How to read this file: (1) Step 1 choices (Comments / Tests additions),
(2) scope and inventory facts, (3) the full problem list from Step 2, each
problem stated as "should these pieces change together?" evidence, then
(4) Step 3 redesign fixes, each fix written above the problems it solves,
then (5) remaining special cases and behavior-preservation evidence from
Step 5. This file is updated as work proceeds, not only at the end.

## Step 1 — optional additions (awaiting user choice)

Besides untangling the codebase, the refactor may also do:

| Addition | What it does |
| --- | --- |
| **Comments** | Remove comments that only restate the code. |
| **Tests** | Remove tests that wouldn't catch a real bug, and fix the ones that fail without one. |

Only the chosen additions will be done. No code changes happen until the
full problem list (Step 2) exists.

## Scope and inventory (verified 2026-12-11, HEAD 9e017b8)

- Own Go code: 127 files, 26,311 lines (`cmd/`, `internal/`, `prompts/`,
  `extensions/herdr/`). Largest own files: `internal/workdesk/workdesk.go`
  (1075), `internal/selfupdate/selfupdate.go` (757),
  `internal/broker/client.go` (664), `internal/workdesk/resident.go` (598),
  `internal/nightshiftworker/link.go` (557),
  `internal/contextprune/prune.go` (480), `internal/goalext/extension.go` (432).
- Vendored PiG runtime: `vendor/github.com/MichaelKinsy/PiG/`, 6,130 Go
  files. Per AGENTS.md this tree is maintained source with local patches,
  not generated output; `go mod vendor` must never be run. Refactor scope
  decision: own code is the primary target; vendor is in scope only where
  an own-code special case or duplicated link originates at the boundary
  (e.g. a PiG helper copied into own code, or an own test guarding vendor
  behavior with no own owner). Wholesale PiG restructuring would diverge
  from upstream and is out of scope for this pass.
- Own packages (15): agentstate (+ext), broker, configroot, contextprune,
  devinstream (test-only package, no implementation files), goal, goalext,
  loopguard, modelauthor, modelcontext, nightshiftworker, privatefs,
  selfupdate, streamingrules, workdesk. Plus `prompts/` (embedded
  `system.md`) and `extensions/herdr/` (separate Go module).
- Import graph (own → own): `cmd/ompig-slim` is the composition root and
  imports nearly every internal package; `workdesk` and `nightshiftworker`
  import PiG durable + broker; `broker` imports PiG `ai` +
  `internal/privatefs`; `configroot` and `privatefs` import nothing own.
  No own package imports `cmd` (per AGENTS.md convention).
- Churn hotspots (last 6 months, own code): `internal/broker/client.go`
  (16), `internal/goalext/extension.go` (13), `internal/workdesk/workdesk.go`
  (12), `internal/broker/remote_store.go` (10), `internal/selfupdate/selfupdate.go`
  (9), `internal/broker/vault.go` (9). Vendor hotspots overlap the same
  features (`internal/codingagent/*`, `coding/session.go`), i.e. several
  features already change on both sides of the boundary.
- Quality gate exists and is strict (`make gate`, golangci-lint + semgrep
  slop rules + ratchet, learned rules in AGENTS.md). Findings that the gate
  already enforces mechanically are not re-reported as refactor problems
  unless the code currently violates them.

## Step 2 — problem list

Pending synthesis of the six-way subagent fan-out launched 2026-12-11
(wiring/config, broker, workdesk/durable, extensions, selfupdate/vendor,
tests/comments classification). Anchor findings already verified by the
lead agent and to be confirmed/placed by the fan-out:

- `internal/configroot/configroot.go:19` reimplements PiG's internal
  `configroot.Resolve`/`ExpandHome`
  (`vendor/github.com/MichaelKinsy/PiG/internal/configroot/configroot.go:42`)
  including tilde expansion and the `~/.pi` default. PiG's copy is in an
  `internal/` tree ompig-slim cannot import, so the copy is forced today —
  but nothing in own code states the lockstep requirement beyond one
  comment, and own callers additionally split between `configroot.Dir()`
  (`internal/agentstate/agentstate.go:66`, `internal/selfupdate/selfupdate.go:688`)
  and PiG's public `coding.ConfigRoot()`/`coding.DefaultAgentDir()`
  (`cmd/ompig-slim/main.go:54,74,102,142`). Hidden link + needless link
  candidate: two ways to name the same root.
- `internal/devinstream/` contains only `session_test.go` (2 tests, green
  under `go test ./internal/devinstream/`): an own-repo test package with
  no own implementation, guarding vendored Devin transport behavior.
  Ownership when PiG changes is unstated. Surplus/hidden-link candidate.
- `internal/modelcontext/modelcontext.go` (whole package, ~2 KB) exposes
  two entry points for one fact — interactive `Extension` and
  `DurableExtension` — sharing only the `description()` string. Shallow
  module candidate, fed by two registration sites that must change together.
- `internal/broker/remote_store.go` implements PiG's credential-store
  interface largely as one-line delegations to `read`/`modify`/`operation`
  helpers; several public methods add no translation. Wrapper/surplus
  candidate (to be judged against the adapter-boundary benefit).
- Discarded-error sites beyond the gate-blessed cleanup pattern, e.g.
  `internal/streamingrules/rules.go:147` (discarded type assertion),
  `internal/streamingrules/load.go:23,96,98` (discarded map assertion and
  embed reads), `internal/loopguard/guard.go:150,157` (discarded
  `json.Marshal` errors), `internal/workdesk/inbox.go:18` (discarded
  decode error). Special-case candidates: each may be a deliberate
  "no information in failure" choice or a swallowed failure.
- Non-test `time.Sleep` exists only at
  `internal/selfupdate/replace_windows.go:100` (Windows replace retry —
  likely a genuine external constraint). Test sleeps/polls are widespread
  (see tests/comments audit).

### Step 2 evidence — extensions slice (subagent audit received)

Hidden links:

- `cmd/ompig-slim/main.go:134-156` factory order is load-bearing: loopguard
  (`internal/loopguard/verify.go:100`) suppresses its nudge when
  `event.Continue` is already set, goalext
  (`internal/goalext/extension.go:151-161`) never checks it; reordering
  factories silently changes which nudge wins. Same hook, two policies.
- `internal/loopguard/guard.go:67-104` and
  `internal/streamingrules/extension.go:106-139` both append turn-end drafts
  to `event.Entries`; which steer the model reads first depends on the
  registration order above. Undocumented convention.
- Tool-name vocabulary duplicated with no registry: constants only in
  `internal/loopguard/guard.go:23-25`; bare `"grep"`
  (`internal/loopguard/failures.go:40,57`), `"bash"/"powershell"`
  (`internal/loopguard/verify.go:96`), `"wait"` (`guard.go:133`), `"read"`
  (`internal/contextprune/prune.go:235,276`), `"bash"`-only
  (`internal/modelauthor/extension.go:55`). A PiG tool rename means hunting
  four packages.
- Codemode nesting handled three ways: loopguard unpacks `NestedCalls`
  (`internal/loopguard/failures.go:101-110`, `thrash.go:124,132-144`,
  `verify.go:51-63`); streamingrules returns nil for codemode
  (`internal/streamingrules/rules.go:168-169`); contextprune sees only
  top-level calls (`internal/contextprune/prune.go:230-276`). One vendor
  shape decision made (or not made) in three places.
- `internal/modelcontext/modelcontext.go:19-50` (interactive) vs `:53-64`
  (durable) are hand-parallel implementations sharing only `description()`
  (`:10-12`); registrations at `cmd/ompig-slim/main.go:136` and
  `internal/workdesk/workdesk.go:438`. The other five extensions have no
  durable counterpart (`workdesk.go:438-445` installs only modelcontext and
  nightshiftworker), so durable runs silently lose them.
- Goal transaction boundary is the goalext mutex
  (`internal/goalext/extension.go:30`, taken at `:47,84,152,163`), not the
  tracker (`internal/goal/goal.go:61` locks per-method). Compound
  operations (create+send+drop-on-failure `:87-99`) are atomic only because
  the extension serializes them; the promised RPC callers
  (`internal/goal/goal.go:3-4`) do not exist.
- Loopguard's five files are one concept split by eviction policy; only the
  closure at `internal/loopguard/guard.go:53-114` knows reset/ordering
  (`OnAgentStart` resets all `:60-62`; non-completed turn resets only the
  loop streak `:71`; verify sees completed turns only `:79`; thinking fires
  only on the error branch `:72-78`). Editing a reset rule means editing the
  integrator, not the owner.
- Streaming-rules identity is the filename (`internal/streamingrules/load.go:99`):
  precedence nearest-first dirs → agentDir → embed (`load.go:46-70,95-100`),
  first-wins via `seen` including disabled rules blocking builtin fallback.
  Renaming a builtin must co-change `testdata/builtin-cases.json`, settings,
  and `scripts/smoke-test-streaming-rules.py:18-51`. All 34 builtins repeat
  whole `scope:` strings (10× identical Go scope, 7× JS/TS).
- `internal/agentstate/ext/ext.go:196-214` hand-copies `agentstate.Document`
  fields; a new Document field is silently empty until ext is edited.

Needless links:

- Copy-identical `notify` at `internal/goalext/extension.go:405-412` and
  `internal/modelauthor/extension.go:94-100`; goalext adds near-copies
  (`presentGoal` diverging to `fmt.Println`, `updateGoalWidget` called
  manually at seven sites `:65,103,109,115,124,133,141,148`). Every extension
  re-invents mu + state + publish-after-mutate.
- Five different collapse-whitespace/truncate helpers: `summarize`
  (`internal/loopguard/guard.go:225-232`), `normalizeBlocker`/`blockerIdentity`
  (`internal/goal/goal.go:211-223`), `summarizePattern`
  (`internal/streamingrules/poke.go:55-64`), `oneLine`
  (`internal/agentstate/ext/ext.go:294-304`), `cleanName`
  (`internal/modelauthor/author.go:52-57`); path extraction likewise
  (`internal/loopguard/verify.go:146-155` vs `failures.go:48-63` vs
  `prune.go:269`).
- Loopguard parses the same turn three times per event (`guard.go:79-84`):
  `byID` result map rebuilt at `failures.go:66-68`, `thrash.go:91-93`,
  `verify.go:41-43`; `assistantToolCalls` (`verify.go:166-177`) exists but
  `guard.record` re-inlines it (`guard.go:124-131`). Root of the codemode
  triplication above.
- `internal/agentstate/ext/ext.go:18,66` takes concrete `*agentstate.Publisher`,
  forcing temp-dir test seams; factory shapes inconsistent (five
  `func(api) error` vs streamingrules `Extension(agentDir)` `extension.go:57`
  vs agentstate `Extension(publisher) ExtensionFactory` `ext.go:18`).

Surplus:

- `internal/goal` (232 lines) has exactly one production caller (goalext);
  `StatusDropped` (`internal/goal/goal.go:22`) never assigned. Dead goal
  accounting: `TokenBudget` only ever `0` (`extension.go:87`), `TokensUsed`
  (`goal.go:43`) never incremented, `TimeUsedSeconds` (`goal.go:44`) never
  read/written, `ID`/`CreatedAt`/`UpdatedAt` maintained but never rendered;
  `Resume`'s `restart` invariantly true on success (`goal.go:116-130`) making
  `extension.go:338-341` unreachable.
- Contextprune `policy`/`register` layer (`prune.go:37-44,64-68`) varies only
  in tests (`prune_test.go:34,54,125,162,203`); duplicates the constants at
  `prune.go:24-32`. No config caller exists.
- Streaming-rules fields `ASTCondition`/`Question`/`Globs`/`Agents`/
  `RepeatMode` (`rules.go:44-48`) parsed only to be rejected (`:91-93`);
  `LegacyTrigger` (`:41,86`) used by zero of 34 builtins; `interruptMode`
  `"always"`/`"tool-only"` collapse to one bool (`:105`), all builtins `"never"`.
- Test-only seams in production types: `extensionWithTracker`
  (`internal/goalext/extension.go:27-29`, `internal/agentstate/ext/ext.go:22-28`),
  `beatEvery` (`ext.go:78-79`, set only in `ext_test.go:279,289`).

Special cases (extensions slice):

- Prose-sniffing failure classification `internal/loopguard/failures.go:23-46`
  (exact PiG error-prose prefixes): necessary today (no error codes),
  removable only at vendor boundary with structured error codes.
- `failureTarget` grep default `"."` (`failures.go:56-63`), `stripIntent`
  OMP key stripping (`guard.go:208-221`), all-`wait` streak reset
  (`guard.go:133-145`): necessary OMP-port facts, wrong layer — belong in
  one normalization layer.
- Embed loader discards errors (`load.go:96-98`) while disk path warns:
  removable inconsistency (one loader). `rules.go:193` discarded
  `path.Match` and loopguard `json.Marshal` discards (`guard.go:150,157`)
  are safe-but-silent.
- Swallowed goalext cleanup errors (`extension.go:92,96,155,344,354`):
  best-effort is necessary, silence is not — join/log.
- Modelauthor powershell asymmetry (`extension.go:55` bash-only vs loopguard
  `verify.go:96`): removable inconsistency; per-vendor regexes and the
  329-line `rewrite.go` scanner are necessary.

Candidate redesigns from this slice: (R1) one shared turn/tool-call
normalization layer + extension boundary helpers (notify/UI/one-line/
draft-append/Continue arbitration); (R2) collapse speculative layers and
delete dead state (goal into goalext, contextprune policy, agentstate test
seams); (R3) unify streaming-rules loading into one error-returning path
for disk and embed, derive builtin scope/interrupt defaults instead of
repeating them in 34 files.

### Step 2 evidence — workdesk / nightshiftworker slice (subagent audit received)

Headline: `workdesk.go` (1075 lines) changes for ≥6 reasons (CLI parsing
`:133-230`, assignment persistence `:54-79,634-686`, execution host
`:403-485`, one-shot orchestration `:487-559`, control decoding `:561-604`,
events writer/conversion `:716-983`, status/receipts `:688-713,999-1075`);
`resident.go` likewise mixes summarising, path resolution/seeding, the
control watcher, and the phase runner.

Hidden links:

- Input-entry kind copied: `inputEntryKind = "ompig.input"`
  (`workdesk.go:44`) duplicated at `nightshiftworker/question.go:21`,
  "is this an input?" check duplicated (`workdesk.go:916`, `question.go:148`).
- Two `controlMessage` types, one wire format: `workdesk.go:561-568` vs
  `nightshiftworker/link.go:65-70`, encoded `link.go:459`, decoded
  `workdesk.go:577`; mismatch is silent (`json.Unmarshal` tolerance).
- Seq/request-ID convention at four sites: `resident.go:48`, offset fallback
  `resident.go:359`, `parseControlSeq` `resident.go:52`, `HighestControlSeq`
  `inbox.go:10` (sole caller `link.go:131`), link dedup `link.go:452`.
- Events-offset convention unowned: `Result.EventsOffset` (`workdesk.go:93`)
  is a bare `os.Stat` size (`resident.go:132-139`); link independently defines
  line-end offsets (`link.go:54,388-404`).
- State filenames as duplicated literals: events/control defaults
  (`resident.go:23-24` = `nightshiftworker.go:21-22`); `"session.sqlite"`
  (`workdesk.go:607,691`, `inspect_storage.go:13`, `link.go:258,266`);
  `"job.json"` (`workdesk.go:636,676`, `link.go:257`); `"owner.lock"`
  (`workdesk.go:281,349`, `link.go:508`). Rename breaks link `signature()`
  (`link.go:253-272`) silently.
- Events-path resolution ×3, inconsistently: `resolveEventsPath`
  (`resident.go:122-131`), `eventsFileOffset` (`resident.go:132`), link guess
  `defaultEventsPath` (`link.go:121-126`, cannot see `job.EventsFile`) +
  ack-reset compensations (`link.go:226,301-302`).
- "Which durable commands need credentials" as string lists ×3:
  `cmd/ompig-slim/main.go:39` (negated), `cmd/ompig-nightshift-worker/main.go:41`
  (positive), command table `workdesk.go:155-175`.
- Stop correctness depends on event-writer side effect: `busy` is
  `toolRunning` (`workdesk.go:479`), map updated before dedup check
  (`workdesk.go:837-846`), rebuilt only because `sync` replays from 0
  (`:794-822`). Reordering breaks "finish the running tool" (`resident.go:241`).
- Duplicated receipt/usage assembly (`workdesk.go:526,546-549` vs
  `resident.go:406-415`), `UsageReport` literals ×3 (`workdesk.go:948,989,1067`),
  two diverged JSON diagnostic encoders + dedup (`resident.go:337-349`,
  `link.go:171-183`).

Needless links:

- Link re-stats workdesk storage layout itself (`link.go:253-272,508`)
  instead of using the stable `Inspect` API (N1); link manipulates `Result`
  JSON via untyped maps/literal keys (`link.go:294-340`) — tag rename silently
  starts uploading full events (N2).
- Whole `Extension` passed where only `Project`/`ID` used; `Inspect` passes
  `ext.ID` as the selection "flag" (`workdesk.go:1031`, `extensions.go:111`,
  `workdesk.go:688,327`) (N3).
- 11-parameter `runResident` (`resident.go:434-448`) copied into a struct;
  same pattern `runOneShot`, `buildTurnResult`, `startControlWatcher` (N4).
- `workdesk.go:438` unconditionally installs `modelcontext.DurableExtension()`
  before `ext.Build` (`:441`): stable host imports sibling feature (N5).
- Test-only reverse edge: `internal/workdesk/asklead_test.go:23-25` imports
  nightshiftworker — no fake extension possible (N6).
- `CommittedReader` (`extensions.go:40-46`) exposes raw PiG store to
  `question.go`/`progress.go:187-196` (N7).

Surplus:

- `Extension{ID, Build?, Project?}` (`extensions.go:20-25`) has exactly one
  non-zero value (`nightshiftworker/extension.go:16`) and one zero value;
  `validateExtensionContract` permits ID-with-neither-func no-op pin (S1).
  `Projection` generic machinery (reflective `canonicalResultKeys()` per
  encode, `extensions.go:138-171`) serves one key `{"progress": …}` and one
  status `"question"` (S2).
- `controlMessage.ID` plumbed end-to-end then never read (`link.go:56,459`,
  `workdesk.go:563`, asserted only `control_test.go:105`; `admit`
  `resident.go:351-375` dedups by seq) (S3).
- Test-only seams: `eventFile` interface (`workdesk.go:716-719`), link
  `look/backoffMin/backoffMax` (`link.go:79,114-115`), watcher diagnostics
  hardcoded `os.Stderr` in prod (`resident.go:268`) (S4). Stale comment
  `workdesk.go:684-686` (S5). `Run` pass-through doubling status path vs
  `Inspect` (S6). Verified NOT dead: `enable` upgrade path, `HighestControlSeq`,
  `Inspect`, `RunWithExtension` (single prod callers each).

Special cases: necessary per `docs/durable.md` — torn-line truncation
(`workdesk.go:758,866`), receipt-after-sync (`:526`, `resident.go:406-409`),
deterministic seq IDs (`resident.go:351-375`), `pi.user` fallback
(`workdesk.go:916`, `question.go:148`), once-per-error diagnostics, link
ack resets (compensating H6), token hygiene (`link.go:108-110,411-445`),
1 MiB truncation (`link.go:388-404`), 15 s catalog refresh
(`workdesk.go:413-420`), fsync/lock/immutable assignment. Removable:
swallowed usage error ×2 (`workdesk.go:546`, `resident.go:414`); malformed
control lines dropped *and consumed* (`workdesk.go:590-595`,
`resident.go:324`); `eventsFileOffset` absent=unreadable=0
(`resident.go:132-139`); `inputRequestID` decode→`""` (`workdesk.go:899-908`);
`Advance` discards sync errors (vendor-boundary, `workdesk.go:780-789`);
stop-line nil-convention semantics (`workdesk.go:512`, `resident.go:308-312`);
`--help` hijack + asymmetric path absolutisation (`workdesk.go:146-150,163,183-191`);
`sameAssignment` excludes `EventsFile` (`workdesk.go:66-76`).

Candidate redesigns: (1) one workdesk-owned state/wire contract consumed by
the link (filenames, `ResolveEventsPath`, `InputEntryKind`, single
`ControlMessage` codec, seq helpers, shared diagnostics); (2) split
`workdesk.go` by reason-to-change, one receipt builder, dependency bundle;
(3) shrink extension contract to the one real pin with typed projection,
`workdesk.BrokerRequired(args)` centralising dispatch knowledge.

### Step 2 evidence — tests/comments classification (subagent audit received)

Inventory: 67 test files, 321 `Test*` functions, 5 benchmarks, exactly one
`t.Skip` (`internal/selfupdate/artifact_test.go:20`, unsupported GOOS/GOARCH
in a helper). Dominant kind is behavior/fixture (real servers, stores,
sessions, processes); only two files are implementation-mirror-dominant
(`internal/broker/file_retry_test.go`, `internal/selfupdate/ui_test.go`)
plus one mixed (`internal/streamingrules/poke_test.go`).

Weak tests (the Step 1 "Tests" addition would target exactly these):

- `prompts/prompts_test.go:77` `TestSystemIsStable` asserts
  `System() == System()` on a package var computed once
  (`prompts/prompts.go:22,26`) — cannot fail.
- `internal/selfupdate/ui_test.go:141` log-only branch asserts nothing
  (`t.Logf`); sibling `TestBannerMatchesTheStartupMark:54` goldens the
  *vendored* `coding.StartupMark`, overlapping own banner test at `:97`.
- `internal/broker/file_retry_test.go:30,58` re-derives backoff from impl
  constants — breaks on tuning, not on behavior change (infinite-retry
  guard part is behavioral).
- `internal/streamingrules/poke_test.go:48` asserts exact 157-rune
  truncation of private `summarizePattern` (mirror; sibling poke test is
  behavioral).
- Sleep-and-hope (3): `internal/workdesk/workdesk_test.go:99` (400 ms,
  not synchronized on watcher consuming the control line),
  `internal/nightshiftworker/link_test.go:226` (300 ms negative wait),
  `internal/nightshiftworker/link_path_test.go:40` (300 ms in fake
  controller). Remaining 18 `time.Sleep` sites are poll-with-deadline or
  deliberate fake blockers — acceptable patterns.
- Near-duplicate scenarios: settings-conflict choreography ×4
  (`internal/broker/broker_test.go:195`, `remote_sync_regression_test.go:117,144,183`);
  broker-refresh at two layers (`vault_test.go:203`,
  `remote_sync_regression_test.go:42`); snapshot-sharing counted 3 ways
  (`remote_latency_test.go:79`, `remote_metadata_test.go:66`,
  `remote_account_metadata_test.go:14`); loopguard non-steer scenarios
  (`integration_test.go` vs `deterministic_integration_test.go`).
- Duplicated test helpers: private-path assertions with *diverging*
  semantics (`assertPrivatePath` = exactly `0700` at
  `internal/broker/private_dir_unix_test.go:10` vs no-group/other-bits at
  `internal/workdesk/private_dir_unix_test.go:15`); session loopback
  fixtures re-implemented per package (`goalext/session_fixture_test.go:41,124`,
  `loopguard/integration_test.go:28`, inline copy
  `loopguard/verify_thrash_test.go:161`, `workdesk/workdesk_test.go:24,71`,
  `devinstream/session_test.go:107`); fake extension APIs ×3 (`captureAPI`,
  `recordingUI`, `captureContextAPI`); tempdir writers under 4 names.
  Well-shared contrast: broker `testClients`/`delayedBroker` single copies.
- Cross-test hidden couplings: agent-state wire shape defined 3× (impl
  `agentstate.go:35`, test literals `agentstate_test.go:245`,)
  herdr copy `extensions/herdr/state.go:15,31` — justified (separate
  module) but `HeartbeatAfter`/`staleAfter` duplicated); broker routes as
  literals both sides (`/v1/snapshot` interceptor written twice);
  `settings.json` literal vs `SharedFiles` (`server.go:27`); broker env-var
  literals bypassing exported consts (`login.go:39,43,47` vs
  `cmd/ompig-slim-broker/main.go:51,53` + tests); self-update archive layout
  re-spelled in tests; SSE/`models.json` fixtures copy-pasted in 4 packages;
  Devin field numbers only at `devinstream/session_test.go:28`.

Comments (own non-test Go: 1,384 lines / 544 blocks; broker 406, workdesk
157, herdr 147, selfupdate 144 dominate): bulk is why/contract/platform
knowledge to KEEP (e.g. `cmd/ompig-slim/main.go:50,90`,
`internal/privatefs/privatefs_windows.go:66,83,202`,
`internal/broker/discover.go:25`). Restating class is small and specific:
unexported field glosses (`agentstate.go:103,107,109`, `ext.go:14`,
`herdr.go:92,347`) + signature paraphrases (`agentstate.go:64,77,146,202,308`,
`privatefs_unix.go:7,15,20`). Caveat: several are exported-identifier doc
comments where Go convention/lint may require presence.

### Step 2 evidence — wiring/config slice (subagent audit received)

Hidden links:

- Three+ config-root resolvers with divergent `PIG_HOME` semantics:
  `internal/configroot/configroot.go:19` (agentstate/selfupdate), PiG internal
  `configroot.Resolve` (unimportable), panic-only `coding.ConfigRoot()`
  (`main.go:54`), herdr hand copy (`extensions/herdr/herdr.go:272`). Worse,
  `coding.DefaultAgentDir()` ignores `PIG_HOME` (doc at `services.go:383`
  claims `$PIG_HOME/agent`, impl `settings.go:1845` uses
  `OMPIG_SLIM_CODING_AGENT_DIR` else `~/.pi/agent`): setting only `PIG_HOME`
  silently splits the profile. ~20 smoke scripts set the env triple together.
- Agent-state wire schema mirrors diverge: herdr `staleAfter` has no +1s grace
  (`extensions/herdr/state.go:32` vs `agentstate.go:61`); `oneLine` caps 160
  (`ext.go:299`) vs 120 (`state.go:103`); Windows-safe read vs plain `ReadFile`.
- Atomic-publish ×3 with three durability contracts: `agentstate.go:242`
  (no sync), `broker/server.go:237` (file sync, no dir sync),
  `workdesk.go:656` (chmod+file sync+`SyncDir`). `privatefs` has no
  atomic-write helper despite AGENTS/semgrep assigning it that ownership.
- Broker predicate ×2 (`main.go:38` vs worker `main.go:41`) — same finding as
  workdesk H7, confirmed from both sides.
- Pre-PiG claim order in `main()` is convention only (`main.go:53,64,74,102,115,130`):
  no claims/needs-broker/needs-staged-SDK table; swapping blocks compiles.
- Base prompt policy in three places: `prompts/system.md`, hardcoded string
  `workdesk.go:449`, nightshift restatement `nightshiftworker/extension.go:55`;
  model-identity wording is a substring contract for 3 smoke scripts.
- Durable registration two mechanisms; only 1 of 7 interactive extensions has
  a durable form; `"model-context"` name duplicated (`main.go:136`,
  `modelcontext.go:54`), key spellings differ (`model-identity` vs
  `model_identity`). Registry lives in unimportable `package main`.

Needless links:

- `modelcontext` fuses one stable string to two volatile PiG APIs and has no
  tests; `workdesk` imports the interactive-named package for one section.
- `agentstate.Publisher`: `NewPublisherAt` (`agentstate.go:130`) test-only in
  practice; `pidFromDir` fallback (`:136`); `Path()` re-reads env per call
  while `Publisher` snapshots at construction — two timings, one API.
- `broker.Start` signature (`client.go:594`) encodes one caller's workflow:
  variadic conflicts channel accepts ≤1, typed channel mismatches PiG
  `SyncConflicts <chan any`, forcing hand-rolled pump goroutine in
  `main.go:94-100` (never closed).
- Test-only seams: `extensionWithTracker` (`ext.go:23`), `beatEvery` (`ext.go:78`).
- Worker binary imports PiG `coding` for two scalars; provider/driver blank
  imports hand-mirrored by comment across both binaries.
- `prompts.System()` → vendor mutable global `prompts.Preamble`, never reset
  (vendor-boundary note, `cli/main.go:726` vs `:757`).

Surplus:

- Agentstate reader/cleanup API dead in production: `List` (`:313`), `Live`
  (`:351`), `RemoveProcess` (`:227`), `Publisher.Remove` (`:214`), `LastError`
  (`:203`) have zero non-test callers; `internal/` blocks the external tools it
  nominally serves. Consequence: dead-pid cleanup never runs; per-pid dirs
  accumulate forever. Three definitions of "live" (dead `List`, herdr
  freshness, docs pid-running).
- `Publisher.writes` counter (`agentstate.go:109`) read nowhere, including
  tests; `Version` stamped but never checked by any consumer.
- Pass-through `configRoot()` wrapper `selfupdate.go:688` (identical signature).

Special cases: broker-skip flag scan anywhere-in-argv (`main.go:42` —
constraint genuine, position-insensitivity removable); exact-arity staging
check fallthrough to prompt (`main.go:53` — necessary, should fail loudly);
panicking resolvers before recovery zone (vendor boundary); agentstate
error-swallowing genuinely necessary for decorative status (but `LastError`
retained for a caller that never came); `SyncDir` silent Windows no-op
(necessary, API hides it); `EnsurePrivateDir` shallow-unix vs recursive-
Windows (`privatefs_unix.go:8` vs `privatefs_windows.go:133`, called on whole
agent dir at `broker/client.go:100`) — split the API; broker binary literal
`"OMPIG_BROKER_TOKEN"` (`main.go:51`, should use `broker.EnvToken`), missing
token-file support, three version mechanisms — fully removable; divergent
shutdown-reason interpretation (`ext.go:209` `""`≈quit vs herdr `"quit"` only),
`normalizeKind` unknown→`""`; `pidFromDir` test fallback.

Candidate redesigns: (1) one importable startup/paths module: resolve paths
once with errors, move claim table + broker predicate + conflict pump +
side-effect imports + named extension list out of `package main`, pin herdr
schema equivalence; (2) one extension registry with per-mode adapters
(one entry per built-in: interactive factory, durable adapter, prompt
sections; identity values defined once); (3) `privatefs.WriteFileAtomic` +
shallow/recursive dir-restrict split; agentstate reader API deleted or wired
(startup sweep + remove-on-quit).

### Step 2 evidence — broker slice (subagent audit received)

Hidden links:

- Connection-file format ×4 divergent (`login.go:61` rejects empty URL,
  `setup.go:160` tolerates; save ×2 `login.go:153`/`setup.go:121-132`;
  `HasSavedConnection` third read `login.go:159-168`).
- Env-secret precedence ×5 readers (contract `docs/remote-broker.md:119-126`
  encoded five times; broker binary literal at `cmd/ompig-slim-broker/main.go:51`;
  `runShow` ignores env `setup_command.go:145-156`).
- Wire literals duplicated both sides: routes (`server.go:63-71` vs
  `client.go:136,188,438,460,489,508`, `themes.go:127`, `remote_store.go:92,...`),
  operation strings (`remote_store.go:103-221`, `migrate.go:51` vs server
  switch `vault.go:122-181`), ETag quoting (`client.go:251` vs
  `server.go:191,216`). Rename compiles, breaks under version skew.
- Discovery is process-global factory for one profile: `discover.go:11,28`
  overwrite `ai.CredentialStoreFactory`; fallback to local SQLite for any
  other dir (`discover.go:21,36`); singleton `remoteStore` (`:39-40`).
- Cache invalidation by convention: two 1 s caches (`client.go:129,171`),
  `RefreshOAuth` hand-duplicates pair (`remote_store.go:197-200`), session ops
  bypass (`:110,116,210`), Block/Clear invalidate spuriously (`:215-222`).
- `SharedFiles` mutable exported var (`server.go:27`) + parallel theme
  allowlist (~6 sites both endpoints + docs).
- Sync ancestry keyed to normalized URL hash (`client.go:303-308`): URL
  normalization change silently orphans state.
- Conflict bridge duck-typed via `chan any` + magic strings (br. also wiring N3).
- `Start` call order contract in comments (`client.go:99-101,621,626-628`;
  main pre-creates channels `main.go:94-107`).

Needless links:

- One package holds both endpoints (client+server+refresher+login/setup
  sharing unexported helpers); broker binary compiles client stack for
  `NewHandler` only (2.1).
- Server depends on concrete `*ai.SQLiteAuthStorage` (`server.go:41,56`,
  `migrate.go:28`, `discover.go:21,36`) for two capabilities beyond the
  stable interface (`vault.go:56,129`) (2.2).
- `remoteStore` mirrors PiG interface 1:1; real translation only in `read`,
  `List`, `modify`, `RefreshOAuth` (2.3). Not dead — vendor dispatch.
- `vaultRequest` god-bag for 11 ops (`vault.go:26-38`); `Scope` vs `Scopes`
  asymmetry (2.4).
- Tests construct `Client` by literal bypassing `newClient` policy
  (`broker_test.go:35` etc.); test-only clock field in prod struct (2.5).

Surplus:

- Exported surface with no external caller: `Connect`, `SyncFilesChanged`,
  `RunSyncChanged`, `ShowConnection`, `Disconnect`, `Setup`/`SetupOptions`,
  `EnvURL/EnvToken/EnvTokenFile`, `SetupUsage`, `Client`/`Store` types —
  kept stable for nobody, alive via white-box tests (3.1).
- Pass-throughs: `SyncFiles` discards bool (`client.go:385-397`),
  `remoteStore.snapshot/accountInfos` forwards, `Logout` reshapes (3.2).
- `--token-stdin` no-op flag; stdin always read as fallback — interactive
  `broker setup --url …` without token blocks on terminal (3.3).
- `retryTransientFile(..., wait)` test seam passed nil by both prod callers
  (`file_retry.go:14`) (3.4).
- Dead branches: `Store.read` rescue unreachable (`server.go:169-173`);
  `clearConnection` always `Changed:true` (`setup.go:137-142`) making
  `broker clear` report removal when nothing was saved (`setup_command.go:166-169`) (3.5).

Special cases: necessary — 1 s cache/live split (`docs/remote-broker.md:134-141`;
but two mechanisms for one policy), Windows transient retry, refresh-
sentinel restore only in `modify` (`vault.go:122-141`), swallowed startup
errors (`client.go:562-576,656-660`), theme read/write dir asymmetry,
`context.Background()` in ctx-less PiG interface methods (`remote_store.go:227,233` —
vendor-boundary). Removable — verification probes magic `settings.json` ×2
(`login.go:140`, `setup.go:115`); broker predicate duplicated (also workdesk
H7/wiring H4); variadic conflicts + nil-notify (`client.go:594,626`).

Candidate redesigns: (R1) one connection module + one resolve function;
setup becomes package-internal plumbing; (R2) extract wire package with
typed ops, cache policy in operation type, client/server split over it,
broker-defined vault interface; (R3) broker-owned startup lifecycle +
unexported surface, `StartupNeeded` shared by both mains.

### Step 2 evidence — selfupdate / vendor-boundary slice (subagent audit received)

Hidden links: install-marker format ×3 languages already diverged
(`selfupdate.go:45,714-745`; `install.sh:484-490` no `channel=`;
`install.ps1:341` `channel=stable`) (H1); archive layout + size limits ×5
copies disagree — Go 512 MiB both, `install.ps1` 256 MiB exe cap, `install.sh`
uncapped (H2); env-var protocol scattered, env-vs-marker asymmetry unstated
(H3); progress meter/banner Go↔shell linked only by comments + twin goldens,
ps1 has neither (H4); config-root ×4 incl. SDK `ConfigHome()` XDG branch
neither own copy has (H5); `resolveRequest` partial mirror of PiG package
parser decides which updater runs (H6 — product decision, see Step 3 residuals);
version compare/probe copied, env scrubbing already diverged on
`PIG_PACKAGE_DIR` (H7); agent-state document copied into herdr with
60 s vs 60 s+1 s staleness split (H8); Windows path normalization ×3 with
divergent failure semantics (H9); Devin wire constants in test-only package
(H10; in `make check` via `check-go.sh:34`); staging handshake convention-only
but genuinely necessary (H11). Root cause for H5/H7/H9: Go internal rule bars
importing vendor `internal/`; exported `coding.ConfigRoot()` panics.

Needless links: `updateLocked` lock precondition + one-workflow callback
(N1); exported `Update`/`Options.Client`/timeout test-only API bypassing
Handle's checks (N2); devinstream reaches vendor `Session.Inner()` (N3);
herdr tests replicate `session.start` internals (N4).

Surplus: `configRoot()` pass-through (S1, also wiring S3); dead `withMarker`
helper with drifted marker copy (S2); herdr `blockedKind` write-only (S3);
herdr suite (separate module) runs in no CI gate (S4).

Special cases: channel vocabulary ×6 encodings + beta→stable downgrade
exception (X1 — behavior necessary, encoding removable); 16 hand-copied
ignored `os.Remove` cleanups (X2 — removable, pattern exists at
`artifact.go:114-118`); Windows-only lock w/ divergent lifecycle + ctx-blind
50 ms retry vs vendor ctx-aware `fsretry` (X3 — retry necessary, copy and
asymmetry removable); swallowed session-ID error → permanently dead herdr
poller (X4); dual fake-executable fixtures + silent whole-suite skip (X5).

## Step 3 — redesign fixes

## Step 3 — redesign fixes

Design rule applied to every fix: pieces that change together end up
together, pieces that don't aren't tied, everything depends on what changes
less (own code depends on PiG public seams, never on PiG internals).
Fixes are ordered by leverage: boundary seams first (they delete copies),
then single owners for shared contracts, then collapsing speculative layers.
Comments/Tests fixes are conditional on the Step 1 choice and listed last.

- **Export the missing vendor seams in the maintained PiG tree, then delete
  own copies.** Add error-returning config-root resolution, version
  compare/probe, a ctx-aware retry helper, and a Devin frame encoder to
  vendor's public `coding`/`ai` packages (precedent: `StartupMark`,
  `ConfigRoot` at `vendor/github.com/MichaelKinsy/PiG/coding/services.go:392,400`);
  align SDK `ConfigHome()` XDG semantics with `Resolve`.
  - `internal/configroot/configroot.go:19` reimplementing PiG internal
    `Resolve`/`ExpandHome` (`vendor/.../internal/configroot/configroot.go:42`)
    (wiring H1, selfupdate H5)
  - `internal/selfupdate/selfupdate.go:402-410,613-626` copied version
    compare/probe, diverged env scrubbing (selfupdate H7)
  - `internal/selfupdate/replace_windows.go:92-169` path/retry copies vs
    vendor `nodepath`/`fsretry` (selfupdate H9, X3-retry)
  - `internal/devinstream/session_test.go:28-46,85-97,287` wire constants and
    `Session.Inner()` reach-through (selfupdate H10, N3)
  - `internal/broker/remote_store.go:227,233` `context.Background()` forced
    by ctx-less PiG interface (broker 4.6) — only if vendor adds ctx variants;
    otherwise stays a documented vendor-boundary case.
- **One importable startup module owns paths, claims, and broker decision.**
  Resolve `Paths{ConfigRoot, AgentDir, StateAgentDir}` once with errors (no
  panic variants in own startup); own the pre-PiG claim table
  (stage/selfupdate/broker/durable), `StartupNeeded(args)` shared by both
  mains, conflict-queue arming inside `broker.Start` (broker owns the
  `any`-forwarder and buffered queue). Move side-effect imports and the
  named extension list here, out of `package main`.
  - Three divergent resolvers + `DefaultAgentDir()` ignoring `PIG_HOME`
    (wiring H1, P3-own-half)
  - Broker predicate ×2, claim order convention (wiring H4, H5; workdesk H7;
    broker 1.9, 4.8)
  - Conflict pump goroutine `cmd/ompig-slim/main.go:94-100`, duck-typed
    `chan any` bridge (wiring N3; broker 1.8, 4.9)
  - Worker→`coding` scalars, hand-mirrored blank imports (wiring N5)
  - Position-insensitive broker-skip scan `main.go:42` (wiring P1) — mirror
    PiG's stop-at-first-positional parsing in the one predicate.
- **One extension registry with per-mode adapters, fed by one turn
  normalization layer.** Registry entry per built-in: interactive factory,
  optional durable adapter, prompt-section keys. Identity/format values
  defined once; interactive and durable extraction become two thin adapters
  over one `description()`/provider-resolution core. Loopguard,
  contextprune, and streamingrules consume one normalized call list (tool,
  args, path, result, codemode expanded once, results-by-ID once) plus
  shared helpers (`notify`/UI access, one-line/summarize, draft append,
  explicit BeforeSettle Continue arbitration replacing factory order).
  Tool-name constants live in the normalization layer.
  - Factory-order settlement/draft ordering (extensions H1, H2)
  - Tool vocabulary ×4 packages (extensions H3)
  - Codemode handled 3 ways (extensions H4, P5)
  - `modelcontext` twin implementations + dual registration paths,
    6 of 7 extensions with no durable form recorded nowhere (extensions H5;
    wiring H6, H7, N1; workdesk N5)
  - Triple turn parsing in loopguard (extensions N3)
  - Copy-identical `notify`/publish boilerplate ×5, five truncate helpers
    (extensions N1, N2)
  - Per-tool path defaults, `stripIntent`, wait-reset scattered
    (extensions P2); powershell asymmetry (extensions P7)
  - Base prompt policy ×3 places (wiring H6) — durable instructions become
    registry prompt sections derived from the same policy source text.
- **Workdesk owns its state/wire contract; the link consumes it; split by
  reason-to-change.** Export filenames, `ResolveEventsPath` (reading
  `job.json`), `InputEntryKind`, one `ControlMessage` codec, seq/request-ID
  helpers, shared diagnostics reporter. Delete link's path guessing, filename
  stats, ack-reset compensations. Split `workdesk.go`/`resident.go` by
  reason (assignment store, events writer+conversion, CLI, execution,
  receipts); one receipt builder (sync→receipt→usage policy, malformed-line
  diagnostics surfaced); explicit writer busy-query for stop; dependency
  bundle replaces 11-param plumbing; typed projection replaces generic
  `Projection`+reflection; `Inspect` selection as explicit mode.
  - Duplicated kind/codec/seq/path/filenames (workdesk H1–H6)
  - Stop-by-side-effect (workdesk H8); duplicated receipt/usage/diagnostics
    (workdesk H9, Sp-R1, Sp-R2)
  - Link bypassing `Inspect`, untyped `Result` map surgery (workdesk N1, N2)
  - Whole-`Extension` plumbing, param plumbing (workdesk N3, N4)
  - `eventsFileOffset` absent=unreadable (workdesk Sp-R3); stop nil-semantics
    (Sp-R6); `--help` hijack + asymmetric absolutisation (Sp-R7);
    `sameAssignment` excluding `EventsFile` (Sp-R8)
  - Generic extension machinery for one pin (workdesk S1, S2, S6); test-only
    reverse edge `asklead_test.go:23` (workdesk N6 — a fake pin becomes trivial).
- **`privatefs` grows atomic write; dir-restrict splits; agentstate lifecycle
  is wired or deleted.** `WriteFileAtomic(path, data, mode)` with stated
  durability (file sync + `SyncDir` where supported) replaces the three
  publishers; shallow `EnsurePrivateDir` vs explicit recursive restrict.
  Agentstate: either startup sweep of dead-pid dirs + remove-on-quit (wiring
  the dead API's one live purpose), or delete `List/Live/RemoveProcess/
  LastError/writes` and check-or-drop `Version`. `pidFromDir` invariant
  becomes a constructor precondition.
  - Atomic publish ×3, three contracts (wiring H3)
  - `EnsurePrivateDir` shallow-vs-recursive, `SyncDir` silent no-op
    (wiring P5, P6)
  - Dead reader API + accumulating per-pid dirs, three "live" definitions
    (wiring S1, S2)
  - `pidFromDir` fallback, env snapshot-vs-reread (wiring N2, P9)
  - Pass-through `configRoot()` (`selfupdate.go:688`, wiring S3)
- **Collapse speculative layers; delete dead state; test seams become
  interfaces.** Merge `goal` into goalext as unexported tracker with
  transactional methods (create-and-start owns atomicity; second mutex
disappears); delete `StatusDropped`, `TokensUsed`, `TimeUsedSeconds`,
  invariant `restart`, wire-or-drop `TokenBudget`. Contextprune: constants
  only, no `policy`/`register` pass-through. Drop worker-side `controlMessage.ID`.
  Agentstate ext takes a publisher interface; `beatEvery`/`extensionWithTracker`
  replaced by fake clock/publisher at the boundary. Loopguard heuristics
  become one explicit policy table behind the integrator.
  - `goal`/`goalext` split, dead accounting (extensions S1, S2, H6)
  - Contextprune policy layer test-only (extensions S3)
  - `controlMessage.ID` plumbed-then-dropped (workdesk S3)
  - Test seams in prod types, concrete `*Publisher` (extensions S5, N4, N5;
    wiring N4; workdesk S4)
  - Scattered verify/thrash magic constants (extensions P3); swallowed
    goalext cleanup errors become joined/logged (extensions P6)
  - Stale design comment `workdesk.go:684-686` (workdesk S5) — deleted with
    the status-path merge.
- **Broker: one connection module, one wire package, cache policy in the
  operation type, unexported dead surface.** Single `resolve(dir, env,
  overrides)` + load/save/remove for the connection file, used by startup,
  login, setup, show, disconnect, and the broker binary (incl. token-file).
  `brokerwire` owns routes/ops/ETag/`SharedFiles` as constants; per-op
  request types (or `invalidates` flag) replace `vaultRequest`; `Client`
  gains `Mutate/CachedRead/LiveRead` so cache policy is in the type;
  split client/host packages over the wire; broker-defined vault interface
  replaces concrete `*ai.SQLiteAuthStorage` dependency. Unexport
  `Connect/SyncFilesChanged/RunSyncChanged/ShowConnection/Setup*`;
  construct `Client` only via constructor. `--token-stdin` actually gates
  stdin. Fix `broker clear` reporting; delete unreachable rescue; verify
  with a dedicated authenticated ping instead of magic `settings.json`.
  - Connection format ×4, env precedence ×5 (broker 1.1, 1.2)
  - Wire literals both sides, god-bag request (broker 1.3, 2.4)
  - Cache invalidation convention, two mechanisms (broker 1.5, 4.1-part)
  - Endpoint-in-one-package, concrete storage dep, literal `Client`
    construction (broker 2.1, 2.2, 2.5)
  - Exported dead surface, pass-throughs (broker 3.1, 3.2)
  - No-op `--token-stdin`, retry test seam (broker 3.3, 3.4)
  - Dead branches incl. `broker clear` false report (broker 3.5)
  - Magic-file verification probes (broker 4.7)
  - `remoteStore` shallowness (broker 2.3) — thins via `Mutate`/read helpers;
    the adapter itself stays (PiG interface dispatch is real).
- **Selfupdate collapses to one Handle-driven core.** Delete exported
  `Update`, `updateWithTimeout(timeout)`, `Options.Client`, `configRoot()`,
  dead `withMarker`. Core returns an outcome; Handle locks once and saves
  channel/marker after success-or-noop. One `Channel` type, one validator,
  one predicate. One temp-file helper owns remove-on-error (incl. Windows
  retry). Tests drive `Handle` via existing marker/env overrides + httptest
  (the path production takes). One fixture binary for all platforms.
  - Lock precondition + callback plumbing (selfupdate N1)
  - Test-only parallel API bypassing Handle checks (selfupdate N2)
  - Channel vocabulary ×6 (selfupdate X1) — beta→stable downgrade becomes
    explicit Handle workflow intent, not a generic-updater exception.
  - 16 ignored-error cleanups (selfupdate X2)
  - Dual fixtures + silent suite skip (selfupdate X5)
  - Cross-platform lock asymmetry (selfupdate X3) — protocol documented in
    the contract fixtures below; flock everywhere own-side.
- **Cross-language protocols single-sourced as checked-in contract fixtures.**
  One machine-readable spec asserted from Go tests, Python install/self-update
  suites, and herdr tests: marker keys+defaults, archive member/name and ONE
  size-limit policy, env names+precedence, agent-state fields+staleness
  (resolving 60 s vs 60 s+1 s), beta-tag regex. Decide herdr `blockedKind`
  (forward or drop) from the spec; wire herdr suite into CI. Don't start the
  herdr poller without a session ID (X4).
  - Marker format diverged ×3 languages (selfupdate H1)
  - Archive layout/limits disagree (selfupdate H2)
  - Env protocol scattered (selfupdate H3)
  - Meter/banner twin goldens (selfupdate H4) — shell copy stays (necessary),
    link becomes the fixture assertion, not comments.
  - Agent-state schema/staleness copies (selfupdate H8; wiring H2;
    tests-audit (d1))
  - Herdr suite in no gate (selfupdate S4); write-only `blockedKind` (S3)
- **Streaming-rules: one error-returning loader for disk and embed.**
  `loadRules` returns `(rules, warnings)` identically for both sources;
  parse errors wrapped with `%w` and surfaced (today a broken embed silently
  yields zero rules). Derive builtin scope/interrupt defaults from source +
  file extension instead of repeating in 34 files; keep the 34↔34
  `builtin-cases.json` guard; unsupported-field rejection becomes a schema
  check in the one loader.
  - Embed discards errors, disk warns (extensions P4)
  - Filename identity + triple catalogs (extensions H8, data half)
  - Rejected-only metadata fields, collapsed interrupt modes (extensions S4)
- **(Conditional on Step 1 "Comments") Remove only restating comments.**
  Delete unexported field glosses and signature paraphrases inventoried in
  the tests/comments audit (`agentstate.go:103,107,109`, `ext.go:14`,
  `herdr.go:92,347`, etc.); keep all contract/platform/protocol comments;
  keep exported-identifier doc comments where Go convention/lint requires.
  Comments explaining removed workarounds go with their fixes above.
- **(Conditional on Step 1 "Tests", done last) Delete/rewrite the four weak
  tests; fix sleep-and-hope; dedupe fixtures.** Remove `TestSystemIsStable`,
  the log-only branch, and the vendored-mark golden overlap; rewrite
  `file_retry_test` backoff assertions and `poke_test` truncation assertion
  as behavior (retry eventually succeeds/fails; poke content bounded);
  synchronize the 3 sleep-and-hope sites on observable events; share one
  loopback session fixture and one fake extension API (test-support package
  or the registry's fake from the extension fix); resolve the two
  `assertPrivatePath` semantics into named distinct helpers. Everything
  else stays — the net is behavior-dominant and is the regression guard
  for all fixes above.

Residual product decision (not chosen unilaterally): selfupdate H6/H11
routing — keep own `resolveRequest` mirror + pre-dispatch, or adopt PiG's
D39 package updater for archive installs too. Needs a routing decision
before Fix 8 touches `Handle` routing; the core collapse does not depend
on the answer.

Special cases that remain by design (necessary, external):

- Crash-recovery mechanics in workdesk (torn-line cutback, receipt-after-sync,
  deterministic seq IDs, fsync/lock/immutable assignment) — contracted in
  `docs/durable.md`; fixes above only consolidate their owners.
- Windows semantics: transient sharing-violation retry, ACL walk for
  pre-existing files, no directory fsync, non-atomic replace sequence.
- Protocol/contract facts: broker 1 s cache-vs-live split, refresh-token
  sentinel, theme read/write asymmetry, 1 MiB controller limit, token
  hygiene/no-redirect, link ack semantics (once path resolution is owned).
- PiG-boundary facts until vendor changes: prose-sniffed tool-failure classes
  (extensions P1), dual edit-arg shapes, `pi.user` fallback, ctx-less
  credential-store methods, observer with no error return, staged-SDK
  pre-CLI handshake (selfupdate H11), prompt-preamble vendor global.
- Herdr separate-module isolation (file polling is the interface; copies are
  pinned by fixtures, not eliminated).
- Beta→stable downgrade as explicit user intent in `Handle` (product
  behavior, no longer a generic-updater exception).

## Step 4/5 — implementation status and verification evidence

Implemented this pass (bounded where noted; each step verified with the
affected package tests before moving on):

- Fix 1 (vendor seams): `coding.ResolveConfigRoot()` + `coding.IsNewerVersion()`
  exported in maintained PiG tree; `DefaultAgentDir` doc corrected to match
  Pi-dir behavior. Own `internal/configroot` restored as a thin delegating
  wrapper (package deletion reverted: the quality gate's diff-check requires
  a replacement test in the same package, and the wrapper keeps one error-
  returning leaf; policy itself now has exactly one owner in PiG).
- Fix 2 (startup): `internal/appinit` owns `BrokerStartupNeeded` +
  `DurableRunsWork` (worker uses the latter, preserving its exact prior
  gating); broker.Start conflict channel is `chan<- any` (main's pump
  goroutine deleted); stage-SDK path uses the error form of ConfigRoot.
- Fix 3: NOT done (extension registry / shared turn normalization) —
  residual below.
- Fix 4 (bounded): workdesk owns exported wire/state contract
  (`InputEntryKind`, filename consts, `ResolveEventsPath`, exported
  `ControlMessage`); link consumes it and re-resolves in `refresh`;
  `sameAssignment` includes `EventsFile` (with regression tests);
  malformed control lines now reported once per distinct problem through a
  dedicated dedup slot; `eventsFileOffset` propagates stat errors.
- Fix 5: `privatefs.WriteFileAtomic` (temp+sync+rename+dir-sync, 0o600 via
  RestrictFile) replaces the three atomic publishers; agentstate dead
  `writes`/`err`/`lastError` deleted, `NewPublisher` sweeps dead-pid dirs via
  shared `removeDeadDir` (also used by `List`).
- Fix 6 (bounded): dead goal state/budget deleted (`Create` loses its budget
  param; render loses the always-zero Tokens line); streamingrules
  reject-only metadata fields deleted (presence via raw scan, non-scalar
  `repeatMode` again rejected); embed loader warnings; parse errors wrapped.
  Goal/goalext merge and contextprune policy removal NOT done.
- Fix 7 (bounded): `broker clear` reports removal truthfully; `--token-stdin`
  actually gates stdin; dead exported broker surface unexported
  (`connect`, `disconnect`, `provision`, `syncFilesChanged`, `runSyncChanged`,
  `ShowConnection` deleted); broker binary uses `broker.EnvToken`. Wire
  package/cache-policy-in-type/connection-resolve unification NOT done.
- Fix 8+9+10 (bounded): selfupdate `removeQuietly` cleanup helper (16 sites),
  `PIG_PACKAGE_DIR`/`PI_PACKAGE_DIR` scrubbed like PiG's probe, dead
  `configRoot()`/`withMarker` deleted; install.sh marker now writes
  `channel=stable`; install.ps1 executable cap aligned to 512 MiB; herdr
  poller no longer starts without a session ID. Handle-core collapse and
  contract fixtures NOT done.
- Comments addition (chosen): restating unexported comments removed at the
  audited sites; deliberate-discard comments added (loopguard Marshal,
  streamingrules path.Match). Exported doc comments retained (lint).
- Tests addition (chosen, done last): `TestSystemIsStable`, vendored-mark
  golden, and log-only branch deleted; file_retry and poke tests rewritten
  to behavioral assertions; the three sleep-and-hope sites synchronized on
  observable events (Inspect turn count, confirmed first request + bounded
  window, deleted sleep); new tests for `ResolveEventsPath` fallback and
  `sameAssignment` EventsFile equality; sweep test uses the established
  dead-pid fixture.

Bugs fixed along the way (intended behavior changes, all from the audit):
`broker clear` falsely reporting removal; interactive `broker setup` blocking
on stdin without `--token-stdin`; malformed control lines vanishing silently;
streamingrules embed failures silently yielding zero builtin rules; herdr
poller permanently dead after a transient session-ID error; agentstate
per-pid dirs accumulating forever; selfupdate version probe reading the wrong
binary when `PIG_PACKAGE_DIR` is set; `PIG_HOME`-only splitting config-root
vs agent-dir undocumented (doc now truthful).

Verification: full package suite green; `make gate` PASS (build, lint new
code, vet, semgrep slop, diff-check, ratchet, tests -race -shuffle,
govulncheck, manifest drift); `make smoke` passed every scenario it reached
before the operator-imposed timeout terminated it (no failures observed).
Step 5 rescan (2 subagents): all holds verified; its new findings (poll
 dedup interaction, blank-line decode noise, worker gating widening,
agentstate test-seam leftovers, stale comments) were fixed and re-gated
(gate-quick PASS after the fixes).

Residuals deliberately left for a follow-up pass (from Step 3, unimplemented):
extension registry + shared turn normalization (factory-order arbitration,
codemode triplication, modelcontext twin adapters); goal/goalext merge;
contextprune policy layer; broker wire package, typed ops, cache policy in
types, single connection-resolve; selfupdate Handle-only core collapse;
cross-language contract fixtures + install.sh size cap; diagnostics reporter
unification; herdr schema pin test (module needs staged SDK to build);
selfupdate H6 routing decision (own parser vs PiG D39 updater); loopguard
five-file integrator explicitness. `internal/devinstream` remains a
test-only guard over vendored behavior.

Special cases that remain because the system still needs them are listed at
the end of Step 3 above (crash-recovery mechanics, Windows semantics,
protocol contracts, PiG-boundary facts) — the fixes above consolidated their
owners without removing the mechanisms themselves.
