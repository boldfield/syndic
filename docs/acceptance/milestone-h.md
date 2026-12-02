# Milestone H acceptance ledger

This ledger closes milestone H. It maps every clause of section 11
("Acceptance") of `docs/design/v9-delta-mcp-tools.md` (ratified v9 delta) to
the test that proves it. Every test runs against the fake adapter, a fake MCP
server and a fake authorization server in the test binary; none contacts a
real model endpoint, a real remote host or a real MCP server, and none needs a
credential.

A test is named `<package>.<Test>`, the package being a directory under
`internal/`. `acceptance.TestV9LedgerNamesExist` fails when a name below does
not match a test function, so the ledger cannot rot. Tests of nested packages
(`internal/mcp/...`, `cmd/...`) are named in prose, as that checker resolves
only the top-level packages of `internal/`. The roster reference for
`[mcp.<server>]` is `docs/roster-mcp.md`.

## End-to-end scenarios

These run the real engine, journal and roster load against the fake adapter.
The first three drive the daemon's real MCP seam (`newMCPOptions`: the real
remote client and the real local caller) against the fake MCP servers and the
fake authorization server, in `cmd/syndicd`; the last two run the real engine
over each real sandbox backend in the gated jobs.

| Scenario | Test |
|---|---|
| a `read` call in a review turn: offered, checked, refereed, journaled, sent and its result reaches the reviewers | TestAcceptReadCallInAReviewTurnLeavesNoCredential, TestDaemonLegacySessionsAreOwnedAndClosed and TestDaemonRemoteCallSendsOnce in cmd/syndicd (the real client against a fake server of each revision); `engine.TestMCPAuthorResultIsEvidenceBoundByTheCandidate`, `engine.TestMCPEveryReviewerSeesTheAuthorsResultVerbatim`, `engine.TestMCPCallJournaledBeforeSent` |
| an effect staged, approved, applied | TestAcceptEffectAppliedStoppedAndContinuedLeavesNoCredential, TestDaemonApplyEffectsShareOneApplyInstance and TestDaemonRemoteEffectCallAtApplyCarriesIdentityAndPinAndIsScrubbed in cmd/syndicd; `engine.TestMCPEffectToolIsStagedNotSent`, `engine.TestApplySendsNothingBeforeApplyThenEffectsRunInOrder` |
| a stopped set continued | TestAcceptEffectAppliedStoppedAndContinuedLeavesNoCredential, TestDaemonRemoteLegacySessionAtApplyEndsWithTheApply and TestDaemonApplyEffectTimeoutEndsTheApplyInstanceAndTheNextStartsAnother in cmd/syndicd; `engine.TestApplyOnAStoppedSetSendsNothingAndContinueAfterNamesTheStoppingEffect` |
| a local server under each backend through the gated jobs: a read call in a review turn | suite subtest engine_read_call_in_review_turn of the contract suite of `internal/mcp/contracttest`, which runs the real engine over the real backend against the fixture server (`TestLinuxNamespaces` on Linux, `TestMacOSSandboxExec` on macOS) |
| a local server under each backend through the gated jobs: an effect staged, approved and applied | suite subtest engine_effect_staged_approved_applied of the same suite; `engine.TestApplyContainmentUnverifiedStopsAndTheGateSkipsLaterLocalEffects` |

## Configuration

Tests of nested packages (`internal/mcp/client`, `internal/mcp/wire`, `internal/mcp/local`, `cmd/syndic`) are named in prose, as the ledger checker resolves only top-level packages of `internal/`.

| Clause | Test |
|---|---|
| a tool not named in the roster is never offered and a call to it is a tool error | `engine.TestMCPToolNotInRosterIsNeverOfferedAndACallToItIsAToolError` |
| an `effect` tool in `reviewer_tools` or in a solo preset is refused at load | `config.TestPresetMCPGrants` |
| an MCP grant on an endpoint with no `referee_model` is refused at load | `config.TestPresetMCPGrants` |
| an annotation that disagrees with the operator's class warns and the class stands | `engine.TestMCPAnnotationDisagreementWarnsAndClassStands` |
| a server or tool name outside the stated patterns is refused | `config.TestMCPRules`, `mcp.TestRefusals` |
| two definitions that differ only in member order or whitespace have one pin, and two that differ in a description byte have two | `mcp.TestPinIgnoresOrderAndWhitespace`, `mcp.TestDefinitionBytesAndPin` |
| a definition with a duplicate member name, another schema dialect, a reference outside the schema, an `x-mcp-header` annotation, or more bytes than the bound is not offered and no reference is fetched | `mcp.TestNotOffered`, `mcp.TestSizeBound`, `mcp.TestNoNetworkImports`, `engine.TestMCPSchemaOutsideTheSubsetIsRefused`, `engine.TestMCPSchemaReferencesMustNameASchemaPosition`, `engine.TestMCPPinFileReadUnderRosterDefinitionBound` |
| a tool with no pin, absent from the listing, or whose listed definition does not hash to its pin is not offered and is named in the participants reply | `engine.TestMCPOfferedOnlyWhenListedDefinitionHashesToPin`, `engine.TestParticipantsReplyListsAnHTTPServer`, `tui.TestParticipantsListMCPServers` |
| the definition a model receives equals the pinned bytes | `engine.TestMCPOfferedOnlyWhenListedDefinitionHashesToPin` |
| `pin` over an existing different pin shows the difference and changes nothing without confirmation | `mcp.TestDiff`, and in `cmd/syndic` the test `TestPinDifferentShowsDiffAndChangesNothingWithoutConfirmation` |
| a pin file changed during a turn does not change that turn | `engine.TestMCPPinFileChangedDuringTurnDoesNotChangeTheTurn` (which asserts that the pin file was rewritten during the turn), `mcp.TestPinFileSnapshotIsFixed` |
| two tools whose names differ only in bytes outside `[A-Za-z0-9_]` receive different provider names, and the recorded mapping returns each call to the right server and tool | `mcp.TestDistinctNamesAndLookup`, `mcp.TestSuffix`, `mcp.TestSerializeRoundTrip`, `journal.TestMCPPinFileAndProviderNames` |
| changing a server's URL, command, argument, secret reference name or sandbox policy changes its `server_identity` | `mcp.TestServerIdentityChanges`, `mcp.TestServerIdentityRemote` |
| so does replacing the value of a static credential or an `env` secret, through its new generation | `mcp.TestPresentServerIdentityStatic` (an `env` secret), `mcp.TestStaticAuthReplacementChangesIdentityWithoutLeaking` (a static `auth` credential), `mcp.TestEnvSecretReplacementChangesIdentityWithoutLeaking`, `mcp.TestServerIdentityChanges` |
| refreshing an access token and rotating its refresh token leave `server_identity` unchanged | `mcp.TestServerIdentityAcrossRefreshAndRelogin` |

