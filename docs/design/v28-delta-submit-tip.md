# v28 delta: binding a submit to the last turn of its conversation

Revision 10, DRAFT, dated December 20, 2026. Author: Fable. Revision 1 was blocked by Codex (three required changes) and by syndic (four), revision 2 by Codex (one) and by syndic (three), revision 3 by Codex (two) and by syndic (the same two); revision 4 was approved by Codex and blocked by syndic (one); revision 5 was approved by Codex and blocked by syndic (one, of low severity). Syndic's turns on revisions 1 to 4 ended incomplete and the last candidate of each was taken; its reviews of revisions 5 and 6 were filed. Revision 6 was blocked by Codex and by syndic with the same one required change, of low severity. Revision 7 was approved by Codex; syndic's turns on it ended incomplete, two with a last candidate that approved and one with a last candidate that blocked with one required change, of low severity. Revision 8 was approved by Codex; syndic's turn ended incomplete with a last candidate that blocked with two required changes. Revision 9 was blocked by Codex (one, of low severity); syndic's turn ended incomplete with a last candidate that blocked with two, one of them Codex's. Section 8 records the rounds. Not approved, not hash-bound.

Status: a design delta. It adds one member to `submit`, one refusal, one member to each item of `conversations`, and one feature name. It adds nothing to the journal, changes no prompt, no review rule and no outcome of any turn, and changes nothing for a submit that does not carry the member. It amends ratified text in two places, both named in section 1: the order of a submit's tests and the request identity, each as v24 section 1 left it.

## 0. Why

v24 gave a program that drives the engine a way to bind a submit to the configuration it had read: `require_manifest_hash`. The same program reads something else before it submits, and v24 gave it no way to bind that: the conversation.

A client shows a person the conversation as it stands, and the person writes a question about it. Between the client's read and its submit, another client may add a turn to the same conversation: a person at the TUI, `syndic run`, or a second program. The submit is then admitted after a turn the first client never saw. Its participants receive that turn as history, and the answer is about a conversation that is not the one the person was shown. Nothing refuses it and nothing in the reply says so; the client learns of it only by reading the conversation again afterwards, when the turn has already been sent.

The same client may have told the person where their text and the conversation's history go. v24's condition covers who receives them. It does not cover how much history there is to receive.

The client needs to say: admit this only if the conversation still ends where I read it to end.

## 1. What stands, and the terms

Everything in v4, v5, v11, v14, v17, v23 and v24 stands except the two amendments named here.

**Amendment of the order of a submit's tests (v4 section 2, as v24 section 1 amended it).** v24 has: the engine's state (`probing`); `submission_id` present; deduplication; `submission_closed`; `configuration_changed`; then every other test. One test is added after `configuration_changed` and before every other: `tip_changed` (section 2). A retry (v23) is a submit and takes it in the same place.

**Amendment of the request identity (v5 section 3, as v23 section 2 and v24 section 1 amended it).** The stored hash by which a replay is told from a conflict gains `require_tip` when the member is present. A request without the member hashes exactly as before, so every stored hash stays valid, and a replay that adds, removes or changes the member is `submission_conflict`.

Terms:

- **Line** is v24's: a conversation's inherited turns followed by its own turns.
- **The submit's conversation** is the conversation the submit's turn would be created in: the one `conversation_id` names; for a retry, the source turn's own conversation (v23 section 2), whatever `conversation_id` the retry carries; and a new conversation when the submit carries neither, as v5 section 3 has it.
- **Tip.** A conversation's tip is the last turn of its line, in whatever state that turn is: open, selecting (v11) or terminal. A conversation whose line is empty has no tip. A new conversation has no tip. A child with no turn of its own has its fork point as its tip.

A tip only ever moves forward. No turn is deleted and no turn is inserted before another (v4; v24 section 3, "Nothing is copied"), so a turn that has stopped being a conversation's tip is never its tip again, and a conversation that has a tip never again has none.

## 2. The condition

**The member.** `submit` gains `require_tip?`. Its value is a JSON string: a turn id, or the empty string, which means "the conversation has no tip". The string must be well formed as v24 section 3 defines it for its own requests: valid UTF-8, and no `\u` escape of a surrogate that is not half of a proper pair. U+FFFD written literally or by its own escape is well formed. A value that is not a string, a string that is not well formed, or a string longer than 256 bytes as decoded, is `bad_request`, tested where `submission_id`'s presence is tested: after the engine's state and before deduplication. Of the two, the presence of `submission_id` is tested first and is answered as today; the member's tests of form, this one and the one for a member given twice below, come next, and their `bad_request` carries the detail `require_tip`.

