# v16 delta: the Responses dialect

Revision 5, DRAFT, dated December 1, 2026. Author: Fable. Not approved, not hash-bound. Revisions 1 and 2 were reviewed and blocked, and revision 3 (33,956 bytes, SHA-256 `4c6f67d031019b9bd7abadf2dc1f54c6d13ca548b8aa5a0d9d388bcb0abe7d6e`) was approved by Codex; revision 4 added one thing by the operator's direction, the reasoning effort, and was blocked on one point, which revision 5 answers. Section 11 lists what changed. It builds on the v3 delta (the transport contract and the endpoint profile), the v4 delta (model identity on this route, the configuration fingerprint, the run manifest), the v5 delta (tools, the tool-call probe step, tool steps, admission with tools) and v5's section 1a (probing at engine start). It answers OQ-15.

## 0. Why

Observed on December 1, 2026, against `https://api.openai.com/v1` (OQ-15 has the full list): a Chat Completions request that carries a function tool is refused with status 400 for the endpoint's current models, among them `gpt-6.2-sol`, `gpt-6.2-astra` and `gpt-6.1-terra`. The message names the remedy: "To use function tools, use /v1/responses or set reasoning_effort to 'none'." For `gpt-6.2-sol`, `gpt-6.2-astra`, `gpt-6-astra` and `gpt-6.1-sol` the second remedy is itself refused.

The design has one dialect, and v5 put tools in it. So the probe records `tool_calls: unknown` for these models, `submit` refuses every preset that gives one of them tools, and no roster setting changes that. The engine is doing what v5 says. What is missing is a dialect this server gives tools through.

This delta adds that dialect and, for it alone, one request setting: the reasoning effort (section 2). It does not change the transport contract or the journal. It changes the engine in one place: the prompt-byte count takes the dialect as a parameter (section 7). The run manifest keeps its form and, for this dialect only, records the effort (section 8). A participant on the new dialect keeps none of its reasoning between the steps of a tool loop, as no participant does today; section 5 states what else the mapping drops.

## 1. Clauses changed

- R1. v3 delta section 2, "Endpoint profile fields": `dialect` gains a second value, `responses_v1` (section 2).
- R2. v3 delta section 2, "Dialect subset used by the alpha", and v3 addendum section 3, which puts "Responses, tools, images, and server-managed conversations" outside the HTTP adapter: a second subset is defined for `responses_v1` (section 3). Server-managed conversations stay outside it.
- R3. v5 section 6, "Who executes": "The dialect is Chat Completions `tools`, `tool_calls` and `role: "tool"`" becomes true of `chat_completions_v1` only; section 3 gives the other dialect's spelling of the same three things.
- R4. v5 section 6, "Tool steps are results": "the dialect's tool-call finish" is defined for `responses_v1` (section 4).
- R5. v5 section 6, "Probe", and v3 delta section 2's list of what the probe records: restated for `responses_v1`, with one added request (section 6).
- R6. v5 section 6, "Admission with tools", and v4 section 4a: "the rendered request" is the request as the endpoint's dialect renders it (section 7).
- R8. v4 section 1, "OQ-2, optional request parameters": "the alpha sends none, the endpoint profile has no field for them, and the probe does not test for them. Adding them is a later addendum with its own probe item." For `responses_v1` this delta adds one, the reasoning effort, set in the roster (section 2), sent in every request (section 3) and tested by the probe by being part of every probe request (section 6). v3 delta section 2 says optional parameters "are sent only when the profile enables them and the probe confirmed acceptance". Here the roster enables it, on a participant or on a profile, and enables it by default at `high`; and the probe confirms it, because a participant is dispatched to only on a probe record taken at its effort (section 2), and that record exists only if the server accepted the effort in the probe's requests. Chat Completions still sends none.
- R7. v3 delta section 1, "the transport's native finish reason preserved as data", and section 2, "the finish-reason vocabulary observed and its mapping to normalized status": this dialect has no finish-reason field, and section 4 says what is preserved and recorded in its place. This is an exception to those clauses, recorded here, not a reading of them.

With no endpoint whose profile names `responses_v1`, nothing changes: given the same inputs, clock and generated identifiers, the same requests are sent, and the same probe records, configuration fingerprints, prompt-byte counts, candidate hashes and run manifests are built, byte for byte. The Chat Completions adapter keeps its version string, `openai-v2`, and the fingerprint keeps its serialization.

## 2. Configuration

`dialect` takes `chat_completions_v1` or `responses_v1`. Any other value is refused at roster load, as today. An absent `dialect` stays an error, as today.