## Protocol

| Clause | Test |
|---|---|
| against a fake server of each revision, tools are listed and called | `mcp.TestCallListedAndCalledUnderEachRevision`, `mcp.TestListUnderLegacyRevision` |
| current-revision requests carry the version, capabilities and client identity and, over HTTP, the required headers | `mcp.TestH60CurrentRequestsCarryMetaAndHeaders`, and in `internal/mcp/client` the test `TestCurrentOverHTTPCarriesMetaAndHeaders` |
| with `protocol = "auto"`: a server answering discovery with a result naming 2026-07-28 is used under the current revision | `mcp.TestDetectHTTPCurrentFromDiscovery`, `mcp.TestDetectDiscoveryListings`, `mcp.TestDetectStdioCurrentAndVersionErrors` |
| one answering with the unsupported-version error listing 2025-11-25 is used under the legacy revision, and one listing neither is unoffered with no `initialize` sent | `mcp.TestDetectHTTPVersionErrors`, `mcp.TestDetectStdioCurrentAndVersionErrors`; that the listing sends `initialize` for the first and none for the second: TestAcceptAutoDetectionSendsInitializeOnlyForLegacy in cmd/syndicd |
| over stdio a server answering discovery with an unknown-method error, and one that does not answer, are each sent `initialize` | `mcp.TestDetectStdioOtherAnswersShowLegacy`, `mcp.TestDiscoverStdioSilentThenInitialize` |
| over HTTP a `400`, a `404` and a `405` whose body is neither a discovery result nor a current-revision error, an empty body included, each lead to `initialize` | TestAcceptAutoDetectionSendsInitializeOnlyForLegacy in cmd/syndicd (the listing sends `initialize`); `mcp.TestDetectHTTPStatusAloneShowsLegacy`, `mcp.TestDetectHTTPOtherResultOnLegacyStatus` |
| a `404` or `405` carrying a current-revision error is treated as the `400` cases that follow | `mcp.TestDetectHTTPVersionErrors` (a `404` and a `405` each listing 2025-11-25, and a `404` and a `405` listing neither), `mcp.TestDetectHTTPCurrentErrorWithoutList` |
| a `400` carrying the unsupported-version error that lists 2025-11-25 leads to `initialize` because of that list, one that lists neither supported revision leads to none, and a `400` carrying a current-revision error with no version list leads to none | `mcp.TestDetectHTTPVersionErrors`, `mcp.TestDetectHTTPCurrentErrorWithoutList` |
| a `401`, a `500`, a malformed success and a refused connection each leave the server unoffered and cause no legacy attempt | `mcp.TestDetectHTTPFailuresAreNotEvidence`, `mcp.TestDetectMalformedDiscoverySuccess` |
| with `protocol` naming a revision no discovery is sent | `mcp.TestNamedRevisionDetectsNothing` |
| an `initialize` result naming another version is not followed by `initialized` | `mcp.TestH60OtherVersionNotInitialized`, and in `internal/mcp/client` the test `TestLegacyOtherVersionNotFollowedByInitialized` |
| a legacy HTTP server that issues no session identifier is used with none sent, and one that issues one receives it on every request and a delete at the end | `mcp.TestH60LegacySessionIdentifier`, and in `internal/mcp/client` the tests `TestLegacyNoSessionIdentifierSendsNone` and `TestLegacySessionIdentifierOnEveryRequestAndDelete` |
| the manifest names the revision in use | `engine.TestMCPManifestNamesRevisionAndPinFileHash` |
| no `tools/call` is sent during detection or listing | `mcp.TestDetectThenListSendsNoCall`, `mcp.TestListFollowsCursorsAndSendsNoCall` |
| a listing past the page or tool bound, or naming one tool twice, leaves the server unoffered | `mcp.TestListPastPageBoundFails`, `mcp.TestListPastToolBoundFails`, `mcp.TestListDuplicateNameFailsWholeListing`, `engine.TestMCPListingFailureLeavesServerUnoffered` |
| under the legacy revision two participants never share a remote session, and share a local one only under `instance = "run"` | `engine.TestMCPLegacyRemoteSessionIsNeverSharedByTwoParticipants`, `engine.TestMCPSessionOwner`, and in `internal/mcp/local` the test `TestRunInstanceIsSharedAndSurvivesCancel` |
| a request from the server to the client is answered with an error | `mcp.TestH60ServerRequestAnsweredAndDepthBound`, and in `internal/mcp/wire` the test `TestServerRequestAnsweredWithError` |
| a message over the size bound, nesting over the depth bound and a 257th notification each close the connection | `mcp.TestCallClassifiesReplies` (size and notification bounds), `mcp.TestH60ServerRequestAnsweredAndDepthBound` (depth bound), and in `internal/mcp/wire` the tests `TestMessageAndDepthBoundsClose` and `TestNotificationBound` |
| standard error past its bound is dropped and counted | in `internal/mcp/wire` the tests `TestStderrSink` and `TestStderrSinkFromPipe` |
| a reply with structured content renders as its canonical JSON with the count line, and one without renders its text blocks in order with one placeholder line per other block | `mcp.TestRenderStructured`, `mcp.TestRenderTextAndPlaceholders` |
| a call whose stream drops, whose token was refreshed, or whose connection was re-made is sent once | `mcp.TestCallStreamDropSentOnce`, `mcp.TestCallTokenRefreshSentOnce`, `mcp.TestCallReMadeConnectionSentOnce` |