**Which member it is.** v24 section 1 says how a member of its three requests is identified, and does not say it of `submit`. For `require_tip` the same rule holds: the member is the one whose name, as the JSON string decodes, is `require_tip` compared byte for byte. Case is not folded, so `Require_Tip` is not the member, is ignored as any member `submit` does not know is, and is no part of any hash; `"require\u005ftip"` is the member. A body that gives the member twice, in any spelling that decodes to that name, is `bad_request`, tested with the member's other tests of form: after the engine's state and before deduplication. So such a body is refused `probing` by an engine that is probing, and is refused `bad_request` even where its `submission_id` is that of an admitted turn. This says nothing of how `submit`'s other members are identified, which stays as it is.

**The test.** When the member is present, the engine finds the tip of the submit's conversation and compares:

- the member is a turn id and the conversation's tip is that turn: the test passes;
- the member is the empty string and the conversation has no tip: the test passes;
- otherwise the submit is refused `error{code: "tip_changed", tip?}`. `tip` is the id of the conversation's tip, and is absent when the conversation has none.

A submit that passes the test is admitted or refused by the rest exactly as if the member were absent.

**Where the conversation cannot be found.** For a submit that is not a retry, when `conversation_id` names no conversation the test is not made, and the submit goes on to the test that refuses it today (`not_found`). For a retry, when `retry_of` names no turn the test is not made, and the submit goes on to v23's refusals in their order, of which `not_found` with detail `retry_turn_unknown` is the third. For a retry whose source exists the test is made on the source's conversation and reads nothing else of the retry: the five refusals of v23 section 2 come after it, in their order, so a retry that names a stale tip and also carries a `conversation_id` that is not the source's is refused `tip_changed`. The test does not look at the workspace: a submit whose conversation is bound to another workspace takes the tip test first and `workspace_mismatch` after, as the order of section 1 has it.

**One transaction.** The test reads the line in the transaction, and under the lock, in which the submit's admission is decided (v17 section 2). No turn can be added to the conversation between the test and the admission of the submit that passed it.

**It is a comparison of identity and nothing else.** The test does not read the tip's state. A conversation whose tip is open passes the test when the member names that turn, and is then tested as it would be without the member: where no earlier test of section 1's order refuses it, it is refused `busy` with detail `turn` (v17 section 2).

**Replay.** A replay of an admitted submit is answered by deduplication before this test, as before any other: the turn was admitted when its conversation ended where the member said. The stored reply is returned although the conversation has since moved on, by that turn at least.

## 3. What a client may conclude

**From an admission.** A turn admitted on a submit that carried `require_tip: T` was created immediately after T in its conversation's line; with the empty string, it is the first turn of its line. The history its participants receive is made of terminal turns of the line up to and including T, and of no turn after T (v24 section 3, amendment 2). `context_from_turn` is unchanged and may leave out turns before T.

**From a refusal.** Call a refusal *final* when no copy of the refused submit, read later, can be admitted. A `tip_changed` refusal establishes that in four cases, and this delta claims it for no other:

1. the member named a turn that is in the conversation's line and is not its tip;
2. the member was the empty string and the conversation has a tip;
3. the member named a turn that exists and is not in the conversation's line;
4. the submit carried neither `conversation_id` nor `retry_of`, so that every copy of it creates a conversation of its own, and the member was not the empty string.

In 1 and 2, section 1 says why: a tip does not come back, and a conversation that has a tip never again has none. In 3, a turn's conversation never changes and a child's inherited turns are fixed at its creation (v24 sections 1 and 3), so a turn that exists and is outside a line never enters it. In 4, the line each copy is tested against is empty.

In every other case, which is a submit to an existing conversation whose member named an id that is no turn at all, the refusal by itself establishes nothing either way: nothing reserves an id, so the tip test might pass for a later copy, and whether that copy would then be admitted is for the tests that follow. The refusal does not say which case it was. A client that names only tips it has read from the engine for that conversation, or the empty string, is in case 1 or 2 whenever it is refused; that is the client this delta is for. The client reads the conversation again and decides again.

**What the tip does not cover.** The member names a turn, not the bytes a history would carry. What a turn's participants receive as history can change while the tip stays the same turn, and the condition covers none of it. Among the ways, and the list is not complete:

