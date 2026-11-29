# v6 addendum 3: the changes tab as a list

Revision 3, DRAFT, dated November 29, 2026. Author: Fable. Not approved, not hash-bound. Revision 2 (26,151 bytes, SHA-256 `b9a1a213ad32aa31e101a803a89cc13e196fe73af0d0a5034dab09037ff8d0e3`) and revision 1 were each blocked by Codex and by Muse on November 29, 2026; section 9 records the rounds. This addendum extends the v6 delta as ratified (35,593 bytes, SHA-256 `1cd2b40adfe726b58d91e837215599c7245d6d09976b5d1fbe7aa3ca56cb1dd7`) and the v5 delta's section 6, "Apply" and "TUI", neither of which it edits. It stands beside v6 addenda 1 and 2 and changes neither. It governs only what the TUI's `changes` tab and apply form show, which change set `/apply` and `/discard` name, and when the TUI reads records it already has requests for. It adds no request type, no event and no journal record, and changes nothing in the engine. Peer review of this addendum does not by itself authorize implementation.

## 0. Why

The `changes` tab as built shows one change set: that of the turn on screen. It exists only while that turn has one, cuts every line at the terminal's width, and draws the diff in one colour. On November 29, 2026 the operator, using it, could not see the end of a long diff line, was shown `appliable` for a change set the engine had already applied, and had no way to find an earlier turn's change set. The operator asked for: wrapped and coloured diffs; every change set of the conversation in one list, each collapsed to start and expandable; a title that says what the change was; and the turn's id in the description. The operator also decided, the same day, that applied and discarded change sets stay shown, as v5 section 6 already requires.

## 1. What stands, and the terms

- v5 section 6: a change set is `appliable`, `applied`, `partial`, `conflict` or `discarded`; each path has its own outcome; both are shown in the `changes` tab; a discarded change set is shown with its per-path outcomes; an applied override is shown as applied under human override. `apply` and `discard` and their refusals are unchanged.
- v6 section 1: everything the TUI did not write itself is content and is displayed only as safe text; no meaning is carried by colour alone; the tab shows its scroll position as a percentage.
- v6 addendum 1 section 1, "Measure": widths are counted in terminal cells. v6 addendum 2 section 1, "Units and widths" and "The wrap rule": a unit is one character of the safe text or one visible replacement, at most six cells wide; wrapped text places units left to right, a unit that does not fit starts a new row, nothing is removed and no unit is split. Spaces at the end of a line are units and are kept. The characters this addendum draws itself, `→`, `▸`, `▾`, `…` and `↳`, each count as one cell.

**Plain mode.** The TUI is in plain mode when colour is off, with `TERM=dumb`, and at any size below 80×24, as built. In plain mode no style is written on this tab or in the apply form. Every rule below gives the same rows in both modes; only styles differ.

**Width.** Rows are laid out for the terminal's width, or for 12 cells if the terminal is narrower. No row is wider than the terminal at 12 cells or more. Twelve is the indentation of four, a two-cell continuation mark and one unit of six cells. This floor is a property of how rows are laid out. The TUI's own minimum size stands: below it the TUI shows its too-small message, as built, and draws no tab.

**Scope.** The turns of the open conversation are those of its scope as built, in the scope's order, oldest first. A turn outside that scope, whatever the TUI knows of it, is not listed, and with no conversation scope there is no `changes` tab.

**Entry.** One change set of one turn of the scope. "Newest" means last in the scope's order.

**Records.** Each time a conversation is opened the TUI reads, with the existing `turn` request, the record of every turn of its scope, whether or not it merged that turn's record before; and it reads the record of a turn that joins the scope. Knowing a turn only from an event is not having its record. The tab's entries come from those records. A change set whose record was merged before the conversation was last opened is unsettled (section 4) until the read begun at that opening has been merged, so a change made while another conversation was shown is never presented as current.

**The tab exists** whenever at least one turn of the scope has a change set in a merged record, whichever turn is on screen.

## 2. The list

**Order.** Entries are listed newest first.

**An entry's two lines.** Every entry draws these, collapsed or expanded.

