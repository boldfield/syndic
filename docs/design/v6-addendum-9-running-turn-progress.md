# v6 addendum 9: keeping a running turn's progress line in view

Revision 3, DRAFT, dated December 9, 2026. Author: Fable. Not approved, not hash-bound. Revision 1 (11,233 bytes, SHA-256 `c409ea3b49f400edb56c878e80eaa69148fd60d5bcdac457272566f5dc620eca`) was blocked by Codex and by syndic the same day, and revision 2 (15,704 bytes, SHA-256 `a92724db14aee52e5d7ec45f173ebc301b9cb6204de920c55fcfff50dc03743d`) by Codex; section 7 records what changed. It amends the v6 delta (section 1, "Progress line"), v5 section 6 ("TUI": the chat shows each tool call as one line) and, for pinned frames only, v6 addendum 1 section 3 (the anchor's row is the first shown), and relies on v6 addendum 1 (following and anchoring), v6 addendum 4 (section 4, a running turn's order), v6 addendum 6 (the header and the foot) and v6 addendum 8 (the first load). Code was read at `962037e80d9655463e7a8202649c11583d002c9a`.

## 0. Why

On December 9, 2026 the operator showed a running deliberate turn in which three proposers had made some thirty tool calls in twenty-three seconds. The chat follows its bottom, the tool-call lines are drawn after the progress line with no limit on their number, and so the progress line had left the top of the screen. The status line still gave the state and the elapsed time, but the phase, the round and which participants were working were no longer anywhere on the screen.

Two things cause it, and this addendum changes both. The progress line is an ordinary row of the chat and scrolls away like one (`progressLine`, `internal/tui/progress.go`; the item `progress` in `internal/tui/answer.go`). And every tool call of the turn draws its line for as long as the turn runs (`toolProgressLines`, `internal/tui/changes.go`).

## 1. What stands, and the terms

Everything of the v6 delta and its addenda stands except what is named here. In particular: the text of the progress line and of every tool-call line; a running turn's order (addendum 4: the draft and its banner when there are any, then the progress line, then its tool-call lines); following, anchoring and the count of new lines (addendum 1), with the one exception section 2 names; the header, the foot and the band (addendum 6); the status line; the transcript tab, the changes tab, the participants tab and the reviews drawer; and what is drawn once a turn has ended, which shows neither a progress line nor these tool-call lines, as today.

Nothing here changes a request, a reply, the journal, or what a model is sent.

Terms:

- The **running turn** is a turn of the shown conversation that the chat draws with a progress line. There is at most one. A turn the chat does not draw, such as an opened turn during a first load (addendum 8), is not a running turn for this addendum.
- The **progress row** is the first row the progress line draws in the chat's content at the current width.
- The **chat's area** is the rows of the chat tab below the conversation line and, where addendum 6 draws it, below the fallback rule: the rows that scroll.
- A **tool entry** is what one tool call of the running turn draws among the tool-call lines under the rules that stood before this addendum: one line, wrapped to one or more rows. The tool entries are decided anew in every frame, from the state of that frame, and are in the order those rules draw them. A call that draws no row under those rules in a frame is not a tool entry in that frame, whether or not it was one in an earlier frame: as built, a provider read whose line its `mcp_call` shows, and a staged effect that has been unstaged.
- The **capped content** is the chat's content with section 3 applied and nothing pinned. Every comparison in this addendum, and every position, anchor, seen mark and count, is of the capped content.

## 2. The pinned progress row

**When.** On the chat tab, when the tab shows the chat itself, in every frame in which the chat's area has at least two rows, there is a running turn, and its progress row is above the first row shown in the chat's area, the progress row is pinned. In every other frame it is not: when the progress row is shown, when it is below the last row shown, when there is no running turn, when a panel takes the place of the chat, and when the chat's area has one row or none.

**What.** While pinned, the first row of the chat's area shows the progress row in place of the content row that would be shown there. The pinned row is the same string, with the same styles, that the progress row has in the content in that frame, so its spinner, marks and elapsed time are those of the frame. In plain mode it is the progress row's plain form.

**It is drawn over the content, not added to it.** Pinning changes no scroll position, no anchor, no seen mark and no count. Which rows the chat's area shows is decided from the capped content exactly as if nothing were pinned, and then the first of them is covered. Whether the view is at the bottom, the scroll information at the right of the conversation line and `↓ <n> new lines` are computed from the capped content in the same way. The covered row is not lost: the area has at least two rows, so scrolling up by one row moves it to the second.

