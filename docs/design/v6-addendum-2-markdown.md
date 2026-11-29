# v6 addendum 2: Markdown in rendered answers

Revision 4, DRAFT, dated November 29, 2026. Author: Fable. Not approved, not hash-bound. Revision 3 (34,917 bytes, SHA-256 `3fb5b035cca4b75854042478b0f3b4381cd31d538fef4eede898b0202d8bab5f`) and revisions 2 and 1 were each blocked by Codex and by Muse on November 29, 2026; section 8 records the rounds. This addendum extends the v6 delta as ratified (35,593 bytes, SHA-256 `1cd2b40adfe726b58d91e837215599c7245d6d09976b5d1fbe7aa3ca56cb1dd7`) and stands beside v6 addendum 1 (15,912 bytes, SHA-256 `e7354769505b2ed7cd2d5c1f2281f63f25512a8e9951867c6c222e1f6f8e5250`), which it does not change. It governs only what the chat tab's Markdown rendering recognises and how it draws it. It replaces one clause of v6 section 1, named in section 1 below; every other earlier requirement stands. Peer review of this addendum does not by itself authorize implementation.

## 0. Why

v6 section 1, "Rendered answers", lists what is rendered: inline code, lists, emphasis, and fenced code blocks with a language label. The renderer as built adds headings, inline links and backslash escapes, and nothing else. Models write more than that. On November 29, 2026 the operator asked a model which tools it had and was shown a table as rows of pipes and dashes. A review of the renderer against what models commonly write found the gaps this addendum closes. The operator chose the set on November 29, 2026: what section 7 lists is left out by that decision, and the rest is in.

## 1. What stands, the changed clause, and the terms

These rules of v6 are unchanged and apply to everything below.

- Rendering works on the answer's safe text. A byte the TUI will not write to the terminal has already been replaced by its visible form, and a tab by spaces to the next multiple of four columns, before Markdown is looked for. A visible replacement is one unit that is never part of markup and never split. "Space" below means a space of the safe text, and "indented by n" means the line, or the part of it under consideration, begins with exactly n spaces before another character.
- The only escape sequences written are the TUI's own styles. No hyperlink escape sequence is emitted.
- `/raw on` shows the safe text with no Markdown rendering. The transcript tab is always unformatted safe text. With `TERM=dumb`, and whenever colour is off, Markdown is off (v6 section 6).
- Every displayed content row begins with two spaces.

**The changed clause.** In v6 section 1, "Rendered answers", the parenthesis "(inline code, lists, emphasis, fenced code blocks with a language label)" is replaced by "(as v6 addendum 2 defines)". The rest of that paragraph stands.

**Units and widths.** A unit is one character of the safe text or one visible replacement. Widths are counted in terminal cells as v6 addendum 1 section 1, "Measure", counts them. No unit is wider than six cells. The characters this addendum draws itself, `•`, `☐`, `☑`, `│`, `─` and `┼`, each count as one cell.

**Content width.** The content width is the terminal's width, or 8 if the terminal is narrower than 8, less the two leading spaces. It is therefore at least six, and one unit always fits. No row is wider than the terminal, except at a terminal narrower than 8 cells, where rows are laid out for 8 as answers are today.

**Available width.** Every block is drawn in an available width. For the answer it is the content width. A container (section 2) gives its content its own available width less what the container draws to the left of that content. A container whose content would have an available width under six is not a container: its lines are text of the enclosing block, by the rules that then apply to them.

**The wrap rule.** Wherever text is wrapped to a width, its units are placed left to right, and a unit that does not fit in what remains of the row starts a new row. Nothing is removed and no unit is split. This is how answers are wrapped today. There is no breaking at spaces.

**Nothing is hidden.** Every unit of the safe text is drawn, except the markup this paragraph lists, and only where the named construct is recognised:

- up to three spaces before a heading's `#` run, the `#` run, the spaces at both ends of the heading's text, and its closing `#` run; the spaces at both ends of a setext heading's text, and its underline line;
- the delimiters of emphasis and of code spans, and the one space a code span removes from each end of its text (section 3, rule 1);
- the marker of a bullet item, replaced by `•`; the marker and the `[ ]`, `[x]` or `[X]` of a task item, replaced by `☐` or `☑`; the spaces between a marker and the item's text beyond one;
- the spaces before the `>` of a block quote line, the `>` and one space after it, replaced by `│ `;
- the leading spaces of a continuation line of a list item, up to the item's text column, and the leading spaces a code block removes;
- the two fence lines of a fenced code block, except the info string, which is drawn whole;
- a thematic break line, replaced by a rule;
- a table's delimiter line, the leading spaces of its lines, the pipes that separate or border its cells, and the spaces at the ends of its cells;
- the brackets and parentheses of an inline link; the brackets and the label of a reference link, whose destination is drawn in its place; the angle brackets of an autolink;
- the backslash of an escape.

