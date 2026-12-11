# Test pruning report

Scope: the whole test suite, including the maintained vendored PiG tree. Test counts use top-level `func TestX(t *testing.T)` declarations in `*_test.go` files.

## Deleted tests

Entries whose `_test.go` file was itself deleted name their package rather than a stale file path.

### Past: asserted that intentionally removed code stayed removed

- `vendor/github.com/MichaelKinsy/PiG/coding/cli::TestRemovedFeaturesAreNotAdvertised`
- `vendor/github.com/MichaelKinsy/PiG/coding/extension/host/subprocess::TestBundledNodeModelsAreRoleOnly`
- `vendor/github.com/MichaelKinsy/PiG/coding/extension/host/subprocess::TestBundledSDKsAreRoleOnly`
- `vendor/github.com/MichaelKinsy/PiG/coding::TestRemovedModelCommandsRejectHeadlessDispatch`
- `vendor/github.com/MichaelKinsy/PiG/coding::TestRetiredModelScopeAPIsAreAbsent`
- `vendor/github.com/MichaelKinsy/PiG/coding::TestSlimIdentityHasNoAttribution`
- `vendor/github.com/MichaelKinsy/PiG/internal/codingagent/keybindings_default_test.go::TestFollowUpDefaultReleasesAltEnter`
- `vendor/github.com/MichaelKinsy/PiG/internal/codingagent/prompts/preamble_test.go::TestNoHarnessDocumentationContext`
- `vendor/github.com/MichaelKinsy/PiG/internal/codingagent/removed_features_test.go::TestRetiredCommandsStayLocal`
- `vendor/github.com/MichaelKinsy/PiG/internal/codingagent::TestExtensionUIContextHasNoSpriteSurface`
- `vendor/github.com/MichaelKinsy/PiG/internal/codingagent::TestRemovedCommandsAreNotDispatched`
- `vendor/github.com/MichaelKinsy/PiG/internal/codingagent::TestObsoleteModelSettingsAreInert`
- `vendor/github.com/MichaelKinsy/PiG/tui::TestModelHubHasNoPresetActions`

### Nothing: no production behavior could make them fail

- `internal/goalext::TestLoopbackReleaseAllAllowsLateRequests` — exercised only test-fixture release plumbing.
- `vendor/github.com/MichaelKinsy/PiG/ai/usage_provider_shared_test.go::TestUsageFormEncodingKeepsSortedWireBytes` — asserted standard-library form-encoding behavior.
- `vendor/github.com/MichaelKinsy/PiG/internal/codingagent/removed_features_test.go::TestTelemetrySurfaceIsGone` — set an environment variable and made no assertion.

### Implementation: coupled to private state, helper structure, or test seams

- `internal/acp/process_tree_test.go::TestHarnessWaitDoesNotHoldExitMutex`
- `internal/agentstate/agentstate_test.go::TestClockIsInjectable`
- `vendor/github.com/MichaelKinsy/PiG/ai/openai_text_parts_test.go::TestJoinTextPartsKeepsAssistantContent`
- `vendor/github.com/MichaelKinsy/PiG/coding::TestInvalidBoundaryContinuationReportsOnlyExtensionRequests`
- `vendor/github.com/MichaelKinsy/PiG/internal/codingagent/model_metadata_test.go::TestRegistryEnrichmentIsMemoizedPerGeneration`
- `vendor/github.com/MichaelKinsy/PiG/internal/subagents/manager_test.go::TestSubagentTimeoutWarningAndAbort`
- `vendor/github.com/MichaelKinsy/PiG/tui/editor_skills_test.go::TestWrapCacheSkillLines`
- `vendor/github.com/MichaelKinsy/PiG/tui::TestModelOverlayThemeUsesActiveTheme`

### Duplicate: another retained test already guarded the behavior