**The exception to addendum 1.** Addendum 1 section 3 has a view that is away from the bottom show, as its first row, the row that contains the anchor. In a pinned frame that row is the first row of the layout and is the row covered: the pinned row is shown in its place and the row after the anchor's is the second row shown. The anchor itself, and every rule that moves it, are unchanged. This is the only change to addendum 1, and it holds in pinned frames only.

**It is a chat row.** The pinned row is not a header row. It carries no `chrome` background, and where addendum 6 draws its fallback rule under the header, the pinned row is below that rule. It begins in column 0, as the progress line does; content begins in column 2, so no content row reads as the pinned row.

**When it ends.** The frame in which the turn is no longer drawn with a progress line, because it ended or because the conversation shown changed, has no pinned row. So has every frame in which the progress row is again shown in the area.

**A one-row area is not pinned.** When the chat's area has one row, that row is the content's, as before this addendum: a pinned row there would leave no row in which the rows after the progress row could ever be shown. This is the one case in which the progress row can be above the view and not on screen while its turn runs; the status line still gives the state and the elapsed time. As built, the layout keeps at least five rows for the active tab at 80×24 or larger, so the case arises only below that size.

## 3. At most eight tool entries

While a turn runs, the chat draws, in every frame, at most the last eight of that frame's tool entries, in their order. v5 section 6 has the chat show each tool call as one line; that now holds for these eight. When the frame has more than eight, one row is drawn directly below the progress line and before the first entry drawn:

```
<k> earlier tool calls not shown
```

where `<k>` is the number of tool entries not drawn; for one, the row reads `1 earlier tool call not shown`. The row has the two leading spaces of a content row and is drawn in the `dim` colour of the style table; in plain mode it has no style. It is one row.

The eight are counted in tool entries, not rows: an entry that wraps to three rows is one of the eight. An entry is replaced in place when its call's status changes, as today. It is no longer drawn when the frame has eight later entries, or when its call stops being a tool entry under section 1; in the second case `<k>` and the eight are those of the new frame.

The progress line, the row above and the entries drawn remain one item of the chat, replaced in place, as the progress line and its tool-call lines are today. Addendum 1 treats that item as it does today: a line replaced in place counts for the rows it has now.

The number is fixed. It is not a setting and does not depend on the terminal's height.

The transcript tab is unchanged and shows what it shows today.

## 4. Acceptance

Each case is a test of the TUI against the fake engine or injected events; none needs a model. Unless a case says otherwise the terminal is 80×24 with colour on.

1. A running turn with three tool entries, the chat at its bottom, everything fitting: the progress row is drawn at its place in the content, the first row of the chat's area is the content's own row, and no row of the frame repeats the progress row.
2. A running turn whose rows after the progress row exceed the chat's area, the chat at its bottom: the first row of the area is the progress row, the last row shown is the capped content's last row, and the rows between are the rows of the capped content that would be shown there with nothing pinned.
3. In case 2 the scroll information on the conversation line, and the scroll position, are equal to those of the capped content drawn with nothing pinned.
4. From case 2, scrolling up one row at a time: at every step until the progress row itself is the first row shown, the first row of the area is the progress row and the row that was covered at the step before is the second row. At the step where the content's first shown row is the progress row, it is drawn once.
5. Scrolled up so that the progress row is below the last row shown: no pinned row. With the seen mark before the progress row and ten one-row tool entries, `↓ <n> new lines` counts ten rows for the item: the progress row, the `earlier tool calls` row and eight entries.
6. The clock advances by one second while pinned: the pinned row's spinner and elapsed time change as the progress row's do.
7. The turn ends while pinned: the next frame has no pinned row, no progress line and no tool-call lines, and shows the outcome as today.
8. `/switch` to another conversation while pinned: no pinned row in the next frame. Switching back while the turn still runs, after the first load: the progress row is pinned again when it is above the area, and not otherwise.
9. During a first load of a conversation whose running turn is an opened turn: no pinned row at any frame before the first load ends.
10. With the conversation list open, and on the transcript, participants and changes tabs: no pinned row.
11. With the band on, the pinned row carries no `chrome` background and the conversation line does. On a 16-colour profile the pinned row is directly below the fallback rule.
12. Plain mode, and `TERM=dumb`: the pinned row is the progress row's plain form and the frame holds no escape sequence under `TERM=dumb`.
13. With drafts on, a draft taller than the chat's area, and no tool entry and no later item after the progress row, the chat at its bottom: the progress row is shown at its place, after the draft, and nothing is pinned.
14. A terminal whose chat area is five rows, with ten rows after the progress row: the first row of the area is the pinned row and the other four are the content's last four rows. A chat area of two rows, at the bottom: the pinned row and the content's last row; `End` from a scrolled position gives the same. A chat area of one row: no pinned row at any scroll position, every row of the content can be shown by scrolling, and `End` shows the content's last row.
15. Resizing from 80 to 100 columns and back while pinned and anchored away from the bottom, with an anchor that does not clamp to the bottom at either width: the anchor's row is the first row of the layout before, between and after; in each of those frames the first row shown is the pinned row and the second is the row after the anchor's. Scrolling up one row then shows the anchor's row second.
16. Eight tool entries: all eight are drawn and no `earlier tool calls` row.
17. Nine tool entries: the row `1 earlier tool call not shown` directly below the progress line, then entries two to nine in order. Thirty entries: `22 earlier tool calls not shown`, then the last eight.
18. With nine entries, the first of which is still running: it is not drawn. Its status changing draws nothing.
18a. A frame with nine entries, followed by a frame in which one of those calls no longer draws a line and no call has been added, so that there are eight: `1 earlier tool call not shown` and eight entries, then all eight remaining entries and no `earlier tool calls` row. A frame with ten entries, followed by one in which a call among the last eight no longer draws a line and no call has been added, so that there are nine: `2 earlier tool calls not shown`, then `1 earlier tool call not shown` and the last eight of the nine. Each is tested with a provider read whose line stops being drawn, and with a staged effect unstaged, counting the entry the `unstage_effect` call itself draws, if it draws one, in the totals.
19. With nine entries, the ninth changes from running to executed: its rows are replaced in place and the eight drawn are the same eight.
20. An entry that wraps to three rows at 80 columns counts as one of the eight.
21. A call that draws no row under the earlier rules is not counted: eight entries and two such calls draw eight entries and no `earlier tool calls` row.
22. The transcript tab, for the turn of case 17, shows what it showed before this addendum.