Strikethrough tildes, math delimiters, link titles and reference definitions are drawn. Text that is not recognised as a construct of this addendum is drawn as written. Layout adds spaces and the characters named under "Units and widths"; it removes nothing else. Every recognised block draws at least one row, except the lines just listed as removed whole; a heading with no text is one blank row.

**Not CommonMark.** This addendum names what is recognised. Where it says nothing, the text is drawn as written; the CommonMark and GitHub Flavored Markdown specifications are the source of the constructs and are not incorporated. The differences that matter are stated where they arise.

## 2. Blocks

Rendering has two passes. The first divides the answer's lines into blocks, by this section, and collects reference definitions. The second draws each block, rendering inline text by section 3.

**Containers and content.** The answer is a content: a sequence of lines. A block quote and a list item are containers: each holds a content of its own, made from its lines with the container's marker or indentation removed, and that content is divided into blocks by this same section. Containers nest. A container that would be the ninth level of nesting, counting quotes and list items together, is not a container, and its lines are text of the eighth.

**Order.** Within one content, lines are taken from the top. An open block claims a line before any new block is looked for: a fenced code block or display math block until it closes, a block quote while lines begin with `>`, a list item while lines continue it, an indented code block and a table while their lines continue, a paragraph until something ends it. A line no open block claims starts a new block: the first of the following, in this order, whose start it matches.

1. **Fenced code.** A line indented by at most three whose next characters are three or more backticks, or three or more tildes. The rest of the line, with spaces at both ends removed, is the info string. The block runs to the next line of the content, indented by at most three, that is a run of the same character at least as long with nothing after it but spaces, or to the end of the content. The info string, when not empty, is drawn above the code as `[` info string `]`. Each line of the block is drawn in the code style, with as many leading spaces removed as the opening fence was indented by, where it has them, and with no Markdown looked for inside. In an available width A of eight or more, every row of the code, wrapped rows included, begins with two spaces and the code is wrapped to A less two by the wrap rule. In an available width of six or seven the two spaces are not drawn and the code is wrapped to A. The info string line is wrapped to A.

2. **Display math.** A line that is `$$` alone, or `\[` alone, apart from spaces at its ends. The block runs to the next line of the content that is `$$` alone or `\]` alone respectively, or to the end of the content. Every line of it, the delimiter lines included, is drawn as written, with no Markdown looked for inside.

3. **Block quote.** A line indented by at most three whose next character is `>`. The quote's lines are that line and each directly following line of the same form; a line without `>` ends it, so lazy continuation is not recognised. Its content is those lines with the indentation, the `>` and one following space, when there is one, removed. Every row the content draws is preceded by `│ ` in the dim style, and the content's available width is two less.

4. **Thematic break.** A line indented by at most three that holds three or more of one character among `-`, `*` and `_`, with any spaces between and after them and nothing else. It is drawn as one row of `─` filling the available width, in the dim style.

5. **Heading.** A line indented by at most three whose next characters are one to six `#` followed by a space or the end of the line. Its text is the rest, with spaces at both ends removed and then a closing run of `#` that is preceded by a space, and the spaces before it, removed. A level 1 heading is bold and underlined, level 2 is bold, and levels 3 to 6 are bold and italic. A heading adds no rows before or after itself.

6. **List item.** A line indented by n whose next characters are a marker and then a space or the end of the line. A bullet marker is `-`, `*` or `+`. An ordered marker is one to nine digits followed by `.` or `)`; any number may start a list and may end a paragraph, which differs from CommonMark. The item's text column is n plus the marker's length plus the number of spaces after it when that is one to four, and n plus the marker's length plus one when it is none or more than four.

   - The item's lines are its first line and each following line that is blank or indented by at least the text column, up to but not including the first line that is neither; blank lines directly before that line are not the item's.
   - The item's content is the first line from the text column on, then each other line with as many leading spaces as the text column removed.
   - The item is drawn as n spaces, the shown marker, one space, and its content. The shown marker of a bullet item is `•`, and of an ordered item the marker as written. A bullet item whose content's first line begins `[ ]`, `[x]` or `[X]` followed by a space or the end of the line is a task item: its shown marker is `☐` for the first and `☑` for the others, and those three characters and one following space are removed from the content.
   - Every row of the content begins at the column after the shown marker and its space, wrapped rows included, and the content's available width is less by that column.

