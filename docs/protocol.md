# Control socket protocol, version 2

The control socket speaks newline-delimited JSON frames. Version 1 is
described in `docs/design/v4-delta-engine-tui.md` section 2; version 2 adds
the members below (`docs/design/v10-delta-failure-handling.md` section 9).
Clients ignore members and events they do not know, but the version steps
because a client that ignored `excused` would show a reduced approval as an
approval.

## Handshake

The client sends `hello{client, client_version, protocol: 2}`. A `hello` with
`protocol: 1` is answered `error{code: "protocol"}` and the connection is
closed.

## Participant (`status`)

- `state` gains `rate_limited`, `quota`, `server_error`, `bad_response`,
  `suspended` and `trial`.
- `health: {row, cause, since, next_check?, streak, last_result?}` is present
  when a row is not healthy. `row` is `member` or `endpoint`; the endpoint row
  is shown when both are not healthy. `last_result` is
  `{class, transport_status, at}`: the stale result a row recorded and left
  otherwise unchanged.
- `cooling: {until?, unbounded?, cause}` is present while the participant is
  under a cooldown, healthy or not.

## status

- `cooldowns: [{scope_key, identity, model, not_before?, unbounded?, cause}]`
- `health: [{endpoint, model, state, cause?, streak, next_check?, generation}]`
  lists every health row; an endpoint row has model `*`.

## turn and turn_state

`excused: [{participant, cause, round}]` lists each reviewer left out of a
round. Terminal reasons `approved_reduced:<ids>` and
`reviewers_unavailable:<n>/<min>` pass through unchanged.

## Requests

- `resume{participant | member: {endpoint, model} | endpoint | scope,
  clear_cooldown?}` replies `{rows: [{endpoint, model, state}],
  cooldowns_cleared}`. `scope` is accepted only with `clear_cooldown`.
- `suspend{participant | member | endpoint, reason}` replies
  `{rows: [{endpoint, model, state}]}`.
- Errors: `no_such_participant`, `no_such_member`, `no_such_endpoint`,
  `no_such_scope`.
- `submit` may answer `error{code: "author_unavailable" |
  "participant_unavailable", participant, cause, until?}`.

