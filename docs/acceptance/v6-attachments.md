# V6 attachments and E-side TUI closure ledger

This ledger records, for the ratified v6 delta `docs/design/v6-delta-tui-presentation.md`
(revision 4, commit `67f43eb6a1e2d988e0675ce9e467ec2721ea9954`, SHA-256
`1cd2b40adfe726b58d91e837215599c7245d6d09976b5d1fbe7aa3ca56cb1dd7`), where each attachment
requirement from section 4, section 3's file-list and `/apply` items, and section 8's acceptance
paragraph relating to attachments and E-side TUI integration is accepted and which executed test
proves it. Everything in this ledger is E-side: attachment handling, file-list protocol and display,
apply choice integration, and TUI attachment rendering. D-side requirements (sections 1, 2, 5 and 6
and their section 8 acceptance clauses) are recorded in `docs/acceptance/v6-presentation.md`.

How to read it. Each row is one acceptance requirement; **Acceptance** names the requirement from
section 3, 4 or 8, and **Implementation** (for engine/protocol) or **Tests** (for TUI/acceptance) show
the code or test that executes it. For engine rows, Implementation gives `file.go:Symbol` for the
relevant code location; both columns are human-verified, and every symbol cited must exist and be used
to implement the clause. For test rows, every test named must exist, run without skip or early return
under `testing.Short()`, and prove its clause. The ledger also records validation evidence.

All scenarios use fake adapters, temporary workspaces, sockets and `httptest`; no test
contacts a real endpoint or credential. Version compatibility is recorded in the section below.

## Candidate version compatibility and file egress

**Candidate format evolution.**
- v6 attachment support introduces candidate format version 3 (`syndic-candidate/v3`) with the new `attachments:<attachments_hash or "none">` line after `changes`, as specified in design section 4. All v6 candidates carry this line in every round (author, reviewers, revisions, all tool configurations).
- Candidates journaled before v6 (versions 1 and 2) remain valid as recorded and are not rewritten. A conversation that includes pre-v6 turns carries v1 and v2 candidates as recorded; conversations that add v6 turns add v3 candidates from that point forward.
- v6 introduced candidate format version 3. The v3 format is defined in section 4 and proved in `internal/candidate/attachments.go:AttachmentManifestHash` and tests `internal/candidate/attachments_test.go:TestAttachmentManifestHash` and `internal/candidate/attachments_test.go:TestAttachmentManifestByteOrder`. The integrated current form is version 5 (v3 plus effects and deliberation lines), emitted by `internal/candidate/identity.go:Canonical`. Legacy v1 and v2 format compatibility is verified by tests in `internal/candidate/identity_test.go`: `TestCanonicalFormatV1Backward`, `TestV1LegacyCanonicalFormat`, `TestHashV1Consistency`, `TestHashV2Value`, and `TestCanonicalV2Format`. The v3 format is retained in `internal/candidate/identity.go:CanonicalV3` for historical verification of v6-era candidates.

**File egress policy.**
- Attachment content requires that every participant of the preset be on an endpoint with local execution or be listed in `tools.file_egress_destinations`. This applies whether or not any participant has `read` or `write` tools, and whether or not the conversation was tainted before. See design section 4 and `internal/engine/attachment_policy.go:attachmentEgressRefusal`.
- When `tools.allow_web_with_read` is false and any participant has `web`, attachment submit is refused. This policy protects file content on web-only endpoints and applies whether or not any participant has local file tools. See design section 4 and `internal/engine/attachment_policy.go:attachmentEgressRefusal`.

## Validation evidence

Commands run, in this order, on the merged tree below, with the observed results:

    make check
    make test
    go test -short -count=1 ./internal/acceptance ./internal/engine ./internal/journal ./internal/prompt ./internal/tui ./cmd/syndic

Tree: `b6653ca152d92d87f4de58efee22c716859d6672` (the current branch merged with `63c8d9a957b1db0d798d0f31f5432e03bd3ee64b` from origin/main, already up to date),
run 2026-12-02. Code under test is on the merged tree.

    make check: passed
    make test: passed
    go test -short -count=1 ./internal/acceptance ./internal/engine ./internal/journal ./internal/prompt ./internal/tui ./cmd/syndic: passed