## Read calls

| Clause | Test |
|---|---|
| arguments with a duplicate member name, invalid against the pinned schema, over the size bound, or past the call bound are refused before the referee | `engine.TestMCPCallRefusedBeforeTheReferee` |
| arguments exhausting the validation bound are refused before the referee | `engine.TestMCPCallValidationBoundIsRefused` |
| the referee request matches the template byte for byte and contains no result and no tool description | `referee.TestMCPFirstRequestGolden`, `referee.TestMCPPayloadFieldSetPinned`, `engine.TestMCPRefereeRequestsCarryNoResultOrToolDescription`, `engine.TestMCPCallRefereeAllowIsJournaledWithTheCall` |
| a referee deny, timeout, adapter error and malformed reply each yield a tool error and send nothing | `engine.TestMCPCallRefereeFailureIsAToolErrorAndSendsNothing` |
| a late referee allow sends nothing | `engine.TestMCPCallLateRefereeAllowSendsNothing` |
| the call is journaled before it is sent, with its `server_identity`, pin and revision | `engine.TestMCPCallJournaledBeforeSent` |
| a result over `tools.max_result_bytes` is an error | `engine.TestMCPCallResultOverTheBoundIsAnError` |
| a reply asking for input, a reply deferring to a task and a malformed reply are each a tool error and nothing further is sent | `engine.TestMCPCallUnusableRepliesSendNothingFurther` |
| an author's result reaches every reviewer verbatim and changing it changes the candidate hash | `engine.TestMCPAuthorResultIsEvidenceBoundByTheCandidate`, `engine.TestMCPEveryReviewerSeesTheAuthorsResultVerbatim` (two reviewers) |
| a timed-out call is not sent again | `engine.TestMCPCallTimedOutIsNotSentAgain` |

## Effects, staging and binding

| Clause | Test |
|---|---|
| an `effect` call sends nothing to the server and returns a staged id | `engine.TestMCPEffectToolIsStagedNotSent` |
| a ninth is refused (the default `mcp.max_effects` of eight) | `engine.TestMCPDefaultEffectBoundRefusesTheNinth`, `engine.TestMCPEffectToolIsStagedNotSent` |
| `unstage_effect` removes one | `engine.TestMCPEffectToolIsStagedNotSent` |
| an `effect` tool on a workspace server is refused at load | `config.TestMCPTransportSettings` |
| changing an argument, the order, a tool's pin or a server's identity changes the candidate hash | `mcp.TestEffectsChangeCandidateHash`, `engine.TestMCPStagedEffectsBindCandidateHash` |
| an effect whose server or tool name contains a line feed cannot exist | `mcp.TestEffectWithLineFeedCannotExist` |
| the effects document for any list parses back to that list | `mcp.TestEffectsRoundTrip` |
| each reviewer's request carries every effect with its arguments and pinned definition | `engine.TestMCPReviewerRequestCarriesEffectsAndApprovalStoresSet`, `engine.TestMCPEveryReviewerSeesEveryEffect` (two reviewers, two effects) |

## History

| Clause | Test |
|---|---|
| a document rendered after this delta begins `syndic-history/v2` and parses back to its fields | `history.TestV2PreambleAndRoundTrip`, `engine.TestHistoryIsV2AndBindsEffectState` |
| a `done` and a `failed` effect carry the result | `history.TestEffectResultCarriedForDoneAndFailed` |
| a result over the history bound is carried as its size and hash | `history.TestEffectOverBoundIsRef` |
| an `uncertain` effect carries none | `history.TestEffectUncertainAndNotRunCarryNoResult` |
| a `pending`, `skipped` or never-applied effect is `not run` | `history.TestHistoryEffectStateMapping`, `history.TestEffectUncertainAndNotRunCarryNoResult` |
| a sent effect of a discarded set is never `not run` | `history.TestSentEffectOfDiscardedSetKeepsState` |
| changing an effect's state changes `context_hash` | `history.TestEffectStateChangesHashAndTrimDropsFields`, `engine.TestHistoryIsV2AndBindsEffectState` |
| `context_from_turn` past a turn removes its effect fields from the document and from no journal row | `engine.TestContextFromTurnLeavesEffectsOutOfDocumentNotJournal`, `history.TestEffectStateChangesHashAndTrimDropsFields` |
| a history with effect fields that does not fit a participant is refused and nothing is shortened | `engine.TestEffectFieldsOversizeHistoryRefusedWithoutTruncation` |
| a `v1` conversation still loads and its stored hashes still verify | `history.TestV1DocumentStillLoadsAndVerifies` |

