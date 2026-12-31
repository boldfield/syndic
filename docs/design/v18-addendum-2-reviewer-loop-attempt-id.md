# v18 addendum 2: a reviewer's loop is appended to, and a verdict may name any attempt of its loop

Revision 7, dated December 30, 2026. Author: Fable. Ratified by the operator on December 30, 2026, after six rounds of review by Codex and Muse (section 7). Syndic was not reachable and gave no round.

## 0. Why

Two rules stand today that reviewers, as models behave, do not reliably satisfy together, and the engine's present way of helping them costs most of what a review turn spends.

The first rule is that a tool loop's requests are built by appending. The v18 delta, section 2: the caller's next request "is the request the step answered", the step and its tool messages, "followed by whatever instruction that role's continuation adds (a reviewer's attempt-id note among them)". Its section 9: "the requests of a loop of twenty steps are each the one before with messages appended". The v15 delta, section 5: "A request that appends to an earlier request's message list, which is every tool-step continuation and v8's integration repair, carries that list's system message whole and unchanged." The v25 delta, section 6, rests the prompt cache on it: each step after the first reads what the step before wrote, and "This holds for an author's loop and for any other role's."

The second rule is that a verdict names its attempt. The v3 delta, section 6: within the block, "`candidate` and `attempt` equal to the values the engine supplied"; section 5: "A verdict whose echoed candidate hash or attempt envelope does not match is stored with validation status `rejected` and never counts." The v4 delta repeats both. Each tool-step continuation is a new attempt with a new id. A rejected verdict is not repaired; the turn ends `reviewer_failed:<participant>:rejected`.

Both rules can be enforced at once: the reviewer follows the engine's latest note and every earlier id is rejected. What happens in use is otherwise. A reviewer after two lookups reads a request that names three attempt ids: the first in its system message, beside the instruction to copy it exactly, and two more in appended notes, the last of which says it replaces the others. Reviewers copied the wrong one. In the operator's journal, of the 15 rejected verdicts before December 4, 2026, 14 carried the id of an earlier attempt of the same reviewer in the same turn.

On December 4 (UTC) the engine was changed to rewrite the earlier id, in the system message and in its own earlier notes, to the current attempt's on every continuation. Of the 33 rejected verdicts since, none carried an earlier attempt's id. The change also departed from the first rule. A reviewer's continuation now differs from the request before it inside its system message, so the prefix a provider cached for that request, up to its end, cannot be reused. The journal's figures for the review phase over four days are consistent with that: about 611 million prompt tokens to the two OpenAI-dialect reviewers with no cached tokens reported, and an Anthropic-dialect reviewer that wrote 6,668,456 of its 6,668,748 prompt tokens to the cache and read none, which costs more than not caching. The same participants read about 85% of their prompt tokens from the cache as authors, proposers and critics, whose continuations have no attempt id rewritten in them. No provider guarantees a hit (v25 section 6), and these are observations, not a proof of what a provider will do.

The rewrite is in no ratified text. This addendum removes the need for it: the request is carried unchanged, as the first rule says, and a verdict that names any attempt of its own review loop is taken as naming its attempt.

## 1. What stands, and what is changed

Everything of the v18 delta as later ratified texts have amended it, of v15 section 5, of v13, of v25 and of v5 addendum 1 stands.

One rule is changed, in each place it is stated: that the `attempt` a verdict's envelope names must be the one value the engine supplied for the attempt that returned it. The places are the v3 addendum's "echoed identity fields must match the supplied values"; the v3 delta, section 5, "attempt envelope does not match", and section 6, "`candidate` and `attempt` equal to the values the engine supplied"; and the v4 delta's "Verdict parser", "`candidate` and `attempt` equal to the supplied values" and "`rejected` (hash or attempt mismatch; never counts; no repair)", with its description of the parser as a function of one attempt id. Section 2b gives the rule that replaces it, for every version of the verdict envelope.

Only the comparison of the `attempt` field the model writes is changed. These stand unchanged:

- The transport's binding of a result to its dispatch. A result is accepted for parsing only when its envelope (participant, turn, phase, attempt, epoch, candidate hash) is the current dispatch's, exactly as today. A result bound to an earlier attempt's envelope is not parsed whatever its text says.
- Each tool-step continuation is a new attempt with its own id.
- In a review attempt that is not a repair, the reviewer's system message carries the candidate hash and the id of the review's first attempt. A repair's system message names the repair's own id. The engine appends its attempt-id note to each continuation, worded as it is, with the limit statement, the allowance statement or the allowance line as v18 sections 4 and 5 place them.
- Every other check of a verdict. The structural checks and the contextual checks of a revision's envelope (the round, the dispositions of open blocks) keep their present order among themselves and all come before the candidate hash, which comes before the attempt. A missing, empty or blank `attempt` is `malformed`, as any required field is, and is repaired as today, or in a repair's output ends the turn as a second malformed output does. The candidate hash must be the candidate's.
- A rejected verdict is not repaired and never counts. `approve-with-changes` is a revision request.
- A text that accompanies tool calls is not parsed for a verdict.

## 2. The changes

### 2a. A reviewer's continuation carries the earlier messages unchanged

A reviewer's tool-step continuation is the request the step answered, every message of it whole and unchanged and in order, then the reviewer's step and its tool messages, then the engine's one new note. The engine does not alter an attempt id, or anything else, in a message it carries forward: not in the system message and not in an earlier note of its own.

This is what v15 section 5, v18 sections 2 and 9 and v25 section 6 already say. It is stated here because the engine does otherwise today, and because v4's "this attempt id" could be read as requiring the system message to follow the current attempt. It does not: v4 describes the dispatch of a review, and a continuation is that request with messages appended.

One exception stands, which is v13's and is not changed here: the deferred tools' index. Where a reviewer has one, v13 renders it again on each request that carries definitions and leaves it out of a request that carries none. That message is outside this section's rule; every other message is inside it.

**A format repair.** A repair is not a continuation and its request is built as today (v4, "Repair"; v15 section 5), in this order: a system message of its own that names the repair's own attempt; the review's user message; the exchange of the attempt it repairs, without the index; that attempt's malformed output, verbatim, as an assistant message; and the repair instruction, which names the repair's id. It carries no definitions. The exchange it carries, the reviewer's steps, their tool messages and the engine's notes between them, is carried as those messages were sent. The notes in it therefore name the attempts they named when sent, and are not rewritten to another id.

### 2b. Which attempt a verdict may name

The **eligible attempts** for a verdict are decided from the engine's own record, never from the text of a request or of an output:

- For a verdict in the output of a review attempt that is not a repair: that attempt, and every earlier attempt in the chain of tool-step continuations that led to it. The chain is: the attempt's request was built from an earlier attempt's request and that attempt's tool step; that attempt's from the one before; back to the review's first request. All of them are attempts of the same turn, the same participant, the review phase, the same candidate and the same round, and none is a repair.
- For a verdict in the output of a format repair: the repair attempt alone.

