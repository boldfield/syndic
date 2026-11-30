# v6 addendum 4: reading the chat

Revision 3, DRAFT, dated November 29, 2026. Author: Fable. Not approved, not hash-bound. Revision 2 (18,088 bytes, SHA-256 `920093f81622f28dfdb254e53a7b03babc70209da79d7447ad0901c94e650899`) was approved by Muse and blocked by Codex, and revision 1 was blocked by both, on November 29, 2026; section 8 records the rounds. This addendum extends the v6 delta as ratified (35,593 bytes, SHA-256 `1cd2b40adfe726b58d91e837215599c7245d6d09976b5d1fbe7aa3ca56cb1dd7`) and changes one rule of v6 addendum 2 as ratified (36,365 bytes, SHA-256 `df0502a46d2fc14a57480f62399aace4598a8ec9afedab9158ea7925710be1ef`), named in section 1. It stands beside v6 addenda 1 and 3 and changes neither. It governs only how the chat tab lays out turns and wraps their text. It changes no request, no event and nothing in the engine. Peer review of this addendum does not by itself authorize implementation.

## 0. Why

On November 29, 2026 the operator, reading a conversation of nineteen turns on a terminal about 190 columns wide, found the chat hard to read. Four things in that frame are the cause. Words are cut wherever the row ends ("pr" / "oposed", "guarante" / "e"), because answers wrap unit by unit and v6 addendum 2 kept that rule. Prose runs the full width of the terminal. One turn follows the next with no space between them. And a prompt looks like the text around it: only its `›` mark sets it apart. The mock-up the operator chose for v6 has none of these faults, but the v6 text did not require what the mock-up shows, so it was not built.

## 1. What stands, the changed rule, and the terms

Everything of v6 section 1 stands: safe text, the two leading spaces of every content row, the marks of chat lines, the outcome strings word for word. Everything of v6 addendum 2 stands except the rule changed here. Units, widths in cells, the content width and the available width are as addendum 2 section 1 defines them. Plain mode is the TUI's as built: colour off, `TERM=dumb`, or a size below 80×24; in plain mode no style is written.

**The changed rule.** v6 addendum 2 section 1, "The wrap rule", says of wrapped text: "Nothing is removed and no unit is split" and "There is no breaking at spaces"; its section 7 lists "breaking wrapped text at spaces" as left out. For the text section 2 of this addendum names, those two sentences are replaced by section 2, which breaks at spaces and leaves undrawn exactly the spaces its rule 3 names; "no unit is split" stands everywhere. For all other text addendum 2's wrap rule stands as written, and is called the unit rule below.

## 2. Wrapping at spaces

**Where.** The word rule applies, on the chat tab with Markdown rendering on, to the inline text of a paragraph and of a heading, wherever the block is, inside a block quote or a list item included; and, in every mode, to a turn's prompt as echoed. The unit rule stands for everything else: fenced and indented code, display math, the info string line, reference definition lines, table cells and the lines of a stacked table; the whole of an answer with `/raw on` and in plain mode, which are the exact-text views and are laid out in the full width; and every other tab and the drawer.

**What it works on.** One source line at a time: the units that line draws after inline rendering, so with markup removed and with what addendum 2 adds, such as a link's destination. The two leading spaces of a row and what containers draw to the left are not part of the line. A line handed to the rule with no units is one empty row; which lines are handed to it is addendum 2's matter, and a blank line of an answer is still the one blank row addendum 2 gives it. The rows have the width section 3 gives the block, which is at least six cells, so one unit always fits an empty row.

**Words.** The units of a code span and of a math span, their spaces included, count as units that are not spaces. A word is a longest run of units that are not spaces. A visible replacement is a unit of a word. So a code span or a math span is never broken at a space inside it and none of its spaces is ever left undrawn.

**The word rule.** A line is laid out from the left.

1. The spaces the line begins with are placed by the unit rule, over as many rows as they need. A line of spaces only is placed entirely by this rule.
2. Each word is then taken in turn.
   - If it fits in what remains of the row, it is placed there.
   - Otherwise, if it fits an empty row, a new row is started and it is placed there; this holds also when the row so far holds only the line's leading spaces, and those spaces are not repeated.
   - Otherwise it is wider than an empty row. If the row already holds a word, a new row is started. The word is then placed by the unit rule from where it starts. Its last row holds a word, and the rule goes on from there.
