# v22 delta: hiding a conversation, and a workspace's conversations

Revision 7, DRAFT, dated December 7, 2026. Author: Fable. Not approved, not hash-bound. Revision 1 was not sent for review; the operator settled its five open choices on December 7, 2026 (section 8). Revision 2 (17,746 bytes, SHA-256 `8f8ca9c7881ae9cda0f157688570a8c1b039f076c0a36cae1dc9adc872d8db8a`) and revision 3 (39,208 bytes, SHA-256 `9caf2fc11525e8933286b625495e67dd98358702463406a7169b555cde1182ee`) were each blocked on December 7, 2026 by Codex and by syndic. Revision 4 (46,501 bytes, SHA-256 `22ecfca1bea02a58cc5606eb59601a2c948d8d797aab2a8c0c1db8fcaebd22e3`) was approved by Codex and blocked by syndic. Revision 5 (52,842 bytes, SHA-256 `31aa8638b3dea9000b11a8e42a99c42c6ab08f220c74020b30273459eff61863`) was blocked by Codex; syndic did not review it. Revision 6 (55,199 bytes, SHA-256 `34807f232991f82b8a14f52fd737cf7e7f50cdc5544562e2e8b212d54881ec87`) was approved by Codex and blocked by syndic (section 9).

Status: a design delta. It adds one table to the journal, two requests and one feature name to the control socket, one member to two requests, one member to the items of each of two replies, two commands and three keys to the TUI, and two commands and two flags to the command line. It removes nothing from the journal. It changes no prompt, no admission rule, no history document, no hash, no outcome of any turn and no review rule. It rests on the v21 delta, `v21-delta-names-and-workspaces.md`, whose requests it extends, and is not built before it.

## 1. Why

On December 5, 2026 the operator, shown that the list of workspaces of v21 holds every workspace that has a conversation, whether or not its directory still exists, asked: "is there a way to clean workspaces?" There is none. v5 section 3 says a conversation lasts as long as the journal does and adds no purge, and the journal refuses to delete a conversation. The operator chose hiding over deleting: a hidden conversation stays in the journal, whole, and is left out of the lists.

Deleting is not this delta's. Hiding is not deleting and it is not a control of access: anyone who has the id reaches a hidden conversation as before.

**What this changes in the ratified texts, and what it leaves.**

- C1. v5 section 3, the conversation opened when none is named: chosen as today, among the conversations that are not hidden (section 3).
- C2. v5 section 3, the `conversations` request, and v5 section 5, the `/conversations` chooser: without the new member the listing leaves hidden conversations out; the chooser gains three keys (sections 3 and 4).
- C3. v21 section 2, "A name selects a conversation": a hidden conversation is not eligible by its name (section 3).
- C4. v21 section 3: without the new member, which workspaces are listed and what their numbers count; the guarantees of a listing followed to its end; and "It has no filter and no shortcut", which gains one key (sections 3 and 4).
- Left as they are: how long the journal keeps a conversation, and history; what a workspace is, how two are compared, and the checks of a workspace at a submit and at an opening; matching by a full id and by a prefix of an id; every key the chooser and the list of workspaces have today.

## 2. Hidden

**What it is.** A conversation is hidden or it is not. It is not hidden until it is hidden, and it can be shown again at any time. Being hidden changes four things and no other: which lists it appears in, what the lists of workspaces count, whether its name selects it, and whether it is the conversation opened when none is named. Its turns, its name, its workspace and everything in the journal about it are as they were, and it can still be opened by its id and continued.

**It is never used for a model.** The engine does not read whether a conversation is hidden when it renders the history document, a request to any participant, a candidate, a tool result or the manifest, or when it computes any hash.

**Members of the new requests.** For `conversation_hidden` and `workspace_hidden`, and for `include_hidden` on the two listing requests, a member is found as v21 section 2, "Which member is the name", finds `name`: from the request's own bytes, the key compared exactly after its JSON escapes are read, a key that differs in case ignored. A body with more than one member of one of these exact keys, however each is spelled, is `error{code: "bad_request"}`.

**The request for one conversation.** `conversation_hidden{id, hidden?}`, one request for reading and for setting.

- `id` is a full conversation id, with the rules v21 gives the `id` of `conversation_name`: a prefix or an unknown id is `not_found`; a body with no `id`, or with one that is null or not a string, is `bad_request`.
- With no `hidden` member the request reads. With one it sets. `hidden` is JSON `true` or `false`; anything else, null included, is `bad_request`.
- The reply to both is `{id, hidden, seq}`: the id; whether the conversation is hidden now; and `seq`, the number of the newest change of it in the journal, or 0 when it was never changed. `seq` rises with every change of that conversation and never repeats. It is not comparable with the `seq` of a name.
- A request that sets carries a request id that is not empty, and one without is refused as v21 refuses a change of name without one: with a `bad_request` that names no request, as soon as the frame is seen to hold a `hidden` member.
- A request that sets is judged in this order, and the first refusal is the answer: the request id; `stopping`; the body's `id`, `bad_request`; the conversation, `not_found`; the `hidden` member, `bad_request`; the size of the reply, `frame`.
- Setting what is already so succeeds, stores nothing, and returns the current `seq`.
- The comparison with the current state, the sizing of the reply and the writing of the row are one journal transaction. The engine sizes the whole reply the request would get, its request id and the line end included, with the `seq` the row would have, or the current one where nothing would be stored; a reply that does not fit the frame bound is refused `frame` and nothing is stored. Where that error does not fit either, the engine closes the connection and sends nothing, and nothing is stored. So a refusal that answers the request means nothing was stored.
- It is accepted while a turn or an apply is running, in that conversation or another, and in every state of the run in which `conversations` is answered. Once the engine is `stopping`, a request that sets is refused `stopping`; a read is answered for as long as `conversations` is.
- A client that sent a change and had no reply of its own does not know the outcome, as v21 section 2, "When it is accepted", says of a name, and does not send it again by itself.