A transport retry of an attempt is that attempt: it has the same id and adds nothing to the set. An attempt of another reviewer, of another round, of another turn, of another phase (the same participant's own proposal, critique, authoring or integration attempts among them), a repair, and the attempt a repair repairs are never eligible for anything but themselves as stated above.

The `attempt` field matches when its value, trimmed as the parser trims fields today, is the id of an eligible attempt. Any other value that is not blank does not match, and the verdict is `rejected` as today. Where the ratified texts say "the values the engine supplied" and "the supplied values", the value supplied for `attempt` is, for a review attempt that is not a repair, any of the ids the engine issued to the eligible attempts, and for a repair the repair's own.

This holds for every verdict value, `approve`, `block` and `approve-with-changes`, and for both versions of the envelope.

What is recorded does not change. The verdict's row, the events and the accepted review name the attempt whose output held the verdict, which is the engine's knowledge and not the model's echo. The attempt's raw output keeps the value the reviewer wrote.

## 3. What this gives up, and what it keeps

It keeps every binding the engine itself makes. An output is attributed to the attempt whose response carried it, by the transport's envelope and not by anything the model wrote. A late output of a cancelled or superseded attempt is quarantined by epoch and never parsed. The candidate hash in the verdict must be the candidate under review. A verdict cannot be counted for a reviewer, a candidate, a round or a turn other than the one whose current attempt returned it.

It gives up one thing. While requests were appended to and the rule was strict, before the rewrite, a verdict was rejected unless the reviewer had copied the id in the newest note, which was weak evidence that it had read that far. (Since the rewrite the newest id is in the system message, and copying it shows nothing of the kind.) Under this rule a reviewer that copies an earlier id of its own loop is accepted. So the engine no longer detects a reviewer that, in its last attempt's output, writes a verdict naming an earlier attempt of the same loop, whether because it copied the id from its system message or because it repeated something it had drafted earlier. Such a verdict is still a complete response to the current request, returned after that request was sent, with the right candidate hash; the engine cannot tell, and could not before, how much of the request a reviewer weighed.

The comparison is of values, not of where a value was found. An eligible id that also appears in candidate text or in a tool result matches, wherever the reviewer copied it from. An id that is not eligible does not match though the request contains it, in a tool result, a candidate, a history document, or a line made to look like an engine note. The engine does not search messages for ids.

## 4. Acceptance

Requests. Each case takes the requests as dispatched, with the actual, distinct attempt ids.

1. For a first review, a review of a revision, and a deliberate final review and re-review, each with two successive tool steps of one lookup apiece and then a verdict, with no deferred tools: the second request is the first request's messages, every one equal in role, content and tool-call fields, the system message included; then exactly the reviewer's assistant message with its call, the tool message for it, and one engine note naming the second attempt's id. The third stands to the second in the same way. The system message of the third names the first attempt's id; the second request's note is in the third unchanged. In one of the lookup steps the reviewer's own assistant text names the first attempt's id, and that message is in the third request as the reviewer wrote it, and in item 4's rendered prefix: the engine replaces an id in no carried message, its own or the reviewer's.
2. In such a loop where the second request's note carries an allowance line, the third request holds that note where it was sent, line included, unchanged. The same holds where the last continuation is the one sent at the lookup bound with the limit statement, and where it is the one sent with the allowance statement: the earlier messages are unchanged and the definitions are withdrawn as today. On each of those two continuations an otherwise valid `approve` naming the first attempt's id counts: a request without definitions that is not a repair has the whole chain eligible.
3. With a deferred index: every message other than the index satisfies item 1, and the index is rendered or left out as v13 requires.
4. Rendered by each dialect's request builder, with definitions unchanged and no deferred tools: on Messages, consecutive requests have equal `tools` and `system` with cache markers removed, and the earlier native messages are an ordered prefix of the next request's, role for role and block for block, markers removed; on Responses and on Chat Completions the serialized `input` or `messages` of one request is an element-for-element prefix of the next's and the definitions are equal.
5. A format repair of the third attempt's malformed output, for a first review, a revision review, a deliberate final review and a deliberate re-review: the request is, in order, the repair's system message naming the repair's id, the review's user message, the carried exchange holding the two engine notes naming the second and third attempts' ids as sent, the malformed output verbatim as an assistant message, and the repair instruction naming the repair's id; it carries no definitions and no index.

Verdicts. Each envelope is otherwise well formed for its version: the candidate hash right, and in a revision the round and the dispositions right.

6. In a loop of at least four attempts, a verdict in the last attempt's output naming the id of each attempt of the loop in turn, the second among them, and in the three-attempt loops of item 1 a verdict naming the third attempt's id, the second's, or the first's, is classified as its value requires: `approve` is `valid` and counts; `block` is `valid`, opens its block, and the turn proceeds as for a block; `approve-with-changes` is a revision request. With the second version of the envelope, a verdict naming the first attempt's id that withdraws a block the reviewer owns withdraws it. These hold under each version of the envelope where that version is used. In every case the verdict's row, the `attempt_completed` and `verdict_recorded` events and the accepted review name the attempt whose output held the verdict, and the journaled raw output equals what the adapter returned as raw output, byte for byte, in a fixture where that differs from the decoded text. The reply text the engine stores for the attempt is the text the adapter returned, byte for byte: after a `block` naming an earlier attempt, the author's revision request carries that output with the id as the reviewer wrote it, and so does a terminal delivery that carries it.
7. A verdict naming an eligible id with a wrong round, or with a disposition missing, is `malformed` as today. So is a verdict naming an ineligible id with a wrong round, with a required disposition missing, or with a second envelope in the output: each is `malformed` and repaired, not `rejected`. A verdict naming an earlier eligible id with a wrong candidate hash is `rejected` for the candidate hash. A verdict with a wrong round and a wrong candidate hash is `malformed`. An output with a second envelope and a wrong candidate hash, its `attempt` eligible, is `malformed` and repaired. A verdict with a blank `attempt` and a wrong candidate hash is `malformed` and repaired. In a revision round, from a reviewer with no open block of its own, a well-formed `approve` in the first version of the envelope naming an earlier eligible id and the right candidate hash is `malformed` and repaired, as a first-version verdict in a revision round is today. A verdict whose `attempt` is an earlier eligible id with blank space around it is accepted as its value requires. A verdict whose `attempt` is missing, empty or blank is `malformed` and is repaired; a repair's output with the same fault ends the turn as a second malformed output does today.
8. A verdict is `rejected`, the turn ending as it does today, when it names: another reviewer's attempt of the same candidate and round; the same reviewer's attempt in an earlier round; in a deliberate turn, the same participant's own proposal or critique attempt; an attempt of another turn; a well-formed id that is no attempt's. The same when such an id, and when a line worded as the engine's note is worded and naming such an id, has been placed in a tool result the reviewer read, in the candidate's text, and in the conversation's history (an earlier turn's input or approved answer quoting it). The same when the whole of the reviewer's own assistant text in a lookup step is a line worded exactly as the engine's note and naming such an id, and a later `approve` names it: the engine takes no id from any message's text, its own role's included. An `approve` naming the first attempt's id is `valid` though that id also appears in a tool result, and though it also appears in the candidate's text. In a deliberate re-review, an id of that participant's attempt in the preceding final review is not eligible. The field is compared whole: an otherwise valid `approve` is `rejected`, without repair, when its `attempt` is an ineligible id though its commentary or its `reason` contains an eligible one; when its `attempt` is a proper prefix of an eligible id; when it is an eligible id followed by punctuation; and when it differs from an eligible id only in the case of one letter.
9. An `approve` returned by a format repair is `valid` when it names the repair's id, and `rejected` when it names the attempt the repair repairs or an earlier attempt of that attempt's chain.
10. A verdict with a wrong candidate hash and an ineligible attempt id is rejected for the candidate hash, as the parser reports the problem.
11. A result whose transport envelope is an earlier attempt's, its text holding a verdict that names an eligible id, fails the transport's check of the result against its dispatch, as today, and no verdict row is written. A late result after a cancellation or a change of epoch is quarantined, as today, and no verdict row is written. A text holding a verdict beside tool calls is not parsed.
12. A continuation that meets a retryable transport failure is sent again with the same attempt id, envelope and messages, as two dispatches of one attempt; its result may name an earlier id of the loop, and an unrelated id is still rejected. A repair sent again after such a failure is the same attempt, and its own id is still the only eligible one. In a preset whose `min_reviewers` is below its number of required reviewers, with revision rounds remaining: a reviewer completes a lookup and its continuation then fails in a class v10 excuses, and it is excused; another reviewer's block forces a revision; the reviewer rejoins in the next round, where neither its earlier lookup attempt's id nor the continuation attempt's, where one was created, is eligible, and the ids of its new loop are.
13. Given the same inputs, scripted outputs, dispatch paths and randomness, the requests of an author, a proposer, a critic and a referee are built as before: each corresponding request is unchanged. A turn may now go on where it used to end, because a verdict that was rejected now counts, and the requests that follow from that are not a difference this item forbids.

