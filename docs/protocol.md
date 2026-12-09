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

The client library exposes these as `Client.Resume` and `Client.Suspend`.

## Events

`attempt_wait`, `member_health`, `health_check`, `cooldown`,
`cooldown_cleared` and `reviewer_excused`. `engine_started` gains
`suspended_rows`, `cooldowns` and `unmatched_cooldowns`.
