# v6 addendum 10: the terminal's title and the tab's status

Revision 3, DRAFT, dated December 16, 2026. Author: Fable. Not approved, not hash-bound. Revision 1 (10,064 bytes, SHA-256 `e9a71315bcd8dc2392f6ad9bbd538a121bc2b825ae6a52bcfe2e09d839cda074`) was blocked by Codex with one required change. Revision 2 (12,304 bytes, SHA-256 `fb472cc0fafb4d08bf7b300e66e002ad591287c910599a03596b9ff6df7d3d60`) was approved by Codex and blocked by syndic with two. Section 8 records both. It adds to the v6 delta and changes nothing in it. It relies on v21 section 2 (a conversation's name) and on v6 addendum 8 (opening a conversation).

## 0. Why

On December 16, 2026 the operator showed a row of iTerm2 tabs. Each tab running Claude Code carried the name of its session, a coloured dot, and a word under the name: `working`, `done` or `Idle`. A tab running `syndic` carries none of this. With several conversations open in several tabs, the operator cannot tell which tab holds which conversation, or which has a turn running and which has finished, without selecting each.

Claude Code does this with two things, neither of them private to it. It sets the terminal's title, with the ordinary xterm sequence. And it reports its state to iTerm2, which draws the dot and the word. iTerm2 documents two sequences for the report: OSC 21337, which sets the dot's colour and the word directly, and OSC 7501, the "Program Status Protocol", which reports a state from a fixed list and leaves the drawing to the terminal. This addendum uses the title sequence and OSC 7501.

## 1. What stands, and the terms

Everything of the v6 delta and its addenda stands. Nothing here changes a row or a cell of the screen, a request, a reply, the journal, or what a model is sent. What is added is written to the terminal outside the screen's content, and the terminals the author knows of ignore a sequence they do not know; section 4 limits where each is written.

Terms:

- The **shown conversation** is the conversation the chat tab shows, as in addendum 8. Before the first submit of a new conversation there is none.
- A **terminal that takes a title** is one for which `TERM` is set and is not `dumb`, with standard output a terminal.
- A **terminal that takes a status** is a terminal that takes a title for which `TERM_PROGRAM` is `iTerm.app` or `LC_TERMINAL` is `iTerm2`.
- The **key press** of section 3 is any key or mouse event the TUI receives.

## 2. The title

**What.** On a terminal that takes a title, the TUI sets the window and icon title (`OSC 0 ; <text> ST`, with BEL as the terminator) to:

| The shown conversation | The text |
|---|---|
| has a name | the name |
| has no name | `syndic ` and the conversation's short id, as the conversation line shows it, passed through the same function as a name |
| there is none | `syndic` |

The name is the one the conversation line shows, from the same reply and under the same rule of the highest `seq` seen (v21 section 2). It passes through the function that makes it safe for the conversation line, so no control character of a name reaches the terminal, and it is then cut to 80 cells when longer. Width is measured, and the cut made, as the conversation line measures and cuts a name: in terminal cells, by grapheme cluster, a cluster being kept whole or dropped whole (as built, `ansi.StringWidth` and `ansi.Truncate`). The budget is fixed at 80 cells and does not depend on the width of the screen: a safe name of at most 80 cells is written whole, and a longer one is written as the longest run of whole clusters from its start that is at most 79 cells wide, followed by `…`, which is one cell. The workspace, the turn count and the preset are not in the title.

**When.** The title is written when the TUI starts, and again whenever the text above changes: when the shown conversation changes, when it gets its id at the first submit, and when the name the conversation line shows changes, which v21 has happen only on a `conversation_name` reply, there being no event for a name. It is not written when the text is the same as the last written.

**On exit.** Before it sets the first title the TUI asks the terminal to save its title (`CSI 22 ; 0 t`), and on every exit that restores the screen it asks the terminal to restore it (`CSI 23 ; 0 t`). A terminal without the title stack keeps the last title until the shell sets its own.

**The order of what is written.** At start: the request to save the title, then the title, then, on a terminal that takes a status, the status. On an exit that restores the screen, after the screen is restored: the clearing of the status, on a terminal that takes one, then the request to restore the title. Between those, a frame's change that calls for both writes the title first.

**What iTerm2 shows.** iTerm2 composes a tab's label from the title and, by the profile's setting, the name of the running program in parentheses. The `(claude)` in the operator's tabs is that, and a `syndic` tab will read `<name> (syndic)` under the same profile. The TUI does not write the parenthesis.

## 3. The status

**What.** On a terminal that takes a status, the TUI reports one state for the program as a whole (`OSC 7501 ; state=<state>:app=syndic ST`, with BEL as the terminator, no `id`, no `msg`, no `title`, no `progress`):

| In the shown conversation | The state |
|---|---|
| a turn is open | `working` |
| the last turn ended `approved`, `solo_complete` or `overridden`, and no key has been pressed since the TUI learned of it | `done` |
| the last turn ended `incomplete`, and no key has been pressed since the TUI learned of it | `error` |
| anything else, including no shown conversation and a turn that ended `cancelled` | `idle` |

**What "open" rests on.** The state is decided from what the TUI knows of the shown conversation's turns, and not from what the screen draws. A turn is open from the moment the TUI holds a record of it that has no terminal state, whether that record came from the TUI's own submit, from an event, or from a read made when the conversation was opened, to the moment its record has one. So the status is `working` while addendum 8's first load still shows its loading row, when another tab or a panel is shown in place of the chat, and while a form is open; none of those draws the turn, and none changes the status. Addendum 8's rules for what is drawn are untouched.

**What "learned of" rests on.** The TUI learned of a turn's end when it held that turn's record as open and then as ended. A turn whose first record the TUI holds is already ended, as for the earlier turns of a conversation it opens, was not learned of: the state is `idle`.

iTerm2 draws `working` in orange, `done` in green, `error` in red and `idle` in grey, and itself turns `done` and `error` to idle at a key press in the session. The rule of the table agrees with that, so the TUI's next report after a key press does not bring a seen `done` back.

**When.** The state is written when the TUI starts and whenever it differs from the last written. It is not written on a timer and not once a frame.

**On exit.** On every exit that restores the screen the TUI writes `state=clear`. iTerm2 also removes a `working` or `idle` record when the program exits, so an exit that restores nothing leaves at most a `done` or `error` until the next key.

**No question is asked of the terminal.** The TUI does not send the query form of OSC 7501 and reads no reply. Whether to write is decided from the environment alone, by the terms of section 1.

**Waiting for the operator.** The protocol has a state `blocked`, for a program that waits on its user. The TUI does not report it in this addendum: see O3.

## 4. When nothing is written

Nothing of sections 2 and 3 is written when standard output is not a terminal, when `TERM` is unset or `dumb`, or by any command other than the TUI (`syndic run`, `syndic conversations` and the rest write no title and no status). `NO_COLOR` and a screen below the minimum size, which make the TUI plain, change nothing here: neither sequence draws on the screen.

There is no setting. The roster is the engine's and has no table for a client, and this addendum does not add one: see O5.

## 5. Acceptance

Each line is a fixture on the bytes the TUI writes outside its frames, with a recorded environment.

1. With `TERM=xterm-256color` and no conversation, the TUI writes the save-title request and then the title `syndic`, once. With `TERM_PROGRAM=iTerm.app` as well, the bytes are, in this order, the save-title request, the title, and the status `idle`.
2. Opening a named conversation writes the title with the name; opening an unnamed one writes `syndic <short id>`.
3. A `conversation_name` reply with a higher `seq` for the shown conversation writes the new title; one with a lower `seq` writes nothing; one for another conversation writes nothing.
4. A name holding ESC, BEL, a newline and a C1 control reaches the terminal with none of them. A name of 200 cells is written as 79 cells and `…`. A safe name of 78 one-cell characters followed by one emoji sequence that is a single two-cell cluster is 80 cells and is written whole; with one more character before the emoji it is written as its first 79 cells and `…`, the cluster dropped whole. The cut is the same at every screen width. A short id is written through the same function.
5. Redrawing a frame with nothing changed writes no title and no status.
6. With `TERM=dumb`, with `TERM` unset, and with standard output a pipe, no title, no save or restore request and no status is written.
7. With `TERM_PROGRAM=iTerm.app`: at start the status is `idle`; a submitted turn writes `working` once; its end as `approved` writes `done`; a key press writes `idle`. The same with `LC_TERMINAL=iTerm2` and `TERM_PROGRAM` unset.
8. A turn ending `incomplete` writes `error`; one ending `cancelled` writes `idle`.
9. Opening a conversation whose last turn ended before the TUI opened it writes `idle`, not `done`.
9a. Opening a conversation with an ended turn and a running one, where the running turn's record has arrived and the ended turn's read is still outstanding: the status is `working` while the chat shows addendum 8's loading row. A turn that ends `approved` while the transcript tab or a panel is shown, or while a form is open, writes `done` then, and a key pressed in the form writes `idle`.
10. With `TERM_PROGRAM=Apple_Terminal` and `LC_TERMINAL` unset, the title is written and no status is.
11. Quitting writes, after the screen is restored and in this order, `state=clear` and the restore-title request; on a terminal that takes a title and no status, the restore-title request alone. The same on an exit through an error that restores the screen.
12. No frame's rows differ, byte for byte, between a run on a terminal that takes a status and a run with the same `TERM` and neither `TERM_PROGRAM` nor `LC_TERMINAL` set.

## 6. Left out

- Other terminals' own status sequences (for example the progress bar of `OSC 9 ; 4`), and tmux pass-through. Inside tmux, `TERM_PROGRAM` is `tmux`, so no status is written unless `LC_TERMINAL` is `iTerm2`, in which case it is written and tmux, without pass-through, drops it; the title is written and tmux takes it as the pane's title.
- OSC 21337, with which a program chooses its own colour and word. The fixed states are enough, and they leave the look to the terminal.
- A count or a list of other conversations' turns: see O2.

## 7. Open points, each with the author's position

- **O1. Which terminals get the status.** Position: iTerm2 only, by the two environment variables. No other terminal is documented as reading OSC 7501, and an unknown OSC is ignored by every terminal the author knows of, but not asking is safer than assuming.
- **O2. Other conversations.** Once v17 is built, a conversation that is not shown can have a turn running in the same engine. Position: the tab reports the shown conversation only. A tab is one TUI showing one conversation, and the operator who wants each conversation's state in a tab opens a tab for each. The protocol could carry one record per conversation, by `id`, and iTerm2 would then show the most urgent; that is a later addendum if wanted.
- **O3. `blocked`.** iTerm2 draws it in blue as `waiting`. The TUI has moments that wait on the operator: a staged change set to accept, and a stopped effect set to acknowledge. Position: leave it out of this addendum and report those as `done`, which they follow; adding `blocked` needs a rule for each such moment and for when it ends.
- **O4. `done` after `overridden`.** Position: `done`. The operator made the override, and the turn has an answer.
- **O5. A way to turn it off.** Position: none. The roster is read by the engine and has no table for the TUI, and iTerm2 can be told in its own settings to ignore a program's title. The alternatives are a flag of `syndic` or an environment variable, either of which a task can add later without a change to these rules.
- **O6. The title of an unnamed conversation.** Position: `syndic <short id>`. The alternative is the workspace's last path element, which is what the operator's Claude Code tabs show, but two conversations in one workspace would then read alike.

## 8. Record of review

**Round 1, December 16, 2026, revision 1.** Codex blocked with one required change. Syndic's run of that round had not begun when the block arrived and was withdrawn; it reviews from revision 2.

- Codex (a turn was open only once the chat drew its progress line, and addendum 8 holds every opened turn back during a first load, so a running turn could be reported `idle`): section 3, "What 'open' rests on": the state follows the TUI's record of the turn and not what is drawn. Acceptance 9a.
- Optional notes taken: acceptance 3 names the `conversation_name` reply, v21 having no event for a name; section 6's sentence on tmux allows for `LC_TERMINAL`; acceptance 9a covers a turn ending behind another tab, a panel or a form.

**Round 2, December 16, 2026, revision 2.** Codex approved, with two optional notes. Syndic, in its first reading, found Codex's change closed and blocked with two required changes.

- Syndic R2 (the 80-cell cut did not say how width is measured, and the code has two measures that differ for an emoji sequence): section 2 takes the conversation line's measure and cut, by grapheme cluster, with a fixed budget. Acceptance 4.
- Syndic R3 (nothing ordered the title and the status at start, or the clearing and the restoring at exit): section 2, "The order of what is written". Acceptance 1 and 11.
- Optional notes taken: the short id passes through the safe-text function; acceptance 9a names the outcome; section 1 no longer says every terminal ignores an unknown sequence.
