# V6 addendum 9 acceptance ledger

This ledger records which test proves each case of section 4 of v6 addendum 9
(`docs/design/v6-addendum-9-running-turn-progress.md`, SHA-256
`ee02711ff5e00a017a8e8599f74ff665911094bd3556a4f275f2c0fe60883473`): the 23 cases, 1 to 22 and 18a.
The tests are those of PG-01 to PG-04. Each row quotes a case and names, as `package.TestName`,
the tests that prove it. `internal/tui.TestRunningTurnProgressLedger` fails if a case of section 4
has no row, if a row does not quote its case verbatim, or if a named test does not exist. Whether
a test proves its case was decided by reading it.

The generated frames PG-04 adds are `internal/tui/testdata/v6/golden/pinned-progress-bottom-80x24.txt`,
`pinned-progress-scrolled-80x24.txt` and `pinned-progress-plain-80x24.txt`, written by
`internal/tui.TestPinnedProgressRowGoldenAtTheBottom`,
`TestPinnedProgressRowGoldenScrolledToTheProgressRow` and `TestPinnedProgressRowGoldenPlain`.
PG-01 to PG-03 changed no generated frame. No test cited here contacts a real endpoint or needs a
credential.

Open cases: none. The rows' cases are read in the ledger's order, which is the document's.

