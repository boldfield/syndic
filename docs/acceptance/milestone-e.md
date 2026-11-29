# Milestone E acceptance ledger

This ledger closes milestone E. It maps every clause of the E paragraphs of
section 7 ("Acceptance") of `docs/design/v5-delta-conversations-revision-tools.md`
(ratified revision 5) to the executing tests that prove it, audits the places
where milestone D's clauses and milestone E's meet, and carries the original v4
gates forward to the tool features. Together with `docs/acceptance/milestone-d.md`
it is the whole of section 7: the index below says which document holds each
paragraph.

Every table row names tests as `<package directory>.<TestName>`.
`TestV5ToolsLedger` in `internal/tui/v5_tools_acceptance_test.go` reads the
design and this file and fails when:

- a clause of an E paragraph of section 7 is not a row of its section here,
  word for word, or a row here is not a clause of the design;
- a row names no test, or names one that does not exist in the package it
  names;
- a named test calls `Skip` (the one platform skip it allows is
  `mkfifo unavailable` in `internal/journal`) or returns early under
  `testing.Short()` (running a smaller case under `-short` is allowed);
- a row marked `[gap n]` has no entry under "Open gaps", or the reverse;
- a section 7 paragraph is missing from the index.

The guard reads only the bodies of the tests a row names. A skip in a helper
those tests call is outside it; `internal/acceptance` has its own guard against
that (`TestCoverage_NoBareSkips`).

Nothing here contacts a real endpoint or needs a credential: the tests use the
fake adapter, `httptest`, temporary files and temporary Unix sockets. Milestone
E stays API-only: CLI backends, shell, MCP and the spending ceiling are not part
of it.

## Index of section 7

| Paragraph | Ledger |
| --- | --- |
| Corrections | `docs/acceptance/milestone-d.md`, section Corrections |
| Budget | `docs/acceptance/milestone-d.md`, section Budget; the tool-attempt and referee-decision parts are in "D and E meeting" below |
| Conversations | `docs/acceptance/milestone-d.md`, section Conversations |
| Context | `docs/acceptance/milestone-d.md`, section Context |
| Revision | `docs/acceptance/milestone-d.md`, section Revision; the cited-results clause is in "D and E meeting" below |
| TUI | `docs/acceptance/milestone-d.md`, section TUI; the tools half of the design's TUI text (section 6) is in "TUI of the tools" below |
| Tools | this document, section Tools |
| Egress | this document, section Egress |
| Pre-send checks | this document, section Pre-send checks |
| Referee | this document, section Referee |
| Reviewer tools | this document, section Reviewer tools |
| Start-time probing | `docs/acceptance/milestone-d.md`, section Start-time probing |
| Process | `docs/acceptance/milestone-d.md`, section Process |

## Tools