3. The spaces after a word, when another word follows them on the line, are placed on the row where that word ended, as many as fit. Those that do not fit are not drawn, and the following word starts a new row.
4. The spaces after the last word of a line are placed by the unit rule. All of them are drawn.

Rows after the first begin where addendum 2 says a wrapped row of that block begins: at the container's column, and for a list item at its text column. Styles continue across a break as they do today.

**What is not drawn.** Only the spaces rule 3 names: spaces between two words of one line that do not fit on the row of the word before them. They fall where the row ends, and the next row begins with the next word. They are added to addendum 2's inventory. No other unit is removed, and no unit is split. The transcript tab, and `/raw on`, show every space.

**Bound.** Laying out a line takes time proportional to its length.

## 3. Width

Let A be a block's available width as addendum 2 defines it: the content width less what every container around the block draws to its left. Whether a block quote or a list item is a container, including addendum 2's rule that one leaving less than six cells is not, is decided with A. The 100-cell limit below is never passed down as a container's available width.

- **Prose blocks** are drawn in A or 100 cells, whichever is less: a paragraph, a heading, including one written with an underline, and a thematic break.
- **Full-width blocks** are drawn in A: fenced code, with its info string line and with the two-space rule of addendum 2 unchanged; indented code; display math; a table, its cells and its stacked lines; and a reference definition.
- Block quotes and list items have no width of their own.
- A prompt is drawn in the content width or 100 cells, whichever is less.
- With `/raw on`, and in plain mode, an answer's unformatted safe text is laid out by the unit rule in the content width, as built.

So a paragraph inside a list item whose text begins eight cells in may hold 100 cells of text and end at cell 108. A terminal whose content width is 100 cells or less is unaffected by this section.

## 4. Turns

**The blank row.** One blank row is drawn before every turn's prompt, the first turn's included, and nowhere else. The blank rows an answer's own text draws are unchanged.

**The outcome group moves, and nothing else.** A turn's outcome group is its outcome line, with its `· <n> reviews` ending, and the `checked with <n> lookups` line that directly follows an approval's outcome line. The outcome group is drawn before every other item of the turn's result: the reason, the open blocks, the missing-answer line, and the answer or candidate. No other two items of a turn change their order: attachment lines, a notice and `not in context` each stay where the code as built draws them relative to the prompt and to the turn's other items. By state, against the code as built:

- approved: the outcome group, then the answer. As built the answer came first.
- incomplete: the outcome line `INCOMPLETE, not approved`, then the reason, the open blocks, the missing-answer line, and the candidate when there is one. As built the reason and the blocks came first, and an incomplete turn without a candidate drew no outcome line at all. v5 section 5 requires one ("A turn that ended `incomplete` or `cancelled` shows its outcome banner and, below it," the missing-answer line), so it is drawn with or without a candidate.
- solo, overridden and cancelled, with or without a candidate, already draw the outcome line first and are unchanged; a cancelled turn keeps its open blocks.
- a running turn is unchanged: when drafts are on and a draft exists, the `UNREVIEWED DRAFT` banner, in its styled and plain-mode forms, directly before the draft; then the progress line and its tool-call lines.

No unreviewed text is drawn without the warning that applies to it, and that warning is above it.

**The prompt.** Outside plain mode the `›` of the mark is drawn in the accent pair of the operator's style table, and the prompt's text in bold on every row of the prompt. The mark is on the prompt's first row only; later rows keep the two unstyled leading spaces of a content row. A turn that is drawn dim as built, as one `not in context` is, keeps its dimming and its prompt is not bold. A selected turn's prompt is drawn as built. In plain mode the prompt is drawn without style, as built.

**Following (v6 addendum 1).** The blank row is an item of one row belonging to the turn it precedes. It is that turn's first row wherever addendum 1 counts or anchors rows and wherever earlier turns are counted. A position within a line counts every unit the line draws, the spaces rule 3 leaves undrawn included; those spaces belong to the row before the break, and the next row begins at the next word's first unit. So a position does not depend on the width, and an anchor or a seen mark resolves to the same unit after a resize.

## 5. Acceptance

Each line is tested through the TUI on the chat tab with Markdown rendering on, unless it says otherwise. Style assertions are made at 80×24 or larger with colour on.

Words:

- A paragraph of ordinary words at 80, 100 and 190 columns splits no word: every row ends at the end of a word or holds part of a word wider than the row.
- A word of 300 units in a paragraph starts a new row and is split by the unit rule; the word after it continues on its last row when it fits; the words before and after it are not split. A visible replacement of six cells is never split and counts as part of its word.
- `a`, 200 spaces and `b`, at 80 columns, draw `a` and the spaces that fit on one row and `b` at the start of the next, and no row is made of the spaces left undrawn. `a` followed by 200 spaces and nothing else draws all 200.
- A paragraph's second line beginning with four spaces and a word draws the four spaces once, before the word. In rows of ten cells: four leading spaces and an eight-cell word draw the spaces on one row and the word whole on the next; four leading spaces and a twelve-cell word begin the word after the spaces and split it by the unit rule; fourteen leading spaces and a word take two rows of spaces and the word after them; ten leading spaces fill a row exactly and the word starts the next. The same cases hold inside a block quote.
- On the wrapping rule itself, not through an answer: a line of no units is one empty row, and a line of twenty spaces in rows of ten cells is two rows of spaces. Through the TUI, an answer line of twenty spaces between two paragraphs is one blank row, as addendum 2 requires.
- A code span `` `a      b` `` with six spaces, at a row end, moves whole to the next row and draws its six spaces; a code span wider than a row is split by the unit rule and every space of it is drawn; the same for `$a   b$`.
- A bullet item, an ordered item nested under it, and a block quote, each with a paragraph long enough to wrap, split no word, and their later rows begin at the columns addendum 2 gives. Bold text that wraps is bold on both rows; a link whose text wraps keeps its destination underlined.
- A table cell, a fenced code line and a reference definition line that wrap do so by the unit rule, as addendum 2's fixtures state.
- With `/raw on`, and with colour off, an answer whose line is 150 cells of words at 190 columns is drawn on one row; one of 400 cells is wrapped by the unit rule, splitting a word; and every space of `a`, 200 spaces and `b` is drawn.
- The transcript tab, the reviews drawer and the changes tab draw the same content exactly as before this addendum.

Width:

- At 190 columns no paragraph, heading or prompt holds more than 100 cells of text on a row, a thematic break is 100 cells, and a fenced code line of 150 cells, an indented code line, a display math line, a reference definition and a table whose natural width is 150 are each drawn without wrapping.
- At 190 columns a paragraph in a block quote holds up to 100 cells of text after the bar, not 98; a paragraph in a list item whose text column is eight ends at cell 108; a thematic break in that item is 100 cells; and a fenced code line of 150 cells in that item is not wrapped.
- At 190 columns a list item indented by 95 spaces is a container, and one indented so far that less than six cells of the content width remain is drawn as paragraph text, exactly as at that width under addendum 2 alone. A six-cell visible replacement in a paragraph nested eight levels deep is drawn whole.

Turns:

- A conversation of three turns shows one blank row before each prompt, the first included, and none between a prompt and its outcome or between an outcome and its answer.
- An approved turn shows, in order, the prompt, the outcome line ending `· <n> reviews`, `checked with <n> lookups` when there are lookups, and the answer. An incomplete turn shows the prompt, `INCOMPLETE, not approved`, the reason, the open blocks, the missing-answer line, and the candidate when it has one; without a candidate it shows the same lines and no candidate. A cancelled turn shows its outcome line, the missing-answer line, its open blocks and its candidate when it has one. Solo and overridden turns are as before.
- A running turn without a draft shows the prompt and then the progress line and its tool-call lines. With drafts on and a draft, it shows `UNREVIEWED DRAFT` directly above the draft and the progress line after it; in plain mode the banner is `!! UNREVIEWED DRAFT !!`.
- An answer whose first line is the text of an outcome line, and one whose first line begins `› `, are drawn indented by two and unmarked, under the turn's real outcome line.
- A turn with an attachment line and a turn `not in context` keep those lines where they were, relative to the prompt.
- The prompt's `›` is drawn in the accent colour and its text in bold, on a prompt of three rows as on one, with the mark on the first row only; a dim turn's prompt is not bold; a selected turn's prompt is as built; in plain mode the prompt holds no style.

Following:

- With the chat at the bottom, an answer arriving keeps the last row shown. After `PgUp`, the first shown row does not change when a turn is added, and `↓ <n> new lines` counts the new turn's blank row.
- With the view anchored on a turn's blank row, and with it anchored on the row beginning `b` of `a`, 200 spaces and `b`, resizing from 80 to 100 columns and back keeps the same row first. A seen mark on that `b` row gives the same new-line count before and after the resize.