**A workspace at once.** `workspace_hidden{workspace, hidden}` sets every conversation whose recorded workspace is now `workspace`.

- Both members are required. `workspace` is a string that is not empty, or JSON null. A string is compared with the recorded workspace byte for byte, as v21 compares two workspaces; it is not trimmed and is under no rule of a name's text. Null stands for the conversations that have no workspace, and only an explicit null does: an absent member is `bad_request`, and so is the empty string, which elsewhere in the engine stands for "no workspace" and is not allowed to do so here. `hidden` is JSON `true` or `false`.
- The `workspace` string is taken from the member's own bytes and must decode without loss: one that the decoding would repair, an escape of half a surrogate pair for one, or bytes that are not UTF-8 in a frame the framing let through, is `bad_request` at the step for `workspace` below, and is never repaired and then matched. U+FFFD written as itself or as `\ufffd` is an ordinary character and matches a workspace recorded with it. A frame the framing refuses as malformed is refused there, as today, before any of this.
- It is judged in this order: the request id, which must not be empty, refused as above; `stopping`; `workspace`, `bad_request`; `hidden`, `bad_request`; the size of the reply, `frame`.
- The reply is `{workspace, hidden, changed}`: the two values as sent, and how many conversations a row was stored for. A conversation already in the state asked for gets no row and is not counted. A workspace that no conversation has is `changed: 0` and a success.
- Which conversations are in the workspace, the comparison of each with its current state, the count, the sizing of the reply with that count, and the writing of the rows are one journal transaction: every row or none. A reply that does not fit is refused `frame` and nothing is stored, as above.
- It is a change to the conversations that are in the workspace in that transaction, and not a mark on the workspace. A conversation created in that workspace afterwards, or that adopts it afterwards, is not hidden.

**In the journal.** A table `conversation_hidden{conversation_id, hidden, set_at, seq}`, one row per change, never updated or deleted. A conversation is hidden when its newest row says so, and is not when it has no row. Newest is by `seq`, a whole number that only rises, as in v21's table of names, and not by `set_at`: equal times or a clock set back do not bring an older state back, and the order is the same after the journal is closed and opened again. The table is added by a migration that touches no existing table or row.

**A submit shows it again.** A submit that is newly admitted to a conversation that is hidden stores, in the transaction that admits it, a row that makes it not hidden. Whether the conversation is hidden is read in that transaction, beside the adoption of a workspace, and not before it. So of a hiding and an admitted submit, the one whose transaction commits last decides, and a `workspace_hidden` changes the conversations that are in the workspace at its own transaction.

- A submit that is refused stores no row.
- A submit that is answered from an earlier one of the same `submission_id` admits nothing and stores no row: if the conversation was hidden after that earlier submit, it stays hidden.
- A submit that creates its conversation stores no row.
- Nothing else shows a conversation again by itself: not opening it, not reading it, not naming it.

A conversation that is hidden while a turn runs in it keeps its turn. A client that then detaches does not come back to it by default; its id still opens it.

## 3. What a hidden conversation is left out of

**`include_hidden`.** `conversations` and `workspaces` each gain the member. Absent and `false` are the same: the default listing. `true` is the inclusive listing. Any other value, null included, is `bad_request`.

**Cursors.** A cursor belongs to the kind of listing it was given in. A cursor from a default listing sent with `include_hidden: true`, and one from an inclusive listing sent without, is `bad_request`; a client that changes kind starts from the first page. A cursor from before this delta is a default one and continues as before.

**`conversations`, the default listing.** Hidden conversations are not items and no item carries `hidden`. Whether a conversation is hidden is read in the committed state each page is made from, with the page's other live values; the order of the walk is as today, by the activity it pins at its first page. Hidden conversations are left out before `limit` is applied and before the engine decides whether more remain, and the cursor is a position in the order, not a reference to an item that must still be listed. For a listing followed to its end without an error: a conversation that is in the listing's scope and not hidden for the whole of it is returned exactly once; one that is hidden before its page is made, or shown after its position has been passed, may be missed. A submit between pages can show a conversation again without moving its place in the pinned order.

**`conversations`, the inclusive listing.** Every conversation is listed, in the order and under the guarantees of before this delta, and each item carries `hidden`, a boolean, except as follows. For an item that, alone on its page, does not fit the frame bound with both `name` and `hidden`, the engine tries, on the whole reply as v21 measures it, the item with `name` and without `hidden`, then with `hidden` and without `name`, then with neither, and sends the first that fits; if none fits, the reply is `frame` as today. A member is left out only for an item alone on its page, never to put another item on a page. So in an inclusive listing a missing `hidden` means "this list does not say", not `false`, and a client that needs the state of such a row reads `conversation_hidden`. v21's rule for `name` in the default listing is unchanged.

**`workspaces`, the default listing.** A workspace is an item only if at least one of its conversations is not hidden, and `conversations`, `last_submitted_at` and `running` are of those that are not hidden. So a listed workspace can show `running: false` while a turn runs in a hidden conversation of it; the status line, which is not made from this list, still shows that turn. Order, pages and the one committed state per page are as v21 has them. v21's guarantees are replaced, for this listing, by these: a workspace that has a conversation that is not hidden for the whole of the listing is returned exactly once; any workspace, and not only the null entry, can lose counted conversations or cease to be an item while the listing is under way, by a hiding; one that becomes an item while it is under way is returned once or not at all; and it is no longer promised that every conversation that existed and was not hidden when the listing began is counted. A cursor whose workspace has ceased to be an item continues from its place.

**`workspaces`, the inclusive listing.** As v21 has it, over every conversation, with v21's guarantees, and each item gains `hidden_conversations`, how many of its conversations are hidden. The member is on every item: it is part of each item v21's longest fitting run is measured with, so it can shorten a page. v21's rule is otherwise unchanged: with items remaining, the reply is `frame` only where no run of one item or more, up to `limit`, fits, a longer run being able to fit where a shorter does not; and the rule for the empty reply is v21's.

