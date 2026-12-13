# v24 delta: what a program that drives the engine needs. Looking a submit up, forking a conversation, and binding a submit to the configuration it checked

Revision 7, DRAFT, dated December 11, 2026. Author: Fable. Revision 1 was blocked by Codex (two required changes) and by syndic (eight), revision 2 by Codex (two) and by syndic (five); revision 3 was approved by Codex and blocked by syndic (two); revision 4 was approved by Codex and blocked by syndic (one), and so were revisions 5 and 6; section 9 records the rounds. Not approved, not hash-bound.

Status: a design delta. It adds three requests (`submission`, `conversation_create`, `preset`), members to the `turn`, `conversation` and `conversations` replies and to one refusal, one member to `submit`, three feature names, and one table and three columns to the journal. It changes no prompt, no review rule and no outcome of any turn. It amends ratified text in six places, each named where it happens: v5 section 3 in three (when a conversation is created, which turns a history includes, which turns make a turn file-tainted); v21 section 2 in one (what `/name` does, and what name the TUI shows, in a conversation with no turn); the order of a submit's tests in v4 section 2, as v17 section 2 keeps it and v23 section 2 applies it to a retry; and the request identity of v5 section 3 and v23 section 2. Code was read at `963ef3f6` and again at `d54d8157`.

## 0. Why

Until now the engine's only client has been a person at the TUI or at `syndic run`. A second kind of client is being built: a program that holds its own durable state, submits turns on a person's behalf, and must be able to say afterwards exactly what happened to each one. Its requirements were written down on December 10 and 11, 2026 against the engine as it stood, and checked against the code for this delta. Four of them cannot be met by the wire as it is.

1. **A lost reply to `submit` cannot be resolved without risking a start.** The engine deduplicates by `submission_id`, so sending the submit again returns the turn if it was admitted. If it was not admitted, sending it again admits it. A program that must not start work it has since decided against has no request that answers "was this admitted?" and nothing else. Nor can it ever learn that an unadmitted submit will stay unadmitted: a refused submit is not recorded (v4, kept by v17 section 2), and a frame still in the socket's buffer may be read later.
2. **A conversation cannot be continued from an earlier point without losing what came after.** `context_from_turn` leaves out the turns before a turn; nothing leaves out the turns after one while keeping both lines. A client with two lines of work from one starting point must today copy text into a new conversation as input, which loses the engine's record of what the earlier turns were: their state, their label, their change sets, and their file taint.
3. **A submit runs under whatever the configuration is when it arrives.** A client that showed a person which participants a preset sends their text to cannot make the turn conditional on that still being so, and cannot read what a preset is from the socket at all: `status` names the presets and describes the participants, and does not say which participant holds which part in which preset, or with which tools.
4. **A turn does not say which submit made it.** `submission_id` is on the `turn_submitted` event and in no reply, so a client that wants to know whether a turn of a conversation is one it submitted must have read the event stream since before the turn.

The engine already has the hard parts: admission is one transaction under one lock and queues nothing; `cancel` names its turn; `turn`, `transcript` and `content` recover a turn's state and content after any interruption. This delta adds only what is missing.

## 1. What stands, and the terms

Everything in v4, v5, v9, v17, v21, v22 and v23 stands except the six amendments this delta names: three of v5 section 3 and one of v21 section 2 in section 3 below, and the two of a submit's tests and identity stated here.

**Amendment of the order of a submit's tests (v4 section 2, kept by v17 section 2, applied to a retry by v23 section 2).** The order is: the engine's state (a submit to an engine that is probing is refused `probing`, as now, before anything else); `submission_id` present; deduplication; then two new tests, `submission_closed` (section 2) and `configuration_changed` (section 4), in that order; then every other test in the order those documents give. A retry is a submit and takes the same two tests in the same place. A submit during probing therefore receives `probing` and none of deduplication, `submission_closed` or `configuration_changed`.

**Amendment of the request identity (v5 section 3, v23 section 2).** The stored hash by which a replay is told from a conflict gains `require_manifest_hash` (section 4) when the member is present. A request without the member hashes exactly as before, so every stored hash stays valid, and a replay that adds, removes or changes the member is `submission_conflict`.

Otherwise, in particular: admission and its refusals (v4, v17 section 2); deduplication by `submission_id` coming first; "nothing is queued: a refused submit is refused"; a name is never used for a model (v21 section 2).

