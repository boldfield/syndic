# v25 delta: the Messages dialect and the prompt cache

Revision 3, DRAFT, dated December 13, 2026. Author: Fable. Reviewed twice (section 12), not approved, not hash-bound. It builds on the v3 delta (the transport contract and the endpoint profile), the v4 delta (model identity, the configuration fingerprint, the turn budget), the v5 delta (tools, the tool-call probe step, tool steps, admission with tools), v16 (the second dialect, whose shape this delta follows section for section), v18 (a tool loop's requests are built by appending) and v20 (the request record's counting).

## 0. Why

The operator's Anthropic endpoint is `https://api.anthropic.com/v1` with `dialect = "chat_completions_v1"`. That route is the server's OpenAI compatibility layer. Its documentation, read on December 13, 2026, says: "Prompt caching is not supported", and lists `usage.prompt_tokens_details` as "Always empty". So every request to an Anthropic model is billed in full, and nothing the engine could send on that route changes it.

The cost falls where requests repeat a long prefix. An author's tool loop sends the whole conversation and every earlier tool result again at each step: OQ-10 records author attempts of about 38,000 prompt tokens each, for up to `tools.max_calls_per_turn` steps. The server's native dialect bills a repeated prefix at a fraction of the input price when the request marks it: by the server's published rates on the same date, a cache read is 0.05 of the input price on `claude-opus-5-5` and `claude-sonnet-5-5` and 0.025 on `claude-fable-5-2`, and a cache write is 1.25 of it for a five-minute entry and 2 for a one-hour entry.

This delta adds that dialect, `anthropic_messages_v1`, and on it alone marks two places in a request for the server's cache. It adds two figures to an attempt's reported usage, and has the two existing adapters report the first of them from the cached count their servers already send. It changes no prompt: the engine's messages are what they are today, and a marker is request framing, not content.

It does not make history reusable across turns. Section 6 says which requests can hit the cache as the engine builds them today and which cannot, and why the second group is left for a later delta.

## 1. Clauses changed

- M1. v3 delta section 2, "Endpoint profile fields": `dialect` gains a third value, `anthropic_messages_v1` (section 2). The profile gains `prompt_cache`, valid only under that value.
- M2. v3 delta section 2, "Dialect subset used by the alpha", and v3 addendum section 3: a third subset is defined (section 3).
- M3. v5 section 6, "Who executes": section 3 gives this dialect's spelling of a tool definition, a tool call and a tool result.
- M4. v5 section 6, "Tool steps are results": "the dialect's tool-call finish" is defined for this dialect (section 4).
- M5. v5 section 6, "Probe", and v3 delta section 2's list of what the probe records: restated for this dialect (section 7).
- M6. v5 section 6, "Admission with tools", v4 section 4a, and v20's "counting as admission", which says of the dialects "there are two": there are three, and section 8 gives the third count.
- M7. v3 delta section 1, "usage where available": usage gains two figures (section 5). This dialect reports both; the two existing adapters report the first when their server sends it. v4 section 4a's reconciliation is restated for them and its meaning is unchanged.
- M8. v4 section 1, "OQ-2, optional request parameters": for this dialect the cache markers are one, enabled by the profile and by default, sent in the requests section 3 names, and tested by the probe by being part of its requests (section 7).
- M9. v3 delta section 2, authentication: on this dialect the profile's `auth` secret is sent in the `x-api-key` header, not as a bearer token, and four header names are reserved (section 3).
- M10. v3 delta section 1, "the transport's native finish reason preserved as data", and section 2, "the finish-reason vocabulary observed and its mapping to normalized status": this dialect has a finish-reason field, `stop_reason`, and section 4 preserves and records an encoding of it in its place, because one value of the field maps to more than one status. This is an exception to those clauses, recorded here as v16's R7 records its own, not a reading of them.
- M11. v18 section 5, "It is priced at 96 bytes, and as a message of its own where it is one, in every rendering of the caller's next request, real or hypothetical", and the next paragraph's "each priced as above": corrected for every dialect to what the engine does (section 8). The price of 96 bytes is for the one line a request not yet built will end with. A line that is in a request, the newest once it is written and every earlier one carried forward, is counted by its content length. No count that the engine computes today changes.

With no endpoint whose profile names `anthropic_messages_v1`, nothing changes: given the same inputs, clock and generated identifiers, the same requests are sent and the same probe records, configuration fingerprints, prompt-byte counts and run manifests are built, byte for byte. The two existing adapters keep their version strings: section 5 has them read one more member of a response's `usage`, which changes no request, status, record or count. The journal gains two columns (section 5); for such a roster the cache-write column stays null and the cache-read column holds what those adapters read. On the wire such a roster's engine names `cache_usage` in `hello.features` and sends `cache_read_tokens` where the journal holds one (section 5).

## 2. Configuration