**`conversation_select`.** A hidden conversation is not eligible by its name. Nothing else of v21's rule changes: a full id is matched first, to a hidden conversation as to any; every conversation whose id begins with the text is a candidate, hidden or not; and more than one distinct conversation found is `ambiguous`. So a prefix shared by a hidden id and another id is still `ambiguous`, and a prefix that only a hidden id begins with is `ambiguous` where the same text is the eligible name of another conversation. Hiding a conversation gives its name back to selection for the others of its workspace.

**The conversation opened when none is named.** v5 section 3's choice is made as it is today, with every rule it has, among the conversations that are not hidden: the client's listing for it is the default one. Where none qualifies the client starts as it does today where none does.

**Opening by an id or a text.** A hidden conversation is found by `conversation{id}` and by every request that takes a conversation's id. A match is not an opening: what follows the match can fail as it can today. A client on a connection that has this delta's feature makes every walk of the list that checks a conversation's workspace before opening it with `include_hidden: true` on every page, or it would not find a hidden one: at start with `--conversation`, for `/switch`, and for a row chosen in the conversation list, which v21 opens by the direct path, with no `conversation_select`. The checks themselves are unchanged: a conversation with no workspace is allowed, one of another workspace refused. Opening a hidden conversation does not show it again.

## 4. The clients

**TUI: `/hide` and `/unhide`.**

- `/hide` hides the open conversation. Before the first submit there is nothing to hide, and the TUI says so and sends nothing.
- `/hide` is not sent while a submit this TUI sent to that conversation has no outcome: neither its reply nor its turn has been seen, so it could still be admitted, after the hiding, and show the conversation again once the TUI had left it. The TUI says why and does not hold the `/hide` to send later: when the submit has its outcome the operator enters `/hide` again. A submit has its outcome when its own reply is handled, when its turn is seen, or when the client library reports that it was never sent and cannot be. One that may have been sent and has neither reply nor turn keeps `/hide` unavailable for that conversation in this TUI, through a reconnection and through leaving the conversation and opening it again, since it can still be admitted; the TUI then says that this can last, and that `x` in the conversation list and `syndic hide` hide a conversation without moving the chat, and that a submit admitted late shows it again all the same.
- From sending `/hide` until it has decided whether that `/hide` leaves the conversation, the time of any read made to reconcile it included, the TUI keeps a draft as typed and does not submit from that conversation as opened; it says why. It has decided when it leaves, when it stays, and when it reports the outcome as not known: after that the draft can be submitted under the ordinary rules, and a later read of the state does not take that back. It never holds a prompt to send later by itself.
- On a reply that says the conversation is hidden, the TUI leaves the conversation as `/new` does: the screen holds an empty conversation that the next submit creates. The notice names the id that was hidden, so that it can be opened again with `/switch`, and says of a turn or an apply still running there that it runs on. Leaving it ends the steps of undo, as any change of conversation does, and keeps the input history.
- The TUI leaves only the opening that sent the request, and only on the connection that sent it. If the operator has gone to another conversation, or gone and come back to the same one, or the TUI has begun to reconnect, the reply, or the answer of a reconciling read, changes nothing on screen but the notice. A reply handled after a reconnection began is still a known outcome, a success or a refusal: it is reported as that and is not treated as a change with no answer.
- If, when the reply to `/hide` is handled, a change by this TUI that would show the same conversation has no outcome yet, an `/unhide` or an `x` on its row, the TUI does not leave yet. When that change has its outcome: a success with a higher `seq` keeps the chat; a refusal is followed by the reconciling read below; and an outcome that is not known keeps the chat, and the TUI says why.
- The TUI keeps, for each conversation id, the highest `seq` it has seen in a reply of `conversation_hidden`, to a change or to a read, whether or not that conversation is open and whether or not what the reply was read for is still on screen. They are of one connection: another engine, and another journal, can be behind the socket after a reconnection, and the numbers of two journals say nothing of each other. So the TUI forgets them when it begins to reconnect, and an answer that arrived on an earlier connection and is handled after that is not counted in them and sets no mark: where it answers a change it is still that change's known outcome, a success or a refusal, and is reported as that. A reply whose `seq` is lower than that is of a state already replaced: it does not clear the screen and does not change a mark, and its notice does not say the conversation is hidden now.
- A reply to a submit, an item of a list and a reply to `workspace_hidden` carry no `seq`, and the TUI does not make one up or take the order of arrival for the order of commits. So some things it may see between sending `/hide` and acting on the reply are in conflict with leaving: a turn admitted in that conversation; the conversation as an item of a default listing; the conversation as an item of an inclusive listing with `hidden: false`. Seen means handled by the TUI in that time, from whatever read: a walk of the list for the chooser or for a workspace check, or a read of a row; one that began before `/hide` was sent; and one whose rows are not drawn because the list has since closed or changed. What is not drawn is still seen. If it saw one, it reads `conversation_hidden` before it leaves. When that read is answered, the rules above are applied to it: the opening must still be the one that sent the request, and the answer's `seq` must not be lower than the highest seen. It leaves only if the answer says hidden. If the answer says not hidden it stays and does not say the conversation is hidden. If the read fails it stays and says so. If another such thing was seen while the read was under way, that read does not allow leaving: the TUI stays and says why. With no event for hiding, a client cannot react to a change it has not seen; that is a stated limit.
- A refusal leaves the conversation open, with a notice.
- A `/hide` or `/unhide` with no answer is handled as v21 section 2, "A change with no answer", handles a name: the three outcomes the client library reports are kept apart; a change that may have been sent is reported as not known and as one that may still take effect, and is not sent again; after the TUI is connected again it reads the state if the new connection's `hello` has the feature, and says it could not read it if not. A read that then finds the conversation hidden does not make the TUI leave it, and is not taken as proof that the request ran. A reconnection that finds the open conversation hidden for any cause does not leave it either.
- `/unhide` shows the open conversation again and keeps it open. Before the first submit it sends nothing. On a conversation that is not hidden it is a success that stores nothing.

