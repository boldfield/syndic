# v13 delta: MCP tools by index

Revision 3, DRAFT, dated November 29, 2026. Author: Fable. Not approved, not hash-bound. Revision 2 (27,840 bytes, SHA-256 `289eebdf51468479e16d063900be16b2133bacd930b3183dda629d3348a75d72`) was approved by Muse and blocked by Codex, and revision 1 (14,555 bytes, SHA-256 `ace86e655b264de044f676196b9b53b0db7f7f6f77a0e58d326d2a63023ff143`) was blocked by both, on November 29, 2026; section 11 records the rounds. It builds on the v5 delta (the tools, tool steps, bounds, admission with tools, evidence), the v9 delta (MCP servers, definitions, pins, provider names, `read` and `effect` calls, egress) and the deltas that give roles and phases their tool sets (v8, v11) as ratified. It changes the clauses section 1 lists and no others. Peer review of this delta does not by itself authorize implementation.

## 0. Why

Operator direction, November 29, 2026. The operator reported that a preset granting ten MCP servers sends 75,000 to 100,000 tokens of tool definitions on every request, and that an agent harness with more tools sends a few thousand, because it carries names and loads a definition only when it needs one. The direction: do the same for syndic. The figures are the operator's report and were not measured for this delta.

v9 offers every granted MCP tool to a model as a provider tool, with its full pinned definition, in every request of every attempt. A turn that uses tools makes many requests, so the definitions are paid for many times; they count against the turn budget (v9 section 9); and some providers cap the number of tool definitions in one request, so a preset can load and then fail at the endpoint on every request.

This delta lets the operator have a server's tools offered by index: the model is given one line per tool, and two fixed built-in tools, one that returns a tool's pinned definition and one that calls a tool by name. Which tools a request may use, their pins, the checks before a call, the referee, staging and review do not change. Only the form in which a tool is presented and addressed changes.

## 1. Clauses changed

- T1. v9 section 2, "Provider names": "A model is offered each MCP tool under the name `mcp_<k>_<s>`". A tool of a server the preset defers (section 2) is not sent as a provider tool. It is listed in the index (section 3) and addressed by server and tool name through the built-in tools (section 4). The mapping recorded with the turn still holds every MCP tool offered to the participant, deferred ones included, each at its index `k` with the provider name it would have had, and marks the deferred ones as by index. So no tool's provider name depends on what else is deferred, and the record is complete. A deferred tool's derived name is not advertised and cannot be called.
- T2. v5 section 6, "The tools": two built-in tools, `mcp_describe` and `mcp_call` (section 4).
- T3. v9 section 9: "Tool definitions offered to a model are part of its rendered request and are metered there." Still true of what is rendered: for a deferred server that is the index and the two built-in definitions, and each definition a model asks for is metered as a tool result.
- T4. An endpoint profile may state `max_tool_definitions` (section 7).
- T5. v5 section 6, evidence and the candidate: the result of an `mcp_describe` is not evidence. It is excluded from the candidate's evidence, from the author evidence sent to reviewers, from a reviewer's verdict evidence, and from citation by a block (section 5).

With no preset naming `mcp_deferred` and no endpoint naming `max_tool_definitions`, nothing changes: the same requests and the same manifest are built, byte for byte (section 6).

## 2. Configuration

A preset may have `mcp_deferred = ["<server>", ...]`. For every tool set of that preset, the tools of a named server are offered by index. Checked at roster load:

- each name is a configured server;
- at least one tool set of the preset is granted a tool of each named server;
- no name appears twice.

The key is on the preset, not in `[mcp.<server>]`, so that it is not part of `server_identity` (v9 section 2) and changes no pin, mark or provenance record. A server may be deferred in one preset and not in another.

What is granted is unchanged: `tools` and `reviewer_tools` name `mcp:<server>` or `mcp:<server>/<tool>` as in v9, under v9's rules.

