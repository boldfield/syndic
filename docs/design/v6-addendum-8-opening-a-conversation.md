# v6 addendum 8: what the chat shows while a conversation opens

Revision 2, DRAFT, dated December 9, 2026. Author: Fable. Not approved, not hash-bound. Revision 1 (9,035 bytes, SHA-256 `007b0ff427b2429d8b28976f7c36f15170afdf6dbf5c711c0c6016e80ceaa200`) was approved by Codex and blocked by syndic the same day; section 8 records what changed.

## 0. Why

On December 9, 2026 the operator, reopening a conversation, found the way it came back confusing: the TUI looked ready for work before the conversation had finished arriving.

The cause is in how the chat fills. When a conversation is opened the TUI sends one `turn` request for each of its turns, all at once (`beginScopeReads`, `internal/tui/changes_sync.go`). The chat draws whichever turns it holds (`chatTurns`, `internal/tui/chat.go`), so each turn appears when its own reply lands, at its place in the order, and the replies land in no fixed order. Meanwhile the conversation line already states the full count of turns, the status line reads `idle`, and after `/switch` the notice `switched to conversation <id>, <n> turns` is already on screen. Nothing says that turns are still missing, and nothing says when the last one has arrived.

No ratified document says what the chat shows during this time. This addendum does.

## 1. What stands, and the terms

Everything of the v6 delta and its addenda, of v5 section 5, of v21 and of v22 stands except what is named here. In particular: the conversation line and every string in it; the status line; the notice `/switch` prints; the order of turns in the chat; how a turn is drawn once the chat draws it, including `loading…` where an answer's or an input's body has not been fetched; following and scrolling; and the other tabs and the reviews drawer, which this addendum does not touch.

Nothing here changes a request, a reply, the journal, or what a model is sent. The engine builds a turn's history from the journal, not from what a TUI has drawn (v5 section 3).

Terms:

- An **opening** is each time the chat is made to show an existing conversation: at start-up with a conversation chosen, by `/switch`, and from the conversation list. In the code each is a call of `openConversation` with a non-empty id. Showing a new conversation, which has no turns, is not an opening: that is `/new`, and start-up with no conversation chosen. It does end a first load in progress (section 4).
- The **opened turns** are the turns the conversation held at the opening, as the TUI was given them, oldest first.
- A **read** is a `turn` request the TUI makes to keep a turn's record, the kind v6 addendum 3 section 4 orders and counts (in the code, one begun by `beginRead`). Any other use of the `turn` request, such as the one `/budget` makes, is not a read and settles nothing. A read **settles** when its result is accepted as that addendum's rule accepts it: a success, whose record is merged, or a failure, which marks the read failed. A result that is dropped, because a later read of the same turn was begun or because it belongs to an earlier connection, settles nothing.
- An opened turn is **awaited** from the opening until a read of it that began at or after the opening settles. A turn whose record the TUI held before the opening is awaited all the same: every record is read at each opening, as today.
- The **first load** is the time from an opening until the first moment at which no opened turn is awaited. It ends once and does not begin again until the next opening. An opening with no opened turns has no first load at all, whatever the state of the connection. An opening of one or more turns with the connection down begins a first load that lasts at least until the connection is up and the reads have been made, since until then every opened turn is awaited.

## 2. During the first load

**The chat holds the opened turns back.** While the first load lasts, the chat draws none of the opened turns, whether or not their records have landed. In their place it draws one row, the loading row, directly below the conversation line:

```
loading conversation: <k> of <n> turns
```

where `<n>` is the number of opened turns and `<k>` is the number of them no longer awaited. The row is drawn with the style the chat already uses for `loading…`. It is one row at every width; when it does not fit it is cut at the right as any other row of chrome is.

**Turns that are not opened turns are drawn as always.** A turn that joins the conversation after the opening, such as one the operator submits during the first load, is drawn below the loading row, in order, exactly as it would be drawn below the opened turns.

**The right of the conversation line.** While the first load lasts, the scroll information at the right of the conversation line counts only what the chat draws, as it does today. It is not replaced by anything.

**Nothing else waits, with one exception.** The input, every key and every command but two work during the first load as they do after it. In particular Enter submits. That is safe: the request names the conversation, the engine reads the history from the journal, and the new turn is ordered after every opened turn whether or not they have been drawn. A command that lists the conversation's turns before their bodies are loaded shows what it shows today.

**The exception: `/apply` and `/discard` off the `changes` tab.** On a tab other than `changes` these commands name the turn on screen (v6 addendum 3 section 4), and during the first load the opened turns are not on screen. So during the first load, on any tab other than `changes`, `/apply` and `/discard` send nothing, open no form, and say `the conversation is loading; nothing sent`, whichever turn they would have named, a turn submitted since the opening included. On the `changes` tab they name the selected entry and work as that addendum says; this addendum does not touch that tab. An apply form already open at an opening stays bound to its turn as that addendum says.

**The status line is unchanged.** It reports the engine and the open turn, not the chat's reads.

## 3. When the first load ends

