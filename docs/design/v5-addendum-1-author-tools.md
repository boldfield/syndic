# v5 addendum 1: the author's tools, told to reviewers and shown in the chat

Revision 3, DRAFT, dated November 30, 2026. Author: Fable. Not approved, not hash-bound. Revision 1 (15,586 bytes, SHA-256 `fdf2961da060c98866878f0bd909e451b8af83d449d578335784a59fdd5fc47a`) and revision 2 (29,491 bytes, SHA-256 `ed459025670fe917c64d0fa2d5d4cc8b940628bdfdf1fe91b3f6d8234b98306a`) were each blocked by Codex and by Muse on November 30, 2026; section 10 records the rounds. This addendum extends the v5 delta as ratified (101,329 bytes, SHA-256 `6cb570b01ee5c40744e3f97c986d33095b9c056d205efd332b024b713b005577`). It reads with the v7 delta (53,006 bytes, `ad31943f7005d2a3dbc0ca9245f3f5f16f2f0180626b60cf8a1c3fd8926be428`), the v8 delta (33,319 bytes, `866c1497ee27a3750d7362151d685b7d47b00e97725aa0e3acb7fa26aa3cea87`), the v9 delta (84,172 bytes, `b3f8d8e2356822093a8a69946e3157c1e0e1efce3497bba3a1b2ede2eae184f8`), the v13 delta (32,959 bytes, `fc069d26e850f23110cdde98e1cf76c44d8179b0b3e78f558172c495f14c500a`), the v6 delta (35,593 bytes, `1cd2b40adfe726b58d91e837215599c7245d6d09976b5d1fbe7aa3ca56cb1dd7`) and v6 addendum 4 (20,011 bytes, `82ec29568180b2d044470c26602b3875a9dfd2f08a81341b26e575e53a6a7ce6`), and changes no rule of any of them. Code was read at commit `39fbcac4433b107e30bb49b4970384203da2d7d4`. Peer review of this addendum does not by itself authorize implementation.

## 0. Why

On November 29, 2026 the operator asked for tide tables for a named town. The preset gave the author `web`. The author answered that it had no live web access and could not look them up, two reviewers approved, and the chat showed the answer as approved. The author's statement was true: the engine had withheld `web_fetch` from it for the run, with `referee_budget_unknown` (the cause is recorded as OQ-12). Two things went wrong that the fix to the cause does not address.

First, a reviewer cannot tell an author that had a tool and did not use it from an author that never had it. `prompt.Reviewer` gives a reviewer the request, the history, the candidate, the diffs, the author's evidence and the staged effects. Nothing says which tools the author could call. So "I cannot look that up" reads as an honest limit in both cases, and a reviewer approves it in both. In the first case it is a fault the revision loop exists to correct.

Second, the operator was not told. The reason a granted tool is withheld is in the participants reply and on the participants tab, and nowhere in the chat.

## 1. What stands, and the terms

Everything in v5 section 6, v7, v9 and v13 about which tools exist, who may hold them, when one is offered and what a call may do stands. This addendum changes no offer and no call. It adds a record of the offers made to the author, puts that record in every reviewer's request that carries a candidate, and draws lines in the chat. One consequence is new: a withheld tool for which the engine holds no reason is a defect that fails the author's dispatch (section 2), so a turn that completes today with such a tool silently dropped ends instead with an engine error. Section 2 gives a code to every path the code as built has.

- The **author** is the participant that writes the candidate: v5's author, and in deliberate mode v8's integrator in integration and revision. A proposal or critique the integrator writes is not an author request.
- A tool is **granted** to the author when the turn's effective preset and the frozen roster give it: each tool of each built-in group in the preset's `tools`, by the name its definition carries (`read_file`, `list_dir`, `search_files`, `web_fetch`, `web_search`, `write_file`, `edit_file`, `unstage`, `bash`), and each MCP tool an entry of the preset's `tools` resolves to against the frozen roster, written `<server>/<tool>`: an entry `mcp:<server>` resolves to every tool in that server's allowed-tool table, and an entry `mcp:<server>/<tool>` to that one tool. Only the author's entries count, and each tool is granted once however many entries reach it. `unstage_effect`, `mcp_describe` and `mcp_call` are engine helpers and are never listed.
- A granted tool is **offered** when the engine's rules would put its definition among a request's tools, or, for a tool v13 defers, in the request's index, if calls remained. Offered means advertised. It does not mean a call would succeed: `bash` is offered before the turn's self-test has run, and an MCP tool's definition stays in a turn's requests after the local gate closes, where calls are then refused. A refusal is a tool result and appears in the author's evidence.
- The **tool limit** is not a reason a tool is not offered. A request sent with no definitions because the author's calls are spent, and the integration repair of v8, which carries no definitions by design, are computed as if calls remained and change no list.
- A granted tool that is not offered is **withheld**, and has a **reason**: a code of section 2.
- A **round** is v5's: the author's attempts that end in one candidate, numbered from 0, or in a solo turn its one answer.

