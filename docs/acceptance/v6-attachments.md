# V6 attachments and full-TUI closure ledger

This is the E-side counterpart of `docs/acceptance/v6-presentation.md`. It maps the
attachment, file-list and `/apply` clauses of the ratified v6 delta
`docs/design/v6-delta-tui-presentation.md` (revision 4, commit
`67f43eb6a1e2d988e0675ce9e467ec2721ea9954`, SHA-256
`1cd2b40adfe726b58d91e837215599c7245d6d09976b5d1fbe7aa3ca56cb1dd7`), sections 3, 4,
5 item 9 and the section 8 paragraphs "Lists and prompts" and "Attachments", to the
tests that execute them, and it closes the E-side rows that ledger assigned to
V6-E18. It does not change the design. Where a clause has no proving test, or the code
differs from it, it is listed under "Gaps and decisions" and not claimed.

Section 8's Display, Drawer and Notify and mouse paragraphs, and the D-side parts of
sections 1, 2, 5 and 6, are mapped in `docs/acceptance/v6-presentation.md` and are not
repeated. The attachment-specific Display rows (the attached line, the file list and the
transcript showing attachments as safe text) are mapped here.

How to read it. **Implementation** is `file.go:Symbol` in non-test code and **Tests** is
`package.TestName`. `internal/tui.TestV6AttachmentsLedger` checks that the design file is
the ratified one and that every file, symbol and test named here exists. It also checks
that no named test, nor a same-package test helper it calls, calls `Skip` or returns early
under `testing.Short()`. Under `-short` the scenarios run smaller; they are not skipped.
Whether a test proves its clause was decided by reading the test body; the checker cannot
judge that. All scenarios use fake adapters, temporary workspaces, sockets and `httptest`;
none contacts a real endpoint or credential.

## Validation evidence

Commands run, in this order, on the tree below:

    make check
    make test
    go test -short -count=1 ./internal/acceptance ./internal/server ./internal/engine ./internal/journal ./internal/candidate ./internal/prompt ./internal/client ./internal/tui ./cmd/syndic

Tree: `6542d1dc621299596870abe10fae0102e0290485` (this change on top of `origin/main` e07aea9), run 2026-12-02.
The commit that records these results changes only this file, so the code under test is the code
submitted. `make check` ran its tests uncached for every package this change touches (internal/tui,
internal/acceptance); `make test` then reported those packages from the cache of that run, as the code
was identical. The short suite ran with `-count=1`, so none of it came from the cache.

    make check: pass (exit 0)
    make test: pass (exit 0)
    go test -short -count=1 (the packages above): pass (exit 0)
      ok  internal/acceptance  52.814s
      ok  internal/server      30.850s
      ok  internal/engine      78.197s
      ok  internal/journal     60.390s
      ok  internal/candidate    0.005s
      ok  internal/prompt       0.043s
      ok  internal/client       0.932s
      ok  internal/tui         81.356s
      ok  cmd/syndic           11.160s

`TestTMUX_EndToEnd` needs tmux (`SYNDIC_TMUX_TEST=1`), which this worker does not have; see gap 3.
No test cited here is skipped; `TestV6AttachmentsLedger` enforces that on every run.

This change adds `TestV6Files_ReadsNoContentRecordsNoObservation` (internal/acceptance),
`TestFileListSourcesReadNoWorkspaceFile`, `TestV6AttachmentsEngineToTUIEndToEnd` and
`TestV6AttachmentsLedger` (internal/tui); no production code changes.

## Section 3: file list, tokens, prompts