**TUI: the conversation list.** It shows the default listing. Two keys are added, each a single character that is not pasted, each only while the filter does not have the keyboard, where `n` and `/` are read today; while the filter has it, both are text of the filter, as v19 section 4 requires. A third key makes them usable with a filter: today nothing takes the keyboard from the filter but closing the list, so `Tab`, which the filter ignores today, gives the keyboard back to the list with the filter's text and the selection kept, and `/` gives it to the filter again with its text kept. `Tab` is the list's own and needs no feature of the engine. `Esc` and `Enter` do what they do today in both states. v19's check of an armed detach comes first, as for every key of the chooser.

- `h` changes between the default and the inclusive listing. The list is read again from its first page; until that read is complete the list shows that it is loading, or the error of the read, and never the rows of the other kind. The filter is kept, and so is the selected row if it is still listed.
- `x`, in the inclusive listing, hides the selected row's conversation if it is not hidden and shows it if it is. With no row selected, with a row of another directory, which stays dimmed and not selectable, with a row whose state is not known, or while a read of the list is under way, it does nothing. On the reply the list is read again. The chat is left in place, also where the row is the open conversation: O4 is about `/hide`.
- In the inclusive listing a hidden row is marked. A row sent without `hidden` is read with `conversation_hidden`; until that answers, or if it fails, the row carries a mark for not known and the TUI says so. The mark is not text the filter matches.
- `Enter` on a hidden row opens it, by v21's direct path and with the inclusive walk of section 3, and does not show it again.
- Every reading of the list has a number: a new one at each opening, at each change of kind and at each reading again, so two readings of one opening and one kind differ. A reading is the walk of the pages and the reads of the rows sent without `hidden` that the walk calls for; those reads carry their reading's number and do not make it or each other out of date. What a reading brings is drawn only if its number is the current one. A current reading that fails shows its error and no row of an older one; a read of a row that fails leaves that row not known and `x` without effect on it.
- Not drawing is not unseeing. Whatever a reading brings, current or not, still counts for the highest `seq` and for what was seen while a `/hide` is pending, above.
- A read of a row, in the current reading, sets that row's mark from its answer, unless the answer's `seq` is lower than the highest seen for that conversation, and does not cause the list to be read again.
- Any other answer of `conversation_hidden` on the current connection that raises the highest `seq` of a conversation, the answer of a read of an earlier reading and of a reconciling read included, makes the list that is open now read again from its first page, also where that list is still loading: what it shows, or is about to show, may be older than what the TUI has just learned.
- The reply to a change is not a read and is never dropped, whatever has become of the list that sent it. It is counted in the highest `seq`; a refusal is reported as a refusal; and a success makes the list that is open now read again from its first page in the kind it has now. It does not open a list that was closed or change its kind. A success of `/hide` or `/unhide` from the chat does the same to an open list. So a reading under way when a change succeeds is out of date and cannot bring back the earlier mark or membership.
- An `x` with no answer is handled as `/hide` with none: the three outcomes the client library reports are kept apart, a change that may have been sent is reported as not known and as one that may still take effect, and it is not sent again. After the TUI is connected again a list that is open is read again if the new `hello` has the feature, and the TUI says it could not be refreshed if not. Reading again shows the state and not whether that request ran. Nothing of this moves the chat.
- The list's hint line and `/help` name the three keys.

**TUI: `/workspaces`.** It shows the default listing. `h` changes it to the inclusive one and back, read again from the first page as above, and in the inclusive one each row shows the count of hidden conversations where it is not zero. The list stays read-only and gains no other key; `n` and `x` do nothing in it. Its hint line and `/help` name the key.

**Command line: the commands.** `syndic hide` and `syndic unhide` each take exactly one target: one positional operand that is not empty, or `--workspace <dir>` with a value that is not empty, or `--no-workspace`. None, more than one, or an empty value is a usage error, and nothing is sent.

- `syndic hide <selector>` resolves the text with `conversation_select` and the current directory, and sends `conversation_hidden` to the id that returns. It reads no conversation and walks no list, so an id or a prefix reaches a conversation of another workspace. If the current directory cannot be had, it says so and sends nothing. The same if the current directory's path is not valid UTF-8: the request's encoding would replace its bytes, the lookup would then be made in another directory's name, and a conversation of that directory could be hidden by its name; so the command refuses before the lookup, with exit code 1. v21's rule for such bytes is for selector text and is unchanged.
- `syndic unhide <id>` takes a full id or a prefix of one and no name, since a hidden conversation has no eligible name and `conversation_select` could match another conversation's. It resolves the text with today's `conversation{id}` read, which matches ids only, and sends `conversation_hidden` to the full id that read returns. That read is not paged and can fail `frame`; on any failure of it nothing further is sent.
- `--workspace <dir>` sends `workspace_hidden` with the text as given: it is not made absolute, cleaned, followed through links or required to exist, since a workspace whose directory is gone is what this is for. So `.` matches only a workspace recorded as `.`. A value that is not valid UTF-8 cannot be sent as given, since the request's encoding would replace its bytes and the text could then be another workspace's; it is a usage error and nothing is sent. v21's repair of such bytes is for a selector and not for this. `--no-workspace` sends null. Neither needs a current directory. Each prints the count the reply gave.
- `syndic conversations --hidden` lists inclusively, in the scope the command has without it, the current directory or with `--all` every one, and marks each hidden row. For a row sent without `hidden` it reads `conversation_hidden`; if that read fails the command reports a failure of the listing and does not print the row as not hidden.
- `syndic workspaces --hidden` lists inclusively and prints, after the number of conversations, `, <n> hidden` where the count is not zero; the line is otherwise v21's.

