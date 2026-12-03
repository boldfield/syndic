# v18 delta: a tool loop that knows its room

Revision 11, DRAFT, dated December 2, 2026. Author: Fable. Not approved, not hash-bound. Revisions 1 to 4 were each blocked by Codex on December 2, 2026. Revision 5 (38,767 bytes, SHA-256 `fd6dccedfe987b001edfa3e5f4aa4ce079badbd47bca03868528373abbbca6fd`) was approved by Codex that day and then changed at the operator's direction, in the rule for `bash` alone; revision 6 (42,149 bytes, SHA-256 `822eda7d01f7607b2e3752c0740aa3b1f80ec8b2591aefc64a4924a755bbe85e`), which made that change, was blocked by Codex, and revision 7 (45,076 bytes, SHA-256 `5a267f63502656948de213c808660ec31c1ff6346c39c2a0592b717cc1f5eee9`) was approved by Codex. The operator then put revision 7 to a review run through syndic itself, which asked for changes; revision 8 (55,745 bytes, SHA-256 `ee03f4c99a1d07add85d60456abd5d53adfa03c5a5cd4e4576baa591e4b3e677`) answered that review and was blocked by Codex on three points, which revision 9 (59,573 bytes, SHA-256 `e94ca63d217ae514bd3320e2d918c1c5fa14a4857b9c6560e7fbf7db5f183b2c`) took and Codex approved. The operator put revision 9 to syndic again; revision 10 (64,578 bytes, SHA-256 `8ac10510f211d5fe4f462e18d21ff22d0c69a05dc7e5a5f7197db0fa12926190`) answered that second review and was blocked by Codex on one acceptance line, which this revision corrects. A revision cannot state its own hash, so each is recorded in the one after it and in the review that binds it. Section 12 records the rounds, with each revision's size and hash. Muse did not review: its quota was exhausted. It amends v5 (section 6, "Author tool loop" and "Reviewer tool loop"), v5 addendum 1 (sections 2 and 3, the account), v7 (section 2, the `bash` tool's arguments, its output bound and when it runs), v8 (section 3, "Loops and counters") and v9 (section 4, "Result"), and relies on v4 section 4a (admission). It is the first of the changes proposed in the operator's note `context-management-approach-rnd.md`, revision 2 (its Phase 1a); the note's other phases are not in this delta. Code was read at `01279d9`.

## 0. Why

On December 2, 2026 a turn ended `incomplete` with `budget:context:argon`: "the request to argon did not fit its context: 970604 of 943718 tokens". The conversation had three prompts. By the author's reading of the operator's journal the request was filled by that turn's tool results; the figure is consistent with about twenty results of 65,536 bytes at about 0.74 admission tokens per byte.

A tool loop today counts calls and nothing else. `tools.max_calls_per_turn` times `tools.max_result_bytes` can exceed any participant's bound (the engine warns of this at start, and refuses nothing), and when it does, the turn dies at the dispatch-time check of v4 section 4a after paying for every step. The model was never told it was running out of room.

Before it runs a call, the engine knows the requests the result will be added to and can tell how much more they can hold. This delta makes it act on that: a result that would not fit is not delivered, the model is told how much allowance is left, and when none is left the loop ends the way it ends at the call bound.

Nothing already in a request is removed, shortened or summarized, so v4 section 4a's "Nothing is ever truncated or summarized to fit" is not touched. A call that is refused has a result: the refusal is the call's one recorded result, and it is what the caller and, for an author's call, the reviewers are shown, verbatim.

## 1. What stands, and the changed rules

Everything of v4 to v17 stands except what is named here. In particular: admission and its arithmetic, per-message ceilings and overflow handling included; the dispatch-time check and its `budget:context` refusal, which remains the last word; the call bounds, their counters and their scopes; `tools.max_result_bytes`; what reviewers are shown of a call and its result; what an approval binds to; the start-time warning about the worst-case tool load; every cancellation and epoch check a tool makes after a wait.

The changed rules:

- C1. v5 section 6, "Author tool loop": "Bounds: `tools.max_calls_per_turn` (default 20), the turn deadline, the turn budget." The allowance of section 2 is a fourth bound. "A result larger than `tools.max_result_bytes` (default 65536) is not truncated: the model receives an error stating the size": a call's result is held to the lesser of `tools.max_result_bytes` and the allowance (section 3).
- C2. v5 section 6, "Reviewer tool loop", and v8 section 3, "Loops and counters": the same, for every loop they define.
- C3. v7 section 2: `bash{command, timeout_s?}` gains an optional argument, `max_output_bytes`, the caller's own bound on the output kept; the call's record gains the effective value; and a `bash` call is not run when the allowance is below the whole rendering bound of the output it asks for (section 3). The result as it is rendered to the model gains no member, so v7's 1,024-byte bound on what the rendering adds is untouched. The tool's definition changes, and with it the hash of the built-in definitions and the manifest hash of every run, whether or not a preset grants `exec`; the referee's template and its hash do not change. Where v5 addendum 1 section 6 concludes that the manifest is unchanged, that conclusion was about the addendum and does not carry over to this delta.
- C4. v9 section 4, "Result": "bounded by `tools.max_result_bytes` under v5's rule". The limit is section 3's.
- C5. v5 section 6: "When the author reaches the call bound, its next attempt is sent without tool definitions". The same happens when the allowance runs out (section 4).
- C6. v5 addendum 1, sections 2 and 3: the account gains one figure and its block one line; the reviewer's paragraph gains one clause (section 5).

The command referee's own read loop (v7) is not changed by this delta and is not under its rules.

## 2. The allowance

**Carriers.** A tool result is added to more than one request. The carriers of a result are these requests of the current round, and no others:

1. the caller's next request in its loop;
2. where the caller's answer can be repaired, that repair: v5's repair of a review or re-review, which keeps that reviewer's own tool exchange, and v8's repair of an integration or a revision, which keeps the integrator's messages. A proposal and a critique have no repair (v8 section 2) and so no such carrier;
3. for a result of the author, or of the integrator in integration or a revision: each required reviewer's request about the candidate this loop will produce, and that request's repair. That is v5's review in the first round and its re-review in a later one, and v8's final review and re-review.

A result of a reviewer has carriers 1 and 2 only; a result of a proposer or a critic has carrier 1 only. Requests of a later round are not carriers: a reviewer's cited results reach the author's revision, and an earlier round's material reaches later reviews, and those are checked when their own round comes. A terminal delivery carries reviewer outputs and blocks and no tool result, and is not a carrier. A referee's request is not a carrier.

**Rendering a carrier.** Each carrier is rendered whole, by the builder that will build it, and tested by v4 section 4a's admission test as any request is: usable bound, the request's admission with its definitions, its output bound. Nothing is estimated from a count of spare tokens.

That defines the figures; it does not prescribe how they are computed. Admission is arithmetic in a request's bytes, so the engine may compute an allowance from exact byte counts without building a request for each candidate length, provided the figure is the one that rendering and testing would give. A delimiter is 32 characters whichever one is drawn, and a redraw after a collision has the same length, so no figure depends on the delimiter.

- The caller's next request is the request the step answered, the assistant message with the step's text and every call as serialized, and one tool message per call with its provider call id and the engine's framing, followed by whatever instruction that role's continuation adds (a reviewer's attempt-id note among them), the allowance message of section 5, and the statement of section 4 counted as present. The tool messages themselves are framed exactly as today.
- A repair is the request it repairs with a stand-in for the output to be repaired, the repair instruction, and the repair's output bound.
- A reviewer's request that does not exist yet is rendered speculatively, without freezing a candidate: the history, the input and the attachments as they are; a stand-in candidate of `ceil(effective output bound in tokens × effective bytes per token)` bytes, with the probe's clamp and the role's own bound, which in deliberate mode is the integrator's for answer and disposition together; the author's evidence as recorded so far, every call with its arguments and result as `AuthorEvidence` frames them; a packet of diffs built from the current staging; the staged effects with their pinned definitions and arguments; v5 addendum 1's account and its paragraphs; in a re-review, the reviewer's open blocks; in a deliberate review, the proposals, the critiques and a stand-in disposition; the reviewer's definitions and output bound.

A stand-in is the projection's estimate of a length, not a maximum: an actual candidate can be longer.

**The step's skeleton.** When a step is accepted, the engine decides, before running anything, every call's response that needs no execution: a call that is malformed, names a tool not offered, or fails the validation the engine itself makes of a call's arguments before it invokes any tool (v13's validation of the `mcp_call` envelope included) has its error text already. Such a text is delivered as it is today when it is at most 256 bytes. It can be longer only by echoing a name or arguments the model sent, and then it is replaced by a fixed text under the same code: `the call was refused; the detail is <k> bytes and is not shown`. Which refusal a call gets is decided first and is not changed by this; only the wording is. So every response that is not a tool's own result is at most 256 bytes. The checks a tool makes of its own are not among these: an MCP call's resolution, and the canonicalization, size and pinned-schema checks of its inner arguments, are made where v9 and v13 put them, inside the call, after the call bound. Every other call is *to run*, and is priced at a reservation of 256 bytes of result content: the bound on every fixed text of section 3, which carry numbers and no input, and above `call_limit`'s text. A fixed text is the engine's and is not held to `tools.max_result_bytes`, as `call_limit`'s is not today; so the reservation is 256 bytes however small that setting is. The engine must always be able to say `call_limit` or `context_limit`, or it could not end a loop in an orderly way, and a roster whose result limit is below such a text's length is valid today. A reservation is a bound, and the text that fills it is usually shorter, so a skeleton can fail by a few hundred bytes for each call where the texts actually sent would have fitted. That is accepted: the margin is small beside any request, and one rule for the skeleton is worth more than a second pricing pass at the boundary. The skeleton is every carrier rendered with all of those responses in place, each reviewer reserve (below) applied.

If the skeleton of the caller's own next request fails admission, no call of the step is run and the turn ends as a dispatch that does not fit ends today, `budget:context` naming the caller: that request is the one the engine would have to send next, and it cannot be sent. An answer that cannot fit is not promised.

If the caller's next request passes and another carrier's skeleton fails (the caller's repair, a reviewer's speculative request, or that request's repair), the turn does not end. No call of the step is run. Each call to run is answered with section 3's first fixed text, without being entered and without counting against the call bound; the residual is 0 and the caller is limited (section 4), so its next request, which has just been shown to fit, is sent without definitions and with the statement, and the caller answers from what it has. The carrier that failed is a projection: a stand-in the length of a whole output bound, a reserve for lookups that may not be made, a repair that may never be sent. Submission already prices each reviewer's request with such a stand-in, so what fails here that passed at submission is the turn's own accumulated results, the step's text and arguments, and the reserve. The request that carrier stands for is tested when it is actually dispatched, as every request is, and may then pass or be refused. This is the outcome "When the reservations stop fitting" gives the later calls of a step, applied from the step's start.

**The allowance for a call.** For a call to run, taken in step order: the largest number of bytes `L` of result content, at most `tools.max_result_bytes`, for which every carrier still passes admission when that call's slot holds `L` bytes or the 256 of its reservation, whichever is more, the results already delivered being in place as delivered and the calls after it still at their reservations. A carrier's reviewer reserve (below) is taken off its figure. The allowance is the limit for what the tool itself returns; the reservation is what a fixed text may occupy in its place; they are two figures. So with `tools.max_result_bytes = 100` the allowance is at most 100, an ordinary result over 100 bytes is never delivered, and the slot is still priced at 256 because a fixed text may fill it.

**When the reservations stop fitting.** A call can enlarge a carrier by more than its result: a staged write adds a diff to each reviewer's speculative request. Before each call after the first, the carriers are rendered as they then are, with the remaining calls at their reservations. If one fails admission, no further call of the step is run. Each remaining call is answered with section 3's first fixed text, without being entered and without counting against the call bound. Those answers are the ones the step's skeleton was shown to hold before the growth, which is the projection section 6's guarantee rests on; that a carrier no longer fits with them is the growth section 6 excludes. The residual is then 0 and the caller is limited (section 4).

**The residual.** After a step's last result there is no call to price, and two things still need a figure: whether to go on offering tools (section 4) and what to tell the model (section 5). The residual is that figure. Every carrier is rendered with all of the step's results in place as delivered, and then with one hypothetical further exchange: an assistant message with no text and one call whose name is 64 letters `x`, whose provider call id is 64 letters `x` and whose arguments are `{}`, its tool message with the engine's framing, and the allowance message; in a reviewer's speculative request, the same call and result as the evidence frames them. The caller's definitions are present and each reviewer reserve is applied. The residual is the largest number of bytes of content that hypothetical result could have with every carrier passing admission, its slot priced as a call's is, and 0 when no carrier admits even the reservation. It is not held to `tools.max_result_bytes`: it is the room left for further results in all, which is what the model needs in order to plan, and a figure capped at one result's limit would read as scarcity when there is room for dozens. Any one result is still held to its own allowance. It is advisory: a real next step has its own text, calls and arguments, and goes through the skeleton and the allowance like any step.

**The reviewer reserve.** In the speculative request of a required reviewer that has tools in that review, and in that request's repair, one reserve of `tools.reviewer_reserve_bytes` of result content is treated as already present. Each such reviewer's reserve is in its own two carriers and in no other reviewer's. It keeps content bytes free for the reviewer; it does not promise a lookup, which also needs room for the reviewer's own call, its framing and its continuation. In the reviewer's own loop nothing is reserved: the bytes are the reviewer's to spend.

## 3. A call, under the allowance

The limit in force for a call to run is its allowance. It is fixed when the call's turn comes, passed with the call through its execution and its completion, and belongs to that call alone; no setting the tools share is changed. Every check a tool makes after a wait (a referee's decision, a network round trip) stands.

**Which refusal a call gets.** The checks made today keep their order and come first: a malformed call, a tool not offered and arguments the engine's own validation refuses, decided in the skeleton; then, when the call's turn comes, the call bound, whose `call_limit` is given whatever the allowance is. Rule 1 comes next, and then the tool's own checks. For `bash`, v7's command-length check and its bound on `bash` calls come before rule 2's test, so `exec_call_limit` is given in preference to rule 2's `context_limit`. A call refused by rule 1, by rule 2, or because the step's reservations or skeleton did not fit counts against neither the call bound nor v7's bound on `bash` calls; and where the call bound is already spent, a call of such a step is given `call_limit` as it would be without this delta.

For an MCP call, direct or resolved through `mcp_call`, the counting of v9 and v13 is kept. With calls remaining and an allowance at or above the floor, the call is entered and takes one call from the call bound; a refusal of its inner arguments then takes no MCP call and is `entered` true, and with the inner arguments good and the MCP bound spent the refusal is `mcp_call_limit`, as today. Below the floor, rule 1 refuses it before any of those checks: neither count moves and `entered` is false. With the call bound spent, `call_limit` is given before the inner arguments are looked at.

**Every outcome fits its slot.** Whatever a call returns, of any status and from any tool, is compared with the limit in force before the call's one result is recorded. An outcome within it is recorded and delivered as the tool made it. One over it is replaced by a fixed text of at most 256 bytes, which is delivered whatever the limit in force is and is not itself compared with it: `context_limit` (rule 4's wording) where the allowance set the limit; and where `tools.max_result_bytes` set it, the tool's own error as today when that error fits the limit, and otherwise `too_large`: `the result is over the result limit of <n> bytes`. So no error text that echoes a path, an argument or a referee's reason can be larger than the slot it was admitted to. The replacement is the call's canonical result: it is what is recorded, hashed, delivered and shown to reviewers. Records a tool makes for other purposes are unchanged by it: a file read's observation is taken before its size is known and stays in the snapshot though the result was refused.