- **A turn's own conversation** is the conversation whose id its row records. It never changes.
- **Parent, child, fork point.** A conversation may record one *fork point*: a turn. The fork point's own conversation is the child's *parent*. A conversation with no fork point is a *root*.
- **Inherited turns** of a conversation: none for a root. For a child, the inherited turns of its parent that the parent's fork-point rule gives (recursively), followed by the parent's own turns from its first through the fork point, inclusive, in the parent's order.
- **Line.** A conversation's line is its inherited turns followed by its own turns, in that order. A root's line is its own turns.
- **Request id.** The `id` a client puts on a frame and the engine echoes on the reply (v4 section 2). It is not `submission_id` or `creation_id`, and a client may send the same request again under another one.
- **Members and lengths, for the three requests this delta adds.** A member of a request's body is identified by its name as the JSON string decodes, compared byte for byte with the names this delta gives: case is not folded, so `From_turn` is not `from_turn`, and `"name"` and `"\u006eame"` are the same name. A member whose decoded name is none of the request's is ignored, as v21 section 2 has it for `conversation_name`, and is no part of any hash. A body that gives one of the request's own member names twice, in any spelling, is refused `bad_request` before the journal is read or written, for each of the three requests: `submission` with two `submission_id` members closes neither id, and `preset` with two `name` members describes no preset. A length in bytes is of the string as decoded, in UTF-8, not of its spelling on the wire.
- **Form before state, for the same three requests.** The tests of a request's form are made before any test of the engine's state, so `probing` and `stopping` are answers only to a request whose form passed. The form is: the request id within its bound, for `submission` and `conversation_create`; each of the request's own members present where it is required, a well-formed string or value as the request's section says, and within its bound; no own member name given twice; and, for `conversation_create`, the rest of step 1 of section 3. A failure of form is `bad_request` in every state of the engine, and writes and reads nothing of the journal. Where more than one test of form fails, the detail is `request_id_too_long` when the request id is over its bound, and otherwise that of any one of the failures.
- **Configuration identity.** The `manifest_hash` of the run, as `hello` returns it once the run has one. It is fixed for a run. It covers the roster as loaded: the participants, the presets, who holds which part, and the grants as the roster spells them. It does not cover what v9 section 8 lets change within a run (section 4 says what that is and why it can only restrict). A later delta that lets the roster change within a run must say what this identity becomes, and must change it whenever a member of the `preset` reply that section 4 calls bound could change.

## 2. Looking a submit up, and closing it

**The request.** `submission{submission_id, close?}`. `submission_id` is required, non-empty and at most 256 bytes; a longer one is `bad_request` with detail `submission_id_too_long`, and nothing is written. `submit` itself puts no such bound on an id, so an id over 256 bytes can be neither looked up nor closed, and a client that needs either keeps its ids within the bound.