1. The title line: column 0 holds `→` when the entry is selected and a space otherwise; column 1 holds `▸` when the entry is collapsed and `▾` when it is expanded; column 2 is a space; then the title, from column 3. The title is the first line of the turn's input as safe text, with spaces at both ends removed. If it is wider than the cells that remain, it is cut so that its last cell is `…`; a unit that would straddle the cut is dropped whole. The title line is one row. The selected entry's title line is also drawn in the selection style.
2. The description line, indented by four: `turn `, the first eight characters of the turn's id, ` · `, the state, ` · `, the number of paths as `1 path` or `<n> paths`. Then ` · <k> of <n> applied`, where k is the number of paths whose own outcome is `applied`, when the state is `applied`, `partial` or `conflict`, or is `discarded` with k at least one. Then ` · applied under human override` when the turn is `overridden` and k is at least one.

**The title's text.** The input is content the TUI fetches by the turn record's input reference; it fetches it for every entry. Until it has it, the title is `(input loading…)`; if the fetch failed, `(input unavailable)`; if the record has no input reference, `(input not recorded)`; and if the first line, after the spaces at its ends are removed, is empty, `(no text)`. These four are written by the TUI. The title is a label: the input in full is in the chat and the transcript.

**The state shown** is the change set's state from its record, or one of the two words section 4 gives while the record is not settled.

**Collapsed and expanded.** Every entry is collapsed when the TUI starts. Whether an entry is expanded is kept for the life of the process, per change set, across tabs and across opening other conversations, and is not persisted. A collapsed entry draws its two lines and nothing else. An expanded entry draws, under them:

- `changes <first 12 of changes hash> · snapshot <first 12 of snapshot hash>`;
- while the state is `appliable`, `partial` or `conflict`, the base check line (below);
- for each path, a blank row, then `<path> (<op>): <outcome>`, then its diff by section 3. The outcome is the path's own, as built: `pending`, `applied` or `conflict`, and `not applied` for a pending path of a discarded change set. Where the diff is not available the rows as built stand in its place: `(diff loading…)`, `(diff unavailable: …)`, `(diff not loaded)`, and the `binary content, not shown: …` line.

One blank row separates entries.

**Rows of an entry.** Apart from the title line, every row of an entry is indented by four and wrapped by the wrap rule to the width less four. A continuation row of anything but an added, removed or context line of a diff (section 3) begins, after the indentation, with `↳` and a space, and is wrapped to the width less six. So a continuation of a description, a path line, a base check line or a diff header can never be read as a diff line, with or without colour.

**Where content can be.** Columns 0 to 2 hold only `→`, `▸`, `▾` and spaces. The title is the one content that begins in column 3. All other content begins in column 4 or later.

**Base check.** The check is the live classification of the change set's paths as built, and its line is drawn as built. It is made per entry: when an entry whose state is `appliable`, `partial` or `conflict` is expanded, and again each time that change set's record settles (section 4) while it is expanded, whichever turn is on screen. Until an entry's first check finishes the line is the checking line as built, `base check: checking the workspace…`; afterwards the last finished result stands until a newer one replaces it. Checks of one change set are ordered by when they began, and a result never replaces the result of a check begun after it. For `applied` and `discarded` no check is made or drawn.

**Selection.** One entry is selected whenever the tab exists. In each conversation the selection is *by default* until the user chooses: by default it is the newest entry, and moves to a newer one when one appears, so the order in which records arrive cannot leave an older entry selected. The user chooses by pressing `up` or `down`, by expanding or collapsing, or by a command that names the selected entry; from then on the selection is kept by change set and a newer entry appearing does not move it. Opening a conversation, or the chosen entry leaving the scope, returns the selection to by default.

**Keys.** The list's keys act only while the `changes` tab is active and none of these owns the keyboard, each of which keeps its keys as built: the apply form, a question, a confirm or reason form, the conversation chooser, the command list, and a panel shown in place of the tab. The reviews drawer opens only on the chat tab and is not affected.

- `up` and `down` select the previous and the next entry in the listed order, whatever the input holds; at either end they do nothing. The view then scrolls by the least amount that shows the selected entry's title line.
- `pgup` and `pgdn` scroll the view by its height less one, without changing the selection.
- `home` and `end` go to the first and the last row when the input holds no character; otherwise they are the input's keys, as on the chat tab.
- `enter`, when the input holds no character, expands the selected entry if it is collapsed and collapses it if it is expanded. When the input holds only whitespace, `enter` does nothing, as built. Otherwise it submits the input, as on every tab.
- The mouse wheel does nothing on this tab, as today. This addendum adds no mouse input.