- One dialect per profile. A profile names the dialect every request to that endpoint uses: every participant's attempts, the probe, and the endpoint's referee. An operator who wants both dialects of one server writes two profiles with different names. The probe does not choose a dialect and the adapter never falls back from one to the other; that would be a changed route to recover from an error, which v3 delta section 1 forbids.
- `max_tokens_field` has no meaning under `responses_v1`, where one field bounds output (section 3). A profile that names `responses_v1` and sets `max_tokens_field` is refused at roster load.
- `referee_reasoning_effort` is a new profile field, valid only under `responses_v1` (below).
- Every other profile field keeps its meaning. Routing policy, `declared_billing`, `spending_control`, `models`, `referee_model`, `referee_endpoint`, `tokens_per_byte_max` and `bad_gateway` apply unchanged.

**Reasoning effort.** Operator direction, December 1, 2026: the roster can set a reasoning effort, and it defaults to `high`.

- A participant gains `reasoning_effort`. An endpoint profile gains `referee_reasoning_effort`, which is the effort of every referee request that executes on that endpoint (below). Each takes one of `unset`, `none`, `minimal`, `low`, `medium`, `high`, `xhigh`, `max`; any other value is refused at roster load. Each defaults to `high` when absent.
- `unset` means the request carries no reasoning setting and the server's default applies. It is there for a server or a model that refuses the field.
- The roster's set of values is the adapter's, not a claim about any server. Whether a given model accepts a given value is for the probe to find (section 6); the December 1 observations include a model that refuses `none`.
- Both fields are valid only where the dialect is `responses_v1`: a participant whose endpoint is `chat_completions_v1` and that sets `reasoning_effort`, and a `chat_completions_v1` profile that sets `referee_reasoning_effort`, are refused at roster load. On that dialect nothing is sent and nothing defaults.

**Where a referee executes.** A profile names a referee with `referee_model`, and may send it elsewhere with `referee_endpoint`. The endpoint a referee executes on is `referee_endpoint` when the naming profile sets one, and the naming profile itself otherwise. The effort of a referee request is the `referee_reasoning_effort` of the endpoint it executes on, never of the profile that named it:

- a `chat_completions_v1` profile whose referee executes on a `responses_v1` endpoint: the referee's requests carry the executing endpoint's `referee_reasoning_effort`. The naming profile cannot set the field and does not need to;
- a `responses_v1` profile whose referee executes on a `chat_completions_v1` endpoint: the referee's requests carry no effort. The naming profile's `referee_reasoning_effort`, set or defaulted, has no effect on them;
- two profiles that send the same referee model to one endpoint: one referee, one effort, the executing endpoint's.

**One effort per executing endpoint and model.** A probe record is evidence about an endpoint, a model and, on this dialect, an effort. So for every pair of a `responses_v1` endpoint and a model, the roster must resolve to exactly one effective effort. The contributions to a pair are: the effective `reasoning_effort` of every participant on that endpoint with that model; and, when any profile's referee executes on that endpoint with that model, that endpoint's effective `referee_reasoning_effort`. If the contributions to a pair differ, the roster is refused at load, naming the pair and every contributor. Different models on one endpoint may have different efforts. An operator who wants one model at two efforts on one server writes two profiles.

The resolved effort of a pair is the only effort used for it, everywhere: in a participant's requests and a referee's, in the probe at engine start and in `syndic probe`, in the configuration fingerprint when a record is written and when it is matched, and in the run manifest. It is resolved from the roster alone. It never depends on which participant's adapter the engine happens to reuse for a referee, nor on the order of the roster. A pair the roster names no participant and no referee for, which `syndic probe` can still be asked to probe, has the default, `high`.

A probe record is bound to the dialect it was taken in, and on this dialect to the effort it was taken at: for a `responses_v1` profile the configuration fingerprint's input gains the pair's resolved effort beside the model, so a changed effort leaves the pair unprobed until probed again. For a `chat_completions_v1` profile the fingerprint's input is unchanged. The configuration fingerprint of v4 already covers `dialect`, so a record taken under one dialect does not match a profile changed to the other, and the participant is unprobed until probed again. Records taken under `responses_v1` carry their own adapter version string, distinct from the Chat Completions adapter's.

## 3. The request

`POST {base_url}/responses`. The body holds exactly:

- `model`: the participant's model.
- `input`: the engine's message array, as items (below).
- `max_output_tokens`: the attempt's output bound.
- `store: false` and `stream: false`, always, both written out.
- `reasoning`: `{effort: <value>}`, the resolved effort of the request's endpoint and model (section 2). Absent when that effort is `unset`.
- `tools`: only when the attempt has tools. Each is `{type: "function", name, description, parameters, strict: false}`. `strict: false` is written out because the documented default is to attempt strict validation when a schema allows it; the engine validates arguments itself (v5, "Tool steps are results") and the two dialects should hand a model the same contract.