**Command line: exit codes and output.** 0 for a success, a count of 0 included. 2 for a usage error, for an engine without the feature, and for `not_found` and `ambiguous`. 1 for any other refusal or failure, of the engine, of framing or local, and for an outcome that is not known. A refusal that answers the request is reported as that refusal. A change that may have been sent and had no reply is reported on the error stream as not known and as one that may still take effect; the command does not connect again, does not send again, and prints no count it did not receive.

## 5. Discovery and compatibility

The reply to `hello` gains the feature name `conversation_hidden` when the engine has the two requests, the `include_hidden` member and the rule for a submit. An engine with it has `conversation_names`, `conversation_select` and `workspaces`.

A client gates on that name only what is new here: `/hide`, `/unhide`, the keys `h` and `x`, the two commands and the two `--hidden` flags. Without the name it sends none of these and says that the engine does not support hiding. Everything of before this delta, `/workspaces`, `syndic workspaces` and the listing and opening of conversations among it, is used as before against an engine that has v21 and not this.

A client from before this delta, against an engine with it: its listings are default ones, so it shows no hidden conversation and opens none by default. Asked to open a hidden one by id, each path is its own. `syndic --conversation`, after a read by id that succeeds, walks the default listing, does not find the conversation, reports it as unknown and ends with exit code 2. `/switch` in such a TUI reports it as not listed. Either can fail earlier, at the read. `syndic run --conversation` reads by id and walks no list, and may submit; that submit, if newly admitted, shows the conversation again.

An engine with this delta on which nothing has been hidden answers the requests of before as before, with these exceptions: `hello` carries one feature name more; and where a client sends more requests on a connection, request ids are longer and v21's "One request more on the connection" applies. With the same request id and the same turns, the reply to `conversation{id}` is the same bytes.

The journal gains one table. No existing table or row changes. History, hashes and the manifest are unchanged.

## 6. Acceptance

Each line is a fixture or a group of them.

**Members.**

- For `conversation_hidden`, `workspace_hidden` and `include_hidden` on both listings: the key written with a JSON escape is the member; a key differing in case is ignored; two members of the key, one of them written with an escape, are `bad_request`.
- `hidden` and `include_hidden` given as null, a number, a string, an array or an object are each `bad_request`.

**The request for one conversation.**

- A read of a conversation never changed returns `{id, hidden: false, seq: 0}`; after a change to hidden, `hidden: true` and that row's `seq`; after a change back, `hidden: false` and a higher `seq`.
- Setting what is already so returns the current `seq` and adds no row, for each state and for a conversation with no row.
- Two identical changes sent at once store one row.
- The order of refusals, each shown by a request with two faults that takes the earlier one: two `hidden` members while the engine is `stopping`, `stopping`; no request id against `stopping`; `stopping` against a bad `id`; a bad `id` form against a bad `hidden`; an unknown conversation against a bad `hidden`; a bad `hidden` against a reply that would not fit.
- A change whose reply exactly fits is stored; one byte more of request id and it is refused `frame` and nothing is stored; the same for a change that would store nothing; a request id so long that `frame` does not fit either closes the connection and nothing is stored.
- A change is accepted while a turn runs in that conversation, while one runs in another and while an apply runs, and the turn's outcome and bytes are as without it. A read is answered while the engine is `stopping`; a change is refused.
- Rows with equal `set_at`, and a newer row with an earlier `set_at`: the state is that of the highest `seq`, also after the journal is closed and opened again.

**A workspace at once.**

- Three conversations in a workspace, one hidden: `hidden: true` returns `changed: 2` and all three read hidden; the same request again returns `changed: 0` and adds no row.
- `workspace: null` changes the conversations with no workspace and no other. A workspace no conversation has returns `changed: 0`.
- An absent `workspace`, the empty string, a number; an absent `hidden`: each `bad_request`, nothing stored.
- `"workspace":"/tmp/\ud800"`, with conversations recorded in `/tmp/` followed by U+FFFD: `bad_request`, and none of them changed; while the engine is `stopping`, `stopping`; with a bad `hidden` as well, `bad_request` for the workspace. `"workspace":"/tmp/\ufffd"` and the same with the character written as itself: those conversations are changed. A workspace text with spaces at its ends matches only a workspace recorded with them.
- The order of refusals, by pairs of faults as above: request id, `stopping`, `workspace`, `hidden`, the reply's size. A reply that exactly fits, and one that does not, as above.
- A fault injected after the first row is written leaves no conversation changed.
- A `workspace_hidden` and a `conversation_hidden` for one of its conversations, sent at once in either order, leave the state the later transaction set, and no conversation half changed.
- A conversation created in the workspace after the request, and one that adopts it after, is not hidden, and the default `workspaces` lists the workspace for it with a count of one.

**A submit.**

- A submit newly admitted to a hidden conversation leaves it not hidden with one new row, in the admitting transaction: a fault injected there leaves the conversation hidden and no turn.
- A refused submit leaves it hidden and adds no row. A submit to a conversation that is not hidden, and one that creates its conversation, adds no row.
- A submit is admitted, the conversation is hidden, and the same `submission_id` is sent again: the earlier reply is returned, the conversation stays hidden, no row is added.
- A hide and an admitted submit in each order of commit: hide then submit leaves it not hidden; submit then hide leaves it hidden.
- A hidden conversation with no workspace, a `workspace_hidden{hidden: true}` for a directory, and a submit by which that conversation adopts the directory; the adoption and the showing are of one transaction. The submit commits first: the conversation adopts and is shown, and the hiding then counts it and leaves it hidden. The hiding commits first: it does not touch the conversation, and the submit then adopts and shows it.
- Opening, reading and naming a hidden conversation each leave it hidden.

**The lists.**