**The request id is bounded too.** A `submission` frame whose request id is longer than 128 bytes is refused `bad_request` with detail `request_id_too_long` before the journal is read or written. (Where that refusal does not itself fit a frame, v4's rule for an oversized reply applies; nothing was written either way.) With both bounds, every reply this request can give is within the frame bound, so a `submission` that the engine acted on is never answered `frame`, and a close that wrote is answered `closed`. A client that receives `frame` or `request_id_too_long` knows that this request wrote nothing, and sends the same body under a shorter request id. `close`, when present, is the JSON value `true`; any other value is `bad_request`.

**The reply.** `{submission_id, outcome, turn_id?, conversation_id?, closed_at?}`. `outcome` is one of:

- `admitted`: a turn was created for this `submission_id`. `turn_id` and `conversation_id` are that turn's. Nothing else about the turn is returned; `turn{turn_id}` gives it.
- `closed`: no turn was created for it, and none ever will be (below). `closed_at` is when it was closed.
- `unknown`: no turn has been created for it and it is not closed. This says nothing about the future: a submit carrying it that is still to be read, or is sent later, may be admitted.

**It starts nothing.** The request reads the journal and, with `close`, may write one row. It creates no turn, no conversation and no event, dispatches nothing, and takes no turn's exclusivity. A lookup (no `close`) is answered in every state in which `conversations` is answered, including while the engine is probing or stopping, and while a turn or an apply runs.

**Closing.** With `close: true`, in one transaction under the engine's lock: if a turn exists for the id, the reply is `admitted` and nothing is written; if the id is already closed, the reply is `closed` with the first closing's time and nothing is written; otherwise a row is written to `closed_submissions{submission_id, closed_at}` and the reply is `closed`. A close that would write is refused `stopping` while the engine is stopping and `probing` while it is probing, and writes nothing; the two answers of a close that write nothing (`admitted`, and `closed` for an id already closed) are given in both states.

**What is final.** Only a received `admitted` or `closed` is final. `unknown`, `stopping`, `probing`, `bad_request`, `frame` and a lost reply to a close each settle nothing about the id: the client asks again, of this run or of the next. A close whose reply was lost is safe to send again, since it returns the first closing's time.

**A closed id is never admitted.** In `submit`, immediately after deduplication and before every other test, in the same transaction that admission is: a `submission_id` that is closed is refused `error{code: "submission_closed", closed_at}`. Deduplication still comes first, and the two cannot both apply, because a close writes nothing when a turn exists. Because the close and admission are each one transaction under the one lock, exactly one of them wins for a given id, whatever order frames are read in.

So a client that lost a reply does this, and never sends the submit again: `submission{submission_id}`; on `unknown`, either wait and ask again, or `submission{submission_id, close: true}`, repeated until the answer is `admitted` or `closed`, which is final.

**What a refusal still is.** A refused submit is still not recorded (v4). Its id is free to be used again unless a client closes it. This delta does not make the engine remember refusals by itself.

**In the journal.** Migration: `closed_submissions{submission_id TEXT PRIMARY KEY, closed_at TEXT NOT NULL}`, rows never updated or deleted, enforced by triggers as the other append-only tables are.

**`submission_id` in replies.** The `turn` reply gains `turn_id`, `conversation_id` and `submission_id`; each item of the `conversation` reply's `turns` gains `submission_id`. `submission_id` is absent for a turn that has none (rows from before migration 004).

**The answer's ref.** The `turn` reply gains `answer_ref`: the content ref of the bytes a later turn's history would carry as this turn's answer. For a turn with a candidate it is the candidate's ref; for a `solo_complete` turn, the ref of the author's final text. It is present exactly for a turn in the state `approved`, `overridden` or `solo_complete`. It is absent for an open turn, whether or not a candidate is frozen, because an open turn's candidate is not yet an answer and may be revised; and for an `incomplete` or `cancelled` turn, whether or not it has a candidate, because history writes the missing-answer line there. `candidate_id` is unchanged and still says whether a turn has a candidate.

## 3. Forking a conversation

**The request.** `conversation_create{creation_id, workspace?, from_turn?, name?}`.

A member that is absent and a member that is JSON `null` are the same: absent. Any other value is present, the empty string included.

- `creation_id`: required, non-empty, at most 128 bytes, chosen by the client. It identifies this creation as `submission_id` identifies a submit.
- `from_turn`: the full id of the fork point. Absent, the new conversation is a root with no turn.
- `workspace`: as `submit`'s, for a root. With `from_turn` it must be absent: the child's workspace is the parent's, null included, and a null one is adopted by the child's first submit as v5 has it for any conversation.
- `name`: a well-formed string that is not a name by v21's rules is refused `invalid_name` at step 3 below, and so is a text that v21 would read as removal; a value that is not a well-formed string is `bad_request` at step 1.

**The reply.** `{conversation_id, created, parent?}`. `created` is true when this request made the conversation and false when it is a replay (below). `parent` is `{conversation_id, turn_id}` for a child.

**The fork point.** Any terminal turn: `approved`, `solo_complete`, `incomplete`, `cancelled` or `overridden`. An open turn is refused `error{code: "not_forkable", detail: "state:open"}`; an unknown id is `not_found` with detail `fork_turn_unknown`. The engine does not judge whether a turn is a good place to continue from. The `turn` reply already gives the state and terminal reason by which a client applies its own rule (for example, only `approved` with reason `all_approved`).

**The order of the tests, and replay.** The engine stores, with the conversation, `creation_id` and a hash of the three members `from_turn`, `name` and `workspace`. What is hashed is, for each, whether it is present and, if so, the string its JSON value decodes to, byte for byte, before any judging or normalising: the order of members in the request, and how a string was escaped, do not matter, and nothing else does. The tests run in this order:

1. The request's form: a request id of at most 128 bytes (`request_id_too_long`, as in section 2, and for the same reason: every reply of this request then fits a frame); `creation_id` present, a well-formed string and within its bound; each of the three members absent or a well-formed string; none of the request's four member names given twice, by the rule of section 1 for names; `workspace` not present together with `from_turn`. A string is well-formed as v21 section 2 judges a `name` from its own bytes: valid UTF-8, and no `\u` escape of a surrogate that is not half of a proper pair. So a lone surrogate escape is never decoded to U+FFFD and compared: it fails here. A failure is `bad_request` and this request stores nothing. It is decided before the id is looked up, so it says nothing about whether a conversation exists for the id.
2. Replay: when `creation_id` is already stored, the reply is that conversation with `created: false` when the hash is equal, and `error{code: "creation_conflict", conversation_id}` when it differs. Either way nothing is written and no later test runs: a reused id with an invalid name, or with a fork point that is unknown or open, is `creation_conflict`, and an equal replay is answered whatever has since become of the fork point. Both are answered while the engine is stopping or probing.
3. Only for an id not stored: `stopping` or `probing` when the engine is in that state; then the name (`invalid_name`); then the fork point (`not_found`, `not_forkable`); then, for a root, the workspace as `submit` judges one. Each refusal stores nothing, and the id stays free.

**What a reply establishes.**

- A success, with `created` true or false, and `creation_conflict`: a conversation exists for the id, and the reply names it.
- A refusal of step 3 (`stopping`, `probing`, `invalid_name`, `not_found`, `not_forkable`, or a workspace refusal): no conversation existed for the id when the request was tested, and this request made none.
- `bad_request`, `frame`, and no reply: nothing about the id. This request wrote nothing in the first two cases; in the third it may have created the conversation.

**Recovery.** A client whose request got no reply, or `frame`, or `request_id_too_long`, and whose body passes step 1, keeps the `creation_id` and sends that body again under a new request id within the bound. Such a request is not a lookup: it is the creation again. Its reply is one of the first two kinds whenever one arrives: the stored conversation (made by the earlier request or by this one), `creation_conflict`, or a refusal of step 3, which shows absence at that test and does not rule out an earlier request still unread on another connection. A body that fails step 1 cannot itself have created anything, and sending it again under any request id fails again; its refusal says nothing about what another request with that id did. A client that receives it either resolves an earlier attempt by sending the form-valid body it sent then, or, if it still wants the conversation, corrects the body and sends it under the same `creation_id`, knowing that the corrected request may create. It never takes a new `creation_id` for the same intended conversation while the old one is unresolved. No second conversation can result from one `creation_id`.

**One result.** The conversation row, its name row when a name was given, and the event are written in one transaction under the engine's lock, or none is. An interrupted creation leaves either nothing or the whole of it, so a replay never finds a conversation without the name it was created with. Of two equal requests that arrive together, one creates and the other is answered as a replay; neither is answered with an error of the store.

**What it touches.** Nothing but the journal: one conversation row, at most one name row, and the event `conversation_created{conversation_id, from_turn?}`, as "One result" has them. It is accepted while a turn or an apply runs, in the parent or anywhere: it takes no exclusivity, changes no turn, and does not change the parent. The parent and the child are thereafter independent: a submit to one adds a turn to that one only, and v17's rule of one open turn per conversation counts each separately.

**Amendment 1 of v5 section 3: when a conversation is created.** v5 has "a conversation is created at the first submit and not before". A conversation is also created by `conversation_create`. Such a conversation may have no turn of its own.

- In the `conversations` reply it is an item like any other, with `turn_count` 0 (own turns only, as for every item), `running` false, `preview` empty, and `last_submitted_at` null until it has a turn.
- The list's order and its walk. The list is ordered, as now, by each conversation's latest own turn, newest first; a conversation with no own turn comes after every conversation that has one, and such conversations are ordered among themselves by id. A walk by cursor keeps the rule it has: the first page fixes a point in the order of submissions, and for every later page of that walk a conversation is placed by its latest own turn at or before that point, so a conversation whose first turn is submitted between two pages is still placed, for that walk, among those with no turn. The listing's filters (the workspace, and v22's hiding) are not fixed by the first page: each page applies them as they stand when it is read, as now. So the walk's guarantee is this. A conversation that existed when the first page was read, and that the filters admit at every page of the walk, appears exactly once. One that the filters admit at some pages and not at others (it was hidden or shown, or a conversation with a null workspace adopted one, between two pages) appears once or not at all. One created after the first page appears once or not at all. None appears twice.
- Each item of `conversations`, and the `conversation` reply, gain `parent`: `{conversation_id, turn_id}`, absent for a root. The `conversation` reply gains `inherited`: the count of inherited turns. Its `turns` remain the conversation's own.
- v21's `workspaces` reply counts it as a conversation of its workspace. v22's hiding applies to it as to any conversation; it is created shown, and hiding a parent does not hide a child, nor the reverse.
- The TUI's choice of a conversation at start (the most recently submitted for the working directory) never chooses one with no turn, as it has no submission.

