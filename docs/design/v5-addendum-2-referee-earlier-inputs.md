# v5 addendum 2: the referee sees the conversation's earlier inputs

Revision 4, DRAFT, dated December 2, 2026. Author: Fable. Not approved, not hash-bound. Revision 3 (18,803 bytes, SHA-256 `40fa43c50999d9ee3160adcfc252384b0a29fb64dc3c744d70b26da380f875bb`) was approved by Codex on December 2, 2026, and the operator then chose the other rule for which inputs are kept under the bound (section 2, "Bound"), which this revision writes in. Revision 2 (16,702 bytes, SHA-256 `f97ca6c05bd1765443071e92de78d30417acf34745e00c0dbb82e9d7de7ddf6c`) and revision 1 (8,863 bytes, SHA-256 `d7bd21e4b299c9f83d7f94b53a8219eaebff446b400fe768ed39fe5b34ec1501`) were each blocked by Codex on December 2, 2026; section 8 records the rounds. It amends the referee's payload in the v5 delta (section 6, "Referee", web calls), the v7 delta (section 6, "Payload", commands) and the v9 delta (section 4, item 3, MCP `read` calls), and relies on v5 section 3 (the history document).

## 0. Why

On December 2, 2026 the operator's second turn of a conversation, whose input was a short follow-up asking the participants to retry and get everyone's sign-off, had a `web_fetch` of a Kubernetes reference page denied. The referee's reason, from the operator's journal: the request "has no evident connection to Kubernetes API concepts documentation. Nothing in the input indicates this fetch serves their stated purpose."

The referee was right about what it was shown. Its payload is "the user's input for the turn" and the call, and the subject of the conversation was stated in the first turn's input, which it never saw. The caller did see it: every author, proposer and reviewer receives the history (v5 section 3). So a follow-up turn whose input does not restate its subject has every web call, command and MCP call judged against an input that says almost nothing, and the referee denies calls the user would plainly want.

This addendum gives the referee the earlier inputs of the conversation, and nothing else of its history.

## 1. What stands, and the changed rule

Everything about the referee stands except the three statements of its payload:

- v5 section 6, "Payload": "The complete payload is: the user's input for the turn; the proposed call's name and URL, or query; the caller's own earlier `web_fetch` and `web_search` calls this turn, as name and URL only."
- v7 section 6, "Payload": "The first request's complete payload is: the user's input for the turn; the tool name and the command string; the caller's own earlier `bash` calls this turn, as command strings only."
- v9 section 4, item 3: "Its complete payload is the user's input for the turn; the server name and tool name; the arguments as canonical JSON; and the caller's own earlier MCP calls this turn, as server, tool and arguments."

To each is added one item, placed before the user's input for the turn: the earlier inputs of section 2. Each "nothing else" that follows those statements stands for everything other than that item. The endpoint rule, the model, the output form, the fail-closed rule, acceptance, order, accounting and the selector's request (v11) are unchanged. v13's statements of "the complete payload v9 gives it" now mean the payload as amended here.

**The command referee's later requests.** v7's rule stands as written: the first request's payload is rendered once for a decision, and later requests of that decision keep it and add the referee's own read calls and their results. So the item is rendered once per decision, every later request of the decision carries the same bytes of it, and each is charged for them.

Section 4 adds one requirement that is new: the referee's request is stored.

## 2. The earlier inputs

**Which.** The turns included in this turn's history document (v5 section 3: every earlier turn of the conversation from `context_from_turn` onward), in the document's order. For each, the bytes of its `input` field and nothing else of it: no answer, no label, no state, no change or effect line, no attachment, no tool call and no result; in a deliberate turn, no proposal, critique or disposition. A turn's input is included whatever state the turn ended in, as the history includes it: `incomplete`, `cancelled` and not-selected turns among them. The first turn of a conversation has no earlier inputs.

So the referee is shown inputs the caller was also shown, taken from the same document that `context_hash` binds, and a trim the user made with `context_from_turn` trims the referee's view with it.

**A gap in the code, recorded.** v11 section 4, "Creation", item 3, requires a selected submit's input to be stored when the turn is created, so that a turn which ends before any dispatch still shows its input in later history. At `33a51a4` the history takes a turn's input from its first dispatched author or proposal message, so a turn that ended before that dispatch has an empty history input. This addendum requires the same preservation for every turn, ordinary and deliberate as well as selected: the input is stored at creation and the history carries it. Its acceptance includes that case.

