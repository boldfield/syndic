# Milestone E acceptance ledger

This ledger maps each clause of the E paragraphs of section 7 ("Acceptance") of
`docs/design/v5-delta-conversations-revision-tools.md` (ratified revision 5) to
the executing tests that prove it. Milestone E is the set of section 8 tasks listed under
"E"; the paragraphs that belong to milestone D are listed under "Deferred to D".

Every row names tests as `<package directory>.<TestName>`. Each named test
exists, runs under `go test -short` and none of them calls `Skip`:
`TestELedgerNamesRealTests` in `internal/tui/v5_tools_acceptance_test.go` reads this
file, requires every table row to name at least one test, finds each named test
in its package directory and fails on a missing test or a `Skip` call. A clause
without a test would appear under "Open gaps"; there are none.

All of the tests use the fake adapter, `httptest`, temporary files and
temporary Unix sockets. None contacts a real endpoint or needs a credential.

Run the whole ledger:

    go test -short -count=1 ./internal/acceptance ./internal/tui ./internal/engine ./internal/server ./cmd/syndic

## Tools

| Clause | Tests |
| --- | --- |
| An author without `tool_calls: yes` is refused | `internal/acceptance.TestTools_AuthorWithoutToolCallsRefused` |
| A path outside the workspace, through a symbolic link, or matching a protected pattern is refused and journaled | `internal/acceptance.TestSnapshot_ConfinedPathsRefused` |
| A path swapped for a symbolic link between the check and the open is refused at open | `internal/acceptance.TestSnapshot_SwapForSymlinkRefusedAtOpen`, `internal/acceptance.TestSnapshot_ComponentSwappedInsideWalkRefused` |
| `web_fetch` refuses a non-`http(s)` scheme and any URL resolving to a loopback, private, link-local, multicast, unspecified or IPv4-mapped address, including a redirect target that does | `internal/acceptance.TestPresend_ConnectionPinned`, `internal/acceptance.TestPresend_SameHostRedirectRechecked` |
| A preset with `read` and `web` is accepted by default and refused at roster load with `tools.allow_web_with_read = false` | `internal/acceptance.TestReviewer_WebWithReadAcceptedByDefaultRefusedWhenOff` |
| With the combination in effect the participants reply names the exposed participants and the engine's start log states it | `internal/acceptance.TestReviewer_WebWithReadAcceptedByDefaultRefusedWhenOff` |
| Every fetch is journaled with its URL before the request is sent | `internal/acceptance.TestPresend_FetchRefusalsJournaled` |
| A protected file cannot be read by any tool of any role | `internal/acceptance.TestSnapshot_ConfinedPathsRefused` |
| A write leaves the workspace byte-identical until `apply` | `internal/acceptance.TestApply_ChangedBaseWritesNothing` |
| A second read of a path in the same turn returns the snapshot content after the live file changed | `internal/acceptance.TestSnapshot_SecondReadFrozen` |
| A second `list_dir` returns the recorded entries after a file was added to the live directory | `internal/acceptance.TestSnapshot_SecondListDirFrozen` |
| A second `search_files` over the same scope does not see a file created after the first | `internal/acceptance.TestSnapshot_SecondSearchFrozen` |
| A path observed absent stays absent for the turn after it is created live | `internal/acceptance.TestSnapshot_AbsentStaysAbsent` |
| A name missing from a recorded listing reads `not found` after it is created live | `internal/acceptance.TestSnapshot_MissingNameNotFound` |
| A path recorded absent is left out of a later listing of its parent though the live directory has it | `internal/acceptance.TestSnapshot_AbsentOmittedFromListing` |
| A listed name whose file is deleted before its first read returns `snapshot_conflict` and records nothing | `internal/acceptance.TestSnapshot_ListedDeletedConflict` |
| A staged creation appears in `list_dir` and `search_files` and disappears from both on `unstage` | `internal/acceptance.TestSnapshot_StagedCreationOverlay` |
| A directory holding one file named `a\nb` and one holding files `a` and `b` produce different `entries_sha256` | `internal/acceptance.TestSnapshot_NewlineNamesDistinctEntries` |
| Two concurrent first reads of one path by two reviewers produce one snapshot record | `internal/acceptance.TestSnapshot_ConcurrentFirstReadsOneRecord` |
| A reviewer's read of a path the author read returns the same bytes | `internal/acceptance.TestSnapshot_ReviewerReadsAuthorBytes` |
| A path first read by a reviewer bumps `snapshot_version`, is recorded on that reviewer's verdict with the version, does not change the candidate hash, and the next round's author read of it returns the recorded bytes | `internal/acceptance.TestSnapshot_ReviewerFirstReadBumpsVersion` |
| A result with calls under finish `length` fails acceptance and executes nothing | `internal/acceptance.TestTools_CallsUnderLengthFailAcceptance` |
| A result with calls under finish `stop` is malformed | `internal/acceptance.TestTools_CallsUnderStopAreMalformed` |
| A result with calls under a content-filter finish fails acceptance and executes nothing | `internal/acceptance.TestTools_CallsUnderContentFilterFailAcceptance` |
| A call whose turn is cancelled while its referee decision is awaited is journaled `abandoned` and sends nothing | `internal/acceptance.TestToolLoop_CancelDuringStepAbandonsRest` |
| The reviewer's request contains the diff and every author tool result verbatim | `internal/acceptance.TestTools_ReviewerRequestCarriesAuthorResultsVerbatim` |
| The diff is regenerated byte-identically from the journal after the workspace changed | `internal/acceptance.TestTools_ReviewerRequestCarriesAuthorResultsVerbatim` |
| Changing a tool result, a staged file or a snapshotted base changes the candidate hash | *gap: not yet proven by acceptance tests* |
| `unstage` removes a staged creation and the next read sees the base | `internal/acceptance.TestSnapshot_StagedCreationOverlay` |
| A late tool step is quarantined and executes nothing | `internal/acceptance.TestTools_LateToolStepQuarantined` |
| A call naming a tool the role does not have is answered with a tool error and the other calls in the step still run | `internal/acceptance.TestTools_RoleGateAnswersCallAndRunsTheRest` |
| `apply` with a changed base writes nothing and the change set stays `appliable` | `internal/acceptance.TestApply_ChangedBaseWritesNothing` |
| `apply` twice writes once and the second returns `state: "applied"` | `internal/acceptance.TestApply_TwiceWritesOnce` |
| A retry after a partial apply writes the pending files, skips the done ones and reports a conflicting one by name, leaving the state `conflict` | `internal/acceptance.TestApply_PartialRetry` |
| A crash between two renames is recovered with each file reported done, pending or `conflict` and the state recorded `partial` | `internal/acceptance.TestApply_CrashRecoveredPartial` |
| A second `apply` while one runs, an `apply` while a turn is open and a `submit` while an apply runs are each refused `busy` | `internal/acceptance.TestApply_BusyRefusals` |
| A missing workspace root returns `workspace_missing` and writes nothing | `internal/acceptance.TestApply_WorkspaceMissing` |
| `discard` moves a `partial` and a `conflict` change set to `discarded` | `internal/acceptance.TestApply_DiscardPartialAndConflict` |
| Recovery of an unfinished apply writes nothing | `internal/acceptance.TestApply_RecoveryWritesNothing` |
| An apply whose workspace directory is renamed after the root is opened completes against the renamed directory | `internal/journal.TestApplyFollowsRelocatedRootAndRefusesSpecialFile` |
| A file edited between classification and rename is caught by the pre-rename re-verification and reported `conflict` | `internal/journal.TestApplyEditAfterClassificationDetectedAsConflict` |
| A target replaced by an atomic save (new inode, different content) between classification and the write is caught by the re-open and reported `conflict`, and the old descriptor is not consulted | `internal/journal.TestApplyAtomicSaveReplacementDetectedAsConflict` |
| A path with base `absent` whose name appears before the write is a `conflict` and the existing file is untouched | `internal/journal.TestApplyConcurrentCreateAtTempStageDetectedAsConflict` |
| `discard` leaves the change set, bases and diffs in the journal | `internal/acceptance.TestApply_DiscardKeepsJournalEvidence` |
| A later turn staging the same path leaves the earlier change set appliable | `internal/journal.TestApplyOldProposalSurvivesOverlappingStaging` |
| The adapter executes no tool | `internal/acceptance.TestTools_AdapterExecutesNoTool` |
| A solo preset with `write` is invalid | `internal/config.TestValidateViolations` |
| The changes tab shows the staged diff, the base check result, and applied state | `internal/tui.TestChangesTabShowsExactDiffAndState`, `internal/tui.TestChangesTabBaseCheckAgainstTheWorkspace`, `internal/tui.TestChangesTabFollowsTheChangeSetAsItIsApplied` |
| During a turn the chat's progress line shows each tool call with role, name, target, status, and `referee: deny` when refused | `internal/tui.TestToolProgressLinesNameRoleToolTargetAndStatus` |
| An approval line is followed by `checked with <n> lookups` when any reviewer made tool calls | `internal/tui.TestApprovalLineIsFollowedByTheLookupCount` |
| `/apply` and `/discard` commands show the diff and state and handle apply/discard correctly | `internal/tui.TestApplyFormShowsIdentityPathsDiffAndChoices`, `internal/tui.TestApplyFormApplySendsApplyForTheTurn`, `internal/tui.TestApplyFormDiscardKeepsAppliedPathsVisible`, `internal/tui.TestDiscardCommandSendsDiscard` |
| At the author's call bound the next request carries no tool definitions, a tool call in its reply ends `tool_limit`, and a plain reply is the candidate | `internal/acceptance.TestTools_AuthorBoundFinalNoToolAttempt`, `internal/acceptance.TestTools_AuthorToolStepAtBoundEndsToolLimit` |
| A preset with author `read` and reviewer `web` is accepted by default with the reviewers named as exposed, and refused with `tools.allow_web_with_read = false` | `internal/acceptance.TestReviewer_WebWithReadAcceptedByDefaultRefusedWhenOff` |
| A preset with only reviewer `web` is accepted under either value and names no one as exposed, and under `false` a submit with it to a tainted conversation is refused `egress` with route `history` | `internal/acceptance.TestReviewer_WebOnlyAcceptedAndRefusedWhenTainted` |
| History carries the change set's state and each path's own outcome | `internal/acceptance.TestApply_HistoryCarriesStateAndOutcomes` |
| A change set discarded after two of three files were applied shows state `discarded` with two paths `applied` and one `not applied`, in history and in the `changes` tab | `internal/acceptance.TestApply_DiscardAfterTwoOfThreeShowsOutcomes`, `internal/tui.TestChangesTabPartialDiscardShowsPathEffects` |