- `internal/broker/login_test.go::TestConnectionEnvironmentPrecedence`
- `internal/broker/remote_latency_test.go::TestRemoteLatencyQuotaReadKeepsCredentialView`
- `internal/broker/remote_sync_regression_test.go::TestPreferenceConflictDoesNotStopOtherFiles`
- `internal/goalext/extension_test.go::TestAbortedGoalPausesBeforeAnotherPoke`
- `internal/loopguard/verify_thrash_test.go::TestVerifyTrackerNudgesAfterFailingShellEvenOnTwoTurns`
- `internal/workdesk/control_test.go::TestDecodeControlMessagesDoesNotConsumePartialJSONL`
- `vendor/github.com/MichaelKinsy/PiG/ai/omp_codex_json_test.go::TestCodexJSONImportKeepsEmailForAccountLabels`
- `vendor/github.com/MichaelKinsy/PiG/ai/omp_codex_login_test.go::TestOMPCodexNativeOriginator`
- `vendor/github.com/MichaelKinsy/PiG/ai/usage_provider_mistral_test.go::TestMistralVibeCreditsNameStaysOutOfCodingPlanRouting`
- `vendor/github.com/MichaelKinsy/PiG/internal/codingagent/keybindings_default_test.go::TestFollowUpKeyMatcherCoversEveryTerminalProtocol`
- `vendor/github.com/MichaelKinsy/PiG/internal/codingagent/status_line_test.go::TestFooterDivergenceKeepsTheUsageArrowsDistinct`
- `vendor/github.com/MichaelKinsy/PiG/tui/info_widgets_test.go::TestInfoWidgetPromptAnchor`

## Rewritten tests and the behavior they now guard

- `vendor/github.com/MichaelKinsy/PiG/internal/codingagent/removed_features_test.go::TestExportWritesPortableJSONL` replaced `TestExportIsJSONLOnly`; it guards portable JSONL export through the default and explicit paths, including the session header callers consume.
- `vendor/github.com/MichaelKinsy/PiG/internal/codingagent/model_commands_test.go::TestModelCommandRouting` now guards that `/model` dispatches to the model hub once, without repeating removed-command rejection checks.
- `vendor/github.com/MichaelKinsy/PiG/internal/subagents/cost_policy_test.go::TestLegacyModelMentionUsesDirectDispatch` now guards that the legacy `model` mention setting is coerced to direct dispatch, a configured mention invokes that configured agent with the user's prompt unchanged, and an unknown agent is rejected.
- `prompts/prompts_test.go::TestSystemEmbedsTheFile` now guards the binary-visible prompt contract: the embedded prompt is non-empty and already trimmed.
- `vendor/github.com/MichaelKinsy/PiG/tui/model_hub_test.go::TestModelHubMatchCounts` now guards the sidebar counts visible to the user for all models, recently used models, providers, and changed recents.
- `internal/acp/bridge_test.go::TestCredentialCleanupStopsHarnessProcess` now observes the public bridge behavior: credential cleanup makes the next stream start a fresh harness process while removing the credential profile.
- `internal/broker/remote_account_metadata_test.go::TestRemoteLatencyStartupWarmsReadViewsTogether` now guards that warmed metadata and credential reads are served without additional broker round trips.
- `internal/broker/remote_account_metadata_test.go::TestRemoteLatencyAccountMetadataSharesOneBoundedView` now uses real time to guard that the one-second account metadata view expires and observes sibling state.
- `internal/broker/remote_latency_test.go::TestRemoteLatencyMutationsAndExpiryStillInvalidate` now uses real time to guard that expired credential views observe sibling deletion and host unavailability.
- `vendor/github.com/MichaelKinsy/PiG/internal/codingagent/usage_reset_test.go::TestRedeemResetCreditJoinsAnExistingSpend` now runs real concurrent redemptions in a deterministic `testing/synctest` bubble: the same credit shares one consume request, while a different credit receives `reset_in_progress`.
- `vendor/github.com/MichaelKinsy/PiG/ai/google_cloud_code_assist_test.go::TestCCAImageCapsForClaudeOnAntigravity` now asserts the fixed externally visible image byte and dimension caps instead of recomputing them from production constants.
- `vendor/github.com/MichaelKinsy/PiG/ai/oauth_devin_test.go::TestDevinOAuthJWTExpiry` now asserts concrete JWT expiry conversion with the five-minute skew and bounds the opaque-token fallback at about one year.
- `vendor/github.com/MichaelKinsy/PiG/ai/pi_16_parity_test.go::TestResponsesCompatDecodesPromptCacheKeyMode` now guards the Responses API wire behavior: disabled prompt-cache-key mode omits `prompt_cache_key` from the request.
- `vendor/github.com/MichaelKinsy/PiG/ai/pi_16_parity_test.go::TestTransientNetworkRetryPatternsIncludeNodeErrors` now exercises the public retry classifier rather than the private regexp.
- `vendor/github.com/MichaelKinsy/PiG/coding/session_pending_tools_test.go::TestSetActiveToolsKeepsPendingToolsWhenNewToolDeactivated` now guards that a late-registered tool returns when it belongs to the restored pending set.
- `vendor/github.com/MichaelKinsy/PiG/coding/session_pending_tools_test.go::TestSetActiveToolsDropsPendingToolsWhenRestoredToolDeactivated` now guards that a late-registered tool does not return after its restored pending entry was explicitly deactivated.
- `internal/agentstate/agentstate_test.go::TestRefreshRestampsAnUnchangedDocument` now ages the persisted public status document and verifies that `Refresh` restamps it without changing state, with no clock seam.