**Amendment of v21 section 2: `/name`, and the name shown, in a conversation with no turn.** v21 has "Before the first submit there is no conversation to read: the TUI says so and sends nothing" and "A conversation exists only from its first submit (v5 section 3). Before that, at start with no conversation and after `/new`, there is nothing to name". For "before the first submit" read "while no conversation is open". A conversation made by `conversation_create` and opened in the TUI (by `/switch`, `--conversation` or the conversation list) is open although it has no turn: `/name` reads, sets and removes its name as for any open conversation. At start with no conversation, and after `/new`, v21's two rules stand as written. v21 also has that the TUI "shows none between `/new` and the first submit". For that read "shows none while no conversation is open": the name shown is that of the conversation that is open, read when it is opened as v21 has it, whether or not it has a turn. After `/new` and then `/switch` to a named conversation with no turn, the TUI shows that name. v21's checks of `id` and `seq` on a late reply are unchanged.

**Amendment 2 of v5 section 3: which turns a history includes.** v5 has "every earlier turn of the conversation from `context_from_turn` onward". The included turns are the terminal turns of the conversation's line from `context_from_turn` onward, in the line's order. `context_from_turn` may name an inherited turn or an own turn; a turn that is not a terminal turn of the line is refused as now (`unknown_context_from_turn`). Everything else of the history document is unchanged: its version, its fields, `context_hash` over its bytes, frozen at submit.

- Turns of the parent after the fork point are never in a child's history, whenever they were submitted.
- An inherited turn is rendered as an own turn is: from the journal's rows as they stand at the submit. So a parent's change set applied or discarded after the fork, an effect's later state, and an `incomplete` turn overridden after the fork each read in the child's next history as they do in the parent's. This is the rule an own earlier turn already follows, and the reason is the same: the history says what is true of that turn now. The document stored for each submitted turn records exactly what that turn was given.
- A turn's history bounds and the refusal when history does not fit (v5 section 3) apply to the line. Creating a child is never refused for size: a line too long for a participant is found, as now, by the submit that would send it.

**Amendment 3 of v5 section 3: file taint.** v5 has a turn file-tainted "when any earlier turn of its conversation is file-tainted", computed from the journal's record and not from the history the submit includes. For "its conversation" read "its conversation's line": an inherited turn that is file-tainted taints every turn of the child, and `context_from_turn` cannot clear it, as before. A parent's turn after the fork point is not in the line and does not taint the child. Every egress rule that reads a turn's taint, and the canary set seeded from the included turns (v5 section 6, v9 section 8), then apply to each submit of the child with no further change. Nothing is decided once at creation: each later submit is tested as every submit is.

**What does not follow a fork.** v23: a retry names a source turn of the conversation it is submitted to; an inherited turn is not one, and a retry of it submitted to the child is refused as v23 refuses a source of another conversation. Overriding, applying and discarding act on a turn wherever it is seen from; they are not per conversation and nothing changes.

