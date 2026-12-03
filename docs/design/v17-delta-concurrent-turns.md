# v17 delta: several turns at once

Revision 5, DRAFT, dated December 2, 2026. Author: Fable. Not approved, not hash-bound. Revision 1 (20,745 bytes, SHA-256 `54792266c0016a61207b2458e9829dd9c83a155f06bee7c9790861f40241b837`) revision 2 (31,648 bytes, SHA-256 `835f37632b4280dc742d88deda6694a85732caa2ec77174250bc4c4f648b4fb9`) revision 3 (40,863 bytes, SHA-256 `4c3e9ef3acff17340668739051141cef1f0fd89cc945354a8a53b15c0b0b77ac`) and revision 4 (44,000 bytes, SHA-256 `49cb7a327bf367d48e48667a4723646beaa682ceab9e6d42eef33ac121fac01f`) were each blocked by Codex on December 2, 2026; section 12 records the rounds. Muse did not review: its quota was exhausted. It amends v4 (sections 1b, 2, 3, 7 and 10), v5 (section 3, "Conversations"; section 5, "Switching while a turn runs"; section 6, "Apply", "Exclusive access"), v6 (section 1, "Status line"), v9 (section 5, the apply's exclusivity), v14 (section 10, "After an apply"), v15 (section 7, "At apply") and v5 addendum 1 (section 2, the account's lists and reasons), and says how v10, v11, v12, v14 and v15 read under it. Code was read at `01279d9`.

## 0. Why

On December 2, 2026 the operator asked why, with pools of several requests per endpoint, several syndic windows cannot each have a conversation in flight at once.

The answer is one rule. v4 section 3 says "One turn at a time in the alpha", and v5 section 3 extends it across conversations: "while any turn is open, a submit to any conversation is refused with `busy`". A pool bounds requests; it never admits a second turn.

Much of a turn is already its own: its budget, deadlines, tool-call counts, staging, observations, change set and deliberate phases. Recovery already ends every unfinished turn, and the journal has one writer. What rests on the rule is the rest, and it is not small: the engine's record of what each participant is doing, which is kept per participant; the exclusivity of an apply and of the git operations; events that do not say which turn they belong to; what `status` reports; the TUI's single current turn; and the lifetime of MCP instances and their directories.

This delta lifts the rule to one open turn per conversation, and settles each of those.

## 1. What stands, and the changed rules

Everything of v4 to v16 stands except what is named here. In particular: admission is serialized as today, one submit at a time, and v15's rule that acceptances are taken under that serialization is unchanged; a turn's state machine, deadlines, budgets and bounds; the pools and their holds; v10's health, cooldowns and trials; the referee; the history document and `context_hash`; every rule of apply other than who it excludes; the journal's single writer, and v4 section 4a's rule that a reservation is made inside the transaction that begins the attempt. `open-questions.md` OQ-3, whether that guarantee should be tested without the engine's lock, is left open as it is.

The changed rules:

- C1. v4 section 3, "One turn at a time in the alpha", and v5 section 3, "The engine still runs one turn at a time (v4 section 3), across all conversations": a conversation has at most one open turn; the engine has at most `engine.max_open_turns` (section 2).
- C2. v4 section 2, `submit`: "`error{code: "busy", turn_id}` if another turn is open". The refusals of section 2 replace it.
- C3. v5 section 6, "Exclusive access": "the engine runs one turn or one apply at a time". Section 4 replaces it.
- C4. v4 section 3, "Terminal delivery": deliveries are "queued behind nothing of a later turn since the alpha runs one turn at a time". A delivery now queues in its pool behind whatever was queued before it, of any turn (section 3).
- C5. v4 sections 2 and 7: a participant's state is one value. Section 3 separates the participant's own state from its activity, which is per dispatch.
- C6. v5 section 5, "Switching while a turn runs", and v6 section 1, "Status line": the TUI shows the open turn of the conversation it has open, not the engine's (section 7).
- C7. v4 section 2, "Handshake": the client and the engine each declare that they understand several open turns, and each refuses the other when it does not (section 6). This delta assigns no protocol version of its own.
- C8. v14 section 10, "After an apply": the automatic chain has one more condition (section 4).
- C9. v15 section 7, "At apply": "a second conversation on the same workspace shares the workspace's acceptances and gains no concurrency by it". It shares the acceptances, as written; it may now run beside the first, and each turn still reads its instructions at its own submit under serialized admission.
- C10. v5 addendum 1 section 2: an MCP tool never moves to `withdrawn`, and the reasons are a closed list. A server whose persistent directory is found locked at a call moves its tools to `withdrawn`, and `state_in_use` joins the reasons, for `withheld` and for `withdrawn` (section 4).

