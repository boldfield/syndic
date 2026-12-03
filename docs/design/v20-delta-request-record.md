# v20 delta: the request record. What each request carried

Revision 11, December 3, 2026. Author: Fable.

Status: a design delta. It adds tables to the journal, two requests and a feature name to the control socket, and views to the TUI. It changes no prompt, no admission rule, no outcome of any turn and no review rule, and replaces no ratified text. It is the second phase of the operator's note on context management, which is not tracked in this repository. Section 10 records the rounds of review. Code was read at `1e4544c`.

## 1. Why

When a request does not fit a participant's context, the engine says so with two numbers: "the request to argon did not fit its context: 970604 of 943718 tokens". It does not say what the request was made of. On December 2, 2026 that question was answered by hand, from tool result sizes in the journal.

Three things are missing:

1. **What filled a request.** History, tool results, a candidate, diffs: the engine knows when it builds the request and has forgotten by the time it tests it.
2. **A record that survives a restart.** The TUI's explanation of a `budget:context` ending is assembled from budget events and from tool-result totals the client happened to see; where it blames history, that is an inference. A client that attached later can explain little.
3. **Admission beside usage.** An attempt stores the engine's prompt estimate and the provider's reported prompt tokens. It does not store admission, the figure that decides whether a request is dispatched.

This feature records, for every request the engine tests for admission at dispatch, how many bytes of each class it carried and the figures it was tested against. It stores sizes, counts, ids and hashes. It stores no content.

## 2. What is recorded

### Which requests

One **request record** for every admission test the engine makes at dispatch. Those are the reservations, and today they are made in eight places:

| Where | Requests | `kind` |
|---|---|---|
| `turn.go`, the author's dispatch | the first candidate; a revision; a tool-step continuation of either | `author`, `revision`, `author_step` |
| `review.go`, the reviewer's dispatch | a review or re-review; its tool-step continuation | `review`, `review_step` |
| `review.go`, the repair | a reviewer's repair | `review_repair` |
| `deliberate.go`, proposer and critic | a proposal, a critique, and their continuations | `proposal`, `proposal_step`, `critique`, `critique_step` |
| `integrate.go` | the integration repair (the integrator's own requests go through the author's dispatch and are `integration`, `integration_step`, and `revision` in a later round) | `integration_repair` |
| `delivery.go` | a terminal delivery | `delivery` |
| `referee.go` | a referee's request for a web, a command or an MCP decision, and a command referee's read-loop continuation | `referee_web`, `referee_command`, `referee_command_step`, `referee_mcp` |

A request that is built and never tested at dispatch has no request record of this kind: a projection at submission, which refuses the submission so that no turn exists, and a carrier rendered to compute a tool allowance. A projection that ends a turn has a projection record instead, below.

No dispatch may reserve except through one helper, which takes the kind, the participant and recipient, the recipient's constants as the dispatch resolved them (a referee's are not found by a participant's id), the messages, the definitions, the output bound and the ledger of section 3. It makes the test and returns either the reservation with a **snapshot** of its record or the refusal with one. A snapshot is the record, its class totals and, for a refusal, its items, held in memory. The helper writes nothing to the record's tables. A test fails when any other function in the engine calls the reservation directly. The reservation has two entry points today, `reserve` and `reserveWith`, the first calling the second; the helper takes the place of both or is their only caller, so that no call of either remains outside it.

Writing is a second step, made by one function of the journal that takes a snapshot and, for a reserved request, the attempt's id. The dispatches do not agree on which comes first. Five sites reserve before their attempt exists: the author's, the proposer's, the critic's, the integration repair's and the referee's. The first four append a message between the two; the referee's does not, and writes its stored request (`referee_requests`) after the attempt. Three sites create the attempt and then reserve: the reviewer's, the reviewer repair's and the delivery's. In all of them the attempt is created in the transaction that makes the reservation, and a reserved request's snapshot is written in that transaction once both exist: straight after the attempt is created where the reservation came first, which for the referee is before its stored request is written, and straight after the reservation where the attempt did. This delta changes the order of no dispatch.

The writing function, not the helper, sets `terminal_cause`, from which transaction is writing: true from the budget path and from the terminal transaction of a reviewer's continuation refused for context; false for a reserved request and for a refused delivery. A reserved request whose snapshot never reached that function would leave an attempt with no record, and a test of section 8 fails on any such attempt.

Where a later design makes each send its own admission test (v10's retries), each test has its own record; section 7.

### Where a refusal can happen

Each dispatch below can be refused for context or for the turn's budget. The table says whether an attempt exists when the test is made and what becomes of it, which is why `attempt_id` is absent from most refused records.

| Dispatch | The attempt at the test | A refusal ends the turn through |
|---|---|---|
| Author: first candidate, revision, tool-step continuation; the integrator's own requests | Not yet created | The budget path |
| Reviewer: first request of a round | Created in the same transaction, rolled back | The budget path |
| Reviewer: tool-step continuation | Created in the same transaction, rolled back | For context, `incomplete` with `reviewer_failed:<id>:context_admission`, with a budget event; for the turn's budget, the budget path |
| Reviewer repair | Created in the same transaction, rolled back | The budget path |
| Deliberate proposer and critic, first request and continuation | Not yet created | The budget path |
| Integration repair | Not yet created | The budget path |
| Delivery | Created first, and committed with the refusal as `not_sent:budget` | Nothing: the turn had already ended, and no budget event is emitted |
| Referee for a web call, a command, a command's read-loop continuation, and an MCP call | Not yet created; nor is the stored request (`referee_requests`), which is written after the reservation | The budget path, naming the referee |

"The budget path" is the transaction that records the budget event and ends the turn `incomplete` with `budget:context:<participant>` or `budget:turn`. In this document a turn *ends on a budget reason* when it ends through the budget path or by the reviewer's continuation refused for context, whose reason is `reviewer_failed:<id>:context_admission`.

### Projection records

One check can end a running turn on a budget reason without a dispatch being tested: the round projection, made before a revision's reservation in the same transaction, which ends the turn `budget:turn`. No other check does, in any mode: the deliberate mode's projections, like the review mode's, are made at submission, where a refusal means no turn exists. The v18 delta adds a second such check, which is not in the engine at `1e4544c`, where v18 is partly built (its migration 029 is the tool room's record and has nothing of this): a step whose skeleton does not fit the caller's own next request ends the turn `budget:context` naming the caller. The kind `skeleton` is defined here and is in the schema from the start, and no record of that kind is written until the work that builds that check, which must write it. Each writes a **projection record**, in the transaction that ends the turn, with `terminal_cause` true.

The round projection does not go through the helper, because it tests no request: it is `checkRoundFits`, which reads the turn's budget and the round's projection and returns a refusal. That function builds the projection snapshot itself, from the values it has just compared and in the transaction that read them: the turn, the author, the phase `author`, the round by the rule below, the total it compared as `estimate`, and what the turn was charged, its limit and its exhausted mark. The refusal carries the snapshot out of that transaction, which is rolled back, as a refusal from the helper carries its own. The budget path writes whatever snapshot the refusal it was given carries, through the same writing function and under the same containment and fallback as any other record. So every refusal that reaches the budget path carries a snapshot, from the helper or from a projection, and a test of section 8 fails on one that does not. The v18 check, when it is built, carries its snapshot the same way.

The two projection kinds:

| `kind` | `status` | What it carries |
|---|---|---|
| `round_projection` | `refused_projection` | `turn_id`, `participant` (the author), `phase`, `round`, `estimate`, `turn_charged`, `turn_limit`, `turn_exhausted`. Here `estimate` is the total the check compared and the budget event reports: what the turn was charged plus the round's projection, the sum saturating. The check refuses when that total is above the limit or when the budget is already marked exhausted, so, as for a `refused_turn` record, the total can fit while `turn_exhausted` is true. |
| `skeleton` | `refused_projection` | `turn_id`, `participant` and `recipient` (the caller), `phase`, `round`, the bounds and constants, `prompt_admission`, `max_output`. |

A projection record has `attribution` `unavailable` and no class or item rows: what it tested was not a request that would be sent. The members it does not carry are absent.

So every turn that ends on a budget reason has exactly one record marked `terminal_cause`, of one kind or the other, complete or a fallback, unless no record could be written at all ("When it is written", below).

### Kinds, phase and round

`kind` is one of exactly these twenty names. The caller of the helper states the kind; the helper infers nothing. Six of the eight reservation sites state one kind, or one of two by whether the request is a first request or a tool-step continuation. The other two serve more and take the kind from their callers.

The referee's site (`beginRefereeWith`) serves four kinds, from its two callers:

- the dispatch of a web and of an MCP decision (`dispatchRefereeWith`), which is told by its own caller which of the two it is: `referee_web` or `referee_mcp`;
- the command referee's loop (`exec_referee.go`): `referee_command` for the first request of a decision, and `referee_command_step` for every later request of the same decision, each of which follows reads.

The author's site (`dispatchAuthorWith`) serves five kinds, from its three callers:

- the dispatch of a turn's author request (`turn.go`): `revision` when the turn is revising, and `author` otherwise;
- the dispatch of the integration (`integrate.go`): `integration`;
- the dispatch of a tool-step continuation (`turn.go`): `integration_step` in a deliberate turn that is not revising, where the chain being continued began as an `integration`; `author_step` otherwise, which covers a continuation of an `author` request and of a `revision` in any mode.

