# v6 addendum 6: the frame's chrome, and a rule between turns

Revision 3, DRAFT, dated December 2, 2026. Author: Fable. Not approved, not hash-bound. Revision 1 (11,268 bytes, SHA-256 `ca31549d91e98569f2fc0ef3ed700d3ba20fb27416c04286f18ec02e2e873afd`) and revision 2 (18,346 bytes, SHA-256 `0d25ac07e3e99504b7b590bc1e841ebbfb8be0da4eb68af7bbcc5f9e1dce04a2`) were each blocked by Codex on December 2, 2026; section 8 records the rounds. Muse did not review: its quota was exhausted. It amends the v6 delta (section 1, "Layout and style"; section 6, "Plain terminal"), v6 addendum 4 (section 4, "The blank row" and "Following"), and the operator's style table (`internal/tui/testdata/v6/style.md`), and relies on v6 addendum 1 (following and anchoring) and v5 section 5 (the layout). Code was read at `e9289a6b3b7642377271afcb332bc12827218a25`.

## 0. Why

On December 2, 2026 the operator asked for two things. The top header and the bottom of the screen should stand out from the rest of the TUI. And each turn should be more clearly set off from the next; alternating background colours were suggested.

Today nothing on the screen is drawn as structure. In the ordinary chat view the header is two rows of plain text, the bottom is the banners, the input and the status line with nothing above them, and turns are separated by one blank row. The style table says of the terminal's background: "do not paint it".

The operator settled both, on the author's proposals (section 7): a tinted band for the header and the bottom, with rule lines where a band cannot be drawn; and a rule between turns, not alternating backgrounds.

## 1. What stands, and the changed rules

Everything of the v6 delta and its addenda stands except what is named here. In particular: the order of the layout (tab bar, active tab, banners, input, status line last); every string of the tab bar, the status line and the banners, and addendum 1's rule for fitting the status line; safe text; the two leading spaces of every content row; the marks of chat lines; addendum 4's wrapping and its styling of the prompt.

Three rules change:

- C1. The style table's row for `background`, "terminal default; do not paint it", holds for the active tab's area, the banners and the reviews drawer. The header and foot rows of section 2 are painted, except where a cell already has a background or reverse video of its own (section 2, "Precedence").
- C2. v6 addendum 4 section 4, "The blank row": "One blank row is drawn before every turn's prompt, the first turn's included, and nowhere else." The row before every turn's prompt except the first turn's becomes the rule row of section 3. The first turn's stays blank.
- C3. v6 section 6, "Plain terminal": its list of what differs with colour off gains the two rule rows of section 2 and the form of section 3's rule row.

## 2. The chrome

**The rows of the screen.** As built and as v5 section 5 and v6 order them, a frame is, top to bottom: the tab bar; the active tab's rows; the banners; the reviews drawer when open; the command list or the file list when open; the attached line when there are attachments; the short help line when shown; the input region; the status line. The input region is the input with its refusal row, or the form shown in its place (the apply form and the reason form of v6 section 3). This addendum adds no row to that list except the two fallback rules below, and changes no row's place.

**The header** is the tab bar, and one more row in exactly one case: on the chat tab, when the tab shows the chat itself, the tab's first row, which names the open conversation. When the conversation list, a question's context or any other panel takes the place of the tab's rows, and on every other tab, the header is the tab bar alone. A tab's first row is never treated as a heading merely because it is under the tab bar, and no tab gains a row.

**The foot** is, by role and whichever of them are present: the command or file list, the attached line, the short help line, the input region, and the status line. They are adjacent and last, so the foot is always the bottom rows of the frame. The banners and the reviews drawer are not part of the foot, whatever else is shown, and neither is the progress line of a running turn, which is a row of the chat. A panel that takes the place of the active tab's rows, the apply form's diff among them, is in the active tab's area and not in the foot; only what is drawn in the input region's place is. A question changes the input's prompt and the input stays the input. The plain single-line prompts of v6 section 6 are the input region.

**The band.** Where the band applies (below), every cell of every header row and every foot row, from column 0 to the terminal's last column, is drawn on the `chrome` background, subject to "Precedence". Text keeps the foreground it has today. Cells with no text are spaces on that background, so a row shorter than the terminal is padded to its width. Every row of a multi-line input is a foot row.