"Open" means in any non-terminal state, as today. A terminal turn is not open, as today. It is called *finishing* below while any of its terminal deliveries is queued or in flight, a cancellation of one of its requests is not yet confirmed, or one of its MCP instances has not ended. A conversation can have an open turn and several finishing ones at once.

## 2. Open turns

**The rule.** A submit is admitted when its conversation has no open turn and the engine has fewer than `engine.max_open_turns` open turns.

**The setting.** `engine.max_open_turns`, an integer of at least 1, default 1. With the default the engine admits one turn at a time as it does today. Not everything is as today at 1: the refusal's detail (below), the client declaration of section 6, the rule for discard (section 4) and what the TUI's commands act on (section 7) change whatever the value.

The default is 1 and not higher because a second turn is not free: it spends its own budget, it competes for the same pool slots, and with a pool of one request it waits behind the first turn's requests while its own deadlines run (section 3). The operator opts in, having sized the pools.

**Refusals.** v4's order of refusals is kept, and v11's list of global refusals with it. In the place `busy` has in that order, the tests are, in this order:

1. An apply or a git operation that excludes this submit is running (section 4): `error{code: "busy", detail: "apply", turn_id}` or v14's refusal, as today.
2. The conversation has an open turn: `error{code: "busy", detail: "turn", turn_id}`, that turn, as today.
3. The engine has `engine.max_open_turns` open turns: `error{code: "busy", detail: "limit", turns_open: [turn_id], max_open_turns}`.

Test 1, for a files-only apply, needs the submit's workspace, before the later refusals that validate it. The root tested is: for a conversation that exists and records a workspace, the recorded one, whatever the request supplies, so a request that would later be refused `workspace_mismatch` is refused `busy` first when an apply excludes the recorded root; for a new conversation, and for an existing one that records none and would adopt the request's, the root the request supplies; and for a conversation id the engine does not know, or a root that cannot be resolved, every root, so such a submit is refused `busy` while any apply runs. No later refusal is moved ahead of `busy` by this.

Test 2 needs the conversation and nothing else of the request; a submit naming an unknown conversation that passes tests 1 and 3 fails v4's later refusal as today, and one that creates a conversation passes test 2. None of the three needs the preset, so v11's rule that a selected submit is refused globally before any candidate is evaluated is unchanged. Deduplication by `submission_id` still comes first. A refused submit is not recorded, as v4 has it: its `submission_id` may be used again, and may then be admitted.

The tests and the creation of the turn are in the one transaction admission already is, under the engine's lock, so two submits arriving together are admitted or refused one after the other.

Nothing is queued: a refused submit is refused.

**Cancel, override.** Unchanged: each names its turn.

## 3. Sharing the pools

**Dispatches own their bookkeeping.** As built, the engine keeps what is running, queued, in flight, failing and being cancelled in maps keyed by participant, which is sound only while a participant works in one turn. The unit becomes the dispatch: one request to one participant for one attempt of one turn. Every record of activity (queued, running, in flight, cancelling, the result awaited) belongs to a dispatch and names its attempt and turn. Completing, failing, cancelling or dropping one dispatch changes that dispatch's record and no other: ending turn A's request to a participant neither clears turn B's queued or running dispatch to it, nor is A's completion held back because B's is still in flight.

This covers finishing turns as well as open ones: a terminal delivery, and a cancellation still unconfirmed after its turn ended, are dispatches of their turn and are tracked the same way.

**Holds** are as v4 has them: a claim on a pool or resource group that belongs to the attempt that left it. A hold left by one turn's attempt occupies its slot against every turn.

**The referee** borrows the slot of the dispatch that called it, as today: that one dispatch's slot, not the participant's. Cancelling the calling dispatch reaches the referee's request, and the slot is released or held exactly once.

**Pools.** A pool admits `concurrency` requests, whatever turns they belong to. Among the dispatches eligible to be sent, the order is arrival order. Eligibility is v10's, unchanged: a dispatch whose scope is cooling is passed over; a row in `trial` admits one attempt, its owner, across every model and pool it covers, and ownership is kept across that attempt's retries; an attempt that is `waiting` holds no slot; a suspension ends queued dispatches and does not cancel a request in flight. Those rules never asked which turn a dispatch belongs to, and still do not. No turn has priority and no slot is reserved for one. Arrival order does not make two turns alternate.

**One participant in several turns.** A participant may have a request in flight for each of several turns at once, when its pool has the slots and v10's gates admit them.

