# Roster reference: the `exec` tool

This page documents the roster settings of the `exec` tool (the `bash` tool),
as ratified in `docs/design/v7-delta-exec-tool.md`. Where this page and the
design differ, the design governs.

`exec` is granted per preset, in `tools` for the author and `reviewer_tools`
for required reviewers, and always together with `read`. A preset that grants
`exec` needs an endpoint with a `referee_model`, and every participant that
calls it needs `tool_calls: yes`.

## `[tools.exec]`

Every key is optional; the default is shown.

| Key | Default | Meaning |
| --- | --- | --- |
| `sandbox` | `"required"` | `"required"` runs every command under an OS sandbox applied by the engine. `"none"` is the opt-out, below. |
| `conversation_opt_out` | `false` | `true` lets the operator take one conversation at a time out of the sandbox, with the `conversation_sandbox` request. See [A conversation without the sandbox](#a-conversation-without-the-sandbox). |
| `timeout_s` | `120` | Timeout of a call that asks for none. |
| `max_timeout_s` | `600` | The most any call runs for; a call asking for more runs with this, and the result records the effective value. |
| `max_output_bytes` | `61440` | Rendered bound on the kept output. At most `tools.max_result_bytes` less 1,024, or the roster is refused at load. |
| `max_calls` | `20` | `bash` calls per turn for the author. |
| `max_reviewer_calls` | `10` | `bash` calls per round for a reviewer. |
| `path` | `/usr/local/bin:/usr/bin:/bin` | The directories readable and executable by a command, and exactly the value of `PATH` in its environment. |
| `read_only_paths` | Linux: `/usr`, `/lib`, `/lib64`, `/etc/ssl`, `/etc/pki`, `/etc/alternatives`. macOS: `/usr`, `/System/Library`, `/Library/Developer/CommandLineTools`, `/private/etc/ssl`. | Further locations a command may read and execute but not write. The list is closed: nothing else outside the scratch and temporary directories is readable. Setting it replaces the default. |
| `env_passthrough` | `[]` | Names of engine environment variables a command receives, with the engine's values. Nothing else of the engine's environment passes, so no credential does by default. |
| `exclude` | `[".git/"]` | Paths left out of the scratch directory. |
| `max_workspace_bytes` | `1073741824` | Size bound of the scratch build; a workspace over it refuses the call. |
| `max_workspace_files` | `100000` | File-count bound of the scratch build. |
| `kill_grace_s` | `5` | Wait between SIGTERM and SIGKILL when a command is terminated. |
| `cleanup_deadline_s` | `10` | How long the engine waits for the backend to confirm that nothing contained remains. Past it, containment is unverified and `exec` is offered to no participant for the rest of the run. |
| `network_allow` | `[]` | Host patterns a command may reach through the call's proxy. A preset may set its own, which replaces this one. |

Refused at roster load:

- a `path` or `read_only_paths` entry that is, contains or lies inside the
  workspace, the home directory or a syndic configuration, state, journal or
  temporary area, or that matches a protected pattern;
- an `env_passthrough` name that is a fixed name (`PATH`, `HOME`, `LANG`,
  `TERM`), a proxy variable (`HTTP_PROXY`, `HTTPS_PROXY` and their lower-case
  forms), `BASH_ENV` or `ENV`;
- `exec` without `read`, or on an endpoint with no `referee_model`;
- a preset that grants `exec` under a non-empty `network_allow` when
  `tools.allow_web_with_read = false`, or on a backend without proxy-only
  network (N2), which is refused naming the backend.

A command always runs with the fixed environment `PATH`, `HOME` (the per-call
temporary directory), `LANG=C.UTF-8`, `TERM=dumb`, the proxy variables when a
network list is in force, and the `env_passthrough` names. It writes nowhere
that survives the call: what it writes in its scratch or temporary directory
is discarded and nothing reaches the staging map, the change set or the
workspace.

## What listing a host in `network_allow` accepts

Under the required sandbox a command has no network. A non-empty list makes
one exception: the command may reach the call's own proxy listener, and the
proxy connects only to hosts that match.

- A pattern is a host name as the web allowlist reads it: `api.example.com`
  matches that host; `*.example.com` does not match the apex;
  `**.example.com` does. An IP
  literal never matches. A pattern may end in `:port`; without one the ports
  are 443 and 80.
- The proxy accepts `CONNECT host:port` and plain HTTP requests, requires the
  call's credential (a request without it is refused 407), and refuses
  anything unlisted with 403, without resolving the name.
- For a listed host the proxy resolves the name, refuses a result that is a
  loopback, private, link-local, multicast, unspecified or IPv4-mapped
  address, and connects to the address that passed.
- Each connection is journaled before it is opened, and the proxy and its
  listener end with the call.

**What this accepts.** The proxy inspects no request body, in a tunnel or in
plain HTTP, and does not open TLS. The referee is asked about the command, not
about each connection, and the canary and shape checks do not apply to proxy
traffic. A listed host that accepts uploads is therefore a route by which a
command can send workspace content out, and the operator who lists a host
accepts that for that host. The participants reply names every participant
with `exec` under a non-empty list as exposed, with the list.

## The opt-out: `sandbox = "none"`

`tools.exec.sandbox = "none"` is an explicit departure from the rule that
filesystem and network capabilities require OS enforcement. Under it a command
runs as the engine's user, in the scratch directory, with the fixed
environment, the bounds above, the referee, and termination of the shell's
process group. Nothing else is enforced. Filesystem and network confinement
are unenforced.

What it gives up:

A command can therefore read and write the live workspace and any other file the engine's user can, including protected paths and syndic's own state; can use the network without restriction; and can leave processes running after the call. Capabilities F, N1, N2 and P do not hold, and the guarantees of sections 4 and 5 that rest on them (the workspace unchanged, writes discarded, the proxy as the only route) do not hold either.

Consequently a non-empty `network_allow` is refused at load (the list would
restrict nothing), and `exec` in a solo preset is invalid at load (a command
could write the workspace with no review). The participants reply, the
engine's start log and the run manifest each carry the line

    exec: sandbox none; filesystem and network confinement are unenforced

and the participants tab shows it beside every participant that holds `exec`.
The default is `"required"`.

## A conversation without the sandbox

`conversation_opt_out` is a boolean, default `false`, in the `[tools.exec]` table, as ratified in
`docs/design/v26-delta-conversation-sandbox.md`. Where this page and the design differ, the design governs.

With `false` no conversation can leave the sandbox, and everything is as it was before the key existed. With
`true` the operator may take a conversation out of the sandbox with the `conversation_sandbox` request (see
`docs/protocol.md`), and put it back. A conversation has no opt-out until it is given one. A conversation made
by a submit, by `conversation_create` or as a fork has none, and a fork does not take its parent's. No model, tool,
instruction file or text of a turn sets or clears it. The key is the roster's written permission and nothing more:
it does not name any conversation.

What the key permits is that a *turn* of such a conversation is recorded `none`. A turn's state is written with the
turn at its submit and never changes: every command of every participant in every round, the turn's listing
instances of a local server, its turn instances and the apply instance of its apply then run as under
`sandbox = "none"`, with the consequences above. What the roster's `sandbox` and the key give, and what
the conversation's opt-out is, decide it at the submit:

| Roster `sandbox` | `conversation_opt_out` | Conversation's opt-out | The turn |
| --- | --- | --- | --- |
| `none` | either | either | recorded `none` |
| `required` | either | not set | recorded `required` |
| `required` | `true` | set | recorded `none` |
| `required` | `false` | set | recorded `required`; the opt-out is not applied |

The last row arises when the key was `true`, a conversation took the opt-out, and a later roster withdrew the key.
The submit is admitted and runs sandboxed, and its reply says so (`opt_out_not_applied: true`). The opt-out stays
stored; if the key is restored the conversation's next turn is recorded `none` again, so the operator who wants it
sandboxed whatever the key removes the opt-out. Under `sandbox = "none"` the key changes nothing.

For a turn recorded `none` under `sandbox = "required"`:

- No proxy listener is opened and no proxy variable is set. `network_allow`, the roster's and the preset's, is not
  applied: a command has the network without restriction. The list is not refused at load, because sandboxed turns
  of the same roster use it, and the `preset` reply's `network_allow` is the configured list whatever any
  conversation's opt-out is.
- No sandbox self-test is run for it, and a failed one does not withhold `exec` from it.
- The execution gate is the run's: closed by any turn's containment failure, it stops this turn's commands too.
- Under `"required"` a turn or apply instance of a persistent local MCP server that runs unconfined, which is to say
  one of a turn recorded `none`, keeps its state under v9's key with one more component, `unconfined`; a confined
  turn or apply instance of the same server is therefore never given a directory an unconfined one used, and the
  other way round. The run instance is one confined process for both kinds of turn and keeps v9's key unchanged, so
  a turn recorded `none` and a sandboxed turn share its state directory. So does every instance under
  `sandbox = "none"`. No key stops an unconfined process from writing any directory the engine's user can.
- A local MCP server whose `instance` is `"turn"` has its listing, turn and apply instances started unconfined, with
  no server self-test and no `network_allow`. A server whose `instance` is `"run"` is one confined process for the
  run and is not changed by the opt-out.

Two submits are refused for a turn that would be recorded `none` under `sandbox = "required"`, because the turn
could write the workspace with no review:

- `solo_exec_unsandboxed`: a solo preset that holds `exec`. This is v7's load refusal, moved to the submit.
- `solo_local_server_unsandboxed`: a solo preset that grants `mcp:<server>` or `mcp:<server>/<tool>` for a local
  server whose `instance` is `"turn"`; the reply names the preset and the first such server by name. A solo preset
  that grants only a server with `instance = "run"`, or only remote servers, is not refused. Under
  `sandbox = "none"` the roster refuses nothing for a local server in a solo preset.

Both are refused after every other test of a submit, so a replay of an admitted submission, a busy conversation or a
manifest hash that does not match is answered for that reason first. The same preset is admitted in a sandboxed
conversation, and in one whose stored opt-out the roster no longer permits.

At an apply, one more check is made for an effect of a local server whose `instance` is `"turn"`, before any process
is started: it passes only if the present run can start the apply instance in the turn's recorded state. An effect it
refuses is skipped with one of the rules `sandbox_opt_out_not_permitted` (the turn is `none`, the roster is
`sandbox = "required"` and the key is now `false`; under `sandbox = "none"` it never applies), `sandbox_not_available`
(the turn is `required` and the roster is now `sandbox = "none"`) or `sandbox_state_unknown` (the turn's state cannot
be established). For a server whose `instance` is `"run"` the check adds nothing for a turn with a recorded state:
v9's identity check alone decides, even for a turn recorded `none` applied after the key is withdrawn. For a turn from
before the feature (its state is derived, not recorded) a run-instance server passes the added check when the
established state matches the present roster's `sandbox` setting, and v9's identity check then decides; the check
fails with `sandbox_policy_changed` when they differ, and with `sandbox_state_unknown` when the state cannot be
established. The skipped effect stops the
effect set as any skipped effect does: the file changes of the turn have already been applied, and the effects after
it are left pending.

### What the opt-out costs the other conversations

With the key `true` the sandbox no longer stands between a conversation and the others. These are true, are shown by
the roster line `exec: conversations may opt out of the sandbox; a conversation that has runs unconfined`, and are not
solved:

- **The control socket.** With the key `true`, any program of the engine's user that can open the socket can take a
  conversation that has no open turn out of the sandbox, and put its own back. A process of an opted-out conversation
  is such a program: the operator chose one conversation, and the processes of that conversation can choose more.
- **What can be read.** An unconfined process can read another conversation's workspace, the journal with every
  transcript, staged change and observation, and any secret the engine's user can read, and send it anywhere, since its
  network is not restricted.
- **The engine's own state.** An unconfined command can write the journal, the pin file, the secret store, the roster,
  another conversation's persistent MCP directories and the `user` file of standing instructions (v15), as any file of the engine's
  user. The assumption that no participant can write them does not hold in an engine that has run such a turn, for any
  conversation.
- **Other workspaces.** An unconfined command can write any workspace, not only its conversation's, and the engine adds
  no exclusion between it and the turns of other conversations. What a sandboxed turn observes is still recorded once
  and an apply still checks what it replaces, exactly as when the operator's own editor changes the tree.
- **Processes.** An unconfined command can leave processes running after the call. They are outside every sandbox and
  outlive the turn and the opt-out.
- **A change of the roster's own setting.** A persistent directory a server used unconfined is given to a confined
  instance when the roster's `sandbox` goes from `"none"` to `"required"`.
- **Putting a conversation back.** Removing the opt-out changes what later turns can do. It undoes nothing an earlier
  turn did, and the history later turns read was written by turns that ran unconfined.

## Example: macOS

The macOS backend is a `sandbox-exec` profile generated per call. A toolchain
installed by Xcode needs `DEVELOPER_DIR` to find its tools, and one installed
by Homebrew lives outside the default locations, so the roster adds both:

```toml
[tools.exec]
path = "/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin"
read_only_paths = [
  "/usr",
  "/System/Library",
  "/Library/Developer/CommandLineTools",
  "/private/etc/ssl",
  "/opt/homebrew",
]
env_passthrough = ["DEVELOPER_DIR"]
```

`read_only_paths` replaces the default, so the defaults are repeated and
`/opt/homebrew` added to them; `path` names the Homebrew `bin` directory
first. Neither may contain the home directory, the workspace or a syndic area.
`DEVELOPER_DIR` is passed with the engine's value; no other variable is.

## Referee settings: `earlier_inputs_max_bytes`

`[tools.referee] earlier_inputs_max_bytes` is an integer from 0 to 65,536,
default 8,192; `0` turns the earlier inputs off, so a referee is shown none.
A value outside the range is refused at load. The run manifest records the
effective value once when the roster has a referee.