| Clause | Implementation | Tests |
| --- | --- | --- |
| `files{workspace, query, cursor?, limit?}` returns `{entries: [{path, size}], next_cursor?, truncated}`; cursor and limit round-trip through the socket | `internal/server/files.go:buildFiles`; `internal/engine/files.go:Engine.EnumerateFiles` | `internal/server.TestFilesCursorLimitRoundtrip`, `internal/engine.TestFilesLimitAndExactLastPage`, `internal/acceptance.TestV6Files_PagesWithCursor` |
| Only regular files, workspace-relative with `/`; `query` is a case-insensitive substring of the path | `internal/engine/files.go:listFiles` | `internal/engine.TestFilesListsOnlyRegularFiles`, `internal/engine.TestFilesQueryIsCaseInsensitiveSubstring`, `internal/server.TestFilesQueryMatching` |
| No symbolic link followed or returned, no descent into or return of a protected pattern, no path outside the workspace | `internal/engine/files.go:filesWalk.enterable` | `internal/acceptance.TestV6Files_ListsOnlySafeRegularFiles`, `internal/engine.TestFilesListsOnlyRegularFiles` |
| A name with a control character or invalid UTF-8 is not returned | `internal/engine/files.go:validFileName` | `internal/acceptance.TestV6Files_ListsOnlySafeRegularFiles` |
| `limit` is at most 200 and the reply fits one frame | `internal/engine/files.go:FilesLimit` | `internal/engine.TestFilesLimitClamps`, `internal/engine.TestFilesReplyFitsOneFrame`, `internal/server.TestFilesFrameCapCutsPages` |
| At most 20,000 directory entries are examined; `truncated` is true when that stops the walk and the list says the results are partial | `internal/engine/files.go:listFiles`; `internal/tui/file_list.go:App.fileListNote` | `internal/acceptance.TestV6Files_ReportsTruncation`, `internal/server.TestFilesTruncatedAtScanBound`, `internal/engine.TestFilesScanBoundIsResumable`, `internal/tui.TestPartialListSaysSoAndKeepsTheOnlyRow` |
| Names and sizes only: no content is read and no snapshot observation is recorded | `internal/engine/files.go:Engine.EnumerateFiles` | `internal/acceptance.TestV6Files_ReadsNoContentRecordsNoObservation` |
| Refusals of `files` (bad workspace, cursor, limit) | `internal/server/files.go:buildFiles` | `internal/server.TestFilesRefusals`, `internal/engine.TestEnumerateFilesRefusals`, `internal/engine.TestFilesCursorIsChecked` |
| The TUI fills the list only through the `files` request; the file list, token and attached-line code import no file-system package | `internal/tui/file_list.go:fetchFiles`; `internal/client/files.go:Client.AllFiles` | `internal/tui.TestFileListSourcesReadNoWorkspaceFile`, `internal/client.TestAllFilesPagesToTheEnd` |
| Typing `@` and characters with no space opens the list; `↑` `↓` select; `Tab` completes while it is open and switches tabs otherwise; `Esc` closes; a stale or late reply is not shown or chosen | `internal/tui/file_list.go:App.syncFileList` | `internal/tui.TestFileWordIsAtTheCursorAndNeedsAQuery`, `internal/tui.TestFileListOpensNavigatesAndCompletesInPlace`, `internal/tui.TestEscClosesTheListUntilTheInputChanges`, `internal/tui.TestTabSwitchesTabsWhenTheListIsClosed`, `internal/tui.TestStaleResultsAreNotShownOrChosen`, `internal/tui.TestLateReplyForAnotherQueryIsDropped` |
| The file list takes at most 5 lines, stays closed on a small terminal and closes for good when the drawer opens | `internal/tui/file_list.go:App.fileListRoom` | `internal/tui.TestSmallTerminalKeepsTheListClosed`, `internal/tui.TestDrawerClosesTheFileListForGood` |
| Choosing an entry inserts a token and adds the path to the pending set; the cursor steps over a token whole; it cannot be edited inside; deleting it deletes all of it | `internal/tui/attachment_tokens.go:App.insertAttachment` | `internal/tui.TestChosenTokenIsSteppedOverWhole`, `internal/tui.TestBackspaceAndDeleteRemoveWholeToken`, `internal/tui.TestWordDeleteTakesTheTokenWhole`, `internal/tui.TestInPlaceRewriteOfTokenIsRefusedAndPlainTextKept` |
| Token text is `@path` for letters, digits and `. _ - /`, else `@"…"` with `"` and `\` escaped; that text is what `input` carries | `internal/tui/attachment_tokens.go:serializeToken` | `internal/tui.TestSerializeToken`, `internal/tui.TestQuotedPathRoundTrips`, `internal/tui.TestV6AttachmentsSubmitEqualsAttachedLine` |
| A path already in the set inserts another token for the same attachment; one entry per path; it leaves the set when its last token is deleted | `internal/tui/attachment_tokens.go:attachments.paths` | `internal/tui.TestDuplicateTokensKeepThePathUntilTheLastIsDeleted`, `internal/tui.TestDeletingTypedAtNextToATokenKeepsTheToken`, `internal/tui.TestDeletingTypedAtBetweenTokensKeepsBoth` |
| A typed or pasted `@` word that was not chosen attaches nothing | `internal/tui/attachment_tokens.go:attachments.reconcileTokens` | `internal/tui.TestTypedAtWordAttachesNothing`, `internal/tui.TestTypedAndPastedAtWordsAttachNothing`, `internal/tui.TestPasteBeforeATokenKeepsIt` |
| The attached line lists exactly the set the next submit sends, with sizes, folds into `+<n> more`, and equals the submit's `attachments` | `internal/tui/attachment_tokens.go:App.attachedLine` | `internal/tui.TestAttachedLineListsExactlyTheSetWithSizes`, `internal/tui.TestAttachedLineFoldsIntoMore`, `internal/tui.TestSubmitSendsThePendingSet`, `internal/tui.TestChosenTokensAreSubmittedAsThePendingSet`, `internal/tui.TestV6AttachmentsSubmitEqualsAttachedLine` |
| A ninth distinct attachment is refused visibly and nothing is lost | `internal/tui/file_list.go:App.completeFile` | `internal/tui.TestNinthDistinctAttachmentIsRefused`, `internal/tui.TestNinthFileIsRefusedVisiblyAndNothingIsLost` |
| `/apply` shows each path with its operation, what will happen to it, and the workspace | `internal/tui/apply_form.go:applyForm.view` | `internal/tui.TestApplyFormShowsIdentityPathsDiffAndChoices`, `internal/tui.TestApplyFormPathsAndWorkspaceAreSafeText` |
| Apply sends `apply{turn_id}`; Discard sends `discard{turn_id}`; Not now and `Esc` send nothing | `internal/tui/apply_form.go:App.applyChoice` | `internal/tui.TestApplyFormApplySendsApplyForTheTurn`, `internal/tui.TestApplyFormDiscardKeepsAppliedPathsVisible`, `internal/tui.TestApplyFormNotNowAndEscSendNothing` |
| `/override` and `/release` typed without a reason open a form with one required field; an empty reason sends nothing; `Esc` sends nothing; a command typed with its reason sends as before | `internal/tui/reason_form.go:openReasonForm` | `internal/tui.TestV6OverrideReasonForm`, `internal/tui.TestV6ReleaseReasonForm`, `internal/tui.TestOverrideNeedsAReason`, `internal/tui.TestReleaseWarnsAndNeedsAReason`, `internal/tui.TestOverrideReasonSentExactlyOnce` |

## Section 4: attachments

| Clause | Implementation | Tests |
| --- | --- | --- |
| Protocol: `submit.attachments?` is at most 8 workspace-relative paths; the request hash stored beside `submission_id` covers the list as sent; a submit without attachments hashes as before | `internal/wire/wire.go:SubmitRequest`; `internal/engine/submit.go:submissionHash` | `internal/engine.TestSubmissionHashWithoutAttachmentsKeepsLegacyBytes`, `internal/engine.TestSubmitChangedAttachmentsConflictBeforeReads` |
| Step 1: a retried `submission_id` with identical fields replays the stored reply after the file was deleted; different `attachments` is `submission_conflict` | `internal/engine/submit.go:Engine.Submit` | `internal/acceptance.TestV6Attachments_RetryAfterDeletionAndConflict`, `internal/engine.TestSubmitAttachmentRetryAfterDeletionReplays` |
| Step 2: path form (relative, no empty, `.` or `..` component, no trailing separator, no control character) and duplicates, as `error{code: "attachment", path, reason}` with reasons `form` and `duplicate` | `internal/engine/attachment_read.go:ValidateAttachmentPaths` | `internal/engine.TestReadAttachmentsPathForm`, `internal/engine.TestReadAttachmentsDuplicateAndCount`, `internal/engine.TestAttachmentRefusalJSONShape` |
| Step 3: the refusals v4 and v5 define for `submit` still run, with admission and budget moved to step 6 | `internal/engine/submit.go:Engine.Submit` | `internal/engine.TestSubmitAttachmentProvisionalRefusalLeavesNothing`, `internal/engine.TestAttachmentBudgetBoundaryRefusal` |
| Step 4: policy runs before any file is opened; a submit refused at the policy step opens no file, with or without an earlier tainted turn | `internal/engine/attachment_policy.go:attachmentEgressRefusal` | `internal/acceptance.TestV6AttachmentPolicy_RefusalsBeforeAnyOpen`, `internal/engine.TestAttachmentUnauthorizedParticipantRefusedBeforeOpen`, `internal/engine.TestAttachmentPolicyRefusalInTaintedConversationOpensNoFile` |
| Step 5: confined open, protected-path check on the resolved path, regular files only, at most 256 KiB plus one byte read through the descriptor, valid UTF-8, 1 MiB together; reasons `not_found`, `not_regular`, `protected`, `outside`, `too_large`, `total_too_large`, `not_text` | `internal/engine/attachment_read.go:ReadAttachments` | `internal/engine.TestReadAttachmentsRefusals`, `internal/engine.TestReadAttachmentsFileSizeBoundary`, `internal/engine.TestReadAttachmentsGrowingFile`, `internal/engine.TestReadAttachmentsTotalBoundary`, `internal/acceptance.TestV6Attachments_Refusals`, `internal/workspace.TestConfinedOpenFile_NonRegularFilesRejected` |
| Step 6: admission and budget count the attachment bytes in every request that carries them; a turn that does not fit is refused, nothing is dropped or truncated | `internal/engine/attachment_budget.go:attachmentBlockBytes` | `internal/engine.TestAttachmentBudgetCountsEveryReceivingRole`, `internal/engine.TestAttachmentBudgetWorstCaseGrowsWithRounds`, `internal/engine.TestAttachmentBudgetDeliberatePhases`, `internal/engine.TestAttachmentBudgetAdmissionStaysABound`, `internal/engine.TestAttachmentBudgetLaterRoundGate`, `internal/engine.TestAttachmentBlockBytesMatchRequestGrowth` |
| Step 7: one transaction commits the turn, the attachment records, the snapshot observations and `file_tainted`; dispatch starts after it commits | `internal/journal/attachments.go:Tx.recordAttachments` | `internal/engine.TestSubmitAttachmentCommitPrecedesDispatch`, `internal/journal.TestAttachmentAdmissionIsAllOrNothing`, `internal/journal.TestAttachmentRecordsAreFixed` |
| A refused submit creates no turn and no conversation, sets no taint, records no observation, keeps no content (`..`, absolute, duplicate, symlink, protected, directory, non-UTF-8, 256 KiB plus one, growth between stat and read, over 1 MiB, ninth attachment) | `internal/engine/submit.go:Engine.Submit` | `internal/acceptance.TestV6Attachments_FailedSubmitLeavesNothing`, `internal/engine.TestSubmitAttachmentAdmissionFailuresLeaveNothing`, `internal/engine.TestAttachmentFailedSubmitAddsNoTaint`, `internal/journal.TestAttachmentValidationWritesNothing` |
| Retention: every dispatch in every round is built from the stored content, after the live file changed | `internal/prompt/attachments.go:AppendAttachments` | `internal/acceptance.TestV6Attachments_EveryRoleAndRevisionUsesStoredBases`, `internal/engine.TestAttachmentsRetainedAcrossRoundsAfterLiveChange`, `internal/engine.TestAttachmentsInDeliberateProposalAndCritique`, `internal/journal.TestAttachmentsReopenReproducesBytesAndManifest` |
| Snapshot: each attachment is the turn's immutable base; `read_file` returns the attached base, the staged content after a staged edit, and the base again after `unstage` | `internal/tools/read.go:ReadTools.ReadFile` | `internal/acceptance.TestV6Attachments_StageReadUnstageOverlay`, `internal/journal.TestAttachedBaseUnderStagingAndUnstage`, `internal/tools.TestReadFileServedFromRecordNotLiveTree` |
| What participants receive: each attachment after the input, fenced by random delimiters, labelled with its path, marked as data, in ascending byte order of path whatever the submit's order; every reviewer, revision and re-review request carries the same block; a tool-free preset sends it | `internal/prompt/attachments.go:RenderAttachments` | `internal/prompt.TestRenderAttachmentsSortsByPath`, `internal/prompt.TestAppendAttachmentsRedrawsOnCollision`, `internal/prompt.TestReviewerBuildersCarryAndCheckAttachments`, `internal/engine.TestAttachmentBlockSortedAndIdenticalForReversedLists`, `internal/acceptance.TestV6AttachmentPolicy_ReversedListCanonicalRendering` |
| History: attachment content is not carried into a later turn's history; a later turn's requests contain no attachment block for an earlier turn's attachment | `internal/prompt/attachments.go:AppendAttachments` | `internal/engine.TestAttachmentOmittedFromLaterTurnHistory`, `internal/acceptance.TestV6AttachmentPolicy_HistoryTaint` |
| Candidate manifest `syndic-attachments/v1`: ascending byte order of path, path length and path, SHA-256, length; `none` for no attachments | `internal/candidate/attachments.go:AttachmentManifest` | `internal/candidate.TestAttachmentManifestHash`, `internal/candidate.TestAttachmentManifestByteOrder`, `internal/candidate.TestAttachmentManifestEmpty`, `internal/candidate.TestAttachmentManifestReversedOrderSameHash` |
| Candidate hash: changing only an attachment's content, or only its path, changes it, with no tools, with no change set and in round 2; every candidate of the turn carries the same line | `internal/candidate/identity.go:Canonical` | `internal/acceptance.TestV6AttachmentPolicy_CandidateBinding`, `internal/engine.TestCandidateHashBindsAttachments`, `internal/candidate.TestAttachmentChangesHashWithPath`, `internal/candidate.TestAttachmentChangesHashWithContent` |
| A solo turn's record carries `attachments_hash` beside its answer; `none` when it has no attachments; solo follows the same order, rules and binding | `internal/engine/submit.go:Engine.Submit` | `internal/engine.TestSoloAttachmentHashStored`, `internal/engine.TestSoloNoAttachmentsHashNone`, `internal/journal.TestSoloTurnWithoutAttachmentsCarriesNone` |
| Egress, destinations: every participant of the preset must be on a local-execution endpoint or one in `tools.file_egress_destinations`, else `error{code: "egress", route: "attachment", participant}` | `internal/engine/attachment_policy.go:attachmentEgressRefusal` | `internal/engine.TestAttachmentUnauthorizedParticipantRefusedBeforeOpen`, `internal/acceptance.TestV6AttachmentPolicy_RefusalsBeforeAnyOpen`, `internal/engine.TestAttachmentEgressRefusalCountsWebMCPGrant` |
| Egress, web with file content: refused when `allow_web_with_read` is false and a participant has `web`. A preset that adds `read` or `write` to `web` under `false` cannot reach a submit; see gap 2 | `internal/engine/attachment_policy.go:attachmentEgressRefusal` | `internal/engine.TestAttachmentWebWithFileOffRefusedWithoutFileTools`, `internal/config.TestAllowWebWithReadValidation`, `internal/config.TestCrossRoleWebWithRead`, `internal/config.TestPerPresetAllowWebWithRead`, `internal/acceptance.TestReviewer_WebWithReadAcceptedByDefaultRefusedWhenOff` |
| When the combination is allowed, the attachment bytes are in the canary set from commit and a `web_fetch` whose URL holds 16 bytes of an attachment is refused on the first web call; the turn record states the combination | `internal/engine/attachment_policy.go:seedAttachmentCanary` | `internal/acceptance.TestV6AttachmentPolicy_FirstWebCallCanary`, `internal/engine.TestAttachmentSeedsCanaryBeforeFirstWebCall`, `internal/server.TestTurnRecordStatesWebFileCombination`, `internal/engine.TestAttachmentTaintsConversationForLaterHistoryRules` |
| After an attachment turn is admitted the conversation is tainted and `route: "history"` refusals apply to later submits, for destinations and for web | `internal/engine/submit.go:Engine.Submit` | `internal/engine.TestAttachmentTaintsConversationForLaterHistoryRules`, `internal/acceptance.TestV6AttachmentPolicy_HistoryTaint` |
| Display: a turn's input is followed by one line per attachment (path, size, hash prefix, `web + file content` when combined), from the admitted record and again after a reconnect; the transcript shows the attached content as safe text | `internal/tui/attachments.go:attachmentLines` | `internal/tui.TestChatShowsAdmittedAttachmentRecord`, `internal/tui.TestChatWebFileDisclosureComesFromTheTurnRecord`, `internal/tui.TestTranscriptShowsAdmittedContentAndDisclosure`, `internal/server.TestAttachmentDisplayAfterReconnect`, `internal/tui.TestChatAcceptanceAttachmentLineAndNotInContext` |
| Display: an attachment, a file name and the attached line holding an escape, a carriage return and a bidirectional override are shown with visible escapes and write no such byte; the 80×24 frame with the drawer open, eight attachments, three banners and a six-line input keeps every required part | `internal/tui/attachments.go:attachmentBody` | `internal/tui.TestV6AttachmentsHostileNamesAreSafeText`, `internal/tui.TestAttachmentControlsCannotEscapeChatOrTranscript`, `internal/tui.TestV6AttachmentsCrowded80x24`, `internal/tui.TestAttachmentsRenderInPlainAndCrowdedLayouts` |

## Section 5 item 9 and section 8: engine to TUI

| Clause | Implementation | Tests |
| --- | --- | --- |
| File list and attachments end to end: the TUI lists files through the engine, sends only the chosen path, the engine reads and admits it, and the chat shows the engine's record after the live file changed | `internal/tui/file_list.go:fetchFiles`; `internal/engine/submit.go:Engine.Submit` | `internal/tui.TestV6AttachmentsEngineToTUIEndToEnd`, `internal/tui.TestChosenTokensAreSubmittedAsThePendingSet`, `internal/tui.TestV6AttachmentsSubmitEqualsAttachedLine` |
| Section 8 Lists and prompts, `Tab` switches tabs with no list open and completes with one open (command list and file list) | `internal/tui/command_list.go:App.completeCommand` | `internal/tui.TestTabSwitchesTabsWithoutAList`, `internal/tui.TestTabSwitchesTabsWhenTheListIsClosed` |

## Candidate versions

- v6 introduced `syndic-candidate/v3`, which added the `attachments:` line after `changes`
  (`candidate.CanonicalV3`, pinned by `TestCanonicalFormatV3`, `TestCanonicalFormatV3WithNone`,
  `TestCanonicalV3WithAttachmentsExact`, `TestHashV3WithAttachmentsExact`).
- The integrated current form is `syndic-candidate/v5`: `candidate.Canonical` is the v3
  form with its version line replaced, followed by an `effects:` and a `deliberation:`
  line (`TestCanonicalV5Lines`, `TestCanonicalV5Exact`). New turns of this tree are v5.
  They carry the same `attachments:` line, so every attachment binding above holds for v5.
- Older candidate forms keep their own canonical functions: `CanonicalV1`/`HashV1`
  (`TestCanonicalFormatV1Backward`, `TestV1LegacyCanonicalFormat`, `TestHashV1Consistency`) and
  `CanonicalV2`/`HashV2` (`TestCanonicalV2Format`, `TestHashV2Value`). Design: "Candidates journaled as
  v2 remain valid as recorded". These functions are only called from tests in this tree, so those
  tests prove the historical bytes can be re-derived, not that an engine path re-verifies a stored
  candidate by version; the engine reads stored hashes as recorded (gap 4).
- A submit without attachments has the legacy request hash (`TestSubmissionHashWithoutAttachmentsKeepsLegacyBytes`).

## File egress: what the rules do and do not do

- Every participant of the preset receives every attachment, so the destinations rule is
  per participant of the preset, not per role that calls tools, and it applies with no tools.
- After admission the conversation is tainted for good; later submits meet the `history`
  route refusals. The human can only start a new conversation to leave that state.
- The engine does not carry attachment content into a later turn's history, but an answer
  that quotes it is carried as any answer is, and the content itself stays in the journal
  (content reference of the attachment record).
- The canary screens for a run of 16 bytes of an attachment in web-call URLs (and MCP arguments,
  `internal/tools.TestCheckMCPArgumentsAttachedAndNestedEncodings`). It is not a filter on every
  form of leak: a paraphrase or a different encoding of the content is outside it.
- The rules decide by the roster's declared destinations and tools, not by inspecting
  what an endpoint does with a request.

## Gaps and decisions

1. **The apply form's base check reads live workspace files.** Section 3 says the TUI
   reads no workspace file or directory itself. The file list, the tokens and the attached
   line do not: `TestFileListSourcesReadNoWorkspaceFile` pins that they import no file-system
   package. But `internal/tui/changes.go:classifyPaths` opens the workspace (`os.OpenRoot`)
   and hashes each change-set path to classify it as pending, done or conflict before an
   apply. That check is from v5 milestone E (the `changes` tab) and v6 does not mention it. Not changed
   here: the task forbids absorbing another task's behaviour and editing the design. Whether
   the sentence was meant to cover the apply form is an open point for the operator.
2. **Web plus read or write under `allow_web_with_read = false`.** Section 4 refuses an
   attachment whenever that setting is false and a participant has `web`, "whether or not
   any participant has `read` or `write`". That setting also makes the roster refuse any preset
   in which one participant has `web` and a participant has `read` or `write`, so such a preset cannot
   be loaded and cannot be submitted (`TestAllowWebWithReadValidation`, `TestCrossRoleWebWithRead`,
   `TestPerPresetAllowWebWithRead`, `TestReviewer_WebWithReadAcceptedByDefaultRefusedWhenOff`). The
   case the refusal can meet is a `web`-only preset, which `TestAttachmentWebWithFileOffRefusedWithoutFileTools`
   proves. No test submits an attachment under a web plus read preset with the setting false,
   because there is nothing to submit to.
3. **No real-process terminal run in this environment.** `internal/acceptance.TestTMUX_EndToEnd`
   needs tmux and `SYNDIC_TMUX_TEST=1`; it runs in the CI `test` job and is not cited as proof
   of any clause here. The engine-to-TUI proof above drives the TUI model in process against a real
   engine and socket server.
4. **Stored candidates are not re-verified by version.** See "Candidate versions".
5. **Scan-bound size under `-short`.** `TestV6Files_ReportsTruncation` builds a tree over the
   20,000-entry bound at every size. `TestFilesScanBoundIsResumable` does so only without `-short`;
   under `-short` it uses a small bound, so the full 20,000-entry run is part of `make test` and not of
   the short suite. The attachment limits (256 KiB plus one byte, 1 MiB total, eight attachments) have no
   `testing.Short()` branch in the attachment tests named above.