**The view when rows change.** When rows are added, removed or rewrapped by anything other than a scrolling key (an entry appearing, a state changing, a diff or a title arriving, an expansion or collapse, a resize): if the selected entry's title line was shown, it stays on the same row of the view; otherwise the row that was first in the view stays first, or, if that row no longer exists, its entry's title line does. The view is then brought within the content.

**Scroll position.** The percentage is computed as built from the rows as drawn, after wrapping, at the current width and with the current entries expanded; it is `100%` when everything fits.

## 3. Diffs

A diff is the unified diff the TUI generates from the stored base and new contents, as built, with three lines of context. Its lines are of six kinds, known from how the TUI built the diff and never from a line's text: the two file header lines, a hunk header, an added line, a removed line, a context line, and the marker `\ No newline at end of file`. A removed line whose content begins `-- ` and an added line whose content begins `++ ` are a removed and an added line.

- **Added, removed and context lines.** The line is wrapped to the width less four. Each continuation row begins with the line's first character, `+`, `-` or a space, placed before the unit that continues the line and taking one cell of the width; nothing is replaced.
- **File headers, hunk headers and the marker.** Wrapped as "Rows of an entry" says, with `↳ ` on continuation rows. The marker is drawn directly under the last row of the line it describes.
- **Styles.** Outside plain mode, an added line is drawn in the `diff add` pair and a removed line in the `diff remove` pair of the operator's style table; file headers, hunk headers and the marker are dim. The style covers the row's text, continuation rows included, and ends at the end of each row.

**The apply form.** The form's diffs are these same rows, with the same marks, kept spaces and styles, without the indentation of four, in the form's width. The form draws them as the TUI's own rows: it does not wrap them again, escape their styles or remove spaces at their ends. The form's other lines stand as built.

## 4. `/apply`, `/discard` and the state shown

**Which change set.** While the `changes` tab is active, `/apply` and `/discard` name the selected entry's turn. On any other tab they name the turn on screen, as today.

**Settled and unsettled.** Every read of a turn's record, and every `apply` and `discard` the TUI sends, keeps the turn and change set it was made for, and its result is applied to that turn and change set only.

- *Moments.* A change set's record is invalidated at each of these moments: the TUI receives an event of that change set; the TUI sends `apply` or `discard` for it; one of those commands completes, by a reply, a refusal or a failure. At each moment the TUI begins a new read of that turn's record.
- *One read counts.* Reads of one turn's record are ordered by when they began. Only the result of the read begun last changes anything: a success sets the change set's state and outcomes, and a failure marks the read failed. The result of any read begun earlier, success or failure, is dropped when it arrives, whatever order results arrive in. So an older record cannot bring back an earlier state, and an older failure cannot replace a newer success.
- *Settled.* A change set is settled when no `apply` or `discard` the TUI sent for it is outstanding and the read begun last for its turn has succeeded. Otherwise it is unsettled. A read that finishes while a command is still outstanding therefore does not settle it; the command's completion begins the read that can.
- *What is shown.* While unsettled, the entry's description shows `refreshing…` in place of the state and without the applied count, and the expanded rows show what they last showed. If the read begun last failed, the description shows `state unknown` instead; a new read is begun when the entry is next selected, expanded or named by a command, and at the next event of that change set.
- *No command on an unsettled record.* While a change set is not settled, `/apply` and `/discard` naming it, and the apply form's Apply and Discard choices, send nothing and say `change set <id> is being refreshed; nothing sent`.

**The form is bound.** The apply form belongs to the turn and change set it was opened for. Whether it is still valid, its base check, its candidate and its contents are that turn's, whichever turn is on screen and whatever is selected; another turn appearing, or the turn on screen changing, does not close it. While its change set is not settled the form shows `refreshing…` or `state unknown` where it shows the state, its Apply and Discard choices are refused as above, and "Not now" and scrolling work as built. When its change set settles in a state that does not admit apply, the form closes and the TUI says `change set <id> is <state>; nothing to apply`.

**Whose event.** An event belongs to the turn it names, where it names one; otherwise to the turn whose record holds the change set the event names. An event that belongs to a turn outside the scope changes nothing on the tab; that turn's record is read when its conversation is next opened. If no turn can be found for an event, the TUI begins a read of the record of every turn of the scope, and every change set of the scope is unsettled until its turn's read succeeds. An event is never attributed to the turn on screen merely because that turn is on screen.