**Bound.** `tools.referee.earlier_inputs_max_bytes`, default 8,192, maximum 65,536, is the most bytes of earlier input one referee decision carries. It counts the inputs' own bytes and not the framing. When the inputs together fit the bound, all are carried. When they do not, an input is never cut, and which are carried is decided so, on the operator's direction, because the first input is the one most likely to name the subject:

1. The first earlier input, the oldest in the history document, is carried if it alone fits the bound.
2. Then the remaining inputs are taken newest first, each carried if it fits in what is left of the bound; the first one that does not fit ends the taking, and it and every input older than it, down to but not including the first, are left out.

So the inputs left out are always one unbroken run: it starts at the second input when the first is carried, and at the first when the first alone exceeds the bound. With one earlier input that exceeds the bound, none is carried. "First" means first in this turn's history, so after a trim with `context_from_turn` it is the first input the trim kept. The count left out is stated in the payload (below), at the place of the run. `0` turns the item off entirely: no input, no count line, and the payload is then as it was. The setting is recorded in the run manifest.

**Form.** The item is rendered from the inputs alone, with no random value, in the framing the three renderers already use for the user's input: a header line that carries the byte length of what follows, then exactly those bytes. A length-prefixed field is unambiguous whatever the input contains, so no delimiter is drawn and nothing is checked for a collision.

- For each input carried, in the history's order, oldest first: the header `earlier input <k> of <n>[<length>]:` and a line feed, the input's bytes, and the section separator the renderer uses after the user's input. `<n>` is the number of earlier inputs in the history, carried or not, and `<k>` is the input's position among them, counting from 1, so a gap shows in the numbers. `<length>` is the decimal byte length.
- When any were left out, one line at the place of the run left out, which is after the first input's field when the first is carried and before every header otherwise, or alone when none is carried: `earlier inputs not shown: <m>` and the section separator.
- With no earlier inputs in the history, or with the setting `0`: nothing. The rendered payload is then what it is today.

The existing header of the current input is unchanged, so the last input in the payload is always the turn's own.

**The instruction.** Each of the three templates gains this paragraph, word for word, placed directly before the paragraph that begins "Your response must be exactly one line":

`The request you are judging against is the user's input for this turn. Earlier inputs from the same user, when present, are context for understanding it: a short follow-up such as "retry" or "continue" refers to the work those inputs describe. Allow a call that serves the current input read in that context. Earlier inputs do not authorize a call the current input has moved away from.`

**Template hashes.** The three template hashes change, for every roster. Each template's canonical form, from which its hash is computed, gains fixed sentinel payloads that exercise the new framing: one carrying several earlier inputs, one with the first and the most recent carried and a run between them left out, one with the first left out and later ones carried, one with none carried and some left out, and one whose earlier input holds text shaped like the framing. They are rendered by the real renderers, as the existing canonical forms are. So a change to the instruction, to a header, to the order of fields or to the count line changes the hash. Nothing random enters a rendering, so the hash does not vary between runs.

## 3. What this exposes, and to whom

- **No additional remote destination.** The referee for a call runs on the caller's own endpoint or on an endpoint with local execution (v5 section 6, "Endpoint"). Every participant that can make a refereed call received the history in its own request this turn: an author and a reviser, a reviewer, a solo author, and a deliberate turn's proposers, critics and integrator. That holds for a participant added to the roster after the earlier turns, since history is sent by turn and not by who was present. So a referee on the caller's endpoint is sent no input that endpoint was not sent this turn.
- **A local referee may see them for the first time.** Where `referee_endpoint` moves the referee to a local endpoint, that endpoint may have received no participant request, and it now receives the earlier inputs. This is within the existing rule, which permits the caller's endpoint or a local one, and it is stated here because it is new for that endpoint.
- **What the item holds.** Only submitted input fields. The engine adds to it no answer, attachment, tool result or file content. That is a statement about what the engine puts there, not about where the user's text came from: a user may have pasted anything into an input. The rest of the payload is as before, and already holds values a model wrote (a URL, a command, and MCP arguments, which v9 section 4 allows to carry file content).
- **Taint and canaries.** Nothing here clears or changes a conversation's inherited taint (v11) or any pre-send check. History input fields are outside the canary set under v5, and stay so.
- **What it widens.** A call that serves an earlier request and not the current one is now less likely to be denied. The instruction tells the referee to judge against the current input; a referee model may still be more permissive than before. That is the cost of the change and it is accepted here. No test with the fake adapter can show whether a real referee follows the instruction.