- a change set of an earlier turn applied or discarded, an effect's later state, and an `incomplete` turn overridden, which puts a candidate's text where the missing-answer line was: each is rendered from the journal as it stands at the submit (v5 section 3; v24 section 3, amendment 2);
- a commit published for an earlier turn's change set, or a pull request opened, which add the `commit` and `pull_request` fields to that turn in the history (v14 section 9);
- for a child, the same changes to an inherited turn;
- the tip's own state, where the tip was open when the client read it and is terminal at the submit: the client named a turn whose answer it had not seen.

Any later delta that adds a field to the history document, or lets a turn's rendering change after the turn ends, adds to this list without amending this delta.

**No guarantee before dispatch.** Nothing in the protocol lets a client be certain, before a turn is dispatched, that the history sent is the history the client read. Reading each turn again before the submit makes the interval shorter and does not close it: any of the changes above can be made by another client after the last read and before the submit, the tip does not move, and the submit is admitted. The submit's reply carries `context_hash` (v5 section 3), which is a record of the history that was sent; a client cannot compute the hash of the history it expected, so the reply's hash does not by itself tell it that the two differ. A client must not tell a person that nothing they had not seen was sent on the strength of `require_tip`. What it may say is section 3's first paragraph: no turn after the one named.

**Finding the tip.** Each item of the `conversations` reply gains `tip`: the id of the conversation's tip, absent when it has none. It is read in the transaction that reads the rest of the item, and it is not among the members v22 section 3 lets an item go without: an item that fits a frame only without its `tip` is an item that does not fit, and is treated as v21 section 2 and v22 section 3 treat any item that fits alone in no form they allow. The items before it are returned as a shorter page, and `frame` is the answer when the walk reaches it. A successful `conversation` reply gives the same turn: the last item of `turns` when there is one; otherwise `parent.turn_id` when the conversation is a child; otherwise the conversation has no tip. A `conversation` reply whose turn list does not fit a frame is refused `frame` (v4) and gives no tip; `conversations` is then the way to read it. That can fail too: v21 section 2 and v22 section 3 let a single item of `conversations` be too large for a frame in every form they allow. The listing is then answered `frame` when the walk reaches that item, with no cursor past it, so the walk reads neither that conversation's item nor the item of any conversation after it in the listing's order and scope, whether or not those would fit; and the `tip` member adds its own bytes to every item. Where the `conversation` read is refused and the walk does not reach the conversation's item, this delta gives the client no reading of the tip, and a client that does not know the tip some other way, as it knows the turn its own last submit created, cannot bind a submit to it (section 6). The `tip` member of a `tip_changed` refusal (section 2) tells a client that named a tip which turn is there instead; nothing in this section offers a submit as a way of reading a tip, and a client must not send one for that purpose: a submit carrying `require_tip: ""` to a conversation that has no tip is admitted. Either reading is of a moment: the tip can have moved by the time a submit names it, which is what the condition is for.

## 4. Features and compatibility

One name is added to the engine's `features` in `hello`: `tip`, sent only by an engine that has the whole of section 2 and the `tip` member of `conversations`.

It is not required of a client. A client must not send `require_tip` to an engine whose `hello` lacks `tip`: an engine from before this delta ignores the member and admits the turn. The client library refuses to build the request for such an engine and reports that the engine is older, as it does for `require_manifest_hash`; a submit that carries both members needs both `tip` and `presets`.

The base protocol version is unchanged. The TUI and `syndic run` do not send the member.

## 5. Acceptance

Each line is a test against the fake adapter; none calls a model endpoint.