## Effects, apply

Tests of nested packages (`internal/mcp/local`, `internal/mcp/auth`) are named in prose, as the ledger checker resolves only top-level packages of `internal/`.

| Clause | Test |
|---|---|
| nothing is sent before `/apply`; effects run in order | `engine.TestApplySendsNothingBeforeApplyThenEffectsRunInOrder` |
| Not now and `Esc` send nothing | `tui.TestEffectFormNotNowAndEscSendNothing`, `tui.TestStoppedEffectFormNotNowSendsNothing`, `tui.TestApplyFormNotNowAndEscSendNothing` |
| one confirmation covers the change set and the effects, and no effect is sent unless the change set is `applied` | `tui.TestEffectFormApplySendsOnce`, `engine.TestApplyEffectsOnlyRunAfterTheChangeSetIsApplied` |
| a turn with effects and no change set is applied and discarded by the same requests | `engine.TestApplyEffectOnlyTurnIsDiscardedByTheSameRequest` |
| `submit` and a second `apply` during the effect phase are refused `busy` | `engine.TestApplyIsExclusiveDuringTheEffectPhase` |
| a server error and a request for input mark `failed`; a timeout, a dropped stream, a malformed reply and a deferred result mark `uncertain`; the set is `stopped`, later effects stay `pending`, nothing is re-sent | `engine.TestApplyOutcomesStopTheRun`, `engine.TestApplyStoresFailedRepliesWhole` |
| `apply` on a set stopped at a `failed` or `uncertain` effect sends nothing; `apply` on a set stopped at an unacknowledged `failed` effect does not send the effects after it | `engine.TestApplyOnAStoppedSetSendsNothingAndContinueAfterNamesTheStoppingEffect` |
| `continue_after` naming the stopping effect journals the acknowledgement and runs the next, and naming any other effect is refused | `engine.TestApplyOnAStoppedSetSendsNothingAndContinueAfterNamesTheStoppingEffect`, `engine.TestTurnReplyCarriesEffectSetAndContinueAfterAcknowledges` |
| a set whose acknowledged effects leave nothing pending is `closed` | `engine.TestApplyOnAStoppedSetSendsNothingAndContinueAfterNamesTheStoppingEffect`, `engine.TestApplyAcknowledgedSkippedEffectIsNeverSent` |
| a server whose URL changed after approval, a tool re-pinned after approval, a listing that no longer contains the tool, and arguments carrying 16 bytes of a file the turn read with `file_egress = false` each mark the effect `skipped` and send nothing; a later `apply` re-checks a `skipped` stopping effect and sends it when the check now passes | `engine.TestApplyChecksSkipTheEffectAndALaterApplyRechecks` |
| an engine stopped after `effect_dispatch` is journaled and before the call is sent, and one stopped after it is sent, each recover the effect as `uncertain` and send nothing | `engine.TestApplyCrashAroundTheSendRecoversUncertainAndSendsNothing` |
| two concurrent `apply` requests dispatch each effect at most once | `engine.TestApplyConcurrentRequestsDispatchEachEffectOnce` |
| discarding a set after one effect is `done` leaves that effect `done` in the changes reply and in history | `engine.TestDiscardAfterAnEffectIsDoneKeepsItDoneInTheTurnReplyAndInHistory` (the per-effect states in the turn reply served over the socket, and in the history document of the next turn), `engine.TestDiscardOfAStoppedSetKeepsEffectStates`, `engine.TestHistoryIsV2AndBindsEffectState` |
| after a `skipped` effect is acknowledged and the next effect succeeds, the acknowledged effect is not selected again, is never sent, and the set is `closed` | `engine.TestApplyAcknowledgedSkippedEffectIsNeverSent` |
| after a `failed` effect is acknowledged and every later effect succeeds, the set is `closed` and not `applied` | `engine.TestApplyOnAStoppedSetSendsNothingAndContinueAfterNamesTheStoppingEffect`, `engine.TestTurnReplyCarriesEffectSetAndContinueAfterAcknowledges` |
| an acknowledgement journaled before a crash is in force after recovery | `engine.TestApplyAcknowledgementSurvivesACrashAndIsInForce` |
| with the first effect `done` and the second `pending` the set is `resumable` and the second is dispatched in the same run | `engine.TestApplyResumableSetSendsTheSecondInTheSameRun` |
| an engine stopped after the first effect's outcome is journaled and before the second is dispatched, and one stopped after an acknowledgement is journaled and before the next dispatch, each recover a `resumable` set, send nothing in recovery, and on the next `apply` send the next effect once and no completed or acknowledged effect again | `engine.TestApplyCrashBetweenEffectsRecoversResumable` |
| a set of one effect, and a set whose last effect is being sent, are `in flight` and not final from `effect_dispatch` until the outcome is journaled; the stored canary set exists throughout; a `discard` in that window is refused `busy`; the outcome then recorded gives `applied` or `stopped` | `engine.TestApplyAFinalEffectInFlightIsNotFinalAndRecoversStopped`, `engine.TestApplyTheLastOfTwoEffectsInFlightIsNotFinal`, `engine.TestApplyIsExclusiveDuringTheEffectPhase`, `journal.TestDeriveEffectSetState` |
| an engine stopped in that window recovers the effect as `uncertain` and the set as `stopped` | `engine.TestApplyAFinalEffectCrashedInFlightRecoversUncertain` |
| when containment of a local server fails during an apply, the effect in flight is `uncertain`, later effects stay `pending`, there is one stopping effect, and after its acknowledgement a later local effect is `skipped` by the gate and a later remote effect is sent | `engine.TestApplyContainmentUnverifiedStopsAndTheGateSkipsLaterLocalEffects`, `engine.TestApplyListingContainmentUnverifiedClosesTheGate` |
| `apply` and `continue_after` on an `applied`, a `closed` and a `discarded` set each return the state and dispatch nothing | `engine.TestApplyAndContinueAfterOnAFinalSetDispatchNothing` |
| with two accounts and an otherwise identical configuration, an effect approved under a login to the first is `skipped` after a login to the second, and after a second login to the first | `engine.TestServerIdentityDistinguishesTwoAccountsOfOneConfiguration` (the fake authorization server knows no account: each completed login is an independent grant, which to the client is an account of its own), `engine.TestApplyAfterALoginIsSkippedAndAfterARefreshIsSent`, `mcp.TestServerIdentityAcrossRefreshAndRelogin` |
| a token refresh and a refresh-token rotation leave `server_identity` unchanged and the effect is sent | `engine.TestApplyAfterALoginIsSkippedAndAfterARefreshIsSent`, `mcp.TestServerIdentityAcrossRefreshAndRelogin` |
| replacing a static credential's value changes its generation and `server_identity` | `secretstore.TestStaticGenerationChangesWithValue`, `mcp.TestPresentServerIdentityStatic`, `mcp.TestStaticAuthReplacementChangesIdentityWithoutLeaking`, `mcp.TestEnvSecretReplacementChangesIdentityWithoutLeaking` |
| neither the credential value nor its digest appears in any journal row | TestAcceptReadCallInAReviewTurnLeavesNoCredential and TestAcceptEffectAppliedStoppedAndContinuedLeavesNoCredential in cmd/syndicd (a configured credential run through a review turn and through an apply, then every table of the journal scanned for the value and for its keyed digest), `mcp.TestStaticAuthReplacementChangesIdentityWithoutLeaking`, `mcp.TestEnvSecretReplacementChangesIdentityWithoutLeaking`, `secretstore.TestNoValueOrDigestLeaks`, `mcp.TestCredentialValueNotFormatted` (journal rows of the listing path: `TestListerScrubsListingError` in `internal/mcp/local`) |
| an override of a turn with staged effects shows that they were not approved | `tui.TestOverrideOfTurnWithStagedEffectsSaysTheyWereNotApproved`, `engine.TestMCPOverriddenTurnHasEffectSet` |
| a reply larger than the result bound is stored whole with outcome `done` | `engine.TestApplyStoresALargeReplyWholeAsDone` |