Bounds and frames:

- A paragraph of 1,000,000 units with a space every tenth unit, and one with no space at all, are each laid out in time proportional to their length, checked by doubling.
- Reference frames at 80×24 and 190×50 of a conversation of three turns, one approved after a revision, one incomplete with a candidate and one solo, are checked in and compared byte for byte.

## 6. Left out

Justified text and hyphenation. Breaking at characters other than spaces, such as `/` or `-` in a long path. Word wrapping in table cells, in raw and plain mode, in the transcript, the drawer and the changes tab. A setting for the prose width. Rules or boxes between turns. Any change to the outcome strings or to a running turn's order.

## 7. Settled by the operator, and open points

Settled by the operator on November 29, 2026 ("Do it", of the author's proposal): prose wraps at spaces (S1); prose is capped at about 100 cells while code and tables keep the full width (S2); a blank row separates turns (S3); the prompt is bold with the mark in the accent colour (S4).

Open points: none. O1 of revision 1, the outcome line under the prompt, was supported by both reviewers and stands. O2 of revision 1, wrapping raw and plain mode at spaces, is withdrawn by the author: Codex supported it and Muse opposed it, and Muse's reason holds, that those views recognise no blocks, so the rule would wrap code and tables and lose the count of spaces in the views meant to show the text exactly.

## 8. Disposition of review

**Revision 1, November 29, 2026.** 10,149 bytes, SHA-256 `24630d0e…ffcc506e`. Blocked by both. Codex required four changes (C1 to C4) and Muse six (M1 to M6). Neither objected to S1 to S4. The record is `review/2026-11-29-v6-addendum-4-rev1-review.md`.

| Point | Required | Where answered |
|---|---|---|
| C1, M1 | The word rule total and deterministic: leading spaces, a word after them, over-long words, trailing spaces, empty and all-space lines | Section 2: what it works on, the word rule; section 5 |
| M2 | Bound what is left undrawn; the changed rule must except "Nothing is removed"; code and math spans keep their spaces | Section 1: the changed rule; section 2: words, what is not drawn |
| M3, O2 | Raw and plain mode stay on the unit rule at full width | Section 2: where; section 3; section 7 |
| C2, M4 | One available width for container recognition; the cap not passed to containers; every block named once | Section 3 |
| C4, M5 | The turn order by state; the draft banner; cancelled turns' blocks; what else is drawn between prompt and result | Section 4: the outcome group moves, and nothing else |
| C3, M6 | The blank row and undrawn spaces in addendum 1's follow model | Section 4: following; section 5 |

Optional notes taken: the mark on the first row only (Codex); which characters carry the accent, dim turns, the four-space fixture as a paragraph's second line, a fixture for an answer imitating an outcome or prompt line, and the changes tab unchanged (Muse). A running turn's order is left as built, which differs from revision 1's "progress line directly under the prompt": the draft and its banner stay above the progress line.

**Revision 2, November 29, 2026.** 18,088 bytes, SHA-256 `920093f8…4e650899`. Muse: APPROVE, M1 to M6 satisfied, no new required changes. Codex: BLOCK; C1 to C3 satisfied, C4 not; two new required changes (D1, D2); no objection to the withdrawal of O2. The record is `review/2026-11-29-v6-addendum-4-rev2-review.md`.

| Point | Required | Where answered |
|---|---|---|
| D1, C4 | An incomplete turn shows its outcome line with or without a candidate, as v5 section 5 requires | Section 4: the outcome group moves, and nothing else; section 5 |
| D2 | A blank or all-space answer line is addendum 2's one blank row; the empty and all-space cases belong to the wrapping rule's own tests | Section 2: what it works on; section 5 |

Optional note taken: the lines between a prompt and its result stay where the code draws them, without examples of where that is (Muse).

**Revision 3 terminal votes.** Codex: APPROVE (C4, D1 and D2 satisfied; "New required changes: none."). Muse: APPROVE ("New required changes: none."). Neither objected to S1 to S4, and there are no open points. Operator, November 29, 2026: "Ratify". Voted on the text of revision 3 at 19,501 bytes, SHA-256 `e4ca0f584de6fcbaad29940b925e494677c5a331071252326436b643b0549de9`; this paragraph is the only difference between that text and this one. The record is `review/2026-11-29-v6-addendum-4-rev3-review.md`.