## 2. The account

**The lists.** For each round the engine builds the author's **tool account** in the transaction that dispatches the round's first author request:

- `offered`: each granted tool offered at that request. A direct MCP tool carries the provider name the turn's mapping gives it (`mcp_<k>_<s>`), which is the name the author's evidence shows; a tool v13 defers carries a `by-index` mark instead.
- `withheld`: each granted tool not offered at that request, with its reason.
- `withdrawn`: empty at that moment. A tool in `offered` that the engine's rules stop offering at a later author request of the same round moves here, with the reason, in the transaction of that request. As built this happens only to `bash`, when the containment gate closes or the turn's self-test fails. An MCP tool never moves: a turn's MCP offers are fixed at the listing before the turn.

The three lists partition the granted set: every granted tool is in exactly one of `offered`, `withdrawn` and `withheld`, at construction, when `withdrawn` is empty, and after every withdrawal. The engine checks this in each of those transactions. It also checks that `offered` names exactly the tools the request advertises (or would advertise with calls remaining), compared as tool identities: a direct MCP definition is resolved to its `<server>/<tool>` through the turn's recorded mapping, a deferred tool is taken from the index, and the three helpers are left out of the comparison, their presence being decided by the existing offer rules as today. Any difference fails the dispatch with an engine error; no account is written with a tool unaccounted for or a reason empty.

**The reasons.** A reason is one of the codes below, and nothing after a colon is ever kept. When several apply to one tool the first in this order is used, which is the order the code tests them in:

- A file tool (`read_file`, `list_dir`, `search_files`, `write_file`, `edit_file`, `unstage`): `no_workspace`, when the conversation has no workspace.
- `web_fetch` and `web_search`: the referee's reason for the author's endpoint, one of `referee_unprobed`, `referee_budget_unknown`, `referee_no_adapter`. Then, for `web_search` only: `no_search_provider`, `search_provider_unsupported`, `search_host_refused`.
- `bash`: `no_workspace`; then `containment_unverified`, when the containment gate is closed; then the run's reason, one of `no_sandbox_backend`, `sandbox_unsupported`, `no_shell`, or `self_test_failed` from the start self-test; then the referee's reason as for `web_fetch`; then `referee_no_tool_calls`; then the reason of the turn's own self-test, once it has run and failed.
- An MCP tool: `containment_unverified`, for a tool of a local server when the local gate is closed at the listing; then the reason the listing recorded, one of `no_pin`, `absent_from_listing`, `pin_mismatch`, `listing_failed`, `pin_file_invalid`, `no_transport`, `unsupported_schema`; then `names_unrecorded`, when the turn's provider names could not be recorded and the turn therefore offers no MCP tool.

`no_workspace` and `names_unrecorded` are new codes for two paths that today drop tools with no reason. `no_tool_calls`, `no_referee_model` and `not_granted` exist in the code and are not expected in an author's account: submit refuses a tool-granted author without tool calls, roster load is meant to refuse a missing referee model, and `not_granted` is the run's reason only when no preset grants `exec`. Each is accepted as a reason if a path produces it, in the place the code tests it, and no test is required to reach it.

**The figures.** When a round's candidate is frozen, or a solo answer accepted, the engine completes the account in that transaction with:

- `calls`: the value of the counter the engine keeps against the author's bound, `tools.max_calls_per_turn` as the turn's effective settings give it, and that bound. This addendum does not define what counts: it is the counter v5 and v13 already define, read at that moment. Calls the integrator made in a proposal or critique are against v8's reviewer bound and are not in it.
- `limit`: `reached` when `calls` equals the bound, otherwise `not-reached`.