**Precedence.** The band is a base. A cell keeps its existing style, and does not take `chrome`, where that style already sets a background or reverse video. As built, that is the cursor's cell, in the input and in a form. The style table also prescribes reverse video for the active tab's name; where that is drawn, it is kept. A style that has no background of its own takes `chrome`, whatever it marks: as built, the bracketed active tab, a list's selection marker and a form's selected option are of that kind. Every other cell of those rows takes `chrome`. A style that sets only a foreground, such as a banner colour, the meter, a key hint or dim text, is drawn on `chrome`. No earlier rule about any of those styles changes.

The style table gains one row:

| Role | Dark background | Light background | Used for |
|---|---|---|---|
| chrome | `#1c212b` | `#e9ecf1` | the header and the foot (background) |

Every text colour used in a header or foot row (text, dim, warn, block, accent, approve, override) is at least 4.5:1 against `chrome`, in both columns; with the values above the lowest is `dim`, at 5.2:1 dark and 5.2:1 light. The `rule` colour, which draws the empty cells of the status line's meter, is not text and is not held to that ratio, as it is not against the terminal's background today. A text colour that fails is a defect of this table, to be corrected by the operator, not worked around in code. The ratios are of the table's values; what a terminal's own palette or a conversion to 256 colours does to them is not claimed.

That guarantee covers the style table's roles and nothing else. The apply form and the reason form are drawn by a form library with its own default theme, whose colours are not in the style table and are kept as they are. Against `chrome` three of them fall below 4.5:1: the selected option (`#02BA84`, 2.1:1 on the light value), the prompt and selection marker (`#F780E2`, 1.9:1 on the light value) and the title (`#7571F9`, 4.2:1 on the dark value). They are little better against the terminal's own background today. Bringing the forms onto the style table is a separate change and is left out (section 6).

**Where the band applies.** When the frame is not drawn plain, and the renderer's colour profile is 256 colours or true colour. "Plain" is the TUI's existing rule, whole: colour off, `NO_COLOR`, `TERM=dumb`, and a terminal smaller than 80×24. The profile is the one the Lip Gloss renderer in use reports (`ColorProfile`), after the existing overrides that turn colour off. In every other case no `chrome` background is painted and the fallback rules are drawn instead. That includes a 16-colour profile: a tint there is not reliably distinct from the terminal's background and selection colours, so this addendum chooses rules for it.

**The fallback rules.** Two rule rows: one directly under the last header row, and one directly above the first foot row, so below the banners and the drawer when they are shown. A rule row is the character `─` (U+2500) repeated across the terminal's width; under `TERM=dumb` it is `-`. When the frame is plain it has no style; otherwise, which here means a 16-colour profile, it is drawn in the `rule` colour. The rule rows are the TUI's own, not content, and are not part of any tab's scrolling area.

**Height.** The band costs no rows. The two fallback rules cost two, taken from the active tab's rows, and they are drawn or omitted together. The layout is first computed exactly as today, with every existing shrinking of the input, the banners, the lists and the drawer applied. If the active tab's allocation, counting the chat's conversation row as the tab's as today, would then still be at least five rows after two are taken, both rules are drawn; otherwise neither is. Five is the minimum v5 section 5 and v6 section 1 keep for the active tab at 80×24 or larger, and the same test is used below that size. The message shown below 40×10 is unchanged and draws neither rule.

## 3. The rule between turns

**The rule row.** On the chat tab, the row before every turn's prompt except the first turn's is a rule row: `─` (U+2500) from column 0 across the terminal's width, in the `rule` colour; when the frame is plain, by the TUI's existing rule, it has no style, and under `TERM=dumb` it is `-`. "The first turn" is the first turn in the chat's ordered scope, not the first turn on screen. Its prompt is still preceded by one blank row, since the header directly above it already sets it off.

**It is the same row.** The rule row takes the place of addendum 4's blank row and inherits everything said of it: it is an item of one row belonging to the turn it precedes, and it is that turn's first row wherever addendum 1 counts or anchors rows and wherever earlier turns are counted. No count, anchor or seen mark changes, and the number of characters the row draws is not part of its position: it is one item of one row at every width.

**Not content.** A rule row begins in column 0. Content cannot reach column 0 or 1 (v6 section 1), so no answer can draw a row that reads as a turn's boundary: a Markdown thematic break or a line of `─` in an answer begins in column 2 and is at most the content width.

**Unaffected by a turn's state.** The rule is drawn the same before a turn marked `not in context`, before the selected turn and before a running turn. The selection's background does not extend over it.

**Elsewhere.** The transcript tab, the changes tab, the participants tab and the drawer are unchanged.

## 4. What is not changed