7. **Reference definition.** A line of the form given under "Reference definitions" below, when fewer than 1,000 definitions precede it in the answer. It is one line. It is drawn as written, wrapped by the wrap rule, with no inline text looked for in it, and no inline construct of a paragraph before it reaches it or passes it.

8. **Table.** A line that would otherwise start or continue a paragraph, that holds at least one cell boundary, and that is directly followed in the content by a delimiter line with the same number of cells, where that number is at most 64. The rules are under "Tables" below. A table header may end a paragraph in progress.

9. **Indented code.** A line indented by four or more that is not blank, when the line before it in the content is blank or there is none. The block runs while lines are indented by four or more or are blank, and ends before the trailing blank lines. Each line is drawn in the code style with four leading spaces removed, wrapped by the wrap rule, with no Markdown looked for inside.

10. **Paragraph.** Any other non-blank line. The paragraph runs until a blank line, the end of the content, or a line that matches the start of one of 1 to 8. If the paragraph is exactly one line and the next line is indented by at most three and holds three or more `=` and nothing else but trailing spaces, or three or more `-` and nothing else but trailing spaces, the two lines are a heading of level 1 or 2 respectively, with the first line's text; this is tested before the second line is tried as a thematic break or anything else. A reference definition is never the text line of such a heading or a table's header line, because rule 7 takes it first. A setext heading of more than one text line is not recognised, which differs from CommonMark. A blank line that no block claims is drawn as one blank row.

**Paragraph text.** A paragraph's line breaks are kept: a line break in the answer is a line break on the screen, and lines are not joined. Leading spaces of its lines are drawn. There is no hard-break marker: a backslash or spaces at the end of a line are drawn as written.

**Tables.** A cell boundary is a `|` preceded by an even number of consecutive backslashes, none included. A table line's cells are found by removing its leading spaces, then one leading cell boundary if it begins with one, then trailing spaces, then one trailing cell boundary if it ends with one, and splitting at the cell boundaries left; each cell then has the spaces at its ends removed. A delimiter line is a line indented by at most three, holding at least one cell boundary, every cell of which is one or more `-` optionally preceded by `:` and optionally followed by `:`. A body line is each line after the delimiter line up to the first that is blank or matches the start of one of 1 to 6. A body line with fewer cells than the header is completed with empty cells. In a body line with more, the last column's cell is everything from the start of that cell to the end of the line as the trimming above leaves it, boundaries included and drawn as written.

A table is drawn in its available width A as follows.

- Each cell is rendered as inline text. Header cells are also bold.
- A column's natural width is the width of its widest rendered cell, and one if all are empty. Its floor is its natural width or six, whichever is less.
- The table's width is the sum of its columns' widths plus three for each column after the first. Starting from natural widths, while the table is wider than A and some column is wider than its floor, the widest such column is narrowed by one cell, the rightmost of equals first.
- If the table then fits A, it is drawn in rows. Each cell is wrapped to its column's width by the wrap rule, and a table row is as tall as its tallest cell. In each row of a cell the text is padded with spaces to the column's width: on the right for a left-aligned column, on the left for a right-aligned one, and for a centred one with half the spare cells, rounded down, on the left and the rest on the right. A column whose delimiter cell begins and ends with `:` is centred, one that only ends with `:` is right-aligned, and any other is left-aligned. Columns are joined by ` │ `. Under the header is one row made of a run of `─` as wide as each column, joined by `─┼─`. The separators and that row are in the dim style. No padding is drawn after the text of the last column. There is no outer border.
- If it does not fit, it is drawn stacked. A table with no body lines draws one line per column: the header cell. Otherwise it draws, for each body line, one line per column: the header cell, `:`, a space and the body cell; with an empty body cell the space is left out; with an empty header cell the `:` and the space are left out; with both empty the line is left out. A body line all of whose lines are left out draws one blank row instead, and a header-only table whose header cells are all empty draws one blank row. Each line is wrapped to A by the wrap rule. One blank row separates the groups of successive body lines.