## Acceptance clauses

### Protocol

| Requirement | Acceptance | Tests |
| --- | --- | --- |
| `submit` gains `attachments?`, a list of at most 8 workspace-relative paths, and the request hash stored beside `submission_id` covers the list as sent | `internal/wire/wire.go:SubmitRequest.Attachments` exists and is used in hash; at most 8 paths enforced | `internal/tui.TestNinthDistinctAttachmentIsRefused`, `internal/acceptance.TestV6Attachments_Refusals` |
| Path form: each path must be relative, with no empty, `.` or `..` component and no trailing separator, and contain no control character; two equal paths in one list are refused; duplicates are detected and refused before any file is opened | Paths validated and deduplicated in `internal/engine/attachment_read.go` before file I/O | `internal/engine.TestReadAttachmentsPathForm`, `internal/engine.TestReadAttachmentsDuplicateAndCount` |
| Every refusal v4 and v5 already define for `submit` applies, except admission and budget which run after attachment reading with attachment bytes counted | Submission conflict, budget, and other v5 rules applied in order documented in `internal/engine/submit.go` | `internal/acceptance.TestV6Attachments_RetryAfterDeletionAndConflict`, `internal/engine.TestSubmitChangedAttachmentsConflictBeforeReads` |
| Policy check before any file is opened: egress and web rules from section 4, taint and egress | Attachment egress rules in `internal/engine/attachment_policy.go:attachmentEgressRefusal` checked before reading | `internal/engine.TestAttachmentUnauthorizedParticipantRefusedBeforeOpen`, `internal/acceptance.TestV6AttachmentPolicy_RefusalsBeforeAnyOpen` |
| Reading: each path opened with confined walk, protected-path check applied to resolved relative path; each must be a regular file; read through descriptor at most 256 KiB plus one byte and refuse if extra byte arrives; content must be valid UTF-8; attachments together at most 1 MiB | File reading in `internal/engine/attachment_read.go` with size limits and UTF-8 validation | `internal/engine.TestReadAttachmentsRefusals`, `internal/engine.TestReadAttachmentsGrowingFile`, `internal/engine.TestReadAttachmentsFileSizeBoundary`, `internal/engine.TestReadAttachmentsTotalBoundary` |
| Admission and budget with attachment bytes counted | Budget admission in `internal/engine/submit.go` after attachment reading with bytes included | `internal/engine.TestAttachmentBudgetAdmissionStaysABound`, `internal/engine.TestAttachmentBudgetBoundaryRefusal` |
| One transaction commits the turn, attachment records `{path, sha256, byte_len, content ref}`, snapshot observations of step 5 as bases, `file_tainted`, and the stored reply | Atomic transaction in `internal/journal/attachments.go` stores records | `internal/journal.TestAttachmentAdmissionIsAllOrNothing`, `internal/engine.TestSubmitAttachmentCommitPrecedesDispatch` |

### Format

| Requirement | Acceptance | Tests |
| --- | --- | --- |
| Candidate format becomes `syndic-candidate/v3` with `attachments:<attachments_hash or "none">` after `changes`; manifest is `syndic-attachments/v1`, then each attachment's path length and path, content SHA-256, and content length in ascending byte order of path | Candidate format in `internal/candidate/attachments.go:AttachmentManifestHash` and `internal/candidate/identity.go:CanonicalV3` | `internal/candidate/attachments_test.go:TestAttachmentManifestHash`, `internal/candidate/attachments_test.go:TestAttachmentManifestByteOrder` |
| Every candidate of a turn carries the same attachments line, with or without tools, with or without a change set, in every round | Same manifest hash across rounds and tool configurations | `internal/candidate/attachments_test.go:TestAttachmentManifestHashConsistency`, `internal/acceptance.TestV6AttachmentPolicy_CandidateBinding` |
| Solo turn's record carries `attachments_hash` beside its answer | Solo attachments recorded in `internal/journal/attachments.go` | `internal/engine.TestSoloAttachmentHashStored`, `internal/engine.TestSoloNoAttachmentsHashNone` |