Three retained tests were also strengthened where they were the replacement coverage for a deleted file:

- `internal/goalext/extension_test.go::TestPausedGoalIsNotPokedAgain` now also asserts that the blocker threshold leaves the goal paused.
- `vendor/github.com/MichaelKinsy/PiG/coding/cli/startup_model_roles_test.go::TestStartupModelRoles` now also asserts the selected provider identity.
- `vendor/github.com/MichaelKinsy/PiG/coding/extension/host/subprocess/event_bus_builtin_test.go::TestBuiltinBusSnapshotAndNestedReply` now also asserts that the dispatched event payload survives the bus boundary.

## Production code removed because it existed only for tests

- `internal/broker/client.go`: removed the unexported `connect` composition used only by tests; the remaining tests compose `openConnection` and `syncFiles` through the test-local `connectForTest` helper.
- `internal/broker/client.go`: removed `Client.clock` and the clock indirection from cache expiry logic; production uses the real clock directly.
- `internal/agentstate/agentstate.go`: removed `Publisher.clock`; publishing and refresh use the real clock directly.
- `vendor/github.com/MichaelKinsy/PiG/ai/oauth_devin.go`: removed `devinOAuthProvider.now`; opaque-token fallback uses the real clock directly.
- `vendor/github.com/MichaelKinsy/PiG/tui/model_browser_order.go`: removed the production-only `browserDatePattern` helper; the reference-order test owns its oracle regexp.
- `vendor/github.com/MichaelKinsy/PiG/tui/overlay_compositor.go`: removed the production-only `overlayCells` helper; the image-overlay test owns its fixture constructor.
- `vendor/github.com/MichaelKinsy/PiG/tui/usage_dashboard.go`: removed `UsageDashboardComponent.waitBlocks`; tests wait on the dashboard's real background wait group.
- `vendor/github.com/MichaelKinsy/PiG/coding/session_boundaries.go`: removed `shouldReportInvalidBoundaryContinuation`, an identity helper with no production decision, and inlined the real boundary condition.

No production code used outside the removed or rewritten tests was deleted.

## Counts and verification

- Before: 1,747 tests in 368 test files.
- After: 1,711 tests in 357 test files.
- Net change: 36 fewer tests and 11 fewer test files. No new test was added; one positive rewrite replaced a deleted negative test one-for-one.
- `make test` passes, including the vendored PiG suite through the repository's canonical GOPATH test path.
- `make gate` passes.