The generated fixtures under `internal/tui/testdata/v6/golden/` that show a running turn with more than eight tool entries, or with the progress row above the area, are regenerated and the pull request names each one. No other fixture changes.

## 5. Left out

Pinning the progress row at the bottom of the area when it is below the last row shown: the operator who has scrolled up into earlier turns has the status line and `↓ <n> new lines`. Drawing the pinned row as part of the header, on the band. Keeping a tool entry drawn while its call is still running, whatever its age. A number of entries that follows the terminal's height, or a setting for it. A key to expand the entries not shown. Putting the phase, the round or the participants' marks in the status line. Any change to the transcript tab or to what an ended turn shows.

## 6. Settled by the operator, and open points

Settled by the operator on December 9, 2026: the progress line stays above its tool-call lines; when it would scroll off the top it stays at the top of the chat, under the header, until the turn is over; and only the most recent tool calls are drawn.

Open, each the author's choice:

- O1. The number is eight.
- O2. The pinned row is a chat row drawn without the header's band, not a row of the header.
- O3. The pinned row covers the first content row and takes no row of its own, so nothing moves when it appears or goes. The cost, which section 2 names as an exception to addendum 1: away from the bottom, the anchor's row is the covered one.
- O4. The row that stands for the entries not drawn reads `<k> earlier tool calls not shown`.
- O5. A chat area of one row is not pinned. This is an exception to "until the turn is over" and needs the operator's agreement; the alternative is a row no scrolling can reach.

## 7. Disposition of review

Revision 1: blocked by Codex with two required changes and by syndic with three. All are accepted.

1. Codex 1 and syndic 1: in a one-row area the pinned row made every row after the progress row unreachable. Section 2: pinning needs an area of at least two rows; case 14; O5.
2. Codex 2: an entry was said to leave only by later entries, though a call can stop drawing a line. Sections 1 and 3: the entries are decided in every frame; case 18a.
3. syndic 2: "without this addendum" and "without pinning" named different baselines. Section 1 defines the capped content and every comparison uses it; cases 2, 3 and 5.
4. syndic 3: covering the anchor's row contradicts addendum 1's first-shown-row rule. Section 2 names the exception, for pinned frames only; case 15; O3.

Also taken: v5 section 6's "each tool call" is named as amended (syndic, unverified note); case 13 fixed (both); the `earlier tool calls` row is `dim`, since `loading…` has no style of its own as built (syndic).

Revision 2: Codex held the five changes above closed and blocked on one: case 18a's second scenario gave a result that contradicted section 3's count (ten entries less one is nine, so one is still not shown). Case 18a is corrected and restated in frames. syndic's review of revision 2 did not complete: the engine was stopped during the turn.