Nothing else is sent. In particular: no `instructions`, no `previous_response_id`, no `conversation`, no `include`, no `reasoning` field other than `effort`, no `truncation`, no `parallel_tool_calls`, no `background`, and no `tool_choice` outside the probe. The engine's messages are the whole conversation on every request; the call is stateless, as v3 delta section 1 requires.

`store: false` is a request. The engine cannot check that a server kept nothing, and does not claim it. It is a declaration of the same kind as the routing policy's.

**Messages to items.** In the engine's order:

- a `system` message becomes `{role: "system", content}`;
- a `user` message becomes `{role: "user", content}`;
- an `assistant` message with no tool calls becomes `{role: "assistant", content}`;
- an `assistant` message with tool calls becomes, when its content is not empty, `{role: "assistant", content}`, and then one `{type: "function_call", call_id, name, arguments}` per call, in the order the calls were returned. `call_id` is the engine's tool-call ID, which is the `call_id` the server returned (section 4);
- a `tool` message becomes `{type: "function_call_output", call_id, output}`, `call_id` being the message's tool-call ID and `output` its content.

No item carries an `id` or a `status`. No `reasoning` item is ever sent (section 5).

**The output bound.** The server documents a minimum of 16 for `max_output_tokens`. An attempt whose bound is below 16 is not sent and ends as a pre-send failure, the same as any request the adapter cannot build. The bound counts the model's reasoning as well as its visible output, as it does on Chat Completions. A higher effort can spend more of the bound on reasoning, so an output bound that suits one effort may truncate at another; that shows as `truncated` results (section 4), and the remedy is the roster's output bounds, as today.

## 4. The response

A non-2xx status, a body that does not parse, and a body that parses but has no string `status` or no `output` array are handled as the Chat Completions adapter handles a non-2xx status, an unparsable body and a body with no choices. Failure classification, server waits, quota handling and `bad_gateway` are unchanged; they read the HTTP status, the headers and the error body's `code`, `type` and `message`, which this dialect spells the same way.

For a 2xx body, the adapter reads the top-level `status`, `incomplete_details.reason`, the `output` array, `model` and `usage`.

**Text.** The concatenation, in order, of the `text` of every `output_text` part of every `message` item in `output`.

**Tool calls.** One per `function_call` item, in order. The contract object is filled completely: `ID` is the item's `call_id`, `Type` is the literal `"function"` whatever the item's own `type` says, `Function.Name` is `name`, and `Function.Arguments` is `arguments`, a JSON string, passed on unparsed. The engine and the execution referee both refuse a call whose `Type` is not `"function"`, so the wire value `function_call` must not be copied.

**What the adapter recognizes.** Three item types: `message`, `function_call` and `reasoning`. Two content-part types inside a `message`: `output_text` and `refusal`. Every item must be a JSON object with a string `type`; an item that is not is of an unrecognized type.

- A `message` is well formed when its own `status`, if present, is `completed`, and it has a `content` array every element of which is an object with a string `type`. A part of type `output_text` is well formed when it has a `text` that is a string, and a part of type `refusal` when it has a `refusal` that is a string. An empty string is a string. A missing field, a null and a value of any other type are not. A `message` with a part that is not well formed is not well formed.
- A `function_call` is well formed when its own `status`, if present, is `completed`, and `call_id`, `name` and `arguments` are non-empty strings (`arguments` may be `"{}"`).
- A `reasoning` item is recognized by its `type` alone. Nothing else in it is examined: not its `status`, not its fields. It is always well formed.

A `reasoning` item is the only thing the adapter passes over: it takes no part in the mapping and stays in the raw output. Nothing else is passed over. An item or content part of a type the adapter does not recognize may be a call or another action the engine would have to act on or refuse, and the engine cannot refuse what the adapter dropped; so it is an error (rule 4).

**Normalized status.** First match wins:

1. `status` is `incomplete` and the reason is `max_output_tokens`: `truncated`.
2. `status` is `incomplete` and the reason is `content_filter`: `refused`.
3. `status` is anything but `completed`: `error`. This covers `failed`, `cancelled`, `queued`, `in_progress`, an `incomplete` with any other reason or none, and a value the adapter does not know.
4. `status` is `completed` and `output` holds an item of an unrecognized type, a `message` holding a part of an unrecognized type, or a recognized item that is not well formed: `error`.
5. `status` is `completed` and any `message` item holds a `refusal` part: `refused`.
6. `status` is `completed` and `output` holds at least one `function_call` item: the tool-call status.
7. `status` is `completed`: `complete`. A response with no `message` item and no call, for instance one holding only a `reasoning` item, is `complete` with empty text, and is treated as an empty answer is today.