## 5. Left out

- The reviewer's wording. The system message still says to copy the attempt id exactly and the note still says its id replaces any given earlier. With section 2b either instruction, followed, gives a matching `attempt`, so neither needs to change, and v18 section 9's fixture and v5 addendum 1's prescribed paragraphs are untouched.
- How a repair's request is built, and its rule for the id.
- The deferred tools' index, which v13 renders again with a new delimiter on each request and which changes a request's prefix for every role that has one. It needs its own change to v13.
- The tail marker that v25 section 3 puts on a Messages request with caching on and definitions present, which on a command referee's requests writes a prompt to the cache that is seldom read. It needs its own change to v25.
- Reuse of a cached prefix across the reviewers of one candidate or across rounds, which the present request shapes do not allow.
- Any journal column for the value a reviewer echoed.

## 6. Settled by the operator, and open points

On December 28, 2026 the operator chose this resolution over the two alternatives: keeping the rewrite and forgoing reuse of the cached prefix in the review phase; or removing the rewrite with the validation rule unchanged, which the journal suggests would bring back the rejected verdicts of before December 4.

Open for the operator: none.

## 7. Record of review

Round 1, on revision 1, December 28, 2026. Syndic was not reachable; the operator had the text reviewed by Codex and Muse directly.

| Reviewer | Finding | Disposition |
|---|---|---|
| Codex, Muse | The rule is also stated in v3 section 6, v4's parser and the v3 addendum; name each, for both envelope versions, and say the transport's binding is unchanged | Taken. Section 1; section 2b |
| Codex, Muse | A missing, empty or blank `attempt` is `malformed`, not `rejected`; the candidate hash is first only of the two identity checks | Taken. Section 1; section 4, item 7 |
| Codex, Muse | Section 3 overstated the binding: the comparison is of values, and a same-loop echo is no longer detected | Taken. Section 3 rewritten |
| Codex | A repair carries the earlier exchange with its notes; say they are carried as sent | Taken. Section 2a; section 4, item 5 |
| Codex, Muse | The index exception covers omission as well as re-rendering; item 1 was unconditional | Taken. Section 2a; section 4, items 1 and 3 |
| Muse | Define loop membership operationally, from the record | Taken. Section 2b, "eligible attempts" |
| Codex, Muse | Acceptance let wrong implementations pass: only `approve`, message scanning, a relaxed transport gate, reversed check order | Taken. Section 4, items 6 to 12 |
| Codex | Section 0 claimed the rules cannot both be kept and that no cache read is possible | Taken. Section 0 narrowed to what was observed |
| Codex | Retry, excusal, re-entry and deliberate re-review: no hole found; add regression cases | Taken. Section 4, items 8 and 12 |