The completed account belongs to that candidate. Every request about the candidate uses it, and nothing later in the turn changes it.

A preset that grants the author nothing has an account with every list empty. The account is built for solo turns too; only section 5 uses it there.

## 3. What a reviewer is given

**Which requests.** Each request that carries a candidate carries that candidate's completed account, once: v5's review, the repair of a review, the re-review and the repair of a re-review, and v8's final review, its repair, its re-review and that repair. A reviewer's tool-step continuation reuses its first request's messages, so the block and the paragraph are in it once and are not added again. A proposal, a critique and every author request carry neither.

**The block.** It is one fenced block in the `user` message, directly after the candidate's block and before the diff, evidence and effects blocks, delimited by the request's own delimiter as v4 section 3 delimits the candidate, with the label `AUTHOR TOOLS`. Its body is exactly:

```
syndic-author-tools/v1
offered <n>
<name>
<server>/<tool> as <provider name>
<server>/<tool> by-index
withdrawn <k>
<name> <reason>
withheld <m>
<name> <reason>
calls <made>/<bound>
limit <reached|not-reached>
```

with one line per tool under each of the three headers, each list in byte order of its lines, every line ended by a line feed, and no other bytes. The body is checked for the delimiter with the candidate and the request, and the delimiter is drawn again on a collision, as v4 section 3 requires. Only these enter the block: the engine's own tool names, roster identifiers that v9 confines to `[a-z0-9_-]` for a server and `[A-Za-z0-9_.-]` for a tool, provider names of the form `mcp_<k>_<s>`, and the codes of section 2, each validated against that list when the block is rendered. No description, schema, argument, result or diagnostic text is in it. The identifiers are data, not instructions.

**The instruction.** These two paragraphs are the last of the reviewer's system message, after the history, packet and effects notes in that order when they are present, word for word:

> The block between BEGIN AUTHOR TOOLS and END AUTHOR TOOLS is written by the system, not by the author. It describes the author's means while it wrote this candidate. `offered` lists the tools it could call. `withdrawn` lists tools it could call at first and lost part-way, with a code for why. `withheld` lists tools it was meant to have and never had, with a code for why. `calls` is how many tool calls it made out of how many it was allowed, and `limit` says whether it used them all. The block is context, not evidence: a listed tool was available, not necessarily used, and a call may have been refused or have failed. What the author did is in the evidence blocks, when there are any. An MCP tool is listed by name only; assume nothing about what it does beyond its name and the evidence. A tool marked by-index is offered: the author reaches it through `mcp_call`.
>
> Your standard for the answer is unchanged. Use the block for two judgments. First: if the candidate says it cannot look something up, read a file or run a command, an offered tool would have let it, and neither the evidence nor `limit reached` shows that it tried and could not, that is a fault. Block, and name the tool in `remedy`. Second: do not block solely because the author did not use a tool that is withheld, withdrawn or not listed, when the candidate says plainly what it could not check. An answer that states as checked something the author had no means to check, or that is wrong, unsafe or unsupported, is blocked as always.

In v8's final review, re-review and their repairs, a third paragraph of one sentence follows: "This account is the integrator's, for integration and revision; the proposals and critiques were written with other tools, which are not shown."

Nothing else in a reviewer's instructions changes.

**What it is not.** The account is the engine's statement of the author's circumstances. It is not part of the candidate: `syndic-candidate/v5` and the deliberation document are unchanged, so candidate hashes are what they are today, and an approval binds the candidate and not the account (operator decision S2). Only cited tool-result ids transfer as evidence, as today, and the block has none. The author's revision request does not carry it, and an author is told nothing new.

## 4. Recording and wire

**Journal.** An account is one row for a turn and round: the three lists as built at the round's first author request, each later withdrawal, and the figures once the candidate is frozen. The row is written in the transactions section 2 names. Within the run it is the only source for every reviewer request about that candidate. No turn spans a restart (v4's recovery ends every open turn `incomplete` with `engine_restart`), so after a restart an account is read only for the turn record, the chat and the transcript, and no reviewer request is built from it. A candidate with no account row gets no block and no paragraph.

The block is in the journaled request message of each reviewer's first dispatch about a candidate, which is its `user` message. A repair and a tool-step continuation journal only their own last message, and the block they carry is the one already journaled. The system paragraphs are not journaled, as no system message is.