`dialect` takes `chat_completions_v1`, `responses_v1` or `anthropic_messages_v1`. v16's rules for a dialect hold: one dialect per profile, no fallback between dialects, and a record taken under one dialect does not match a profile changed to another, so a participant whose profile changes dialect is unprobed until probed again.

- `max_tokens_field` has no meaning here, where one field bounds output. A profile that names this dialect and sets it is refused at roster load.
- `reasoning_effort` and `referee_reasoning_effort` stay valid only under `responses_v1` (v16 section 2). This dialect sends no effort; the server's default for the model applies, as it does on the compatibility layer today, which ignores the field.
- `prompt_cache` is a new profile field, valid only under this dialect: `off`, `5m` or `1h`. Absent, it is `5m`. Any other value, and the field on a profile of another dialect, is refused at roster load.
- Every other profile field keeps its meaning.

`prompt_cache` is part of the configuration fingerprint's input for a profile of this dialect, beside the model, as its effective value, so an absent field and a written `5m` give the same fingerprint: the probe's requests carry the markers an attempt's would (section 7), so a record says the server accepted them at that setting, and a changed setting leaves the pair unprobed. For the other dialects the fingerprint's input is unchanged. Records taken under this dialect carry the adapter version string `anthropic-messages-v1`.

**What the setting declares.** With `5m` or `1h` the server keeps the marked prefix of a request for that long after the request that wrote or last read it, in order to recognize it again. That is the server's documented behaviour and the engine cannot check it. It is a declaration of the same kind as `store: false` in v16. `off` sends no marker, so the engine asks for no cache entry.

## 3. The request

`POST {base_url}/messages`, with the headers `x-api-key: <the profile's auth secret>`, `anthropic-version: 2023-06-01` and `content-type: application/json`, and the profile's `extra_headers`. No `anthropic-beta` header is sent unless the operator puts one in `extra_headers`.

Four header names belong to the dialect: `x-api-key`, `anthropic-version`, `content-type` and `authorization`. A profile of this dialect whose `extra_headers` holds any of them, compared without regard to case, is refused at roster load. `auth` stays optional, as v3 delta section 2 has it: with none, no `x-api-key` header is sent and the other headers are unchanged. Every request the adapter sends to the endpoint is built this way: an attempt, each step of the probe, the model listing of the probe and the model check. No `Authorization` header is sent on any of them.

The body holds exactly:

- `model`: the participant's model.
- `max_tokens`: the attempt's output bound. It counts the model's reasoning as well as its visible output.
- `stream: false`, written out.
- `system`: an array of text blocks, one per leading `system` message, in order. Absent when there is none.
- `messages`: the rest of the engine's messages (below).
- `tools`: only when the attempt has tools. Each is `{name, description, input_schema}`, `input_schema` being the definition's parameters object, in the engine's order.
- the cache markers of "Markers" below, as a `cache_control` member on the blocks named there.

Nothing else is sent. In particular: no `thinking`, no `output_config`, no `tool_choice` outside the probe, no `metadata`, no `temperature` or other sampling field, no top-level `cache_control`, no `fallbacks`, no `context_management`, no `container`. The engine's messages are the whole conversation on every request.

**Messages.** The leading run of `system` messages becomes `system`. A `system` message anywhere else cannot be rendered and the attempt is not sent: it ends as a pre-send failure, the same as any request the adapter cannot build. The same holds when the first message after the leading run is not a `user` message, and when no message follows the leading run.

The remaining messages are grouped, in order, into native messages. A run of consecutive `user` and `tool` messages becomes one native message of role `user`; an `assistant` message becomes one native message of role `assistant`. Within a native `user` message the blocks are, first, one `{type: "tool_result", tool_use_id, content}` per `tool` message of the run, in the run's order, `tool_use_id` being the message's tool-call ID and `content` its content as a string; then one `{type: "text", text}` per `user` message of the run, in the run's order. An `assistant` message becomes: when its content is not empty, one `{type: "text", text}`; then one `{type: "tool_use", id, name, input}` per call, in order.

- `input` is the call's arguments, which the engine holds as a JSON string, written as that JSON value. Arguments that are not a JSON object cannot be rendered, and the attempt is a pre-send failure.
- A `user` message whose content is empty, and an `assistant` message with empty content and no calls, cannot be rendered: the server refuses an empty text block. The attempt is a pre-send failure.
- No `thinking` or `redacted_thinking` block is ever sent (section 4, "What the adapter recognizes", and v16 section 5, whose account of what a participant keeps between tool steps holds here unchanged).
- No `is_error` member is sent. A tool error reaches the model as the text the engine wrote for it, as on the other dialects.

The grouping is a function of the message array alone. It does not keep every array's blocks in place when messages are appended: a `tool` message appended to an array that ends with a `user` message is rendered before that message's text. It does keep them in place for the appending the engine does. Call an appended sequence a continuation when its first message is an `assistant` message. The blocks rendered for an array followed by a continuation are, in order, the blocks rendered for the array, each in the native message it was in, and then new native messages: the continuation opens a native `assistant` message, so no earlier native message gains or loses a block. A tool step appends the model's `assistant` message, then its results, then at most one `user` message (v18 section 5), which is a continuation. Section 6 relies on this property and on nothing wider.