**Reference definitions.** A definition is a line that block rule 7 takes: one that no open block claims and no earlier rule matches, in any content, indented by at most three, of the form `[label]:`, optional spaces, a destination, and then either nothing but spaces, or one or more spaces and a title followed by nothing but spaces. A label is 1 to 256 units other than `[` and `]`, not beginning with `^`. A destination is 1 to 1,024 units other than spaces, the first of which is not `<`. A title is text between two `"`, between two `'`, or between `(` and `)`. Labels are compared after removing spaces at both ends, counting each run of spaces as one, and folding ASCII letters to lower case. The first definition of a label, in the order of the answer's lines, is the one used. A line of this form inside a code block, a display math block or a table's body is that block's line and defines nothing; so does one after the answer's first 1,000 definitions, which is paragraph text.

## 3. Inline text

Inline text is the text of a paragraph, a heading, or a table cell. It is rendered after all blocks are known. Within a paragraph a construct may begin on one line and end on a later one where this section allows it; the line breaks between stay line breaks and the style continues across them. A line break counts as a space wherever a rule asks what precedes or follows a delimiter. No construct crosses from one block or one table cell into another.

**Order.** The text is scanned from the left. At each position the following are tried in this order, and the first that matches takes the text it covers; the scan continues after it. A position where none matches is one unit of ordinary text.

1. **Code span.** A run of n backticks, up to the next run of exactly n backticks in the same paragraph. The text between is drawn in the code style, as written, with one space removed from each end when both ends are spaces and the text is not all spaces.
2. **Math.** Each of these is drawn as written, delimiters included, with nothing looked for inside, and each lies within one line: `$$` up to the next `$$` with at least one unit between; `\(` up to the next `\)`; `\[` up to the next `\]`; and `$` up to the next `$`, when the opening `$` is followed by a unit that is not a space, and the closing `$` is preceded by a unit that is not a space and is not followed by a digit. A `$` or backslash that is preceded by an odd number of consecutive backslashes opens and closes nothing. If the next candidate closer does not qualify, the opener is ordinary text; a later closer is not sought.
3. **Escape.** A backslash followed by an ASCII punctuation character draws that character as ordinary text.
4. **Autolink.** `<`, a destination, `>`, where the destination is a letter followed by 1 to 31 letters, digits, `+`, `.` or `-`, then `:`, then units other than spaces, `<` and `>`, at most 1,024 units in all, on one line. It is drawn as the destination, underlined.
5. **Link.** At a `[` whose matching `]` is in the same inline text, with text between them that is not empty. Brackets are matched in one pass over the inline text. The unit directly after the `]` selects the form, and only that form is tried:
   - `(` selects the inline form: a destination, optionally one or more spaces and a title, and `)`, all on the line of the `]`. A destination is 1 to 1,024 units other than spaces, the first of which is not `<`, in which parentheses balance and a backslash takes the next unit literally. A title is as in a reference definition. Drawn as the text, a space, `(`, the destination underlined, the title after a space when there is one, and `)`.
   - `[` selects a reference form: either `[]`, where the text is the label, or `[label]` with a label as in a definition, closed on the line of the first `]`. If the label is defined, drawn as the text, a space, `(`, the definition's destination underlined, and `)`.
   - anything else selects the shortcut form: the text is the label, and it must be defined. Drawn as a reference form.

   When the selected form does not match, or its label is not defined, the opening `[` is one unit of ordinary text, no other form is tried at it, and the scan continues after it. The text that follows is scanned as any other text, so a construct inside the failed link is still recognised.

   Link text is rendered as inline text, except that no link or autolink is recognised inside it. Titles are drawn as written. A definition's title is drawn only on the definition's own line.
6. **Strikethrough.** `~~` followed by a unit that is not a space, up to the next `~~` in the same paragraph that is preceded by a unit that is not a space. The text between is rendered as inline text in the crossed-out style, and both pairs of tildes are drawn, in that style. The tildes stay because a terminal that ignores the style would otherwise show withdrawn text as asserted. A single `~` is ordinary text.
7. **Emphasis.** As built: runs of one, two or three `*` or `_` (italic, bold, both), an opener followed by a unit that is not a space and a closer preceded by one, `_` not opening or closing inside a word. The text between is rendered as inline text.

**Images.** There is no image construct. In `![alt](src)` and `![alt][r]` the `!` is ordinary text and what follows is a link by rule 5, so they draw as `!alt (src)` and, with `r` defined, `!alt (destination)`. `![](src)` has empty link text and is drawn as written.