Round 2, on revision 2, December 28, 2026.

| Reviewer | Finding | Disposition |
|---|---|---|
| Codex | Structural and contextual checks are interleaved; say only that all precede the two identity checks | Taken. Section 1 |
| Codex | The repair's description omitted the malformed output as an assistant message | Taken. Section 2a; section 4, item 5 |
| Codex | Three-attempt cases pass an implementation that accepts only first, previous and current | Taken. Section 4, item 6 |
| Codex | Order of checks under-tested: ineligible id with a malformed envelope; eligible id with a wrong hash; surrounding blank space | Taken. Section 4, item 7 |
| Codex | Items 8 and 9 said `valid` without fixing the verdict value; add the candidate-text positive case and the preceding final review's id | Taken. Section 4, items 8 and 9 |
| Codex | Retry and re-entry need observable engine scenarios | Taken. Section 4, item 12 |
| Codex | "No request changes" is false downstream of a newly accepted verdict | Taken. Section 4, item 13 |
| Codex | Weak evidence belongs to the append-only shape before the rewrite; other roles have the index exception | Taken. Sections 0 and 3 |
| Muse | The order of checks and the candidate hash with an eligible id were untested (as Codex's fourth); add a wrong round with a wrong hash | Taken. Section 4, item 7 |
| Muse, optional | Split the gate failure from the quarantine in item 11; a retry of a repair | Taken. Section 4, items 11 and 12 |

Round 3, on revision 3, December 28, 2026.

| Reviewer | Finding | Disposition |
|---|---|---|
| Codex | An implementation could rewrite the id in the stored reply text; test that the text and what the author is sent keep the echo | Taken. Section 4, item 6 |
| Codex | A limited continuation also has no definitions; test that an earlier id counts there | Taken. Section 4, item 2 |
| Codex | A second envelope with a wrong hash must be `malformed` | Taken. Section 4, item 7 |
| Muse | Section 1's system-message bullet contradicted the repair rule | Taken. Section 1 |
| Muse | The excusal scenario needs `min_reviewers` below the required count and rounds remaining | Taken. Section 4, item 12 |
| Muse | Structural checks before the candidate hash: a blank `attempt` with a wrong hash | Taken. Section 4, item 7 |
| Muse | A rewrite confined to the reviewer's own messages would pass; an id in history was untested | Taken. Section 4, items 1 and 8 |

Round 4, on revision 4, December 28, 2026.

| Reviewer | Finding | Disposition |
|---|---|---|
| Codex | Test exact membership of the parsed field: an eligible id elsewhere in the output, a prefix, trailing punctuation | Taken. Section 4, item 8 |
| Codex | Check the journaled raw output against the adapter's raw output, apart from the reply text | Taken. Section 4, item 6 |
| Muse | No required change | - |

Round 5, on revision 5, December 28, 2026.

| Reviewer | Finding | Disposition |
|---|---|---|
| Codex | Test a first-version verdict in a revision round on the new path; test that membership is case-sensitive. "I would ratify after those two acceptance additions." | Taken. Section 4, items 7 and 8 |

Round 6, on revision 6, read in place, December 29, 2026.

| Reviewer | Finding | Disposition |
|---|---|---|
| Codex | A forged engine note as the reviewer's own assistant text was untested. "Ratify after that acceptance addition." | Taken. Section 4, item 8 |
| Muse | No required change: "can be ratified as it stands". Muse read revision 6, before the one acceptance case above was added | - |
