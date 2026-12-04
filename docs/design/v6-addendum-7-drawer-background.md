# v6 addendum 7: a background for the reviews drawer

Revision 7, DRAFT, dated December 4, 2026. Author: Fable. Not approved, not hash-bound. Revision 1 (11,640 bytes, SHA-256 `8b00908c04f9487e5fa3284845ac8c063d041150d1df03b001354a7f699829a6`) was approved by Codex on December 4, 2026 with no required change and three optional notes, all taken. Revision 2 (14,185 bytes, SHA-256 `9f7482ecc0533049876f846a7fe432665928635dd2a82e9b517bd9d1e91b87ed`) was approved by Codex and blocked by syndic the same day. Revision 3 (17,923 bytes, SHA-256 `e061bc00045a994c554b57c240c42bbfc3203fa1388f017e3a7d6f65b5a40d1d`) , revision 4 (22,103 bytes, SHA-256 `95b2834db83791dc0ca1014b5394cd7c4d7d7548bf9217046d4381b24dc51e23`) , revision 5 (24,161 bytes, SHA-256 `0c9e75d94565779c81ba16d977dcca2d7d64a7a75218221c182af49f8181db94`) and revision 6 (26,307 bytes, SHA-256 `9dbdee11f71c97efc0f588fc6abb40d8492ecc39c9128fd28ca34de906716d5e`) were each approved by Codex and blocked by syndic the same day; section 7 records the rounds. It amends v6 addendum 6 (rule C1; section 3, "Elsewhere"; section 6, "Left out") and the operator's style table (`internal/tui/testdata/v6/style.md`), and relies on the v6 delta (section 1, "Layout and style"; section 2, "Reviews drawer"; section 5, item 7, the drawer's animation), on v6 addendum 1 (the drawer's header line and scrolling) and on addendum 6's definitions of the band, of "Precedence" and of where the band applies. Code was read at `1d29b3886cee105b74a22080ffe1d19b0927f7f6`.

## 0. Why

On December 4, 2026 the operator asked that the reviews drawer, when `Ctrl+O` opens it, be drawn on a background colour of its own, so that it is told apart from what surrounds it.

Today it has no background of its own. The drawer's rows are drawn between the banners and the foot, on the terminal's background, in the terminal's own foreground: as built, no row of the drawer carries a style. Above it is the chat, on the same background. What marks the drawer is its header line at the top and, at the bottom, the foot's band or the fallback rule where one is drawn. Addendum 6 painted the header and the foot and left the drawer as it was (its C1). Its O1 gives the reasoning, which was about what belongs to the foot's band: the banners were left off the band because the drawer, unpainted, sits between them and the rest of the foot, and a band interrupted by it would not read as one region. Nothing there weighed a colour of the drawer's own. This addendum gives it one, and leaves the band and the banners as addendum 6 has them.

## 1. What stands, and the changed rules

Everything of the v6 delta and its addenda stands except what is named here. In particular: the drawer's place in the frame, its height, its keys, its header line and every string in it, its scrolling and following, its animation, and safe text; the header, the foot and the band of addendum 6, the fallback rules and the rule between turns.

Three statements of addendum 6 change, and a fourth is given a reading, for the drawer and for nothing else:

- C1. Addendum 6's C1 said that the style table's row for `background`, "terminal default; do not paint it", holds for the active tab's area, the banners and the reviews drawer. It still holds for the active tab's area and the banners. The drawer's rows are painted as section 2 says.
- C2. Addendum 6 section 3, "Elsewhere", said the drawer is unchanged. Its text is; its background is not.
- C3. Addendum 6 section 6 left out "any change to the reviews drawer". This addendum is that change, and it is the whole of it.
- C4. Addendum 6's two acceptance lines about the drawer and `chrome` are read as the paragraph below gives them.

Addendum 6's acceptance lines about the drawer are not changed and stay true: "the banners and the drawer's rows carry no `chrome`", and "No banner row and no drawer row ever carries it". The drawer's colour is a different role with different values. Those two lines are about the band, and are read so here: the `chrome` base of addendum 6 is never applied to a drawer row. They say nothing of a cell that has a background of its own from its own style, of whatever colour; no such cell exists in a drawer row as built, and one that a later change drew would keep its background by "Precedence" in section 2, as it would in a header or foot row.

## 2. The drawer's background

**The rows.** The drawer's rows are the rows the layout gives the drawer (v6 section 1: 7, or 9 above 30 rows) while the drawer is shown. The first is its header line. This addendum adds no row and changes no row's place or text.

**The background.** Where the band applies, every cell of every drawer row that is drawn, from column 0 to the terminal's last column, is on the `drawer` background, subject to "Precedence". Text keeps the foreground it has today. Cells with no text are spaces on that background, so a row shorter than the terminal is padded to its width. The background and the padding are applied to the row as it is drawn, after it has been cut to the terminal's width; they are not part of the drawer's content, so nothing addendum 1 counts, anchors or marks as seen changes. That covers the header line, a row of content, the row that holds only a note such as `loading…` or `no reviews`, and a row of the drawer's allotment that has no content because the content is shorter than the drawer.

**While it slides.** The drawer opens and closes with an animation (v6 section 5, item 7). In each frame of it the animation shows some number of the first rows of the drawer's allotment, from none to all, and the rest of the allotment is empty. The rows it shows are painted, each across the terminal's width, whether or not the drawer has content for them: when the content is shorter than the number shown, the rows past the content are painted empty rows, as they are at rest. A row the animation is not showing is not painted: it is the empty row it is today, on the terminal's background. The number of rows shown is decided frame by frame and governs each frame alone: the painted region is exactly the rows that frame shows. It grows as the drawer opens and shrinks as it closes, but not necessarily at every step, because the animation is a spring and keeps its velocity when it is reversed, so a drawer closed while still opening may show one row more for a frame before it shows fewer. A frame in which the animation shows no row paints nothing. A drawer that is closing has already given up the keyboard, and for as long as the layout still gives it rows the rows its animation shows are still painted; once it is fully closed, which is after any closing animation has finished, the layout gives it no rows and nothing is painted. As built, the number of rows a frame of the animation shows is the one `render` in `internal/tui/reviews.go` computes, `int(animPos*float64(drawerHeight) + 0.5)`; this addendum does not change it. A plain frame shows no slide and paints nothing. With colour off the drawer opens and closes at once (v6 section 6). That is the frame's being plain, not the renderer's profile: a frame that is not plain but whose renderer draws no colour, or 16 colours, still slides, and is not painted. A frame that is plain because the terminal is smaller than 80×24 gives the drawer no rows at all, whatever state its animation is in; as built, a drawer that was closing when the terminal shrank keeps its animation's state, and if the terminal grows again before that has finished, the rest of the closing is drawn, and painted, by the rules above. With a 16-colour profile the animation runs as today, without the background.

**Precedence.** Addendum 6's rule, with `drawer` in the place of `chrome`: the background is a base, and a cell keeps its existing style, and does not take `drawer`, where that style already sets a background or reverse video. A style that sets only a foreground is drawn on `drawer`. As built no drawer row carries any style, so as built every cell of a drawn drawer row takes `drawer`; the rule is stated for what later changes may draw there.

The style table gains one row:

| Role | Dark background | Light background | Used for |
|---|---|---|---|
| drawer | `#232a37` | `#dfe4ec` | the reviews drawer (background) |

Every text colour of the style table that the drawer may use (text, dim, approve, warn, block, accent, override) is at least 4.5:1 against `drawer`, in both columns; with the values above the lowest is `dim`, at 4.7:1 dark and 4.8:1 light. `dimmer`, which the table assigns to turns `not in context` in the chat, is not used in the drawer and is not held to that ratio (it stands at 3.9:1 on the dark value). The style table's own sentence, "Every text colour above is at least 4.5:1 against its background", is read as it has been since `chrome` was added: of each text role against the backgrounds that role is drawn on. A text colour that fails is a defect of this table, to be corrected by the operator, not worked around in code. The ratios are of the table's values. What the terminal's own foreground, which is what the drawer's text is drawn in today, a terminal's palette, or a conversion to 256 colours does to them is not claimed.

`drawer` is not `chrome`, not `selection` and not `code`, in both columns. Against the table's `background` it stands at 1.31:1 dark and 1.23:1 light, where `chrome` stands at 1.17:1 and 1.15:1: the drawer is the more raised of the two. Against `chrome`, which the drawer's last row meets when the foot is directly under it, it stands at 1.12:1 dark and 1.08:1 light.

**Where it applies.** Exactly where addendum 6's band applies: the frame is not drawn plain, and the renderer's colour profile is 256 colours or true colour. In every other case no `drawer` background is painted and the drawer is drawn as it is today. That includes a 16-colour profile, for addendum 6's reason. No rule row is added for the drawer, and when the fallback rules are drawn is still decided by addendum 6's "Height" alone: where they are drawn, the one above the foot is directly below the last row of the drawer's allotment, during the animation too, when some of those rows are not yet shown; and where the active tab has no room for them neither is drawn, with the drawer open as with it closed. The rule between turns in the chat is addendum 6's section 3 and is not touched. The drawer's header line is its top edge, as today.

**Height.** No row is gained or lost anywhere.

## 3. What is not changed

No string. No key. The mouse's regions. The layout and every height. The drawer's content, its wrapping, its header's scroll figure and new-line count, and its following. The chat behind the drawer, the banners above it and the foot below it. The highlighted input line of the turn the drawer shows. The wire, the engine and the journal.

## 4. Acceptance

Each line is tested through the TUI. "Background on" means not plain, with a 256-colour or a true-colour profile.

Every line below that says a row or a cell carries no `drawer`, or no background, is about where this addendum's base is applied: the `drawer` base is not applied there. It is tested on frames in which no cell has a background of that value from a style of its own, and it does not forbid one: a cell whose own style sets a background keeps it, in a drawer row by "Precedence" and anywhere else because this addendum does not touch it. The lines that say a cell carries no `chrome` are read the same way of addendum 6's base (section 1).

Painted:

- With the background on and the drawer open and at rest, showing reviews as built, with no style of a test's own in them, at 80, 100 and 190 columns, and at 24 rows (a seven-row drawer) and 31 rows (a nine-row drawer): every cell of every row of the drawer carries the `drawer` background from column 0 to the last column. With a 256-colour profile the background is the one the renderer converts the table's value to.
- A drawer row holding wide characters and combining marks is padded to exactly the terminal's width in cells.
- That holds for a drawer whose content is longer than its rows, for one whose content is two rows and whose remaining rows are empty, for one showing `loading…`, one showing `no reviews`, one showing `reviews unavailable`, and for a deliberate turn's `proposals` and `critiques` sections.
- With styles removed and trailing spaces ignored, every drawer row holds the text it held before this addendum, at each of those widths, the header's scroll figure and new-line count included.
- A drawer row to which a test adds a cell with a background of its own, and one with reverse video: that cell keeps its style and the cells on either side carry `drawer`.
- A drawer row to which a test adds a cell whose style sets only a foreground: that cell carries `drawer` and still carries that foreground, and the cells after it carry `drawer` and the foreground they had.

Not painted:

- No row that is not a drawer row carries `drawer`: not the last chat row above the drawer, not a banner row, not the foot's first row below it.
- The `chrome` base is applied to no drawer row: in a drawer showing reviews as built, no cell of a drawer row carries `chrome`. Every header and foot row carries `chrome` exactly as addendum 6 has it, with the drawer open and with it closed.
- With the drawer fully closed, which is before it is first opened and after a closing animation has finished, no cell of the frame carries `drawer`.

The animation:

- The cases below are at 24 rows, a seven-row drawer, with the animation's state set by the test, and they count the rows the animation shows, not the lines of text the drawer returns.
- In a frame drawn while the drawer is opening with three of its seven rows shown: those three rows carry `drawer` across the terminal's width, and the other four rows of its allotment are empty and carry no background. The same for a frame drawn while it is closing. In neither does a row above or below the drawer's allotment carry `drawer`.
- A drawer closed while it is opening, in a frame that shows one row more than the frame before: that many rows are painted.
- In a frame in which the animation shows no row: no cell of the frame carries `drawer`, and the drawer's allotment is seven empty rows.
- A drawer whose content is its header and two rows, in a frame in which the animation shows five rows: five rows carry `drawer` across the terminal's width, the fourth and fifth of them empty, and the last two rows of the allotment carry no background.

Where it applies:

- True colour at 80×24, and a 256-colour profile at 80×24: painted, each with the dark values on a dark terminal and the light values on a light one. Colour off and `NO_COLOR`: no style at all in a drawer row.
- A 16-colour profile at 80×24 with the drawer open, a one-row input and no banner, which leaves the active tab room for the fallback rules: no `drawer` background, the drawer's rows as before this addendum, and the fallback rule above the foot directly below the drawer's last row. The same profile and size with two banner rows, an attached line and a six-row input, which is addendum 6's case where neither fallback rule is drawn: no `drawer` background and neither fallback rule, as addendum 6 has it; the rules between turns are drawn in the chat as addendum 6 has them.
- A 16-colour profile with room for the fallback rules, in a frame in which the animation shows three of the drawer's seven rows: the rule above the foot is directly below the seventh row of the allotment, not the third.
- Below 80×24 the layout gives the drawer no rows (v6 section 1) and the frame is plain: shrinking a true-colour terminal from 80×24 to 79×24 with the drawer open, and doing so in a frame in which it is closing, each give a frame with no drawer row and no `drawer` background. What the drawer's own state is after that is as built and is not changed here.
- Resizing a true-colour terminal from 100 to 190 columns and back, with the drawer open and at rest, its animation finished, before and after each resize: at each width every row of the drawer is painted to the last column, and under the drawer's header line, which is fixed, the content rows shown are what addendum 1 section 3 makes them at that width, applied afresh at each resize: the last rows for a drawer that is following at the bottom, and for one scrolled away from it the row its anchor falls in, subject to clamping. This addendum asserts nothing more about them: in particular not that a position clamping changed at one width comes back at the next.

Contrast:

- Each of the style table's text roles text, dim, approve, warn, block, accent and override is at least 4.5:1 against `drawer` in both columns, computed by a test from the table's values. `drawer` differs from `chrome`, `selection` and `code` in both columns.

Frames:

- As built, no generated fixture under `internal/tui/testdata/v6/golden/` shows a drawer in colour: the two that hold drawer rows are drawn by tests that set a renderer profile without colour, though their frame is not plain, so the background does not apply to them and they do not change. A third reserves the drawer's rows without opening it and is plain; it does not change either. The one test is whether a fixture's output changes: a fixture is regenerated if and only if this addendum changes what it holds, and the pull request names each one. Colour elsewhere in a frame, such as a coloured rule in a 16-colour frame, does not make a fixture change.
- The operator's illustrations directly under `internal/tui/testdata/v6/` are not generated. The style table there gains the `drawer` row, and its sentence on contrast is reworded to say what section 2 reads it as, each text role against the backgrounds it is drawn on; the hash of the style table that the tests and the README there pin is updated with it, and the README's list of where an illustration and the design disagree is kept current.

## 5. Left out

A border or a box around the drawer. A rule row above the drawer where colour is not drawn. Colours for the drawer's text: verdict kinds, block states and reviewer names stay in the foreground they have. A setting to choose the colour or to turn the background off. A background for the banners. A background for the conversation list, a question's context or any other panel.

## 6. Settled, and open, for the operator

Settled by the operator, December 4, 2026:

- S1. The open drawer is drawn on a background colour of its own.
- S2. The two `drawer` values are the cool pair of section 2, `#232a37` dark and `#dfe4ec` light: a tint one step further from the terminal's background than `chrome`, in the same family, so the drawer reads as a raised panel over the chat. The operator chose it from three pairs the author showed on mock-ups of a dark and a light terminal; the other two, each told from `chrome` by hue more than by lightness, were a violet (`#27213a`, `#e8e0f3`) and a warm tint (`#2a251c`, `#f0e9d8`).

Open, each the author's reading or choice:

- O1. A 16-colour or plain terminal gets no new mark for the drawer. The request was for a colour; the header line and, where the existing layout draws the fallback rules, the rule under the drawer are what there is.
- O2. During the animation only the rows being drawn are painted. The other reading, painting the drawer's whole allotment from the first frame, would show a filled block with text sliding into it.
- O3. Rows of the drawer are padded to the terminal's width, as the band's rows are. Text selected and copied from a drawer row with the terminal's own selection may then carry trailing spaces, which addendum 6's S2 counted against alternating backgrounds for turns. The author holds that it weighs less here: the drawer is seven or nine rows that are shown on request, not every row of the chat.
- O4. The drawer's text is drawn in the terminal's own foreground today, not in the table's `text` colour, so on a terminal whose foreground is far from the table's value the contrast is the terminal's. Setting the drawer's text to the table's roles is a separate change (section 5).

## 7. Record of review

**Revision 1, December 4, 2026.** 11,640 bytes, SHA-256 `8b00908c…699829a6`. Approved by Codex against `1d29b38`, with no required change. Codex confirmed against the code that the drawer's rows are unstyled, its place, its heights, the animation's clipping and the minimum size at which it opens; that the three named amendments cover what changes in addendum 6 and that addendum 6's quoted acceptance lines stay valid; and recomputed the contrast figures. It found O1 to O4 acceptable. Its three optional notes, each taken:

1. Section 2 keeps foregrounds and draws foreground-only styles on `drawer`, and no acceptance line tested either. Section 4, "Painted", gains a line with a foreground-only cell.
2. The animation's edge cases: a frame showing no row, and content shorter than the rows the animation shows. Section 2, "While it slides", now says which rows are painted in terms of the rows the animation shows, not of the content, and section 4 gains both cases.
3. Section 0 misstated addendum 6's O1, which explains why the banners are off the foot's band and does not argue against a painted drawer. Section 0 now gives it as it is.

**Revision 2, December 4, 2026.** 14,185 bytes, SHA-256 `9f7482ec…e91b87ed`. Approved by Codex against `1d29b38`, with no required change and no note; it confirmed the animation rule against `render` and the frame's composition. Blocked by syndic, which confirmed every contrast figure. Syndic's two required changes, each taken:

1. A drawer that is closing is no longer open but is still shown and still has its rows, so "with the drawer closed, nothing is painted" could be read to forbid the painted closing frames. Section 2, "While it slides", and section 4, "Not painted", now say fully closed, after any closing animation has finished.
2. The acceptance line for a 16-colour terminal expected the fallback rule under the drawer at 80×24 without a fixture that has room for it. Section 2, "Where it applies", section 4 and O1 now make the rule conditional on addendum 6's "Height", and section 4 gives one fixture with room and one without.

Optional notes taken: the animation's row count named as built, and the plain and 16-colour cases of the animation (section 2); section 0 limited to what is missing, a background; the style table's general contrast sentence scoped, with the `dimmer` figure (section 2); the fixtures line corrected, since no generated fixture shows a drawer in colour, and the pinned hash of the style table named (section 4); a 256-colour case and both columns of the table, and the resize case stated on the first content row (section 4). Not taken: none. Syndic could not verify revision 1's bytes, hash or approval from its workspace; they are on file with the reviews.

**Revision 3, December 4, 2026.** 17,923 bytes, SHA-256 `e061bc00…b5a40d1d`. Approved by Codex against `1d29b38`, with no required change and no note; it checked both 16-colour fixtures against the layout. Blocked by syndic. Syndic's turn ended incomplete: its author's review was approved by one of its two reviewers, and the other's approval named the wrong hash and was rejected by the engine. The review is filed as it was frozen, with that noted, and is answered as a review. It held its two earlier required changes resolved. Its four new required changes, each taken:

1. The animation is a spring that keeps its velocity when reversed, so the painted region does not shrink at every step of a closing. Section 2, "While it slides", now says the count governs each frame alone, and section 4 has the case.
2. Below 80×24 an open drawer is closed at once but one already closing can still be in its animation; "there is no case" was wrong. Section 4 now states the outcome, no drawer row and no paint, and leaves the drawer's state as built.
3. "No rule row" in the crowded 16-colour case would have denied the rules between turns. Sections 2 and 4 now say fallback rules, and that the lower one follows the last row of the drawer's allotment during the animation, with a case.
4. The two generated fixtures that hold drawer rows are drawn without colour by their tests' renderer profile, not by a plain frame. Section 4, "Frames", says so.

Optional notes taken: the at-rest case names an unstyled drawer, and the 256-colour background is the converted one; the animation cases are scoped to a seven-row drawer and count shown rows, not returned lines, and check the rows next to the drawer; wide characters and combining marks; the contrast sentence reworded in the style table itself. Not taken: citing a record of addendum 6's approval, since the repository's copy is the ratified text as published; resize during a slide and the exact anchoring cases, which are addendum 1's own and are left to the task.

**Revision 4, December 4, 2026.** 22,103 bytes, SHA-256 `95b2834d…4dc51e23`. Approved by Codex against `1d29b38`, with no required change and no note; it evaluated the spring and confirmed that a seven-row drawer can show one row more just after a closing begins. Blocked by syndic, in a turn its reviewers approved, which held five of its six earlier required changes resolved and the sixth resolved in section 4 but not in section 2. Its one required change, taken:

1. Section 2 said the animation does not run in a plain frame, while section 4 leaves the state of a drawer that was closing when the terminal shrank below 80×24 as built, where its animation can go on unseen and be drawn again if the terminal grows. Section 2, "While it slides", now says a plain frame shows no slide, tells colour off from a frame that is plain by size, and ties "still painted" to the layout still giving the drawer rows.

Optional note taken: the third generated fixture, which reserves the drawer's rows without opening it, and the rule that only a fixture whose output changes is regenerated (section 4). Not taken, as matters for the task: how the implementation obtains the animation's row count; a frame-level case with a turn boundary scrolled into view; checks of the converted 256-colour values and of terminals' default foregrounds, which section 2 does not claim.

**Revision 5, December 4, 2026.** 24,161 bytes, SHA-256 `0c9e75d9…8181db94`. Approved by Codex against `1d29b38`, with no required change and no note. Blocked by syndic, in a turn its reviewers approved, which held its required change of revision 4 resolved and checked the other rules against the code. Its one required change, taken:

1. "Precedence" keeps a cell's own background, while the acceptance lines, addendum 6's and this addendum's, said no drawer row carries `chrome`: a cell styled with a `chrome` background of its own would be kept by one and forbidden by the other. No such cell exists as built. Section 1 now reads addendum 6's two lines as being about the band, whose base is never applied to a drawer row, and section 4's line says the same and tests it on a drawer as built.

Optional notes taken: changed output as the one test for regenerating a fixture (section 4); the background and padding applied after the row is cut to width and outside the drawer's content, so addendum 1's counts do not move (section 2); "the table assigns" for `dimmer`, which the chat as built draws faint (section 2). Not taken: how the implementation shares the band's painting code, which is the task's.

**Revision 6, December 4, 2026.** 26,307 bytes, SHA-256 `9dbdee11…06716d5e`. Approved by Codex against `1d29b38`, with no required change and no note; it held the reading of addendum 6's two lines fair. Blocked by syndic, in a turn its reviewers approved, which held its required change of revision 5 resolved. Its two required changes, each taken:

1. The resize case said "with the drawer open", which is true from the moment it is opened, before its animation has shown a row, and it asked for an anchored row to be kept across a resize and back. Section 4 now requires the drawer open and at rest, and asserts only what addendum 1 section 3 gives at each width, applied afresh.
2. The lines saying a row or cell carries no `drawer` could be read as forbidding a background of that value from a cell's own style, as revision 5's lines about `chrome` could. Section 4 now opens with one rule for all of them: they are about where the base is applied.

Optional notes taken: the reading of addendum 6's lines listed as C4 (section 1); colour off told from a renderer profile without colour, which slides and is not painted (section 2). Not taken, as matters for the task: how the row count reaches the painting code and how a row's background is ended; a visible turn boundary in the crowded frame's test; further resize and colour-conversion cases. On provenance: the copy of addendum 6 in the repository is the text the reviewers approved and the operator ratified, published as voted with its draft header, as this project publishes its design texts; the record of that is with the reviews, outside the repository.