1. A submit with `require_tip` naming the conversation's last turn, that turn terminal, is admitted; the new turn follows the named one in the `conversation` reply.
2. A submit with `require_tip: ""` and no `conversation_id` is admitted and creates a conversation. The same member with a `conversation_id` naming a conversation that has a turn is refused `tip_changed` with `tip` naming that conversation's last turn.
3. A submit with `require_tip` naming a turn that is in the conversation and is not its last is refused `tip_changed`, `tip` naming the last. So is one naming a turn of another conversation, and one naming no turn at all.
4. A submit naming a turn id with no `conversation_id` (a new conversation) is refused `tip_changed` with no `tip` member.
5. A child conversation with no turn of its own: `require_tip` naming its fork point is admitted; `require_tip: ""` is refused `tip_changed` with `tip` naming the fork point. After the child has a turn, a submit to the parent naming the parent's last turn is still admitted: a child's turns are not in its parent's line.
6. The tip is open: a submit naming the open turn is refused `busy` with detail `turn`; a submit naming the turn before it is refused `tip_changed` with `tip` naming the open turn. The same holds for a tip that is selecting. A submit naming the open turn that a test before `busy` would refuse without the member is refused by that test.
7. A refused submit wrote nothing: no turn, no conversation, no event, and no dispatch to any participant. For line 2's second case and line 4, no conversation was created.
8. Order: a closed `submission_id` with a wrong `require_tip` is refused `submission_closed`; a wrong `require_manifest_hash` with a wrong `require_tip` is refused `configuration_changed`, and neither reply carries `tip`; a wrong `require_tip` to an engine that is stopping, or while an apply runs, is refused `tip_changed`; a submit during probing is refused `probing`.
9. A replay of an admitted submit that carried `require_tip` returns the stored reply after later turns exist. A replay that changes the member, adds it or removes it is `submission_conflict`.
10. `require_tip` as a number, as `null`, as a string of 257 bytes, as the string `"\ud800"`, and given twice: each is `bad_request` from an engine that is not probing, and nothing is written. Each is `probing` from an engine that is probing. Given twice with the `submission_id` of an admitted turn, the answer is `bad_request` and not the stored reply. Each such `bad_request` carries the detail `require_tip`. The string `"\ufffd"` passes the tests of form and is refused `tip_changed`. A body with no `submission_id` and `require_tip: null` is `bad_request` with the detail a missing `submission_id` has today.
11. `conversation_id` naming no conversation, with `require_tip` present: `not_found`, as without the member.
12. A retry (v23) carrying `require_tip`: naming the last turn of the source's conversation it is admitted; naming the source when the source is not the last turn it is refused `tip_changed`. A retry with a stale `require_tip` and a `conversation_id` that is not the source's is refused `tip_changed`; with a right `require_tip`, where no earlier test of v23's order refuses it and the source can be retried, it is refused `bad_request`, `retry_member:conversation_id`. A retry with no input and no attachments whose `retry_of` names no turn is refused `not_found` whatever `require_tip` says.
13. Two submits to one conversation, each naming its tip, sent at once: exactly one is admitted, and the other is refused `tip_changed` with `tip` naming the turn the first created.
14. The history of a turn admitted with `require_tip: T` holds no turn after T: with T terminal and nothing added, the last turn of the history document is T.
15. A body with `Require_Tip` naming a stale tip and no `require_tip` is admitted as a submit without the member is, and a replay of it with the mis-cased member removed is the same request. A body with `require_tip` and `"require\u005ftip"` is `bad_request`.
16. Each item of `conversations` carries `tip`: the last own turn; for a child with no turn of its own, its fork point; absent for a conversation with no turn. A conversation whose `conversation` reply is refused `frame` still has its `tip` in `conversations` where its item and every item before it in the walk fit a frame. An item that fits a frame only without its `tip` is not sent without it: the items before it are returned, the walk is answered `frame` when it reaches that item, and a conversation after it whose own item fits is not reached.
17. An earlier `incomplete` turn is overridden between a client's read and its submit naming the unchanged tip: the submit is admitted, and its history carries the candidate. This line records what the condition does not cover.
18. `hello` lists `tip`. The client library refuses to build a submit with the member for an engine whose `hello` lacks it.

## 6. Left out

- **Binding to the history's bytes.** A member naming a `context_hash` the submit must produce would cover everything section 3 says the tip does not. A client cannot compute that hash today: it is made from a document the engine renders, with the engine's canonical form. It would need a request that renders a history without submitting, which is a delta of its own.
- **A tip per workspace**, or across conversations. The condition is about one conversation.
- **Reading the tip of a conversation that neither read gives.** That is a conversation whose turn list does not fit a frame and whose item in `conversations` the walk does not reach: its own item fits a frame in no form, or the item of a conversation before it in the listing's order and scope does not. Revisions 3 to 8 gave a way through the condition itself, a submit carrying `require_tip: ""`; each review found a further case in which it did not return the conversation's tip, and it is withdrawn. A request that reads one conversation's tip in a small reply would close this, and is a delta of its own.
- **Waiting.** A submit whose tip has moved is refused, not held until something else is true. Nothing is queued (v4).
- **The TUI.** A person at the TUI sees the conversation they type into; the TUI does not send the member.

## 7. For the operator

