# v6 addendum 5: telling a table's rows apart

Revision 5, DRAFT, dated November 30, 2026. Author: Fable. Not approved, not hash-bound. Revision 1 (4,762 bytes, SHA-256 `11993eb3eb83c8a2a9f731d1f4b07a007a5431de72098729c28748eae3c2f759`) and revision 2 (13,359 bytes, SHA-256 `35bce25e232b4bda331c0b321abb61de444ea45837ecdc21d03f556f2c982e08`) were each blocked by Codex and by Muse on November 30, 2026, and revision 3 (17,239 bytes, SHA-256 `ff11b4c2cb46cdf97e9625f9b48174ad5e1462e891a576cff874c03e7327e4d8`) was approved by Muse and blocked by Codex, and revision 4 (19,984 bytes, SHA-256 `5e3ca78f818924af07661c5e90b0b403666cfecd86594fcf9eb66e272e7dec53`) was blocked by both; section 7 records the rounds. Code was read at commit `db7cd7c24d7d732011c6449de257ac5d3dd81d4e`. This addendum changes one rule of v6 addendum 2 as ratified (36,365 bytes, SHA-256 `df0502a46d2fc14a57480f62399aace4598a8ec9afedab9158ea7925710be1ef`), named in section 1, and reads it with OQ-13 of `docs/design/open-questions.md`. It stands beside v6 addenda 1, 3 and 4 and changes none of them. It governs only how a Markdown table drawn in rows separates its body rows. It changes no request, no event and nothing in the engine. Peer review of this addendum does not by itself authorize implementation.

## 0. Why

On November 30, 2026 the operator, reading answers that hold tables, found that the rows of a table cannot be told apart. Addendum 2 draws one rule under the header and nothing between body rows. A body row is as tall as its tallest cell, so when a cell wraps, its second line sits directly above the next row's first line with nothing to show where one row ends. The operator asked for a line between rows or for space between them.

## 1. What stands, and the changed rule

Everything in addendum 2 stands except the sentence of "Tables" that reads: "Under the header is one row made of a run of `─` as wide as each column, joined by `─┼─`." Section 2 replaces it. How a table is recognised, how widths are found and narrowed, how cells are wrapped, padded and aligned, the ` │ ` between columns, the dim style, the stacked form and its blank row, and plain mode are all unchanged.

The terms are addendum 2's: the content width, the available width A in which a table is drawn, a body line (of the source) and a row (of what is drawn). A **body row** is the row or rows one body line draws in a table drawn in rows.

A **rule row** is the row that sentence describes: for each column a run of `─` as wide as the column, the runs joined by `─┼─`, in the dim style, with no space after the last run. It is as wide as the table. Inside a container it is preceded by what the container draws before every row, as any row of the table is.

A table is **tall** when it is drawn in rows and at least one of its body rows is more than one line tall after wrapping. The header does not count: a wrapped header is followed by the rule row under it, so where it ends is never in doubt.

Whether a table is tall depends on its column widths, so on A. The same table may be tall at one width and not at another. That is intended: the doubt the rule rows remove exists only where a body cell wraps.

## 2. The rule

A table drawn in rows draws a rule row under the header, as today. A tall table also draws a rule row between every two successive body rows, the one-line rows included: a reader cannot know which rows wrapped, so in a tall table every boundary is in doubt. No rule row is drawn after the last body row, and none above the header. A table that is not tall draws only the rule row under the header, and its rows are exactly those addendum 2 draws.

The rule rows are part of what the table draws. They count in its height, and addendum 2 section 4's bound stands, time proportional to the answer's length plus what is drawn: a tall table of m body lines draws m - 1 more rows, each at most A wide. Whether a table is tall is learned from the wrapping its rows already need, not by wrapping them a second time.

A table drawn stacked is unchanged: it has no rule row, and one blank row separates its groups.

## 3. Scrolling

