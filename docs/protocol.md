# Control socket protocol, version 2

The control socket speaks newline-delimited JSON frames. Version 1 is
described in `docs/design/v4-delta-engine-tui.md` section 2; version 2 adds
the members below (`docs/design/v10-delta-failure-handling.md` section 9).
Clients ignore members and events they do not know, but the version steps
because a client that ignored `excused` would show a reduced approval as an
approval.

## Handshake

The client sends `hello{client, client_version, protocol: 2,
features: ["turns"]}`. The engine's hello reply carries `protocol: 2` and
`features`, which include `"turns"` (`wire.FeatureTurns`) together with any
other feature the engine has (v17 delta, section 6).
Compatibility is decided by the pair of base version and feature list.

- A `hello` with `protocol: 1` is answered `error{code: "protocol"}` and the
  connection is closed.
- A `hello` whose `features` lack `"turns"` (absent, empty, or listing other
  features only) is answered `error{code: "protocol"}` and the connection is
  closed, whatever `engine.max_open_turns` is.
- A client whose hello reply lacks `"turns"` closes the connection before it
  sends any other request or reads any event, and reports that the engine is
  older than the client (`client.ErrEngineLacksTurns`, which wraps
  `client.ErrEngineOlder`).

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

## v26: conversation_sandbox

The v26 delta (`docs/design/v26-delta-conversation-sandbox.md`) lets the operator take one conversation out of the
sandbox. The protocol version is unchanged. The roster key `tools.exec.conversation_opt_out` (see
`docs/roster-exec.md`) authorizes it.

- Feature `"conversation_sandbox"` (`wire.FeatureConversationSandbox`) is listed in `hello.features` by an engine that
  has the request, sends the event and carries the members below. A client that does not find it sends no such request.
  The `hello` of each connection decides, since another engine can be behind the socket after a restart.
- `conversation_sandbox{id, opt_out?}` reads the conversation's opt-out when `opt_out` is absent, sets it when `true` and
  removes it when `false`. The reply is `{conversation_id, opt_out, seq, permitted, roster_sandbox, next_turn}`:
  `opt_out` is the stored state after the request, `seq` the `seq` of the newest row (0 when there is none),
  `permitted` the roster's `conversation_opt_out`, `roster_sandbox` the roster's `sandbox`, and `next_turn`
  (`"required"` or `"none"`) what a turn submitted now would be recorded as. `opt_out: true` with
  `next_turn: "required"` is a stored opt-out that is not in force.
- The form is judged first, as for v24's requests: a member is identified by its decoded name, `id` and `opt_out` are
  the request's own, a body that gives either twice in any spelling is `bad_request`, a member of another name is
  ignored (so `Opt_out` makes the body a read), an `id` that is missing, null or not a string and an `opt_out` that is
  not a boolean are `bad_request` (no detail), and a request id longer than 128 bytes is `bad_request` with detail
  `request_id_too_long`; an empty request id is `bad_request` with no detail.
- A set is refused by the first of these, in this order, and a refused request stores nothing: `bad_request` (also while
  the engine is stopping); `stopping`; `not_found` for an id no conversation has, a prefix included;
  `sandbox_opt_out_not_permitted` for `opt_out: true` while the roster's key is `false` (also under
  `sandbox = "none"`; `opt_out: false` is never refused for it); `busy` with detail `turn` while a turn is open in that
  conversation. A turn open in another conversation, and a running apply, refuse nothing. A read is refused only for its
  form and for `not_found`. A set to the state already held writes nothing, sends no event and returns the present `seq`.
- Event `conversation_sandbox_changed{conversation_id, opt_out, seq}` is sent to every attached client when a row is
  written.
- `conversations` items and the `conversation` reply gain `sandbox_opt_out: true`, omitted when the conversation has no
  opt-out. A conversation made by a submit, by `conversation_create` or as a fork has none.
- The `turn` reply gains `sandbox`: `"none"` for a turn recorded `none`, `"unknown"` for a turn from before the feature
  whose admitting run's manifest does not say, omitted for `required`. The reply to `submit` and to `retry` carries
  `sandbox` for the turn it admitted, and `opt_out_not_applied: true` exactly when the roster had `sandbox = "required"`
  and did not permit the conversation's stored opt-out at that submit, so the turn runs sandboxed (recorded `required`).
  Under `sandbox = "none"` a stored opt-out the roster does not permit leaves the turn `none` and the member is
  omitted. A replay of a `submission_id` returns the stored reply unchanged, and the
  `turn` reply is the authority for a turn's state at any time.