**O1. The empty string means "no tip".** The alternative is a second member, or the JSON value `null`. A second member makes two members that can contradict each other; `null` cannot be told from an absent member by a decoder that maps both to the same value, and the engine's is one. No turn id is empty. Position: as written.

**O2. The test comes before `stopping` and `busy`.** A client that named a stale tip is told so even when the engine would have refused the submit for another reason. `tip_changed` establishes that the refusal is final in the cases section 3 names, and `stopping` and `busy` by themselves never establish it, so the answer that can settle the matter is given when both apply. The alternative puts the test with the conversation's other tests, after them. Position: as written.

**O3. The tip is the last turn in any state.** The alternative counts terminal turns only, so that a client could name the last finished turn while another is open. That client would then be refused `busy`, which says less than `tip_changed` does, and would not learn which turn was added. Position: as written.

**O4. Nothing covers a change set applied behind the tip.** Section 3 says so and section 6 says what would. Position: as written; say if the client that asked for this needs the stronger binding before it is used.

## 8. Record of review

Revision 1: first sent for review. Codex blocked it with three required changes. Syndic's turn ended incomplete (`rounds_exhausted`); its last candidate was a block with four required changes, and its reviewers' open points are taken with it.

Revision 2 answers them:

- **A procedure that could not do what it said (Codex 1, syndic 2).** Section 3 no longer advises a client to read turns again as a way of sending only a history it has seen. "No guarantee before dispatch" says that nothing in the protocol gives that, that `context_hash` in the reply does not show a difference, and what a client may and may not tell a person. Acceptance 17.
- **The list of what the tip does not cover (Codex 2).** v14's `commit` and `pull_request` fields are added, and the list is said not to be complete.
- **Finality (Codex 3, syndic 1).** `tip_changed` is final where the member named a turn of the line that is not its tip, or the empty string for a conversation with a tip; not where it named an id that is no turn of the line.
- **Which member it is (syndic 3).** Section 2 gives the rule for `require_tip` on `submit`: the decoded name, byte for byte, no case folding, twice is `bad_request`. Acceptance 15.
- **A conversation whose turn list does not fit a frame (syndic 4).** Each item of `conversations` gains `tip`. Acceptance 16.
- **A retry that also carries a `conversation_id` (syndic's reviewers).** The submit's conversation for a retry is the source's whatever it carries, and v23's five refusals come after the tip test. Acceptance 12.
- Optional notes taken: a submit with both conditions needs both features.

Revision 2: Codex blocked it with one required change and found its three of round 1 closed. Syndic's turn again ended incomplete (a reviewer's verdict was rejected); its last candidate was a block with three required changes.

Revision 3 answers them:

- **The listing can be refused too (Codex 1).** "Finding the tip" says so, citing v21 and v22, and gives the way that is left: a submit with `require_tip: ""` to a conversation known to have turns is refused `tip_changed` carrying the tip, and can never be admitted. Acceptance 16.
- **O2 said more than section 3 (syndic 1).** O2 now says `tip_changed` is final in the cases section 3 names.
- **An id that already names a turn elsewhere (syndic 2).** Section 3 separates an id that names a turn outside the line, whose refusal is final, from an id that names no turn yet, whose refusal is not, and says the refusal does not tell the two apart.
- **Where the member given twice is tested (syndic 3).** With the member's other tests of form, after the engine's state and before deduplication. Acceptance 10.
- Optional notes taken: for a retry whose `retry_of` names no turn, v23's refusals come in their own order.

Revision 3: Codex and syndic each blocked it with the same two required changes; syndic's turn ended incomplete.

Revision 4 answers them:

- **A refused read does not show that a conversation has turns (Codex 1, syndic 1).** A reply's size includes its request id. "Finding the tip" now lets the refusal show it only where the `conversation` request was sent under a request id of at most 128 bytes, and says why the submit must not be used otherwise. Acceptance 16 has the case in which it would be admitted.
- **Finality (Codex 2, syndic 2).** "From a refusal" defines final, lists the four cases in which a `tip_changed` refusal establishes it, among them a submit that creates its conversation, and claims nothing either way for the rest. O2 is worded to match.

Revision 4: Codex approved it with no required change and found both of round 3 closed. Syndic's turn ended incomplete (`rounds_exhausted`); its last candidate was a block with one required change and found both of round 3 closed, and its reviewers held one of its optional notes to be required.

Revision 5 answers them. No rule of the condition changed.