| `kind` | The request | `phase` |
|---|---|---|
| `author` | The author's first request for the first candidate, in a solo or a review turn | `author` |
| `revision` | The first request of a revision, in any mode | `author` |
| `author_step` | A tool-step continuation of an `author` or a `revision` request | `author` |
| `integration` | The integrator's first request for the first candidate, in a deliberate turn | `author` |
| `integration_step` | A tool-step continuation of an `integration` request | `author` |
| `integration_repair` | The integration repair | `author` |
| `review` | A reviewer's first request of a round, a review or a re-review | `review` |
| `review_step` | A tool-step continuation of a `review` request | `review` |
| `review_repair` | A reviewer's repair | `review` |
| `proposal` | A proposer's first request | `proposal` |
| `proposal_step` | A tool-step continuation of a `proposal` request | `proposal` |
| `critique` | A critic's first request | `critique` |
| `critique_step` | A tool-step continuation of a `critique` request | `critique` |
| `delivery` | A terminal delivery | `terminal_delivery` |
| `referee_web` | A referee's request for a web decision | `referee` |
| `referee_command` | A referee's first request for a command decision | `referee` |
| `referee_command_step` | A command referee's read-loop continuation | `referee` |
| `referee_mcp` | A referee's request for an MCP decision | `referee` |
| `round_projection` | The round projection | `author` |
| `skeleton` | The v18 skeleton check | The phase of the caller's request |

`phase` is the phase the dispatch gives its attempt, the `phase` of the attempts table, stored as that string unchanged. The integrator's requests and the integration repair are made in the `author` phase today, and the record follows the attempt.

`round` is the turn's current round as the journal reports it (`GetRoundInfo`) in the transaction that makes the test: the round of the turn's current candidate, and 0 while the turn has none. So the first author request, an integration, a proposal and a critique carry 0; a review carries the round of the candidate under review; a delivery, the round of the last candidate; a referee's request, the turn's round when the referee's request is tested. A revision is tested while the candidate it will produce does not exist, so a `revision` record, its continuations and a `round_projection` record carry the round of the candidate being revised.

Both members are on every record the helper builds. They are absent only from a fallback that could not read them.

### The record

| Member | Meaning |
|---|---|
| `id`, `seq` | The record's id, and its place in the journal's order: a value of the journal's own sequence (`journal_seq`, the counter that orders messages, attempts, verdicts and tool results), taken in the transaction that writes the record. It is not the event sequence. |
| `turn_id` | The turn. |
| `attempt_id` | The attempt the request belongs to, where that attempt survives in the journal. Present for every reserved request: its snapshot is written once the attempt exists ("Which requests"). Present for a refused delivery, whose attempt is committed with its refusal. Absent for any other refused request today; "Where a refusal can happen" says why for each. For a referee's reserved request it is also the key of the stored request in `referee_requests`. |
| `participant` | The participant the request is made on behalf of, as the attempt records it. |
| `recipient` | The model the request was tested for and would be sent to. It equals `participant` except for a referee's request, where `participant` is the caller and `recipient` is the referee. The constants and bounds in the record are the recipient's. |
| `phase`, `round` | By the rules of "Kinds, phase and round". |
| `kind` | One of the twenty kinds. |
| `status` | `reserved`, `refused_context`, `refused_turn` or `refused_projection`. `reserved` means the request passed the context test and the turn's test and was cleared for dispatch, in a transaction that committed. Where the turn has a budget record, the reservation was charged to it. A turn with no budget record has no turn test and nothing to charge: the engine computes the estimate and goes on, and the record is `reserved` there too. It does not mean the request reached the provider: the adapter is called after the commit and can fail. The attempt's own status says what happened next. `refused_projection` is the status of a projection record, below. |
| `terminal_cause` | True on the one refused record whose refusal caused the turn's terminal transition. False on every other record, a refused delivery's included. |
| `context_bound`, `usable_bound` | The recipient's bound and what the margin leaves of it. |
| `dialect` | The recipient endpoint's dialect, `chat_completions_v1` or `responses_v1`: the one whose counting admission used for this request. |
| `tokens_per_byte_max`, `bytes_per_token` | The constants in force, as decimal text exactly as admission used them. |
| `prompt_bytes` | The request's counted prompt bytes, by the counting admission used (section 3). It is not the size of the HTTP request a provider is sent. |
| `prompt_admission` | Admission tokens for the prompt, without the output bound. The budget event and the message a user sees carry a different figure under the name `admission`: this one plus `max_output`. See below the table. |
| `max_output` | The output bound the request was tested with. |
| `estimate` | The engine's prompt estimate for the request. For a reserved request on a turn with a budget record it is the figure charged with `max_output`. On a turn with no budget record it is the estimate the engine computed, and nothing was charged. For a refused request nothing was charged, and the figure is computed for the record only. |
| `turn_charged`, `turn_limit`, `turn_exhausted` | On a `refused_turn` record: the turn's budget as the refusing transaction read it. The turn test refuses when the budget is already marked exhausted, or when `turn_charged + (estimate + max_output)`, each sum saturating, is above `turn_limit`. The mark is kept once set, though later settlement can lower what was charged; so a record can show a total that fits and `turn_exhausted` true, and the explanation then says the turn's budget was already exhausted, not that this request exceeded it. Absent otherwise. |
| `attribution` | `exact`, `inexact` or `unavailable` (section 3). |
| `attribution_difference` | Class bytes summed, less `prompt_bytes`; it can be negative. Zero when `exact`, absent when `unavailable`. |
| `record_version` | 1. It changes when the classes or their meaning change. |

`prompt_admission + max_output` against `usable_bound` is the context test. The record holds the three so the test can be shown again exactly, by the rule admission uses: a sum that overflows fails the test, and is not saturated to a number that might then compare as fitting.

For a request refused for context, the budget event's `admission`, which is the first number of "970604 of 943718 tokens", equals `prompt_admission + max_output` of the record marked `terminal_cause`, the sum saturating as the engine's does, and the event's `limit` equals `usable_bound`.

The strings stored in `kind`, `status`, `attribution`, the class names and the items' `source_kind` are fixed. Changing the meaning of one, or renaming it, needs a new `record_version`.

### Class totals, for every record

One row per class that has at least one counted byte in the request: the class, its bytes, and its number of items. A class with no byte has no row. The number of items is what the rules of "Item rows" give for the request, and it is computed and stored for a reserved record too, though a reserved record's item rows are not written.

