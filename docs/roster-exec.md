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