| Clause | Tests |
| --- | --- |
| an author without `tool_calls: yes` is refused | `internal/acceptance.TestTools_AuthorWithoutToolCallsRefused` |
| a path outside the workspace, through a symbolic link, or matching a protected pattern is refused and journaled | `internal/acceptance.TestSnapshot_ConfinedPathsRefused` |
| a path swapped for a symbolic link between the check and the open is refused at open | `internal/acceptance.TestSnapshot_ComponentSwappedInsideWalkRefused` |
| `web_fetch` refuses a non-`http(s)` scheme and any URL resolving to a loopback, private, link-local, multicast, unspecified or IPv4-mapped address, including a redirect target that does | `internal/tools.TestScreenSchemeRuleRunsWithoutAllowlist`, `internal/tools.TestValidateAddress`, `internal/tools.TestForbiddenResolutionsRefusedWithoutDial`, `internal/tools.TestForbiddenIPLiteralsRefused`, `internal/tools.TestWebFetchSameHostHopAddressRefusedWithoutDial` |
| a preset with `read` and `web` is accepted by default and refused at roster load with `tools.allow_web_with_read = false` | `internal/config.TestAllowWebWithReadValidation`, `internal/acceptance.TestReviewer_WebWithReadAcceptedByDefaultRefusedWhenOff` |
| with the combination in effect the participants reply names the exposed participants and the engine's start log states it | `internal/config.TestFileWebExposed`, `internal/engine.TestParticipantsFileWebExposureAcrossRoles`, `internal/tui.TestParticipantsShowFileWebPolicyAndMissingReferee` [gap 1] |
| every fetch is journaled with its URL before the request is sent | `internal/engine.TestWebFetchURLJournaledBeforeRequestIsSent`, `internal/acceptance.TestPresend_FetchRefusalsJournaled` |
| a protected file cannot be read by any tool of any role | `internal/workspace.TestConfinedProtectedPaths_DotEnv`, `internal/workspace.TestConfinedWriteFileProtected`, `internal/workspace.TestConfinedStatProtected`, `internal/tools.TestSearchFilesWholeWorkspaceSkipsProtectedAndBinary`, `internal/acceptance.TestSnapshot_ConfinedPathsRefused` |
| a write leaves the workspace byte-identical until `apply` | `internal/tools.TestWorkspaceByteIdenticalBeforeApply` |
| a second read of a path in the same turn returns the snapshot content after the live file changed | `internal/acceptance.TestSnapshot_SecondReadFrozen` |
| a second `list_dir` returns the recorded entries after a file was added to the live directory | `internal/acceptance.TestSnapshot_SecondListDirFrozen` |
| a second `search_files` over the same scope does not see a file created after the first | `internal/acceptance.TestSnapshot_SecondSearchFrozen` |
| a path observed absent stays absent for the turn after it is created live | `internal/acceptance.TestSnapshot_AbsentStaysAbsent` |
| a name missing from a recorded listing reads `not found` after it is created live | `internal/acceptance.TestSnapshot_MissingNameNotFound` |
| a path recorded absent is left out of a later listing of its parent though the live directory has it | `internal/acceptance.TestSnapshot_AbsentOmittedFromListing` |
| a listed name whose file is deleted before its first read returns `snapshot_conflict` and records nothing | `internal/acceptance.TestSnapshot_ListedDeletedConflict` |
| a staged creation appears in `list_dir` and `search_files` and disappears from both on `unstage` | `internal/acceptance.TestSnapshot_StagedCreationOverlay` |
| a directory holding one file named `a\nb` and one holding files `a` and `b` produce different `entries_sha256` | `internal/acceptance.TestSnapshot_NewlineNamesDistinctEntries` |
| two concurrent first reads of one path by two reviewers produce one snapshot record | `internal/acceptance.TestSnapshot_ConcurrentFirstReadsOneRecord` |
| a reviewer's read of a path the author read returns the same bytes | `internal/acceptance.TestSnapshot_ReviewerReadsAuthorBytes` |
| a path first read by a reviewer bumps `snapshot_version`, is recorded on that reviewer's verdict with the version, does not change the candidate hash, and the next round's author read of it returns the recorded bytes | `internal/acceptance.TestSnapshot_ReviewerFirstReadBumpsVersion` |
| a result with calls under finish `length` fails acceptance and executes nothing | `internal/acceptance.TestTools_CallsUnderLengthFailAcceptance` |
| a result with calls under finish `stop` is malformed | `internal/acceptance.TestTools_CallsUnderStopAreMalformed` |
| a result with calls under a content-filter finish fails acceptance and executes nothing | `internal/acceptance.TestTools_CallsUnderContentFilterFailAcceptance` |
| a call whose turn is cancelled while its referee decision is awaited is journaled `abandoned` and sends nothing | `internal/engine.TestWebSearchAbandonedWhenStepEndsDuringWaits`, `internal/engine.TestToolStepCancelDuringWaitAbandonsRest` |
| the reviewer's request contains the diff and every author tool result verbatim | `internal/engine.TestReviewerReceivesDiffAndAuthorEvidence`, `internal/acceptance.TestTools_ReviewerRequestCarriesAuthorResultsVerbatim` |
| the diff is regenerated byte-identically from the journal after the workspace changed | `internal/engine.TestDiffRegeneratedIndependentOfLiveWorkspace` |
| changing a tool result, a staged file or a snapshotted base changes the candidate hash | `internal/engine.TestAuthorOnlyEvidenceChangesCandidateHash`, `internal/observation.TestCandidateAuthorEvidenceMutationChangesHash`, `internal/observation.TestStagedFileAndSnapshottedBaseChangeCandidateHash`, `internal/candidate.TestHashChangesWithResultSHA256`, `internal/candidate.TestHashChangesWithChangesHash` |
| `unstage` removes a staged creation and the next read sees the base | `internal/tools.TestCreationVisibleInListAndSearchThenRemovedOnUnstage`, `internal/tools.TestUnstageRestoresBaseOfEdit` |
| a late tool step is quarantined and executes nothing | `internal/acceptance.TestTools_LateToolStepQuarantined`, `internal/engine.TestLateToolStepIsQuarantinedAndRunsNothing` |
| a call naming a tool the role does not have is answered with a tool error and the other calls in the step still run | `internal/acceptance.TestTools_RoleGateAnswersCallAndRunsTheRest` |
| `apply` with a changed base writes nothing and the change set stays `appliable` | `internal/acceptance.TestApply_ChangedBaseWritesNothing` |
| `apply` twice writes once and the second returns `state: "applied"` | `internal/acceptance.TestApply_TwiceWritesOnce` |
| a retry after a partial apply writes the pending files, skips the done ones and reports a conflicting one by name, leaving the state `conflict` | `internal/acceptance.TestApply_PartialRetry` |
| a crash between two renames is recovered with each file reported done, pending or `conflict` and the state recorded `partial` | `internal/acceptance.TestApply_CrashRecoveredPartial` |
| a second `apply` while one runs, an `apply` while a turn is open and a `submit` while an apply runs are each refused `busy` | `internal/acceptance.TestApply_BusyRefusals` |
| a missing workspace root returns `workspace_missing` and writes nothing | `internal/acceptance.TestApply_WorkspaceMissing` |
| `discard` moves a `partial` and a `conflict` change set to `discarded` | `internal/acceptance.TestApply_DiscardPartialAndConflict` |
| recovery of an unfinished apply writes nothing | `internal/acceptance.TestApply_RecoveryWritesNothing` |
| an apply whose workspace directory is renamed after the root is opened completes against the renamed directory | `internal/journal.TestApplyFollowsRelocatedRootAndRefusesSpecialFile` |
| a file edited between classification and rename is caught by the pre-rename re-verification and reported `conflict` | `internal/journal.TestApplyEditAfterClassificationDetectedAsConflict` |
| history carries the change set's state and each path's own outcome | `internal/acceptance.TestApply_HistoryCarriesStateAndOutcomes` |
| a change set discarded after two of three files were applied shows state `discarded` with two paths `applied` and one `not applied`, in history and in the `changes` tab | `internal/acceptance.TestApply_DiscardAfterTwoOfThreeShowsOutcomes` |
| a target replaced by an atomic save (new inode, different content) between classification and the write is caught by the re-open and reported `conflict`, and the old descriptor is not consulted | `internal/journal.TestApplyAtomicSaveReplacementDetectedAsConflict` |
| a path with base `absent` whose name appears before the write is a `conflict` and the existing file is untouched | `internal/journal.TestApplyConcurrentCreateAtTempStageDetectedAsConflict` |
| `discard` leaves the change set, bases and diffs in the journal | `internal/acceptance.TestApply_DiscardKeepsJournalEvidence` |
| a later turn staging the same path leaves the earlier change set appliable | `internal/journal.TestApplyOldProposalSurvivesOverlappingStaging` |
| the adapter executes no tool | `internal/acceptance.TestTools_AdapterExecutesNoTool` |
| a solo preset with `write` is invalid | `internal/config.TestValidateViolations` |
| at the author's call bound the next request carries no tool definitions, a tool call in its reply ends `tool_limit`, and a plain reply is the candidate | `internal/acceptance.TestTools_AuthorBoundFinalNoToolAttempt`, `internal/acceptance.TestTools_AuthorToolStepAtBoundEndsToolLimit` |