| Class | What it counts |
|---|---|
| `system_text` | Everything the engine wrote that is not one of the classes below: the system message, role prompts, labels, fences and delimiters, separators and newlines the engine inserts between parts, notes, limit statements, and the allowance line, whichever message carries them. |
| `tool_definitions` | The whole encoding of the definitions array as the recipient's dialect counts it: keys, punctuation and escaping included. |
| `history` | Earlier turns of the conversation as the history renderer writes them: the turns' text, what it carries of earlier turns' effects, and the labels and separators the renderer itself writes inside that rendering. Also the earlier inputs a referee is shown (`referee.RenderEarlierInputs`): the selected input text. Material is classed by where it is rendered, not by where it came from: an earlier turn's effect result written by the history renderer is `history`, not `tool_results`. Earlier turns' ordinary tool results are not carried into history at all today. |
| `current_input` | The prompt of this turn. |
| `attachments` | Attached files' content. |
| `tool_calls` | An assistant message's calls as the recipient's dialect counts them (the whole encoded calls array for Chat Completions, each call's encoded `function_call` item for Responses), and that message's text; the provider call id counted on each tool message; calls as the author's evidence shows them to reviewers; and the proposed and earlier calls a referee is shown (a command, a URL, MCP arguments). |
| `tool_results` | Tool result content: in tool messages, in the author's evidence, in a referee's read loop, and reviewer-cited results carried to a revision. |
| `candidate` | The candidate under review or being revised. |
| `candidate_diffs` | The change set's diffs, and staged effects with their pinned definitions and arguments. A staged effect's pinned definition is here, not in `tool_definitions`, which holds only definitions offered to the recipient. |
| `reviewer_feedback` | Reviewer outputs carried to a revision or a delivery. |
| `blocks` | Blocks carried to a re-review or a delivery, in whatever state: open, withdrawn or overridden. |
| `repair_material` | The malformed output a repair carries. |
| `deliberate_material` | Proposals, critiques and the disposition. |
| `instructions` | Standing instruction files. Present only once that feature is built; until then no request has this class: at `1e4544c` nothing in the engine outside tests uses the instructions package. |

Every counted byte belongs to exactly one class, by these rules in order:

1. The counted encoding of the definitions array is `tool_definitions`, whole, in either dialect. An assistant message's counted calls are `tool_calls`, whole: for Chat Completions the encoded calls array, for Responses each call's encoded `function_call` item. Their JSON punctuation, keys and escaping are not split off.
2. What the history renderer writes is `history`, whole, its internal labels and separators included.
3. Otherwise, where a builder wraps content of some class in text of its own (a label, a fence, a delimiter, a note before or after), the content as rendered, with any quoting or escaping applied to it, belongs to the content's class, and the wrapper to `system_text`. That holds for a wrapper a prompt builder puts around the history, and for the labels a referee's builder puts around earlier inputs.
 The message objects' own JSON framing is not counted by admission and is in no class.

A token figure for a class is not stored. For display, a class's allocation is its bytes times the record's `tokens_per_byte_max`, rounded up to a whole token, computed exactly from the stored decimal text as admission computes it, never from the roster's current value and never in floating point. It is an allocation of a whole-request bound, not a measurement.

`prompt_admission` less the sum of the allocations is shown as one line, "overheads and rounding". It holds the declared per-message and per-request overheads and the difference between rounding up once per class, as the display does, and once per message and once for the definitions, as admission does. Where that difference is negative the line shows zero and the detail view shows the signed figure. Sums made for display saturate; no display figure is used to decide again whether a request fitted.

The two constants are stored as decimal text: the shortest decimal that reads back as the value admission used, which is the form admission's own arithmetic converts them through. That is the text `strconv.FormatFloat(x, 'g', -1, 64)` gives, which admission parses into an exact fraction (`decimalRat` in `internal/budget`); it may be in exponent form, and a reader parses it as that function's output.

### Item rows, for refused requests only

For a refused record, one row per item, in request order (defined below the tables):

| Member | Meaning |
|---|---|
| `class` | The item's class. |
| `source_kind` | One of seventeen names: `history_turn`, `attachment`, `tool_call`, `assistant_text`, `tool_result`, `diff`, `effect`, `reviewer_output`, `block`, `proposal`, `critique`, `disposition`, `candidate`, `input`, `malformed_output`, `definitions`, or `generated` for text the engine wrote. Which of them an item of a class may have is in the table below. |
| `source_id` | The journal row the item was rendered from, by the table below, at most 128 bytes. Absent where the table says none, and where the row is not durable when the request is refused. |
| `rendered_sha256` | The hash of the bytes as they appear in the request. Rendering can quote, escape or trim, so this is not always the source row's hash. |
| `bytes` | The rendered bytes this item contributes, in all the places it appears. |

What an item is, class by class. An item of a class has one of the source kinds listed for that class and no other.

| Class | `source_kind` | `source_id` | One item is |
|---|---|---|---|
| `system_text` | `generated` | None | All the engine-written text of this class in the request, as one item |
| `tool_definitions` | `definitions` | None | The whole counted encoding of the definitions |
| `history` | `history_turn` | The earlier turn's id | Everything the history renderer writes for that turn: its input, its answer, what it carries of the turn's effects, and its framing. Where the history holds at least one turn, every byte the history renderer writes belongs to a turn: what it writes before the first turn belongs to the first, and what it writes between two turns or after the last belongs to the turn before |
| `history` | `generated` | None | What the history renderer writes for a history that holds no turn, which is its preamble line, as one item. A reviewer's re-review and its repair carry it in a conversation's first turn. A history with a turn has no such item |
| `history` | `input` | The earlier turn's id | One earlier input shown to a referee: the input's text. The headers the referee's renderer writes around the inputs are `system_text` |
| `current_input` | `input` | This turn's id | The prompt |
| `attachments` | `attachment` | The attachment's `observation_id` in `turn_attachments`, which is unique to the file | One attached file's content as rendered. Two paths holding the same bytes are two items |
| `tool_calls` | `tool_call` | The call's id in `tool_calls` | One call, wherever the request counts it: its encoded object in a calls array or its `function_call` item, its provider call id on a tool message, and its showing in the author's evidence or in a referee's request. These are one item where the call has its row; a call with no row follows the rule for appearances below |
| `tool_calls` | `assistant_text` | The id of the attempt whose output it was | The text of one assistant message that carries calls. An earlier turn's answer is not this: it is in that turn's `history_turn` item |
| `tool_calls` | `generated` | None | All the brackets and separators of the request's Chat Completions calls arrays, which belong to no one call, as one item |
| `tool_results` | `tool_result` | The result's id in `tool_results`, where it has a row there; none otherwise, as for a command referee's reads | One result as rendered, in a tool message, in the author's evidence, in a referee's read loop, or cited to a revision |
| `candidate` | `candidate` | The candidate's id | The candidate |
| `candidate_diffs` | `diff` | The change set's id in `change_sets`. Diffs are rendered only from a change set that was loaded, so the row always exists | All the diffs of one change set |
| `candidate_diffs` | `effect` | None | One staged effect, with its pinned definition and its arguments. A staged effect has no row in `effects` when it is rendered: those rows are written when the turn's effect set is stored. The label a rendering shows for it, such as `e1`, is not an id and is not stored as one |
| `reviewer_feedback` | `reviewer_output` | The id of the attempt that produced the output as carried: the repair's, where a repair produced it | One reviewer's output as carried |
| `blocks` | `block` | The block's id | One block |
| `repair_material` | `malformed_output` | The id of the attempt whose output is being repaired | That output as carried |
| `deliberate_material` | `proposal`, `critique`, `disposition` | The item's id in `deliberation_items`, an integer, as decimal text, where it has a row there; none otherwise | One proposal, one critique, the disposition. A critique's request carries proposals; the integration carries proposals and critiques; a deliberate review, a deliberate re-review and the integrator's revision carry all three. The candidate's own text is `candidate`, and the markers around any of these are `system_text` |

How many items there are is fixed, so that two implementations give the same rows, ordinals, hashes and `item_count`:

- A `generated` item, and the `definitions` item, is at most one for each class in a record, and holds every byte of that kind in the class.
- An item with a `source_id` is exactly one for each distinct class, source kind and `source_id` in a record, and holds every byte rendered from that source in that class, wherever in the request it appears.
- An item of any other source kind with no `source_id` is one for each appearance of a unit the table's last column names: one effect, one result, or one counting of a call that has no row, so that such a call's object in a calls array, its call id on a tool message and its showing in evidence are three items. Appearances are never merged, also not two appearances of what is the same unrecorded call or result: with no row to name there is nothing to merge them by.

**No empty items.** An item exists only where at least one counted byte belongs to it. A source that renders no counted byte has no item: an attached file that is empty is the plain case, its fences and label being `system_text`. So a class's number of items can be lower than the number of sources rendered, and the exact counts of section 8 count only items with bytes.

An item has no count of its appearances. An earlier revision stored one, and it could not be defined: the same bytes can be put in a ledger as one entry or as several, and a count of entries would differ between two correct implementations. What is stored does not depend on how a renderer divides its entries:

- **Request order** is the order of the counted bytes: the messages in order, and within a message its tool call id where it is a tool message, then its content, then its calls in their order; the encoded definitions come after the last message.
- An item's `bytes` is the number of counted bytes that belong to it.
- An item's `rendered_sha256` is the hash of those bytes concatenated in request order, with nothing between them.
- An item's place, and so its `ordinal`, is that of its first byte in request order.

A `source_id` names a row that is committed when the record is written, or is written by the same transaction. Where the rendering has no such row the member is absent, and no other id stands in for it: a command referee's reads, which are journaled only with its decision; a call or a result not yet recorded when the request that shows it is refused; a staged effect; a deliberation item with no row. The schema fixes the names and does not check the pairing of class and source kind; a test does (section 8). The `instructions` class has no item rule until that feature is designed, which will need a source kind of its own and a new `record_version`.

A refused record's items sum to its class totals, class by class.

Item rows are not written for reserved requests. In a tool loop each step's request repeats every earlier result, so item rows for every request would grow with the square of the number of steps. For a reserved request the larger items can usually be found afterwards from rows the journal has (tool results, attachments, history turns); this document does not promise that every item of a reserved request can be reconstructed.

### When it is written

The engine's transactions roll back when a step fails, and a refusal is such a failure. So:

- **A reserved request.** The snapshot is written in the transaction that commits the reservation and the attempt, once both exist ("Which requests").
- **A refused request, ordinarily.** The helper builds the whole snapshot (the record, its classes and its items) before it returns the refusal, and the refusal carries it out of the transaction, which is then rolled back with whatever it wrote. The snapshot is written in the budget path's transaction, with the budget event and the end of the turn, with `terminal_cause` true.
- **A reviewer's continuation refused for context.** That path ends the turn `incomplete` with `reviewer_failed:<id>:context_admission` in a terminal transaction of its own, not through the budget path. The snapshot is written in that transaction, with `terminal_cause` true. The outcome is unchanged.
- **A refused delivery.** A delivery's attempt is created before the test, and a refusal is committed in the same transaction as `not_sent:budget`. The record is written there, with the attempt's id and `terminal_cause` false. The turn's outcome, which was decided before the delivery, is unchanged.

No outcome, reason or event of any turn changes. The rows are append-only, like the journal's other evidence.

**A record must not change what happens.** This feature is diagnostic, and a fault in it is contained.

- *The mechanism.* The journal's transaction gains a nested scope, a savepoint. A record, its class and item rows and the taking of its `seq` are written inside one, and nothing else is: not the reservation, the attempt, the terminal state or an event. The checks and triggers of the three tables abort the statement that breaks them and never roll the transaction back, and no constraint of the three is deferred, so that a refused row fails at its own statement and can be contained. Today the transaction has no such operation; returning an error rolls back all of it, and a second transaction cannot be opened inside it.
- *What is contained.* If building the snapshot fails, or the journal refuses one of its rows (a constraint, a malformed value), the scope is rolled back and released, so no part of the record survives, and the rest of the transaction is untouched. A second record marked `terminal_cause` for a turn is refused by the unique index like any other bad row and is handled the same way: its fallback, which is marked the same, is refused too, the engine logs it, and the outcome and the cause already recorded stand.
- *The fallback.* The engine then writes, in a scope of its own, a record with `attribution` `unavailable` and no class or item rows. The helper, or the projection check, captures these members before it builds anything else: `turn_id`, `participant`, `kind`, `status`, and the three turn figures where the status is `refused_turn` or the kind is `round_projection`. The writing step supplies `terminal_cause`, and `attempt_id`, which it has wherever the status is `reserved` or the request is a delivery. The fallback always has all of these. Every other member is included where it is known and absent where it is not; none is invented. If a member the fallback must have cannot be supplied, or the fallback is refused too, the engine logs it and writes no record.
- *What is not contained.* A failure to roll back or release the scope, and any database error that invalidates the transaction, are failures of the journal like any other, even when writing a record is what exposed them. They fail the transaction, and what follows is what follows any journal failure today.

Apart from that last case, the reservation, the attempt, the budget event and the end of the turn are committed as they would have been. A client shows a figure an `unavailable` record lacks as unavailable, never as zero.

## 3. How the classes are known

By the time a request reaches the admission test it is a list of messages, and nothing in a message says which of its bytes were history and which were a tool result. A reviewer's one `user` message holds the input, the candidate, the diffs and the author's evidence.

So the classification is made where the bytes are composed. Each renderer returns, alongside what it renders, a **ledger** of it: entries of `(class, source kind, source id, bytes)` covering every counted byte it produced. An entry gives the counted bytes themselves, or where they lie in the counted bytes, and not only how many there are, since an item's hash is of its bytes. Entries for one appearance of a unit that has no journal row carry a mark the renderer gives that appearance, so that the appearance is one item however many entries it is made of, and two appearances stay two. "Account" already names something else in the engine, the author's tool account, and is not used for this. That means the prompt builders, the assembly of a tool step's continuation, the history renderer, the attachment and effect renderers, the author-evidence renderer in the engine, and the referee's request builders. A ledger is not made by splitting a string after it has been flattened. Text the engine adds to a request after a builder has returned, such as the tool-limit statement, a reviewer's attempt note, and a note or wrapper put on a repair, has its entry made by the code that adds it, where it adds it; the helper is given a ledger that is already complete.

Rules:

1. **Derived, not parallel.** A renderer produces its ledger from the same values it writes, in the same function.
2. **The same counting as admission.** `prompt_bytes` and the ledger use the counting admission uses for that recipient, through the same code. Admission already counts by dialect, and there are two: Chat Completions and Responses. Both count message content, the call id of a tool message and the encoded definitions array in that dialect's form; they differ in an assistant message's calls, as rule 1 of section 2 says. The record names the dialect. A referee's request is counted by the referee endpoint's dialect, which can differ from its caller's. This feature does not implement a serializer of its own. No dispatch test counts bytes outside its messages and definitions: the attachment bytes that some projections add as an extra figure are a projection's, and at dispatch the attachments are already in the messages.
3. **Checked, and never trusted for admission.** When a record is made, the class bytes are summed and compared with `prompt_bytes`. Equal: `attribution` is `exact`. Unequal, in either direction: `attribution` is `inexact`, `attribution_difference` holds the signed difference, the class rows and items are written as computed, and the engine logs it. No class is invented to absorb a difference. Admission never reads the ledger, and a turn proceeds exactly as it would have.
4. **Totals are not the only test.** Equal totals can hide bytes attributed to the wrong class. The tests of section 8 therefore assert each class's expected bytes for known requests, not only the sum.
5. **Prompts do not change.** The messages and the definitions sent are byte for byte what they were before this feature.

## 4. Reading it back

### On the wire

**The feature.** The handshake has no list of features today, and an engine's answer to a request type it does not know is `bad_request` with no detail, which is also its answer to several malformed requests; a client cannot tell the two apart. So this delta does not rely on that answer. The reply to `hello` gains `features`, a JSON array of strings, and an engine built with this delta includes `"request_records"` in it. This delta defines that member of the reply itself and depends on no other document for it. The v17 delta, a draft that is not approved, proposes the same member for both `hello` frames; if it is ratified the two are one member, and nothing here changes. An engine with this delta always has this name to list, so the list is never empty because of it. A client sends the two requests below only to an engine whose reply lists the feature; for any other engine it treats the record as unavailable and sends neither. For this feature the client declares nothing and the engine requires nothing: it is optional in both directions. The checks the handshake already makes still apply before either request: the base protocol version, and under v17 the required `turns` declaration. An engine from before this delta sends no `features`, and a client from before it ignores the member. The protocol version does not change, and this delta does not depend on v17 being built: it defines the member for the reply if v17 has not.

The feature is listed only by an engine in which every renderer of section 3 returns its ledger. The work may land in stages, and records may be written before the last renderer is done, with `attribution` `inexact` where a renderer is not yet covered; until then the engine does not list the feature and no client reads the records.

**The requests.** They have the shape of the journal queries the socket already has (`evidence`, `reviews`): a `cursor` that is a string, a `limit`, and `next_cursor` in the reply. The rules below are these requests' own. They are stricter than those queries in two places and are not claimed as their rules: the cursor is bare decimal text, and a limit out of range is refused where `reviews` clamps it.

- `request_records{turn_id, cursor?, limit?}` returns `{items, next_cursor?}`: the turn's records in `seq` order, each with its class totals and, for a refused record, the number of its items, not the items.
- `request_record_items{record_id, cursor?, limit?}` returns `{items, next_cursor?}`: one refused record's items in order. Each item has an `ordinal`, counted from 1 in request order within its record.

**The replies.** Members have the names of section 2. An integer is a JSON number, and none is outside a signed 64-bit integer; `seq` is positive. A member a record lacks is omitted from its object and is never `null`. The two constants are JSON strings holding the stored decimal text. `terminal_cause` and `turn_exhausted` are JSON booleans. A hash is 64 lower-case hexadecimal characters. `recorded_at` is the stored text, a time in RFC 3339 form in UTC.

A record, in the `items` of `request_records`:

```
{
  "id": string, "seq": integer, "turn_id": string, "attempt_id"?: string,
  "participant": string, "recipient"?: string, "phase"?: string, "round"?: integer,
  "kind": string, "status": string, "terminal_cause": boolean,
  "context_bound"?: integer, "usable_bound"?: integer, "dialect"?: string,
  "tokens_per_byte_max"?: string, "bytes_per_token"?: string,
  "prompt_bytes"?: integer, "prompt_admission"?: integer, "max_output"?: integer, "estimate"?: integer,
  "turn_charged"?: integer, "turn_limit"?: integer, "turn_exhausted"?: boolean,
  "attribution": string, "attribution_difference"?: integer,
  "record_version": integer, "recorded_at": string,
  "classes": [ {"class": string, "bytes": integer, "items": integer} ],
  "item_count": integer
}
```

`classes` is always present, in the order of section 2's class table, and is empty for a record with no class rows. In a class's object, `items` is the stored number of items of that class, present for a reserved record too. `item_count` is always present; it is the number of the record's stored item rows, and is 0 for a reserved record, a projection record and a fallback.

An item, in the `items` of `request_record_items`:

```
{
  "ordinal": integer, "class": string, "source_kind": string, "source_id"?: string,
  "rendered_sha256": string, "bytes": integer
}
```

A client ignores a member it does not know.

Paging:

- The cursor is the decimal text of the `seq` of the last record returned, or of the `ordinal` of the last item. It is exclusive: a page holds rows strictly after it. Without a cursor a page starts at the beginning. A cursor names a position, not a row, so there is no "cursor not found": a cursor past the last row gives an empty page with no `next_cursor`.
- `next_cursor` is absent when no row remains.
- A cursor is one or more ASCII digits, with no sign and no leading zero but for `0` itself, and no greater than a signed 64-bit integer holds. A `limit` is a JSON number written as an integer, with no fraction and no exponent: `1.0`, `1e2` and a string are each `bad_request`.
- `limit` defaults to 100 and may be from 1 to 500. A limit outside that range, a cursor that is not the decimal text of a non-negative integer, a `cursor`, `turn_id` or `record_id` that is not a JSON string, and a missing or empty `turn_id` or `record_id` are `bad_request` with a detail naming the member, in the optional `detail` the wire's error already has.
- A page never exceeds the wire's frame limit, measured over the whole encoded reply frame with its envelope and newline: the engine ends a page early where the next row would exceed it. A page with rows remaining holds at least one row where one fits. A participant's or a referee's name has no enforced length, and the reply echoes the request's id, so a single row can be too large for a frame; the answer is then the error `frame`, as the `reviews` request answers a first item that does not fit alone. A page is never returned empty with a continuation, and no name is cut.
- Records are appended in `seq` order, and a turn's records are only ever added after those it has, so rows appended while a client pages are after every cursor already issued: nothing is skipped or repeated, for a turn that is still running and with other turns writing records between.
- An unknown turn or record is `not_found`. The items of a reserved record, and of a projection record, are an empty page, not an error.

No event is added. Both requests are answered for the turn or record asked for, whatever other turns are open or finishing.

### In the TUI

- **`/budget`** gains a section for the selected turn: one row per record, with its recipient, kind, status, prompt admission, output bound and usable bound, and under a selected row its classes, largest first, with bytes and allocations, and the "overheads and rounding" line. Allocations are labelled as allocations. A projection record's row is labelled as a projection, and its `estimate` is shown as the projected total for the turn and not as a prompt estimate. An `inexact` record's breakdown is labelled as not exact, with the difference; an `unavailable` one says the breakdown could not be recorded.
- **Order.** Wherever classes or items are listed largest first, the order is by bytes, and among equals by the class table's order for classes and by `ordinal` for items.
- **A referee's refusal.** The cause of an ending is the record marked `terminal_cause`, found by that mark and never by matching a name in the reason. The name in a `budget:context` reason is the model the request was tested for, which is that record's `recipient`; for a referee's request it is not the `participant`, which is the caller, and the TUI names the two as what they are.
- **An ending on a budget reason**, which is `budget:context`, `budget:turn`, or `incomplete` with `reviewer_failed:<id>:context_admission`, is explained in the answer view and in `/why` from the record marked `terminal_cause`, not from the latest refused record, which can be a later delivery's.
  - A reviewer's continuation refused for context is explained as a `budget:context` ending is, from its request record, and the explanation names the reviewer. Today the TUI explains only the two `budget:` reasons; this is added.
  - Where it is a request record, the explanation names the recipient, the kind of request and the round, the figures of the failed test, the classes largest first, and the five largest items with what each is. The advice the TUI gives today is chosen from the classes. Any figure for what a remedy would save is marked as an estimate.
  - Where it is a projection record, the explanation says which check ended the turn and with what figures: that the round's projected total would have passed the turn's budget, or, where `turn_exhausted` is true and the total fits, that the turn's budget was already exhausted, in either case before the revision's request was tested; or that the caller's next request could not hold the step's answers. It shows the turn's earlier records and presents none of them as the cause.
- **An ending with no record of its cause.** Where a turn ended on a budget reason, its records were read, and none is marked `terminal_cause`, the TUI says that no record of the cause was written, shows the records the turn has, and gives today's explanation. It does not conclude that the ending was a projection, and it does not present another record as the cause.
- **Unavailable is not the same.** Where the engine does not list the feature, or the records could not be read, the TUI says that.
- **After a restart, and for a client that attached late**, all of this works: it reads the journal.
- **A turn from before this feature** has no records at all, and the TUI says the record does not exist for that turn.
- **Opening an item.** An item with a `source_id` can be opened through the existing evidence view where that view shows its kind. An item without one is shown with its kind, size and hash, and marked as having no stored source.

## 5. What it makes possible, and does not do

With `prompt_admission` and `prompt_bytes` stored beside reported prompt usage, "how far above real usage is admission, for each recipient, for large requests" is one query. Today usage is recorded per attempt and an attempt has one reserved record. Once each send is tested and metered separately (v10), the comparison is made per send, against that send's usage. This feature stores what the query needs; it adds no command that runs it and changes no constant.

A referee's reserved request is also stored in full in `referee_requests`, keyed by the same attempt: each message's content, and the definitions, are held in the journal's content store and named there by hash, and the journal reads the request back as messages and definitions (`RefereeRequest`). The two do different work: that table is the request, and this record is its sizes by class and the figures of its test. The record's `prompt_bytes` equals the bytes counted, by the referee's dialect, over what the journal reads back.

It does not change what is sent, what passes admission, what reviewers see or what an approval binds to. Tying approvals to the whole request, replacing large results with references, and journal search and checkpoints are later phases of the operator's note, each needing its own design change.

## 6. Storage

One new migration, with the next unused number in the tree it lands on. At `1e4544c` the newest is 029, so it would be 030 unless another lands first. It adds three tables and changes none.

**`request_records`**

- `id` text, the primary key. `seq` integer, not null, unique.
- `turn_id` not null, referring to the turn. `attempt_id` nullable, referring to the attempt.
- `participant` not null. `recipient`, `phase` nullable. `round` integer, nullable.
- `kind` not null, one of the twenty kinds of section 2, `skeleton` included. `status` not null, one of `reserved`, `refused_context`, `refused_turn`, `refused_projection`.
- `terminal_cause` integer, 0 or 1, not null.
- `context_bound`, `usable_bound`, `prompt_bytes`, `prompt_admission`, `max_output`, `estimate`: integers, nullable, each not negative where present. `tokens_per_byte_max`, `bytes_per_token`: text, nullable. `dialect` text, nullable, one of the two names where present.
- `turn_charged`, `turn_limit` integers, `turn_exhausted` 0 or 1: all three present when `status` is `refused_turn` or `kind` is `round_projection`, and all three absent otherwise.
- `attribution` not null, one of `exact`, `inexact`, `unavailable`. `attribution_difference` integer, signed: zero when `exact`, not zero when `inexact`, null when `unavailable`.
- `record_version` integer, not null, 1.
- `recorded_at` text, not null: RFC 3339 in UTC, the form the journal writes its other times in.
- Checks: `status` is `refused_projection` exactly when `kind` is `round_projection` or `skeleton`; `terminal_cause` is 0 when `status` is `reserved`; `attempt_id` is present when `status` is `reserved` or `kind` is `delivery`.
- Indexes: on `(turn_id, seq)`; on `attempt_id`; and a unique index on `turn_id` over the rows where `terminal_cause` is 1, so a turn has at most one cause.

`turn_charged` and `turn_limit` are not negative. A fallback record (section 2) meets every check above: the members those checks require are the ones the fallback always has.

**`request_record_classes`**

- `record_id` not null, referring to the record; `class` not null, one of the fourteen; `bytes` integer, at least 1; `items` integer, at least 1.
- Primary key `(record_id, class)`.

**`request_record_items`**

- `record_id` not null, referring to the record; `ordinal` integer, at least 1; `class` and `source_kind` not null, each one of its fixed names; `source_id` text, nullable, at most 128 bytes; `rendered_sha256` text, not null, 64 lower-case hexadecimal characters; `bytes` integer, at least 1.
- Primary key `(record_id, ordinal)`.

All three are append-only: each has the triggers that refuse an update and a delete, as the journal's other evidence tables have. Child rows have no version of their own and are read by their record's `record_version`.

**Order.** `seq` is taken from the journal's sequence inside the writing transaction, so a rollback returns it unused and a record's place among messages, attempts and tool results is the place of the transaction that wrote it. A reserved record's `seq` is therefore after its attempt's, among those of the rows the same transaction wrote. A refused record is written by the transaction that ends the turn and takes its `seq` there, after everything the turn committed before. Records do not use the event sequence and emit no event, so replaying events is unchanged by them.

**What else changes.** No existing table changes. The journal's store and queries, the dispatch helper and every caller of the reservation, the prompt and render builders, the socket's handlers, the client, the TUI and their tests do.

## 7. Compatibility

- **Journal.** Section 6. A journal from before opens and replays as before, with no records for its turns.
- **Wire.** Two new requests and one optional feature name. No existing request or event changes, and the `hello` reply gains one optional member.
- **v10.** When each send, a retry included, makes its own reservation, each has its own record; an attempt may then have several, and the record gains the id of the send. A refused retry has an attempt, and its record carries it. Until v10 is built, a retry makes no new test and has no new record.
- **v16.** Counting by dialect is built, and rule 2 of section 3 follows it.
- **v17.** Records are per turn; nothing here assumes one open turn. `features` is defined here for the reply (section 4) and proposed by v17 for both frames; they are one member.
- **v18.** A carrier is not a dispatch and has no record. Once v18's skeleton check is built, a skeleton that ends the turn has a projection record; until then no record has that kind. The allowance line and the limit statements, as actually sent, are `system_text`.
- **Cost.** Records equal the dispatch tests made, plus at most one projection record for a turn. Class rows are at most fourteen for each record. Item rows are written for refused requests only, one for each item of that request. As an estimate: a review turn of a hundred and fifty author tool steps with two reviewers, each of which also takes a few steps, makes about a hundred and sixty tests, so about a hundred and sixty records and, with five to eight classes present in each, about a thousand class rows. That is a lower bound for a turn whose steps ask for referee decisions: each decision is one more test and one more record, and a command referee's read loop one more for each of its steps.
- **Privacy.** No prompt, result or model output is stored by this feature. What it stores is still sensitive: sizes, classes, source ids and hashes are derived from content, and the hash of a short or guessable text can be confirmed by anyone who can guess the text. These rows are evidence in the local journal like its other rows. They carry no label of their own: they are readable by exactly those who can read the journal and use its socket, and nothing of them is ever put in a request to a model.

## 8. Acceptance

Tested through the engine with the fake adapter unless a line says otherwise.

The ledger:

- For each of the eighteen kinds that are requests, which is every kind but the two projections, and for a recipient of each dialect, the class bytes sum to `prompt_bytes` and `attribution` is `exact`: tested with history, attachments, tool calls and results, diffs, staged effects, blocks in each state, reviewer feedback, cited reviewer results in a revision, earlier turns' effects in history, and for each of a web, a command and an MCP referee.
- Expected bytes per class for a request with two earlier turns, one with an effect: the history renderer's own labels and separators, and the effect's result as the renderer writes it, are `history` and not `tool_results`; the builder's wrapper around the history is `system_text`. For a referee's request with earlier inputs: the input text is `history` and the labels around it `system_text`. The encoded definitions and calls arrays are whole in their classes. For a Responses recipient with two calls in one assistant message, `tool_calls` holds the two encoded `function_call` items and the record's `dialect` says so. A referee on a Responses endpoint called by an author on a Chat Completions endpoint: the referee's record has the referee's dialect and is exact.
- For a set of refused requests that together hold at least one item of every row of section 2's item table, no one request being able to hold them all: an author's request with history, two attachments and a tool loop on a Chat Completions recipient; a review with a candidate, diffs, a staged effect and the author's evidence; a re-review with a block; a revision with reviewer outputs, one of them produced by a repair; a reviewer repair; a deliberate review, which carries proposals, critiques and the disposition; and a referee's request with earlier inputs. In each, every item's `source_kind` is one the table allows for its class, and where the table names a row its `source_id` is that row: the earlier turn for a `history_turn` and for a referee's earlier `input`; this turn for the current `input`; the `observation_id` for an `attachment`; the call's row for a `tool_call`, which is one item though the call is counted in a calls array, on a tool message and in evidence; the producing attempt for `assistant_text`, `reviewer_output` and `malformed_output`; the change set for a `diff`; the row in `deliberation_items`, as decimal text, for a proposal, a critique and the disposition. Where the table names none, the item has none: a staged effect's item has no `source_id` and does not carry its `e1` label as one. An item of a class with a source kind the table does not list for it fails the test.
- For the author's request of that set, the items are asserted exactly, class by class and in total: one `generated` item for `system_text` and one for `tool_calls`; one `definitions` item; one `history_turn` item for each earlier turn and no other `history` item; one `input` item for the current input; one `attachment` item for each of the two attachments, which hold identical bytes and have different `source_id`s; one `tool_call` item for each call and one `tool_result` item for each result, every one of them having its row when the request is built, which the fixture checks; and one `assistant_text` item for each assistant message that carries calls and has text. Each class's items sum to its total.
- The same request, its ledger emitted once with every renderer's entries as coarse as they can be and once with each entry split into several: the two records are identical, row for row, in ordinals, bytes and hashes. The same for a refused request holding a staged effect shown twice and a result with no row shown twice: split or not, each appearance is one item and the two appearances are two.
- An author's request with three attachments, one of them an empty file: two `attachment` items, the class's `items` is 2, the ordinals have no gap, and the empty file's fences and label are in `system_text`.
- A re-review refused in a conversation's first turn, and its repair refused: each has one `history` item, `generated`, with no `source_id`, whose bytes are the history document's preamble. The author's request of the set above, whose history holds turns, has none.
- A call with no row when the request that shows it is refused, counted in a calls array and on a tool message: two `tool_call` items, neither with a `source_id`.
- Every refused request of this section that renders diffs has a `diff` item whose `source_id` is a row of `change_sets`.
- Items are in request order: an item whose first byte is in an earlier message has a lower ordinal than one whose first byte is in a later message; within a tool message the call id precedes the content; the `definitions` item is last.
- A result with no row, shown in two places of one refused request: two items, neither with a `source_id`.
- Expected bytes per class, not only the sum, for requests built from known parts: content needing JSON escaping, multibyte text, several definitions, several calls in one assistant message, provider call ids, newlines the engine inserts, and one source appearing twice.
- The messages and the definitions sent to a fake participant are byte for byte what they were before this feature, with the delimiter source fixed.
- A renderer made to undercount, one made to overcount, and two errors that cancel: the first two give `inexact` with the signed difference, no invented class and no negative bytes; the third is caught by the per-class assertions. In each the turn's outcome and requests are unchanged.
- A reserved referee request: its record's `prompt_bytes` equals the bytes counted, by the referee's dialect, over the messages and definitions the journal reads back (`RefereeRequest`) for the same attempt.

The record:

- A review turn with a tool loop of three steps writes one record per reserved request, in `seq` order, each with its attempt, and class totals that grow by each step's calls and results.
- `prompt_admission`, `max_output`, `usable_bound`, `prompt_bytes`, `estimate` and the two constants are the values admission used; the constants, read back from their text, are exactly the values admission computed with.
- Every attempt that a dispatch of section 2 created and that survives in the journal, across the cases of this section, has exactly one record: `reserved`, or for a delivery refused, its refused record. The one exception is the case tested below in which a record and its fallback are both refused: that attempt survives with no record. A reserved author request, whose attempt is created after the reservation and after a message: its record carries that attempt's id, and its `seq` is after the attempt's.
- A request on a turn that has no budget record: its record is `reserved`, `estimate` is the estimate the engine computed, and the turn's figures are absent.
- For each of the twenty kinds but `skeleton`, `phase` is the phase of the request's attempt, or of the attempt it would have had, and `round` is the turn's current round at the test: 0 for a first author request, an integration, a proposal and a critique; 0 for the review of a first candidate and 1 for the review of a second; 0 for the revision of a first candidate and for its continuations; and for a referee's request the turn's round when it is tested.
- A referee's record has the caller as `participant`, the referee as `recipient`, and the referee's bounds and constants.
- A revision's record carries the round of the candidate being revised.
- For each row of "Where a refusal can happen", a refusal for context and one for the turn's budget: the record exists with the status that fits; `attempt_id` is absent, except for the delivery, where it is the delivery's attempt; `terminal_cause` is true, except for the delivery; classes and items are written, the items summing to the classes class by class; and the turn's state, reason and events are what they are today. For the paths that end through the budget path, the record is in the same transaction as the budget event and the terminal state, and a failure of the journal injected into that transaction leaves none of the three.
- For a request refused for context, the budget event's `admission` equals the record's `prompt_admission + max_output` and its `limit` equals `usable_bound`. A request whose `prompt_admission + max_output` overflows is refused for context, and the record, shown again, is still a refusal.
- A request refused for the turn's budget: `refused_turn`, with `turn_charged`, `turn_limit` and `turn_exhausted` as the refusing transaction read them. A turn already marked exhausted whose charge was then lowered by settlement: the next request is refused, its record's total fits the limit, `turn_exhausted` is true, and the explanation says the budget was already exhausted.
- A reviewer's continuation refused for context: the turn's state is `incomplete` and its reason `reviewer_failed:<id>:context_admission`, as today; the record, `terminal_cause` true, is written in the same transaction as that transition and its budget event.
- A delivery refused: the delivery is `not_sent:budget`, no budget event is emitted, and the turn's outcome is unchanged.
- A command referee's read-loop continuation refused before its reads are journaled: the items for those reads have no `source_id`, and have sizes and hashes; the earlier steps of the loop have reserved records with their attempts.
- A revision refused by the round projection after its author and reviewer requests were reserved: the turn ends `budget:turn` as today and has one more record, `round_projection`, `refused_projection`, `terminal_cause` true, with `estimate` equal to the budget event's figure and the turn's figures, and no class or item rows. A turn marked exhausted whose charge settlement then lowered, refused by the round projection with a total that fits: `turn_exhausted` is true and the explanation says the budget was already exhausted.
- A submission refused by the projection at submission creates no turn and no record. A carrier rendered for an allowance writes no record.
- Every turn that ends on a budget reason, across all the cases above, has exactly one record with `terminal_cause` true. The one exception is tested below: a record and its fallback both refused.
- A test that inspects the engine's source fails when a function other than the helper calls either of the reservation's two entry points. Today's call from `reserve` to `reserveWith` is gone or is inside the helper; the test exempts nothing else.
- Every refusal the budget path is given carries a snapshot: one from the helper for each row of "Where a refusal can happen" that ends through that path, and one from `checkRoundFits` for the round projection. A refusal made to reach the budget path without one fails a test. A reviewer's continuation refused for context, which ends the turn in a transaction of its own, carries its snapshot to that transaction in the same way, and is covered by the same test.
- The author's site records the kind its caller states: `author` for a first request in a solo and in a review turn; `revision` for the first request of a revision in a review and in a deliberate turn; `integration` for the integrator's first request; `integration_step` for its continuation; `author_step` for a continuation of an `author` request, and of a `revision` in a deliberate turn.
- The referee's site records the kind its caller states, one case for each of the four: a web decision is `referee_web`; an MCP decision is `referee_mcp`; a command decision's first request is `referee_command`, and each later request of the same decision, after reads, is `referee_command_step`.
- A referee's reserved record carries its attempt's id, and the stored request for the same attempt exists when the transaction commits.
- Building a snapshot made to fail, and a child row made to violate a constraint after the record and some of its class rows were inserted, for a reserved request and for a refused one: no row of the failed record survives; the turn's requests, state, reason and events, and every other row of the transaction, are what they would have been; a fallback record with `attribution` `unavailable`, no class or item rows and the members section 2 names is written; and the failure is logged. A reserved fallback has its `attempt_id`, and a `refused_turn` one its three turn figures. With the fallback refused too: no record is written, the outcome is still unchanged, and the turn has no `terminal_cause` record; for a reserved request the attempt is committed and has no record. A round projection whose record is made to fail: its fallback is written with the turn's three figures.
- A failure to release the scope fails the transaction as a journal failure does today.
- A second record marked `terminal_cause` offered for a turn that has one: it and its fallback are refused, the failure is logged, the first record stands, and the transaction's other rows commit.

Storage:

- A journal from before migrates and reopens with no records; the three tables exist.
- Each check of section 6 refuses a row that breaks it: an unknown `kind`, `status`, `attribution` or class; a negative figure; a difference that disagrees with `attribution`; the turn's figures present on a context refusal or missing on a turn refusal; a second `terminal_cause` record for a turn; a reserved record with no attempt; a delivery's record with no attempt; a missing or malformed hash; a duplicate class or ordinal.
- A record, a class row and an item cannot be updated or deleted.
- No table of this feature holds prompt, result or model-output text, checked by writing records for requests built from marker strings and searching the three tables for them.

Reading it back:

- An engine built with this delta lists `request_records` in its `hello` reply. A client attached to an engine that does not list it sends neither request and shows the record as unavailable. A client from before this delta attaches to the new engine and runs a turn. A malformed `request_records` to a new engine is `bad_request` naming the member, and the client does not take it for a missing feature.
- The replies carry the members of section 4 and no others: a member a record lacks is omitted and not `null`; the constants are strings; `classes` is present on every record, in the class table's order, and empty where there are none; `item_count` is present on every record and 0 for a reserved, a projection and a fallback record.
- `request_records` returns a turn's records with classes, paged, with `next_cursor`. Records appended between pages, by the turn being read and by another turn running at the same time, are neither skipped nor repeated. A cursor past the end gives an empty page. An unknown turn is `not_found`.
- A refused record whose items exceed one frame is read whole through `request_record_items`: each page is within the frame limit as encoded, `next_cursor` is the last ordinal returned, the final page has none, and the ordinals read are 1 to the item count with none repeated. A limit of 0 and of 501, a cursor of `abc`, and an unknown record give `bad_request`, `bad_request`, `bad_request` and `not_found`; a cursor that is the JSON number `5`, a cursor of `-1`, of `007` and of twenty digits, and a `limit` of `1.5`, of `1.0`, of `1e2` and of `"5"`, are each `bad_request`; a reserved record's items are an empty page.
- A record with all fourteen classes, and an item with a `source_id` of 128 bytes, each written straight to the journal for this case, since no request the engine makes holds every class: each fits one frame. A record whose participant name is too long for a frame, and a request whose own id is, are answered `frame`, not with an empty page.
- `/budget` shows the selected turn's records and a selected record's classes, with allocations labelled, the "overheads and rounding" line, an `inexact` record marked and an `unavailable` one said to be so, its missing figures shown as unavailable and not as zero.
- Display arithmetic: with a fractional rate, a class's allocation is its bytes times the rate rounded up, computed without floating point; with several small messages the "overheads and rounding" line equals `prompt_admission` less the allocations; where that is negative the line shows zero and the detail shows the signed figure; with values near the integer limit nothing wraps.
- A turn that ended `budget:context` on tool results, on history and on attachments: the explanation names the recipient, the request and the round, lists the classes largest first and the five largest items, and gives the advice that fits. Two classes of equal bytes are listed in the class table's order, and two items of equal bytes by ordinal. A turn ended by a referee's request refused for context is explained from the record whose `recipient` the reason names.
- A turn ended by a reviewer's continuation refused for context: the answer view and `/why` explain it from its `terminal_cause` record as they do a `budget:context` ending, naming the reviewer, the figures of the failed test and the classes.
- A turn with a refused delivery after its terminal refusal: the explanation uses the `terminal_cause` record.
- A turn ended by the round projection: the explanation says so from the projection record, shows the earlier records, and names none of them as the cause. A turn that ended on a budget reason with no `terminal_cause` record: the TUI says no record of the cause was written, and does not call it a projection.
- The same explanations after the engine is restarted and from a client that attached after the turn ended. A turn written before this feature shows that it has no record.
- With two turns open, each turn's query returns its own records, and a reply that arrives after the selection moved is not shown against the wrong turn.

Not testable until the named design is built, and stated here as requirements on that work: one record per send with per-send usage (v10); a `skeleton` projection record for a step whose skeleton does not fit the caller (v18). The kind and its checks are in the schema from the start and are tested there; that the engine writes such a record is tested by the work that builds the check.

## 9. Open, for the operator

- **O1. Item rows only for refused requests.** The alternative, items for every request, makes a reserved request fully inspectable, at a cost that grows with the square of a loop's length.
- **O2. No event.** The record is fetched on demand. An event per test would let the TUI show a live context gauge for each participant, and would add an event to every dispatch.
- **O3. Every referee request is recorded:** web, command, command continuations and MCP.
- **O4. No stored token figure per class.** Bytes are stored and allocations are computed for display with the record's own constants.
- **O5. A mismatch does not stop a turn.** The ledger is diagnostic. The alternative, refusing to dispatch on a mismatch, would let a bug in it end turns.
- **O6. A projection that ends a turn has a record.** The alternative keeps records for dispatches only and has the TUI infer a projection from the absence of a cause, which a missed refusal path would also produce.
- **O7. An optional feature name in the `hello` reply.** The alternative is a new machine-readable member on `bad_request`, which changes the answer to every unknown request.
- **O8. A design delta, not a feature document.** It adds to the journal's schema and the socket's protocol, as the earlier deltas that did so were deltas.
- **O9. A failure to write a record does not change an outcome, short of a failure of the journal itself.** The alternative, failing the transaction, lets a diagnostic feature end a turn or block the end of one.
- **O10. An item has no count of its appearances.** Its bytes and its hash cover them all. A count needs a definition of one appearance that every renderer would share, and none was found that two implementations could not differ on.

## 10. Record of review

**Revision 1, December 3, 2026.** 14,227 bytes, SHA-256 `a7ae3f8b…0a318fd8`. Blocked by Codex against `226e7fa`, with S1 accepted, O1 to O5 supported, and the document held able to remain an additive feature document. Muse did not review: its quota was exhausted. Its ten required changes and where each is met:

| | Required change | Where it is met |
|---|---|---|
| 1 | A refusal rolls its transaction back; deliveries and reviewer continuations refuse differently | Section 2, "When it is written" |
| 2 | The whole inventory of reservations, the meaning of `round`, the referee's two identities, and what "sent" means | Section 2, "Which requests" and "The record" (`recipient`, `status`) |
| 3 | A complete, disjoint partition of the counted bytes, across every renderer | Section 2, the class table and the paragraph after it; section 3 |
| 4 | Items without a journal row; no universal claims about reconstruction or opening | Section 2, "Item rows"; section 4, "Opening an item" |
| 5 | The remainder includes rounding; recorded constants; what `estimate` is on a refusal; the turn's figures on `refused_turn` | Section 2, "The record" and the allocation paragraph |
| 6 | No negative class to absorb a mismatch; a validity indicator | Section 3, rules 3 and 4; `attribution` and `attribution_difference` |
| 7 | One record per admission test under v10; counting by dialect under v16 | Section 3, rule 2; sections 5 and 7 |
| 8 | Handshake gates still apply; the real unknown-request answer; paging that holds a large record | Section 4, "On the wire" |
| 9 | The cause of the ending against later records; endings with no record; scoping under v17 | `terminal_cause`; section 4, "In the TUI" |
| 10 | Acceptance beyond matching totals | Section 8 |

**Revision 2, December 3, 2026.** 26,502 bytes, SHA-256 `5a5cf037…d7551e6b`. Blocked by Codex against `226e7fa`. Codex held revision 1's requirements 1, 2, 4, 6 and 7 satisfied and 3, 5, 8, 9 and 10 partly, confirmed that the reviewer-continuation refusal ends the turn, and supported O1 to O5. Its five required changes, each taken:

1. The turn test also refuses on the exhausted mark, which stays set after settlement lowers the charge. `turn_exhausted` is recorded and explained separately; the context test is reproduced with admission's overflow rule (section 2).
2. Precedence among the class rules: the two encoded arrays and the history renderer's output are whole in their classes; a builder's wrapper is `system_text`; a referee's earlier inputs are `history` (section 2).
3. The paging contract: exclusive cursors, `next`, item ordinals, limits, errors, and frame sizing over the encoded reply (section 4).
4. An ending on a projection is said to precede the next dispatch test, not to mean no request was tested; unavailable records are kept distinct (section 4).
5. Acceptance cases for each of these (section 8).

Optional notes taken: `terminal_cause` defined by the terminal transition; `attempt_id` by a surviving attempt; hashing and placing of grouped items.

**Revision 3, December 3, 2026.** 32,352 bytes, SHA-256 `b153e31b9a7d686833aa4c27fb4648dd2dbc3583185667974385c40230ac263f`. Approved by Codex against `226e7fa`, with O1 to O5 supported. Then reviewed by syndic, which approved the direction and asked for the changes of revision 4.

**Revision 4, December 3, 2026.** Answering syndic's nineteen points on revision 3, all taken:

| | Point | Where it is met |
|---|---|---|
| 1 | A schema and migration | Section 6 |
| 2 | Do not infer a projection from a missing record | Projection records (section 2); the TUI's three cases (section 4); O6 |
| 3 | Every refusal path, and no reservation outside the helper | Section 2, "Which requests" and "Where a refusal can happen" |
| 4 | `admission` named two things | `prompt_admission`, and its relation to the budget event (section 2) |
| 5 | "Account" already means the author's tool account | "Ledger" and `attribution` throughout |
| 6 | Status of the document, and discovery of the feature | The status line and O8; the `features` name (section 4); O7 |
| 7 | What `seq` is, and paging by the existing conventions | Section 2 (`seq`); section 4; section 6, "Order" |
| 8 | Display arithmetic | Section 2, after the class rules |
| 9 | A failure to build or write a record | Section 2, "When it is written"; O9 |
| 10 | `referee_requests` | Section 5; `attempt_id` |
| 11 | Old effects in history are `history` | The class table |
| 12 | Hashes are sensitive | Section 7, "Privacy" |
| 13 | Stored strings are stable | Section 2, after the record |
| 14 | A formula for the cost | Section 7, "Cost" |
| 15 | What changes besides tables; partial landing | Section 6, "What else changes"; section 4, "The feature" |
| 16 | Review history | This section |
| 17 | The companion note's file name | The status line: the note is not in the repository and is not cited by path |
| 18 | `admitted` | Renamed `reserved` |
| 19 | An inventory of projections | Section 2, "Which requests" and "Projection records" |

**Revision 4** was 49,901 bytes, SHA-256 `d33834db1d8d99672f95d5bab37a7998e9e5f279bdeb52585ccb9d62eee99ec5`. Blocked by Codex against `3dcca28`, which confirmed the refusal inventory, the projection inventory, the budget event's arithmetic, the journal sequence, the migration number and the history description, and supported O6 to O9.

**Revision 5, December 3, 2026.** Answering Codex's five required changes on revision 4:

1. Counting by dialect is already built: the ledger covers both dialects now, the record names the dialect, and the calls rule is stated for each (sections 2, 3, 6, 8).
2. Containing a failed record write needs a nested scope the journal's transaction lacks; it is specified, with what it may contain and which failures remain fatal (section 2; O9).
3. The fallback's required members are named and meet every check; the turn figures may not be negative; "exactly one cause" is reconciled with the case where nothing can be written (sections 2, 6, 8).
4. A row too large for a frame is answered `frame`; missing ids are `bad_request` naming the member (section 4).
5. The round projection also refuses on the exhausted mark, and its `estimate` is the budget event's total (sections 2, 4, 8).

Optional note taken: the handshake's existing checks still apply.

**Revision 5** was 55,130 bytes, SHA-256 `151ba16041fcfdaa3199156c58f15dec2b7c84e7d7b42d877250fc8e1e646404`. Approved by Codex against `3dcca28`. Then reviewed by syndic, in deliberate mode, which held its nineteen earlier points resolved or mostly so, held the direction sound, and blocked on seven points.

**Revision 6, December 3, 2026.** Answering syndic's seven required changes on revision 5, each checked against the code at `1d881a5` and taken:

1. Four dispatches reserve before their attempt exists. The helper returns a snapshot and writes nothing; one journal function writes it once the attempt exists, in the same transaction (section 2, "Which requests"; section 6, "Order").
2. `reserved` on a turn with no budget record, where nothing is charged (section 2, `status` and `estimate`).
3. One closed list of the twenty kinds, with the phase of each and one rule for `round` (section 2, "Kinds, phase and round").
4. The shape of both replies on the wire (section 4, "The replies").
5. A reviewer's continuation refused for context is a budget ending for the TUI (sections 2 and 4).
6. The referee cross-check counts what the journal reads back, which is the whole request (sections 5 and 8).
7. The skeleton check is not built: the kind is in the schema, its record is required of the work that builds the check, and no other projection ends a running turn (sections 2, 7 and 8).

Optional notes taken: the paging rules are these requests' own; the constants' text form; checks that abort a statement and not the transaction; `rendered_sha256` not null and the form of `recorded_at`; `features` left as v17 defines it; referee requests in the cost example; stale cross-references in this section; the companion note's wording; a second `terminal_cause` record; a check that a delivery's record has its attempt.

**Revision 6** was 67,485 bytes, SHA-256 `362009034b71d0084948dfb16171b7de3c63108ff817e752505c70296b781de4`. Approved by Codex against `1d881a5`, with two optional notes. Then reviewed by syndic, which held its seven points resolved and blocked on four more.

**Revision 7, December 3, 2026.** Answering syndic's four required changes on revision 6, and Codex's two notes, which were two of the four:

1. The rule that every surviving attempt has one record now excepts a record and fallback both refused (section 8).
2. The round projection's record is built by `checkRoundFits` and carried by its refusal to the budget path; every refusal that path is given carries a snapshot (sections 2 and 8).
3. The referee appends no message between its reservation and its attempt; five sites reserve first, not four (section 2).
4. The author's site takes the kind from its three callers, and the writing function sets `terminal_cause` (section 2).

Optional notes taken: `features` is defined here and does not rest on v17, a draft; the forms of `recorded_at` and `seq`; one wording for a referee's round; a projection's `estimate` labelled as a projected total; the two reservation entry points and the source test; no deferred constraints; the error's existing `detail`. The first candidate's round is 0 in the code (`CreateCandidate`), as the acceptance cases assume.

**Revision 7** was 72,933 bytes, SHA-256 `033b06a7630188cab3bebd2678f44d4074e0402758f4aee63541607c0b31b370`. Approved by Codex against `1e4544c`, with one optional note. Then reviewed by syndic, which held its four points resolved and blocked on two more.

**Revision 8, December 3, 2026.** Answering syndic's two required changes on revision 7, the first of which was Codex's note:

1. The referee's site serves four kinds and takes the kind from its two callers; six sites, not seven, state their own (section 2, "Kinds, phase and round"; section 8).
2. What an item is, class by class: the source kinds a class may have and the row each `source_id` names, with `assistant_text` added as a seventeenth source kind (section 2, "Item rows"; section 8).

Optional notes taken: one baseline commit for what is said of the engine; the helper is given the recipient's constants; `phase` stored unchanged; entries for text the engine adds after a builder returns; `item_count` counts rows; the cursor's and the limit's grammar; the order among equal classes and items; a referee's refusal matched by `recipient`; the reviewer continuation in the snapshot test; the source test's one exemption. Not taken: the `instructions` class, which waits for that feature's design and is said so; the fractional seconds of `recorded_at`, which RFC 3339 leaves to the writer and no reader here depends on.

**Revision 8** was 80,618 bytes, SHA-256 `b4785af379203479f75744d0a9cba8019576504bb75c63197d8a4f33b3bfe149`. Read by Codex and by syndic at once, both against `1e4544c`. Codex blocked on one point and syndic on four, the same one among them; both held the referee kinds resolved, and Codex found the other item mappings supported by the renderers and the journal.

**Revision 9, December 3, 2026.** Answering both:

1. An attachment is identified by its `observation_id`, not its content hash, which two paths can share (Codex's one point; syndic's fourth).
2. How many items there are is fixed: one `generated` item for a class, one item for each distinct source, one for each unit that has no source (syndic's first).
3. The acceptance case for item sources is a named set of refused requests, not one request (syndic's second).
4. A staged effect has no row when it is rendered, and its item has no `source_id` (syndic's third; Codex's optional note).

Optional notes taken: when a `diff`, a result and a deliberation item have no `source_id`; which attempt a repaired reviewer output names; the written form of a `limit`.

**Revision 9** was 84,317 bytes, SHA-256 `1a2e217523fa1535fbcb015a674ec96b106a3a3f49ad1ef0f135d803f1d384a1`. Read by Codex and by syndic at once, against `1e4544c`. Codex held the attachment point resolved and blocked on three points; syndic blocked on seven. Three were shared: the count of appearances was undefined, an acceptance sentence still asked for an effect's row, and the acceptance cases named requests that cannot be built.

**Revision 10, December 3, 2026.** Answering both:

1. `occurrences` is removed. An item's bytes and hash cover every place it appears, request order is defined over the counted bytes, and nothing stored depends on how a renderer divides its ledger entries (section 2; O10). This answers Codex's third point and syndic's first and second.
2. The exact item assertion for the author's request is corrected: the current input is an item, the history renderer writes nothing that belongs to no turn, and `assistant_text` is only for a message carrying calls (Codex's first). The history's `generated` row is removed from the table for the same reason.
3. No acceptance sentence asks for an effect's row (Codex's second; syndic's fifth).
4. The disposition is carried by a deliberate review, a re-review and the integrator's revision, and the acceptance set names a deliberate review (syndic's third).
5. The case with all fourteen classes is written straight to the journal (syndic's fourth).
6. Each appearance of a unit with no row is its own item (syndic's sixth).
7. A referee's earlier inputs are items by earlier turn, and the renderer's own headers are `system_text` (syndic's seventh). That the renderer must be given the turns' ids is for the task that changes it.

Optional notes taken: a diff always has its change set's row, since diffs are rendered only from a loaded change set; a deliberation item's id as decimal text; the cause found by its mark, not by matching the reason; ids and cursors that are not strings; the eighteen request kinds named in the ledger case.

**Revision 10** was 88,765 bytes, SHA-256 `92b5488b18f6cc741af610cdf0789f31612150da434671d907f33204650af4a4`. Read by Codex and by syndic at once, against `1e4544c`. Both held the removal of `occurrences` and the order of a request sound. Codex blocked on two points and syndic on two, one of them shared.

**Revision 11, December 3, 2026.** Answering both:

1. No empty items: an item exists only where a counted byte belongs to it, and a class with no byte has no row (shared; Codex's second, syndic's second).
2. A history that holds no turn still writes its preamble, which a re-review and its repair carry; it is one `generated` item (Codex's first). The row removed in revision 10 returns for that case alone.
3. A call with no row is an item for each of its countings, like any unit with no row (syndic's first).

Optional notes taken: the splitting test extended to units with no row, and the mark a ledger gives an appearance; a ledger entry gives the bytes; a class's `items` on a reserved record; "a deliberate re-review"; nothing counted outside messages and definitions; that no request has the `instructions` class was checked; a `diff` regression case; the tool-loop fixture checks its rows; O9 before O10.

A text cannot hold its own hash; revision 11's size and hash are in the record of its approval.