Rule 4 is decided over the whole `output` array before rules 5 to 7 are considered, so a part or item that is not well formed makes the response an error even when another part holds a valid verdict, a refusal or a call. Under rules 1 to 3 the items are not checked, no text is extracted beyond what is well formed, and no call is returned.

**The tool-call finish.** For v5's "Tool steps are results", this dialect's tool-call finish is rule 6. A response that carries calls under any other rule is not a tool step and nothing in it is executed: calls beside `incomplete:max_output_tokens` are a truncated result, calls beside `incomplete:content_filter` or beside a refusal part are a refusal, calls beside any other `incomplete` reason are an error, and a call item that is not well formed makes the whole response an error. This is what v5 requires of the other dialect.

**Native finish.** This dialect has no finish-reason field (R7). The adapter preserves, as the native finish, an encoding of the native fields that decided the status. It is named as the adapter's encoding, not as a server field; the fields themselves are in the raw output. The encoding is one of six literals the adapter writes itself, or a string in a namespace reserved for everything else:

- under rule 1, `incomplete:max_output_tokens`;
- under rule 2, `incomplete:content_filter`;
- under rule 4, `completed:unrecognized`;
- under rule 5, `completed:refusal`;
- under rule 6, `completed:function_call`;
- under rule 7, `completed`;
- under rule 3, `other:` followed by the JSON encoding of a two-element array, the `status` and the `incomplete_details.reason`, the reason being `null` when absent or not a string: `other:["failed",null]`, `other:["incomplete","max_messages"]`. Each of the two strings is cut to its first 64 bytes, at a character boundary, before encoding.

No server value is ever concatenated into a literal. A literal is written only by the rule it belongs to, and no literal begins with `other:`, so a server `status` that happens to equal a literal, `completed:function_call` say, or `incomplete:max_output_tokens` with no reason, is encoded under rule 3 as `other:["completed:function_call",null]` and cannot be mistaken for it. Every `other:` string maps to `error`, so cutting a long value cannot make one string map to two statuses.

Each string therefore maps to one normalized status. The probe's finish vocabulary, in the capability record and in the export, is keyed by these strings, so observing a plain completion, a refusal and a tool step in one probe records three entries and none overwrites another.

**Reported model and identity.** `model` is the reported model. Identity is `unknown` and the name is matched, exactly as v4 section 1 settled for Chat Completions.

**Usage.** `usage.input_tokens` is the prompt count and `usage.output_tokens` the completion count. Absent usage is reported as unavailable.

**Raw output.** The response body, with the secret scrub and nothing else, as v3 delta section 1 requires. A response on this dialect usually carries one or more `reasoning` items holding an `encrypted_content` string of some thousands of bytes, so raw output is larger than on Chat Completions for the same answer. OQ-11's interim rule already governs how such a string is drawn in the transcript tab; this delta does not change it. Raw output is not sent to any participant and is not counted by the budget check, so nothing else changes.

## 5. What a participant keeps between tool steps, and what the mapping drops

Between tool steps, nothing but the messages. The server returns, beside the calls of a tool step, `reasoning` items that only it can read, and documents that they should be sent back with the tool results. The adapter does not send them back. Each request of a tool loop therefore carries the conversation, the calls and their results, and none of the model's earlier reasoning; the model reasons again from those.

In that one respect this is the position of every participant today: on Chat Completions no reasoning is returned at all, so there is nothing to send back. It is not a claim that the two dialects behave alike.

The mapping of sections 3 and 4 drops more than reasoning:

- **Message boundaries and order.** A response may hold several `message` items, and text and calls in any order. The adapter returns one text and one list of calls, and the next request renders them as one assistant message followed by the calls. Text that came after a call is sent back before it.
- **`phase`.** A `message` item may carry a `phase` that tells commentary from a final answer. The adapter does not read it and never sends it back. The server's reference warns that dropping it on replay can degrade a model's performance.
- **Item identifiers and statuses.** Not sent back (section 3).

Where section 6's probe has shown that a model continues a tool loop without its reasoning, the consequences that remain are of quality and cost: a model may repeat reasoning it has already done at every tool step, which costs output tokens and time, and it may do worse on a long tool loop than it would with its reasoning and phases replayed. This delta does not measure that. Where the probe has not shown it, the consequence is of protocol: the server may refuse the continuation, and the participant cannot be given tools (section 6). The later delta that carries opaque items is where both are repaired.