- Error codes `sandbox_opt_out_not_permitted`, `solo_exec_unsandboxed` and `solo_local_server_unsandboxed`. The last two
  refuse a `submit` or `retry` of a solo preset that holds `exec`, or grants a local server whose `instance` is
  `"turn"`, to a conversation whose turn would be recorded `none` under `sandbox = "required"`; each names the `preset`,
  the second the first such `server` by name, and no turn is created. `solo_exec_unsandboxed` is tested first, and both
  after every other test of a submit.
- The participants reply's account of `exec` gains, under `sandbox = "required"` with the key `true`,
  `conversation_opt_out: true` and the roster line `conversation_opt_out_line`, and, while a turn recorded `none` is
  open, `unsandboxed`: the conversation and turn of each, with v7's line and v9's line for each `instance = "turn"`
  local server.
- A skipped effect's rule may be `sandbox_opt_out_not_permitted`, `sandbox_not_available`, `sandbox_state_unknown` or
  `sandbox_policy_changed`; see `docs/roster-exec.md`.
- The `preset` reply's `network_allow` is the list as configured, which a sandboxed turn enforces and a turn recorded
  `none` does not. It names no conversation, and `manifest_hash` and `require_manifest_hash` do not cover a
  conversation's opt-out.
- The run manifest has no member for a turn's state. It gains `conversation_opt_out: true` when the key is `true`, and
  the line `exec: conversations may opt out of the sandbox; a conversation that has runs unconfined` when the key is
  `true` under `sandbox = "required"`.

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

## v28: require_tip

The v28 delta (`docs/design/v28-delta-submit-tip.md`) lets a client bind a
submit to the last turn of its conversation. The protocol version is unchanged.
The TUI and `syndic run` do not send the member.

- **The member.** `submit` gains `require_tip?` (`wire.SubmitRequest.RequireTip`):
  a JSON string, either a turn id or the empty string, which means "the
  conversation has no tip". The string must be well formed (valid UTF-8, no `\u`
  escape of a surrogate that is not half of a proper pair; U+FFFD is well formed)
  and at most 256 bytes as decoded. A value that is not a string, one that is
  not well formed, one over 256 bytes, and a body that gives the member twice
  are `bad_request` with the detail `require_tip`. These are tested after the
  engine's state (a probing engine answers `probing`) and after the presence of
  `submission_id` (answered as before), and before deduplication: so a body
  that gives the member twice is `bad_request` even with the `submission_id` of
  an admitted turn.
- **Which member it is.** The member is the one whose name, as the JSON string
  decodes, is `require_tip` compared byte for byte. Case is not folded:
  `Require_Tip` is ignored as any member `submit` does not know is, and is no
  part of any hash; `"require\u005ftip"` is the member, and a body that gives the member
  twice in any spelling that decodes to that name is `bad_request`. This says nothing of
  how `submit`'s other members are identified.