- Default `conversations`: no hidden item, no `hidden` member; with five conversations of which two are hidden and `limit: 2`, the pages hold two and one, and the first carries a cursor.
- Inclusive `conversations`: every conversation, each with `hidden` but where the rule for an item alone on its page leaves it out, below.
- A cursor of each kind sent with the other is `bad_request`; a cursor made by an engine from before this delta continues a default listing.
- Between two pages of a default listing: a conversation not yet reached is hidden and is not returned; one already returned is hidden and the walk continues from its place; one behind the cursor is shown and is not returned; a conversation is shown by a submit and keeps its place in the order.
- An inclusive item alone on its page for which only `name` fits, one for which only `hidden` fits, one for which both fit singly and not together (sent with `name`), one for which neither fits (sent bare), and one whose bare form does not fit (`frame`); the same with a cursor to be carried. No member is dropped from an item that shares a page.
- Default `workspaces`: a workspace all of whose conversations are hidden is not an item; one with some hidden has its three numbers from the others alone, shown where the hidden one has the latest submit and the running turn.
- Inclusive `workspaces`: v21's items with `hidden_conversations` on each; a page that the added member shortens by one item; a position at which the first item with its cursor does not fit and a longer run does, returned; and one at which no run up to `limit` fits, `frame`.
- Between two pages of a default `workspaces`: the workspace the cursor names ceases to be an item and the walk continues; a workspace ahead ceases to be one and is not returned; one behind becomes one again by a submit and is not returned; one ahead does and is returned once.

**Selection, the default and opening.**

- `conversation_select` with the name of a hidden conversation does not return it; with its full id it does; with a prefix only its id begins with, and that is no eligible name, it does.
- A prefix only a hidden id begins with that is also another conversation's eligible name: `ambiguous`. A prefix shared by a hidden id and another id: `ambiguous`.
- Two conversations of one workspace with one name, one hidden: the name selects the other, where before the hiding it was `ambiguous`.
- In a workspace whose latest submit is to a hidden conversation, the conversation opened when none is named is the one v5 would choose among the others; where all are hidden the client starts as in a workspace with none; a conversation with no workspace is not opened by default, as today.
- `syndic --conversation` and `/switch`, each to a hidden conversation that the inclusive listing reaches only on its second page: opened, every page of the walk carrying `include_hidden: true`, and the conversation still hidden afterwards. The same to a hidden conversation with no workspace, opened; of another workspace, refused; with the read failing; with the walk failing.

**The TUI.**

- `/hide`: the request; on the reply an empty conversation, a notice with the hidden id; the next submit creates a new conversation. The steps of undo are gone and the input history is kept.
- `/hide` while a turn runs there, and while an apply runs there: each runs on and the notice says so.
- `/hide`, then a prompt entered before the reply: the draft is kept, nothing is submitted, the TUI says why; after the reply the draft is in the empty conversation's input and is not sent by itself.
- `/hide`, then a switch to another conversation before the reply; and `/hide`, a switch away and back to the same id before the reply: the screen stays, the notice is shown.
- `/hide` then `/unhide` whose replies arrive in the other order: the hide's reply, of the lower `seq`, does not clear the screen and does not say the conversation is hidden now.
- `/hide`, then a turn admitted in that conversation by another client before the reply: the TUI reads the state; hidden, it leaves; not hidden, it stays; the read failing, it stays and says so.
- `/hide` entered while a submit this TUI sent to the conversation has neither a reply nor a turn seen: no request is sent, the chat stays, the TUI says why; when the submit has its outcome no `/hide` goes out by itself, and `/hide` entered again is sent.
- A submit that may have been sent, with no reply: `/hide` stays unavailable after a reconnection, with the feature and without, and after leaving and opening the conversation again, and the TUI names `x` and `syndic hide`; its turn then seen, `/hide` is sent. A submit the library reports never sent does not block `/hide`.
- `/hide` reported as not known: the prompt hold ends and the draft can be submitted; the read after reconnection reports the state and neither renews the hold nor sends the draft.
- A success of `/hide`, and the answer of a reconciling read saying hidden, each handled after the TUI began to reconnect and before the opening changed: the chat stays, the outcome is reported as known, and no read for a change with no answer is made.
- `/hide` commits, then `/unhide` by this TUI commits, and the hide's reply is handled first: the chat stays until the show's outcome; on its success it stays. The same with the show refused: the reconciling read, and the TUI leaves if it says hidden. The same with the show having no answer: it stays and says why. The same with the show being `x` on the open conversation's row.
- A `/hide` success of `seq` 1 is held; another client shows the conversation; a read of its row for a list answers `hidden: false` with `seq` 2, and in a second case a page of a default listing has the conversation; the list is closed before either is handled; the success is let through: in the first case it is of a state replaced and the chat stays; in the second the reconciling read is made.
- Two rows sent without `hidden` in one reading, their reads answering one after the other: both marks are set, the list is not read again, and neither answer is dropped.
- An inclusive reading starts the read of a row; `h`, and the default list shows the conversation; another client hides it; the earlier read answers `hidden: true`: nothing of it is drawn, and the default list is read again and no longer has the row. The same with the answer arriving while the default list is still loading.
- An answer of `seq` 100 arrives on a connection and is not yet handled; the TUI reconnects, to an engine whose journal has that conversation at `seq` 2; the old answer is handled, and a read on the new connection answers `seq` 2: the new answer sets the mark and the old one sets none. Once with the old answer that of a read, once that of a change, which is reported as its known outcome.
- `/hide` commits and its reply is held; another client shows the conversation again; the TUI reads a default listing that has it, and in a second case an inclusive one with `hidden: false`; the reply is let through: the TUI reads the state and stays, and does not say the conversation is hidden. The same with that read failing: it stays and says so. The same with a second conflicting listing read while the reconciling read is under way and that read answering hidden: it stays and says why. While any of these reads is under way a prompt is not submitted.
- `/hide` refused; `/hide` with a matched reply handled after the TUI began to reconnect, a success and a refusal; `/hide` that may have been sent with no reply, against a new connection with the feature and one without: none is sent again, the conversation stays open in the last three, and the notices are as section 4 says.
- A reconnection that finds the open conversation hidden: it stays open.
- `/hide` and `/unhide` before the first submit send nothing. `/unhide` on a conversation that is not hidden succeeds and stores nothing; on a hidden one opened by id it shows it again and keeps it open.
- The chooser: `h` reads the inclusive listing from the first page, shows loading and never rows of the other kind, keeps the filter and the selection; `h` again returns. `x` on a row hides it, and on a hidden row shows it, and the list is read again; on the open conversation's row the chat stays. `x` with no row, on a row of another directory, on a row whose state is not known, during a read, and in the default listing: nothing sent.
- Against an engine without the feature, `Tab` and `/` work as here. With a filter typed, `Tab`: the filter's text and the selection are kept and the list has the keyboard; `h` then reads the other kind with the filter kept, `x` acts on the selected row, and `/` returns the keyboard to the filter with its text. All through the chooser's own key handler.
- In the inclusive list, `x` on a hidden row and then `h` before the reply: the default list is read; the reply arrives; the list is read again from its first page, in the default kind, and has the row. The same with the list closed before the reply: no list opens, and the outcome is in a notice.
- A walk of the list, and a read of one row, each sampling a conversation while it is hidden; `/unhide` from the chat then succeeds; the earlier read completes: it is dropped, and the list shows the row not hidden. Two `x` on two rows whose readings-again overlap: only the later reading is shown.
- A current reading that fails after an older one succeeded: the error, and no row.
- `x` refused, with the list since closed: reported as a refusal. `x` that may have been sent, with no reply: not known, not sent again; after reconnection the open list is read again where the new `hello` has the feature, and the TUI says it could not be refreshed where not; the chat does not move.
- `Enter` on a hidden row whose workspace walk reaches it on a later page: every page inclusive, no `conversation_select`, opened, still hidden.
- With the filter holding the keyboard, `h` and `x` are added to the filter and nothing else happens; `n`, `/`, the arrow keys, `Enter`, `Esc` and the armed detach are as before.
- A row sent without `hidden`: marked not known until its read answers, then marked by the answer; the read failing, the mark stays and the TUI says so. The filter text `hidden` does not match a row by its mark.
- A read of the list that completes after the list was closed, after it was opened again, and after `h`: dropped.
- `/workspaces`: `h` and back, the counts shown; `n` and `x` do nothing; over a draft with steps of undo, the draft and its steps are as v21 leaves them.
- Against an engine with v21 and without this feature: `/hide`, `/unhide`, `h` and `x` each say hiding is not supported and send nothing; `/workspaces`, the chooser and opening work as in v21.