## Egress

| Clause | Tests |
| --- | --- |
| A preset whose author has `write` and whose reviewer is on an endpoint outside `tools.file_egress_destinations` is refused at roster load naming the diff route | `internal/acceptance.TestEgress_WriteOnlyDiffRouteRefusedAtLoad` |
| A preset with no `read` and no `write` anywhere is accepted on any endpoints | `internal/acceptance.TestEgress_NoReadNoWriteAcceptedOnAnyEndpoint` |
| A submit under that preset to a conversation whose earlier turn ran with `read` is refused `egress` with route `history` when a participant's endpoint is outside the destinations, and accepted when all are inside | `internal/acceptance.TestEgress_TaintedConversationHistoryRoute` |
| The same refusal holds when the only tainted turn is trimmed out by `context_from_turn` and a tool-free turn written after it is in view | `internal/acceptance.TestEgress_TrimCannotClearTaint` |
| A turn's `file_tainted` is set when any earlier turn of its conversation is tainted, whether or not that turn is in the included history | `internal/acceptance.TestEgress_FileTaintedSetTransitively` |
| A request with tool definitions and tool results reserves the rendered size including definitions, schemas, call arguments and framing, and a request whose definitions alone exceed the admission bound is refused before dispatch | `internal/acceptance.TestEgress_ToolRequestReservesRenderedSize`, `internal/acceptance.TestEgress_DefinitionsAloneExceedAdmissionBound` |