**In the journal.** Migration: `conversations` gains `fork_turn_id` (null for a root; a turn's id), `creation_id` (null for a conversation made by a submit; unique where not null) and `creation_hash`. A trigger keeps all three unchanged once the row exists. Nothing is copied: a child's inherited turns are the parent's rows.

**The TUI.** A child conversation opens like any other. Above its first own row the chat draws one row, in the dim role: `forked from <parent's name or short id> at turn <short id> · <n> earlier turns are part of this conversation and are not shown here`. The conversation list draws nothing new. No command creates a fork (section 8, O3).

## 4. Binding a submit to a configuration

**Reading a preset.** `preset{name}`. The reply is `{name, manifest_hash, mode, author?, proposers?, integrator?, required_reviewers, min_reviewers, tools, reviewer_tools, allow_web_with_read, network_allow}`: the preset as a turn submitted now with that name and no quick profile would run under it, after the engine's own resolution (the required reviewers a deliberate preset implies, a file-holding MCP grant counted as `read`, the network list in force). Participants are named by id; `status` describes each. `name` is required and is a well-formed string as step 1 of section 3 judges one; a body without it, with one that is not such a string, or with `name` given twice is `bad_request`, in every state (section 1, form before state). A request whose form passes is refused `probing` while the run has no manifest (the engine is probing; `hello`'s `manifest_hash` is null), whatever its name: there is nothing to bind to. With a manifest, an unknown name is `preset_invalid`.

- `tools` and `reviewer_tools` are the grants exactly as the roster spells them, and nothing is added to them: a grant of a file-holding MCP server's tool is listed under its own name, and `read` is listed only where the roster grants `read`. They are not the tools offered: what is offered also depends on probes, pins and referees, and `status` and the turn's own account report that (v5 addendum 1). An empty `tools` and an empty `reviewer_tools` mean no tool can be offered to any role of a turn under the preset.
- The reply also carries `file_holding`: the names of the MCP servers, among those whose tools either list grants, that are file-holding when the reply is made (v9 section 8). A preset with a non-empty `file_holding` is treated as granting `read` for every rule of v5 that turns on it, as v9 has it.
- **Bound and not bound.** Every member of the reply except `file_holding` is fixed by the manifest for that preset name: it cannot differ between two replies for the same `name` that carry the same `manifest_hash`. `file_holding` is not: v9 section 8 lets a server become file-holding within a run, when a call marks its destination or a state directory, and no mark is ever removed. A server can therefore join `file_holding` within a run and never leave it. What that changes is only this: the preset counts as granting `read` from then on, so a turn under it is file-tainted and v5's egress rule is applied to its participants at submit, which can refuse a submit that would have been admitted before. It adds no participant, no grant, no tool and no destination.

**The condition.** `submit` gains `require_manifest_hash?`. When present, and the run's `manifest_hash` is not equal to it, the submit is refused `error{code: "configuration_changed", manifest_hash}` naming the current one. The test comes immediately after the `submission_closed` test and before every other, so it precedes any dispatch and any write. A submit that passes it is admitted or refused by the rest exactly as if the member were absent.

- The member is part of the stored request hash when present, so a replay that changes it is `submission_conflict`. A replay of an admitted submit is answered by deduplication before this test, as before any other: the turn already ran under what was required.
- A turn runs under the run's manifest from admission to its end, since nothing changes it within a run. The condition therefore covers the whole turn.
- It does not cover what can change within a run: `file_holding` above, the state of pins, and the health and cooldowns of participants. Each can change what a turn is offered within its grants, who of the named participants takes part, or whether a submit is refused. None can add a participant, a part or a grant, or send a turn's content to a participant the preset does not name. v9's egress tests are applied at that submit as at any other, with the marks as they then stand.
- **What the condition lets a client conclude.** The hash names the run's manifest. It does not choose the preset: `submit`'s own members do, by the rules that stand. So the conclusion is scoped: a submit that names preset P, names no quick profile, and passes the condition with hash H, runs under the participants, parts and grants of the reply `preset{name: P}` gave with `manifest_hash` H, or is refused. A submit that names another preset runs under that other preset of the same manifest. A submit with a quick profile runs under what v4 section 4b makes of the preset, which `preset` does not describe. A retry (v23) that names neither takes both from its source turn; the conclusion holds for it when the source's preset is P and it had no quick profile, which the `turn` reply states. A client that shows a person where their text goes reads `preset` for the name it will submit.

**Why history does not fit.** The refusal `error{code: "budget", budget: "context", participant, admission, limit}` gains `fits_without_history`: true when the same projection for that participant, with no turn included in the history and everything else equal, is within the limit. A client can then tell a line that has grown too long from an input that is too large by itself. Nothing else of the projection or the refusal changes.

## 5. Features and compatibility

Three names are added to the engine's `features` in `hello`, each sent only by an engine that has the whole of it:

- `submissions`: the `submission` request, `submission_closed`, and `turn_id`, `conversation_id`, `submission_id` and `answer_ref` in the replies of section 2.
- `forks`: `conversation_create`, `parent` and `inherited`, and the amendments of section 3.
- `presets`: the `preset` request, `require_manifest_hash` and `fits_without_history`.

None is required of a client. A client must not send `require_manifest_hash` to an engine whose `hello` lacks `presets`: an engine from before this delta ignores the member and admits the turn. The same holds for relying on a close. The client library refuses to build either request for such an engine and reports that the engine is older.