**Event.** A new event kind, `author_tools`, is emitted in the transaction of the round's first author request and again in the transaction of a withdrawal: `{turn_id, round, participant, line, offered: [{name, provider_name?, by_index?}], withdrawn: [{name, reason}], withheld: [{name, reason}]}`. `by_index` is absent when false. `line` is section 5's display state. A client that does not know the kind ignores it, as the protocol requires.

**Size.** When the three lists encode to more than 16 KiB, the event and the turn record carry in place of the lists `account_ref`, a content reference to the account's canonical bytes (the block body of section 3 without the `calls` and `limit` lines), fetched with the `content` request like any stored content. `line` is carried beside it. Nothing is truncated and no event is dropped.

**Turn record.** The turn record gains `author_tools`: the same object for the turn's latest round, `line` included, with `calls`, `bound` and `limit` once a candidate has them. It is absent for a turn with no account: one journaled before this addendum, or one that ended before an author request.

**Participants reply.** Unchanged. `no_workspace` and `names_unrecorded` do not appear in it: each is a fact of a conversation or a turn, not of the run. The participants tab therefore still says nothing about file tools in a conversation with no workspace; the chat line of section 5 does.

## 5. The chat

**The display state.** The engine decides what a turn draws, when it builds a round's lists, and records the decision as `line`, one of `withheld`, `nothing_withheld` and `none`. A client draws from `line` and the turn's own lists alone and never needs another turn. The predecessor is the preceding turn of the same conversation in journal order, whether or not it is trimmed, in context or loaded by any client; its account is its latest round's.

- `withheld`: this round's `withheld` list is not empty, and the predecessor has no account, or its author differs, or its set of `(name, reason)` pairs in `withheld` differs from this round's.
- `nothing_withheld`: this round's `withheld` list is empty, its granted set is not, and the predecessor has an account whose `withheld` list is not empty.
- `none`: every other case. In particular a preset that grants the author nothing, an unchanged set, and an empty list after a predecessor with no account or an empty list.

A change of preset or of the granted set that leaves the author and the withheld set the same gives `none`. Because the engine records the state, scrolling, trimming and reconnecting never change what a past turn draws.

**The lines.** With `line` `withheld` the turn draws a **withheld line**:

`withheld from <author id>: <names> (<reason>)`

with the names that share a reason joined by `, ` in byte order and one such group per reason, the groups joined by `; ` in byte order of reason; an MCP tool's name is `<server>/<tool>`. For example: `withheld from argon: web_fetch (referee_budget_unknown); web_search (no_search_provider)`. With `line` `nothing_withheld` it draws `nothing withheld from <author id>`. A turn whose account has a non-empty `withdrawn` list draws, after either, a **withdrawn line** in the withheld line's form beginning `withdrawn from <author id>:`, whatever `line` is: a withdrawal is an event of that turn.

**Place.** The lines are drawn directly after the prompt's attachment lines, and directly after the prompt when there are none, before every other item of the turn. In a running turn the order is: prompt, attachment lines, withheld line, withdrawn line, then the items as built, with `UNREVIEWED DRAFT` still directly above the draft and the progress line and its tool-call lines after it. In an ended turn the outcome group of v6 addendum 4 follows the lines. The items addendum 4 names keep their order among themselves.

**Drawing.** Each line is content drawn as safe text with the two-space prefix, wrapped exactly as the turn's prompt is: by v6 addendum 4's word rule in every mode, `/raw on` and plain mode included, in the content width or 100 cells, whichever is less. The withheld and withdrawn lines take the style of the incomplete outcome line as built; `nothing withheld` takes the default style. A turn that is `not in context` dims them with the rest of the turn. The text is the same in every mode.

**While a turn runs.** The lines appear when the `author_tools` event arrives and are redrawn when a later event of the same turn changes them.

Nothing else in the chat, the drawer or any tab changes.

## 6. Budget, manifest and old journals