A view holds its place by an item and a character of it (v6 addendum 1 section 3). As built, an answer's characters for the anchor and the seen mark are counted row by row over its drawn rows: each row contributes the runes of its drawn line after the two-space content prefix, style sequences not counted, and an empty row contributes one. A table's padding, its separators, any container prefix and the rule row under its header count among them. This addendum does not change that count for anything addendum 2 draws.

**A rule row between body rows contributes nothing to the count.** It holds no character of its answer: in the count it begins and ends at the character at which the body row after it begins. So drawing or not drawing these rule rows changes the position of no other row, and an anchor or a seen mark that is not on such a rule row names the same character whether the table is tall or not.

**A boundary.** A position on such a rule row is not a character, because a character of the count does not stay at the same body row when the width changes. It is a boundary: the place directly before one line of the answer's source, the line that is the body line the rule row precedes, named by that line's number among the answer's lines. A source line is the same line at every width and in every mode, whether or not it is then part of a table, so a boundary names the same line however the answer is drawn.

A boundary's **row** in a given layout is the first row drawn from its source line: the first line of that body row in a table drawn in rows, the first row of that body line's group in a table drawn stacked, and the first row of the line as written where the answer is drawn as written (`/raw on`, plain mode) or the line is not then part of a table.

- **Anchor.** When a view's first shown row is a rule row between body rows, its anchor is the item and the boundary before the body line that row precedes. Whenever that anchor is resolved, the first shown row is the rule row drawn directly before the boundary's row when one is drawn there, and otherwise the boundary's row. If the item no longer holds that source line, or the line draws no row, the anchor moves to the start of the item's last row, as addendum 1 moves an anchor past the end of a shorter item. An anchor that names a character resolves as addendum 1 says and never to a rule row between body rows.
- **Seen mark.** A mark is recorded and moved forward only when addendum 1 records it or moves it forward; showing a row does not replace a mark that is further on. When a mark is recorded at, or moved forward to, a rule row between body rows, it is the item and the boundary before the body line that row precedes, noted as past the rule. Such a mark is directly before the boundary's row: after the rule row drawn before it, when one is drawn. Marks are ordered by the rows they name at the current width, and a mark past a rule is further on than a mark at the end of the row before that rule: moving from the one to the other moves the mark forward, and the mark never moves back. If the item no longer holds that source line, or the line draws no row, the mark moves to the item's end, as addendum 1 moves a mark in a shorter item.
- **The count.** The count of new lines is the rows after the mark at the current width, as addendum 1 says. Rule rows between body rows are rows: each one after the mark is counted, and the rule row a mark is noted as past is not.

When the item itself is gone, addendum 1's rules for a removed item apply and the boundary is discarded; a view that reaches the bottom clears its anchor and mark as today.

What this does not do. When the width changes, a table's column widths and padding change, and with them the count of every row inside the table and after it in the same answer. A view anchored there is shown, as today, at the row that holds the anchor's character by the count above, which need not hold the same text. That is so for every table addendum 2 draws, tall or not, and for hidden markup and a stacked table's repeated headers too. This addendum adds nothing to that displacement and does not remove it; section 6 names the question.

## 4. Acceptance

Widths. "At the renderer at A = n" means the fixture is rendered by the renderer the chat tab uses, in an available width of n cells for the answer, as OQ-13 reads addendum 2: the table's rows are n cells wide at most, and the two leading spaces every row of an answer carries are outside A, so a caller that passes a terminal width passes n + 2. "Through the chat tab" means a chat tab in a terminal 80 columns wide and at least 24 rows high, with colour on, where the content width is 78. Unless a line says otherwise it is proved at the renderer at A = 40, asserting the exact rows, styles included.

Fixtures. Every cell is a run of the letter `x` with no markup, so each unit is one cell, and every delimiter cell is `---`, so every column is left-aligned. F is a table of three columns whose header cells and body cells are each `xxxx`, with four body lines, except that the second column's cell in the second body line is 100 letters. F-last is F with the long cell in the fourth body line instead. Q is the same shape with every cell `xxxx` except the second column's cell in the first body line, which is 26 letters.