The base protocol version is unchanged. An older client sees members it does not know in replies it already reads, and a conversation with no turn in `conversations`; the TUI and `syndic conversations` of this delta draw such an item with `-` for its time and an empty preview.

## 6. Acceptance

Each line has a deterministic test with the fake adapter and no network. "Lost reply" means the test discards the reply and proceeds from the client's stored request alone.

Submissions:

1. `submission` for an id that was admitted returns `admitted` with that turn's `turn_id` and `conversation_id`, while the turn is open and after it ends; the journal's row count, the event sequence and the dispatch count are the same before and after the request.
2. `submission` for an id never seen returns `unknown`, writes nothing, and a later `submit` with that id is admitted.
3. `submission{close: true}` for an id never seen returns `closed`; a later `submit` with that id is refused `submission_closed`, creates no turn, conversation, event or dispatch; a second close returns `closed` with the first `closed_at`.
4. `submission{close: true}` for an admitted id returns `admitted` and writes nothing; a replayed `submit` of it still returns the stored reply.
5. A submit refused `busy` is not recorded: `submission` returns `unknown`, and the same id is admitted later.
6. A close and a submit of one id run together from two connections, repeated: every run ends with exactly one of a turn and a closed row.
7. A lookup, a close of an admitted id and a close of an id already closed are answered while the engine is stopping and while it is probing; a close that would write is refused `stopping` or `probing`, writes nothing, and the same close after a restart returns `closed`. A `submission_id` of 257 bytes is `bad_request`, `submission_id_too_long`; one of 256 bytes sent under a request id of 128 bytes is closed and answered `closed`. A close under a request id of 129 bytes, and one under a request id so long that no reply but `frame` fits, each write nothing: a lookup afterwards returns `unknown`.
8. `turn` returns `turn_id`, `conversation_id` and `submission_id`; `conversation` returns `submission_id` on each turn; `answer_ref` reads, through `content`, the bytes the next turn's history carries as that turn's answer, for an approved, an overridden and a solo turn, and is absent for an incomplete and a cancelled turn that has a candidate, for an open turn with no candidate and for an open turn whose candidate is frozen and under review.

Forks:

9. With turns 1, 2 and 3 in a conversation, a child forked at turn 2: the author's request of the child's first turn contains turns 1 and 2 and not turn 3, and `context_hash` is the hash of a document of exactly those two.
10. After that, a turn submitted to the parent sees 1, 2, 3; a second turn in the child sees 1, 2 and the child's first; neither sees the other's later turns.
11. A fork of the child at its own first turn has the line 1, 2, child's first; `inherited` is 3 for it and 2 for the child; `parent` names the child and that turn.
12. Lost reply: the same `conversation_create` sent again returns the same `conversation_id` with `created: false` and the journal holds one conversation; with another `name` or `from_turn` it is refused `creation_conflict`, and so it is when the changed name is invalid or the changed fork point is open or unknown. The same request with its members in another order and a string escaped differently is a replay. A replay is answered while the engine is stopping. With the engine stopped between the conversation row and the name through the test seam, a restart finds no conversation for the id, and the request sent again creates it with its name. Two equal requests sent together from two connections, repeated: one reply has `created: true`, the other false, with one id. After a creation: the same `creation_id` with `name` a number, with `workspace` beside `from_turn`, with a member given twice, and with a `name` holding a lone surrogate escape where the stored name holds U+FFFD, are each `bad_request`, and the conversation and its name are unchanged; the original body under a request id of 129 bytes is `bad_request`, `request_id_too_long`, and under one of 128 bytes is the replay. Members by name: `{creation_id, From_turn: <a terminal turn>}` creates a root, and the same id then sent with `from_turn` is `creation_conflict`; a body with both `"name"` and `"\u006eame"` is `bad_request`; a body with an unknown member beside the original's is a replay. A request id of 128 bytes as decoded whose spelling on the wire is longer, every character escaped, is accepted.
13. `from_turn` naming an open turn is `not_forkable`, `state:open`; an unknown id is `not_found`, `fork_turn_unknown`; `workspace` together with `from_turn` is `bad_request`; each stores nothing. Each terminal state is accepted as a fork point.
13a. `{"submission_id":"A","\u0073ubmission_id":"B","close":true}` is `bad_request`, and a lookup of A and of B each return `unknown`; a `preset` body with two `name` members is `bad_request`. Form before state: each of the two is `bad_request` while the engine is probing as well, and the close is `bad_request` while it is stopping; a `preset` with no `name` is `bad_request` while probing; a `preset` with one well-formed `name` that no preset has is `probing` while the engine is probing and `preset_invalid` once the run has a manifest.
14. A root created with no `from_turn` has no turn, is listed by `conversations` with `turn_count` 0 and a null `last_submitted_at`, after every conversation that has a turn, and its first submit is admitted with the workspace it was created with; a submit naming another workspace is `workspace_mismatch`.
14a. A walk of `conversations` with `limit` 1 and no change of workspace or of hiding during it: a conversation with no turn that receives its first turn between two pages appears exactly once, as does every conversation that existed at the first page; one created between two pages appears at most once. A walk of the null-workspace listing in which an unseen conversation with no turn adopts a workspace between two pages: it does not appear, and every other conversation appears exactly once. None appears twice in either.
14b. In the TUI, a conversation with no turn that was opened by `/switch`: `/name` shows its name, `/name <text>` sets it and the request is sent; after `/new`, `/name <text>` is refused as v21 has it. After `/new` and then `/switch` to a named conversation with no turn, the name is shown before any submit.
15. A name given at creation is returned by `conversation_name` and on the list item; a later change of name changes neither the id nor `parent`; an invalid name refuses the creation and stores nothing.
16. A fork is accepted while a turn is open in the parent and while an apply runs; the parent's turn and its events are unchanged by it.
17. Taint: a child forked at or after a file-tainted turn has every turn file-tainted, with `context_from_turn` set past the tainted turn as well; a child forked before the parent's first tainted turn is not tainted by it; a submit of a tainted child under a preset that v5's egress rule refuses is refused `egress`.
18. Live rendering: a parent's change set applied after the fork reads `applied` in the child's next history; an inherited `incomplete` turn overridden after the fork reads as overridden there. The history document stored for a child's earlier turn is unchanged by either.
19. A line that does not fit a participant: the creation succeeds, and the child's first submit is refused `budget`, `context`, with `fits_without_history` true; an input that does not fit by itself in a conversation with no history is refused with it false.
20. `context_from_turn` naming an inherited turn drops exactly the turns of the line before it; naming a parent's turn after the fork point is `unknown_context_from_turn`.
21. A retry (v23) submitted to the child that names an inherited turn is refused as v23 refuses a source of another conversation.
22. After a restart of the engine, `conversation`, `conversations` and a new submit give the same `parent`, `inherited` and history as before it.
23. The TUI draws the fork row above a child's first own row, with the parent's name where it has one, and nothing for a root; reference frames at 80x24 are checked in.