**The command line.**

- `syndic hide` by name, by full id, by prefix, and by an id of another workspace; with the current directory removed, nothing sent.
- `syndic hide <name>` run in a directory whose path has a byte that is not UTF-8, with a conversation of that name recorded in the directory whose path has U+FFFD in that byte's place: exit 1, no lookup and no change sent, and that conversation is not hidden.
- `syndic unhide` by full id and by prefix; with a text that is a name and no id or prefix, exit 2; with a prefix that is also another conversation's name, the conversation of the prefix; with a read that fails `frame`, exit 1 and no change sent.
- `--workspace` with a value that is not valid UTF-8, against a recorded workspace that holds U+FFFD where the value has its bad bytes: exit 2, nothing sent, for `hide` and `unhide`; the value with a literal U+FFFD matches that workspace.
- `--workspace` for a directory that does not exist; `--workspace .` against a workspace recorded by its absolute path, `changed: 0`; `--no-workspace`; each for `hide` and `unhide`, with the count printed.
- No target, two targets, `--workspace ""`: exit 2, nothing sent.
- A refusal that answers the request: reported as itself, exit by section 4. A change sent whose reply is lost: exit 1, the not-known text on the error stream, no count, no second connection.
- `syndic conversations --hidden` with and without `--all`; a row sent without `hidden` and its read; that read failing, a failure. `syndic workspaces --hidden` with a zero and a non-zero count. Without the flags neither prints a hidden conversation.
- Each command against an engine without the feature: exit 2, nothing new sent; `syndic conversations` and `syndic workspaces` without `--hidden` work.

**Nothing for a model, and compatibility.**

- Two journals that differ only in the rows of `conversation_hidden`, every other input and every generated delimiter held the same: the same bytes for every participant, the same candidates and tool results as rendered, the same history document, manifest, `context_hash` and every other hash the design promises, and the same outcome of the turn.
- A client from before this delta: its three paths to a hidden conversation by id, as section 5 says of each.
- The migration adds the table and leaves every existing table and row as it was. With the same request id and turns, `conversation{id}` returns the same bytes as an engine from before this delta.

## 7. Left out

- Deleting a conversation, a turn or a workspace from the journal.
- Hiding by a rule: by age, or because a directory no longer exists. The engine does not look at the filesystem for this any more than v21's list does.
- A mark on a workspace that would hide conversations created in it later.
- An event to other clients when a conversation is hidden or shown.
- Hiding from the transcript, the journal's own tools or `syndic` commands that take an id.

## 8. Settled by the operator

On December 7, 2026 the operator settled the five choices revision 1 left open.

- O1. A submit to a hidden conversation shows it again. Not taken: that it stays hidden until `/unhide`.
- O2. Hiding a workspace hides the conversations it has now, and a later conversation there brings the workspace back into the list. Not taken: a lasting mark on the workspace.
- O3. A hidden conversation gives up its name for selection and keeps its id. Not taken: that its name still selects it.
- O4. `/hide` leaves the screen on an empty conversation, as `/new` does. Revision 1 proposed that the hidden conversation stay open; the operator chose the other.
- O5. There is no command that hides every workspace whose directory is gone. Not taken: a command line that tests each directory.

The keys `h` and `x` of section 4 are the author's choice between the two pairs the reviewers proposed (section 9); the operator was told of the choice on December 7, 2026 and did not object. Put to the operator on December 7, 2026 and not answered when this revision was written: `Tab`, added in revision 4.