- F with every cell four units, at the renderer at A = 40 and through the chat tab, draws six rows: the header, one rule row, four body rows. Its rows equal what addendum 2 draws.
- F at the renderer at A = 40: the second column is 26 wide, the long cell is four lines, and the table draws twelve rows: the header, a rule row, and four body rows of one, four, one and one lines with a rule row in each of the three gaps. No rule row follows the last body row.
- F through the chat tab: the second column is 64 wide, the long cell is two lines, and the table draws ten rows, three of them rule rows between body rows.
- F-last at the renderer at A = 40 draws twelve rows, with a rule row in each of the three gaps above the wrapped row and none after it.
- A table whose header cell wraps and whose body rows are each one line is not tall: it draws one rule row, under the header.
- A table of one body line with a wrapped cell draws one rule row, under the header. A table with no body lines draws the header and one rule row.
- A tall table of one column draws each rule row as one run of `─` with no `┼`.
- Each rule row in the lines above is as wide as the table, is dim, has `┼` in the cell where the rows around it have `│`, and has no space after its last run.
- Q at the renderer at A = 40 fits, is not tall and draws six rows. Q inside a block quote at A = 40 is laid out in an available width of 38, its second column is 24 wide, the long cell is two lines, and it draws ten rows, each beginning with the quote's `│ `, the three rule rows between body rows among them.
- A table of twelve columns at the renderer at A = 40 is drawn stacked and draws no rule row.
- Through the TUI: with colour off, under `TERM=dumb`, in a terminal smaller than 80x24, and with `/raw on`, F is drawn as written and no rule row appears.
- Positions, at the renderer's rows as the chat tab numbers them, for an answer holding F followed by a paragraph, through the chat tab: each rule row between body rows begins and ends at the character at which the body row after it begins, and the positions of every other row of the answer equal those of the same rows numbered with the three rule rows left out.
- Scrolling, through the chat tab, with that answer and enough turns after it that no view below is clamped. (a) A view whose first shown row is the rule row between F's second and third body rows keeps that row first while rows arrive below. After the terminal is made 120 columns wide, where F is not tall and that rule row is gone, its first shown row is F's third body row; made 80 again, its first shown row is the rule row before F's third body row. (b) A view whose first shown row is the second line of F's wrapped body row, and one whose first shown row is in the paragraph after F, each resolve after both resizes to the row that holds the anchor's character, the expected row being computed in the test from the fixture's rows at that width with rule rows contributing nothing. (c) Marks. A view is away from the bottom with its stored mark no further on than the end of F's second body row: it left the bottom when the answer's last row was no later than that, and the paragraph and the later turns arrived afterwards. Scrolled down until its last shown row is the second line of F's second body row, its stored mark is the end of that row and its count is every row after it, the rule row among them. Scrolled down one row more, so that its last shown row is the rule row, its mark has moved forward and its count is one less; scrolled back up by three rows, its mark and its count are unchanged. With the mark past the rule, after the terminal is made 120 columns wide the count is the rows from F's third body row on, and made 80 again it is what it was before the resizes. Separately, a view that has shown a later turn and is then scrolled up until its last shown row is that rule row keeps its later mark and its smaller count. (d) A view at the bottom is at the bottom after each resize, and a view whose anchor's character is past the end of its answer after a resize is shown at that answer's last row, as addendum 1 says. (e) Modes. The view of (a), after `/raw on`, has as its first shown row the first row of the source line that is F's third body line, drawn as written; after `/raw off` its first shown row is the rule row before F's third body row. The view of (c) with its mark past the rule has, after `/raw on`, a count of the rows from that same first row on, and after `/raw off` the count it had before.
- Time, checked as addendum 2 section 5 checks it, by doubling: tables of 10,000 and of 20,000 body lines, each line with a cell that wraps at A = 40, render in time proportional to their length.
- Reference outputs. A whole-TUI reference frame of F at 80x24 is added, checked in and compared byte for byte, and so is the renderer's output for F at A = 40. Of the references addendum 2 and OQ-13 name, each whose table has a wrapped body row is regenerated and compared byte for byte, and the pull request names them; every other reference is unchanged byte for byte.
- The transcript tab's rows for an answer holding F are unchanged.