Presets:

24. `preset` returns, for a review, a solo and a deliberate preset, the parts and grants the engine resolves at submit, and `manifest_hash` equal to `hello`'s; an unknown name is `preset_invalid`; while the engine is probing it is refused `probing`. Two presets of one roster give different replies with one `manifest_hash`, and a submit naming the second with that hash required is admitted and runs under the second. A preset granting a tool of an MCP server lists the tool under its own name and no `read`; `file_holding` is empty, and after another turn's call marks that server's destination it names the server, with `manifest_hash` and every other member unchanged. A submit under that preset with `require_manifest_hash` then passes the condition and is refused `egress` where a participant is on an endpoint v5's rule does not accept.
25. A submit with `require_manifest_hash` equal to the run's is admitted as without it; with another value it is refused `configuration_changed` naming the current hash, with no turn, conversation, event or dispatch; a replay of an admitted submit with the same member returns the stored reply and with another value is `submission_conflict`.
26. The order: a closed id with a wrong hash is `submission_closed`; a wrong hash while a turn is open in the conversation is `configuration_changed`; the same two for a retry (v23); a submit while the engine is probing is `probing` whatever its id and hash.

Compatibility:

27. `hello` names `submissions`, `forks` and `presets`; with each withheld in turn through the test seam, the client library refuses to build the requests of that feature and builds the others.

## 7. Left out

- **Authorization.** The control socket still gives everything to whoever can open it. A client that serves several people is the boundary between them. Scoped access belongs with a design for an engine that is not on the caller's machine.
- **Merging conversations,** and forking at an open turn.
- **Copying.** Nothing is copied at a fork, so a child cannot outlive its parent's rows. Nothing deletes a conversation today; a later delta that does must refuse while a child's line includes its turns.
- **A cap on lines.** Chains of forks are not bounded. The line's size is bounded where it matters, by the context refusal at submit.
- **Review of a frozen document** by required reviewers, which the same client's authors asked for separately.

## 8. Settled by the operator

The operator ruled on December 11, 2026 that each of the five points below stands as written. The alternatives are kept for the record.

**O1. Closing is a write the client asks for.** The alternative is an engine that records every refusal so that a refused id can never be admitted. That is a rule for every client, the TUI included, where a refused submit is today simply sent again with the same id after the turn ahead of it ends; it would have to mint a new id. Position: as written. The client that needs finality asks for it, and the others are untouched.

**O2. Any terminal turn is a fork point.** The requesting client wants only approved turns at first. The engine could enforce that. Position: as written; the engine reports the state and the client holds the rule, since an operator at a terminal may reasonably continue from an incomplete or overridden turn.

**O3. No `/fork` in the TUI, and inherited turns are not drawn.** The row of section 3 says they exist. Drawing them, and a command to fork from the turn under the cursor, are a TUI delta of their own. Position: as written, so that this delta stays an engine and wire delta; say if the TUI should have both from the start.

**O4. Inherited turns render live.** Section 3, amendment 2. The alternative freezes the inherited part at creation, which would need the document's rows copied and would make a child disagree with its parent about the same turn. Position: as written.

**O5. `preset` reports grants, not offers.** A client that must show that a turn can use no tool can do so only for a preset with no grants. Showing the exact tools a turn would be offered before it is submitted would need the listing and the gates run without a turn. Position: as written.

## 9. Record of review