At the moment the first load ends, the loading row is removed and every opened turn is drawn at once, in order, in the same frame. The chat is at its bottom and following, as an opening leaves it today. From that frame on the chat is drawn by the rules that stood before this addendum, with one addition.

**A turn whose record was not read.** An opened turn that is no longer awaited and whose record the TUI does not hold, because its read failed, is drawn at its place as one row:

```
turn <id>: record not read
```

with `<id>` shortened as the conversation line shortens an id. The failure itself is reported as a failed read is reported today. When a later read of that turn lands, the row is replaced by the turn. Nothing in this addendum adds a retry; the reads that are made today, including those at each new connection, are the ones that can replace the row.

**After the first load nothing is held back again.** A later read of an opened turn, at a new connection or for any other reason, does not hide that turn or any other. A lost connection after the first load leaves the chat as drawn.

**Bodies.** Inputs and answers are fetched as today, and each shows `loading…` until it arrives. This addendum does not order those fetches and does not hold a turn back for them.

## 4. A second opening, or a new conversation, during a first load

An opening ends any first load in progress and begins its own. Showing a new conversation ends any first load in progress and begins none: from that frame there is no loading row, and the commands of section 2's exception work again. A first load ended in either of these ways is abandoned: section 3 does not apply to it, so nothing is revealed and the chat's position is not moved on its account, then or when its late replies arrive. Replies to reads begun for the earlier opening are handled as today; they do not count toward `<k>` unless the turn is also an opened turn of the new opening and the read began at or after it.

## 5. Acceptance

Each case is a test of the TUI against the fake engine or injected replies; none needs a model.

1. Opening a conversation of three turns with the replies held: the chat shows the conversation line and `loading conversation: 0 of 3 turns`, and no turn.
2. Releasing the replies of the newest and then the oldest turn: the row reads `1 of 3`, then `2 of 3`, and still no turn is drawn.
3. Releasing the last reply: in the next frame the row is gone and all three turns are drawn, oldest first, with the chat at its bottom.
4. With two of three replies landed, a submit is accepted, its request carries the conversation's id, and the new turn is drawn below the loading row; when the last reply lands the three opened turns are drawn above it.
5. One read fails while the connection is up: the first load ends when the other two land; the failed turn is drawn as `turn <id>: record not read` at its place; a later successful read of it replaces the row with the turn.
6. Opening a conversation of one or more turns with the connection down: the loading row reads `0 of <n>`, stays through the connection coming up, and the first load ends as in case 3.
7. After the first load has ended, the connection is lost and regained: no turn is hidden at any frame, and no loading row is drawn.
8. `/switch` to a second conversation while the first is in its first load: the loading row counts the second conversation's turns only, and a late reply for a turn of the first changes neither the row nor what is drawn.
9. A new conversation, and an existing conversation whose list of turns is empty, each with the connection up and with it down: no loading row at any frame.
10. A conversation whose records the TUI already holds from an earlier opening in the same process: the loading row is still drawn until the reads of this opening settle.
11. At a width too small for the row, it is cut at the right and remains one row.
12. `/new` during a first load with a read held: the next frame has no loading row and shows the new conversation; the held reply, arriving later, draws nothing and moves nothing; the same with the connection lost and regained before the reply would have arrived.
13. With the read of the last awaited turn held, `/budget` for that turn returns: the command reports as today, `<k>` does not advance and no opened turn is drawn; releasing the held read ends the first load.
14. During a first load, on the chat tab, `/apply` and `/discard` each send no request, open no form and say `the conversation is loading; nothing sent`, for a hidden turn whose change set is settled and for a turn submitted since the opening; after the first load ends both work as before this addendum.
15. A second read of an awaited turn begun before the first returns: the first result, arriving, does not advance `<k>`; the second does, once.

The frames under `internal/tui/testdata/v6/` that show a conversation after it has loaded do not change.

## 6. Left out

A minimum time for which the loading row stays, or a delay before it appears: on a local engine the first load is short and the row may be visible for a frame or two. Fetching the bodies of visible turns first, or holding turns back until bodies arrive. A progress indication in the status line or the conversation line. Any change to the transcript tab, the changes tab or the reviews drawer during the first load. A guard on submit. Retrying a failed read. Reading records in pages or in order.

## 7. Settled by the operator, and open points

The operator asked on December 9, 2026 for this addendum on the author's three proposals: show that the conversation is loading until every record has landed; draw nothing of the conversation until then and then draw it whole; leave submit unguarded.

Open for the operator: none.

## 8. Disposition of review

Revision 1: Codex approved with five optional notes on building and testing, which the task specs carry. syndic blocked with four required changes, all accepted:

1. `/new` during a first load left the old loading row with nothing to end it. Sections 1 and 4: showing a new conversation ends a first load and abandons it; case 12.
2. An empty conversation opened with the connection down both had and had not a first load. Section 1: no opened turns, no first load; cases 6 and 9.
3. Which `turn` results settle. Section 1: only a record read, accepted as v6 addendum 3 section 4 accepts it; cases 13 and 15.
4. What `/apply` and `/discard` name while the turns are hidden. Section 2: off the `changes` tab they are refused during the first load; case 14.