## Egress

| Clause | Tests |
| --- | --- |
| a preset whose author has `write` and whose reviewer is on an endpoint outside `tools.file_egress_destinations` is refused at roster load naming the diff route | `internal/acceptance.TestEgress_WriteOnlyDiffRouteRefusedAtLoad` |
| a preset with no `read` and no `write` anywhere is accepted on any endpoints | `internal/acceptance.TestEgress_NoReadNoWriteAcceptedOnAnyEndpoint` |
| a submit under that preset to a conversation whose earlier turn ran with `read` is refused `egress` with route `history` when a participant's endpoint is outside the destinations, and accepted when all are inside | `internal/acceptance.TestEgress_TaintedConversationHistoryRoute` |
| the same refusal holds when the only tainted turn is trimmed out by `context_from_turn` and a tool-free turn written after it is in view | `internal/acceptance.TestEgress_TrimCannotClearTaint` |
| a turn's `file_tainted` is set when any earlier turn of its conversation is tainted, whether or not that turn is in the included history | `internal/acceptance.TestEgress_FileTaintedSetTransitively` |
| a request with tool definitions and tool results reserves the rendered size including definitions, schemas, call arguments and framing, and a request whose definitions alone exceed the admission bound is refused before dispatch | `internal/acceptance.TestEgress_ToolRequestReservesRenderedSize`, `internal/acceptance.TestEgress_DefinitionsAloneExceedAdmissionBound` |