**Refusals in words.** When the settled state of the named change set does not admit the command, the TUI sends nothing and says `change set <id> is <state>; nothing to apply` or `…; nothing to discard`. When the engine refuses an `apply` or `discard`, the TUI shows the refusal as built and reads the record as above; if the state it then settles in does not admit the command, it shows that same sentence with that state in place of the refusal. The state in the sentence always comes from a record, never from the refusal's detail, which may be a reason such as `not_approved` and not a state.

## 5. Bounds

A collapsed entry is two lines and needs one content, its turn's input. The base and new contents of a change set are requested only when its entry is expanded or the apply form opens on it; the request made today for the contents of the change set of the turn on screen, whatever tab is shown, is removed. A path's diff is computed once for its two contents and kept; the bound on that computation as built stands. Given the diffs, building the tab's rows takes time proportional to the number of entries plus the rows the expanded entries draw.

## 6. Acceptance

Each line is tested through the TUI on the `changes` tab at 80×24 and at 40×24 unless it names a size. A line that names a width under 40 columns is tested on the row layout directly, since the TUI draws no tab at that size. Style assertions are made at 80×24 with colour on; at 40×24 the TUI is in plain mode and the same rows hold no style.

List and titles:

- A conversation whose scope has three turns with change sets and one without lists three entries, newest first, all collapsed, the newest selected: six rows and two blank rows. A turn of another conversation that has a change set is not listed and does not make the tab exist. With a turn that has no change set on screen, the tab exists and lists the others. With no change set in scope there is no `changes` tab.
- The three records arriving oldest last, and again newest last, both end with the newest selected. After `down`, a new turn's entry appears at the top and the selection stays on the entry chosen.
- A title longer than the width ends in `…` in the last column and splits no unit; a title with spaces at both ends is drawn without them; an input whose first line is only spaces is titled `(no text)`; a title whose input is still loading, failed to load, or has no reference reads `(input loading…)`, `(input unavailable)`, `(input not recorded)`; a title holding an escape sequence and a bidirectional override shows each as its visible replacement.
- Descriptions: `turn <8 characters> · appliable · 2 paths`; `… · applied · 1 path · 1 of 1 applied`; `… · partial · 3 paths · 1 of 3 applied`; `… · conflict · 2 paths · 1 of 2 applied`; `… · discarded · 2 paths · 1 of 2 applied`, whose expanded entry shows one path `applied` and one `not applied`; `… · discarded · 2 paths` when none was applied; and the suffix ` · applied under human override` for an overridden turn with an applied path.

Keys and view:

- `enter` with no character in the input expands the selected entry and again collapses it; with only spaces in the input it does nothing; with text it submits the text and changes no entry. `down` and `up` select the next and previous entry and bring its title line into view by the least scrolling, with a multi-line input in progress as well; `up` on the newest and `down` on the oldest change nothing.
- `pgup` and `pgdn` move the view by its height less one and keep the selection; `home` and `end` reach the first and last row with an empty input and move the input's cursor otherwise.
- At 80×24 with the command list open, `up` and `down` select a command; at 40×24 the command list does not open, as built. With the apply form, a question, a confirm form, the conversation chooser, or a panel in place of the tab, each keeps `up`, `down` and `enter` as built and no entry is selected, expanded or collapsed.
- An entry stays expanded after switching tabs and back and after opening another conversation and returning, and is collapsed after the TUI restarts. Returning to a conversation selects its newest entry.
- With the selected title line on the view's third row: a new entry appearing above, a description rewrapping, a diff arriving in an entry above, and a resize from 100 to 80 columns each leave that title line on the third row, or within the content where that is impossible. With the selected entry out of view, the entry at the top of the view stays at the top.
- The percentage is `100%` when the list fits, `0%` at the top and `100%` at the bottom of one that does not, and every row is reachable.

Rows and diffs:

- An expanded entry whose diff has an added, a removed and a context line each three times the width shows every unit of each across rows; each continuation row begins, after the indentation, with `+`, `-` or a space, followed by the unit that continues the line; no row is wider than the terminal. A line ending in three spaces keeps them.
- A path of 200 characters wraps in the path line, in both file headers and in the base check line that names it; every continuation row begins `↳ ` after the indentation, including one whose text begins `+`, `-` or `@@`; nothing is cut. A wrapped hunk header does the same.
- A file without a final newline draws `\ No newline at end of file` under the line it describes, dim, and laid out for 12 columns its continuation rows begin `↳ `.
- At 80×24 with colour on, added rows carry `diff add`, removed rows `diff remove`, and file headers, hunk headers and the marker the dim style, each ended at the row's end. With colour off, with `TERM=dumb` and at 40×24 the same rows hold no escape sequence. An added line `++ not a header` is drawn as an added line and a removed line `-- not a header` as a removed line.
- A path, a title and a diff line holding an escape sequence, a carriage return and a bidirectional override draw each as its visible replacement, whole, laid out for 12 columns, and nothing but spaces, `→`, `▸` and `▾` is drawn in columns 0 to 2.
- `(diff loading…)` is shown under a path of a just-expanded entry until its contents arrive; an unavailable content shows `(diff unavailable: …)`; a binary path shows its not-shown line; and for the last two the apply form still refuses apply as built.
- The apply form opened on an entry shows its diffs wrapped, marked and styled by section 3, with the trailing spaces of a line kept.

Base check:

- An expanded appliable, partial or conflict entry shows the base check line, the checking line until the first check finishes; an expanded applied or discarded entry shows none.
- A workspace file changed before an entry is expanded is reported by that entry's first check. An expanded entry that is not the turn on screen is checked again after an event of its change set. Of two checks, the one begun first finishing second does not replace the other's result.

Commands and state:

- On the `changes` tab with the second entry selected, `/apply` opens the form naming that entry's turn and change set and `/discard` discards it; on the chat tab both name the turn on screen. The form opened on the second entry stays open and valid when another client's submit changes the turn on screen.
- After an apply through the TUI the entry reads `refreshing…` and then `applied · 1 path · 1 of 1 applied`, without a restart. `/discard` on it then sends nothing and shows `change set <id> is applied; nothing to discard`; `/apply` on a discarded one shows `…; nothing to apply`.
- A change set applied by another client, with no command here, reads `applied` after its event. When that event has not arrived and the TUI's `/discard` is refused, the entry settles as `applied` and the sentence `change set <id> is applied; nothing to discard` is shown. An `/apply` refused `not_approved` shows the refusal as built and never the words `is not_approved`.
- A record read begun before an apply and arriving after the read begun at its reply does not return the entry to `appliable`. Two reads begun after one event whose results arrive in the reverse order leave the result of the one begun last. A failure of a read begun earlier, arriving after a later read's success, leaves the entry settled and not `state unknown`.
- A read begun when `apply` is sent and finished before the apply's reply leaves the entry `refreshing…`, and a second `/apply` then sends nothing; the entry settles only after the reply and the read it begins.
- A failed read shows `state unknown`, a command then sends nothing and says the change set is being refreshed, and selecting the entry begins the read again.
- With the apply form open, another client's apply event arrives: the form shows `refreshing…`, its Apply and Discard choices send nothing and say the change set is being refreshed, "Not now" still closes it, and when the read lands the form closes with `change set <id> is applied; nothing to apply`. With the form open and the read failing, both choices send nothing and pressing one begins the read again.
- With conversation B's change set merged as `appliable`, conversation A is opened, another client applies B's change set, and B is opened again: its entry reads `refreshing…` until the read begun at that opening lands, then `applied`, also when a read of B begun before the switch arrives last.
- An event for which no turn can be found causes every record of the scope to be read again, shows every entry `refreshing…` until its read lands, and attributes nothing to the turn on screen. An event that names a turn of another conversation changes nothing on the tab.

Bounds:

- With 200 collapsed entries, one of them the turn on screen, no base or new content of any change set has been requested; expanding one requests only that one's. Each entry's input has been requested once.

## 7. Left out

Highlighting the code inside a diff by its language. Breaking wrapped text at spaces. A count of pending change sets on the tab bar. Filtering or searching the list. Collapsing single files within an entry. Selecting or expanding with the mouse. A summary of a change written by a model: the title is the user's own first line. Any change to what `apply` and `discard` do.

## 8. Settled by the operator, and open points

Settled by the operator on November 29, 2026 ("I agree with your earlier suggestions", of the three choices the author put):

- S1. Entries are listed newest turn first.
- S2. `enter` on an empty input expands and collapses the selected entry.
- S3. `up` and `down` move the selection; scrolling by one row is given up, and `pgup`, `pgdn`, `home` and `end` remain.