- `submit{..., retry_of?}`: `retry_of` names the turn being retried (v23
  delta, section 2). A submit with `retry_of` may omit `input`; the engine
  judges it. A submit with neither is refused `bad_request` as before.
  `turn_submitted` and the `turn` reply carry `retry_of` when the turn is a
  retry, and omit it otherwise. A submit with `retry_of` is refused in the order
  of v23 delta section 2: `bad_request` `retry_member:<name>`, `not_found`
  `retry_turn_unknown`, or `not_retryable`. `<name>` is `input` (not empty), `attachments` (not empty) or `conversation_id` (not the source's). The order is `input`, `attachments`, `retry_turn_unknown`, `not_retryable`, `conversation_id`. When `preset` and `quick_profile`
  are both absent the source's are used.
- Error `not_retryable` is the refusal of a turn that cannot be retried. Its
  detail is `state:<state>` when the turn's state is not `incomplete` or
  `cancelled` (an open turn reports `state:open`), and `no_candidate` when it
  has no frozen candidate.
- Feature `"retry"` (`wire.FeatureRetry`) is listed in `hello.features` by an
  engine that accepts `retry_of`.
- Feature `"cache_usage"` (`wire.FeatureCacheUsage`) is listed in
  `hello.features` by an engine whose `turn` reply carries cache figures. An
  attempt's `usage` in the `turn` reply gains `cache_read_tokens` and
  `cache_write_tokens` (integers), each present only when the journal holds a
  value; an attempt with no figure has the `usage` it had before. Events
  (`attempt_completed`) and the turn's aggregate `reported_usage` do not carry
  them. A cache-read token is still charged to the turn budget in full: the
  prompt count is the server's, and no budget figure reads a cache figure.

- `conversation_hidden{id, hidden?}` (v22 delta) reads the hidden state of a
  conversation when `hidden` is absent and sets it when present; the reply is
  `{id, hidden, seq}`, where `seq` is that of the row that holds the state, or
  0 for a conversation never changed. Setting what is already so adds no row.
  Errors: `bad_request`, `not_found`, `stopping` (a change only), `frame`.
- `workspace_hidden{workspace, hidden}` hides or shows every conversation the
  workspace has now, `workspace` being text compared as given or null for the
  conversations with no workspace; the reply is `{workspace, hidden,
  changed}`. A conversation created or adopted there later is not touched.
- `conversations` and `workspaces` take `include_hidden: true`. Without it, a
  hidden conversation is not an item (and a workspace of only hidden ones is
  not listed); with it, each conversation item carries `hidden` and each
  workspace item `hidden_conversations`. A cursor made by one kind of listing
  is `bad_request` in the other.
- Feature `"conversation_hidden"` (`wire.FeatureConversationHidden`) is listed
  in `hello.features` by an engine that has all of the above, and a submit
  newly admitted to a hidden conversation shows it again. Hiding is not
  deleting and not a control of access.

The client library exposes these as `Client.Resume` and `Client.Suspend`.

## v24: submissions, forks and presets

The v24 delta (`docs/design/v24-delta-forks-and-submissions.md`) is on the wire
in full, and `hello` lists its three features. The protocol version is unchanged.

- `submission{submission_id, close?}` (`wire.RequestSubmission`) replies
  `{submission_id, outcome, turn_id?, conversation_id?, closed_at?}`;
  `outcome` is `admitted` (with the turn's `turn_id` and `conversation_id`),
  `closed` (with `closed_at`, the time of the first closing, RFC 3339 in UTC)
  or `unknown`. `submission_id` is echoed as decoded. `close`, when present, is
  `true`. The body is read from its own bytes: member names are compared as
  they decode, byte for byte (`"\u0073ubmission_id"` is `submission_id`,
  `Submission_ID` is not), a member of another name is ignored, and a body
  that gives `submission_id` or `close` twice is `bad_request`. The form is
  tested before the engine's state and the journal: the request id at most 128
  bytes (else `bad_request`, detail `request_id_too_long`), `submission_id`
  present, a well-formed string (a lone surrogate escape is not), non-empty and
  at most 256 bytes (else detail `submission_id_too_long`), `close` the value
  `true`. A failure of form is `bad_request` in every state and reads and writes
  nothing. A lookup (no `close`) reads the journal only, takes no turn's
  exclusivity and is answered while the engine is probing or stopping and while
  a turn runs. A close, in one transaction under the engine's lock, answers
  `admitted` if a turn exists for the id, `closed` with the first closing's time
  if it is already closed, and otherwise writes one row to `closed_submissions`
  at the engine's clock and answers `closed`; a close that would write is
  refused `probing` or `stopping` and writes nothing, the other two answers
  being given in both states. The request creates no turn, conversation or
  event and dispatches nothing. Only `admitted` and `closed` are final.
- `conversation_create{creation_id, workspace?, from_turn?, name?}`
  (`wire.RequestConversationCreate`) replies `{conversation_id, created,
  parent?}`; `parent` is `{conversation_id, turn_id}` for a child. The body is read
  from its own bytes, as `submission`'s is. Step 1, the form, is tested before
  the engine's state and before the journal, and a failure is `bad_request` in
  every state: the request id at most 128 bytes (detail `request_id_too_long`);
  `creation_id` present, a well-formed string, non-empty and at most 128 bytes;
  `from_turn`, `name` and `workspace` each absent, `null` or a well-formed
  string (a lone surrogate escape is not, and is never decoded to U+FFFD); none
  of the four names given twice, in any spelling; `workspace` not present with
  `from_turn`. Step 2, replay, for a `creation_id` already stored: the stored
  conversation with `created: false` when the hash of `from_turn`, `name` and
  `workspace` is equal, else `creation_conflict{conversation_id}`; nothing is
  written and nothing later is tested, and both are answered while the engine
  is stopping or probing. The hash is over, for each member in that order, one
  byte (0 absent, 1 present) and, if present, the string's length as 8 bytes
  big-endian and its bytes as decoded, before any judging; present-and-empty
  differs from absent, and the order of members, how a string was escaped and
  unknown members do not enter it (`engine.CreationHash`). Step 3, for an id
  not stored, in this order: `stopping` or `probing`; `invalid_name` (also for
  a text v21 reads as removal); the fork point, `not_found` with detail
  `fork_turn_unknown`, or `not_forkable` with detail `state:open` for an open
  turn (every terminal state is accepted); for a root, its workspace as
  `submit` takes one (an empty one is none). A refusal stores nothing and
  leaves the id free. The replay test and the write are one transaction under
  the engine's lock: the conversation row, its name row and the event
  `conversation_created{conversation_id, from_turn?}` are written together or
  not at all, and of two equal requests that arrive together one creates and the
  other is answered as a replay. The request takes no turn's exclusivity: it is
  accepted while a turn is open or an apply runs, and changes nothing of the
  parent.
- `preset{name}` (`wire.RequestPreset`) replies `{name, manifest_hash, mode,
  author?, proposers?, integrator?, required_reviewers, min_reviewers, tools,
  reviewer_tools, allow_web_with_read, network_allow, file_holding}`: the preset
  as a turn submitted now under `name` with no quick profile would run, from
  the resolution `submit` uses. `name` must be present, one well-formed string
  and not given twice, else `bad_request` in every state; a request whose form
  passes is refused `probing` while the run has no manifest, and with one an
  unknown name is `preset_invalid`. `tools` and `reviewer_tools` are the
  grants as the roster spells them (no synthetic `read`), `[]` when empty.
  `file_holding` names, sorted, the MCP servers granted by either list that are
  file-holding when the reply is made; it is the one member that can differ
  between two replies with one `manifest_hash`. The request reads no journal
  row and writes nothing.
- `submit` gains `require_manifest_hash?`, omitted when empty. A submit that
  carries it is admitted only while the run's manifest hash equals it, and is
  otherwise refused `configuration_changed`.
- The `turn` reply gains `turn_id`, `conversation_id`, `submission_id` and
  `answer_ref`; each item of the `conversation` reply's `turns` gains
  `submission_id`; the `conversation` reply gains `parent` and `inherited`;
  each `conversations` item gains `parent`. Each is omitted when absent.
- `last_submitted_at` of a `conversations` item is JSON `null` for a
  conversation with no turn (Go: `*string`). A client that decodes it into a
  string reads the empty string. An item with a turn is encoded as before.
- Error codes `submission_closed{closed_at}`, `configuration_changed{
  manifest_hash}`, `creation_conflict{conversation_id}` and `not_forkable`
  (detail `state:open` for an open turn). A `budget` refusal gains
  `fits_without_history`, a boolean sent on every context refusal,
  true or false.
  `creation_conflict` and `not_forkable` are sent by `conversation_create`;
  `submission_closed`, `configuration_changed` and `fits_without_history` are
  sent by `submit`.
- Features (v24 delta, section 5), each listed in `hello.features` only by an
  engine that has the whole of it; none is required of a client:
  - `"submissions"` (`wire.FeatureSubmissions`): the `submission` request,
    `submission_closed`, and `turn_id`, `conversation_id`, `submission_id` and
    `answer_ref` in the replies above.
  - `"forks"` (`wire.FeatureForks`): `conversation_create`, `parent` and
    `inherited`, and the fork's history, taint and `conversations` rules.
  - `"presets"` (`wire.FeaturePresets`): the `preset` request,
    `require_manifest_hash` and `fits_without_history`.

  A client must not send `require_manifest_hash` to an engine whose `hello`
  lacks `presets`: an engine from before v24 ignores the member and admits the
  turn. Nor may it rely on a close (`submission` with `close`) from an engine
  whose `hello` lacks `submissions`. An engine without a feature answers its
  request `bad_request`, as any unknown request.

  The client library exposes these as `Client.Submission`,
  `Client.CloseSubmission`, `Client.CreateConversation` (which sends the
  caller's `creation_id` and never makes one up) and `Client.Preset`, and
  `Client.Submit` takes `require_manifest_hash` in `wire.SubmitRequest`. Against
  an engine whose `hello` lacks the feature, the client refuses to build
  `submission` (`submissions`), `conversation_create` (`forks`), `preset`, and
  any `submit` whose body carries `require_manifest_hash` under any spelling
  the engine would read as it, whatever its value (`presets`). The refusal,
  from these calls and from `Client.Prepare` alike, is `client.ErrEngineOlder`
  ("the engine does not support <feature>"), which also holds
  `client.ErrNeverSent`: nothing is sent.

### Driving the engine from a program (v24)

**A lost reply to `submit`.** Never send the submit again to find out. Send `submission{submission_id}`. `admitted` carries the turn's `turn_id` and `conversation_id` and is final. `closed` is final too: no turn exists for the id and none will. On `unknown` nothing is settled (a submit still to be read may yet be admitted), so either ask again later, or send `submission{submission_id, close: true}` and repeat it until the answer is `admitted` or `closed`. A close that was answered `closed` makes every later submit of that id `submission_closed`, whatever else it says, and a close that finds a turn answers `admitted` and writes nothing, so the close cannot lose a race with the submit. `stopping`, `probing`, `bad_request`, `frame` and a lost reply to a close settle nothing: ask again, of this run or of the next. Only `admitted` and `closed` are final. Keep `submission_id` within 256 bytes and the request id within 128, or the id can be neither looked up nor closed.

**What each reply of `conversation_create` establishes.** `created: true`, or `created: false` with a `conversation_id`, and `creation_conflict{conversation_id}`: a conversation exists for the `creation_id`, and the reply names it. `created: true` means this request made it; `created: false` means the request was already stored with equal `from_turn`, `name` and `workspace`; `creation_conflict` means the id was used with other members, nothing was written, and the conversation named is the earlier one. A refusal of step 3 (`stopping`, `probing`, `invalid_name`, `not_found` (`fork_turn_unknown`), `not_forkable` (`state:open`), or a refusal of a root's workspace) shows that no conversation existed for the id when that request was tested, and that this request made none; it does not rule out an earlier request still unread on another connection. `bad_request`, `frame`, and no reply at all establish nothing about the id: the first two wrote nothing for this request, but an earlier request with that id may have created the conversation, and a request that got no reply may have created it itself.

**Recovering a creation.** A client whose request got no reply, or `frame`, or `request_id_too_long`, and whose body passes the form tests, keeps the `creation_id` and sends that body again under a new request id within the bound (128 bytes). That is not a lookup, it is the creation again: it returns the stored conversation (made by the earlier request or by this one), `creation_conflict`, or a step-3 refusal. No second conversation can result from one `creation_id`. A body that fails the form tests cannot itself have created anything, and sending it again fails again; its `bad_request` says nothing about what another request with that id did. After such a refusal a client either resolves the earlier attempt by sending the form-valid body it sent then, or, if it still wants the conversation, corrects the body and sends it under the same `creation_id`, knowing the corrected request may create. A client never takes a new `creation_id` for the same intended conversation while the old one is unresolved, and that includes after `creation_conflict`, which names the conversation that the id already made. A refused request is not remembered.

**What `require_manifest_hash` lets a client conclude.** A submit that names preset P, no quick profile, and passes the condition with hash H, runs under the participants, parts and grants of the `preset{name: P}` reply that carried `manifest_hash` H, or is refused. It is a statement about the run's manifest, not a choice of preset. It does not cover `file_holding` (an MCP server can become file-holding within a run, which makes the engine apply v5's egress rule and can refuse a submit), the state of pins, or the health and cooldowns of participants; none of these can add a participant, a part or a grant. A submit with a quick profile runs under what `preset` does not describe. A replay of an admitted submit is answered from the stored reply before the condition is tested. Rely on it only against an engine whose `hello` lists `presets`.

**Older engines and a migrated journal.** An engine built before v24 that opens a journal this engine has migrated does not refuse it: it applies the migrations numbered above the journal's highest version, finds none, and runs, with no check that the journal is newer than itself. It does not know `closed_submissions`, so it would admit an id that was closed. A close is therefore relied on only against engines whose `hello` lists `submissions`.

## v27: canary_public

- Feature `"canary_public"` (`wire.FeatureCanaryPublic`) is listed in
  `hello.features` by an engine that has the whole of the v27 delta. No client
  is required to know it; a client that does not ignores the member below.
- The `tool_result` event of a `web_fetch` or `web_search` call gains
  `canary_public`, the boolean `true`, omitted otherwise. It is set when check 1
  (the canary) passed some URL or query of the call, whether the URL the model
  gave, a redirect target the engine examined, or the query of a search, by
  a window that is in the corpus and also in the public set of the call. It
  belongs to the call and not to one hop: once set it stays set, whatever the
  shape check, the referee or a later hop decided, a later hop's refusal by the
  canary included. A call that held no corpus window carries nothing. The TUI
  draws `canary: public` on the line of a call that carries it, as a notice.
- The participant of a `status` reply, where the participant is exposed to web
  with file content (`web_file` is true), gains `fetched_pages`:
  `"fetched pages count as public"` or `"fetched pages do not count as public"`,
  by `tools.web.fetched_pages_public` (true when absent). It is absent where
  `web_file` is not true.

## Events

Each event's members are listed; `?` marks an optional member, absent when it
has no value. Times are RFC 3339 strings.

- `attempt_wait{attempt_id, n, class, transport_status, delay_ms,
  server_wait_ms?}`: the attempt waits `delay_ms` for retry `n`, counted from
  1. `server_wait_ms` is the wait the server stated. It is emitted again, with
  the new time, when a cooldown is extended during the wait.
- `member_health{endpoint_name, model, state, cause?, since?, streak,
  next_check?, generation}`: a health row changed. An endpoint row has model
  `*`.
- `health_check{endpoint_name, model, ok, status}`: one background check of a
  suspended row. `status` is the HTTP status, `0` when none was received.
- `cooldown{scope_key, model, not_before?, unbounded?, cause}`: a cooldown was
  recorded or extended. `unbounded` is present, and true, when only
  `clear_cooldown` ends it.
- `cooldown_cleared{scope_key, identity, model, by}`: a cooldown record was
  deleted; `by` is `operator`.
- `reviewer_excused{turn_id, round, participant, cause, attempt_id?}`: a
  reviewer was left out of a round. `attempt_id` is that of the tool step it
  would have continued, absent when no attempt was involved.

`engine_started` gains three members, each omitted when empty:

- `suspended_rows: [member_health event body]`: the health rows that are not
  healthy, each shaped as the `member_health` event above.
- `cooldowns: [{scope_key, identity, model, not_before?, unbounded?, cause}]`:
  the journal's cooldown records that stop an endpoint of the roster.
- `unmatched_cooldowns`: the records that match no endpoint, in the same shape.