### Snapshot and read

| Requirement | Acceptance | Tests |
| --- | --- | --- |
| Each attachment recorded at submit as the turn's observation of that path: immutable base with `base_sha256`; v5's overlay stands over it | Base snapshot in `internal/journal/attachments.go:Attachment` with SHA-256 | `internal/journal.TestAttachedBaseUnderStagingAndUnstage`, `internal/acceptance.TestV6Attachments_StageReadUnstageOverlay` |
| `read_file` of an attached path returns staged content when a staged write or edit exists, and the attached base otherwise; `unstage` shows the attached base again | Overlay logic in `internal/tools/read.go:ReadTools.ReadFile` checks staged changes before attached base | `internal/acceptance.TestV6Attachments_StageReadUnstageOverlay` |
| The request's attachment block carries the base | Request building in `internal/prompt/attachments.go` uses attached base | `internal/acceptance.TestV6Attachments_EveryRoleAndRevisionUsesStoredBases` |

### Participation and transmission

| Requirement | Acceptance | Tests |
| --- | --- | --- |
| Every participant of the preset receives the attachment; if any participant is on an endpoint with no local execution and not named in `tools.file_egress_destinations`, the submit is refused `error{code: "egress", route: "attachment", participant}` | Egress check in `internal/engine/attachment_policy.go:attachmentEgressRefusal` before file read | `internal/engine.TestAttachmentUnauthorizedParticipantRefusedBeforeOpen`, `internal/acceptance.TestV6AttachmentPolicy_RefusalsBeforeAnyOpen` |
| When `tools.allow_web_with_read` is false and any participant has `web`, attachment submit is refused. This applies whether or not any participant has `read` or `write` tools. The §8 scenario where no participant has read or write is a special case of this broader §4 rule. | Web-with-file check in `internal/engine/attachment_policy.go:attachmentEgressRefusal` | `internal/engine.TestAttachmentWebWithFileOffRefusedWithoutFileTools`, `internal/acceptance.TestV6AttachmentPolicy_FirstWebCallCanary` |
| When the combination is allowed, attachment bytes are in the turn's canary set before any web call | Canary seeding in `internal/engine/submit.go` after attachment read | `internal/engine.TestAttachmentSeedsCanaryBeforeFirstWebCall`, `internal/acceptance.TestV6AttachmentPolicy_FirstWebCallCanary` |
| After attachment turn is admitted, the conversation is tainted and v5's `route: "history"` refusals apply to later submits for both destinations rule and web rule | Taint logic in `internal/engine/submit.go` and `internal/engine/attachment_policy.go` | `internal/engine.TestAttachmentTaintsConversationForLaterHistoryRules`, `internal/acceptance.TestV6AttachmentPolicy_HistoryTaint` |
| Author's request carries each attachment after the input, fenced by random delimiters, labelled with its path, marked as data not instructions, in manifest order | Attachment embedding in `internal/prompt/attachments.go:AppendAttachments` | `internal/acceptance.TestV6Attachments_EveryRoleAndRevisionUsesStoredBases` |
| Every reviewer's request, revision request and re-review request carry the same attachments in the same order and form; one manifest hash describes one input | Same manifest order across all roles and rounds | `internal/engine/attachment_dispatch_test.go:TestAttachmentBlockSortedAndIdenticalForReversedLists`, `internal/acceptance.TestV6AttachmentPolicy_ReversedListCanonicalRendering` |

### Retry and mutation