## Pre-send checks

| Clause | Tests |
| --- | --- |
| the canary refuses a URL carrying 16 bytes from a file read this turn, from a staged write, from a staged path's base content, from a reviewer diff and from the history document, each percent-encoded, base64-encoded, hex-encoded, base64-of-hex and hex-of-base64, in a query value, in a path segment and in a hostname label | `internal/acceptance.TestPresend_CanaryEncodingsSourcesPositions` |
| a 15-byte match is not refused | `internal/acceptance.TestPresend_CanaryFifteenBytes` |
| a URL over 2048 bytes is refused | `internal/acceptance.TestPresend_URLLength` |
| a hostname label over 63 bytes and a hostname over 253 bytes are refused | `internal/acceptance.TestPresend_HostnameLengths` |
| a value encoded three levels deep is not decoded | `internal/acceptance.TestPresend_CanaryThreeLevelsNotDecoded` |
| a 49-byte value at entropy 4.6 is refused and a 48-byte value is not, in a hostname label as in a query value | `internal/acceptance.TestPresend_EntropyBoundary` |
| the eleventh fetch to one host is refused | `internal/acceptance.TestPresend_PerHostCount` |
| the twenty-first fetch in a turn is refused | `internal/acceptance.TestPresend_TurnCount` |
| no name resolution occurs for a URL the checks or the referee refuse, verified with a resolver stub that records queries | `internal/acceptance.TestPresend_NoResolutionForRefused` |
| resolution occurs once, after the referee's allow | `internal/acceptance.TestPresend_ResolutionOnceAfterReferee` |
| the connection is pinned to the validated address | `internal/acceptance.TestPresend_ConnectionPinned` |
| a same-host redirect target is checked by every rule and the referee before it is resolved or requested | `internal/acceptance.TestPresend_SameHostRedirectRechecked` |
| the fourth hop is refused | `internal/acceptance.TestPresend_FourthHopRefused` |
| a cross-host redirect is returned as a result and not followed | `internal/acceptance.TestPresend_CrossHostRedirectNotFollowed` |
| `*.example.com` does not match the apex and `**.example.com` does | `internal/acceptance.TestPresend_AllowlistWildcards` |
| an IP literal is refused when an allowlist is set | `internal/acceptance.TestPresend_AllowlistIPLiteral` |
| a `web_search` query is checked by the canary and refereed, and the provider host is not resolved for a refused query | `internal/acceptance.TestPresend_SearchCheckedRefereedUnresolved` |
| every refusal is journaled with the rule and the URL | `internal/acceptance.TestPresend_RefusalsJournaled`, `internal/acceptance.TestPresend_FetchRefusalsJournaled` |