**A known limit.** The single-`$` rule takes `$5 **today**, quoted in US$` as math and draws it as written, without the emphasis. Nothing is lost; the bold is not applied.

## 4. Bounds

Dividing the answer into blocks and rendering its inline text take time proportional to the length of the answer plus the length of what is drawn, at every terminal width. What is drawn can be much longer than the answer: a stacked table repeats its header cells for every body line, and a table in rows pads every row of a wide column. Time spent emitting rows this addendum requires is not a failure of this bound.

To make that so: container nesting stops at eight levels (section 2) and inline nesting, of emphasis, strikethrough and link text together, at eight, beyond which delimiters are ordinary text; a table has at most 64 columns; 1,000 reference definitions count; labels are at most 256 units and destinations 1,024. Whether a line is a delimiter line or a definition is decided once.

A search for a closer is never repeated over the same text. When an opener has been searched through all the text in which its closer may lie and no qualifying closer is there, a later opener of the same kind in that same text finds none either and is not searched, where the same kind means the same construct and, for a run of backticks, `*`, `_` or `~`, the same character and length: that text is the opener's line for `$$`, `\(`, `\[` and `<`, and the rest of the inline text for a code span, strikethrough and emphasis. A failure on one line says nothing about another line, and a candidate that is rejected, or a construct that fails for its length, suppresses nothing. A single `$` looks only at the next `$` on its line. Backtick runs of every length are indexed once per inline text, so the work for all lengths together is proportional to its length. A `[` uses the one bracket-matching pass, and a `[` without a partner does not affect one that has a partner.

Rendering is a function of the answer's safe text and the terminal's width. The same text at the same width always gives the same rows.

## 5. Acceptance

Each line is tested on the chat tab at 80 and at 40 columns unless it names a width, with colour on. "As written" means the units of the source, in order, with no style.