**Markers.** With `prompt_cache = "off"`, none. Otherwise at most two, each `{"type": "ephemeral"}` under `5m` and `{"type": "ephemeral", "ttl": "1h"}` under `1h`:

- the static marker, on the last block of `system`; with no `system` and with tools, on the last tool definition; with neither, absent. The server renders tools before `system`, so one marker covers both.
- the tail marker, on the last block of the last native message, on a request that carries tools, and on no other request.

A request without tools is one the engine does not continue by appending, so nothing would read what a tail marker wrote, and a write costs more than an unmarked prompt. A request with tools is continued whenever the model calls one. When it does not, the tail write was paid for and not read; section 6 states that cost.

The server ignores a marker over a prefix shorter than its minimum for the model and reports no cache figures for it. That is not an error and the adapter does not test for it.

**The output bound.** The server requires `max_tokens` of at least 1. A bound below 1 is a pre-send failure.

## 4. The response

A non-2xx status, a body that does not parse, and a body that parses but has no `content` array are handled as the other adapters handle a non-2xx status, an unparsable body and a body with no output. Failure classification, server waits, quota handling and `bad_gateway` are unchanged in rule. Their inputs are the HTTP status, the headers, and from an error body `error.type` and `error.message`; this dialect's error body has no `code`, and `error.type` is read where the others read `code` or `type`.

For a 2xx body the adapter reads `stop_reason`, the `content` array, `model` and `usage`.

**What the adapter recognizes.** Four block types: `text`, `tool_use`, `thinking` and `redacted_thinking`. Every block must be a JSON object with a string `type`; one that is not is of an unrecognized type.

- A `text` block is well formed when its `text` is a string. An empty string is a string.
- A `tool_use` block is well formed when `id` and `name` are non-empty strings and `input` is a JSON object.
- A `thinking` or `redacted_thinking` block is recognized by its `type` alone and is always well formed. It takes no part in the mapping, stays in the raw output, and is never sent back.

Nothing else is passed over. A block of any other type may be an action the engine would have to act on or refuse, so it is an error (rule 4).

**Text.** The concatenation, in order, of the `text` of every well-formed `text` block. Under rules 1 to 3 below that is the text returned, whatever else the array holds.

**Tool calls.** One per `tool_use` block, in order: `ID` is the block's `id`, `Type` is the literal `"function"`, `Function.Name` is `name`, and `Function.Arguments` is the bytes of the `input` value as the server sent them. The adapter does not re-encode `input`: it does not parse the value and write it again, and when it sends the arguments back (section 3) it writes the stored bytes into the body as they are, whitespace, key order and escapes included.

**The scrub.** v3 delta section 1's scrub is applied as the two existing adapters apply it and no further: to the raw output, and to the returned text and each call's `ID`, name and arguments, by exact match on their bytes. The reported model and the native finish are not scrubbed, as they are not in either existing adapter; the reported model is compared as the server sent it, as v4 section 1 requires. So the arguments returned, journaled, hashed and sent back are the server's bytes of `input` after the scrub, and they are the server's bytes exactly when the scrub replaced nothing. The result is not parsed again: arguments that are no longer a JSON object after it are refused where they would next be sent, by section 3's rule for arguments that cannot be rendered. This delta promises nothing the scrub does not: a credential the server sent back spelled otherwise than it was sent, with a JSON escape for one, is not found, on this dialect as on the other two. Widening the scrub is a matter for all three dialects together and is not attempted here.

**Normalized status.** First match wins:

1. `stop_reason` is `max_tokens`: `truncated`.
2. `stop_reason` is `refusal`: `refused`.
3. `stop_reason` is anything but `end_turn` or `tool_use`: `error`. This covers `stop_sequence` (none is ever sent), `pause_turn`, a null or absent value, and a value the adapter does not know.
4. `content` holds a block of an unrecognized type or a recognized block that is not well formed: `error`.
5. `stop_reason` is `tool_use` and `content` holds at least one `tool_use` block: the tool-call status.
6. `stop_reason` is `end_turn` and `content` holds no `tool_use` block: `complete`. A response with no `text` block is `complete` with empty text.
7. Otherwise (`tool_use` with no call, or `end_turn` beside a call): `error`.

Rule 4 is decided over the whole array before rules 5 to 7. Under rules 1 to 4 no call is returned: a response with one malformed block returns none of its well-formed calls. Under rule 4 the text is empty as well; under rules 1 to 3 it is the text as defined above. Under rule 7 the text and every call are returned as data; the status is `error` and v5 runs nothing. For v5's "Tool steps are results", this dialect's tool-call finish is rule 5.