## Referee

| Clause | Tests |
| --- | --- |
| the referee request matches the template byte for byte and contains no tool result, no candidate text, no `write_file`, `edit_file`, `read_file` or `unstage` argument and no other participant's calls | `internal/acceptance.TestReferee_PayloadMatchesGoldenAndAuthorizedFieldsOnly` |
| a roster granting `web` on an endpoint with no `referee_model` is refused at load naming the endpoint | `internal/acceptance.TestReferee_NoRefereeModelRefusedAtLoad` |
| a `referee_endpoint` naming a local endpoint moves that endpoint's referee there and one naming a non-local endpoint is refused at load | `internal/acceptance.TestReferee_RefereeEndpointLocalMovesRefereeNonLocalRefused` |
| a referee model with no record on a `flat` endpoint is probed at start | `internal/acceptance.TestReferee_FlatEndpointRefereeProbedAtStart` |
| a referee model with no usable probe record leaves `web` unoffered on that endpoint and the participants reply says so | `internal/acceptance.TestReferee_UnprobedRefereeLeavesWebUnoffered` |
| a referee `deny` yields a tool error and the calling attempt continues | `internal/acceptance.TestReferee_DenyYieldsToolErrorAndCallerContinues` |
| a referee timeout, adapter error, provider refusal, malformed reply and tool-call reply each yield deny | `internal/acceptance.TestReferee_DispatchedFailuresEachDeny` |
| a late referee `allow` is quarantined and does not authorize the fetch | `internal/acceptance.TestReferee_LateAllowAfterCancelAuthorizesNothing` |
| a referee dispatch that would exceed the turn budget is refused and the turn ends `budget:turn` | `internal/acceptance.TestReferee_ReservationFailureEndsBudgetTurn` |
| the referee is not consulted for a URL the deterministic checks refused | `internal/acceptance.TestReferee_NotConsultedForCheckRefusedQuery` |
| a referee decision is reserved, admitted with its full request, charged and reconciled | `internal/acceptance.TestReferee_DecisionReservedAdmittedChargedReconciled` |
| the manifest carries the referee model and template hash per endpoint | `internal/acceptance.TestReferee_ManifestCarriesRefereeModelAndTemplateHash` |
| the transcript shows the decision under the call | `internal/acceptance.TestReferee_TranscriptShowsDecisionUnderCall` |

## Reviewer tools

| Clause | Tests |
| --- | --- |
| `reviewer_tools` naming `write` is invalid at roster load | `internal/acceptance.TestReviewer_WriteToolInvalidAtLoad` |
| a reviewer without `tool_calls: yes` is refused when the preset sets `reviewer_tools` | `internal/acceptance.TestReviewer_WithoutToolCallsRefused` |
| a reviewer's lookup result appears in that reviewer's next request and in no other participant's request in any round, except a result its block cites, which appears in the author's revision request | `internal/acceptance.TestReviewer_LookupResultStaysWithItsReviewer` |
| a reviewer result with tool calls and envelope text is treated as a tool step | `internal/acceptance.TestReviewer_ToolCallsWithEnvelopeTextIsToolStep` |
| at the reviewer bound the next request carries no tool definitions, and a tool call in its reply fails the reviewer | `internal/acceptance.TestReviewer_BoundWithholdsDefinitionsAndToolCallFails` |
| a reviewer's `read` returns staged content for a staged path | `internal/engine.TestReviewerLoopReadSeesStagedCandidate` |
| a preset with author `read` and reviewer `web` is accepted by default with the reviewers named as exposed, and refused with `tools.allow_web_with_read = false` | `internal/acceptance.TestReviewer_WebWithReadAcceptedByDefaultRefusedWhenOff`, `internal/engine.TestParticipantsFileWebExposureAcrossRoles` |
| a preset with only reviewer `web` is accepted under either value and names no one as exposed, and under `false` a submit with it to a tainted conversation is refused `egress` with route `history` | `internal/acceptance.TestReviewer_WebOnlyAcceptedAndRefusedWhenTainted`, `internal/config.TestFileWebExposed` |
| the verdict record lists the reviewer's tool result ids | `internal/acceptance.TestReviewer_VerdictRecordListsResultIDs` |
| two candidates with identical author output and different reviewer lookups have the same candidate hash | `internal/acceptance.TestReviewer_CandidateHashIgnoresLookups` |
| a repair request carries no tool definitions | `internal/acceptance.TestReviewer_RepairCarriesNoDefinitions` |

