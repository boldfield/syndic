# V6 addendum 8 acceptance ledger

This ledger records which test proves each case of section 5 of v6 addendum 8
(`docs/design/v6-addendum-8-opening-a-conversation.md`, ratified December 9, 2026, SHA-256
`caca9624de4a0057b182483aa9f1db1801024e2cb5f4ba9ca4fb877f8d2be637`): the 15 cases. The tests are those
of LD-01 to LD-04. Each row quotes a case and names, as `package.TestName`, the tests that prove it.
`internal/tui.TestOpeningLedger` fails if a case of section 5 has no row, if a row does not quote its
case verbatim, or if a named test does not exist. Whether a test proves its case was decided by
reading it.

The generated frames LD-04 adds are `internal/tui/testdata/v6/golden/loading-row-submitted-turn-80x24.txt`,
`loading-reveal-record-not-read-80x24.txt` and `loading-row-plain-80x24.txt`, written by
`internal/tui.TestLoadingRowSubmittedTurnFrame80x24Golden`, `TestLoadingRevealRecordNotReadFrame80x24Golden`
and `TestLoadingRowPlainFallbackRuleFrame80x24Golden`. `loading-row-80x24.txt` (LD-02) is written by
`TestLoadingRowFrame80x24`. No test cited here contacts a real endpoint or needs a credential.

Open cases: none. One is covered less than its words:

- Case 11 (a width too small for the row): the row outgrows the chat's narrowest width (40) only
  with a count past a million turns, so `TestLoadingRowOneRowAtNarrowWidth` opens ten million turns
  with no connection, and is skipped under `go test -short`.

| Case | Tests |
| --- | --- |
| Opening a conversation of three turns with the replies held: the chat shows the conversation line and `loading conversation: 0 of 3 turns`, and no turn. | `internal/tui.TestLoadingRowHoldsTurnsBackThenRevealsThem` |
| Releasing the replies of the newest and then the oldest turn: the row reads `1 of 3`, then `2 of 3`, and still no turn is drawn. | `internal/tui.TestLoadingRowHoldsTurnsBackThenRevealsThem`, `internal/tui.TestFirstLoadCountsRepliesAndEndsOnce` |
| Releasing the last reply: in the next frame the row is gone and all three turns are drawn, oldest first, with the chat at its bottom. | `internal/tui.TestLoadingRowHoldsTurnsBackThenRevealsThem` |
| With two of three replies landed, a submit is accepted, its request carries the conversation's id, and the new turn is drawn below the loading row; when the last reply lands the three opened turns are drawn above it. | `internal/tui.TestLoadingRowSubmitDuringLoad`, `internal/tui.TestLoadingRowSubmittedTurnFrame80x24Golden` |
| One read fails while the connection is up: the first load ends when the other two land; the failed turn is drawn as `turn <id>: record not read` at its place; a later successful read of it replaces the row with the turn. | `internal/tui.TestLoadingRowRecordNotRead`, `internal/tui.TestFirstLoadCountsRepliesAndEndsOnce`, `internal/tui.TestLoadingRevealRecordNotReadFrame80x24Golden` |
| Opening a conversation of one or more turns with the connection down: the loading row reads `0 of <n>`, stays through the connection coming up, and the first load ends as in case 3. | `internal/tui.TestLoadingRowConnectionDown`, `internal/tui.TestFirstLoadOpenedWithTheConnectionDown`, `internal/tui.TestFirstLoadConnectionDownThenUp` |
| After the first load has ended, the connection is lost and regained: no turn is hidden at any frame, and no loading row is drawn. | `internal/tui.TestLoadingRowNotAgainAfterReconnect`, `internal/tui.TestFirstLoadEndedStaysEndedAcrossReconnect` |
| `/switch` to a second conversation while the first is in its first load: the loading row counts the second conversation's turns only, and a late reply for a turn of the first changes neither the row nor what is drawn. | `internal/tui.TestLoadingRowSecondOpening`, `internal/tui.TestFirstLoadSecondOpeningCountsOnlyItsOwnReads` |
| A new conversation, and an existing conversation whose list of turns is empty, each with the connection up and with it down: no loading row at any frame. | `internal/tui.TestLoadingRowNoneForNewOrEmpty`, `internal/tui.TestFirstLoadEmptyOpeningBeginsNone`, `internal/tui.TestFirstLoadNewConversationWithConnectionDown` |
| A conversation whose records the TUI already holds from an earlier opening in the same process: the loading row is still drawn until the reads of this opening settle. | `internal/tui.TestLoadingRowRecordsAlreadyHeld`, `internal/tui.TestFirstLoadReopenWithRecordsHeld` |
| At a width too small for the row, it is cut at the right and remains one row. | `internal/tui.TestLoadingRowOneRowAtNarrowWidth` |
| `/new` during a first load with a read held: the next frame has no loading row and shows the new conversation; the held reply, arriving later, draws nothing and moves nothing; the same with the connection lost and regained before the reply would have arrived. | `internal/tui.TestLoadingRowNewConversationDuringLoad`, `internal/tui.TestFirstLoadAbandonedByTypedNewAndReconnect`, `internal/tui.TestFirstLoadAbandonedByReconnectBeforeNewOpening`, `internal/tui.TestFirstLoadHideTransitionDrawsNoRowAndNothingLater` |
| With the read of the last awaited turn held, `/budget` for that turn returns: the command reports as today, `<k>` does not advance and no opened turn is drawn; releasing the held read ends the first load. | `internal/tui.TestLoadingRowBudgetReply`, `internal/tui.TestFirstLoadBudgetReplySettlesNothing` |
| During a first load, on the chat tab, `/apply` and `/discard` each send no request, open no form and say `the conversation is loading; nothing sent`, for a hidden turn whose change set is settled and for a turn submitted since the opening; after the first load ends both work as before this addendum. | `internal/tui.TestFirstLoadRefusesApplyAndDiscardOffChangesTab`, `internal/tui.TestFirstLoadRefusesApplyAndDiscardForASubmittedTurn`, `internal/tui.TestFirstLoadCommandsWorkAfterItEnds` |
| A second read of an awaited turn begun before the first returns: the first result, arriving, does not advance `<k>`; the second does, once. | `internal/tui.TestFirstLoadSecondReadOfAnAwaitedTurn` |