## 5. Left out, and why the rule row

- A blank row in place of the rule row. A wholly blank row breaks the column separators. A blank row that keeps them is exactly what a body line of empty cells draws, so it reads as an empty row of the table. The rule row avoids both, costs the same one row, repeats the form the header's rule already has, and its `─` is visible on a terminal that ignores the dim style. This is the chosen trade, not the only possible one.
- A border around a table.
- Shading alternate rows. It would need a background style for content, which this addendum does not add.
- Any change to the stacked form.

## 6. Left out by name: how a view's place counts drawn characters

Section 3 keeps the new rule rows out of the count and otherwise leaves it as built. Whether the anchor and the seen mark should count only the answer's own text, so that a resize that changes a table's layout keeps the same text first, is not decided here. The author proposes an entry in `docs/design/open-questions.md` for it; that entry is the operator's to approve and is not part of this addendum.

## 7. Disposition of review

**Revision 1** was blocked by both reviewers. C is Codex, M is Muse; R is a required change, N an optional note.

| Item | Asked | Disposition |
|---|---|---|
| C-R1 | Preserve content anchors and the seen mark when rule rows appear or disappear; define an anchor on a rule that disappears; prove resizing | Taken in part in revision 2, further in revision 3 and completed in revision 4: see below. |
| C-R2, M-R1 | State the width each line is proved at, in addendum 2's and OQ-13's terms; A = 40 is not a terminal of 40 | Taken. Section 4, "Widths". |
| C-R2, M-R2 | Prove a tall table through the chat tab and in a named 80x24 frame | Taken. Section 4: F through the chat tab, and a new reference frame of F at 80x24. |
| M-R1 | Except the time, plain-mode and reference lines from "at the renderer" and state their method | Taken. Section 4. |
| M-R2 | A tall table inside a container | Taken. Section 1 and fixture Q. |
| M-R3 | Tall means a body row wraps; a wrapped header alone does not rule the body | Taken. Sections 1 and 4. |
| M-R4, C-N | Do not attribute the shading line to v6's palette | Taken. Section 5. |
| C-N, M-N | Blank row against rule row: present as a trade and give the two blank variants | Taken. Section 5. |
| C-N, M-N | Single column; `/raw on`; the long cell in a row that is not last, and the case where only the last row wraps; the transcript | Taken. Section 4. |
| M-N | "No padding after the last column" is vacuous for a rule row | Taken. Section 1: no space after the last run. |
| M-N | Tallness learned in the wrapping pass already made | Taken. Section 2. |
| C-N | Empty cells; list items; a table crossing between rows and stacked | Not taken as separate lines. Empty cells and the row and stacked boundary are addendum 2's and unchanged; a list item is a container as a quote is, and Q covers the container rule. |
| C-N, M-N | Height cost of a tall table at 80x24 | Recorded in section 8 for the operator. |

**Revision 2** was blocked by both reviewers. Each found its other round 1 changes satisfied, the arithmetic of section 4 correct and the dispositions accurately recorded. Neither blocked on section 8.

| Item | Asked | Disposition |
|---|---|---|
| C-R1 | Drawing or removing the rule rows must not change the identity of an existing anchor or seen mark; a position on a rule row belongs to a body-row boundary and resolves to the start of the following body row when the rule is gone; rule rows after the mark still count; prove both resizes with an anchor in a body cell, on a rule that disappears, and in the paragraph after | Taken in part in revision 3: a rule row between body rows contributes nothing to the count, and section 4 gained the positions line and scrolling (a) to (d). Revision 3 still named a position on a rule row by a character, which a resize moves to another body row; revision 4 completes it, below. |
| C-R2, M-R1 | Describe the count as the code makes it: runes of the drawn line after the content prefix, styles not counted, an empty row one | Taken. Section 3, first paragraph; section 6's heading. |
| C-R3 | Fixtures of one-cell units with stated alignment | Taken. Section 4, "Fixtures". |
| M-R2 | Bind the resize proof to the view whose first shown row is a rule row | Taken, and extended as C-R1 asks. Section 4, scrolling (a) and (c). Muse held that no narrower anchor rule was needed; Codex required one, and it is taken. |

