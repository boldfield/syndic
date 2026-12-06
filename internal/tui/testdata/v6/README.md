# v6 TUI reference frames and style table

Illustrations supplied by the operator on 2026-11-21, showing the v6 TUI presentation. These are mock-ups, not a specification: where a frame or the style table disagrees with the ratified v6 delta design (`docs/design/v6-delta-tui-presentation.md`), the design governs.

## Reference frames

| File | SHA-256 | Shows |
|---|---|---|
| `chat-idle-100x30.txt` | `9acb366ca8257fe99155ae911ad6f8c42ac0563c455da3024b6cc29c6daff840` | Chat tab at idle, 100×30 terminal, four turns with approved, incomplete, and solo outcomes |
| `chat-dumb-80x24.txt` | `cc6179a83df6ecd6550307a0a4547e6bd54884eb6a068f3433a6293c8a32083a` | Chat tab in plain terminal mode (TERM=dumb), 80×24 terminal, running turn with reviewers dispatched |
| `chat-drawer-80x24.txt` | `020b786788f86c79053e0267f20aa910153d58ca550120cd27be6e446db80074` | Chat tab with reviews drawer open, 80×24 terminal, showing drawer UI with two reviewers and their verdicts |
| `chat-attach-100x30.txt` | `f534cf799dbef7edd2596178d3bb83554fec6e80ec0af763092b1d4f8e8b98b6` | Chat tab with file attachment UI, 100×30 terminal, file list and attached line showing selected file |
| `chat-outcomes-100x30.txt` | `eac5ccd22d4e730245f8cb475064337bf860b5fbafc6c14dfe4a69a36f07ab88` | Chat tab with various outcome types, 100×30 terminal, showing solo, human override, cancelled, and unreviewed draft turns |
| `participants-100x30.txt` | `832ef3c4386b87a50d35d34fc088e6f65dd5bbf67835629d5154cae0cf9e2cce` | Participants tab, 100×30 terminal, showing participant details, state, and identity warning banner |
| `transcript-100x30.txt` | `41110be9edc9ad228521fcd18c0656a9e1fe355da2c28b0cbc4a9f1e08288269` | Transcript tab, 100×30 terminal, showing detailed turn history with rounds, attempts, and verdicts |
| `changes-apply-100x30.txt` | `936ac66274edff5557727cc4198a1cd4461c77fe286b2edffd3b65856420d7d3` | Changes tab with apply prompt, 100×30 terminal, showing changeset appliability and confirmation prompt |
| `style.md` | `1591b1b7d356b318a378d9a988eae322bac8f4e376a599465629025024dc63da` | Style table specifying colours (dark/light pairs), marks, columns, heights, meter/pips/spinner format |

## Disagreements with the ratified design

Twenty-two disagreements found between the frames or the style table and the ratified design (`docs/design/v6-delta-tui-presentation.md`, and for items 13 to 21 `docs/design/v6-addendum-6-chrome-and-turn-rule.md`, and for item 22 `docs/design/v6-addendum-7-drawer-background.md`). In each, the design governs. Section numbers are the design's.

1. **`chat-idle-100x30.txt`, line 5.** Line 5 is `  approved by codex, muse against 5d20e9b1 · not in context`. Section 1 requires an outcome line to begin in column 0 with a one-character mark and a space (`✓` for approved), and section 2 requires every outcome line to end with `· <n> reviews`. The line has neither. It should read `✓ approved by codex, muse against 5d20e9b1 · not in context · <n> reviews`.

2. **`chat-dumb-80x24.txt`, line 23.** The input prompt is `>`. Section 1 specifies the input prompt `┃ `, and section 6 (plain terminal) does not override it.

3. **`style.md`, line 39.** The table prescribes `> ` as the input prompt in a plain terminal, for the same reason as item 2.

4. **`chat-outcomes-100x30.txt`, line 30.** The status line, with the chat tab active and the drawer closed, keeps the budget meter and omits `ctrl+o: reviews`. Section 1, "Status line", says: "At the right edge, `ctrl+o: reviews` when the chat tab is active, then the v5 hint `tab: switch  /help` unchanged." It also contradicts the operator ruling below, which hides the meter before the reviews hint. For comparison, `chat-idle-100x30.txt` line 30 and `chat-attach-100x30.txt` line 30 show the hint, and the two 80-column frames already hide the meter.

5. **`chat-attach-100x30.txt`, line 28.** The attached line is drawn below the input (line 27). Section 3 says: "The attached line above the input lists exactly the set that the next submit will send."

6. **`chat-dumb-80x24.txt`, line 2.** The conversation line (`conversation 7c2e41 · 5 turns`) shows neither the number of earlier turns above the view nor the scroll percentage. Section 1, "Scroll position", requires both, and section 6 does not exempt the plain terminal.

7. **`changes-apply-100x30.txt`, line 4.** The outcome line `✓ approved by codex, muse after 1 revision against d07a5b62` does not end with `· <n> reviews`. Section 2 says "Every outcome line ends with `· <n> reviews` from `review_count`. Solo turns have none." The design does not limit this to the chat tab, so the line disagrees.

8. **`transcript-100x30.txt`, line 27.** The outcome line `✓ approved by codex, muse after 2 revisions against 81b04d7a` does not end with `· <n> reviews`. Section 2 applies the rule to every outcome line, so the transcript tab is not exempt.

9. **`chat-outcomes-100x30.txt`, line 23.** `UNREVIEWED DRAFT` is presented without the one-character outcome mark section 1 requires; the style table (line 36) gives `· ` for solo and unreviewed turns.