## Local servers, under each supported backend

Each clause is proved under each supported backend by the contract suite `internal/mcp/contracttest` (opt in with `SYNDIC_SANDBOX_TEST=1`; run from `TestLinuxNamespaces` and `TestMacOSSandboxExec` in that directory, with the fixture server in the test binary), by the subtest named in the second column. That package is nested, so its subtests and the tests of `internal/mcp/local` are named without a package prefix; the backend-independent tests that the checker can resolve are in backticks.

| Clause | Test |
|---|---|
| the protocol round-trips over standard input and output | suite subtest protocol_round_trip; `sandbox.TestServerSelfTestConformingPasses`; TestListerListsUnderEachRevision in internal/mcp/local |
| bytes on standard error reach the log and no model | suite subtest stderr_to_log_not_model; TestStderrScrubbed in internal/mcp/local; TestStderrSink in internal/mcp/wire |
| a server process cannot read the workspace with `workspace = "none"` | suite subtest no_workspace_read; `sandbox.TestServerPolicyLocationsAndCapabilities`; `sandbox.TestServerSelfTestEachCheckFailsInTurn` |
| a server process cannot write the workspace copy | suite subtest workspace_copy_read_only; TestLauncherWorkspaceIsReadOnlyAndBaseUntouched in internal/mcp/local |
| a server process cannot open a connection with no network list | suite subtest no_connection; `sandbox.TestServerPolicyLocationsAndCapabilities`; TestLauncherNetworkNeedsProxy in internal/mcp/local |
| the server sees only the fixed and listed environment with `HOME` at its state directory | suite subtests environment and temp_dir_writable; `sandbox.TestServerPolicyEnv`, `sandbox.TestServerPolicyEnvNames`; TestLauncherEnvironmentAndScrub in internal/mcp/local |
| the server process does not survive its instance | suite subtest no_survivor; `sandbox.TestSupervisorTerminatesOnControlEOF`, `sandbox.TestSupervisorTerminatesWhenEngineKilled` |
| with `instance = "turn"` a value an author's call stored in the server is absent from a reviewer's instance, with `state = "fresh"` | suite subtest turn_instance_isolated_fresh; `mcp.TestStateFreshIsEmptyAndRemoved`; `mcp.TestStateKeysAreDistinct` |
| the same, with `state = "persistent"` | suite subtest turn_instance_isolated_persistent; `mcp.TestStatePersistentKeptAndReused`; `mcp.TestStateKeysAreDistinct` |
| conversations in two workspaces use two persistent directories for a turn instance, with and without the workspace grant | suite subtests two_workspaces_two_directories and two_workspaces_two_directories_scratch; `mcp.TestStateKeysAreDistinct` |
| the run instance uses one directory and the participants reply says it is shared across workspaces | suite subtest run_instance_shared; `engine.TestParticipantsReplyListsALocalServer`; TestRunInstanceIsSharedAndSurvivesCancel in internal/mcp/local |
| a second instance on a locked persistent directory is not started | suite subtest locked_state_dir_not_started; `mcp.TestStateLockExclusive`; `mcp.TestInstanceLockExistsBeforeTheStartIsJournaled` |
| a listing instance receives no call and leaves no state | suite subtest listing_instance_no_call_no_state; `mcp.TestStateListingNeverPersistent`; TestListerEndedInstanceLeavesNoLock in internal/mcp/local |
| an apply instance is created for an apply under `instance = "turn"`, has no workspace, and ends with the apply | suite subtest apply_instance; `engine.TestApplyKeysTheApplyInstanceByTheStagingAuthorAcrossARosterChange`; TestCancelledCallEndsTurnAndApplyInstances in internal/mcp/local |
| `instance = "run"` with `workspace = "scratch"` is refused at load | `config.TestMCPTransportSettings` |
| after the author stages a change, the next call to a workspace server is served by a new process whose recorded `overlay_sha256` is the new one | suite subtest overlay_change_restarts; `mcp.TestTurnWorkspaceRestartsOnOverlayChange`; TestCallerScratchOverlayChangeRestartsOnFreshCopy in internal/mcp/local |
| a cancelled call ends a turn instance and leaves the run instance | suite subtests cancelled_call_ends_turn_instance and cancelled_call_leaves_run_instance; `mcp.TestTurnWorkspaceRestartsAfterCancelledCall`; `engine.TestMCPCallInFlightIsAbandonedWhenTheTurnIsCancelled`; TestCancelledCallEndsTurnAndApplyInstances and TestRunInstanceIsSharedAndSurvivesCancel in internal/mcp/local |
| a proxied connection is journaled before it opens with server, instance and call | suite subtest proxy_connection_journaled_with_server_instance_call; `execproxy.TestConnectAllowedJournaledBeforeOpen`; `execproxy.TestMCPStoreJournalRecordsInstanceAndCall` |
| the listener is closed when termination begins | suite subtest proxy_listener_closed_when_termination_begins; `execproxy.TestInstanceProxyBeginTerminationClosesEverything` |
| no connection opens after the instance ends or outside its owner's life | suite subtests proxy_background_connection_journaled_and_stops_with_instance and proxy_no_connection_outside_owner_life; `execproxy.TestInstanceProxyRequiresOwnerLive`; `execproxy.TestInstanceProxyNeedsOwnerCheck` |
| every instance has `mcp_instance_started` in the journal before its process starts and `mcp_instance_ended` only after confirmation | suite subtest instance_journal_order; TestInstanceStartJournaledBeforeProcessAndEndAfterConfirmation and TestInstanceEndNotConfirmedStaysUnresolved in internal/mcp/local; `mcp.TestInstanceLockExistsBeforeTheStartIsJournaled` |
| an engine start after an unclean stop resolves each unresolved instance to one or the other and keeps its directories until then | suite subtests unclean_stop_resolved_confirmed and unclean_stop_resolved_unverified; `engine.TestStartResolvesUnresolvedInstances` |
| a backend that never confirms a server's termination yields the journaled failure, retained directories, a closed gate that stops later commands and later server starts, no local MCP tool offered, and no continuation after a terminal transition or at recovery | suite subtest containment_never_confirmed; `engine.TestApplyContainmentUnverifiedStopsAndTheGateSkipsLaterLocalEffects`, `engine.TestApplyListingContainmentUnverifiedClosesTheGate`, `engine.TestListingContainmentUnverifiedClosesTheGate`, `engine.TestStartResolvesUnresolvedInstances`; `sandbox.TestServerSelfTestUnverifiedContainmentClosesGate`; TestBackendWithoutPipesUnconfirmedStaysUnresolved in internal/mcp/local |
| a gate closed by a command stops server starts | suite subtest gate_closed_by_command_stops_server_starts; `engine.TestGateClosedByCommandStopsServerStarts`; `mcp.TestServerStartIsAtomicWithGateClose` |
| each self-test failure leaves local servers unoffered and is named | suite subtest self_test_offers and SelfTestFailures (TestSelfTestFailures in internal/mcp/contracttest); `sandbox.TestServerSelfTestEachCheckFailsInTurn`, `sandbox.TestServerSelfTestNoPipesFails`; TestNewRunUnsupportedBackendRunsNoSelfTest and TestNewRunNoBackend in internal/mcp/local |