## 9. Record of review

**Revision 1, December 6, 2026.** Not sent for review.

**Revision 2, December 7, 2026.** 17,746 bytes, SHA-256 `8f8ca9c7…72d8db8a`. Blocked by Codex against `ab3652a`, three required changes, and by syndic, nine. Neither reopened a choice of section 8. Taken, by subject:

- The ratified rules this replaces, named, and the count of members in the status line (syndic 1): section 1, C1 to C4, and the opening of section 2.
- `workspace_hidden` given its own members, order of refusals and transaction; members found by exact key; the empty workspace text refused; sizing and comparison in the transaction for both requests (Codex 1, syndic 2).
- A submit shows a conversation again only when newly admitted, read in the admitting transaction; a replayed and a creating submit store nothing (syndic 3, Codex's optional note).
- Pages: the state read per page, filtering before the limit, cursors bound to the kind of listing, the guarantees of each listing restated, `include_hidden`'s values, and the order in which members are left out of an item (Codex 2, syndic 4).
- Matching kept apart from opening; the walks made inclusively on every page (syndic 5, Codex's optional note on prefixes).
- The keys, settled here (Codex 3, syndic 6). The reviewers differ: Codex proposed `h` and `x`, read where `n` and `/` are; syndic proposed `Alt+V` and `Alt+H`, read in the filter too. This revision takes Codex's, because the chooser already reads single letters outside its filter and a chord with Alt is not delivered by every terminal as configured. The behaviour syndic asked for around the keys is taken.
- Replies, the screen and recovery in the TUI: the opening that sent the request, the highest `seq`, a turn admitted meanwhile, a draft while `/hide` is pending, and a change with no answer (syndic 7, Codex's optional note).
- The command line's targets, lookups, literal directory text, exit codes and output (syndic 8).
- Compatibility by path, the gate on the feature name narrowed to what is new, and the wider noninterference fixture (syndic 9).
- Syndic's optional notes: a conversation hidden while running and detached from; `/unhide` before the first submit and on one not hidden; the mark not being filter text; the two `seq` not comparable.

**Revision 3, December 7, 2026.** 39,208 bytes, SHA-256 `9caf2fc1…de1182ee`. Blocked by Codex against `33f7e2c`, two required changes, which held its three of round 1 closed and the keys workable; and by syndic, seven, which held its changes 1, 2, 8 and 9 closed. Taken:

- A listing seen in conflict with a pending `/hide` causes the same read as a turn seen admitted, and a second conflict during that read keeps the chat (Codex 1, syndic 1).
- `/hide` is not sent while a submit of this TUI to the conversation has no outcome (syndic 2).
- The reply to a change is never dropped; every reading of the list has its own number; `x` has `/hide`'s rules for a refusal and for no answer (Codex 2, syndic 3).
- `Tab` leaves the filter with its text kept, so that `h` and `x` can be used with one (syndic 4).
- The chooser's direct opening walks inclusively (syndic 5).
- Inclusive `workspaces` keeps v21's longest fitting run, and the fixtures follow; "each with `hidden`" is qualified (syndic 6, Codex's optional note).
- The adoption fixture, which had an order the transaction rule does not allow (syndic 7, Codex's optional note).
- Optional notes of syndic taken: the account of the keys in section 8; duplicate keys while stopping; `running: false` beside a hidden conversation's turn. Not taken: a note on the cursor's encoding, which is for the task.

**Revision 4, December 7, 2026.** 46,501 bytes, SHA-256 `22ecfca1…aebd22e3`. Approved by Codex against `33f7e2c`, with no required change. Blocked by syndic, which held its round-2 changes 4 to 7 closed, and required five:

1. What a read brings can be kept from the screen and must still be seen: section 4 says what "seen" takes in, that a reply of a read counts for the highest `seq` whether or not it is drawn, that the reads of rows belong to their reading, and that only the reply to a change causes a reading again.
2. When the block on `/hide` for an outstanding submit ends, and when the hold on a prompt ends.
3. A reply handled after a reconnection began does not leave the conversation, and is still a known outcome.
4. A show by this TUI that is pending when the hide's reply is handled: the TUI waits for its outcome.
5. A `--workspace` value that is not valid UTF-8 is refused.

Optional notes taken: `Tab` needs no feature; the highest `seq` is forgotten at a reconnection. Left for the task: the cursor's encoding and a duplicate-key fixture for `workspace_hidden`. Codex's two optional notes are for the task, and the second is taken in the outstanding-submit line.

**Revision 5, December 7, 2026.** 52,842 bytes, SHA-256 `31aa8638…eff61863`. Blocked by Codex against `33f7e2c`, which held syndic's changes 2 to 5 closed and required two. Syndic did not review it: Codex's block came first, and revision 6 answers it.

1. "Only the reply to a change causes a reading again" left a list stale where a read of an earlier reading showed a newer state. Any answer that raises the highest `seq`, but that of a row's read in the current reading, now reads the open list again.
2. Forgetting the highest `seq` at a reconnection did not keep an old connection's answer, handled later, from being counted against a new journal. The numbers are now of one connection, and an older connection's answer is counted in none and sets no mark.

Codex's optional notes are for the task.

**Revision 6, December 7, 2026.** 55,199 bytes, SHA-256 `34807f23…4881ec87`. Approved by Codex against `33f7e2c`, with no required change. Blocked by syndic, under the bar the packet of that round set for a required change, which held every earlier required change of both reviewers closed, and required two:

1. `syndic hide <selector>` sends the current directory as a workspace, and a path that is not valid UTF-8 would be repaired on the way and could name another directory. The command refuses before the lookup.
2. The `workspace` of `workspace_hidden` was found by its exact key and then decoded as any string, which can repair it. It must decode without loss, or the request is `bad_request`.

Optional notes of both reviewers are for the task.