**Revision 3** was approved by Muse, with no required change, and blocked by Codex on two.

| Item | Asked | Disposition |
|---|---|---|
| C-R1 | A position captured on a rule row between body rows names that body-row boundary across reflow, not a retained character: with F, the character at the rule before the third body row at 80 columns lies in the second body row at 120. When the rule is gone the anchor resolves to the start of the following body row, and to its rule when the rule returns; the mark likewise; section 4(a) asserts the third body row at 120 and its rule at 80 | Taken. Section 3, "A boundary", "Anchor" and "Seen mark"; section 4, scrolling (a) and (c). The rule is scoped to positions on the new rule rows; positions that name a character are as built, and section 6 still names that wider question. |
| C-R2 | Showing a rule row must not replace a later mark; a mark moves from before a rule to past it at one character; bind (c) to stored marks and prove no regress on scrolling up | Taken. Section 3, "Seen mark"; section 4, scrolling (c). |

Muse's optional notes asked for no change of text. Its note that the renderer must carry to the chat which rows are rule rows between body rows, since the header's rule has the same text and counts, is true and is left to the implementing task.

**Revision 4** was blocked by both reviewers, each on one change. Both found the fixture arithmetic of scrolling (a) and (c) correct and the ordering of marks sound.

| Item | Asked | Disposition |
|---|---|---|
| C-R1 | Scrolling (c) must establish the stored mark: scrolling down moves a mark only past an earlier one, so the view must start with its mark no later than the end of F's second body row, and the test asserts the stored mark there | Taken. Section 4, scrolling (c). The round 3 C-R2 row above recorded (c) as bound to stored marks; that part was completed only here. |
| M-R1 | A boundary named by table and body-line number is not defined when the answer is drawn as written (`/raw on`, plain mode) and is not stable where a container's recognition depends on width; name it by the source line and define its row in every layout; prove a pass into `/raw on` or plain mode and back | Taken. Section 3, "A boundary" and the anchor and mark rules on its row; section 4, scrolling (e). |

Muse's note that the chat's rows must carry, beside which rows are rule rows between body rows, the source line each row is first drawn from, is true and is left to the implementing task.

## 8. Open points

1. Whether every table drawn in rows should be ruled between body rows, not only a tall one. The reviewers differ. Codex would rule every table: the operator's words do not exclude one-line rows, the boundaries would be the same at every width, and one wrapped cell would not change the look of a whole table. Muse would rule only a tall one: where no body row wraps, lines and rows coincide and nothing is in doubt, and ruling every table nearly doubles the height of the common one-line table. As drafted, only a tall table is ruled. The cost either way: a tall table of m body lines grows by m - 1 rows, so a header and 20 body lines of which one wraps to two lines go from 23 rows to 42. The operator decides.

**Revision 5 terminal votes, and the operator's decision.** Codex: APPROVE ("Required changes" "None."; "Section 8 remains the operator’s decision and is not a ground to block."). Muse: APPROVE ("Required changes: none."; "Section 8 is the operator's and is not a ground of this verdict; settled S1 is satisfied as drafted by a rule row."). Neither offered an optional note that asks for a change of text. On the point of this section the author recommended ruling only a tall table, as drafted, and the operator, November 30, 2026, said: "I'll take your recommendation on everything". The point is closed as drafted: only a tall table is ruled between its body rows. There are no open points. Voted on the text of revision 5 at 22,450 bytes, SHA-256 `732d1b3d2ac14f31534d32794cc14f18b99d861ed92d6b65e269d6d18660a73b`; this paragraph is the only difference between that text and this one. The record is `review/2026-11-30-v6-addendum-5-rev5-review.md`.