**Revision 1** (26,734 bytes, SHA-256 `01c24256feaf88ffffb6633013fa24fd21115564e6baf12675a25d3614fbddd3`). Codex: BLOCK, two required changes. Syndic: BLOCK, eight.

- Codex 1, syndic 8 (the binding and v9's marks; probing; what the grant lists hold): section 1's configuration identity now says what it covers; section 4 lists grants as the roster spells them, adds `file_holding`, says which members are bound and why a new mark can only restrict; `preset` is refused `probing`; acceptance 24 and 26.
- Codex 2, syndic 2 (`answer_ref` for an open turn): present exactly for `approved`, `overridden` and `solo_complete`; acceptance 8.
- Syndic 1 (`/name` with no turn): the amendment of v21 section 2 in section 3; acceptance 14b.
- Syndic 3 (replay equality and the order of tests): "The order of the tests, and replay" in section 3; acceptance 12.
- Syndic 4 (one committed result): "One result" in section 3; acceptance 12.
- Syndic 5 (the walk): the list's order is changed from revision 1. A conversation with no turn now comes last and is not placed by its creation time, which is the order the list's cursor already has for a conversation with no turn at its fixed point; acceptance 14 and 14a.
- Syndic 6 (stopping and framing): the bound on `submission_id` for this request, "What is final", and the count of non-writing closes corrected; acceptance 7.
- Syndic 7 (naming the amendments): the two amendments in section 1 and the status paragraph.
- Optional notes taken: probe records are in the manifest (Codex); the counts in the status paragraph (Codex). Left to the task specs: the fixtures near the frame bound for `conversation` and `conversations` with the new members, the wire form of a null `last_submitted_at`, and the replay of hashes stored before this delta.

**Revision 2** (38,358 bytes, SHA-256 `ec20d2942ec7b753dd76c2d7896029bf9d2be26121828dfd347e79e0e2fe88a9`). Codex: BLOCK, two required changes; both of its round 1 changes closed. Syndic: BLOCK, five; its round 1 changes 2, 4 and 7 closed.

- Codex 1, syndic 1 (the request id is echoed and was not bounded): the request id is a term in section 1; `submission` and `conversation_create` refuse a request id over 128 bytes before anything is done; "What is final"; acceptance 7 and 12.
- Codex 2, syndic 2 (which refusals show that no conversation exists; what enters the replay comparison): step 1 now judges strings from their bytes and refuses a repeated member; "What a reply establishes"; acceptance 12.
- Syndic 3 (filters during a walk): the filters are read at each page, and the guarantee is stated for that; acceptance 14a.
- Syndic 4 (the name shown): the amendment of v21 section 2 now covers the display rule; acceptance 14b.
- Syndic 5 (the hash does not choose the preset): "What the condition lets a client conclude" in section 4; acceptance 24.
- Left to the task specs, as both reviewers marked them: the near-limit fixtures, the legacy hash fixtures, the bytes of a solo `answer_ref`, excluding a conversation with no turn from the choice at start, and a statement on opening a migrated journal with an older engine.

**Revision 3** (44,522 bytes, SHA-256 `145b0bcab414ad8eb38b95729e0f054162471cdd76cdc75eada9a1f45e30c8b5`). Codex: APPROVE. Syndic: BLOCK, two required changes; its round 2 changes 1, 3, 4 and 5 closed.

- Syndic 1 (recovery after a form refusal): "Recovery" in section 3 replaces the paragraph that promised a resolving reply for any body.
- Syndic 2 (how a key names a member): the term in section 1, used by step 1's test of repeated names; acceptance 12.
- Optional notes taken: lengths are of decoded bytes; `creation_id` is a well-formed string; a malformed `name` is `bad_request` and an invalid one `invalid_name`; `submission{submission_id}` in the recovery example.

**Revision 4** (47,127 bytes, SHA-256 `29d4e7a2765a2c45b8ec0e669ed1a582b1e1d8cb184c646519c851c1727c3f67`; its first line read "Revision 3" by the author's slip). Codex: APPROVE. Syndic: BLOCK, one required change; both of its round 3 changes closed.

- Syndic 1 (a repeated member name in `submission` and `preset`): the rule of section 1 now refuses a repeated own member name for all three requests; acceptance 13a.
- The revision label is corrected.

**Revision 5** (48,135 bytes, SHA-256 `4dcdec8d013e8e6132ae9f9c5ecc8f9e8403d09a470fcb1633f147761f9f3199`). Codex: APPROVE. Syndic: BLOCK, one required change; its round 4 change closed.

- Syndic 1 (which refusal a `preset` with a repeated `name` gets while the engine is probing): section 1 now puts the tests of form before the engine's state for all three requests; section 4 says what `preset`'s form is and that `probing` comes before `preset_invalid`; acceptance 13a, which is also moved to follow 13.

**Revision 6** (50,223 bytes, SHA-256 `b13582d7fd37ba5fef112d958288ef13dc1e068cc1ab3be605c6e6ae9e54e8c4`). Codex: APPROVE. Syndic: BLOCK, one required change; its round 5 change closed.

- Syndic 1 (the closing sentence of "Form before state" promised more than the rule: a well-formed `name` that v21 refuses is answered `probing` or `stopping` by section 3's step 3 before the name is judged): the sentence is struck. The rule and the order of section 3 are unchanged.