## TUI of the tools

Section 6 of the design says what the user sees of the tools: the `changes`
tab, the chat's progress lines and lookup count, and the `/apply` and
`/discard` controls. Each of these drives `App.Update` and asserts `App.View`
or the frame the App sends.

| Clause | Tests |
| --- | --- |
| The `changes` tab shows the staged diff, the base check result and the applied state | `internal/tui.TestV5ChangesTabShowsDiffBaseCheckAndAppliedState`, `internal/tui.TestChangesTabShowsExactDiffAndState`, `internal/tui.TestChangesTabBaseCheckAgainstTheWorkspace` |
| A change set discarded after two of three files were applied shows `discarded` with two paths `applied` and one `not applied` in the `changes` tab | `internal/tui.TestV5ChangesTabShowsDiffBaseCheckAndAppliedState`, `internal/tui.TestChangesTabPartialDiscardShowsPathEffects` |
| During a turn the chat's progress line shows each tool call as one line: role, name, target and status, with `referee: deny` where the referee denied it; reviewers are named `reviewer 1` and `reviewer 2` | `internal/tui.TestV5ProgressLinesNameRoleToolTargetAndStatus`, `internal/tui.TestToolProgressLinesNameRoleToolTargetAndStatus`, `internal/tui.TestToolProgressShowsACallWithoutResultAsRunning` |
| The approval line is followed by the count of lookups the reviewers made | `internal/tui.TestV5ApprovalLineIsFollowedByTheLookupCount`, `internal/tui.TestApprovalLineIsFollowedByTheLookupCount`, `internal/tui.TestLookupCountIsUniqueAcrossRevisionRounds` |
| `/apply` opens a form that names the change set, the paths and the diff, and sends `apply` only on the user's choice; `/discard` sends `discard` | `internal/tui.TestV5ApplyAndDiscardControls`, `internal/tui.TestApplyFormShowsIdentityPathsDiffAndChoices`, `internal/tui.TestApplyFormNotNowAndEscSendNothing`, `internal/tui.TestDiscardCommandSendsDiscard` |
| A conflicting path is named in the form and `apply` is refused | `internal/tui.TestApplyFormNamesConflictingPathsAndRefusesApply` |

## D and E meeting

Where a clause of a D paragraph names something only milestone E supplies, or
a tool feature changes what a D clause promised, the clause and its tests are
here. Milestone D's ledger lists the first two as deferred to this one.

| Clause | Tests |
| --- | --- |
| Budget: revision rounds, tool attempts and referee decisions are each reserved and charged against the one turn budget, and a dispatch that does not fit ends the turn `budget:turn` and is not sent | `internal/acceptance.TestBudget_RevisionRoundExceedsTurnBudget`, `internal/engine.TestAuthorToolLoopChargesTurnBudget`, `internal/acceptance.TestReferee_ReservationFailureEndsBudgetTurn`, `internal/acceptance.TestReferee_DecisionReservedAdmittedChargedReconciled` [gap 2] |
| Revision: a revision request carries the tool results a block cites and no other reviewer's result | `internal/acceptance.TestRevision_RevisionCarriesCitedResultsOnly`, `internal/acceptance.TestReviewer_LookupResultStaysWithItsReviewer`, `internal/engine.TestCitedReviewerResultTransfersToAuthor`, `internal/engine.TestMaintainedBlockCitationTransfersOnEveryRevision` |
| Revision: an identical answer over a changed change set is not `revision_unchanged` | `internal/acceptance.TestRevision_ChangedChangeSetIsAChange` |
| Context: history carries each earlier turn's change-set state and each path's outcome, and a changed annotation changes `context_hash` | `internal/acceptance.TestApply_HistoryCarriesStateAndOutcomes`, `internal/acceptance.TestContext_ChangedPathAnnotationChangesHash`, `internal/history.TestEffectStateChangesHashAndTrimDropsFields` |
| Conversations: a conversation that once read files keeps the egress rule for later turns, and `context_from_turn` cannot clear it | `internal/acceptance.TestEgress_TaintedConversationHistoryRoute`, `internal/acceptance.TestEgress_TrimCannotClearTaint`, `internal/acceptance.TestEgress_FileTaintedSetTransitively` |
| TUI: the `changes` tab comes and goes with the turn on screen, follows the change set as it is applied, and leaves the status line last | `internal/tui.TestChangesTabLeavesWhenTheTurnOnScreenHasNone`, `internal/tui.TestChangesTabFollowsTheChangeSetAsItIsApplied`, `internal/tui.TestV5StatusLineIsLastAtEverySize` |