**Native finish.** `stop_reason` is a server field, but one value of it can fall under two rules, so the adapter preserves an encoding of what decided the status, as v16 does and for v16's reason: `max_tokens` under rule 1; `refusal` under rule 2; `unrecognized` under rule 4; `tool_use` under rule 5; `end_turn` under rule 6; `inconsistent:tool_use` or `inconsistent:end_turn` under rule 7; and under rule 3, `other:` followed by the JSON encoding of `stop_reason` when it is a string, cut to its first 64 bytes at a character boundary and then JSON-encoded, and `other:null` when it is absent, null or not a string. No literal begins with `other:`, a literal is written only by its rule, and every `other:` string maps to `error`. The field itself is in the raw output. This encoding, and not the field, is the contract's native finish and the key of the probe record's and the export's finish vocabulary (M10).

**Reported model and identity.** `model` is the reported model. Identity is `unknown` and the name is matched, as v4 section 1 settled.

**Raw output.** The response body with the secret scrub and nothing else.

## 5. Usage

The server reports four counts: `usage.input_tokens`, which is only the part of the prompt neither read from nor written to the cache; `usage.cache_creation_input_tokens`; `usage.cache_read_input_tokens`; and `usage.output_tokens`.

- The contract's usage gains two figures, cache-read and cache-write, each present or absent. This adapter reports them when `usage` is present, taking an absent or null cache member as zero.
- On this dialect `usage` is usable when `input_tokens` and `output_tokens` are non-negative integers, each cache member is absent, null or a non-negative integer, each of the four fits a signed 64-bit integer, and the sum of all four does too. A number with a fraction or an exponent is not an integer here. A `usage` that is present and not usable is treated as absent: usage is reported as unavailable, neither cache figure is reported, the status is unchanged, and v4 section 4a's reservation stands as it does for any attempt without reported usage. Nothing is reported as zero that the server did not send as zero, except the two cache members under the rule above. How a turn's charges are added together is v4 section 4a's and is not changed; this rule only keeps this adapter from reporting a count the contract cannot hold.
- The two existing adapters report the cache-read figure and never the cache-write figure. `chat_completions_v1` reads `usage.prompt_tokens_details.cached_tokens` and `responses_v1` reads `usage.input_tokens_details.cached_tokens`. The figure is present when that member is a non-negative integer that fits a signed 64-bit integer and absent otherwise: with `usage` absent, the details object absent or null, or the member absent, null or of another type. An absent figure is not an error and changes no status. On both dialects the server's prompt count already includes the cached tokens, so the prompt count is read as it is today and nothing is added to it.
- On `anthropic_messages_v1` the prompt count is the sum of the three input members. It is the size of the prompt, as on every other dialect, and not what was billed at the full rate. Everything that reads the prompt count reads this sum: v4 section 4a's reconciliation of a reservation, the turn budget, and the probe's calibration.
- So a token read from the cache is charged to `turn_max_estimated_tokens` in full. OQ-10's interim reading already says so ("the budget is a bound on work requested and not a price"), and this delta makes no figure of the budget depend on the cache.
- The completion count is `usage.output_tokens`. Absent `usage` is reported as unavailable, as today.

**Journal.** `attempts` and `attempt_dispatches` each gain two nullable integer columns for the two figures, beside `usage_prompt` and `usage_completion`, written where those are written. One migration adds them; existing rows are null.

**Wire.** In the `turn` reply, an attempt's `usage` object gains `cache_read_tokens` and `cache_write_tokens`, each present only when the journal holds a value. `hello.features` gains `cache_usage`. No other reply changes, and the TUI shows neither figure in this delta.

## 6. What hits, and what does not

The server matches a request against earlier ones by prefix: the tools, then `system`, then the messages, byte for byte up to a marked block, within the same model and the same account's workspace, while the entry lives. This section says what that gives for the requests the engine builds today. It is a statement about the engine's requests, not a promise about the server; section 9's tests fix the request bytes and no test observes a hit.

**Hits.**

- Within one tool loop. v18: "A loop's requests are built by appending to the one before." Each request of a loop is the one before it, then the model's step, then the results, and the earlier messages are carried over, not rendered again: a tool result keeps the delimiter it was first sent with. With section 3's grouping the bytes before the previous request's tail marker are unchanged, so each step after the first reads what the step before wrote and writes only what was appended. This holds for an author's loop and for any other role's.
- Across requests of one participant that share tools and `system`. The static marker covers them. A referee's requests to one endpoint and model share a system text and reach it on every decision; a participant's first request in each turn shares the role's system text and tools with its last.

**Misses, by construction.**