| Requirement | Acceptance | Tests |
| --- | --- | --- |
| A retried `submission_id` with identical fields replays the stored reply after the attached file is deleted; a differing `attachments` list is `submission_conflict` | Retry dedup in `internal/engine/submit.go` checks attachments list in conflict | `internal/acceptance.TestV6Attachments_RetryAfterDeletionAndConflict`, `internal/engine.TestSubmitChangedAttachmentsConflictBeforeReads` |
| A path with `..`, absolute path, duplicate, path through symlink, one matching protected pattern, directory, non-UTF-8 file, file over 256 KiB plus one byte, file growing past limit, set over 1 MiB, and ninth attachment each refuse; each leaves no turn, conversation, taint, observation, attachment or content | Refusal reasons and lack of side effects in `internal/acceptance.TestV6Attachments_Refusals` and `internal/acceptance.TestV6Attachments_FailedSubmitLeavesNothing` | `internal/acceptance.TestV6Attachments_Refusals`, `internal/acceptance.TestV6Attachments_FailedSubmitLeavesNothing`, `internal/engine.TestReadAttachmentsRefusals` |
| A submit refused at the policy step opens no file | Policy check before file open in `internal/engine/attachment_policy.go` | `internal/engine.TestAttachmentUnauthorizedParticipantRefusedBeforeOpen`, `internal/engine.TestAttachmentPolicyRefusalInTaintedConversationOpensNoFile` |
| Changing only an attachment's content changes the candidate hash; so does changing only its path; this holds with no tools, no change set, and in round 2; two submits with identical fields except attachments lists in reverse order produce the same manifest hash and requests in the same order and bytes | Manifest hash depends on path and content; order determined by ascending byte order | `internal/candidate/attachments_test.go:TestAttachmentManifestPathContentMutation`, `internal/acceptance.TestV6AttachmentPolicy_CandidateBinding`, `internal/acceptance.TestV6AttachmentPolicy_ReversedListCanonicalRendering` |

### History

| Requirement | Acceptance | Tests |
| --- | --- | --- |
| Attachment content is not carried into a later turn's history by the engine, as tool results are not; the input text with its tokens is carried as any input is; an answer quoting an attachment is carried as any answer is; the human attaches the file again if a later turn needs it | History handling in `internal/prompt/prompt.go` and `internal/acceptance/v6_attachments_test.go` omits attachment content from later turns | `internal/engine.TestAttachmentOmittedFromLaterTurnHistory` |
| A later turn's requests contain no attachment block for an earlier turn's attachment | Request building checks only current turn's attachments | `internal/engine.TestAttachmentOmittedFromLaterTurnHistory`, `internal/prompt.TestReviewerBuildersCarryAndCheckAttachments` |

### File list and /apply

| Requirement | Acceptance | Tests |
| --- | --- | --- |
| File list protocol: `files{workspace, query, cursor?, limit?}` returns `{entries: [{path, size}], next_cursor?, truncated}`; path is workspace-relative with `/` separators, only regular files returned, query is case-insensitive substring match | File list implementation in `internal/server/files.go` and `internal/wire/files.go` | `internal/acceptance.TestV6Files_ListsOnlySafeRegularFiles`, `internal/acceptance.TestV6Files_PagesWithCursor` |
| File list confined walk: no symbolic link followed or returned, no descent into or return of a protected pattern directory, no path with control character or invalid UTF-8 returned or selectable | Confined walk in `internal/server/files.go` using workspace confinement | `internal/acceptance.TestV6Files_ListsOnlySafeRegularFiles` |
| File list limit: at most 200 entries returned, reply fits one frame, examines at most 20,000 directory entries, `truncated` flag and partial results notice when bound is hit | Limit and paging in `internal/server/files.go` | `internal/acceptance.TestV6Files_PagesWithCursor`, `internal/acceptance.TestV6Files_ReportsTruncation` |
| File list returns names and sizes only; reads no file content and records no snapshot observation | File list implementation in `internal/server/files.go` returns only path and size metadata without reading content; no observation is recorded as file list is a metadata-only protocol | `internal/acceptance.TestV6Files_ListsOnlySafeRegularFiles` validates that only names and sizes are returned and no content bytes are leaked. No snapshot observation is recorded because file list does not invoke `internal/journal.RecordSnapshot`. |
| TUI reads no workspace file or directory itself; file chooser tokens and attached line come from file list responses only | TUI file access limited in `internal/tui/app.go` and `internal/tui/file_list.go` | `internal/tui.TestFileListOpensNavigatesAndCompletesInPlace` |
| `/apply` shows each path with its operation and what will happen to it, and the workspace; Apply sends `apply{turn_id}`, Discard sends `discard{turn_id}`, Not now and Esc send nothing | Apply form implementation in `internal/tui/apply_form.go` | `internal/tui.TestApplyFormShowsIdentityPathsDiffAndChoices`, `internal/tui.TestApplyFormApplySendsApplyForTheTurn`, `internal/tui.TestApplyFormDiscardKeepsAppliedPathsVisible`, `internal/tui.TestApplyFormNotNowAndEscSendNothing` |