Observed on December 1, 2026, by the author and not repeatable by a reviewer: a two-request tool loop against `gpt-6.2-sol`, whose first response held a `reasoning` item of 2,828 encrypted bytes and one call, completed when the second request held the call and its result and no `reasoning` item. That is one model on one day, and it shows that the server accepted the request, not that the answer was as good. Section 6's probe checks continuation per model; when a probe's first response happens to hold no `reasoning` item, the probe shows that a tool loop continues and does not show that the server accepts a history from which a returned item was removed.

Sending such items back, to the participant that produced them and to no other, needs a place for them in the engine's messages, the journal and the content store. That is a separate delta, and it should be written once for this dialect and for Anthropic's native Messages dialect together.

## 6. The probe

The steps of the Chat Completions probe, restated for this dialect. Each sends the body of section 3 and reads the response as section 4 does.

Every probe request to `/responses` carries the same `reasoning` field an attempt would: the resolved effort of the endpoint and model being probed (section 2), or nothing under `unset`. That is the probe item R8 asks for. A server that refuses the value refuses the probe's first request, the probe fails at that step with the server's message in the raw record, and the participant stays unprobed; nothing is retried at another effort. The adapter chooses each step's output bound with room for reasoning at the effort in use; a step whose response is `truncated` where the step needed a completion is inconclusive, as it is today, and never a negative finding.

- **Models.** `GET {base_url}/models`, unchanged.
- **Output bound.** One request with a small bound. There is one field, so there is no field to discover. The record's `max_tokens_field` is `max_output_tokens`.
- **System role.** Unchanged in what it asks; the system text is a `system` item.
- **Tool calls.** Two requests where the other dialect has one.
  - The first offers one harmless tool and forces it: `tool_choice: {type: "function", name}`. A server that refuses a forced choice is asked once more with `tool_choice: "auto"`, and the restriction is recorded, as today.
  - The second is sent only when the first response normalized to the tool-call status (rule 6), reported the expected model, and held a call to the offered tool. It is built by section 3's mapping, exactly as an ordinary attempt's next request is: the first request's input, the assistant text if the first response had any, one `function_call` item for every call the first response returned, in order, and one `function_call_output` item with a fixed result for every one of those calls, in order. It holds no `reasoning` item and forces nothing.
  - `tool_calls` is `yes` only when the second response normalizes to `complete` (rule 7) and reports the expected model.
  - `tool_calls` is `no` only when a forced first request normalized to `complete` (rule 7) without a call to the offered tool and reported the expected model: the server accepted the forced choice and that model did not call.
  - `tool_calls` is `unknown` in every other case. That includes a first response that is truncated, refused, an error or malformed; a first response that reports no model or a model other than the expected one, whatever else it holds; a first response under `tool_choice: "auto"` without the call; and a second response that is anything but `complete`, whether refused at the HTTP level, `completed` with a refusal part, truncated or an error. A server that will not continue a tool loop without the reasoning it returned cannot be given tools by this delta, and `no_tool_calls:<id>` is the right refusal for it.
  - Both requests' raw steps are kept in the raw record. Whether the first response held a `reasoning` item is visible there and nowhere else; no field is added to the record or the export for it (section 5 states what that leaves unshown).
- **Over-length.** The same marker test. `truncation` is never sent. The classification rule is the one in use, applied to this dialect's error body.
- **Calibration.** Unchanged in method; token counts are read from `usage.input_tokens`.

Probing at engine start (v5 section 1a), the rules for metered endpoints, and the redacted export are unchanged. No field is added to the record or the export. Two existing fields hold this dialect's values: `max_tokens_field` holds `max_output_tokens`, and the finish vocabulary is keyed by section 4's encoding. The loaded profile is never changed by a probe result; a `responses_v1` profile's own `max_tokens_field` stays empty.

## 7. Admission and the prompt-byte count

v5's "Admission with tools" computes the admission bound and the reservation "over the rendered request". As built, the count is written in terms of the Chat Completions rendering: the JSON of an assistant message's `tool_calls` array and of the `tools` array, as that adapter sends them. The other dialect renders both differently. A tool definition is two bytes longer (no `function` wrapper, and `strict: false` added), and an assistant message with calls becomes several items. So the count must follow the dialect, or the bound is computed over a request that is not the one sent.

The prompt-byte count takes the endpoint's dialect as a parameter, as it already takes that endpoint's `tokens_per_byte_max`, `bytes_per_token` and overheads. For `chat_completions_v1` it is the count as built, unchanged. For `responses_v1` it is the sum of:

1. each message's content length, for every role;
2. for each `assistant` message, for each of its calls, the length of the JSON encoding of that call's `function_call` item as section 3 sends it, `{type, call_id, name, arguments}`; zero with no calls;
3. for each `tool` message, the length of its tool-call ID;
4. the length of the JSON encoding of the whole `tools` array as section 3 sends it, each entry `{type, name, description, parameters, strict}`; zero with no definitions.

The encoding is the one the adapter uses. As in the other dialect, the JSON framing of a message object is not counted in bytes and is covered by the declared overheads: `message_overhead_tokens` is counted once for every engine message, including a `tool` message, whose `function_call_output` framing it covers. A `function_call` item needs no overhead of its own, because item 2 counts the whole item, keys and punctuation included. An assistant message with content and calls is therefore one overhead, its content, and each call item in full.

The `reasoning` field is a few tens of bytes of fixed request framing and is covered by `request_overhead_tokens`, like the rest of the body's framing.

The declared overheads are the operator's, as today. This delta does not claim they are sufficient for either dialect; it claims that everything the request carries beyond message framing is counted from the bytes the adapter sends.

The same count, with the dialect of the endpoint the request goes to, is used for a participant's attempts, for the referee's requests (the dialect of `referee_endpoint` when one is named), and for both the admission bound and the reservation, including the variants of each that add an attachment's projected bytes.

## 8. What does not change

- `cancel` and `usage()`. A cancelled attempt closes its connection. The server's response-cancel operation is for background responses, which this delta never requests, so cancellation stays unobserved.
- The referee. Its requests go to its endpoint in that endpoint's dialect, through the same adapter operations.
- The engine's protocol does not branch on the dialect: dispatch, the result gate, tool steps, verdicts and the journal read the contract's normalized status and fields, and nothing there reads a native finish string. The dialect reaches the engine in two places only: where it chooses an adapter per endpoint from the profile, once, and as a parameter of the prompt-byte count (section 7).
- Streaming, images, hosted tools, server-side conversation state, and every reasoning setting other than the effort (a reasoning summary among them) stay out of scope.
- The run manifest records the resolved effort of each participant on a `responses_v1` endpoint and of each referee that executes on one. Its form is unchanged, and for a roster without the dialect its content is unchanged.

## 9. Acceptance

All against a fake server. No test calls a real endpoint.

Roster: `responses_v1` loads; an unknown dialect is refused; `responses_v1` with `max_tokens_field` set is refused.

Reasoning effort: absent, a participant's effective effort is `high` and so is the referee's; each of the eight values loads and any other is refused; `reasoning_effort` on a participant of a `chat_completions_v1` endpoint is refused, and so is `referee_reasoning_effort` on such a profile; two participants on one `responses_v1` endpoint with one model and different efforts are refused, as are a participant and a referee executing on that endpoint with one model and different efforts, and the same two with equal efforts load; two models on one endpoint with different efforts load; a `chat_completions_v1` profile whose referee executes on a `responses_v1` endpoint sends that endpoint's `referee_reasoning_effort`; a `responses_v1` profile whose referee executes on a `chat_completions_v1` endpoint sends no reasoning field, whatever its own `referee_reasoning_effort`; two profiles sending one referee model to one `responses_v1` endpoint resolve to one effort, and a participant on that endpoint with that model and another effort is refused naming all three; the effort of a referee request is the same whichever participant's adapter is reused for it and whatever the roster's order; `syndic probe` and the probe at engine start use the resolved effort, and for a pair the roster does not name use `high`; a record written at one resolved effort is not matched at another; a request carries `reasoning: {effort}` with the effective value, a referee request carries the referee's, and under `unset` the body has no `reasoning` key; no request to a `chat_completions_v1` endpoint carries a reasoning field; every probe request carries the field; a probe whose first request is refused for the effort value fails at that step and records nothing as `no`; changing a participant's effort changes its configuration fingerprint and leaves it unprobed, and the manifest records the effective effort.

Nothing changes without the new dialect: for a roster with only `chat_completions_v1` endpoints, the existing tests that fix request bodies, probe records, configuration fingerprints, prompt-byte counts and run manifests pass unchanged, and the Chat Completions adapter's version string is still `openai-v2`.

Request: the body holds exactly the fields of section 3, with `store: false` and `stream: false` present; with no tools, `tools` is absent; each message kind produces the items of section 3 in order; an assistant message with empty content and two calls produces two `function_call` items and no message item; no request holds a `reasoning` item, an `id`, a `status`, `previous_response_id` or `include`, including a request built from a conversation whose earlier raw outputs held `reasoning` items; a bound below 16 is not sent.