10. **`chat-outcomes-100x30.txt`, line 30.** The status line shows `round 0/2` while the first candidate is still being reviewed (line 26 also shows round 0). Section 1, "Status line", shows round text only during a revision.

11. **`chat-dumb-80x24.txt`, line 18.** The progress line shows `claude done` and `muse done`. Section 1, "Progress line", requires each participant with `✓` when done, a spinner when working and `○` when queued. Section 6 overrides only the spinner, so the `✓` mark still applies, and line 5 of the same frame uses `✓`.

12. **`chat-dumb-80x24.txt`, line 18.** The column-0 spinner is dropped, leaving two spaces. Section 6 says the state word replaces the spinner in a plain terminal; no state word appears in that position.

13. **`chat-idle-100x30.txt`.** Addendum 6, section 2, "The band", draws the header and the foot on the `chrome` background where the colour profile is 256 colours or true colour, and "The fallback rules" draw a rule row under the header and one above the foot where it is not. The frame is plain text and shows no band; it has a rule row above the foot (line 28) but none under the conversation row (line 2). It is one illustration of both cases and shows neither.

14. **`chat-outcomes-100x30.txt`.** Addendum 6, section 2, "The band", draws the header and the foot on the `chrome` background where the colour profile is 256 colours or true colour, and "The fallback rules" draw a rule row under the header and one above the foot where it is not. The frame is plain text and shows no band; it has no rule row under the conversation row (line 2) and none above the foot (line 29). It is one illustration of both cases and shows neither.

15. **`chat-attach-100x30.txt`.** Addendum 6, section 2, "The band", draws the header and the foot on the `chrome` background where the colour profile is 256 colours or true colour, and "The fallback rules" draw a rule row under the header and one above the foot where it is not. The frame is plain text and shows no band; it has a rule row above the foot (line 26) but none under the conversation row (line 2). It is one illustration of both cases and shows neither.

16. **`chat-drawer-80x24.txt`.** Addendum 6, section 2, "The band", draws the header and the foot on the `chrome` background where the colour profile is 256 colours or true colour, and "The fallback rules" draw a rule row under the header and one above the foot where it is not. The frame is plain text and shows no band; it has a rule row above the foot (line 22) but none under the conversation row (line 2). It is one illustration of both cases and shows neither.

17. **`chat-dumb-80x24.txt`.** Addendum 6, section 2, "The band", draws the header and the foot on the `chrome` background where the colour profile is 256 colours or true colour, and "The fallback rules" draw a rule row under the header and one above the foot where it is not. The frame is plain text and shows no band; it has a `-` rule row above the foot (line 22) but none under the conversation row (line 2). It is one illustration of both cases and shows neither.

18. **`participants-100x30.txt`.** Addendum 6, section 2, "The band", draws the header and the foot on the `chrome` background where the colour profile is 256 colours or true colour, and "The fallback rules" draw a rule row under the header and one above the foot where it is not. The frame is plain text and shows no band; it has no rule row under the tab bar (line 1) and none above the foot. It is one illustration of both cases and shows neither.

19. **`transcript-100x30.txt`.** Addendum 6, section 2, "The band", draws the header and the foot on the `chrome` background where the colour profile is 256 colours or true colour, and "The fallback rules" draw a rule row under the header and one above the foot where it is not. The frame is plain text and shows no band; it has no rule row under the tab bar (line 1). It is one illustration of both cases and shows neither.

20. **`changes-apply-100x30.txt`.** Addendum 6, section 2, "The band", draws the header and the foot on the `chrome` background where the colour profile is 256 colours or true colour, and "The fallback rules" draw a rule row under the header and one above the foot where it is not. The frame is plain text and shows no band; it has no rule row under the tab bar (line 1) and none above the foot. It is one illustration of both cases and shows neither.

21. **`chat-drawer-80x24.txt`, `chat-dumb-80x24.txt` and `chat-attach-100x30.txt`, line 3.** Each is scrolled (`↑ 3 earlier turns`, five turns with three shown, `↑ 4 earlier turns`), so the first prompt drawn is not the conversation's first turn, yet the row before it is blank. Addendum 6, section 3, and section 5 ("Scrolled so that the second turn is the first on screen, its row is still a rule") draw a rule row before every turn after the first, wherever the view starts. The frames are left as they are, as the hand edit below permits; the design governs.

22. **`chat-drawer-80x24.txt`.** Addendum 7, section 2, draws every row of the open reviews drawer on the `drawer` background (style table row `drawer`) where the colour profile is 256 colours or true colour. The frame is plain text and shows no background on the drawer's rows. It illustrates the drawer's text only.

Hand edit, not a disagreement: on the operator's instruction the row before every turn's prompt after the first one drawn in `chat-idle-100x30.txt`, `chat-outcomes-100x30.txt`, `chat-drawer-80x24.txt` and `chat-dumb-80x24.txt` is a rule row (addendum 6, section 3), `─` across the frame's width and `-` in the `TERM=dumb` frame. `chat-attach-100x30.txt` shows one turn's start and is unchanged. Nothing else in those frames changed.

Frame artifact, not a design disagreement: `transcript-100x30.txt` lines 13-15 show an overlapping second pane that cuts the tokens column to `2.  │`.

Frame artifact, not a design disagreement: `chat-drawer-80x24.txt` line 2 says `↑ 3 earlier turns` of 5, so turns 4-5 are visible, while the drawer header (line 15) shows turn 3, which is above the view.

## Operator ruling: status line overflow

When the status line does not fit the terminal width, elements are hidden in this order: budget meter (keeping `tokens/limit`), then the reviews hint, then the round text, then the state is shortened with an ellipsis, while `tab: switch  /help` is always kept. This ruling governs implementation regardless of what the frames show.