- **Budget.** The block and the paragraphs are part of each reviewer request and are metered as such. The projection at submit takes an upper bound that is defined by rendering, not by a sum of parts: the request is built by the same builders that build it at dispatch, with a stand-in account made from the frozen roster and the turn's effective settings. The stand-in holds the granted set of section 1, each tool on the longest line it could take (its `as <provider name>` form with the longest provider name the mapping could give, its `by-index` form, or its name with the longest code of section 2), placed under the header that makes the body longest, the counts and the `calls` figures at their widest, and `limit not-reached`. The bound is the size of what the builders add for it: the version line, the headers, the tool lines, the figures, the two fence lines, every line feed and blank-line join around the block and the paragraphs, the paragraphs themselves, and v8's paragraph in a deliberate preset. It is included in the projection of every request kind section 3 names. Dispatch admission meters the rendered request. A submit that fits today may therefore be refused with `budget`; the refusal names the participant as it does today.
- **Manifest.** Unchanged. The run manifest hashes the tool definitions and the referee's templates, and this addendum changes neither; it does not hash reviewer or author templates, and none is added. The same roster builds the same manifest and the same hash.
- **Old journals.** A turn journaled before this addendum has no account and is terminal. It is never re-reviewed, draws no line, and breaks the chain of section 5, so the next turn in its conversation is treated as having no predecessor account.

## 7. Acceptance

Account:

- An author granted `web` and `read` with a usable referee and a workspace: every tool is `offered`, `withdrawn 0`, `withheld 0`.
- The referee unusable for each of its three reasons, with a search provider configured and usable: `web_fetch` and `web_search` are both withheld with the referee's reason. The referee usable and no provider: `web_fetch` offered, `web_search` withheld `no_search_provider`. Both failing: both tools carry the referee's reason.
- `read`, `write` and `exec` granted in a conversation with no workspace: each file tool and `bash` is withheld `no_workspace`, and `bash` carries it even when no sandbox backend exists.
- `bash` with a closed gate at the round's first request, each run reason an author's account can reach (`no_sandbox_backend`, `sandbox_unsupported`, `no_shell`, a failed start self-test), the referee's reasons and `referee_no_tool_calls`, and two of these at once giving the earlier in section 2's order.
- A preset entry `mcp:<server>/<tool>` for a server with other allowed tools: only that tool is in any list. An entry `mcp:<server>` beside it: every allowed tool, each once.
- An MCP tool withheld by each listing reason, by a gate closed at a local server's listing, and by `names_unrecorded`; a remote server's tool unaffected by that gate; a direct tool listed `as` its provider name; a tool v13 defers listed `by-index`; the three helpers never listed.
- A round whose first author request is sent with no definitions because the calls are spent: the lists equal those of a round with calls remaining, and `limit reached`.
- v8's integration repair, which carries no definitions: no list changes and nothing is withdrawn.
- `bash` offered at the round's first request and withdrawn by a gate closure, and by a failed per-turn self-test, before a later request of the round: it is in `withdrawn` with the reason and not in `offered`. An MCP tool whose gate closes mid-turn stays `offered`, and the refused call is in the author's evidence.
- A request that carries `unstage_effect`, and one that carries v13's `mcp_describe` and `mcp_call`, pass the cross-check with none of the three listed; after a `bash` withdrawal the three lists still partition the granted set and the dispatch proceeds.
- A tool with no reason on a path a test forces: the dispatch fails with an engine error and no account row is written. A reason with text after a colon is stored cut.
- `calls` equals the engine's author counter at the freeze, across rounds; the integrator's proposal and critique calls are not in it; `limit` is `reached` exactly when `calls` equals the bound.

Reviewer request:

- The block's bytes for a fixed account are fixed by a golden test.
- The block and the paragraphs are present exactly once in each of the eight request kinds of section 3, and in a tool-step continuation of each kind that carries definitions (v5's review and re-review, v8's final review and re-review); v8's paragraph is in the four deliberate kinds only; all are absent from proposals, critiques and every author request.
- Two reviewers of one candidate, and the repair of one of them, receive block bodies that are byte-identical; a re-review after a revision receives the new candidate's account.
- The paragraphs are the last of the system message with each combination of history, packet and effects notes present and absent.
- A roster whose MCP tool name contains the delimiter string drawn for a request: the delimiter is drawn again and the request is sent.
- A candidate and a request that contain a copied `AUTHOR TOOLS` block, and a listing failure whose diagnostic text holds a line feed and a fence line: the reviewer's request holds exactly one block under the request's delimiter, and none of that text is in it.
- The candidate hash of a turn is identical with and without this addendum for the same candidate.
- A turn mixing direct and by-index MCP calls: each direct tool's provider name in the block equals the name on its evidence.
- Plumbing, with the fake adapter scripted to block when the block lists `web_fetch` as offered and to approve when it lists it as withheld: the first turn goes to revision and the second is approved. This proves the block reaches the reviewer and the verdict routes; it does not prove that a model follows the instruction.