- A step whose tools differ from the step before: the tools render first, so any change to the array is a change at the start of the prefix. A caller that is limited and sent no definitions, and a step after deferred tools were loaded (v13), read nothing from the cache. This delta does not change when definitions change.
- A request longer than the entry's life after the one before it. The life runs from the start of the request that wrote or read the entry, so a step that generates for longer than five minutes, or a tool that runs that long, expires a `5m` entry. `1h` is there for that, at a higher write price.
- History across turns. `RenderForAuthor` draws a new delimiter for every effect result each time it renders, and a reviewer's history is one block fenced by a delimiter drawn per request, so a conversation whose history holds an effect, and every reviewer's request, differs from the last one at the first fence. Reusing history needs a fenced item to keep its delimiter between requests and needs a marker at the end of history, which the adapter cannot place without being told where history ends. Both touch what a model is sent or the transport contract, and the first is a change to a security mechanism. They are left to a later delta, written with the figures section 5 starts recording.
- Requests to different models, which never share an entry.

**The cost of a write that is not read.** A request with tools that the model answers without calling one has paid the write price on the part of its prompt after the static marker and nothing reads it. At `5m` that is a quarter of the input price on that part, once per loop. The delta accepts it. Whether a loop costs less with the markers depends on how much each step adds: every step pays the write price on what it appends, so a loop of two requests whose second adds several times the first's prompt costs more with them, and a loop of many steps that each add little costs far less. The engine's long loops are of the second kind.

## 7. The probe

The steps of the probe, restated for this dialect. The model listing is a `GET` with no body. Every other step is one or more `POST`s, each with the body of section 3, read as section 4 reads a response.

**Markers in the probe.** Every `POST` of the probe carries a `system` array: the step's own system text where the step has one, and otherwise one block whose text is the single byte `.`. So under `5m` and `1h` every `POST` of the probe carries the static marker, placed by section 3's rule, and under `off` none does. Both requests of the tool-call step carry the tail marker as well, since both carry tools: the first on a `text` block, the second on a `tool_result` block. No request of the probe is sent again without a marker it carried: the retry of a refused forced choice differs from the request before it in `tool_choice` alone. Under `5m` and `1h` the output-bound request, which is the first `POST`, must be answered with a 2xx status: any other answer fails the probe at that step with the server's message in the raw record, and the participant stays unprobed. No rule reads a refusal's message to learn whether the marker caused it.

**What a record attests.** A record attests to the probe's requests that the server answered with a 2xx status and to no other. So a record taken under `5m` or `1h` says the server accepted the static marker on a `system` block at that setting, because the first `POST` was answered 2xx. When `tool_calls` is `yes` it also says the server accepted the tail marker on a `tool_result` block, because v16's rule for `yes` requires the second tool request to be answered and `complete`. A request the server refused, the over-length request and a refused forced choice among them, attests nothing about a marker, and its step's outcome is decided as it is without markers. Two placements are not attested by any record: the static marker on the last tool definition, which section 3 uses only when a request has tools and no `system`, and the tail marker for a participant whose `tool_calls` is not `yes`, who is given no tools and so is never sent one. A server that accepted a marker in the probe and refuses one in an attempt refuses that attempt, which ends by the ordinary classification of a refused request. The record says nothing about whether anything was cached.

- **Models.** `GET {base_url}/models` with section 3's headers and no body.
- **Output bound.** One request with a small bound. The record's `max_tokens_field` is `max_tokens`. The loaded profile's stays empty.
- **System role.** Unchanged in what it asks; the system text is the `system` array.
- **Tool calls.** Two requests, as v16 section 6 has them. The first offers one harmless tool and forces it with `tool_choice: {type: "tool", name}`; a server that refuses a forced choice is asked once more with `tool_choice: {type: "auto"}` and the restriction is recorded. The second is built by section 3's mapping from the first request, the first response's text and calls, and a fixed result for every call; it holds no `thinking` block, forces nothing, and carries the tail marker when `prompt_cache` is not `off`, since it carries tools. The outcomes `yes`, `no` and `unknown` are v16's, with rule 5 for the tool-call status and rule 6 for `complete`.
- **Over-length.** The same marker test. A 400 whose `error.type` is `invalid_request_error` and whose message contains `prompt is too long` is `rejected:context`. Any other refusal is classified by the rule in use. The author has not observed this server's over-length reply; the raw record of the first probe will show it, and a different spelling is an open question to record then, not a reason to guess here.
- **Calibration.** The baseline cannot be empty on this dialect (section 3). The probe sends the baseline OQ-7 names as its second, a `user` message whose content is the single byte `.`, first and only; `bytes_per_token` is `(4096 − 1) / (prompt_tokens − baseline_prompt_tokens)` and the calibration record states that the baseline carried one byte. No empty baseline is sent. Both requests carry the same `system` block, which the subtraction removes. The prompt count is section 5's sum.

A probe does not record whether the cache was hit, and no field is added to the record or the export. Probing at engine start, the rules for metered endpoints and the redacted export are unchanged.

## 8. Admission and the prompt-byte count

The count takes the dialect, as v16 section 7 made it. For `anthropic_messages_v1` it is the sum of:

1. each message's content length, for every role;
2. for each `assistant` message, for each of its calls, the length of the JSON encoding of that call's `tool_use` block as section 3 sends it, `{type, id, name, input}`; zero with no calls;
3. for each `tool` message, the length of its tool-call ID;
4. the length of the JSON encoding of the whole `tools` array as section 3 sends it, each entry `{name, description, input_schema}`, without markers; zero with no definitions.

`message_overhead_tokens` is counted once for every engine message, as on the other dialects, whatever native message section 3 groups it into. v18 section 5 prices an allowance line at 96 bytes "in every rendering of the caller's next request, real or hypothetical", earlier lines included. The engine does something narrower, on both existing dialects, and M11 corrects v18 to it: the 96 bytes stand for the one line that a request not yet built will end with, so that the figure in the line does not depend on the line's own length; every line that is in a request, the newest once written and each earlier one carried forward, is a message or part of one and is counted by its content length under this section, or under v16 section 7 on the other dialects. This dialect does the same. Admission, the reservation, `prompt_bytes` and the ledger all use this section's count, as v20 section 3 requires, and v18's allowance arithmetic uses the 96-byte figure for the line it is about to write and this count for everything already written.

The markers are at most two fixed members of a few tens of bytes and are covered by `request_overhead_tokens`. The same count is used for a participant's attempts, the referee's requests, the admission bound, the reservation, their attachment variants, and v20's `prompt_bytes` and ledger.

## 9. Acceptance

All against a fake server. No test calls a real endpoint.

Roster: `anthropic_messages_v1` loads; with `max_tokens_field` set it is refused; `reasoning_effort` on a participant of such an endpoint, and `referee_reasoning_effort` on such a profile, are refused; `prompt_cache` absent is `5m`; `off`, `5m` and `1h` load and any other value is refused; `prompt_cache` on a profile of either other dialect is refused; changing `prompt_cache` changes the configuration fingerprint and leaves the pair unprobed; a record taken under another dialect does not satisfy the profile.

Nothing changes without the new dialect: for a roster with none, the existing tests that fix request bodies, probe records, fingerprints, prompt-byte counts and manifests pass unchanged, and both existing adapter version strings are unchanged.

Request: the headers are section 3's, the secret is in `x-api-key`, and no `Authorization` header is sent, on an attempt, on each probe step, on the model listing and on the model check; a profile with no `auth` sends no `x-api-key`; `extra_headers` naming `X-Api-Key`, `Anthropic-Version`, `content-type` or `AUTHORIZATION` is refused at roster load; a written `prompt_cache = "5m"` and an absent one give the same fingerprint; the body holds exactly section 3's members with `stream: false` present; two leading `system` messages give two `system` blocks; with no tools `tools` is absent; a `system` message after a `user` message, a first non-system message of role `assistant`, an empty `user` message, an `assistant` message with no content and no calls, and call arguments that are a JSON array or not JSON are each a pre-send failure and nothing is sent; three consecutive `tool` messages and a `user` message give one native `user` message of three `tool_result` blocks and then one `text` block; a `user` message between two `tool` messages still gives the `tool_result` blocks first; an `assistant` message with empty content and two calls gives two `tool_use` blocks and no `text` block; `input` in the HTTP body as sent is the stored arguments byte for byte, for arguments holding insignificant whitespace, an escaped `<`, a `\u` escape and keys out of order; no request holds a `thinking` block, including one built from a conversation whose earlier raw outputs held them.

Markers: under `off` no block has `cache_control`; under `5m` the static marker is `{"type":"ephemeral"}` on the last `system` block, and under `1h` it has `"ttl":"1h"`; with tools and no `system` it is on the last tool definition; with neither there is none; a request with tools has the tail marker on the last block of the last message, whether that block is a `text` or a `tool_result`, and a request without tools has none; no request has more than two.

The appending property: for a request and the request the engine builds from it after a tool step, the second body's `tools` and `system` equal the first's, and the second's native messages, with markers removed, are the first's native messages, each with the same blocks in the same order, followed by new native messages; the same after a second step; and the same when the step's messages end with the allowance line of v18. The comparison is of the ordered blocks, not of the bodies as strings. A `tool` message appended directly after a `user` message is not a continuation and is not part of this test; the grouping test above fixes what it renders.