- **The tip and the test.** A conversation's tip is the last turn of its line
  (a child's inherited turns, then its own), in whatever state that turn is; a
  conversation with no turn has none, and a child with no turn of its own has
  its fork point. The submit's conversation is the one `conversation_id` names;
  for a retry, the source turn's conversation whatever `conversation_id` the
  retry carries; a new conversation when the submit carries neither. When the
  member is present the engine compares: a turn id equal to the tip passes; the
  empty string passes when there is no tip; otherwise the submit is refused
  `error{code: "tip_changed", tip?}`, where `tip` is the id of the conversation's
  tip and is absent when it has none. The test compares identity only and does
  not read the tip's state: a submit naming an open tip passes it, and the
  tests that follow run in their order as without the member; it is refused
  `busy` with detail `turn` only if no earlier test refuses it. A
  submit that passes is admitted or refused by the rest exactly as without it.
  It is read in the same transaction, under the same lock, as the admission.
- **Its place in the order.** After the engine's state (`probing`),
  `submission_id` present, deduplication, `submission_closed` and
  `configuration_changed`, and before every other test, `stopping` and `busy`
  included. A retry (v23) takes it in the same place, on the source's
  conversation, and v23's five refusals come after it. For a submit that is not
  a retry, where `conversation_id` names no conversation the test is not made
  and the submit goes on to the test that refuses it today (`not_found`), after
  the general `stopping` and `busy` tests that precede that lookup. For a retry,
  where `retry_of` names no turn the test is not made and the submit goes on to
  v23's refusals in their order: `bad_request` with detail `retry_member:input`
  or `retry_member:attachments` first, and `not_found` with detail
  `retry_turn_unknown` third. The test does not
  look at the workspace: `tip_changed` comes before `workspace_mismatch`. A
  refusal by an earlier test carries no `tip`.
- **Replay and identity.** A replay of an admitted submit is answered by
  deduplication before the test, with the stored reply, although the
  conversation has since moved on. The member is part of the request's identity
  when present: a replay that adds, removes or changes it is
  `submission_conflict`. A request without the member hashes as before.
- **`conversations` and `conversation`.** Each item of the `conversations`
  reply gains `tip`: the id of the conversation's tip, absent when it has none.
  The `tip` is read in the same transaction as the rest of that
  item, so an item is one snapshot. It is never left off to make an item fit a frame: an item that fits only
  without its `tip` is not sent, the items before it are returned as a shorter
  page, and `frame` is the answer when the walk reaches it. A successful
  `conversation` reply gives the same turn: the last item of `turns`, else
  `parent.turn_id` for a child, else none.
- **The feature.** `hello.features` lists `tip` (`wire.FeatureTip`) for an engine
  that has the whole of the above. A client must not send `require_tip` to an
  engine whose `hello` lacks it: an older engine ignores the member and admits
  the turn. The client library refuses to build such a request under any
  spelling the engine would read as the member, with `client.ErrEngineOlder`
  ("the engine does not support tip"), which also holds `client.ErrNeverSent`.
  A submit that also carries `require_manifest_hash` needs both `tip` and
  `presets`.

### What a client may conclude (v28)

**From an admission.** A turn admitted on a submit that carried `require_tip: T`
was created immediately after T in its conversation's line; with the empty
string it is the first turn of its line. The history its participants receive is
made of terminal turns of the line up to and including T, and of no turn after
T. `context_from_turn` is unchanged and may leave out turns before T.

**From a refusal.** A `tip_changed` refusal establishes that it is *final* (no copy of
the refused submit, read later, can be admitted) in four cases: the member
named a turn that is in the conversation's line and is not its tip; the member
was the empty string and the conversation has a tip; the member named a turn
that exists and is not in the conversation's line; or the submit carried neither
`conversation_id` nor `retry_of` (every copy creates a conversation of its own)
and the member was not the empty string. This document makes no claim about any other case. In the one that remains, a
submit to an existing conversation whose member named an id that is no turn at
all, the refusal by itself establishes nothing either way, and the refusal does not say
which case it was. A client that names only tips it has read from the engine
for that conversation, or the empty string, is in one of the first two cases
whenever it is refused. It reads the conversation again and decides again.

**What the tip does not cover.** The member names a turn, not the bytes a
history would carry. The history can change while the tip stays the same turn,
and the condition covers none of it: a change set of an earlier turn applied or
discarded, an effect's later state, and an `incomplete` turn overridden; a
commit published for an earlier turn's change set, or a pull request opened (the
`commit` and `pull_request` fields); for a child, the same changes to an
inherited turn; the tip's own state, where the tip was open when the client read
it and is terminal at the submit. The list is not complete. Nothing in the
protocol lets a client be certain, before a turn is dispatched, that the history
sent is the history the client read, and reading each turn again does not close
the interval. `context_hash` in the reply records the history sent and does not
by itself show a difference. A client must not tell a person that nothing they
had not seen was sent on the strength of `require_tip`; it may say that no turn
after the one named was sent.

**Finding the tip.** Read it from the `tip` of the conversation's item in
`conversations`, or from a successful `conversation` reply. A client must not
send a submit to read a tip: a submit carrying `require_tip: ""` to a
conversation that has no tip is admitted. Where the `conversation` reply is
refused `frame` and the `conversations` walk is answered `frame` at or before
the conversation's item, the protocol gives no reading of the tip; a client that
does not know it some other way, as it knows the turn its own last submit
created, cannot bind a submit to it. The `tip` of a `tip_changed` refusal names
the turn that is there instead. A conversation hidden from the default listing
(v22) has its item, with its `tip`, in the inclusive listing (`include_hidden: true`). A tip read is of a
moment: it can have moved by the time a submit names it, which is what the
condition is for.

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