Response: each of the seven status rules and its native-finish string. In particular: calls beside `incomplete:max_output_tokens` (truncated, no calls returned), calls beside `incomplete:content_filter` (refused), calls beside an unknown `incomplete` reason (error), calls beside a refusal part (refused), an unknown `status` (error); verdict text beside an item of an unrecognized type is an error and not a completion, with the raw body kept; a `message` holding a part of an unrecognized type is an error; a `function_call` item missing `call_id`, with a non-string `arguments`, or with its own `status` of `in_progress` is an error; a `message` with one part holding a valid verdict and another part `{"type":"output_text"}` with no `text`, a null `text`, or a numeric `text` is an error, and so is the same malformed part beside a well-formed call, and a `refusal` part with no `refusal` string; an `output_text` part whose `text` is the empty string is well formed; a `reasoning` item with a `status` of `in_progress`, or with unexpected fields, changes nothing; a response holding only a `reasoning` item is `complete` with empty text. The native-finish strings: each literal from its rule; `status: "failed"` gives `other:["failed",null]`; a `status` of `incomplete:max_output_tokens` with no reason, and a `status` of `completed:function_call`, each give an `other:` string and `error`, not the literal; a `status` of 200 bytes is cut to 64; a `status` with a multibyte character crossing byte 64 is cut before that character; a `status` holding a quotation mark and a backslash is escaped as JSON and round-trips; two statuses that share their first 64 bytes give one string, mapped to `error`. A returned call's contract object has `Type` equal to `"function"`, `ID` equal to the item's `call_id`, and the nested name and arguments. Text is concatenated across two message items; a `reasoning` item beside a message changes nothing but the raw output; `usage` is mapped, and absent usage reported unavailable; a reported model that differs from the manifest fails the result as today.

Contract suite of v3 delta section 1, run for this adapter: success, timeout, malformed body, truncated body, each non-complete status, auth failure, 5xx, connection reset mid-body, identity mismatch, and an echoed credential scrubbed with a count of one.

Probe: `tool_calls` is `yes` only when the second response is `complete` with the expected model; a second response refused with a 4xx gives `unknown`; a second response that is 2xx and `completed` with a refusal part gives `unknown`; a truncated first response gives `unknown`; a forced first request answered `complete` without the call gives `no`; an `auto` first request answered without the call gives `unknown`; a refused forced choice falls back to `auto` and records the restriction; a first response with two calls is continued with two `function_call` items and two `function_call_output` items in order, and with its assistant text when it had any; the second request holds no `reasoning` item when the first response held one; a forced first request answered `complete` without the call by a response that reports another model, or no model, gives `unknown` and not `no`; one probe that observes a plain completion, a refusal and a tool step records three finish-vocabulary entries, in the record and in the export; a probe that observes `incomplete:max_output_tokens` from rule 1 and a server `status` literally equal to that string records two entries, mapped to `truncated` and `error`, and neither overwrites the other; over-length refused with `context_length_exceeded` is `rejected:context`; the record's `max_tokens_field` is `max_output_tokens` and the loaded profile's is still empty; a record taken under one dialect does not satisfy a profile changed to the other.

Admission: for `responses_v1`, the count equals the bytes the adapter sends for the counted parts, checked against a rendered request with three tool definitions, an assistant message with content and three calls, and their three results; a request one byte under the admission bound is admitted and one byte over is refused, with the boundary placed by the `responses_v1` count and not by the Chat Completions count (the two differ by two bytes per definition); the reservation uses the same count; the referee's request to a `responses_v1` endpoint is counted the same way, including when `referee_endpoint` names an endpoint of the other dialect; the attachment variants of the bound and the estimate use the same count.

Engine: with a participant on a `responses_v1` endpoint whose record says `tool_calls: yes`, a review turn with tools runs to a result through at least one tool step in which a permitted call is actually executed and its result appears in the next request as a `function_call_output` item; with a record that says `unknown`, `submit` refuses with `no_tool_calls:<id>`; the referee of a `responses_v1` endpoint decides a call.

## 10. Open points

- O1, closed by the operator on December 1, 2026: the roster can set a reasoning effort, defaulting to `high` (section 2).
- O2, closed in review: `strict: false` is written out (section 3).
- O3, closed in review: a second probe request that does not come back `complete` gives `unknown` (section 6).

## 11. Disposition of review

Revision 1, reviewed by Codex on December 1, 2026: blocked, six required changes.