| Case | Tests |
| --- | --- |
| A running turn with three tool entries, the chat at its bottom, everything fitting: the progress row is drawn at its place in the content, the first row of the chat's area is the content's own row, and no row of the frame repeats the progress row. | `internal/tui.TestNothingPinnedWhenEverythingFits` |
| A running turn whose rows after the progress row exceed the chat's area, the chat at its bottom: the first row of the area is the progress row, the last row shown is the capped content's last row, and the rows between are the rows of the capped content that would be shown there with nothing pinned. | `internal/tui.TestProgressRowPinnedAtTheBottom`, `internal/tui.TestPinnedProgressRowGoldenAtTheBottom` |
| In case 2 the scroll information on the conversation line, and the scroll position, are equal to those of the capped content drawn with nothing pinned. | `internal/tui.TestProgressRowPinnedAtTheBottom` |
| From case 2, scrolling up one row at a time: at every step until the progress row itself is the first row shown, the first row of the area is the progress row and the row that was covered at the step before is the second row. At the step where the content's first shown row is the progress row, it is drawn once. | `internal/tui.TestPinnedRowFollowsScrollingUp`, `internal/tui.TestPinnedProgressRowGoldenScrolledToTheProgressRow` |
| Scrolled up so that the progress row is below the last row shown: no pinned row. With the seen mark before the progress row and ten one-row tool entries, `↓ <n> new lines` counts ten rows for the item: the progress row, the `earlier tool calls` row and eight entries. | `internal/tui.TestNothingPinnedWhenProgressRowIsBelowTheWindow`, `internal/tui.TestTenOneRowEntriesCountTenNewLines` |
| The clock advances by one second while pinned: the pinned row's spinner and elapsed time change as the progress row's do. | `internal/tui.TestPinnedRowTakesTheFramesClock` |
| The turn ends while pinned: the next frame has no pinned row, no progress line and no tool-call lines, and shows the outcome as today. | `internal/tui.TestNothingPinnedAfterTheTurnEnds` |
| `/switch` to another conversation while pinned: no pinned row in the next frame. Switching back while the turn still runs, after the first load: the progress row is pinned again when it is above the area, and not otherwise. | `internal/tui.TestSwitchEndsThePinAndSwitchingBackPinsAgain` |
| During a first load of a conversation whose running turn is an opened turn: no pinned row at any frame before the first load ends. | `internal/tui.TestNoPinDuringTheFirstLoadOfAnOpenedRunningTurn`, `internal/tui.TestTurnSubmittedDuringTheFirstLoadIsPinned` |
| With the conversation list open, and on the transcript, participants and changes tabs: no pinned row. | `internal/tui.TestNoPinOffTheChatsOwnTab` |
| With the band on, the pinned row carries no `chrome` background and the conversation line does. On a 16-colour profile the pinned row is directly below the fallback rule. | `internal/tui.TestPinnedRowIsAChatRowOnTheBand`, `internal/tui.TestPinnedRowIsBelowTheFallbackRule` |
| Plain mode, and `TERM=dumb`: the pinned row is the progress row's plain form and the frame holds no escape sequence under `TERM=dumb`. | `internal/tui.TestPinnedRowInPlainModeAndTermDumb`, `internal/tui.TestPinnedProgressRowGoldenPlain` |
| With drafts on, a draft taller than the chat's area, and no tool entry and no later item after the progress row, the chat at its bottom: the progress row is shown at its place, after the draft, and nothing is pinned. | `internal/tui.TestDraftTallerThanTheAreaIsNotPinned` |
| A terminal whose chat area is five rows, with ten rows after the progress row: the first row of the area is the pinned row and the other four are the content's last four rows. A chat area of two rows, at the bottom: the pinned row and the content's last row; `End` from a scrolled position gives the same. A chat area of one row: no pinned row at any scroll position, every row of the content can be shown by scrolling, and `End` shows the content's last row. | `internal/tui.TestPinnedRowAcrossAreaSizes` |
| Resizing from 80 to 100 columns and back while pinned and anchored away from the bottom, with an anchor that does not clamp to the bottom at either width: the anchor's row is the first row of the layout before, between and after; in each of those frames the first row shown is the pinned row and the second is the row after the anchor's. Scrolling up one row then shows the anchor's row second. | `internal/tui.TestPinnedAnchorRowAcrossAResize` |
| Eight tool entries: all eight are drawn and no `earlier tool calls` row. | `internal/tui.TestRunningTurnDrawsAtMostEightToolEntries`, `internal/tui.TestRunningTurnFrameDrawsTheLastEightEntries` |
| Nine tool entries: the row `1 earlier tool call not shown` directly below the progress line, then entries two to nine in order. Thirty entries: `22 earlier tool calls not shown`, then the last eight. | `internal/tui.TestRunningTurnDrawsAtMostEightToolEntries`, `internal/tui.TestRunningTurnFrameDrawsTheLastEightEntries` |
| With nine entries, the first of which is still running: it is not drawn. Its status changing draws nothing. | `internal/tui.TestHiddenEntryStatusChangeChangesNothing`, `internal/tui.TestHiddenEntryStatusChangeChangesNoRowOfTheFrame` |
| A frame with nine entries, followed by a frame in which one of those calls no longer draws a line and no call has been added, so that there are eight: `1 earlier tool call not shown` and eight entries, then all eight remaining entries and no `earlier tool calls` row. A frame with ten entries, followed by one in which a call among the last eight no longer draws a line and no call has been added, so that there are nine: `2 earlier tool calls not shown`, then `1 earlier tool call not shown` and the last eight of the nine. Each is tested with a provider read whose line stops being drawn, and with a staged effect unstaged, counting the entry the `unstage_effect` call itself draws, if it draws one, in the totals. | `internal/tui.TestEntryLeavesAndTheCountFollows` |
| With nine entries, the ninth changes from running to executed: its rows are replaced in place and the eight drawn are the same eight. | `internal/tui.TestLastEntryStatusChangeReplacesItsRowsInPlace`, `internal/tui.TestLastEntryStatusChangeReplacesItsRowsInFrame` |
| An entry that wraps to three rows at 80 columns counts as one of the eight. | `internal/tui.TestWrappedEntryCountsAsOne`, `internal/tui.TestWrappedEntryCountsAsOneInFrame` |
| A call that draws no row under the earlier rules is not counted: eight entries and two such calls draw eight entries and no `earlier tool calls` row. | `internal/tui.TestCallsThatDrawNoRowAreNotCounted`, `internal/tui.TestCallsThatDrawNoRowAreNotCountedInFrame` |
| The transcript tab, for the turn of case 17, shows what it showed before this addendum. | `internal/tui.TestTranscriptTabShowsEveryCallOfTheNineEntryTurn` |