Response: each of the seven rules and its native-finish string. In particular: calls beside `max_tokens` (truncated, none returned); calls beside `refusal` (refused); `pause_turn`, `stop_sequence`, a null and an unknown `stop_reason` (error, with the `other:` string; a 200-byte value cut to 64, a multibyte character crossing byte 64 cut before it); a `stop_reason` of `unrecognized` gives `other:"unrecognized"`; a block of an unknown type beside a valid verdict is an error with the raw body kept; a `tool_use` block with a missing `id`, an empty `name`, or an `input` that is a string is an error; a `text` block with no `text`, a null or a number is an error and one with an empty string is well formed; `tool_use` with no call and `end_turn` beside a call are errors with their `inconsistent:` strings; a `thinking` block and a `redacted_thinking` block, with any fields, change nothing but the raw output; a response holding only a `thinking` block is `complete` with empty text; text is concatenated across two `text` blocks; a returned call has `Type` equal to `"function"` and arguments equal to the bytes of `input` as sent, whitespace and key order included; a response with one well-formed and one malformed `tool_use` block returns no call and empty text; `end_turn` beside a call returns the call as data with status `error`; a `stop_reason` that is a number or an object gives `other:null`; a credential echoed inside `input` and inside a call's `id` is scrubbed from the returned arguments and the returned `ID`; the reported model and the native finish are returned as sent; with `max_tokens`, one well-formed `text` block and one whose `text` is null, the status is `truncated` and the text is the well-formed block's; arguments the scrub left as something other than a JSON object are a pre-send failure when next sent.

Usage: with all four members the prompt count is the sum of the three input members and the two cache figures are reported; with the cache members absent or null they are zero and reported; with `usage` absent nothing is reported; a `usage` whose counts are `9007199254740993` is reported with exactly those counts; one whose `output_tokens` is `9223372036854775808`, and one whose four members each fit and whose sum does not, is unavailable; a `usage` of `{}`, one without `input_tokens`, and one whose `input_tokens` is negative, a string, `1.5` or `1e3`, or whose cache member is negative or a string, is unavailable: no figure is reported, the status is what it would have been, and the reservation is not reconciled; the budget is charged the sum; the journal's two columns hold the figures for this dialect; for each existing adapter, a response whose details member holds `cached_tokens: 1200` reports a cache-read figure of 1200 and no cache-write figure, the prompt count is the server's `prompt_tokens` or `input_tokens` unchanged, and the journal holds 1200 and null; with the details object absent, null, a string or an array, or holding a null, a string, a negative or a fractional `cached_tokens` or one of `9223372036854775808`, no figure is reported, the attempt's status is what it would have been, and both columns are null; the `turn` reply carries the two members exactly when the journal holds them; `hello.features` holds `cache_usage`.

Contract suite of v3 delta section 1, run for this adapter, including an error body in this dialect's shape for each failure class, a `retry-after` header on a 429 and on a 529, and an echoed credential scrubbed with a count of one.

Probe: the model listing has no body; every `POST` of the probe has a `system` array and carries the static marker under `5m` and `1h` and none under `off`, the first `POST` included; a first `POST` refused for the marker fails the probe at that step and records nothing as `no`; an output-bound request answered 400 under `5m` fails the probe at that step, whatever the message; the retry of a refused forced choice carries the same markers; both tool-call requests carry the tail marker; calibration sends a one-byte baseline and no empty one, records a baseline of one byte, and computes with 4095; the tool-call outcomes of v16 section 9, restated with this dialect's blocks, including a refused forced choice that falls back to `auto` and records the restriction, and a second request that holds no `thinking` block when the first response held one; the record's `max_tokens_field` is `max_tokens`; the over-length reply of section 7 is `rejected:context`.

Admission: the count equals the bytes the adapter sends for the counted parts, checked against a rendered request with three definitions, an assistant message with content and three calls, and their three results; a request holding two earlier allowance lines and a new one is counted with each line's content length; the allowance figure computed before the new line is written prices that one line at 96 bytes and the two earlier ones at their content length, and equals the figure the same arithmetic gives on `chat_completions_v1` for the same messages; a request one byte under the bound is admitted and one byte over refused, with the boundary placed by this dialect's count; the referee's request to an endpoint of this dialect is counted the same way.

Engine: with a participant on such an endpoint whose record says `tool_calls: yes`, a turn with tools runs to a result through at least two tool steps; the fake server sees each later request begin with the one before it as the appending property states, and reports cache figures that reach the journal and the `turn` reply; the referee of such an endpoint decides a call.

## 10. Open points

- O1. Reasoning effort on this dialect. The server takes one (`output_config.effort`) and its default differs by model. This delta sends none, which is what the compatibility layer does today. Extending v16's two fields to a second dialect is a small delta of its own. Author's recommendation: leave it out of this one.
- O2. The default of `prompt_cache`. `5m` is the cheaper write and is enough when a loop's steps start within five minutes of each other. Author's recommendation: `5m`, revisited with section 5's figures.
- O3. `anthropic-version`. The delta pins `2023-06-01`. The server also accepts a later value whose differences are in fields this delta never sends. Author's recommendation: pin the older value; a change is a new adapter version string.
- O4. Carrying `thinking` blocks back. v16 section 5 leaves "opaque items" to a delta written for both dialects together. Until then a participant on this dialect reasons again at each tool step, as every participant does today.
- O5. Charging a cache read to the turn budget. Section 5 charges it in full, as OQ-10's interim reading does. With the markers, a turn that costs a fraction of what it did still ends `incomplete` at the same count, so the limit bounds work and says little about money. The alternative is to charge a cache-read token at a configured fraction. That changes v4 section 4a's reconciliation and the projection at submit, which cannot know what will be read. Author's recommendation: leave it in full here and decide with section 5's figures.
- O6. Tool history without definitions. v5 sends a limited caller a request whose messages hold calls and results and whose `tools` is absent. The author has not observed whether this server accepts that shape, and the probe's second tool request, which carries definitions, does not show it. If the server refuses it, the limited attempt ends as a classified error and the turn with it; no cache is involved. Author's recommendation: do not add a probe request for it here; the first refusal seen is an open question to record then, with the server's message.