## Original v4 gates carried into E

Milestone D's section "Retained v4 behavior" lists the gates that held before
the tools. These are the same gates, shown holding for the tool features.

| Gate | Tests |
| --- | --- |
| Durable intent: a fetch is journaled with its URL before the request is sent, and a referee decision is reserved before it is dispatched | `internal/engine.TestWebFetchURLJournaledBeforeRequestIsSent`, `internal/acceptance.TestReferee_DecisionReservedAdmittedChargedReconciled` |
| State and event are one transaction | `internal/acceptance.TestJournal_StateAndEventAreOneTransaction` |
| No secret is persisted | `internal/acceptance.TestRunsManifest_ManifestContainsNoSecretValue`, `internal/acceptance.TestSocket_StatusHasNoSecret` |
| Acceptance comes before any verdict or effect | `internal/acceptance.TestTools_CallsUnderLengthFailAcceptance`, `internal/acceptance.TestTools_CallsUnderStopAreMalformed`, `internal/acceptance.TestTools_CallsUnderContentFilterFailAcceptance` |
| A late result is quarantined and authorizes nothing | `internal/acceptance.TestTools_LateToolStepQuarantined`, `internal/acceptance.TestReferee_LateAllowAfterCancelAuthorizesNothing` |
| The turn's original deadline is never extended | `internal/engine.TestAuthorToolLoopKeepsTurnDeadline`, `internal/engine.TestRevisionKeepsOriginalDeadline`, `internal/acceptance.TestDeadlinesPools_RepairDoesNotExtendTurnDeadline` |
| Pool holds: an uncertain dispatch holds capacity until released | `internal/acceptance.TestCapacity_HoldSurvivesRestart`, `internal/acceptance.TestRoster_OrphanedHolds` |
| Reviews are independent: no reviewer sees another's lookups, and a lookup does not change the candidate hash | `internal/acceptance.TestReviewer_LookupResultStaysWithItsReviewer`, `internal/acceptance.TestReviewer_CandidateHashIgnoresLookups`, `internal/acceptance.TestRevision_ReviewerRequestsBlind` |
| An approval must name the candidate hash | `internal/acceptance.TestProtocol_ApproveWithHash`, `internal/acceptance.TestProtocol_WrongHashRejected` |

## Open gaps

Two clauses are not fully proved. Neither is waived: each is the exact piece
that is missing.

- [gap 1] Tools, "with the combination in effect the participants reply names
  the exposed participants and the engine's start log states it". The
  participants reply half is proved. No code writes the start-log line for a
  preset that combines file tools with `web`: `cmd/syndicd/main.go` logs the
  external spending control and the exec sandbox notice, and nothing for this
  combination, so there is no test to name. Needs a start-log line in
  `cmd/syndicd` and a test beside `TestStartLogCarriesSandboxNoneLine`.
- [gap 2] Budget, "revision rounds, tool attempts and referee decisions
  together would exceed `turn_max_estimated_tokens`". Each of the three is
  proved to draw on the turn budget and to refuse a dispatch that does not fit.
  No single test runs a revision, a tool step and a referee decision in one turn
  against one budget and shows the total, rather than each part alone, crossing
  it.