**A participant's state and its activity.** The states that are the participant's own (unprobed, v10's health and its `rate_limited`, a failure for the run) are one value, as today, and apply to every turn. What it is doing is a list with one entry per dispatch that is queued, in flight or being cancelled: the dispatch's attempt id, its turn, its phase, and `queued`, `running` or `cancelling`. One participant can have several entries for one turn: a cancellation of a review still unconfirmed and that turn's terminal delivery to the same participant, for instance. An entry is added, changed and removed by events that name its attempt, and by no other entry's events.

Where one line must be shown for a participant in a turn, the participant's own state is shown when it is not healthy. Otherwise the line is taken from its entries for that turn in this order: `running` before `queued` before `cancelling`, and among entries of one state a phase of the turn itself before a terminal delivery. With no entry, it is idle in that turn.

**Deadlines.** No deadline changes. Time a dispatch waits in a pool counts against its turn exactly as it does today, whether it waits behind its own turn's requests or another's. A turn that would have met its deadline alone can miss it beside another. Its remedies are the pool's `concurrency` and the deadlines.

**Budgets.** A turn's budget is its own and is reserved in the journal as today. There is no budget across turns, so `engine.max_open_turns` multiplies what the engine may spend at once.

**The execution gate.** v7's gate is the run's and stays so: a containment failure in one turn closes it for every turn.

## 4. The workspace

Several conversations may share a workspace. Under v7's required sandbox a turn does not write it: staging, observations and the change set are in the journal, and a command or a scratch MCP instance works on its own copy, with its own scratch directory and proxy for each call. v7's supported setting `sandbox = "none"` withdraws those guarantees for one turn, and so for two: a command of one turn can then change what another observes.

**Trees that overlap.** Two workspace roots *overlap* when, with both resolved to their canonical paths at the time of the test, one is the other or is an ancestor of it. A root that cannot be resolved overlaps every root. The test is by path. It does not see the same directory reached through two mount points or other aliases the canonical path does not collapse, and for a root renamed while a turn holds it open it uses the name the conversation records, not the directory v5 follows. Those are limits of the rule, stated and not solved.

**Apply, files only.** An apply of a turn with a change set and no effect set is refused `busy`, detail `turn`, naming one of them, while any turn is open in a conversation whose workspace overlaps the apply's; and a submit to such a conversation is refused `busy`, detail `apply`, while it runs. Turns in workspaces that do not overlap are not affected and do not affect it. Within the limits above, no turn observes a half-applied tree.

**Apply with effects.** An apply of a turn with an effect set keeps v9's rule whole: it is refused `busy` while any turn is open anywhere, and every submit is refused `busy`, detail `apply`, from its start to its end.

**One apply at a time,** across the engine, as today.

**Discard** writes nothing in the workspace. It is refused `busy` only while an apply runs, as v9 has it, and no longer because some turn is open.

**Overlapping change sets.** Two turns may each stage a change to the same file. v5 covers it: both are appliable until one is applied, and the other then fails its base check for that path.

**Git (v14).** v14 section 10 stands as written, with "a turn" meaning any open turn, in any workspace: `commit`, `branch` and a push with hooks do not run while a turn is open anywhere, and every submit is refused while one runs. Two workspaces can lie in one repository and share its `HEAD` and index, so the workspace is not the unit there, and this delta does not define a narrower one. v14's containment gate stays engine-wide.

**The chain after an apply (v14).** The automatic chain commits, so it needs the exclusion a `commit` needs, which a files-only apply no longer holds. At the moment v14 would start the chain the engine tests, under the admission lock and so atomically with any submit, that v14's conditions hold and that no turn is open anywhere. If so, it takes the engine-wide exclusion of a `commit` in that same step and holds it until the chain ends: every submit is refused `busy` meanwhile, as during a `commit`. If a turn is open, the chain is not started, and that is final for the turn: `chain_skipped{turn_id, reason: "turn_open"}` is journaled, the apply succeeded, its reply says the commit was not made and why, as v14 section 10 has it for a commit that is refused, and a repeated `apply` starts no chain. The operator has `/commit` once the turns have ended.

The test is made when the chain would start, not when the apply was admitted: a turn that was open in another tree when the apply began and has ended by then does not prevent the chain, and one submitted meanwhile does.

**MCP instances and persistent state.** v9 section 6 stands: a turn instance's persistent directory is keyed by server, participant and workspace; an instance holds its lock for its life; one that cannot take the lock is not started. Two turns can now need one directory at once, when they share a workspace, a participant and a server with `state = "persistent"`. This delta adds no reservation for that. The second turn is admitted, and v9's rule that a server which fails to start is not offered for the turn governs, in the two places a failure to take the lock can be found:

- Before the server is offered to a participant, where the engine starts the instance or tries its directory then: the server is not offered to that participant for the turn, with the reason `state_in_use` and the holder.
- At a call to a tool already offered, since a local instance starts when first needed: the call is not sent, no process is started and no instance start is recorded, as v9's contract for a locked directory has it; the call's result is an error naming `state_in_use` and the holder; and the server's tools are withdrawn from that participant for the rest of the turn, in v5 addendum 1's sense, with that reason.

The holder is named by what the engine can establish: the instance that holds the lock, by its instance id, and that instance's turn where durable evidence gives one. Where the lock is held and no instance of this journal can be shown to hold it, the reason says the directory is locked and names no holder. A turn is never guessed.

In both cases the unavailability lasts the turn: the holder releasing the directory later does not bring the server back within it. The next turn tries again.

An instance outlives its turn's terminal state until the backend confirms it ended (v9), and v9 keeps an instance unresolved after a containment failure. So "no turn is open" does not show a directory is free. An apply with effects is therefore refused, before any file is written or any effect dispatched, while any instance holding a directory one of its apply instances needs is unresolved: `error{code: "busy", detail: "mcp_state", instance_id, server, turn_id?}`. `turn_id` is present only where durable evidence gives the instance's turn; an instance left by an earlier run may have none (section 6), and the refusal then names the instance and the server and no turn.

**The run instance** is shared by every turn, as v9 already says of it.

## 5. The engine's lifecycle

**Graceful stop** (v4 section 1b). In order: new submits are refused `stopping`; dispatching stops, so that ending one turn starts no queued request of another; queued deliveries are dropped and no new terminal delivery is sent; every open turn is ended by the terminal path, `incomplete` with `engine_stop`, in submission order; requests in flight, deliveries included, are cancelled and waited for within one `stop_grace` for the whole stop, not one per turn; commands and MCP instances are cleaned up within their existing bounds; and the engine exits as today. What is not confirmed by then stays held.

**Recovery** (v4 section 6) is unchanged: it already ends every turn found in a non-terminal state.

**`status`.** `turns_open` lists every open turn in submission order. A new member `turns` lists every open and every finishing turn: `{turn_id, conversation_id, state, finishing}`, a `selecting` turn included from the moment it is created, and a terminal turn for as long as it is finishing, one whose deliveries are all still queued included. `participants[].state` is the participant's own state; each participant gains `activity: [{attempt_id, turn_id, phase, state}]`, section 3's list. Every turn named in `activity` is in `turns`.

`status` gains `unresolved_instances`, a list for the run with one entry for every MCP instance that has started and not ended, whichever run started it: `{instance_id, server, kind, participant?, turn_id?}`, `kind` being `turn`, `apply`, `listing` or `run`, and `turn_id` present only on durable evidence. It lists all of them; the execution gate's reason, which keeps only the first failure, is not a substitute. An instance with no turn is shown as the run's, and is assigned to no conversation and makes no turn finishing.

What `status` reports that is a fact of one turn, the roles in it, a deliberate preset's phases, the outcome of the turn's exec self-test, and which MCP servers the turn was offered, is reported for the turn the request names: `status{turn_id?}`. For an unknown id the reply is `error{code: "unknown_turn"}`. For a turn that is `selecting` or terminal, and when no turn is named, those turn-specific facts are absent, and only those: what the same structures report of the roster and the run, the exec configuration and start self-test, a deliberate preset's definition, a server's configuration, identity and pin state, is reported as today. The engine keeps what a turn was offered with the turn: one turn's MCP listing does not replace what `status` reports of another's. Where a reply reports a server's last listing as a diagnostic, it is the last by journal order.

## 6. The wire

**The declaration.** Both `hello` frames gain `features`, a list of strings. A client that understands this delta sends `"turns"` in its `hello`; an engine built with this delta sends `"turns"` in its reply.

- The engine refuses a client whose `hello` lacks it, with `error{code: "protocol"}`, whatever `engine.max_open_turns` is: such a client would attribute another turn's events to its own.
- The client refuses an engine whose reply lacks it: it closes the connection and says the engine is older than the client, before it sends any other request or reads any event. An engine from before this delta ignores the member it does not know and accepts the client, so a matching version number shows nothing; the reply's `features` is the evidence.

**Versions.** Compatibility is the base protocol version and the required features together. This delta adds a required feature and no version. It is built on protocol 2 or later: v10's wire changes come first. The numbers of the base are fixed by delta, not by build order: v10 is 2, and v14, whose text says only that the version is raised, is 3 and is not built before v10. So the combinations are: 2 without `turns` (v10 alone); 2 with `turns` (v10 and this delta); 3 without (v10 and v14); 3 with (all three). No two of them share both a version and a feature list.

**Every event says its turn.** The event frame gains `turn_id`, present on every event that belongs to a turn. The engine sets it when it creates the event; the journal's column is not enough as it stands, because some events that belong to a turn are written today without one. Those are named here and are attributed from now on:

- `participant_state` for a dispatch's activity: its turn. One for the participant's own state: none.
- An MCP instance's events and its connections' events: the turn of a turn instance; the applied turn of an apply instance; none for a listing instance made outside a turn and for the run instance.
- A containment outcome: the turn of the command or instance it concerns.
- A terminal delivery's events and a late result's: their turn, though it is no longer open.

Events that are the engine's, the roster's, a pool's (`capacity`) or a participant's own stay without a turn. No event body loses a field.

**Events from before.** A subscription can replay earlier runs, whose rows lack this attribution. The engine supplies a frame's `turn_id` for such a row only where durable evidence establishes it: the event's attempt, call or change set, or, for an MCP instance, a recorded connection or call of that instance that names a turn. An instance row alone does not: a turn instance's owner was recorded as its participant. Every other row that belongs to a turn in kind, a `participant_state`, an instance's start or end, a connection, a containment failure, is sent without a turn and marked `legacy: true`. Nothing is guessed from which turn was open.

A client applies a `legacy` event to no turn and no participant's activity. What such rows may still stand for is not lost with their attribution: a capacity hold left by an earlier run is reported as holds are today, and an unresolved instance is in `status.unresolved_instances` (section 5), whether or not its events could be given a turn.

**Subscription** is unchanged: one stream of everything. A client that shows one conversation ignores the content of the others, and keeps their turns' states and its participants' activity, which it needs for section 7.

## 7. The TUI

**What it keeps.** For every conversation, its open turn, if any, with its state, and the ids of its finishing turns, of which there can be several; for every participant, its own state and its activity entries by attempt. It builds both from `status` (`turns`, `activity`) when it attaches or reconnects, and keeps them current from the stream by each frame's `turn_id`. A `selecting` turn is known from `status.turns` and from the event v11 emits when it is created.

**Its turn.** The TUI's current turn is the open turn of the conversation it has open, if there is one. Every place that today shows or acts on "the current turn" uses it: the status line, the progress line, the participants tab, the drawer's default, `/cancel`, `/drafts`, the tick, the exit message. A turn of another conversation is never the TUI's current turn. It asks `status` for its current turn's facts by naming it.

**Status line.** As v6 and addendum 1 have it, for that turn; `idle` when the open conversation has no open turn, whatever runs elsewhere. Nothing is added to it.

**The participants tab** shows each participant's own state when it is not healthy, as v10 has it; otherwise its activity in the TUI's current turn; and, for a participant with no activity there and some in another conversation's turn, `busy elsewhere`. A pool's occupancy is across all turns, as today.

**`/cancel`** cancels the TUI's current turn only. With none: `no open turn in this conversation; nothing sent`.

**Submit refusals.** Detail `turn`: as today, `; turn <short> is open in this conversation`. Detail `limit`: `busy: <n> turns are open, the most engine.max_open_turns allows`. Detail `apply`: as today. The input is kept in each case.

**The conversation list** marks every conversation that has an open turn, with the turn's state.

**`/new` and `/switch`** leave a running turn alone and say that it keeps running, as v5 section 5 has it; the message names the turn of the conversation being left, taken before the switch. A submit from the new conversation is admitted, within the limit.

**Apply.** A refusal for a turn open in an overlapping workspace says which: `busy: turn <short> is open in conversation <short>, whose workspace this one overlaps`. Detail `mcp_state`: `busy: MCP server <server> of turn <short> has not ended (instance <short>)`, and where the refusal names no turn, `busy: MCP server <server> has not ended (instance <short>)`. The participants tab lists the run's unresolved instances, each with its server and its instance id, and its turn where one is known.

**Two clients, one conversation.** Unchanged: both show the same turn, and either can cancel it.

## 8. How the deltas not yet built read

None of these is built at `01279d9`. Each stands; where its text says "a turn is open" or "the open turn", it reads as follows.

- **v10 (failure handling).** Section 3 above restates its gates and changes none. A turn waiting between retries is open. Its protocol version stands.
- **v11 (selecting).** "A `selecting` turn is the open turn for `busy`": it is its conversation's open turn, and counts toward `engine.max_open_turns` from its creation. Its candidates are evaluated as v11 has it; nothing in section 2 depends on the preset.
- **v12 (reload).** "If `force` is not true and a turn is open": if any turn is open; the reply names the first by submission order and carries `turns_open`. A forced reload ends every open turn by section 5's stop sequence. The separate unforced refusal for a delivery in flight, and the rule that an apply refuses a reload whatever `force` is, stand.
- **v14 (git).** Section 4 above.
- **v15 (instructions).** Unchanged. Its rules rest on admission being serialized, which it still is. Each turn reads its instructions at its own submit.

## 9. Acceptance

Each line is tested through the engine or the control socket with the fake adapter, and the TUI lines through the TUI. "Limit 2" means `engine.max_open_turns = 2`.

The default:

- With no setting, a submit while a turn is open is refused `busy`: detail `turn` for the same conversation, detail `limit` for another. The existing tests of `busy` pass with their expectations changed only in that detail.

Admission:

- Limit 2: with a turn open in A, a submit to B is admitted; both reach their terminal states; each has its own budget record, deadlines, tool-call counts, observations, staging and history.
- Limit 2: a second submit to A is refused, detail `turn`. With two open, a submit to a third conversation is refused, detail `limit`, with both ids and the limit.
- Two submits to two conversations sent together at limit 1: exactly one is admitted. Two to one conversation at limit 2: exactly one.
- An admitted submit retried with its `submission_id` replays its reply. A refused one is not recorded: retried after the contention clears, it is admitted.
- Refusal order: a submit that is both over the limit and names an unknown preset is refused `busy`; `stopping` and `probing` still come before `busy`.
- v11: a `selecting` turn counts toward the limit and is its conversation's open turn; a selected submit is refused `busy` before any candidate is evaluated.
- `cancel` of B's turn ends it and leaves A's running.
- During a files-only apply in `/repo/a`: a submit to an existing conversation that records `/repo/a` and supplies `/repo/b` is refused `busy`, not `workspace_mismatch`; a submit creating a conversation in `/repo/b` is admitted and one creating a conversation in `/repo/a/sub` is refused `busy`; a submit to a conversation with no workspace that would adopt `/repo/a` is refused `busy`; a submit naming an unknown conversation is refused `busy`, and after the apply is refused as unknown.

Dispatches and pools:

- A pool of 1 shared by two turns: their requests never overlap; the waiting dispatch is `queued` for its turn.
- A pool of 2: one participant has two requests in flight, one per turn. Completing the first leaves the second running and recorded; cancelling the second leaves the first's result accepted.
- A turn ends while the same participant is queued for another turn: the other's queued dispatch is still sent.
- A terminal delivery of an ended turn and a request of a later turn to the same participant: each completes and is recorded for its own turn; the delivery queues behind what arrived before it.
- A cancellation unconfirmed when its turn ended keeps its hold, against both turns, until released.
- One participant with an unconfirmed cancellation and a queued terminal delivery in the same turn has two activity entries; confirming the cancellation removes one and leaves the other; the one line shown for it follows section 3's order.
- A referee call made by one turn's dispatch uses that dispatch's slot; cancelling that dispatch cancels the referee's request and the slot is released once.
- v10: a cooldown earned in one turn passes over the other turn's dispatches in its scope; a trial owned by one turn's attempt keeps the other turn's dispatch queued, across the owner's retries; a suspension ends both turns' queued dispatches and cancels neither's request in flight.
- A turn whose dispatch waits past its deadline behind another turn's request ends as that deadline ends it today.
- A containment failure in one turn closes the execution gate for the other.
- Two turns' commands and scratch MCP instances have separate scratch directories and proxies, and neither turn's observations name the other's.

Workspace:

- Two turns in one workspace stage a change to the same path; the first applied succeeds and the second fails its base check for that path.
- A files-only apply is refused while a turn is open in the same workspace, in a workspace that is an ancestor of it, in one that is a descendant, and in one that is a symbolic link to it; it is admitted beside a turn in a workspace that does not overlap, and that turn runs on undisturbed. During it, a submit to an overlapping workspace is refused and one to another is admitted.
- A workspace root that cannot be resolved overlaps every other.
- An apply with an effect set is refused while any turn is open anywhere, and every submit is refused during it. A second apply is refused while one runs.
- A discard while a turn is open elsewhere is accepted.
- Git: `commit` is refused while a turn is open in a sibling workspace of the same repository, and in an unrelated one; a submit anywhere is refused while a `commit` runs.
- The chain: a files-only apply that ends its file phase while another workspace's turn is still open starts no chain, journals `chain_skipped`, replies that the commit was not made and why, and a repeated `apply` starts none. One whose neighbouring turn ended during the file phase starts the chain. A submit sent as the chain is admitted is either admitted first, and the chain is skipped, or refused `busy` until the chain ends; never both running.
- Persistent MCP state, found before the offer: the second turn in one workspace with the same participant and a persistent server is admitted, and the server is not offered to that participant in it, with `state_in_use`, the holding instance and its turn.
- Found at the call: the tool was offered, the call is not sent, no process starts and no instance start is recorded; the result names `state_in_use`; the server's tools are withdrawn for the rest of that turn, and stay withdrawn after the holder releases the directory. The next turn's instance starts.
- An apply with effects is refused, detail `mcp_state`, while a terminal turn's instance holding a directory it needs has not ended, and is admitted once it has.
- A journal from before this delta with two unresolved turn instances whose rows record only a participant as owner, one of them holding a directory an apply with files and effects needs: a client attaching sees both in `status.unresolved_instances`, with no `turn_id`, in no conversation; the apply is refused before any file is written or any effect dispatched; the refusal carries that instance's id and server and no `turn_id`, and the TUI shows the wording without a turn. A turn submitted after that has the local server's tools withheld with `containment_unverified`, as v9 section 6 and v5 addendum 1 section 2 have it when recovery could not confirm an instance ended, that reason coming before any other; both instances stay listed, with no turn.
- With the execution gate open, a directory locked by a holder no instance of the journal accounts for: the server is withheld with `state_in_use` and no holder is named.

Lifecycle:

- A graceful stop with one turn running, one with a dispatch queued, one waiting between retries and one finishing with a delivery in flight: no new request is sent after the stop begins; each open turn ends `incomplete` with `engine_stop`; the delivery is cancelled; the whole stop takes one grace period.
- A restart after a crash with two open ends both `engine_restart`.
- v12: an unforced reload with two open is refused and names the first; a forced one ends both.

Wire and `status`:

- A client whose `hello` lacks `turns` is refused `protocol`, at any limit. A client that declares it, attached to an engine whose reply lacks it, closes the connection with a message that the engine is older, having sent no further request. Each of the four combinations of base version and feature is accepted by its own kind and refused across kinds.
- Every event that belongs to a turn carries it in the frame, including dispatch activity, a turn instance's and its connections' events, a containment outcome, a terminal delivery and a late result. With two turns open, each event's frame names the turn that produced it, and each turn's events are in a valid order for that turn.
- Replaying a journal written before this delta: events with an attempt, call or change set are attributed; an instance with a recorded connection or call naming a turn is attributed; an instance row that records only a participant as owner, its start, end, connections and containment failure, and an unattributable `participant_state`, are sent `legacy` and change no turn's activity. An unresolved instance and a capacity hold from that journal are still reported by `status`.
- `status.turns` lists open and finishing turns, a `selecting` one included, and a terminal turn all of whose deliveries are still queued; `activity` lists each participant's dispatches by attempt, and every turn it names is in `turns`. A client attaching at that moment marks that conversation's finishing turn. With no turn named, the exec, deliberate and MCP members still carry the run's and the roster's facts. `status{turn_id}` gives that turn's roles, phases, exec self-test and offered MCP servers, differing between two turns whose listings differ; an unknown id is `unknown_turn`; a `selecting` or terminal turn has none of them.

TUI:

- Two TUIs on one engine, in two conversations, limit 2: each submits, each shows its own turn in the status line, progress line and participants tab, and nothing of the other's content; each one's `/cancel` ends its own turn only.
- A TUI whose conversation has no open turn shows `idle` while another conversation's turn runs; a participant working only there reads `busy elsewhere`; an unhealthy participant shows its own state in both.
- Attaching, reconnecting and switching while two turns are open, one of them `selecting`: the conversation list marks both, and the TUI adopts the one in its conversation.
- `/new` while a turn runs names that turn in its message, and a submit from the new conversation is admitted.
- Each refusal text of section 7, with the input kept.

## 10. Left out

A queue of submits. Priorities or reserved slots between turns. More than one open turn in a conversation. A budget across turns. Relaxing the exclusivity of an apply with effects, or of the git operations, to less than the engine. Reserving a persistent MCP state directory at admission. Showing other conversations' turns in the status line. Per-conversation subscription.

## 11. Open, for the operator

Each is the author's choice. Codex's view of each in revision 1 is in section 12.

- O1. The unit is the conversation: one open turn per conversation, and conversations in one workspace may run together. One open turn per workspace would be simpler for apply, though it would still need the rules for git and for MCP instances, and would refuse the common case of two conversations about one repository.
- O2. `engine.max_open_turns` defaults to 1.
- O3. An apply with effects, and the git operations that change a repository, stay exclusive across the engine. With several conversations in flight, an effect cannot be applied and a commit cannot be made until all are idle; a files-only apply can, beside turns in other trees, but is committed automatically only if no turn is open when its files are done.
- O4. A contended persistent MCP state directory does not refuse the second turn: the server is not offered to that participant, or is withdrawn at its first call, for the whole of that turn, under v9's rule for a server that fails to start, and the record names the holding instance, and its turn where that is established. Revision 1 refused the submit instead; doing that soundly needs a reservation that covers a `selecting` turn's candidates and lasts until an instance has ended, which this delta does not build.
- O5. The status line says nothing about turns elsewhere; the conversation list and the participants tab do.
- O6. No fairness between turns beyond arrival order among eligible dispatches.
- O7. The client and the engine each declare the feature in `hello` and each refuses the other without it; no protocol version is assigned here, and the base versions are fixed as v10 at 2 and v14 at 3.

## 12. Record of review

**Revision 1, December 2, 2026.** 20,745 bytes, SHA-256 `54792266…5f41b837`. Blocked by Codex against `01279d9`. Muse did not review. Codex would ratify O1, O2, O3, O5 and O6 (with v10's eligibility), and not O4 as written. Its eleven required changes and where each is met:

| | Required change | Where it is met |
|---|---|---|
| 1 | Ownership below "one state per turn": dispatches, finishing turns, holds, the referee's slot | Section 3, "Dispatches own their bookkeeping", "Holds", "The referee" |
| 2 | The pool rule against v10; no promise of alternation; amend v4's delivery sentence | Section 3, "Pools"; C4 |
| 3 | Finish the admission rule, `selecting` included; the MCP test needs a preset | Section 2, "Refusals"; the MCP admission test is withdrawn (section 4, O4) |
| 4 | Directory exclusion must follow instance lifetime | Section 4, "MCP instances and persistent state" |
| 5 | Overlapping workspaces; `sandbox = "none"` | Section 4, opening and "Trees that overlap" |
| 6 | Repository scope for git; chains inside a files-only apply | Section 4, "Git" and "The chain after an apply"; C8 |
| 7 | The snapshot replies and how the TUI rebuilds its state | Section 5, "`status`"; section 6, "Subscription"; section 7, "What it keeps" |
| 8 | The journal does not record a turn for every event; legacy replay | Section 6, "Every event says its turn" and "Events from before" |
| 9 | Protocol versions independent of build order | Section 6, "The declaration"; C7 |
| 10 | The actual stop sequence | Section 5, "Graceful stop"; section 8, v12 |
| 11 | Two invalid acceptance lines; the missing cases | Section 9 |

Optional notes taken: O1's alternative restated; "changes nothing" at the default narrowed (section 2); OQ-3 left open explicitly (section 1).

**Revision 2, December 2, 2026.** 31,648 bytes, SHA-256 `835f3763…648b4fb9`. Blocked by Codex against `01279d9`. Codex held revision 1's requirements 1, 2, 5 and 10 satisfied, 3, 4, 6, 7, 8 and 11 partly, and 9 not; it would ratify O1, O2, O3, O5 and O6, and not O4 or O7 as written. Its seven required changes, each taken:

1. The declaration protected the engine from an old client and not the client from an old engine, and the base versions were left to build order. Section 6 now has both sides declare and refuse, and fixes the base versions and the four combinations.
2. v9's outcome for a directory that cannot be locked was misstated. Section 4 now gives both places it is found, before an offer and at a call to an offered tool, and keeps v9's turn-long unavailability.
3. Legacy MCP events can be as unattributable as legacy participant states. Section 6 attributes only on durable evidence, marks the rest `legacy`, and keeps holds and unresolved instances visible through `status`.
4. The activity snapshot was incomplete. Finishing now includes queued deliveries (section 1); activity is per dispatch, with an order for the one line shown (section 3); `status.turns` and the TUI keep several finishing turns (sections 5 and 7); shared facts stay when turn facts are absent (section 5).
5. The workspace tested by the first `busy` test was not chosen. Section 2 chooses it for each kind of submit.
6. The chain's timing, exclusion and reply. Section 4 tests at chain start, atomically with admission, holds a commit's exclusion through the chain, and records a skipped chain as final.
7. The acceptance cases for all of these are added (section 9).

Optional note taken: v15 section 7's sentence about a second conversation is amended (C9). Not taken: limitation tests for renamed roots and case-insensitive aliases; the limits are stated in section 4 and are not behaviour to assert.

**Revision 3, December 2, 2026.** 40,863 bytes, SHA-256 `4c3e9ef3…0b0b77ac`. Blocked by Codex against `01279d9`. Codex held revision 2's requirements 1, 4, 5 and 6 satisfied and 2, 3 and 7 partly, and would ratify O1 to O7, O4 subject to its one required change, which is taken: an unresolved instance whose turn cannot be recovered could not be named by a refusal that required a turn, and `status` had nowhere to report it. Section 5 adds `status.unresolved_instances`; section 4 makes the turn optional in the `mcp_state` refusal and in `state_in_use`; section 7 gives the wording without a turn; section 9 adds the case, with two such instances.

Optional note taken: v5 addendum 1 section 2 is listed as amended (C10).

**Revision 4, December 2, 2026.** 44,000 bytes, SHA-256 `49cb7a32…21fac01f`. Blocked by Codex against `01279d9`, with the previous required change held satisfied and O1 to O7 all supported. Its one required change, taken: the new acceptance case expected `state_in_use` for a turn submitted while recovery had left instances unresolved; the execution gate is closed then, and the reason is `containment_unverified`, which comes first. Section 9 now says so, and tests `state_in_use` without a known holder separately, with the gate open. Optional note taken: O4's summary names the holder as section 4 does.