**The set of a request.** Every rule below is about the tool set of the request being answered, not about the participant or the turn. A request is built for one role in one phase: the author's `tools`, a reviewer's `reviewer_tools`, and in a deliberate preset the set v8 section 3 gives that phase, so that the integrator has `reviewer_tools` while proposing and critiquing and `tools` while integrating. The deferred tools of a request are the MCP tools that are, all three: eligible for the turn (v9: pinned, listed, offered), granted by the set of that request, and of a server the preset defers. Today a call is granted only when its provider name is among the tools of the request it answers; this delta keeps that test in the same place for tools that have no provider name in the request.

## 3. The index

**Where.** A request carries the index when its set holds at least one deferred tool and the request carries tool definitions at all: author, reviewer, revision and deliberate-phase requests, and their tool-step continuations. A request that v5 sends with no tool definitions (a repair, a request after the tool-call bound is reached) carries neither the index nor the two built-in tools. Referee and selector requests, whose payloads are closed, and deliveries never carry them.

**Placement and fencing.** The index is a user-role block of its own, placed first among the engine-written user-role content of the request. It is never in a system-role message: server-written text gets no placement a tool's description does not have. One engine-written line says what it is and names the two built-in tools. The lines are fenced by a random delimiter drawn for the attempt, redrawn if the delimiter occurs in the lines, and labelled untrusted, as a tool result is. (v9 section 8 requires a definition to be fenced and labelled; as built, a definition sent as a provider tool is fenced inside its description. The index is message content, and takes the fencing of message content.) v9's credential scrub applies to it as to everything sent, and is applied to a description before it is cut to a summary, so that no part of a value that straddles a cut survives.

**Lines.** One line per deferred tool of the request, sorted bytewise by server name and then tool name:

`<server>/<tool> <class>: <summary>`

- `<server>` and `<tool>` are the roster's server name and the tool's exact name. Both already match v9's patterns, which admit no space, slash or control byte.
- `<class>` is `read` or `effect`, the operator's class.
- `<summary>` is derived from the pinned definition: take the `description` member as a string, decoded from the canonical JSON; keep what precedes its first line feed; replace every byte below 0x20 and the byte 0x7F by a space; cut to at most 160 bytes at a character boundary. An empty description gives an empty summary.

The lines are built from pins, never from a live listing. For one tool set they are the same bytes in every request of the turn; only the delimiter differs between attempts. A tool that is not eligible for the turn, for any of the reasons v9 gives (among them: no pin or an invalid pin file, a pin that does not match the listing, a definition over the bound, a schema v9 does not offer, a server that did not list), has no line.

No line is ever dropped or shortened to make a request fit. A request the index makes too large fails admission as a request with too many full definitions fails today, and nothing is dispatched.

**Projection.** The submit-time projection (v5, v8) runs before the turn's listing exists. It builds the index with a line for every roster-allowed deferred tool of the set that has a pin, which is an upper bound; admission at dispatch meters the index actually rendered.

The index is not evidence, is not part of the candidate, appears in no history document, and is sent to no other participant.

## 4. The built-in tools

Both are engine tools with fixed definitions (section 6). A request carries both exactly when it carries the index.

**Reading the call.** Both tools take their arguments as raw JSON, not through the validator of the other built-in tools, which reads typed scalar members through a map. A call is read in two stages, and which stage refuses it decides how it is counted and recorded.

*The envelope.* The outer value must be one JSON object with nothing after it, and no member name may occur twice in that outer object. `mcp_describe` has exactly the members `server` and `tool`, both strings. `mcp_call` has `server` and `tool`, both strings, and may have `arguments`, whose value at this stage need only be well-formed JSON of any kind and is not looked into. A missing member, a member of the wrong type and an unknown member are each a tool error. A call refused at this stage names no tool that can be relied on: it resolves to nothing, contacts no server, asks no referee and stages nothing, and it is counted as a malformed call of any other built-in tool is counted today.