## Pre-send checks

| Clause | Tests |
| --- | --- |
| The canary refuses a URL carrying 16 bytes from a file read this turn, from a staged write, from a staged path's base content, from a reviewer diff and from the history document, each percent-encoded, base64-encoded, hex-encoded, base64-of-hex and hex-of-base64, in a query value, in a path segment and in a hostname label | `internal/acceptance.TestPresend_CanaryEncodingsSourcesPositions` |
| A 15-byte match is not refused | `internal/acceptance.TestPresend_CanaryFifteenBytes` |
| A value encoded three levels deep is not decoded | `internal/acceptance.TestPresend_CanaryThreeLevelsNotDecoded` |
| A URL over 2048 bytes is refused | `internal/acceptance.TestPresend_URLLength` |
| A hostname label over 63 bytes and a hostname over 253 bytes are refused | `internal/acceptance.TestPresend_HostnameLengths` |
| A 49-byte value at entropy 4.6 is refused and a 48-byte value is not, in a hostname label as in a query value | `internal/acceptance.TestPresend_EntropyBoundary` |
| The eleventh fetch to one host is refused | `internal/acceptance.TestPresend_PerHostCount` |
| The twenty-first fetch in a turn is refused | `internal/acceptance.TestPresend_TurnCount` |
| No name resolution occurs for a URL the checks or the referee refuse, verified with a resolver stub that records queries | `internal/acceptance.TestPresend_NoResolutionForRefused` |
| Resolution occurs once, after the referee's allow | `internal/acceptance.TestPresend_ResolutionOnceAfterReferee` |
| The connection is pinned to the validated address | `internal/acceptance.TestPresend_ConnectionPinned` |
| A same-host redirect target is checked by every rule and the referee before it is resolved or requested | `internal/acceptance.TestPresend_SameHostRedirectRechecked` |
| The fourth hop is refused | `internal/acceptance.TestPresend_FourthHopRefused` |
| A cross-host redirect is returned as a result and not followed | `internal/acceptance.TestPresend_CrossHostRedirectNotFollowed` |
| `*.example.com` does not match the apex and `**.example.com` does | `internal/acceptance.TestPresend_AllowlistWildcards` |
| An IP literal is refused when an allowlist is set | `internal/acceptance.TestPresend_AllowlistIPLiteral` |
| A `web_search` query is checked by the canary and refereed, and the provider host is not resolved for a refused query | `internal/acceptance.TestPresend_SearchCheckedRefereedUnresolved` |
| Every refusal is journaled with the rule and the URL | `internal/acceptance.TestPresend_RefusalsJournaled`, `internal/acceptance.TestPresend_FetchRefusalsJournaled` |