No string. No key. No row is added to the chat with the band on. The wire, the engine and the journal. Markdown rendering, code and diff backgrounds, and the selection highlight inside the active tab.

## 5. Acceptance

Each line is tested through the TUI. "Band on" means not plain, with a 256-colour or a true-colour profile.

Regions:

- On the chat tab showing the chat, the header is the tab bar and the conversation row. With the conversation list open, with a question's context shown and with a panel open, and on the transcript, participants and changes tabs, it is the tab bar alone, and no tab has a row it did not have.
- The foot is the same rows with banners and without: an open command list, an open file list, the attached line and the short help line are foot rows in both cases; the banners are not, in both.
- With the drawer open and two banners shown, the banners and the drawer's rows carry no `chrome` and the rows below them do.
- The apply form and the reason form, in colour and plain, are foot rows; the apply form's diff panel is not, and keeps addendum 3's backgrounds.

Band:

- With the band on, at 80, 100 and 190 columns, every cell of every header and foot row carries the `chrome` background from column 0 to the last column, except a cell whose existing style sets a background or reverse video: the cursor's cell in the input and in a form. A cell whose style sets only a foreground, a form's selected option and a list's selection marker among them, carries `chrome`.
- No row of the active tab other than the chat's conversation row carries `chrome`. No banner row and no drawer row ever carries it. The progress line of a running turn does not.
- With styles removed and trailing spaces ignored, every header and foot row holds the text it held before this addendum, at each of those widths, and the status line still fits by addendum 1's rule.
- A three-row input has the background on all three rows.
- Each of the style table's text roles the header and foot use (text, dim, warn, block, accent, approve, override) is at least 4.5:1 against `chrome` in both columns, computed by a test from the table's values. The test covers those pairs only; the form library's own colours are outside it.
- With the band on, the active tab has the number of rows it had.

Where it applies:

- True colour at 80×24: band. True colour at 79×24 and at 80×23: no `chrome`, and every rule, the turn rules included, has no style. A 16-colour profile at 80×24: no `chrome`, the fallback rules and the turn rules in the `rule` colour, and the backgrounds existing rules draw (code, diffs, the selection) still drawn. Colour off and `NO_COLOR`: no style at all. `TERM=dumb`: `-` for every rule and no escape sequence in the frame.
- Resizing a true-colour terminal from 80×24 to 79×24 and back changes between the band and the plain frame and back. With the chat following at the bottom, the last row shown is the chat's last row before, between and after. With the view anchored on a turn's first row, that same logical row is the first shown before, between and after, as addendum 1 has it, the layout and the wrapping being recomputed at each size. Separately: where the fallback rules are drawn, the active tab's allocation is exactly two rows less than the layout gives without them.
- Below 40×10 the existing message is shown and no rule.

Fallback and height:

- Where the fallback applies and the active tab would keep at least five rows: one rule row directly under the last header row and one directly above the first foot row, below any banners and drawer; the active tab has two rows fewer; the status line is the last row.
- At 80×24 with a seven-row drawer, two banner rows, an attached line and a six-row input, the active tab has five rows before the rules: neither rule is drawn, and the header, the foot and the tab's allocation are what they were before this addendum. The turn rules of section 3 are still drawn in the chat.
- One row more for the tab than that case draws neither; two rows more draws both.

Turn rule:

- A conversation of three turns: one blank row before the first prompt; one rule row before the second and before the third; none between a prompt and its outcome or between an outcome and its answer. Scrolled so that the second turn is the first on screen, its row is still a rule.
- The rule row begins in column 0 and spans the terminal's width at 80 and at 190 columns, in the `rule` colour with the band on; plain, it has no style; under `TERM=dumb` it is `-`.
- An answer holding a Markdown thematic break, one holding a line of forty `─`, a fenced code block whose lines are `─` characters, at a width where addendum 2 removes the block's own indentation, and a tall one-column table: every row they draw begins at column 2 or later, and none is a turn's first row.
- With the chat at the bottom, an answer arriving keeps the last row shown. After `PgUp`, the first shown row does not change when a turn is added, and `↓ <n> new lines` counts the new turn's rule row, as it counted the blank row.
- With the view anchored on the first turn's blank row, and with it anchored on a later turn's rule row, resizing from 80 to 100 columns and back, and changing the terminal's height by three rows and back, keeps the same row first. A seen mark on each gives the same new-line count before and after.
- A turn marked `not in context` and the selected turn each have the rule drawn in the `rule` colour with no selection background.

Frames:

- The generated fixtures under `internal/tui/testdata/v6/golden/` are regenerated, and the pull request names each one. A plain fixture of a fixed height may lose two rows of the tab to the fallback rules and show a different scroll figure; that is expected and is listed.
- The operator's illustrations directly under `internal/tui/testdata/v6/` are not generated. The style table there gains the `chrome` row; the illustrated frames are updated by hand to show the rule between turns, and the README's list of where an illustration and the design disagree is kept current.

## 6. Left out

Alternating background colours for turns: considered and declined by the operator (section 7). Borders and boxes around regions. Bringing the form library's colours onto the style table. A setting to choose colours or to turn the band off. A label, a turn number or a time on the rule between turns. Any change to the reviews drawer.

## 7. Settled, and open, for the operator

Settled by the operator, December 2, 2026:

- S1. The header and the bottom of the screen are set off by a tinted band, with rule lines where a band cannot be drawn.
- S2. Turns are separated by a rule, not by alternating backgrounds. The author's reasons against alternating backgrounds, which the operator accepted: they collide with the backgrounds already used for code, diffs and the selected turn; text copied from the terminal picks up padding; they vanish with colour off, and v6 lets no meaning rest on colour alone; and a tint chosen for a dark or a light terminal can clash with a themed or transparent one.

Open, each the author's reading or choice:

- O1. "The bottom" is read as the lists, the attached line, the help line, the input region and the status line. Revision 1 also put the banners on the band; revision 2 leaves them and the reviews drawer on the terminal's background, because the drawer sits between the banners and the rest, and a band broken by it would not read as one region. Codex would ratify the grouping once it was defined completely.
- O2. The first turn keeps its blank row and has no rule, because the header is directly above it. Codex would ratify.
- O3. The two `chrome` values. Codex recomputed the ratios and would ratify.
- O4. A 16-colour terminal gets the fallback rules, not a band. Codex would ratify.
- O5. The fallback rules cost two rows of the active tab, and are omitted when the tab would be left fewer than five. Codex would not ratify revision 1's threshold of three, and finds the revised rule acceptable.
- O6. The apply and reason forms keep their library's colours, three of which are hard to read on the band, as they already are on a light terminal today. Fixing that means giving the forms the style table's colours, which is not in this addendum.

## 8. Record of review

**Revision 1, December 2, 2026.** 11,268 bytes, SHA-256 `ca31549d…2e873afd`. Blocked by Codex against `e9289a6`, with no objection to S1 or S2. Muse did not review. Codex's five required changes and where each is met:

| | Required change | Where it is met |
|---|---|---|
| R1 | Regions defined by layout role, with every optional row; panels apart from the input's place; which rows are headings | Section 2, "The rows of the screen", "The header", "The foot" |
| R2 | The whole plain-mode rule, sizes below 80×24 included; name the source of the colour profile | Section 2, "Where the band applies" and "The fallback rules"; section 3, the rule row |
| R3 | Keep the ratified minimum of five rows; when the omission is decided | Section 2, "Height" |
| R4 | Precedence between the band and styles that already set a background or reverse video; the apply form's diff | Section 2, "Precedence" and "The foot"; C1 |
| R5 | Contradictory acceptance lines removed; the missing boundaries covered | Section 5 |

Optional notes taken: "the first turn in the chat's ordered scope" (section 3); the 16-colour rule stated as a choice for reliability (section 2); section 0 limited to the ordinary chat view; the contrast claim limited to the table's values.

**Revision 2, December 2, 2026.** 18,346 bytes, SHA-256 `0d25ac07…1dce04a2`. Blocked by Codex against `e9289a6`. Codex held R1, R2 and R3 satisfied, R4 satisfied as a rule, and R5 not; it would ratify the foot without the banners, and confirmed the worked height case against the layout code. Its three required changes, each taken:

1. An acceptance line forbade `chrome` in every row of the active tab, which contradicts the chat's conversation row being a header row. Section 5 now excepts it.
2. The contrast guarantee was stated for all text in the foot, and the forms' own colours fail it. Section 2 now limits the guarantee to the style table's roles, gives the three failing figures, and says the forms are left as they are (O6). "Precedence" and the acceptance line now keep a style only where it has a background or reverse video, so a form's selected option, which has neither, takes `chrome`.
3. The resize line asserted an unchanged first row across a change of wrapping and mode. Section 5 now tests a following view and an anchored view by addendum 1's rules, and the two-row deduction separately.

Optional note taken: "Precedence" tells what the style table prescribes from what is built.