- **What the `require_tip: ""` submit is answered (syndic 1).** "Finding the tip" promised `tip_changed` with the tip for every such submit. It now says the submit admits nothing whatever it is answered, that it is refused `tip_changed` with the tip where it reaches the tip test, which answers come before that test and carry no `tip`, and what a client sends so that it reaches the test. Acceptance 8.
- **A submit naming an open tip (syndic's reviewers).** Section 2 said it "is then refused `busy`". It is tested as it would be without the member, and is refused `busy` with detail `turn` where no earlier test refuses it. Acceptance 6.
- Optional notes taken: the 128 bytes are of the request id as decoded; an item of `conversations` is not sent without its `tip` to make it fit.

Revision 5: Codex approved it with no required change. Syndic's review was filed, the first of its turns to complete: a block with one required change of low severity, and both points of round 4 closed.

Revision 6 answers it. No rule of the condition changed.

- **The order of the tests of form (syndic 1).** Section 2 put the member's tests of form where `submission_id`'s presence is tested and did not order the two. The presence of `submission_id` is tested first and answered as today; the member's tests come next, and their `bad_request` carries the detail `require_tip`. Acceptance 10.
- Optional notes taken: "an earlier test of section 1's order"; an item that fits only without its `tip` makes the page `frame`; a `bad_request` is among the answers that carry no `tip`.

Revision 6: Codex and syndic each blocked it with the same one required change, of low severity, and each found the change of round 5 closed.

Revision 7 answers it. No rule of the condition changed.

- **A value with an unpaired surrogate escape (Codex 1, syndic 1).** Section 2 did not say whether such a value is malformed or is decoded and compared. The value must be a well-formed string as v24 section 3 defines one; one that is not is `bad_request` with the detail `require_tip`, where the member's other tests of form are made. Acceptance 10.

Revision 7: Codex approved it with no required change. Syndic's turn was run three times and none completed. In the first two the author approved and a reviewer's verdict was rejected by the engine for a miscopied candidate hash, which is a fault of the turn and not a finding. In the third the rounds ran out with the last candidate a block with one required change, of low severity.

Revision 8 answers it. No rule of the condition changed.

- **The submit that finds the tip must name the conversation by its full id (syndic 1).** A `conversation` read accepts a unique prefix and a submit does not, so a client whose refused read used a prefix would send a submit answered `not_found`. "Finding the tip" says so, names `conversation_select` as the way to the full id, and counts `not_found` among the answers that are no reading of the tip. Acceptance 16.
- Optional notes taken: the 128-byte bound is on the submit's request id as well as the read's; acceptance 10 says "each such `bad_request`"; acceptance 12 names the conditions under which v23's refusal is the one reached.

Revision 8: Codex approved it with no required change. Syndic's turn ended incomplete (`rounds_exhausted`); its last candidate was a block with two required changes, both in the paragraph of section 3 that told a client how to learn a tip when both reads are refused: a submit sent for that purpose that also carries `retry_of` is tested on the source's conversation and returns that conversation's tip, and a `conversation_id` that is a prefix is not always answered `not_found`, since `stopping` and `busy` can come first.

Revision 9 withdraws that way of learning a tip. No rule of the condition changed, and nothing in sections 1 and 2 changed.

- **The submit as a way of reading a tip is withdrawn (syndic 1 and 2).** Every required change of rounds 3 to 8 but two was to this paragraph, and each closed one case and left another. Section 3, "Finding the tip", now gives the two reads, says that where both are refused the delta gives no reading, and says a client must not send a submit to read a tip. Section 6 names what is left out and what would close it. Acceptance 16 keeps the reads and drops the submit.

Revision 9: Codex blocked it with one required change, of low severity, and found both of syndic's of round 8 closed by the withdrawal. Syndic's turn ended incomplete (`rounds_exhausted`); its last candidate was a block with two required changes, the first of them Codex's.

Revision 10 answers them. No rule of the condition changed, and nothing in sections 1 and 2 changed.

- **An item before the conversation's own can stop the walk (Codex 1, syndic 1).** Sections 3 and 6 and acceptance 16 said the listing gives a conversation's tip where its own item fits. A walk answered `frame` at an earlier item has no cursor past it and reaches nothing after. All three now say so.
- **"The page is refused `frame`" (syndic 2).** A page that would hold an item too large is returned shorter, with the items before it, and `frame` is the answer when the walk reaches that item (v21 section 2; v22 section 3). Section 3 and acceptance 16 say that, and that `tip` is not dropped to make an item fit.