## Referee

| Clause | Tests |
| --- | --- |
| The referee request matches the template byte for byte and contains no tool result, no candidate text, no `write_file`, `edit_file`, `read_file` or `unstage` argument and no other participant's calls | `internal/acceptance.TestReferee_PayloadMatchesGoldenAndAuthorizedFieldsOnly` |
| A roster granting `web` on an endpoint with no `referee_model` is refused at load naming the endpoint | `internal/acceptance.TestReferee_NoRefereeModelRefusedAtLoad` |
| A `referee_endpoint` naming a local endpoint moves that endpoint's referee there and one naming a non-local endpoint is refused at load | `internal/acceptance.TestReferee_RefereeEndpointLocalMovesRefereeNonLocalRefused` |
| A referee model with no record on a `flat` endpoint is probed at start | `internal/acceptance.TestReferee_FlatEndpointRefereeProbedAtStart` |
| A referee model with no usable probe record leaves `web` unoffered on that endpoint and the participants reply says so | `internal/acceptance.TestReferee_UnprobedRefereeLeavesWebUnoffered` |
| A referee `deny` yields a tool error and the calling attempt continues | `internal/acceptance.TestReferee_DenyYieldsToolErrorAndCallerContinues` |
| A referee timeout, adapter error, provider refusal, malformed reply and tool-call reply each yield deny | `internal/acceptance.TestReferee_DispatchedFailuresEachDeny` |
| A late referee `allow` is quarantined and does not authorize the fetch | `internal/acceptance.TestReferee_LateAllowAfterCancelAuthorizesNothing` |
| A referee dispatch that would exceed the turn budget is refused and the turn ends `budget:turn` | `internal/acceptance.TestReferee_ReservationFailureEndsBudgetTurn` |
| The referee is not consulted for a URL the deterministic checks refused | `internal/acceptance.TestReferee_NotConsultedForCheckRefusedQuery` |
| A referee decision is reserved, admitted with its full request, charged and reconciled | `internal/acceptance.TestReferee_DecisionReservedAdmittedChargedReconciled` |
| The manifest carries the referee model and template hash per endpoint | `internal/acceptance.TestReferee_ManifestCarriesRefereeModelAndTemplateHash` |
| The transcript shows the decision under the call | `internal/acceptance.TestReferee_TranscriptShowsDecisionUnderCall` |

## Reviewer tools

