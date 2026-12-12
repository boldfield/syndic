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