| Item | Disposition |
|---|---|
| 1. Budget accounting for the new representation | Accepted. New section 7 and R6: the prompt-byte count takes the dialect and counts what this dialect sends; Chat Completions accounting is unchanged; boundary cases with several definitions and calls, and the referee path, are in section 9. Section 0 and section 8 no longer say the engine is untouched. |
| 2. `ToolCall.Type` | Accepted. Section 4, "Tool calls", states the whole contract object, with `Type` the literal `"function"`; section 9 asserts it and executes a permitted call. |
| 3. The two-request probe rule | Accepted. Section 6: the second response must normalize to `complete` with the expected model; `no` is reserved for a forced first request that completes without the call; the continuation uses section 3's mapping and answers every call; tests for a 2xx refusal, a truncated first response and several calls. O3 stays `unknown`. Section 5 says what a probe without a returned `reasoning` item does not show. |
| 4. Finish-vocabulary collision | Accepted. Section 4, "Native finish": the encoding carries a discriminator, so each string maps to one status; it is named as the adapter's encoding; R7 records the exception to v3; section 9 tests three outcomes in one probe. |
| 5. Ignored output | Accepted. Section 4: only `reasoning` is passed over; an unrecognized item or part type, a malformed recognized item and an unfinished call item are errors (rule 4); the prose on calls beside `incomplete` now follows the table. |
| 6. What else the mapping drops | Accepted. Section 5 lists message boundaries and order, `phase`, and identifiers, and states the possible cost in quality, time and repeated reasoning. S2 is unchanged. |

Revision 2, reviewed by Codex on December 1, 2026: blocked, three required changes. Items 1, 2 and 6 of revision 1 were found satisfied; items 3, 4 and 5 partial.

| Item | Disposition |
|---|---|
| 1. Malformed recognized content; the `reasoning` exception | Accepted. Section 4, "What the adapter recognizes": every part must be an object with a string type, `output_text.text` and `refusal.refusal` must be strings, an empty string is a string; rule 4 is decided over the whole array before rules 5 to 7; a `reasoning` item is recognized by type alone and nothing else in it is examined. Acceptance cases added. |
| 2. Native-finish encoding for unknown statuses | Accepted. Section 4, "Native finish": six literals written only by their rules, and an `other:` namespace holding a JSON array of the status and reason, cut to 64 bytes each; no server value is concatenated into a literal. Acceptance cases added, including a status that equals a literal. |
| 3. The `no` outcome and the reported model | Accepted. Section 6: `no` requires the expected model; a missing or different model gives `unknown`. Both cases are in section 9. |

Revision 3, reviewed by Codex on December 1, 2026: approved, no required changes. Its optional note on the native-finish encoding is taken: section 9 gains cases for a character crossing byte 64, JSON escaping, and two long values sharing a prefix.

Revision 4, reviewed by Codex on December 1, 2026: blocked, one required change. The response mapping approved in revision 3 was found unchanged.

| Item | Disposition |
|---|---|
| 1. Referee effort when `referee_endpoint` is set | Accepted. Section 2, "Where a referee executes" and "One effort per executing endpoint and model": the executing endpoint supplies the referee's effort; one resolved effort per executing endpoint and model, with every participant and every referee executing there contributing; the resolved value is used for requests, both probes, the fingerprint and the manifest, and does not depend on adapter reuse or roster order. Sections 3, 6 and 8 name the resolved effort. Acceptance cases for both mixed-dialect directions, shared referee identities and different models on one endpoint are in section 9. |

Optional notes taken from revision 4's review: R8 reconciles v3's "the profile enables them" with a participant-level setting and a default; section 0 no longer says the manifest is untouched; section 3 says a higher effort can spend more; section 12 names fingerprint and manifest plumbing.

Revision 4 itself was not a response to review. The operator decided O1 after revision 3 was approved: the reasoning effort is settable and defaults to `high`. What that adds: R8 in section 1; "Reasoning effort" and the fingerprint sentence in section 2; the `reasoning` field in section 3 and the sentence on output bounds; the second paragraph of section 6; one sentence of section 7; two bullets of section 8; the "Reasoning effort" paragraph of section 9. Nothing else changed from the approved revision 3 except the cases named in the paragraph above and this section.

Optional notes taken from revision 2's review: section 5 no longer says the consequences are categorically not of protocol; section 7 names the attachment variants of the bound and the estimate.

Optional notes taken from revision 1's review: "byte for byte" is qualified and the existing adapter version and fingerprint serialization are named as preserved (section 1); section 9 tests more than fingerprint stability; the loaded profile is not changed by a probe result (section 6).

## 12. Task shape

A new adapter package beside the existing one, sharing the parts that do not depend on the body's shape (authentication, the scrub, failure classification, server waits, quota). Roughly: the roster change, the two effort fields, effort resolution and its load checks; the fingerprint's and the manifest's effort; request building; response mapping; the contract suite; five probe steps; the prompt-byte count's second rendering and its callers; adapter selection at the two places an adapter is constructed; the engine acceptance cases. No task changes the Chat Completions adapter's behaviour.