## Remote servers

| Clause | Test |
|---|---|
| a plain-HTTP URL whose host is not a loopback literal is refused at load | `config.TestMCPTransportSettings` |
| a redirect is not followed | TestRedirectNotFollowed in internal/mcp/remote; TestCurrentHTTPFollowsNoRedirectAndRetriesNothing in internal/mcp/client |
| a configured loopback-literal URL is connected on loopback | TestLoopbackLiteralConnectsOnLoopback in internal/mcp/remote |
| a configured hostname that resolves to loopback is refused whatever `address_allow` holds | TestNameResolvingToLoopbackRefused in internal/mcp/remote |
| a private address is refused without a matching `address_allow` range | TestPrivateNeedsAddressAllow in internal/mcp/remote |
| an `address_allow` range outside the private ranges is refused at load | `config.TestMCPTransportSettings` |
| link-local is refused whatever the settings hold | TestLinkLocalRefusedWhateverSettings in internal/mcp/remote |
| the credential is sent to the configured server and to no other | `mcp.TestCredentialSentToConfiguredServerOnly`; TestCredentialSentToConfiguredOriginOnly in internal/mcp/remote |
| the credential appears in no journal row, event, transcript item or model request | TestAcceptReadCallInAReviewTurnLeavesNoCredential and TestAcceptEffectAppliedStoppedAndContinuedLeavesNoCredential in cmd/syndicd (the journal rows, the events and every request any participant's adapter received are scanned for the credential); `mcp.TestScrubListCoversCredentialsAndEnv`, `mcp.TestCredentialValueNotFormatted`, `mcp.TestHeaderSetBareTokenScrubbed`, `mcp.TestEnvSecretReplacementChangesIdentityWithoutLeaking` |

## Authorization, against the fake authorization server

Tests of nested packages (`internal/mcp/auth`, `cmd/syndic`) are named in prose, as the ledger checker resolves only top-level packages of `internal/`.

| Clause | Test |
|---|---|
| login completes with PKCE S256 and sends `resource` in the authorization and token requests | TestLoginCompletesWithPKCEAndResource in internal/mcp/auth |
| resource metadata naming another resource, issuer metadata naming another issuer, metadata without S256, a response with a wrong `iss`, a response without `iss` when the metadata promised one, a wrong `state` and a replayed `state` are each refused and store nothing | TestLoginRefusedStoresNothing, TestLoginReplayedStateRefused and TestDiscoverRejectsBadMetadata in internal/mcp/auth |
| a response without `iss` when none was promised is accepted | TestLoginMissingISSAcceptedWhenNotPromised in internal/mcp/auth |
| an issuer on a private address is refused before any connection unless its origin is in `auth_origins`, and with it listed its metadata is fetched and the login completes | TestDiscoverUnlistedLoopbackIssuerRefusedBeforeConnection, TestDiscoverListedLoopbackIssuer and TestDiscoverPrivateIssuerEndToEnd in internal/mcp/auth |
| a token endpoint on a private address named by a public issuer's metadata is refused unless its origin is listed | TestDiscoverPublicIssuerPrivateTokenEndpoint in internal/mcp/auth |
| a metadata document naming a loopback endpoint whose origin is not in `auth_origins` is refused, and one naming a loopback-literal endpoint whose origin is listed is used | TestDiscoverLoopbackEndpointNeedsListing in internal/mcp/auth |
| every discovery connection goes to the address that was validated | TestDiscoverConnectsToValidatedAddress in internal/mcp/auth |
| no credential is sent in a discovery request | TestDiscoverUnlistedLoopbackIssuerRefusedBeforeConnection and TestDiscoverPublicIssuerPrivateTokenEndpoint in internal/mcp/auth |
| each of the three client-identity routes is used when the fake server accepts only that one | TestClientIdentityRoutes in internal/mcp/auth |
| tokens for two resources on one host are stored and used separately | TestLoginTwoResourcesStoredSeparately in internal/mcp/auth |
| a registration is not used with a second issuer | TestRegistrationNotUsedWithSecondIssuer in internal/mcp/auth |
| an expired token is refreshed before the call, two concurrent calls cause one refresh, and a rotated refresh token is in the store before the new access token is used | TestExpiredTokenRefreshedBeforeTheCall, TestOneRefreshForConcurrentCalls and TestRotatedRefreshTokenStoredBeforeUse in internal/mcp/auth |
| an issuer change in the resource's metadata stops use of the stored tokens | TestIssuerChangeStopsUseOfStoredTokens in internal/mcp/auth |
| a missing-scope reply is a tool error naming the scope and requests nothing | TestMissingScopeIsAToolErrorNamingIt in internal/mcp/auth; `engine.TestTurnCallWithALoginFailure` |
| a failed refresh yields a tool error, or a `skipped` effect at apply, and opens no login | `engine.TestTurnCallWithALoginFailure`, `engine.TestApplyWithAFailedRefreshIsSkippedAndOpensNoLogin`; TestRejectedRefreshMarksTheLoginUnusable in internal/mcp/auth |
| a token value placed in a server's result, in its error text and in a local server's standard error is scrubbed before the log, the journal and the model | `engine.TestMCPCallResultIsScrubbed`, `mcp.TestScrubListCoversCredentialsAndEnv`; TestStderrScrubbed in internal/mcp/local |

## Egress

| Clause | Test |
|---|---|
| with `file_egress = false`, arguments carrying 16 bytes read from a file or from an attachment are refused before the referee | `engine.TestMCPCallPresendChecksRefuseBeforeTheReferee`, `engine.TestMCPCallPresendRefusesBytesOfAFileRead` |
| the same for 16 bytes from command output or from an `effect` field of history | `engine.TestMCPPresendCheckSeesCommandOutputAndEffectFields` |
| the same for 16 bytes from a workspace server's result earlier in the same tool step | `engine.TestMCPTaintResultEntersTheCanary` |
| refused in a string value, in a member name, base64-encoded, and split across two string values | `tools.TestCheckMCPArgumentsCanary`, `tools.TestCheckMCPArgumentsAttachedAndNestedEncodings`, `engine.TestMCPCallPresendChecksRefuseBeforeTheReferee` |
| a string over the shape limit is refused | `tools.TestCheckMCPArgumentsShape`, `engine.TestMCPCallPresendChecksRefuseBeforeTheReferee` |
| with `file_egress = true` both pass and the participants reply names the exposed participants | `engine.TestMCPCallFileEgressSkipsThePresendChecks` |
| a result of a server with `file_egress = true` enters the canary, and a preset granting its tool is treated as granting `read` | `engine.TestMCPTaintFileEgressResultEntersTheCanary`, `engine.TestMCPTaintFileEgressGrantTaintsTheTurn`, `config.TestMCPGrantOfFileHoldingServerIsRead`, `config.TestMCPFileHoldingByConfiguration` |
| after a call under `workspace = "scratch"` or `file_egress = true`, removing that setting leaves the server file-holding, under a new roster name as well, across an engine restart, and in a conversation with another workspace, and its results still enter the canary and its presets still need eligible endpoints | `engine.TestMCPTaintMarkSurvivesRemovalAndRestart`, `config.TestMCPMarksSurviveConfigurationChange` |
| a local server with `file_egress = true` and persistent state, then given another command and `file_egress = false`, opens the same directory and is file-holding by the directory's mark, and a preset granting its tool still needs eligible endpoints | `engine.TestMCPTaintDirectoryMarkSurvivesAnotherCommand`, `config.TestMCPDirectoryMarkFollowsThePersistentDirectory` |
| an engine stopped after a mark is journaled and before the server process starts or the call is sent recovers with the mark and nothing sent | `engine.TestMCPTaintStopAfterMarkRecoversMark` (before the process starts), `engine.TestMCPTaintStopAfterEgressMarkBeforeSendRecoversMark` (a `file_egress` call, before it is journaled or sent) |
| in no run is a workspace copy opened to a server or a file-bearing call sent before its mark is in the journal | `engine.TestMCPTaintMarksPrecedeTheFirstCall`, `engine.TestMCPTaintWorkspaceStartMarks`, `mcp.TestInstancesBeforeStartMarksWorkspaceStarts` |
| a listing marks nothing | `engine.TestMCPTaintListingMarksNothing`, `engine.TestMCPTaintLookupServerMarksNothing` |
| a server process started with a workspace copy and a persistent directory has both marks in the journal before it starts, and a later server on that directory without the workspace is file-holding | `engine.TestMCPTaintWorkspaceStartMarksBothBeforeTheProcess`, `engine.TestMCPTaintDirectoryMarkSurvivesAnotherCommand` |
| `syndic mcp clear-provenance` removes the destination's mark under every roster name, deletes the server's marked persistent directories, and journals both records with the destination | TestClearProvenanceClearsEveryNameAndDeletesDirectories and TestClearProvenanceIgnoresOtherDestination in cmd/syndic; `journal.TestMCPMarksAndClear` |
| it is refused while an engine is running, a shared instance alive included, and while a directory of that server is retained after a containment failure | TestClearProvenanceRefusedWhileEngineRuns and TestClearProvenanceRefusedWhileInstanceUnresolved in cmd/syndic |
| after an engine is killed while a server's descendant process survives, the command, run before any engine start, obtains the lock and is refused, deletes nothing and clears no mark, with no containment failure yet journaled | TestClearProvenanceRefusedWhileInstanceUnresolved in cmd/syndic |
| after an engine start has resolved that instance as ended the command succeeds, and after it has resolved it as containment unverified the command is still refused | TestClearProvenanceRefusedWhileInstanceUnresolved in cmd/syndic; `engine.TestStartResolvesUnresolvedInstances` |
| when one directory cannot be deleted, and when the command is stopped after the first record and before the second, every mark is still in force at the next engine start, and a second run completes | TestClearProvenanceFailedDeletionKeepsMarksAndRerunCompletes and TestClearProvenanceStoppedAfterFirstRecordLeavesMarks in cmd/syndic |
| a preset granting a workspace server's tool with a participant on an endpoint v5's egress rule rejects is refused at load, and a turn under such a preset is file-tainted | `config.TestMCPGrantOfFileHoldingServerIsRead`, `engine.TestMCPTaintMarkIsReadBeforePresetsAreChecked`, `engine.TestMCPTaintFileEgressGrantTaintsTheTurn` |
| with `tools.allow_web_with_read = false`, a preset granting `read` and a remote MCP tool, a preset granting `read` and a tool of a local server with a network list, and a local server with both the workspace and a network list are each refused at load | `config.TestPresetMCPWebWithRead`, `config.TestMCPWebParticipants`, `config.TestMCPFileHoldingWebWithFile` |