Wire and chat:

- `author_tools` is emitted at each round's first author request and on a withdrawal, and the turn record carries the latest round with its figures.
- An account whose lists encode to more than 16 KiB is carried by `account_ref` in the event and the turn record, the frame stays under v4's limit, and the content request returns the account's bytes.
- The withheld line's text for one reason, for two reasons and for several names under one reason, including an MCP name; the withdrawn line.
- Reference frames at 80x24, as v6 addendum 4 checks its own: a running turn with attachments, both lines, the draft warning and the progress line; an ended approved turn with the lines above the outcome group; a turn `not in context`; `/raw on`; plain mode.
- Three turns with the same withheld set draw the line once; a fourth with a different set draws it again; a fifth with nothing withheld and a non-empty grant draws `nothing withheld from <id>` once; a sixth under a preset that grants nothing draws no line; a seventh with the first set draws the line.
- A predecessor journaled before this addendum, one that ended before an author request, a deliberate turn that ended in the proposal phase, and a trimmed predecessor: the first three break the chain and the fourth does not.
- A change of author alone with a non-empty list gives `withheld`; a change of author with both lists empty gives `none`; a change of preset that leaves author and set the same gives `none`.
- With only the current turn loaded, a client draws `nothing withheld` after a predecessor with a non-empty list and draws nothing after a predecessor with no account, from `line` alone; the same with the account carried by `account_ref`.
- Reconnecting, replaying events and scrolling leave every past turn's lines as they were.
- A solo turn draws the lines.

Budget and manifest:

- The submit-time projection is never below the metered size of the rendered request, over: no grants, at a participant bound the request meets exactly and would pass by one line's bytes if the version line were left out of the projection; one tool; one hundred tools; mixed offered, withdrawn and withheld; MCP names of the greatest length the roster grammar allows (server 32, tool 128); a deferred set; counts and a bound at each digit boundary; a deliberate preset; and each request kind including repairs.
- A roster for which the added bytes take a submit over a participant's bound is refused with `budget`.
- The same roster builds the same manifest bytes and hash with and without this addendum.

## 8. Left out

- Telling the author that a tool was withheld.
- The tools of v8's proposers and critics.
- Telling a reviewer about another reviewer's tools.
- Binding the account into the candidate's canonical form (S2).
- Hashing reviewer or author templates in the manifest.
- Any change to an offer, to `tools.max_calls_per_turn` or its default, or to the participants reply and tab.
- A search provider for `web_search`.
- Resuming a turn's review after a restart.

## 9. Settled by the operator

- S1. Reviewers are told which tools the author had, and the chat shows when a granted tool was withheld.
- S2. An approval does not bind the account.
- S3. A reviewer does not block solely because the author did not use a tool it did not have, when the answer says plainly what it could not check.
- S4. The withheld line is drawn on change, not on every turn.

No point is open.

## 10. Disposition of review

**Revision 1** was blocked by both reviewers. Neither objected to S1 to S4. Every required change was taken in revision 2.

Codex, nine changes:

1. Taken: the limit is separate from availability at every request, the integration repair changes no list, `withdrawn` is a list of its own, and an MCP tool stays offered after a mid-turn gate closure (sections 1 and 2).
2. Taken: the referee's reasons apply to `web_search`, and one order of precedence is fixed for every tool (section 2), with the combinations tested.
3. Taken: the instruction forbids only a block made solely for not using an unavailable tool, keeps the general standard, says that an offer is neither access nor verification, and v8's requests name the account as the integrator's (section 3).
4. Taken: the restart and upgrade rules are deleted, a candidate without an account has none, the completed account belongs to its candidate, and `calls` is the engine's own counter read at the freeze, not a derivation from journal rows (sections 2, 4 and 6).
5. Taken: the bound is from the frozen roster and effective settings and covers every added byte and every request kind (section 6).
6. Taken: the manifest claim was wrong and is replaced by "unchanged" (section 6).
7. Taken: the engine sets the flag against a defined predecessor, absent accounts are distinguished from empty lists, and place, wrap and modes are stated with fixtures (section 5).
8. Taken: the body is collision-checked with the delimiter drawn again, and the provenance claim is narrowed to what enters the block (section 3).
9. Taken: an oversized account is carried by content reference (section 4).