## 11. Task shape

A new adapter package beside the two existing ones, sharing authentication plumbing, the scrub, failure classification and server waits. Roughly: the roster value, `prompt_cache`, the reserved header names and their load checks; the fingerprint input; request building with grouping; markers; response mapping; usage, the contract's two figures, the journal columns and the wire members; the contract suite; the probe steps; the third prompt-byte count and its callers, v20's among them; adapter selection where an adapter is constructed; the engine acceptance cases; the protocol document, the README's roster reference and the acceptance ledger. One task has each existing adapter read its cached count; nothing else about either changes.

## 12. Record of review

**Revision 1, December 13, 2026.** 31,316 bytes, SHA-256 `eebc4827…74e65cf5`. Reviewed by Codex and by syndic. Both blocked it.

Codex, two required changes:

| Point | Disposition |
|---|---|
| 1. Calibration's empty baseline cannot be sent on this dialect | Accepted. Section 7, "Calibration": the one-byte baseline of OQ-7, first and only. |
| 2. The append guarantee contradicts the grouping | Accepted. Section 3 defines a continuation and binds the property to it; section 9 tests ordered blocks. |

Codex's optional notes, all taken: a marker location in the first probe request (section 7, "Markers in the probe"); exact argument bytes in the body as sent (sections 4 and 9); malformed details objects and fractional counts for the existing adapters (section 9).

syndic, eight required changes. Its turn ended `incomplete` because one reviewer's verdict named a candidate hash that was not the candidate's; all three reviewers' verdicts were `approve`. The candidate is filed as it stands in the journal.

| Point | Disposition |
|---|---|
| 1. What the probe observes of the markers; the bodyless listing; the calibration baseline | Accepted. Section 7, "Markers in the probe" and "Calibration". |
| 2. Exact argument bytes against the v3 scrub | Accepted. Section 4, "The scrub". |
| 3. Reserved headers and absent authentication | Accepted. Section 3: four reserved names refused at load, `auth` optional, one rule for every request. |
| 4. The native-finish exception is not named | Accepted. M10; section 4 names the encoding as the vocabulary's key. |
| 5. The append guarantee | Accepted, as Codex 2. |
| 6. Valid usage | Accepted. Section 5: usable usage defined; unusable is unavailable. |
| 7. v18's 96-byte price against section 8's count | Accepted as a statement, not a change: section 8 says which figure each is. |
| 8. Returned data under rule 4 | Accepted. Section 4: no call under rules 1 to 4, empty text under rule 4; data under rule 7. |

syndic's optional notes: tool history without definitions is now O6; a non-string `stop_reason` is `other:null`; the fingerprint takes the effective setting; section 1 names the wire additions; section 6's sentence on the cost of a two-request loop is corrected. A lookback limit on wide steps is unverified and not acted on.

**Revision 2, December 13, 2026.** 42,394 bytes, SHA-256 `bc2d3031…0fa49a90`. Reviewed by Codex and by syndic. Both blocked it. Both found Codex's two round 1 changes closed.

| Point | Disposition |
|---|---|
| Codex 1, syndic 3. Counts that cannot be represented | Accepted. Section 5: each count and their sum fit a signed 64-bit integer or usage is unavailable; an existing adapter's cached count that does not fit is absent. The adding of a turn's charges is v4's and is left alone, and said to be. |
| Codex 2, syndic 1. The 96-byte price contradicts v18 as written | Accepted. M11 corrects v18 section 5 to what the engine does; section 8 states it; no count changes. |
| syndic 2. What a record attests about markers | Accepted. Section 7, "What a record attests"; the first `POST` must be answered 2xx. |
| syndic 4, 5, 6. An escaped credential in arguments; a scrubbed model name; a scrubbed finish literal | Met by withdrawing what revision 2 added. Revision 2 said no returned field holds a resolved secret, which v3 does not promise. Section 4 now applies the scrub exactly where the existing adapters do: the model and the native finish are not scrubbed, so points 5 and 6 do not arise, and the escaped spelling of point 4 is named as outside the scrub on all three dialects. |
| syndic 7. Partial text beside a malformed block under rules 1 to 3 | Accepted. Section 4, "Text": well-formed blocks only. |

Optional notes taken: the record's summary of rule 4; counts above 2^53 in fixtures; `off` asks for no entry; the order of cut and encoding in `other:`. O6 stays open by the operator's leave.

