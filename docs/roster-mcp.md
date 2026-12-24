# Roster reference: `[mcp.<server>]`

This page documents the roster settings of MCP servers, as ratified in
`docs/design/v9-delta-mcp-tools.md`. Where this page and the design differ, the
design governs. The README has the short form; this page has every setting.

A server name matches `[a-z0-9_-]{1,32}`. A tool name matches
`[A-Za-z0-9_.-]{1,128}`; a server's tool with any other name cannot be allowed.
Either one outside its pattern is refused at load.

## Classes

Each tool the operator allows is named in `[mcp.<server>.tools]` with a class,
`"read"` or `"effect"`. A tool not named is not offered to any participant and
is never called. There is no wildcard.

- `read` means calling the tool changes nothing outside syndic that matters to
  you. A `read` call runs during a turn, after fixed checks and the referee.
- `effect` means calling it does. An `effect` call is staged during the turn,
  shown to the reviewers, and sent only when you apply the turn.

**The class is your statement and the server's annotations do not override it.**
Where a server's own annotations disagree with the class you gave, roster load
warns and your class stands. **An operator who marks an acting tool `read` has
allowed it to act during a turn.** It is called during the turn, with no
confirmation from you, and reviewers can be granted it.

## Settings of every server

| Key | Default | Meaning |
| --- | --- | --- |
| `transport` | none | `"stdio"` for a local server, `"http"` for a remote one. |
| `tools` | none | The tools offered, each `"read"` or `"effect"`. |
| `file_egress` | `false` | Whether file-derived content may be sent to the server in arguments. A server that has been given such content stays file-holding after the setting is removed; `syndic mcp clear-provenance` clears it. |
| `timeout_s` | `60` | Time limit of one call. At most `300`. |
| `protocol` | `"auto"` | `"auto"` detects the revision; `"2026-07-28"` or `"2025-11-25"` names one and sends no discovery. |

## Local servers (`transport = "stdio"`)

| Key | Default | Meaning |
| --- | --- | --- |
| `command`, `args` | none | The program and its arguments. |
| `env` | `{}` | Environment names whose values are secret references. |
| `instance` | `"turn"` | `"turn"`: one process per participant per turn. `"run"`: one process for the life of the engine, shared by every participant; refused with `workspace = "scratch"`. |
| `state` | `"fresh"` | `"fresh"`: an empty state directory per instance. `"persistent"`: a directory kept between instances, keyed by server, participant and workspace (by server alone for `instance = "run"`). |
| `workspace` | `"none"` | `"scratch"` gives a turn instance a read-only copy of the workspace. The server reads workspace content whatever `file_egress` says. |
| `network_allow` | `[]` | Host patterns the server may reach through its instance's proxy. Must be empty under `tools.exec.sandbox = "none"`. |

The server runs under the sandbox of `exec`, with `HOME` at its state directory.
Under `tools.exec.sandbox = "none"` it runs unconfined, and the participants
reply says so.

## Remote servers (`transport = "http"`)

| Key | Default | Meaning |
| --- | --- | --- |
| `url` | none | `https`, or `http` only when the host is the literal `127.0.0.1`, `::1` or `localhost`. No redirect is followed. |
| `auth` | none | A secret reference: a static credential, or a login written by `syndic mcp login`. |
| `address_allow` | `[]` | Ranges inside the private ranges (RFC 1918, unique-local) that the server's own host may resolve into. A range outside them is refused at load. |
| `auth_origins` | `[]` | Origins the login and refresh may use even where they resolve to private or loopback-literal addresses. |
| `scopes` | none | What login asks for. |
| `client_id` | none | A client identifier registered by hand. |

Link-local, multicast and unspecified addresses are refused whatever these
settings hold, and a hostname that resolves to loopback is refused.

## Grants

A preset names `mcp:<server>` for every allowed tool of a server or
`mcp:<server>/<tool>` for one, in `tools` and in `reviewer_tools`. Refused at
load: an `effect` tool in `reviewer_tools` or in a solo preset; an `effect` tool
of a server with `workspace = "scratch"`; any MCP tool granted to a participant
whose endpoint has no `referee_model`. A participant needs `tool_calls: yes`.

With `tools.allow_web_with_read = false`, a preset granting `read` and a remote
MCP tool, or `read` and a tool of a local server with a network list, is
refused, as is a local server with both the workspace and a network list.

## Offering a server's tools by index

A preset may list servers in `mcp_deferred`. For every tool set of that
preset, the tools of a named server are not sent to the model as provider
tools. The model is sent an index with one line per tool, the server, the tool,
its class and a one-line summary, and two built-in tools: `mcp_describe`, which
returns a tool's pinned definition, and `mcp_call`, which calls a tool by server,
tool and arguments. What is granted does not change: `tools` and
`reviewer_tools` name `mcp:<server>` or `mcp:<server>/<tool>` as before, and
every check before a call, the referee and the staging of effects work as they
do for a direct call. Refused at load: a name that is not a configured server,
a server no tool set of the preset is granted a tool of, and a name given twice.
The key is on the preset, so it is not part of a server's identity, and a server
may be deferred in one preset and not in another.

An endpoint may state `max_tool_definitions`, a positive integer: the most tool
definitions one request to it may carry. At load every tool set of every
preset is counted for each participant on that endpoint, and a roster over the
bound is refused with the count; deferring a server brings a preset under it.
Without the key nothing is checked.

```toml
[[endpoints]]
name = "local"
# ...
max_tool_definitions = 12

[mcp.docs]
transport = "stdio"
command = "docs-server"
[mcp.docs.tools]
search = "read"
publish = "effect"

[mcp.tickets]
transport = "stdio"
command = "tickets-server"
[mcp.tickets.tools]
lookup = "read"

# docs is offered by index; tickets is offered as provider tools.
[presets.review-deferred]
mode = "review"
author = "author"
required_reviewers = ["reviewer1"]
tools = ["mcp:docs", "mcp:tickets/lookup"]
reviewer_tools = ["mcp:docs/search"]
mcp_deferred = ["docs"]
```

The full roster of this example is `internal/config/testdata/deferred-tools.toml`.
See `docs/design/v13-delta-deferred-tools.md`.

## Pins

A tool is offered only while the server's listed definition hashes to the pin
recorded by `syndic mcp pin <server>`. A tool with no pin, absent from the
listing, or with a different definition is withheld and named in the
participants reply. A pin binds what a model is shown; it says nothing about
what the server does when called.

## The `[mcp]` limits

`max_definition_bytes` (16384), `max_tools` (256), `max_message_bytes`
(4194304), `max_stderr_bytes` (1048576), `max_argument_bytes` (16384),
`max_calls` (20, per turn for the author), `max_reviewer_calls` (10, per round
for a reviewer), `max_effects` (8), `max_string_bytes` (2048) and
`max_history_result_bytes` (4096).