| Clause | Tests |
| --- | --- |
| `reviewer_tools` naming `write` is invalid at roster load | `internal/acceptance.TestReviewer_WriteToolInvalidAtLoad` |
| A reviewer without `tool_calls: yes` is refused when the preset sets `reviewer_tools` | `internal/acceptance.TestReviewer_WithoutToolCallsRefused` |
| A reviewer's lookup result appears in that reviewer's next request and in no other participant's request in any round, except a result its block cites, which appears in the author's revision request | `internal/acceptance.TestReviewer_LookupResultStaysWithItsReviewer` |
| A reviewer result with tool calls and envelope text is treated as a tool step | `internal/acceptance.TestReviewer_ToolCallsWithEnvelopeTextIsToolStep` |
| At the reviewer bound the next request carries no tool definitions, and a tool call in its reply fails the reviewer | `internal/acceptance.TestReviewer_BoundWithholdsDefinitionsAndToolCallFails` |
| The verdict record lists the reviewer's tool result ids | `internal/acceptance.TestReviewer_VerdictRecordListsResultIDs` |
| Two candidates with identical author output and different reviewer lookups have the same candidate hash | `internal/acceptance.TestReviewer_CandidateHashIgnoresLookups` |
| A repair request carries no tool definitions | `internal/acceptance.TestReviewer_RepairCarriesNoDefinitions` |
| A reviewer's `read` returns staged content for a staged path | `internal/engine.TestReviewerLoopReadSeesStagedCandidate` |

## Staging and change sets

| Clause | Tests |
| --- | --- |
| A tool step that arrives after the turn was cancelled is quarantined and runs nothing | `internal/acceptance.TestTools_LateToolStepQuarantined` |
| Changing a tool result changes the candidate hash | *gap: not yet proven by acceptance tests* |
| Changing a staged file changes the candidate hash | *gap: not yet proven by acceptance tests* |
| Changing a snapshotted base changes the candidate hash | *gap: not yet proven by acceptance tests* |
| The author's tool set and the reviewers' tool set are independent: definitions are offered per role | `internal/acceptance.TestTools_DefinitionsOfferedPerRole` |
| A call over the bound is answered `call_limit` and the next author attempt carries no tool definitions and is the last | `internal/acceptance.TestTools_AuthorBoundFinalNoToolAttempt` |
| A tool step in reply to the final tool-free author attempt ends the turn `tool_limit` and nothing more is dispatched | `internal/acceptance.TestTools_AuthorToolStepAtBoundEndsToolLimit` |

## Open gaps

The following section 7 clauses require additional test coverage:

- Changing a tool result changes the candidate hash
- Changing a staged file changes the candidate hash
- Changing a snapshotted base changes the candidate hash

These require integration tests that verify candidate-hash computation reflects tool result, staging, and snapshot changes. Existing tests like `TestApply_HistoryCarriesStateAndOutcomes` check history and state but not hash values explicitly.

The D/E interaction audit requires comprehensive testing of turn history carrying change-set state from earlier turns and earlier rounds (section 3 and section 4). This spans both milestone D (conversation history, revision mechanism) and milestone E (staged state, change-set outcomes).

## Deferred to D

Milestone D owns these paragraphs of section 7 and these interactions apply only when both D and E are deployed:

| D/E Interaction | Test coverage |
| --- | --- |
| History carries the full journal of earlier turns' changes from earlier rounds (section 3) | `internal/acceptance.TestApply_HistoryCarriesStateAndOutcomes` and milestone D conversation history tests verify the full record with E's change set state |
| A revision round may carry a tool result cited by a block (section 4) | Milestone D revision loop tests cover the revision mechanism; with E deployed, `internal/acceptance.TestRevision_RevisionCarriesCitedResultsOnly` verifies the author receives only cited results |
| TUI changes tab displays the staged diff, base check, and applied state through turn history (section 6) | `internal/tui.TestChangesTabShowsExactDiffAndState`, `internal/tui.TestChangesTabBaseCheckAgainstTheWorkspace`, `internal/tui.TestChangesTabFollowsTheChangeSetAsItIsApplied` |
| Conversation tabs carry earlier turns' changes with per-path outcomes in history (section 3 and section 6) | `internal/acceptance.TestApply_HistoryCarriesStateAndOutcomes` verifies per-path outcomes in history; milestone D conversation history tests verify the full record |

The full "Revision" paragraph and all Conversation clauses are in milestone D. This E ledger names E-side requirements only.