- A table of three columns and four body lines whose natural widths fit is drawn with its header bold, the rule under it, each column aligned as its delimiter cell says, a centred cell with an odd number of spare cells having the smaller share on its left, and no pipe or delimiter dash of the source drawn.
- The same table with one long cell, at 40 columns, has that column narrowed and its cell wrapped inside it; a table of columns with natural widths 1, 20, 20, 20, 20, 20 at a content width of 38 is drawn stacked; a column holding a six-cell visible replacement is never narrower than six.
- A table of twelve columns at 40 columns is drawn stacked, one header-and-cell line per column and a blank row between body lines. A header-only table of six five-cell headers at 40 columns draws its six headers, one per line. A table of twelve empty headers and one body line of twelve empty cells, at 40 columns, draws one blank row.
- A cell containing `\|` draws a pipe and is one cell; `\\|` draws a backslash and ends the cell. A table of 65 columns is drawn as written. A body line with two cells too many draws them in the last column with their pipe, in rows and stacked. A body line with no pipe is a one-cell row; a blank line ends the table.
- `foo` followed by `---` is a level 2 heading and no table. Two paragraph lines followed by `===` are three lines of text. `- a | b` followed by a delimiter line is a list item followed by text. A line of `---` after a blank line, and a line of `* * *`, are each one dim rule filling the available width.
- Headings of levels 1, 2 and 3 are drawn with three different sets of styles. A line that is `#` alone is one blank row.
- A block quote of two paragraphs containing a list has `│ ` before every row, wrapped rows included; a quote inside a quote has two; a table inside a quote is laid out in the quote's available width.
- A bullet item long enough to wrap has its later rows begin at its text; a paragraph under an item, indented to its text column, is drawn at that column; a fenced code block under a list item is drawn as code two cells in from the item's text, its fence lines not drawn; nine nested quotes draw eight bars and a `>`.
- A list item indented so far that less than six cells would remain for its text is drawn as paragraph text. At a terminal of 8 columns a block quote holding a six-cell visible replacement draws it whole.
- A fenced code line holding a bidirectional override draws its replacement whole, with no row wider than the terminal: at a terminal of 8 and of 9 columns without the two spaces, at 10 columns with them, and inside a block quote whose available width is six without them.
- `- [ ] open` and `- [x] done` are drawn with `☐` and `☑` and without brackets.
- Bold text that begins on one line of a paragraph and ends on the next is bold on both rows, and the line break is kept. A paragraph of three source lines is three rows at a width where each fits. A paragraph line ending in a backslash draws the backslash.
- A fence line `` ```sh DO NOT RUN `` draws `[sh DO NOT RUN]` above the code, and a visible replacement in the info string is drawn.
- `~~gone~~` is drawn crossed out with its tildes; `~5` as written; `~~a *b*~~` has `b` italic and crossed out.
- `[a](https://example.org "t")` draws `a (https://example.org "t")`. `[a][r]`, `[r][]` and `[r]`, with a line `[r]: https://example.org "t"`, each draw the destination underlined, and that line is drawn as written. `[a][missing]`, `[a](unfinished` and `[a][unfinished`, each with `a` defined, are drawn as written. `[a](<https://example.org>)` is no link, because its destination begins with `<`: it draws `[a](`, then `https://example.org` underlined without its angle brackets by rule 4, then `)`. A line `[r]: <https://example.org>` defines nothing. `<https://example.org>` draws the destination underlined without brackets. `[*a*](https://example.org)` has `a` italic. A definition inside a fenced block defines nothing. A line `[r]: https://example.org "*warning*"` is drawn with its asterisks, and so are a backtick and a backslash in a definition's title. A paragraph line ending `**not closed` followed by a definition line whose title holds `**` leaves both lines as written.
- `[^1]` and a line `[^1]: a note` are drawn as written. `![alt](src)` draws `!alt (src)`; `![](src)` is drawn as written.
- `\(x_i * y_i\)`, `\[x_i * y_i\]`, `$x_i * y_i$`, `$$a_i * b_i$$` on one line, and a `$$` block containing `a_1 * a_2`, are drawn as written, delimiters included. A paragraph whose first line is `\(x` and whose second is `\(y\)` draws the second line as math, backslashes included. `<not a link and <https://example.org>` draws the second as an autolink. `costs $5 and $10` is drawn as written with no math recognised. `` `$x$` `` is a code span. `$5 **today**, quoted in US$` is drawn as written.
- Text indented by four spaces after a blank line is drawn as code; the same text directly under a list item whose text column is four is that item's paragraph.
- `&amp;` and `<b>x</b>` are drawn as written.
- An answer with an escape sequence, a carriage return and a bidirectional override inside a table cell, a block quote, a link destination, an info string and a math span draws each as its visible replacement, whole, and no such byte is written to the terminal.
- `/raw on` shows every example above as unformatted safe text. With colour off, the same.
- Each of these renders in time proportional to its length, checked by doubling the input and comparing: 100,000 unclosed `~~`; 100,000 unclosed `$`; 100,000 unclosed `\(`; 2,000 backtick runs of 2,000 different lengths, none closed; 10,000 nested `>`; 10,000 list items each indented one more than the last; quotes and list items nested alternately to 10,000; a table of 10,000 body lines drawn in rows; 100,000 `[x]` with no definitions; 2,000 definitions and 2,000 uses, of which the first 1,000 resolve. A stacked table of m body lines under a header of m units, and a two-column table in rows whose first header is m units wide over m short body lines at a terminal of m plus 6 columns, each render in time proportional to what they draw.
- Reference frames for a table that fits, a narrowed table, a stacked table, a block quote holding a list, a task list, and a list item holding a fenced block, at 80x24 and 40x24, are checked in and compared byte for byte.

## 6. Differences from revision 1 a reader should know

A reference definition is a block of its own, drawn literally. A link's form is chosen by the unit after its `]`. Fenced code gives up its two-space indent where the width is under eight. Wrapping never breaks at spaces: it is the rule answers already use. A table column's floor is six cells or its natural width. A reference definition is always drawn, so a link's title is never repeated and nothing depends on whether a definition is used. Hard-break markers are gone. Inline math lies within one line. A setext heading has one line of text and an underline of at least three characters. A fence may be indented by at most three within its content; under a list item it is the item's content that holds it.

## 7. Left out

By the operator's decision of November 29, 2026, these are not rendered: images (section 3 says exactly what their markup draws), footnotes, and character entities. Raw HTML is drawn as written, as before, and that is not a gap: the renderer shows untrusted text and gives it no meaning it did not ask for. Also not recognised: lazy continuation of block quotes and list items, setext headings of several lines, definitions that span lines, destinations that begin with `<` or contain spaces, a single-tilde strikethrough, hard line breaks, and breaking wrapped text at spaces.

## 8. Disposition of review

**Revision 1, November 29, 2026.** 17,884 bytes, SHA-256 `be3b0a61…dc8a69`. Blocked by both. Codex required seven changes (C1 to C7) and Muse eleven (R1 to R11). Neither objected to S1, the set of constructs, or S2, raw HTML drawn as written. Both agreed with the author on O1, keeping line breaks, and O2, the heading styles.

| Point | Required | Where answered |
|---|---|---|
| C1, R1 | The whole info string stays visible; a complete inventory of what is removed; no block draws nothing | Section 1: nothing is hidden; section 2, block 1 |
| C2, R6 | Header-only and stacked tables; excess cells in every layout; empty cells | Section 2: tables |
| C3, R3, R4 | Container membership before block starts; two-line constructs; what a table body line is; what ends a paragraph | Section 2: containers and content, order, blocks 8 and 10, tables |
| C4, R5 | A complete narrowing rule; centring; cell wrapping; the separator row; trailing spaces | Section 1: the wrap rule; section 2: tables |
| C5, R7 | Indivisible units against column and container widths; available width under nesting; the narrow-terminal boundary; text columns; tabs | Section 1: units and widths, content width, available width; section 2, blocks 1, 3 and 6 |
| C6, R11 | The linear-time claim against output that repeats; total nesting; failed-opener search for every delimiter | Section 4; section 2: containers; reference definitions always drawn |
| C7, R9 | `\[`…`\]` on one line; hard-break markers against literal content; the closing search; odd and even backslashes | Section 3, rule 2; section 2: paragraph text |
| R2 | Definition and destination grammars; scope; what "uses" means; precedence among link forms | Section 2: reference definitions; section 3, rule 5 |
| R8 | Inline order and nesting | Section 3: order |
| R10 | Exactly what image markup draws | Section 3: images; section 7 |

Optional notes taken: the `$` limit documented with a fixture, and the heading acceptance line about styles, not appearances (Codex); `>text` is a quote, any ordered number may end a paragraph, and the drawn characters count as one cell (Muse).

**Revision 2, November 29, 2026.** 30,573 bytes, SHA-256 `5fadd836…cef947a`. Blocked by both. Codex: C1 to C4 and C7 satisfied, C5 and C6 not; seven new required changes (D1 to D7). Muse: all satisfied but R7; one new required change (T1).

| Point | Required | Where answered |
|---|---|---|
| D1, C5, R7 | Fenced code's two spaces against the available width | Section 2, block 1; section 5 |
| D2, C6, T1 | The failed-search rule must not suppress a valid construct; linear work for all backtick lengths | Section 4; section 5 |
| D3 | A definition drawn literally; no inline construct across it; setext and tables | Section 2, block 7, block 10, reference definitions |
| D4 | Which link form is tried; what a failed form consumes; destinations beginning `<` | Section 3, rule 5; section 2: reference definitions; section 7 |
| D5 | An all-empty stacked table draws a row | Section 2: tables |
| D6 | The inventory of removals complete; padding, not trimming | Section 1: nothing is hidden; section 2: tables |
| D7 | The time bound at every width | Section 4 |

Optional notes taken: the backtick fixture at a practical size (Codex); the indentation and code-span spaces named in the inventory (Muse).

**Revision 3, November 29, 2026.** 34,917 bytes, SHA-256 `3fb5b035…d8bab5f`. Blocked by both on one point. Codex: C5, C6, D1 to D3 and D5 to D7 satisfied. Muse: R7 and T1 satisfied.

| Point | Required | Where answered |
|---|---|---|
| U1, D4 | The fixture for `[a](<https://example.org>)` must follow rule 5's one-unit failure, after which the autolink is recognised | Section 3, rule 5; section 5 |

Optional notes taken: "same kind" includes the character and length of a run (both); the block numbers in the revision 1 table (Muse).

**Revision 4 terminal votes.** Codex: APPROVE (U1 and D4 satisfied; "No objection to settled items S1 or S2."). Muse: APPROVE (U1 satisfied; "New required changes: none."). Neither objected to S1 or S2, and there are no open points. Operator, November 29, 2026: "Ratify it". Voted on the text of revision 4 at 35,830 bytes, SHA-256 `f5bab555f21525d59139933b97efbc84d1a5f56100e2f32c9fe5341f87804a9f`; this paragraph is the only difference between that text and this one. The record is `review/2026-11-29-v6-addendum-2-rev4-review.md`.

## 9. Open points

None. O1 and O2 of revision 1 were agreed by both reviewers and stand as written.