Also settled the same day: every change set of the conversation is listed (S4), entries start collapsed (S5), the title is the first line of the turn's input and the description carries the turn's id (S6), applied and discarded change sets stay listed (S7), and code is not highlighted by language (S8).

Open points: none.

## 9. Disposition of review

**Revision 1, November 29, 2026.** 12,629 bytes, SHA-256 `145bd6c0…f821ab0`. Blocked by both. Codex required seven changes (C1 to C7) and Muse twelve (M1 to M12). Neither objected to S1 to S8. Both found that no request type, event or engine change is needed. The record is `review/2026-11-29-v6-addendum-3-rev1-review.md`.

| Point | Required | Where answered |
|---|---|---|
| C1, M3 | An ordering contract for re-reading a record; what is shown meanwhile; failure; whose event; commands on an unsettled record | Section 4: settled and unsettled, whose event |
| C2, M3 | A refusal's detail is not always a state | Section 4: refusals in words |
| C3, M7 | Wrapped headers stay recognisable without colour; the no-newline marker; the repeated character is added, not substituted; a minimum width | Section 1: width; section 2: rows of an entry; section 3 |
| C4, M6, M7 | Every row wrapped, not only diffs; the outcome words; k defined; loading and unavailable rows; the column claim | Section 2: an entry's two lines, collapsed and expanded, rows of an entry, where content can be |
| C5, M4 | Key precedence; what an empty input is; `home` and `end` | Section 2: keys |
| C6, M5 | Expansion lifetime; initial selection against arrival order; the view when rows change; ends of the list | Section 2: collapsed and expanded, selection, keys, the view when rows change |
| M1 | Which turns are listed, their order, and where their records come from | Section 1: scope, entry, records, the tab exists |
| M2 | The title's data path and its placeholders | Section 2: the title's text; section 5 |
| C4, M8 | The apply form bound to its turn; its diff rows through the form's drawing | Section 3: the apply form; section 4: the form is bound |
| M9 | The base check per entry, in flight, and out of order | Section 2: base check |
| M10 | The fetch bound against the prefetch as built | Section 5 |
| M11 | Colour against plain mode | Section 1: plain mode; section 6 preamble |
| C7, M12 | Acceptance for the above | Section 6 |

Optional notes taken: the style names of the operator's table, the drawn characters counted as one cell, the page size and percentage as built, and the applied count on a discarded description (Muse); a collapsed entry is two lines and not two rows, and the diff computation named apart from row layout (Codex).

**Revision 2, November 29, 2026.** 26,151 bytes, SHA-256 `b9a1a213…7ff8d0e3`. Blocked by both. Codex: C2 to C6 satisfied, C1 and C7 not; four new required changes (D1 to D4). Muse: M1 to M12 all satisfied; two new required changes (N1, N2). The record is `review/2026-11-29-v6-addendum-3-rev2-review.md`.

| Point | Required | Where answered |
|---|---|---|
| D1, C1 | A read that finishes before its command does must not settle; order among reads begun after one moment; failures ordered too | Section 4: settled and unsettled; section 6 |
| D2 | A change made while another conversation is shown | Section 1: records; section 4: whose event; section 6 |
| D3, N1 | The open form's Apply and Discard gated like the commands; what the form shows; closing | Section 4: settled and unsettled, the form is bound; section 6 |
| D4, C7 | The 12-cell floor against the TUI's minimum size; the command list at 40×24 | Section 1: width; section 6 preamble and keys |
| N2 | The mouse wheel does nothing on this tab today | Section 2: keys |

Optional notes taken: the view keeps the row that was first, not its entry's title (Codex); the checking line's wording as built and "only whitespace" (Muse).

**Revision 3 terminal votes.** Codex: APPROVE (C1, C7 and D1 to D4 satisfied; "New required changes: None."). Muse: APPROVE (N1 and N2 satisfied; "New required changes: None."). Neither objected to S1 to S8, and there are no open points. Operator, November 29, 2026: "Ratify". Voted on the text of revision 3 at 30,593 bytes, SHA-256 `7562b6bd1ca0a2974c8b4961baca128df0a72c6e0ac3790bd02b37bbb5173994`; this paragraph is the only difference between that text and this one. The record is `review/2026-11-29-v6-addendum-3-rev3-review.md`.