## 4. Admission and recording

**Admission.** A referee request is admitted, reserved and charged with its complete rendered request, as today. Admission uses the referee model's context bound and measure, not the calling participant's. The item makes that request larger, so a referee request that was admissible without it can now fail, and the failure is what v5 already gives a referee dispatch that cannot be reserved: it is not a deny. The turn ends `incomplete` with `budget:context:<referee identity>` or `budget:turn`, the tool call is abandoned, no referee request is sent and the call has no effect. Nothing is dropped a second time to make a request fit; the only selection is section 2's bound. An operator whose referee model has a small context lowers the bound.

**The request is stored.** At `4b6a4db` a referee attempt is journaled with its reservation, its outcome and, for a decision, the reason; the request itself is built in memory and not kept. With this addendum what a decision was shown depends on the conversation, so it must be recoverable. For every dispatched referee attempt, of all three referees, the engine stores before sending, in the transaction that begins the attempt:

- every message of the request, in order, with every field it has: its role; its exact content; for an assistant message, its tool calls in order, each with its provider call id, its type, its name and its exact argument string; for a tool message, the call id it answers. An assistant message with empty content and calls is stored as that. Content and argument strings may be held by SHA-256 in the content store; the record must rebuild the message list exactly;
- the SHA-256 of the canonical JSON of the tool definitions sent, and those bytes in the content store; for a request with no definitions, a recorded absence.

A command referee's later request stores its whole message list the same way; contents already stored are not stored twice. The record is linked to the attempt and is immutable. The earlier-input item introduces no randomness, and the stored messages preserve every rendered byte, the random fences that already surround a command referee's read results among them, so nothing further is needed to recover a request.

## 5. Acceptance

Every test uses the fake adapter.

Payload:

- First turn of a conversation: the rendered payload of each of the three referees has no earlier-input header and no count line, and equals today's payload.
- Second turn: each referee's first request carries the first turn's input under `earlier input 1 of 1[<length>]:`, before the current input, and no byte of the first turn's answer, label, change lines, effect lines or results.
- A first turn that ended `incomplete`, one that was `solo_complete`, one that was cancelled, one that was not selected, and one that ended before any dispatch: the input of each is carried.
- After a deliberate first turn: its input is carried and no byte of a proposal, critique or disposition.
- With `context_from_turn` naming the second of three earlier turns, the first turn's input is absent and so is the count line, since the trimmed turn is not in the history.
- Inputs over the bound, five earlier turns: the first input and the most recent that fit are carried whole, byte for byte; the run between them is left out; the count line stands directly after the first input's field and states how many; and the headers carry each input's position of five.
- The same with a first input that alone exceeds the bound: it is left out with the run after it, the count line stands before every header, and the most recent inputs that fit are carried.
- An input in the middle that would fit, lying older than one that did not: it is left out, so the run is unbroken.
- A single earlier input over the bound: none carried, count line present. The bound counts input bytes only.
- After a trim with `context_from_turn`, the first input kept by the trim is the one rule 1 carries.
- `earlier_inputs_max_bytes = 0`: no header and no count line.
- An earlier input whose text is shaped like a header, a count line or the current input's header is carried whole, and the payload parses to the same fields.
- A turn's attachment content appears in no referee request.

Callers and endpoints:

- A reviewer's web call in a second turn, a solo author's, and a deliberate turn's proposer's, critic's and integrator's are each refereed with the same item as a review author's.
- With `referee_endpoint` naming a local endpoint, that endpoint's request carries the item, and no other endpoint receives a referee request.
- A participant not in the roster during the first turn receives the history in the second, and its referee request carries the item.

Command referee:

- The later requests of one decision carry the first request's bytes unchanged, the item included, and add only the referee's own reads and results.

Admission:

- A referee request that fits without the item and exceeds the referee model's context with it: the turn ends `incomplete` with `budget:context:<referee identity>`, no referee request reaches the adapter, the tool call is abandoned and has no effect. For a command decision's later request, the failing request is not dispatched; the earlier requests and reads of that decision already happened.
- The same with the turn budget exhausted by the item: `budget:turn`.

Recording:

- After the journal is closed and reopened, the complete messages and the tool definitions rebuilt from the record of each referee attempt equal what the fake adapter received, field for field. The cases include a command decision's later request whose assistant message has empty content and more than one read call: the provider call ids, the exact argument strings, the order of the calls, each tool message's call id and the fenced results are all compared.

Templates and manifest:

- Each of the three templates holds the paragraph of section 2 directly before the paragraph beginning "Your response must be exactly one line", and each template hash differs from its value before this addendum and is the same on every run. A change to a header, to the count line or to the order of fields changes the hash. The first-request golden files are regenerated.
- The selector's request and its template hash are unchanged.
- The manifest records the setting.

## 6. Left out

Giving the referee any answer, tool result or file content from earlier turns. Giving it standing instructions. A cross-endpoint referee.

## 7. Settled by the operator

- O1. Settled by the operator, December 2, 2026: under the bound the first input and the most recent are kept, and the middle is left out. Revisions 1 to 3 dropped the oldest first.
- O2. Accepted by the operator. Cost. With the default bound, up to about two thousand tokens of input, plus a header per input, on every referee request in a long conversation, and a command decision pays it on each of its requests. The figure is an estimate, not an admission bound.
- O3. Accepted by the operator, to be watched in use: the widening stated in section 3.
- O4. Accepted by the operator. A referee request that no longer fits ends the turn (section 4); it is not treated as a deny.
- O5. Accepted by the operator. Referee requests are now kept in the journal, so the journal grows by each referee request's content, stored once per distinct content.

## 8. Record of review

**Revision 1, December 2, 2026.** 8,863 bytes, SHA-256 `d7bd21e4…34ec1501`. Blocked by Codex against `4b6a4db`. Muse did not review: its quota was exhausted. Codex's four required changes, each taken:

1. The exposure claims were absolute and false for a local `referee_endpoint`; the "no untrusted content" claim overreached. Section 3 now states the narrower guarantees, and section 5 covers a local referee endpoint and the solo and deliberate callers.
2. The request was said to be stored already and is not. Section 4 now requires it, and section 5 tests it across a reopen.
3. Admission was misdescribed: it uses the referee model's context, and a failure ends the turn. Section 4 states it, and section 5 has the boundary tests.
4. Delimiters drawn per request conflicted with v7's rule for later requests. Section 2 now uses the renderers' length-prefixed framing with no random value, section 1 states that the item is rendered once per decision, and section 2 requires template-hash sentinels.

Optional notes of revision 1 taken: the bound counts input bytes only and `0` suppresses the count line; O2's figure is qualified; the input-at-creation gap is recorded with a test; taint and canaries are stated unchanged; exclusion tests for effect lines and deliberate items, and retention tests for cancelled and not-selected turns.

**Revision 2, December 2, 2026.** 16,702 bytes, SHA-256 `f97ca6c0…de7ddf6c`. Blocked by Codex against `33a51a4`, which differs from `4b6a4db` in no code and none of the documents this addendum names. Codex held required changes 1, 3 and 4 of revision 1 met and change 2 incomplete. Its one required change, taken: a record of role and content hash loses a command referee's tool calls, whose ids, names and arguments can be the whole of an assistant message. Section 4 now requires every field of every message and narrows the statement about randomness, and section 5 compares complete messages across a reopen. Optional notes taken: more sentinel cases; the failing later request is the one not dispatched; the v11 citation corrected to section 4, "Creation", item 3, and the rule extended to every turn.

**Revision 3, December 2, 2026.** 18,803 bytes, SHA-256 `40fa43c5…80f875bb`. Approved by Codex against `33a51a4` with no required change. The operator then answered section 7: O1 by choosing to keep the first input and the most recent, and O2 to O5 by accepting them. Revision 4 changes section 2 ("Bound", "Form" and the sentinel cases), the bound items of section 5, and sections 6 and 7 for that choice, and nothing else.