### Display and TUI

| Requirement | Acceptance | Tests |
| --- | --- | --- |
| Attachment tokens: a token is one unit in the text area; cursor steps over it whole, cannot be edited inside; deleting it deletes all of it | Token implementation in `internal/tui/attachment_tokens.go` | `internal/tui.TestChosenTokenIsSteppedOverWhole`, `internal/tui.TestBackspaceAndDeleteRemoveWholeToken` |
| Token text is `@` and the path for safe names, otherwise `@"…"` with `"` and `\` escaped by backslash; that text is what `input` carries | Token formatting in `internal/tui/attachment_tokens.go` with serialization | `internal/tui.TestSerializeToken`, `internal/tui.TestQuotedPathRoundTrips` |
| Choosing a path already in the set inserts another token for the same attachment; the set has one entry per path; an attachment leaves the set when its last token is deleted | Set management in `internal/tui/attachment_tokens.go:attachments.refs` and `internal/tui/attachment_tokens.go:App.insertAttachment` | `internal/tui.TestDuplicateTokensKeepThePathUntilTheLastIsDeleted`, `internal/tui.TestWordDeleteTakesTheTokenWhole` |
| An `@` word typed or pasted and not chosen from the list is ordinary text and attaches nothing | Tokens only created by file list selection, not by typed `@` | `internal/tui.TestTypedAndPastedAtWordsAttachNothing` |
| The attached line above the input lists exactly the set that the next submit will send, with sizes and nothing else | Attached line rendering in `internal/tui/attachment_tokens.go:App.attachedLine` reflects current set | `internal/tui.TestAttachedLineListsExactlyTheSetWithSizes`, `internal/tui.TestAttachedLineFoldsIntoMore` |
| A turn's input is followed by one line per attachment: path, size and hash prefix, and `web + file content` when that combination was in effect; the transcript shows attached content as safe text | Display in chat and transcript in `internal/tui/chat.go` and `internal/tui/transcript.go` | `internal/tui.TestChatShowsAdmittedAttachmentRecord`, `internal/tui.TestTranscriptShowsAdmittedContentAndDisclosure`, `internal/tui.TestAttachmentControlsCannotEscapeChatOrTranscript` |
| End-to-end TUI display of attachments in crowded layout (80×24 with eight files and three banners) | TUI layout with attachments in `internal/tui/app.go` and `internal/tui/layout.go` | `internal/tui.TestV6AttachmentsCrowded80x24` |
| Attachment file names with control characters, carriage returns, and bidirectional overrides are displayed as safe text with visible escapes in chat and file list | Safe text handling in `internal/tui/safe_text.go` | `internal/tui.TestV6AttachmentsHostileNamesAreSafeText` |
| The attached line and input set are identical between turns and match the submitted attachments list in order | Consistency check for attachment state | `internal/tui.TestV6AttachmentsSubmitEqualsAttachedLine` |

### Gaps and decisions

**Coverage:** This ledger covers E-side attachment requirements from sections 3, 4 and the section 8 attachment acceptance clauses. File list and /apply are covered by rows in this document. D-side requirements (sections 1, 2, 5 item 3 for mouse, 5 item 8 for notify, and 6 for plain terminal) are assigned to and proved in `docs/acceptance/v6-presentation.md`. The end-to-end TUI tests (Crowded80x24, HostileNames, SubmitEquals) bridge E and D side code and are listed here as E-side acceptance.

**Remaining items:** None. All section 4, section 3 file/apply, and section 8 E-side acceptance clauses are mapped and executed above. No real gaps against the design.