1. **No allowance.** Below the floor in force (section 8), the call is not run. Its result is a tool error, code `context_limit`: `no allowance remains for a tool result; answer from what you have`. It does not count against the call bound.
2. **`bash`.** A command's output has no bound of its own, and nothing about a command shows beforehand how much it will write: `tail -n 5` of a file and `cat` of it look alike. What is bounded is what the engine keeps, and the caller may now set that bound itself.

   - **The argument.** `bash` gains `max_output_bytes`: in the definition, an optional property of type integer with minimum 1, whose description says that it bounds the output kept, that omitting it gives the configured bound, and that a larger value is lowered to the configured bound. The bound in effect for a call is the lesser of the argument and the roster's `tools.exec.max_output_bytes`; without the argument it is the roster's. A call asking for more than the roster's runs with the roster's, as v7 has it for `timeout_s`. The effective value is recorded in the journal with the command as `max_output_bytes_effective` (section 7). It is not added to the result rendered to the model, which is exactly v7's: the caller knows what it asked for, and `truncated`, `output_bytes_kept` and `output_bytes_total` say what was kept. The definition's canonical bytes and the pins on them are changed on purpose. v7's rules for output apply at the bound in effect exactly as they do today at the roster's: the longest prefix whose rendering is within it is kept, the rest is counted and discarded, and the result says `truncated` with the kept and total counts. The tool's definition says what the argument is for. The command referee's payload is unchanged: it is given the command and not this argument.
   - **The test.** The call is run only when the allowance is at least the bound in effect plus the 1,024 bytes of v7's rendering. Below that it is not run, and its result is `context_limit`: `the command's output may be <m> bytes and the allowance is <n>; the command was not run; ask for less with max_output_bytes`. v7's 1,024 already holds the outer framing the allowance has also set aside, so this threshold is conservative by that much, on purpose.
   - **What does not change.** A command is never run and its output then withheld: a command that ran has a limit in force of at least its whole rendering bound, so its rendered output always fits. And the engine never lowers the bound in effect because of how full a request is: the bound in effect is the roster's or the one the call asked for, and how much of an output is kept depends on nothing else. A caller that knows its allowance, which section 5 tells it after every step, can ask for an output that fits.
   - A `bash` call that is refused without running, by its referee for instance, returns an error like any other, and one whose text is over the limit in force is replaced as above.
3. **Staging.** A call that stages a write, an edit, an unstage or an MCP effect cannot have its acknowledgement withheld after it has changed the staging. Such a tool therefore settles its outcome first: it makes every check it makes today and determines the acknowledgement it will return, as it will be rendered, before it changes anything. If that acknowledgement is within the limit in force, the change is made and the acknowledgement delivered, exactly as determined. If it is not, nothing is staged and the result is `context_limit`: `the acknowledgement is <k> bytes and the allowance is <n>; nothing was staged`. An error outcome has changed nothing and falls under the rule above. No bound on an acknowledgement's length is assumed. What the staged change adds to a reviewer's request (a diff; an effect's pinned definition and arguments) is not tested before the call: section 6.
4. **Every other tool** (file reads, listings and searches; web fetch and search; MCP `read` calls) runs with the limit in force as its result limit. The limit covers whatever the call returns, error results included:
   - A result within the limit is delivered as today.
   - A result over the limit, where the limit in force is `tools.max_result_bytes`, is the tool's own error as today, subject to the rule above when that error is itself over the limit.
   - A result over the limit, where the allowance set the limit, is `context_limit`: `the result is <size> and the allowance is <n> bytes`, with `<size>` as the tool can state it: `<k> bytes` for a file or a listing, which are measured; `at least <k> bytes` for a search, which stops accumulating at its limit; `more than <n> bytes` for a web fetch or search, which read no further than one byte past the limit; and for an MCP result as v9's size check has it. A file may then be read by range.
   - The replacement is made before the tool records the call's one result, so the result's record holds exactly what was delivered. Nothing more of an over-limit body is kept as a result than is kept today.

A call that runs counts against the call bound as today, whatever it returns. Every fixed text of this section is fixed apart from its numbers and is at most 256 bytes.

## 4. When the allowance runs out

After a step, if the residual (section 2) is below the floor in force, the caller's next request is sent without tool definitions and with a statement, and the caller is *limited*, exactly as at the call bound:

- author and integrator: `No further tool calls are available in this turn: no allowance remains for another result. Answer from what you have.`
- reviewer: `No further lookups are available for this review: no allowance remains for another result. Give your verdict from what you have.`
- proposer and critic: `No further lookups are available in this phase: no allowance remains for another result. Answer from what you have.`

The residual is over every carrier, not the caller's own request alone: an author whose reviewers have no room left is limited though its own request has room. Otherwise it could go on asking for calls that are each refused without counting.

A limited caller that returns tool calls ends as that role ends today when it does so at its call bound: the author or integrator ends the turn `incomplete` with `tool_limit`; a reviewer's attempt fails as a reviewer's does for calls while limited; a proposal or a critique fails under its phase's reason. Where the call bound is also spent, the call bound's statement is sent. The counters keep their scopes: per turn for the author, per round or phase for the others.

## 5. Telling the model, and the reviewers

**The allowance message.** After the tool messages of a step, the caller's next request carries the allowance as one line of the engine's own: `allowance: about <n> bytes of further tool results in total`. `n` is the residual after the step, rounded down to a multiple of 1,024. It can be many times `tools.max_result_bytes`; it is a total, of which any one result may take no more than its own limit, and it overstates what several further results could hold by the framing each of them adds. Where the continuation already ends with a message of the engine's (a reviewer's attempt-id note), the line is appended to it on a line of its own; otherwise it is a `user` message by itself, placed where section 4's statement is placed. When section 4's statement is sent, the line is not: the statement says it. So the line is never sent with a residual below the floor, and has no wording for that case.

With a figure of nineteen digits the line is 75 bytes and its newline one more. It is priced at 96 bytes, and as a message of its own where it is one, in every rendering of the caller's next request, real or hypothetical, so no figure depends on its own length.

A line stays where it was sent. A loop's requests are built by appending to the one before, and this delta does not make an exception: each later request of the loop carries every earlier line, each priced as above, in order, with the newest last. Rewriting or dropping an earlier message would make a request carry less than the one before it and would change a prefix a provider may have cached. An earlier line is a figure that was true when it was sent; the last one is the current one.

The line is in no tool message. A tool message's framing, and v7's 1,024-byte bound on a `bash` result's rendering with it, are what they are today.

The figure is the allowance across the carriers; it is not what remains of the caller's own context, and the line does not say that it is.

The line is in the caller's requests only. What reviewers are shown of the author's calls and results is unchanged and has no such line.

**The account (v5 addendum 1).** Being limited by allowance is not a reason a tool is not offered: the lists are computed as if definitions were sent, as the addendum already does for the call bound. `calls` and `limit` keep their meaning; `limit` is `reached` only when the call count equals its bound. The completed account gains one figure, `allowance`: `exhausted` when, in the loop that produced the candidate, the author was limited under section 4, whichever statement it was then sent; `not-exhausted` otherwise. A call answered `context_limit` does not by itself make it `exhausted`: an author refused one oversized result still had its tools and may have read the same thing by range. That refusal is in the evidence, verbatim, where a reviewer can see what was refused and what the author did next. `exhausted` is kept for the one thing the evidence cannot show, that the tools were taken away. The block gains the line `allowance <exhausted|not-exhausted>` after `limit`. In the reviewer's paragraph, "neither the evidence nor `limit reached` shows that it tried and could not" becomes "neither the evidence, `limit reached` nor `allowance exhausted` shows that it tried and could not". The stand-in account of the projection carries the longer value.

## 6. What this does and does not guarantee

It guarantees one thing: what a tool returns is delivered to a call only when, with it in place, the caller's actual next request passes admission, and every other carrier passes too, rendered as section 2 says with what was known when the call's allowance was computed, before the call ran. A fixed text given in a result's place is delivered whenever the caller's own next request holds it, whatever the other carriers then hold.

What the call itself then adds to a carrier other than its result is outside that: a staging call's acknowledgement is delivered, truthfully, though the diff or the effect payload it has just added makes a reviewer's speculative request too large. The next computation renders the carriers with that growth in them. If one then fails, the step's remaining calls are answered and not run (section 2, "When the reservations stop fitting"), the residual is 0 and the caller is limited (section 4), and the reviewer's actual request is tested at dispatch, where it may pass or be refused.

That a speculative reviewer request passes is not proof that the reviewer's actual request will: the candidate may be longer than its stand-in. The known bytes, the step's assistant text and every call's arguments among them, are always in the figure; only what does not exist yet is stood in for.

It does not guarantee that a turn completes, that every request fits, or that the turn's budget suffices: each continuation and each referee request is charged as today. The dispatch-time check of v4 section 4a stands behind it unchanged. A request can still be refused with `budget:context` because of:

- the history, the attachments, or a model's own long messages between steps;
- a candidate, a disposition or a reviewer's output longer than its stand-in;
- what a staging call adds to a reviewer's request: a diff, or an effect's pinned definition and arguments;
- reviewer outputs and open blocks of later rounds, and anything a later round carries from an earlier one;
- a step whose skeleton alone does not fit the caller's own next request (section 2);
- a terminal delivery, which is recorded `not_sent:budget` as today;
- a referee's request or its own read loop.

## 7. The record

**Storage.** The members below are durable: they are in the journal, and a replay is built from them. The three of a tool result are columns of its row (`tool_results`); `max_output_bytes_effective` is a column of the command's row (`exec_calls`). Each column is added to its existing table, may be null and has no default. A row written before this delta is null in each, is never filled in afterwards from the roster or from anything else, and reads back with the member absent. Any constraint on a new column admits null, and admits for `limit_source` the two values this section names and no other. Both tables are append-only today, by triggers that refuse an update or a delete; adding a column does not remove them, and they refuse both after the migration as before. The migration is one new file in the journal's sequence, numbered when it is written.

A tool result's record gains three members, each absent on a row written before this delta:

- `entered`: boolean. True once the tool's effect has been invoked for the call, whatever happens after: a call that waits on a referee and is then abandoned, or fails a check inside the tool, or is refused by rule 3 before it stages, is `entered`. False for a call answered without invoking it: a check of v5's made before the effect, a call past the bound, a refusal by rule 1 or 2 (rule 2's although v7's two checks were made before it: nothing of the command began), a call answered because the step's skeleton or its reservations did not fit, and a call abandoned before its turn came, those skipped after the step ended among them. Neither an error status nor an abandoned one decides it. It says the execution path was entered; it does not say that anything was sent outside the engine, which the tool's own records (a referee decision, a fetch, a command) show as today.
- `result_limit`: integer, bytes. The limit in force. Present when `entered` is true, an abandoned call included, and on a refusal by rule 1 or 2, where it is the allowance that was refused. Absent otherwise.
- `limit_source`: `configured` when the limit in force equals `tools.max_result_bytes`, `allowance` when it is less. Present when `result_limit` is. The limit in force is never above `tools.max_result_bytes`, however small that is; a fixed text delivered in a result's place does not change either member.

A refused call keeps its accepted intent and has one error result, with the result's length and hash and its place in the evidence like any other result. The `tool_result` event carries the three members. They are additions: a client that does not know them ignores them, and the protocol version does not change. Replaying an older journal sends its events without them.

**`max_output_bytes_effective`.** A `bash` call's command record (v7's, the record that holds `timeout_s_effective`) gains `max_output_bytes_effective`: integer, bytes, the bound in effect for that command. It is written when the command's record is written, so a call refused before that (by rule 2, by a deterministic check) has no such record and no such member. It is in two places and no other: the command's row in the journal (`exec_calls`), and the `exec_call` event that announces that row. A reader gets it as it gets `timeout_s_effective`, from the row or the journal's query of a turn's commands. The reply to a `turn` request has no entry for a command today and gains none. It is in no request to any model and in no tool message. On a row written before this delta it is absent, and absent means not recorded: a reader does not substitute the roster's value, and replaying an older journal sends its `exec_call` events without the member. It is an addition: a client that does not know it ignores it, and the protocol version does not change. Nothing the TUI displays depends on it; a view that shows a command's record may show the member where it is present and shows nothing for it where it is not.

`context_limit` is a tool error code like `call_limit`, and the TUI shows it where it shows a failed call's code. No terminal reason is added: when a loop ends for want of allowance, the turn's reason is whatever it then comes to.

## 8. Settings

```toml
[tools]
result_floor_bytes     = 4096    # an integer from 512 up
reviewer_reserve_bytes = 65536   # an integer from 0 up
```

- `result_floor_bytes` is the least allowance worth offering a call. The floor in force is the lesser of the configured value and `tools.max_result_bytes`, so no roster valid today is refused for a small `max_result_bytes`, any value from 1 up included. A configured value below 512 is refused at load.
- `reviewer_reserve_bytes` defaults to 65,536 bytes, whatever `tools.max_result_bytes` is. A negative value is refused at load.
- Both are whole numbers, both are recorded in the manifest with the other tool settings, and every sum and product in this delta saturates and does not wrap.

## 9. Acceptance

Each line is tested through the engine with the fake adapter. A "fixture" is a turn whose history, attachments, candidate and budget are small enough that nothing but tool results can fill a request.

The allowance:

- For each carrier kind, with the allowance below `max_result_bytes`, it equals the largest result for which that carrier, rendered by its own builder, passes admission, and one byte more fails admission. Where `max_result_bytes` is the lesser, the allowance is that setting and a larger result fails the setting, not admission. Tested at exact decimal token boundaries of `tokens_per_byte_max`, with a per-message ceiling in play, with long arguments and long provider call ids, and with values near the integer limit. The comparison is with a request actually built and tested at `L` and at `L + 1`, however the engine computed `L`, and covers request overhead, the definitions, the assistant message's serialized calls, the tool messages' call ids and the allowance message.
- The same fixture run with two different delimiters gives the same allowance for every call and the same residual.
- The carriers of an author's call include each required reviewer's speculative review and its repair; in a second round, the re-review with that reviewer's open blocks; in deliberate mode, the final review with proposals, critiques and a stand-in disposition, and the integration repair.
- A proposer's and a critic's results have one carrier, their own next request: no repair is rendered for them, and the results appear in no other request. A reviewer's have two, its next request and its repair.
- The residual, with no call pending: it is computed from the hypothetical exchange of section 2, decides whether the next request has definitions, and is the figure in section 5's allowance message and in no tool message; a real next step is still priced by its own skeleton. With room for many results the residual is above `max_result_bytes`, and the next call's allowance is still that setting.
- The speculative reviewer request carries the current staging's diffs, the staged effects with their definitions and arguments, and the account; no candidate is frozen by building it.
- The reviewer reserve reduces an author's allowance when that reviewer has tools, by the configured bytes, once; it is not taken in the reviewer's own loop. With two required reviewers that have tools, each one's speculative request and its repair hold one reserve, that reviewer's, and not two; a reviewer without tools in that review has none.

The skeleton:

- A step of five calls, one malformed, one with invalid arguments and three to run: the first two have their errors before anything runs, the others are reserved, and replacing a reservation by a result does not count it twice.
- A step whose skeleton does not fit the caller's own next request: no call runs, and the turn ends `budget:context` naming the caller.
- A turn that passes the projection at submission, with a reviewer whose context is smaller than the author's. The author's results accumulate until a step's skeleton, with the stand-in candidate at the author's effective output bound and effective bytes per token (the integrator's in deliberate mode) and the reviewer's reserve, fails for that reviewer's speculative request while the author's own next request passes. No call of that step runs; each is answered `context_limit`, `entered` false, not counted against the call bound; the turn does not end; the author's next request has no definitions and carries section 4's statement. The author then answers with a candidate far shorter than the stand-in, the reviewer's actual request passes admission and is sent, and the turn completes. The fixture gives the author and the reviewer different output bounds, so a stand-in sized from the reviewer's is detected, and is built so that, without the turn's results and the reserve, that speculative request passes: the stand-in alone is not what fails.
- The same, in a fixture where the reviewer's actual request, which holds no reserve, fails admission with a candidate as long as the author's output bound: the author answers at that length and the reviewer's request is refused at dispatch with `budget:context` naming the reviewer, as today. That the speculative request failed with the reserve is not taken to show this; the fixture establishes it for the actual request.
- The same failure in the caller's repair alone, and in a reviewer's repair alone: the turn does not end and the caller is limited.
- A step of `write_file` then `read_file` whose skeleton fits, where the write replaces a large file with empty content and its diff overflows a reviewer's speculative request: the write stages and its acknowledgement is delivered; the read is not run and is answered with the fixed text, `entered` false, not counted against the call bound; the author's next request has no definitions and carries section 4's statement.

Calls:

- A file read within the allowance is delivered whole. One over an allowance-set limit is `context_limit` with its measured size; a range that fits then succeeds. The same read over `max_result_bytes` with a large allowance is the tool's own `too_large`, unchanged.
- A search over an allowance-set limit reports `at least`; a web fetch reports `more than`.
- A tool error whose text is over the limit in force is replaced, by `context_limit` where the allowance set the limit and by the fixed `too_large` where `max_result_bytes` did; one that fits is delivered as the tool wrote it. Tested with a `read_file` size error for a path longer than the limit, with `max_result_bytes` of 100, and with a `bash` call refused by its referee with a reason longer than the limit. Each has exactly one result record, holding the replacement.
- A file read refused for its size leaves its observation in the snapshot.
- `max_result_bytes` of 1, 100, 255 and 256, each with a large allowance: an ordinary result within the setting is delivered and one over it is not; an oversized error is replaced by the fixed text, which is delivered without being compared with the setting, and at a setting of 1 is longer than it; each slot is priced at 256 bytes; each call has exactly one result record; `result_limit` equals the setting and `limit_source` is `configured`.
- `bash` with no `max_output_bytes` and an allowance below the roster's bound plus 1,024 is not run: no command record, no scratch directory, no referee request, and the refusal names the argument. At or above, it runs as today.
- `bash` with `max_output_bytes` of 2,000, in a fixture whose floor is 512: with an allowance of 3,024 it runs, and with 3,023 it is not run. When it runs, 1,500 bytes of ASCII output are delivered whole; 50,000 bytes of ASCII are kept to the longest prefix whose rendering is within 2,000, with `truncated` and the kept and total counts; the command's journal row has `max_output_bytes_effective` of 2,000, and the rendered result has no such member.
- `bash` with `max_output_bytes` of 1: ASCII output keeps one byte; output of invalid UTF-8, whose first byte renders as three, and output beginning with a multibyte character keep none; in each case the kept and total raw counts, the hash of the kept bytes and `truncated` are as v7 defines them, an empty kept output included.
- The definition's canonical bytes carry the new property, and the definitions hash and a run's manifest hash differ from those before this delta, in a roster that grants `exec` and in one that does not; the referee template's hash is the same.
- `max_output_bytes` above the roster's runs with the roster's and records it; 0, a negative number and a fraction are invalid arguments. The referee's request for a call with the argument is byte for byte the request for the same command without it.
- With a large allowance, a call's `max_output_bytes` of 2,000 still bounds its output at 2,000: the bound does not depend on the allowance.
- A staged write, an unstage and a staged effect whose acknowledgement would be over the limit in force stage nothing and return `context_limit`; `entered` is true. Within it, they stage and the acknowledgement delivered is the one determined beforehand. A write whose error names an ancestor and the whole target path, longer than its arguments by more than 1,024 bytes, and one whose path needs quoting, are handled by the same rules.
- A staged write whose diff makes a reviewer's speculative request too large: the acknowledgement is delivered, the residual is then 0, and the author's next request has no definitions.
- An MCP `read` result over an allowance-set limit is `context_limit`, and over `max_result_bytes` is v9's error as today; one MCP call's limit does not change another's running at the same time in another participant's loop.
- A call cancelled while it waits on its referee is abandoned as today, with `entered` true and its limit recorded; a later call of the same step, skipped, is abandoned with `entered` false.
- With allowance below the floor, every further call of the step that is not already owed an earlier refusal (a malformed call, a tool not offered, arguments the engine refuses, `call_limit`) is `context_limit`; none runs, none counts against the call bound.
- Which refusal: a call with invalid arguments and no allowance gets the invalid-arguments error; a call past the call bound with no allowance gets `call_limit`; a `bash` call with valid arguments and a call remaining, whose bound on `bash` calls is spent and whose allowance is at least the floor and below the bound in effect plus 1,024, gets `exec_call_limit`, and the same call with an allowance below the floor gets rule 1's `context_limit`; a `bash` call refused by rule 2 leaves the count of `bash` calls and the call count where they were, and the same call repeated with a smaller `max_output_bytes` runs.
- An MCP call whose inner arguments fail the pinned schema, made directly and made through `mcp_call` by index: with calls remaining and an allowance at or above the floor it takes one call from the call bound and none from the MCP bound, and is `entered` true; below the floor it is `context_limit`, neither count moves and `entered` is false; with the call bound spent it is `call_limit`; with good arguments, enough allowance and the MCP bound spent it is `mcp_call_limit`. An `mcp_call` whose envelope is invalid has its error before anything runs.
- A `bash` command that runs has `max_output_bytes_effective` in its journal row, in what the journal's query of the turn's commands returns and in its `exec_call` event, and replaying that journal sends it; the reply to a `turn` request is what it was; a call refused by rule 2 has no command record. A journal written before this delta, with `bash` commands in it, opens and replays with no such member on any of them, and its turns display. A client that does not know the member attaches and follows a turn with a `bash` command.

Ending, in a fixture:

- A call bound of 150 and results of 65,536 bytes, against an author the worst case exceeds: the loop receives `context_limit` results, the next attempt is sent without definitions and with the allowance statement, the author answers, reviewers review, and no request of the turn is refused.
- The same with a reviewer as the smaller participant: the author is limited before the reviewer's speculative request overflows, though the author's own request has room.
- A limited author that returns calls ends the turn `incomplete`, `tool_limit`; a limited reviewer's attempt fails as at its call bound; a limited proposer's and critic's fail under their phase's reason.
- Call bound and allowance both exhausted: the call bound's statement, no allowance line, and an account with `limit reached` and `allowance exhausted`.

The line and the account:

- After each step the caller's next request carries the allowance line: appended to a reviewer's attempt-id note, a `user` message of its own for an author, and absent when section 4's statement is sent. Its figure is the residual after the step; a line with a nineteen-digit figure is within the 96 bytes priced for it. After three steps the fourth request carries the three lines, each where it was sent and unchanged, the newest last, and each is in the priced bytes; the requests of a loop of twenty steps are each the one before with messages appended. A reviewer's request shows the author's calls and results with no such line.
- No tool message carries the line. For the same call and the same result, a tool message is byte for byte what it was before this delta, a `bash` result's included, and v7's maximal-field framing check passes unchanged, with output that ends in a newline and output that does not.
- An author limited by allowance with calls remaining: the account's lists are those of a round with definitions sent, `limit not-reached`, `allowance exhausted`; the request advertises no definitions and the addendum's cross-check passes. A loop that stopped right after a successful result, with no `context_limit` call, still gives `allowance exhausted`. An author whose oversized read was answered `context_limit`, which then read a range that fitted and answered with tools still offered, gives `allowance not-exhausted`, and the reviewer is shown both calls and both results.
- The block's bytes for a fixed account are fixed by a golden test, with the new line.

Unchanged:

- In a fixture where every call's allowance, reserve included, stays at `max_result_bytes`, the requests are those sent before this delta apart from, and only from: the `bash` definition where it is offered, the allowance message, the account's line, and section 2's fixed text in place of an engine diagnostic over 256 bytes. With a call naming a tool not offered whose name is 300 letters in that fixture, the caller's next request and the evidence shown to reviewers hold the fixed text under `not_offered`, though every call's allowance is `max_result_bytes`.
- No request contains less of anything it carried before, the tool definitions of a limited caller excepted.
- A request filled by history alone is still refused at dispatch with `budget:context`.
- The command referee's read loop sends what it sent before.

Record and settings:

- `entered`, `result_limit` and `limit_source` for: a failed check, a call past the bound, each `context_limit` refusal, an abandoned call, a result under a configured limit and one under an allowance.
- A journal written before this delta, with tool results and `bash` commands in it, opens, migrates, replays without the new members, and its turns display. Its old rows are null in every new column after the migration, with no value taken from the roster. An update and a delete of a row of `tool_results` and of `exec_calls` are refused after the migration, for old rows and new.
- A malformed call, a call naming a tool not offered and a call with arguments the engine refuses, each with a diagnostic over 256 bytes: each gets the fixed text under its own code, the same code it would have had, and each with a short diagnostic gets today's text unchanged.
- A roster with `max_result_bytes = 1024` and no floor loads, with a floor in force of 1,024; a floor of 100 and a negative reserve are refused; both settings are in the manifest.
- A client that does not know the new members attaches and runs a turn.

## 10. Left out

Calibrating `tokens_per_byte_max`, and exact token counts from a provider. A record of what each request carried, by class. Binding approvals to the whole request. References in place of large results. Journal search and checkpoints. Each is a later phase of the operator's note and needs its own change. Also left out: testing a diff or an effect's payload before it is staged; an allowance for the referee's loop; a rule for attachments or history; changing the defaults of the call bounds.

## 11. Open, for the operator

Each is the author's choice. Codex's view of each in revision 1 is in section 12.

- O1. A `bash` call may state its own bound on the output kept. It is refused before it runs when the output it asks for would not fit, and the engine never lowers that bound itself.
- O2. Reads run and their result is then held to the allowance. A staging call settles its acknowledgement before it stages, and stages only if that fits.
- O3. `reviewer_reserve_bytes` is a fixed 65,536 bytes of content by default. It protects bytes, not a lookup. With 0, an author may leave its reviewers nothing.
- O4. The allowance line is in bytes of result, and is sent after a step's tool messages, not inside them. It is sent after every step, it gives the room for further results in all and not one result's limit, and earlier lines stay in the loop's later requests. The alternatives the syndic review raised are to send it only once the room is below one result's limit, and to keep only the newest line. The first tells the model only once less than one result of the largest size fits, which is too late to plan by; the second rewrites messages already sent. The choice made reserves 96 bytes of content for each step taken.
- O5. A loop that ends for want of allowance has no terminal reason of its own; the record, the statement and the account say what happened.
- O6. The floor defaults to 4,096 bytes, or `max_result_bytes` if that is less.
- O7. Reviewers learn of it through one more line in the author's account.

## 12. Record of review

**Revision 1, December 2, 2026.** 15,179 bytes, SHA-256 `f5136b64…b34abf58`. Blocked by Codex against `01279d9`, with no objection to the settled scope and with section 0's principle held compatible with v4 section 4a. Muse did not review. Codex would ratify O1, O4, O5 and O6 with corrections, and not O2 or O3 as written. Its twelve required changes and where each is met:

| | Required change | Where it is met |
|---|---|---|
| 1 | Room by each carrier's actual rendering, not one further tool message | Section 2, "Rendering a carrier", "The allowance for a call" |
| 2 | The complete carrier list; the speculative reviewer request; the stand-in rule | Section 2, "Carriers", "Rendering a carrier" |
| 3 | Held-back space sufficient in every carrier, or fail before execution | Section 2, "The step's skeleton" |
| 4 | Enforceable result contracts per tool; an immutable per-call limit | Section 3 |
| 5 | Staging against the guarantee | Section 3, rule 3; section 6 |
| 6 | End tool use on the least allowance; each role's outcome | Section 4 |
| 7 | The line's accounting; `bash`'s framing allowance | Section 5; section 3, rule 2 |
| 8 | v5 addendum 1 | Section 5, "The account"; C6 |
| 9 | Durable and wire fields | Section 7 |
| 10 | Configuration compatibility; what the reserve buys | Section 8; section 2, "The reviewer reserve" |
| 11 | A conditional guarantee; the exclusions; the referee | Section 6; section 1 |
| 12 | Tests; the references to v8 | Section 9; the header and C2 name v8 section 3 |

Optional note taken: a refusal is the call's canonical result and is forwarded verbatim (section 0).

**Revision 2, December 2, 2026.** 26,792 bytes, SHA-256 `d7b0f8e5…2ab0f4e3`. Blocked by Codex against `01279d9`. Codex held revision 1's requirements 1, 8 and 10 satisfied, 5 not, and the rest partly; it would ratify O1, O3, O4, O5, O6 and O7, and not O2 as written. Its eight required changes, each taken:

1. A proposal and a critique have no repair. Section 2 gives them one carrier.
2. Arguments plus 1,024 does not bound a staging call's errors. Section 3, rule 3, assumes no bound: the tool settles its acknowledgement before it stages.
3. Error texts under a configured limit, and `bash`'s refusals, could exceed their slot. Section 3, "Every outcome fits its slot", replaces any outcome over the limit in force by a fixed text; observations a read has taken are kept.
4. The staging exception was listed and not built into the guarantee. Section 6 now states the guarantee as of the moment the allowance was computed, and says what follows staging growth.
5. No allowance was defined with no call pending. Section 2, "The residual", defines it; sections 4 and 5 use it.
6. The line could be 67 bytes against a stated 64. Section 5 prices 96, in admission and in v7's framing bound.
7. `entered` contradicted a call abandoned after entry. Section 7 makes it independent of the outcome.
8. The acceptance list is corrected and extended (section 9).

**Revision 3, December 2, 2026.** 33,788 bytes, SHA-256 `28684d81…33ab0042`. Blocked by Codex against `01279d9`. Codex held revision 2's requirements 1, 2, 5 and 7 satisfied and 3, 4, 6 and 8 partly, and would ratify O1 to O7 subject to its three required changes, each taken:

1. The allowance was both at most `max_result_bytes` and at least 256. Section 2 separates the limit on what a tool returns from the 256 bytes a fixed text may occupy, and prices the larger; section 3 exempts the fixed text from the limit; section 9 tests settings of 1, 100, 255 and 256.
2. A staging call can invalidate the reservations of the calls after it in the same step. Section 2, "When the reservations stop fitting", answers them without running them and says what justifies that.
3. Adding the line to tool messages breaks v7's 1,024-byte framing bound at its maximal fields (999 bytes today, 1,095 with 96 reserved). Section 5 no longer touches tool messages: the line is sent after them.

Optional note taken: the hypothetical call's name and id are literal (section 2).

**Revision 4, December 2, 2026.** 38,025 bytes, SHA-256 `61223e9c…ea5a5a136`. Blocked by Codex against `01279d9`, with the three behavioural corrections held sound and O1 to O7 all supported. Its two required changes, both in section 9 and both taken: a line that still put the figure in the step's tool messages now names section 5's message; and the tiny-limit case no longer says the fixed text is longer than every setting, only that it is delivered without being compared with the setting, as the setting of 1 shows.

**Revision 5, December 2, 2026.** 38,767 bytes, SHA-256 `fd6dcced…bbbca6fd`. **Approved by Codex** against `01279d9`, with no required change and O1 to O7 all supported. Muse did not review.

**Revision 6, December 2, 2026.** 42,149 bytes, SHA-256 `822eda7d…55bbe85e`. Made at the operator's direction after revision 5's approval. The operator observed that a command can restrict its own output (`tail`, `sed`), so refusing every `bash` call once the allowance is below the roster's whole output bound refuses calls that would have fitted. Section 3, rule 2, now lets a call state its own bound, `max_output_bytes`, tests the allowance against that, and keeps output to it by v7's existing rules; C3, O1 and four acceptance lines follow. Blocked by Codex against `01279d9`, with the caller's bound held consistent with v4 section 4a, well defined down to 1, and O1 to O7 all supported. Its four required changes, each taken in revision 7:

1. A new member in the rendered result takes v7's framing past 1,024 bytes at its maximal fields. The effective value is now recorded with the call and not rendered (section 3, rule 2; C3).
2. "No tool message changes" was no longer true as written. Sections 5 and 9 now claim only what holds, and name every intended difference.
3. The definition, the definitions hash and the manifest hash change. C3 and section 3 say so, and section 9 tests it.
4. The new acceptance lines are made exact: ASCII output, a floor below the boundary, 3,023 against 3,024, and a bound of 1.

Optional notes taken: "because of how full a request is" (section 3).

**Revision 7, December 2, 2026.** 45,076 bytes, SHA-256 `5a267f63…1f5eee9`. **Approved by Codex** against `01279d9`, with no required change and O1 to O7 all supported. Muse did not review.

**The syndic review of revision 7, December 2, 2026.** The operator put revision 7 to a review run through syndic. It supported the design and O1 to O7, would not approve the text as written, and asked for two required changes and seven smaller ones. It also corrected a point of fact, which this revision adopts in section 2: reviewer stand-ins are already priced at submission, so they are not what this delta adds. Each item and what was done with it:

| | Asked | Done |
|---|---|---|
| 1 | Compatibility and replay rules for `max_output_bytes_effective` | Taken. Section 7, its own paragraph; section 9 |
| 2 | Say what a speculative carrier's failure does; do not end the turn for it | Taken as recommended. Section 2, "The step's skeleton": only the caller's own next request ends the turn; any other carrier's failure limits the caller. Sections 6 and 9 follow, with the worked case. The review's third case, a staging acknowledgement that cannot fit, was already section 3, rule 3 |
| 3 | Allow exact arithmetic in place of repeated rendering | Taken. Section 2, "Rendering a carrier"; section 9 |
| 4 | State that no figure depends on the delimiter drawn | Taken. Section 2; section 9 |
| 5 | Say what becomes of earlier allowance lines | Answered, and not as the review preferred: they stay (section 5). Keeping only the newest would rewrite messages already sent |
| 6 | Consider sending the line only when it limits | Not taken; O4 records the choice. The item exposed a fault that is fixed: the line's figure was capped at one result's limit and so could never show more than that. Section 2, "The residual", is no longer capped |
| 7 | Which refusal wins | Taken. Section 3, "Which refusal a call gets"; section 9. `exec_call_limit` is given ahead of rule 2's refusal, and not ahead of rule 1's, which is decided before any tool's own checks |
| 8 | The reserve is one per reviewer, in that reviewer's own requests | Taken. Section 2, "The reviewer reserve"; section 9 |
| 9 | Tidy this section | Taken: one entry for revision 6, an entry for revision 7, in order |

**Revision 8, December 2, 2026.** 55,745 bytes, SHA-256 `ee03f4c9…e4b3e677`. Blocked by Codex against `01279d9`. Codex held every one of the syndic review's nine dispositions sound in policy, the uncapped residual and the retained lines included, and supported O1 to O7. Its three required changes, each taken:

1. An MCP call's inner arguments are checked inside the call, after the call bound, and v9 and v13 count on that. Section 2 now puts only the engine's own validation in the skeleton; section 3 states the MCP order and counts; section 9 tests a direct call and one resolved by index.
2. Section 9's new fixtures: the stand-in is sized from the author's bound, not the reviewer's; the long-candidate case establishes the actual request's failure without the reserve; the `exec_call_limit` case states its allowance range; "every further call" excepts calls owed an earlier refusal.
3. The reply to a `turn` request has no entry for a command. Section 7 now names two places for `max_output_bytes_effective`, the journal row and the `exec_call` event, and section 3 and section 9 follow.

Optional wording taken in O4.

**Revision 9, December 2, 2026.** 59,573 bytes, SHA-256 `e94ca63d…5f183b2c`. **Approved by Codex** against `01279d9`, with no required change and O1 to O7 all supported.

**The second syndic review, of revision 9, December 2, 2026.** It held revision 7's two blockers resolved and the design coherent, and asked for one required change and six smaller ones, with one optional wording. Each and what was done:

| | Asked | Done |
|---|---|---|
| 1 | Name the migration; say how each new durable member is stored | Taken, except the file's number. Section 7, "Storage": nullable columns, no default, no backfill, the append-only triggers kept; section 9. The number is the implementation's: other work adds migrations, and a number fixed here could be taken before this is built |
| 2 | `allowance exhausted` over-reports | Taken. Section 5: `exhausted` only when the author was limited; a single `context_limit` is in the evidence and does not set it. Section 9 has the case the review named |
| 3 | `allowance: none` cannot be reached | Taken. Removed (section 5) |
| 4 | An entry for revision 9 here | Taken, with the limit the header now states: a text cannot hold its own hash |
| 5 | Long diagnostics of the engine's own validation | Taken as preferred. Section 2: over 256 bytes, a fixed text under the same code; section 9 |
| 6 | Say why a fixed text may exceed a tiny result limit | Taken. Section 2 |
| 7 | The 256-byte reservation may refuse what the actual texts would fit | Answered: accepted on purpose, and section 2 says so |
| 8 | "in total" in the line (optional) | Taken. Section 5; the line is 75 bytes at most, within the 96 priced |

**Revision 10, December 2, 2026.** 64,578 bytes, SHA-256 `8ac10510…12926190`. Blocked by Codex against `77808d9`, with all eight dispositions of the second syndic review held sound, the migration's number left to the implementation included, and O1 to O7 supported. Its one required change, taken: section 9's "Unchanged" line did not except the fixed text that now replaces a long engine diagnostic; it does, with the case tested under ample allowance. Optional note taken: the case of both bounds exhausted asserts both account figures and no allowance line.