Muse, twelve changes:

1. Taken, as Codex 1.
2. Taken: precedence in the code's order, `web_search` under the referee, `bash` in `execOffReason`'s order after `no_workspace`, the cross-check of granted against offered and withheld, a code for the unrecorded-names path, and `no_tool_calls` and `no_referee_model` marked unreachable for an author (section 2).
3. Taken: offered means advertised; the MCP and self-test cases are stated as the code behaves (sections 1 and 2).
4. Taken, by a different remedy: `calls` is the engine's counter at the freeze and `limit` is `calls` equal to the bound, so neither is derived from the journal and no per-kind counting rule is restated here.
5. Taken: all five parts (section 3).
6. Taken: the paragraphs' position, the eight request kinds and the tool-step continuation, the shared delimiter, the collision check and the validation of reasons (section 3).
7. Taken: a direct MCP tool is listed with its provider name, the name its evidence carries (sections 2 and 3).
8. Taken: both rules deleted, the within-run rule stated, the journaled-message claim corrected, round numbering, storage and `by_index` stated (section 4).
9. Taken: predecessor, broken chain, preset changes and the tool-less preset (section 5).
10. Taken: order in a running turn, wrap, width, modes, style and reference frames (section 5).
11. Taken: the formula, the long-name roster, the deliberate preset, and that submit may newly refuse (section 6).
12. Taken, as Codex 6.

Optional notes taken: section 9 no longer presents settled points as open; the fake-reviewer case is labelled as plumbing; section 1 states that the fail-the-dispatch rule can end a turn that completes today; section 3 states the evidence rule instead of a prohibition; section 4 says what the participants tab still does not show.

**Revision 2** was blocked by both reviewers, each finding its other revision 1 changes satisfied and accepting the two remedies that differed from the wording asked for (the engine's counter read at the freeze; the code `names_unrecorded` beside the fail-the-dispatch rule). Every required change is taken.

Codex, four changes:

1. Taken: a server-wide entry and a tool-specific entry resolve differently, and only the author's entries count (section 1), with the fixture.
2. Taken: the three lists partition the granted set at construction and after every withdrawal, and the advertised tools are compared as identities with the helpers left out (section 2), with the cases.
3. Taken: the engine records the display state `line`, carried in the event, the turn record and beside `account_ref`, so a client needs only the current turn (sections 4 and 5).
4. Taken: the bound is the rendered size of a maximal stand-in account built by the same builders, so the version line and every join are in it (section 6), with the tight boundary case.

Muse, four changes:

1. Taken, as Codex 1.
2. Taken, as Codex 4.
3. Taken: a tool-step continuation is required only of the kinds that carry definitions (section 7).
4. Taken: `not_granted` joins the reasons not expected in an author's account, and section 7 names the run reasons an author's account can reach.

Optional notes taken: the gate reason is said to be a local server's; section 4 says which message journals the block; the lines wrap by the word rule in every mode, as the prompt does; v8's sentence is a paragraph of its own. Muse's note on the code, that roster load does not refuse a deliberate integrator granted `web` on an endpoint with no referee model, is why section 2 says load "is meant to" refuse it; the defect is outside this addendum.

**Revision 3 terminal votes.** Codex: APPROVE (each of its four revision 2 required changes "Satisfied"; "New required changes: **None.**"; "S1–S4 remain settled."). Muse: APPROVE (each of its four revision 2 required changes "Satisfied"; "New required changes: none."; "no objection to S1–S4"). Codex noted that `origin/main` had advanced to `b4b05344345aba455b8b4735688990dd16bc99c3`, a change that adds OQ-13 and no code. Neither offered an optional note that asks for a change of text. There are no open points. Operator, November 30, 2026: "Draft the reviewer-told-the-author's-tools addendum", and, on the three points revision 1 left open, "defaults are fine". Voted on the text of revision 3 at 34,194 bytes, SHA-256 `cb952724cbc864fc57022248bfd6e4a28716ba04dd57a318189d9ad02c429410`; this paragraph is the only difference between that text and this one. The record is `review/2026-11-30-v5-addendum-1-rev3-review.md`.