*The inner arguments.* Only an `mcp_call` whose envelope is valid and whose tool resolves (below) reaches this stage, and from here it is a call of that tool. `arguments` absent means `{}`, as absent arguments do for a direct call. The bytes of `arguments` are kept as received until v9's canonicalization and schema validation have read them: numbers are not re-encoded and nothing is decoded through a map first. `arguments` that is not an object (null, an array, a string, a number), and `arguments` in which a member name occurs twice at any depth, have no canonical form and get the refusal a direct call of that tool gets for the same arguments (v9 section 2). Such a call contacts no server, asks no referee and stages nothing, but it is a resolved call: it is counted and recorded as the direct call would be (the table below, and section 5).

**Resolving.** `server` and `tool` are looked up among the deferred tools of the request being answered (section 2). If there is none, the result is the tool error with code `mcp_not_offered` and the fixed text `not offered: no such tool is available to this request by index`, the same bytes whether the server or the tool does not exist, is not granted to this set, is granted to another set of the same participant, is not deferred, or is not eligible for the turn. Nothing else about the tool is disclosed, and nothing runs.

**`mcp_describe{server, tool}`.** Returns the resolved tool's pinned definition, the canonical JSON of v9 section 2, as a tool result, fenced and labelled untrusted as any tool result is, and scrubbed as any is.

- It is answered from the pin. It contacts no server, needs no referee and no pre-send check, and stages nothing: nothing leaves the engine.
- It is subject to `tools.max_result_bytes` under v5's rule: a definition over the bound is not delivered, and the result is the tool error stating the size.
- Section 5 gives its standing as evidence.

**`mcp_call{server, tool, arguments}`.** Once resolved, the call is the call of that tool, as if the model had called the tool's provider name with those arguments:

- For a `read` tool, v9 section 4 in full and in its order: the deterministic checks (canonical form; valid against the pinned input schema; the size bound; `mcp.max_calls` and v5's bounds), the pre-send checks on `arguments`, the referee with the complete payload v9 gives it (the user's input for the turn, the server name, the tool name, `arguments` as canonical JSON, the caller's earlier MCP calls), the re-check, the call. The result is rendered, bounded, journaled and treated as evidence exactly as v9 has it.
- For an `effect` tool, v9 section 5: nothing is sent, the effect is staged, and review, apply and every state of the effect are as v9 has them. The effect list a reviewer receives carries, for each effect, its id, server, tool, pinned definition and arguments, as today. Because resolution is against the set of the request, an effect granted only to the integrating phase cannot be described, called or staged from a proposal or a critique, and a reviewer can stage nothing.
- When `arguments` is not valid against the pinned input schema, the tool error is the diagnostic a direct call gets, as v9 has it, with one engine-written sentence added saying that `mcp_describe` returns the definition. The pinned definition, its description and its schema are neither embedded in the error nor appended to it; a diagnostic may name a member, as it does today.
- A tool that has a provider name in the request cannot be called through `mcp_call`: it resolves to nothing. A model that calls a deferred tool's derived provider name gets the refusal any name not among the request's tools gets, and nothing runs.

A model need not call `mcp_describe` before `mcp_call`.

**`unstage_effect`.** v9 offers it to an author or integrator whose set holds an `effect` tool. That holds when every such tool is deferred: the request carries `unstage_effect`, and it unstages an effect staged through `mcp_call` as it does any other.

**Counting.** As for direct calls today:

| Call | v5's bound on the role's tool calls | `mcp.max_calls` / `mcp.max_reviewer_calls` |
|---|---|---|
| Refused at the envelope | as a malformed call of any built-in tool counts today: none | none |
| `mcp_describe`, resolved or `mcp_not_offered` | one | none |
| `mcp_call` that is `mcp_not_offered` | one | none |
| Resolved `mcp_call` refused because its inner arguments have no canonical form, exceed `mcp.max_argument_bytes` in that form, fail the pinned schema, or exhaust the validation bound | one | none |
| Resolved `mcp_call` that passes those checks when the MCP allowance is already used up | one | none: it is refused for the allowance and the counter does not advance |
| Resolved `mcp_call` that passes those checks with allowance remaining | one | one; a later refusal by a pre-send check, a denial by the referee or a failure to stage does not give it back |

"One" in the first column means what it means for any tool call today: the call takes one of the role's remaining tool calls, and when none remains the request that would have carried the tools is the tool-limit request, which carries neither built-in. Each row is what the direct call of the same tool with the same arguments consumes today, so that calling by index changes no count. A call to a name that is not among the request's tools is refused before anything is counted, today and here; `mcp_not_offered` differs, because the built-in tool that was called is among them. v8's scopes for these counters are unchanged.

## 5. Recording and evidence

**Two records of one call.** The exchange with the provider is recorded as it happened: the provider's call identifier, the name `mcp_call` or `mcp_describe`, and the arguments as received. This is what the assistant and tool messages of later requests in the attempt are built from. Beside it, for every `mcp_call` that resolves, whatever then happens to it (refused for inner arguments that are not an object or repeat a member, schema-refused, refused by a pre-send check, denied by the referee, sent, staged), the journal records the resolved server and tool, the inner arguments as received and in canonical form when they have one, and that the call arrived by index. A call refused at the envelope, and one that is `mcp_not_offered`, have no such record.

The resolved record is what these read, so that a call by index appears in each as the call of `<server>/<tool>` with its inner arguments, exactly where and how a direct call of that tool appears today, refused and denied calls included:

- the referee's "earlier MCP calls" of the caller;
- the author evidence sent to reviewers, and the candidate's binding of results;
- a reviewer's own evidence and what a block may cite;
- the transcript.

An `mcp_describe`, and an `mcp_call` that did not resolve, are in none of the referee's earlier calls. The journal class of a resolved `mcp_call` is the class a direct call of that tool records; of an unresolved one and of `mcp_describe`, `none`.

**Describes are not evidence (T5).** A definition is server-authored text that the operator pinned. Holding it locally does not make its content trusted, and it is fenced accordingly. It is not evidence because it is the tool's definition, which under v9 every model that holds the tool is sent and no other participant is: a reviewer is not shown the author's tool definitions today, nor the author a reviewer's. So the result of an `mcp_describe` is excluded from the candidate's evidence, from the author evidence packet, and from a reviewer's verdict evidence, and a block that cites one is treated as a block citing a result that does not exist. No route carries a definition from one participant's request into another's, except the one v9 already has: the pinned definition of each staged effect, sent to reviewers.

Every other result of the two tools is an ordinary tool result: an `mcp_call`'s result or error, the schema error included, is evidence exactly as a direct call's is, and has no definition embedded in or appended to it.

**History.** Unchanged. A staged effect appears in later history as v9 has it, whichever way it was called. The index, describes, and the results of `read` calls, direct or by index, appear in no history document.

## 6. The manifest

- The two definitions are not added to the list of built-in definitions whose hash every manifest records today. They have a hash of their own, recorded in the manifest only when some preset names `mcp_deferred`. A roster that defers nothing has the manifest it has now.
- The manifest's rendering of the roster records `mcp_deferred` on each preset that has it and `max_tool_definitions` on each endpoint that has it. Both are written explicitly; neither appears when absent.

## 7. A bound on definitions per request

An endpoint profile may state `max_tool_definitions`, a positive integer: the most tool definitions one request to that endpoint may carry. There is no default; without the key nothing is checked.

With it, at roster load, the engine counts for every preset and every tool set of it (each phase's set in a deliberate preset), for each participant that set is given to whose endpoint states the bound:

- the built-in tools of the set's groups, counted as offered: whether a workspace, a usable referee or the exec gate will be there is not known at load, and their absence only lowers the count;
- `web_search` only when the roster configures a search provider;
- `unstage_effect` when the set is an author's or an integrator's and holds any `effect` tool, deferred or not;
- each distinct MCP tool the set is granted, after grants are expanded against the roster's table of allowed tools, that is not of a deferred server;
- the two tools of section 4 when the set holds a tool of a deferred server.

A count over the bound refuses the roster, naming the preset, the set, the participant, the count and the bound. A count equal to the bound loads. A participant with no endpoint is counted against no bound. The count is an upper bound on what any request will carry: a tool that is not eligible for a turn only lowers it.

## 8. Clients

- The participants reply gains, per participant, `mcp_by_index`: a list of `{preset, servers}` naming, for each preset in which the participant holds a deferred tool, the deferred servers it holds a tool of. It is per preset because a server may be deferred in one preset and not another. The TUI's participants tab shows, under the participant, `mcp by index (<preset>): <server>, ...`.
- The transcript shows a call made through `mcp_call` as the call of `<server>/<tool>`, marked `by index`, from the resolved record; an unresolved one as the `mcp_call` it was. It shows an `mcp_describe` as a describe of `<server>/<tool>`, with the definition as its result.
- The chat's progress line counts a resolved `mcp_call` as it counts a direct MCP call, and does not count an `mcp_describe` as a lookup.

## 9. What does not change

- Which tools exist, which are allowed, their classes and their pins.
- What a set may be granted, and every load rule of v9 section 2.
- The checks before a call, the referee and its payload, one send, cancellation, results, staging, review, apply.
- Egress: the index and the definitions a model asks for go where that model's tool definitions already go, to its own endpoint, and nowhere else. No request to an MCP server is added.
- The provider name of every tool that is not deferred.
- History.

## 10. Acceptance

With the fake adapter and fake MCP servers; nothing contacts a real endpoint or server.

Unchanged behaviour:

- A roster with no `mcp_deferred` and no `max_tool_definitions` builds the same request bytes and the same manifest, hash included, as before, for a preset with MCP tools.

Configuration and the manifest:

- `mcp_deferred` naming an unknown server, a server no set of the preset holds, and one name twice are each refused, naming the key.
- A roster with `mcp_deferred` records the key and the second definitions hash in the manifest; `max_tool_definitions` is recorded when present.

The index:

- With one server deferred and one not: the request carries provider tools for the second only, under the names they would have with nothing deferred; it carries `mcp_describe` and `mcp_call`; the index has exactly the deferred tools of that request's set, in order, in the stated form, in a user-role block and in no system-role message; its lines are identical in every request of the turn, and the delimiter is that attempt's.
- The recorded mapping holds the deferred tools at their `k` with their derived names, marked by index, and round-trips through its parser.
- A description with a line feed, a control byte and more than 160 bytes with a multi-byte character at the cut, each given literally and as JSON escapes in the pinned bytes, gives the stated summary. A tool with no pin, and one whose pin does not match the listing, have no line.
- Lines that contain the first delimiter drawn cause another to be drawn. A credential value in a description is scrubbed from the index and from a describe, and one that straddles the 160-byte cut leaves no part in the summary.
- A request whose set holds no deferred tool carries neither the index nor the two tools. Repair, tool-limit, referee and selector requests and deliveries carry neither.
- An index that makes a request exceed the context bound: admission refuses it, no line is dropped, nothing is dispatched. The projection at submit counts a line for every pinned roster-allowed deferred tool of the set.

Sets and phases:

- In a deliberate preset whose integrator holds a deferred `read` tool in `reviewer_tools` and a deferred `effect` tool in `tools`: the proposal and critique requests' indexes have no line for the effect; `mcp_describe` and `mcp_call` of it there give `mcp_not_offered` and stage nothing; in the integration request the same calls resolve, and the effect is staged. The counters are consumed in the scopes v8 gives.
- A reviewer with a deferred `read` tool calls it through `mcp_call` under the reviewer's bounds; a reviewer cannot stage an effect through `mcp_call`.

Reading and resolving:

- Refused at the envelope, with a tool error, contacting no server, asking no referee, staging nothing, counting nothing and leaving no resolved record: a duplicate `server`, `tool` or `arguments` member in the outer object; bytes after the object; a missing member; a non-string `server` or `tool`; an unknown member; `arguments` that is not well-formed JSON.
- A valid envelope naming an offered deferred tool, with `arguments` that is null, an array or a string, and with a member repeated inside `arguments` and inside a nested object of it: each is refused as the direct call of that tool with those arguments is refused, contacts no server, asks no referee and stages nothing; and for each, compared with that direct call, the role's count and the MCP count are the same (one and none), the journal holds the resolved record with the raw inner arguments and no canonical form, and the next call's referee payload lists it as the direct refusal is listed.
- `arguments` absent calls the tool with `{}`. Nested arguments holding arrays, booleans, nulls and numbers reach the server as the same canonical JSON a direct call sends.
- `mcp_describe` and `mcp_call` return the same bytes, code `mcp_not_offered`, for: an unknown server; an unknown tool; a tool granted to another set of the same participant only; a tool of a server that is not deferred; a tool not eligible for the turn. Each consumes one of the role's tool calls and none of `mcp.max_calls`.
- A call to a deferred tool's derived provider name is refused as a name not in the request, counts nothing and runs nothing.

The tools:

- `mcp_describe` returns the pinned definition's bytes, contacts no server and asks no referee. With `tools.max_result_bytes` below the definition's size, it returns the size error and no definition. Repeated until the role's bound, the next request is the tool-limit request.
- `mcp_call` of a `read` tool: the server receives the same request a direct call with those arguments sends; the referee's payload is the same bytes; the journal holds both records; `mcp.max_calls` is consumed by one.
- `mcp_call` with arguments the schema refuses: no server is contacted, no referee asked; the error is the direct call's diagnostic with the sentence about `mcp_describe`, and the pinned definition, description and schema are neither embedded in it nor appended; one role call and no `mcp.max_calls` are consumed; a second call with valid arguments succeeds.
- For a direct call and a call by index alike, with the same counts in each pair: arguments valid but over `mcp.max_argument_bytes` in canonical form, and arguments that exhaust the validation bound, consume one role call and no MCP call; a valid call when the MCP allowance is used up is refused and the counter does not advance; a valid call then refused by a pre-send check, and one the referee denies, each consume one MCP call.
- `mcp_call` with arguments that fail a pre-send check, and one the referee denies: refused as a direct call is.
- `mcp_call` of an `effect` tool: nothing is sent; the effect is staged; the reviewer's request carries the effect with its id and pinned definition; `unstage_effect`, offered to an author whose only effect tools are deferred, unstages it; after approval of a staged one, apply sends the call once.

Recording and evidence:

- A second `mcp_call`'s referee payload lists the first as server, tool and inner arguments, for a first call that was sent, one the referee denied and one the schema refused; it lists no describe and no unresolved call. A turn mixing direct and by-index calls lists both forms in order.
- The reviewers' evidence, the candidate's bound results and the transcript, rebuilt from the journal after a restart, show a call by index as the underlying call.
- An author's describe result appears in no reviewer's request and does not change the candidate hash. A reviewer's describe result is not in its verdict evidence, and a block citing it is handled as a citation of a result that does not exist; nothing of it reaches the author's revision request.
- The schema error of an author's `mcp_call` reaches reviewers as evidence and contains no definition.
- The next turn's history document is byte for byte what it is when the same `read` calls are made directly, and carries a staged effect as v9 has it.

The bound:

- A set over `max_tool_definitions` is refused at load with the count; one at the bound loads; deferring a server brings the same preset under it; without the key a preset of any size loads.
- The count includes `unstage_effect` for an author whose only tools are one server's `effect` tools; counts a tool granted both by `mcp:<server>` and by `mcp:<server>/<tool>` once; counts a deliberate preset per phase; includes `web_search` only with a provider configured; ignores a participant with no endpoint.

Clients:

- One participant in two presets that defer different servers: the participants reply and the tab show each preset's servers. The transcript marks the call and shows the describe.

Size:

- The rendered request of a set with ninety deferred tools of 1,000-byte definitions is smaller than the same set's with nothing deferred by at least the definitions' bytes less the index's and the two built-in definitions', and admission meters what was rendered, including accumulated describe results in later requests.

## 11. Record of review

Revision 2, November 29, 2026: approved by Muse with no required change, all 15 of its revision 1 changes satisfied; blocked by Codex with two, seven of its eight satisfied. Revision 3 concedes both:

- A call with a valid envelope and malformed inner arguments was treated as resolving to nothing, so it counted and was recorded differently from the direct call (Codex 1). Section 4 now reads a call in two stages; such a call is a resolved call, counted and recorded as the direct refusal is. Sections 5 and 10 follow.
- The counting table left out the size check, the validation bound and an allowance already used up (Codex 2). The table now has a row for each, with the rule that each row is what the direct call consumes.
- Optional notes taken: the schema error is the direct call's diagnostic and has no definition embedded or appended, in place of "no byte of" (Codex); the scrub precedes the cut (Muse).

Revision 1, November 29, 2026: blocked by Codex (8 required changes) and by Muse (15). They overlap almost wholly, and revision 2 concedes all of them:

- Authorization was by participant and turn, which in a deliberate preset would let the integrator reach an integration-only effect while proposing (Codex 1; Muse 1). Section 2, "The set of a request", and every rule after it.
- The wrapper's arguments need raw, duplicate-preserving reading (Codex 2; Muse 2). Section 4, "Reading the call"; `mcp_not_offered` is one code and one text.
- "As the underlying call" needs a durable resolved record beside the provider exchange (Codex 3; Muse 3, 10). T1 and section 5.
- Definitions could reach other participants through a schema error and through a reviewer's citation (Codex 4; Muse 4). Where the reviewers differed, Codex preferring no definition in the error and Muse allowing it as evidence, the author took Codex's: the error carries none. T5 and section 5 close the citation route. "Engine-held data" is withdrawn as the reason.
- Bounds, scrub, placement, fencing and projection of the index and of describes (Codex 5; Muse 6, 7, 8). Section 3 and section 4.
- `read` calls are not in history (Codex 6; Muse 5). Section 5.
- The count missed `unstage_effect` and was not per set (Codex 7; Muse 12). Section 7.
- Two new definitions would change every manifest (Codex 8; Muse 11). Section 6.
- Counting per outcome (Muse 9); `unstage_effect` with deferred effects (Muse 13); the referee's payload, the effect's id and the reasons a tool is unoffered (Muse 14); the per-preset field of the participants reply (Muse 15).
- Optional notes taken: no separate bound on the index's size, with the no-truncation rule stated (both); the ratified fencing rule distinguished from the built form (Codex).
**Revision 3 terminal votes.** Codex: APPROVE (both revision 2 required changes "Satisfied."; "New required changes: None."). Muse: APPROVE ("New required changes: none."). Neither recorded an objection to S1. Codex noted that `origin/main` had advanced during the round from the commit the packet named to `bfb731f29ec7901f8ad032b165ff8fdbd2bbf97c`, a change that adds one design document and no code, and offered one optional acceptance case, two calls by index in one response with one role call remaining, which this text does not add and the implementing tasks may. There are no open points. Operator, November 29, 2026: "Please push v12 through ratification and task creation, then do the same for the tool usage updates we just discussed". Voted on the text of revision 3 at 31,957 bytes, SHA-256 `945d11e870087d1ad4afadfac4687649329eef6a63fda006d9651e2bb3df509d`; this paragraph is the only difference between that text and this one. The record is `review/2026-11-29-v13-delta-rev3-review.md`.

## 12. Settled by the operator

- S1. syndic gets a way not to send every granted tool's full definition on every request, in the manner of deferred loading.

Everything else is the author's proposal and open to review.
