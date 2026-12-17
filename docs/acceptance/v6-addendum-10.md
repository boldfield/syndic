# V6 addendum 10 acceptance ledger

This ledger records which test proves each line of section 5 of v6 addendum 10
(`docs/design/v6-addendum-10-terminal-title-and-status.md`, SHA-256
`999d16909488c8a933a49a0377ebbb65b40784deb839c753777346dff6054d3b`): the 13 lines, 1 to 12 and 9a.
The tests are those of TT-01 and TT-02, and TT-03 adds `TestTitleControlCharactersNeverReachTheTerminal`.
Each row quotes a line and names, as `package.TestName`, the tests that prove it.
`internal/tui.TestTerminalTitleAndStatusLedger` fails if a line of section 5 has no row, if a row does
not quote its line verbatim, or if a named test does not exist. Whether a test proves its line was
decided by reading it. Each test reads the bytes written outside the frames from a writer it supplies,
with `TERM`, `TERM_PROGRAM`, `LC_TERMINAL` and whether standard output is a terminal given by the test.
No test cited here contacts a real endpoint, needs a credential, sleeps, or writes to the test
process's own terminal.

What the ledger cannot say: the behaviour in a real iTerm2 (that the tab shows the dot and the word)
and inside tmux was not tested by the suite. The tests prove the bytes, not what a terminal does with them.

Open lines: none. The rows are in the document's order.

| Line | Tests |
| --- | --- |
| With `TERM=xterm-256color` and no conversation, the TUI writes the save-title request and then the title `syndic`, once. With `TERM_PROGRAM=iTerm.app` as well, the bytes are, in this order, the save-title request, the title, and the status `idle`. | `internal/tui.TestTitleStartWritesSaveThenTitleOnce`, `internal/tui.TestStatusStartOrderOnITerm` |
| Opening a named conversation writes the title with the name; opening an unnamed one writes `syndic <short id>`. | `internal/tui.TestTitleOpeningNamedAndUnnamed`, `internal/tui.TestTitleFirstSubmitGivesTheId` |
| A `conversation_name` reply with a higher `seq` for the shown conversation writes the new title; one with a lower `seq` writes nothing; one for another conversation writes nothing. | `internal/tui.TestTitleNameReplies` |
| A name holding ESC, BEL, a newline and a C1 control reaches the terminal with none of them. A name of 200 cells is written as 79 cells and `…`. A safe name of 78 one-cell characters followed by one emoji sequence that is a single two-cell cluster is 80 cells and is written whole; with one more character before the emoji it is written as its first 79 cells and `…`, the cluster dropped whole. The cut is the same at every screen width. A short id is written through the same function. | `internal/tui.TestTitleTextSafeAndCut`, `internal/tui.TestTitleEmojiClusterCutReachesTheTerminal`, `internal/tui.TestTitleCutIgnoresScreenWidth`, `internal/tui.TestTitleControlCharactersNeverReachTheTerminal` |
| Redrawing a frame with nothing changed writes no title and no status. | `internal/tui.TestTitleStartWritesSaveThenTitleOnce`, `internal/tui.TestStatusNotWrittenOnRedraw` |
| With `TERM=dumb`, with `TERM` unset, and with standard output a pipe, no title, no save or restore request and no status is written. | `internal/tui.TestTitleNotWrittenOffATerminal` |
| With `TERM_PROGRAM=iTerm.app`: at start the status is `idle`; a submitted turn writes `working` once; its end as `approved` writes `done`; a key press writes `idle`. The same with `LC_TERMINAL=iTerm2` and `TERM_PROGRAM` unset. | `internal/tui.TestStatusTurnLifecycle` |
| A turn ending `incomplete` writes `error`; one ending `cancelled` writes `idle`. | `internal/tui.TestStatusEndings` |
| Opening a conversation whose last turn ended before the TUI opened it writes `idle`, not `done`. | `internal/tui.TestStatusOpenedEndedTurnIsIdle` |
| Opening a conversation with an ended turn and a running one, where the running turn's record has arrived and the ended turn's read is still outstanding: the status is `working` while the chat shows addendum 8's loading row. A turn that ends `approved` while the transcript tab or a panel is shown, or while a form is open, writes `done` then, and a key pressed in the form writes `idle`. | `internal/tui.TestStatusWorkingWhileNotDrawn`, `internal/tui.TestStatusCarriedFromReview` |
| With `TERM_PROGRAM=Apple_Terminal` and `LC_TERMINAL` unset, the title is written and no status is. | `internal/tui.TestStatusNotWrittenOffITerm`, `internal/tui.TestTitleAppleTerminalWritesTheBytes`, `internal/tui.TestDetectTerminalReports` |
| Quitting writes, after the screen is restored and in this order, `state=clear` and the restore-title request; on a terminal that takes a title and no status, the restore-title request alone. The same on an exit through an error that restores the screen. | `internal/tui.TestStatusExitAfterScreenRestoredCleanAndError`, `internal/tui.TestStatusClearedBeforeRestoreTitle`, `internal/tui.TestTitleExitAfterScreenRestoredCleanAndError`, `internal/tui.TestTitleExitWritesRestoreAlone` |
| No frame's rows differ, byte for byte, between a run on a terminal that takes a status and a run with the same `TERM` and neither `TERM_PROGRAM` nor `LC_TERMINAL` set. | `internal/tui.TestStatusChangesNoFrame`, `internal/tui.TestTitleLeavesFramesUnchanged` |
