# syndic

A terminal chat and coding assistant in which one model writes the answer and other models must approve it before it counts.

You configure a set of model participants. For each prompt, one participant authors a candidate answer, every required reviewer approves or blocks that exact candidate, and the author revises until the reviewers agree or the turn ends without approval. File edits are staged during the turn and reach your files only when you apply them.

![The chat tab after a reviewed turn](docs/screenshots/chat-approved.png)

## How a turn works

syndic is two programs. `syndicd` is a local daemon that talks to the models, runs the review and records it in a SQLite journal. `syndic` is the terminal client. It attaches to the daemon over a Unix socket, and you can close it and reattach without interrupting a running turn.

A turn in review mode:

1. The author answers your prompt. If the preset grants tools, it can read files, run commands, fetch pages and stage edits first.
2. The daemon freezes the answer, together with any staged changes, as a candidate.
3. Each required reviewer receives your prompt, the conversation, the candidate and its diff, and returns a verdict: approve, request a revision, or block with a severity, the evidence and a remedy.
4. If every required reviewer approves that candidate, the turn is approved.
5. Otherwise the author receives all the feedback and writes a new candidate, which every reviewer reviews from scratch. Approvals of an earlier candidate do not carry over, and a block stays open until the reviewer who raised it withdraws it.
6. A turn that still lacks approval after the allowed revisions (two by default) ends incomplete. So does a turn whose author returns a revision identical to the candidate it replaces, without another review.

There is no majority vote. A reviewer that fails or times out is never counted as approving and is never dropped from the count. A verdict that cannot be parsed is asked for once more; if it still cannot be parsed, the turn ends incomplete.

Every finished turn in the chat carries its outcome line. Reviewed turns also end the line with the number of reviews when it is known, as in `· 2 reviews`.

| Outcome line | Meaning |
|---|---|
| `✓ approved by <reviewers> against <hash>` | Every required reviewer approved this exact candidate. When the author revised, the line gives the number of revisions before `against <hash>`, for example `approved by <reviewers> after 2 revisions against <hash>`. |
| `· UNREVIEWED (solo)` | A solo preset produced it. No one reviewed it. |
| `! INCOMPLETE, not approved` | The review did not finish: an open block, a failed reviewer, a deadline or a budget. The reason and any open blocks follow, and the candidate, if there is one, is shown below them. |
| `! HUMAN OVERRIDE: <reason>` | You accepted an incomplete turn's candidate with `/override`. Your reason is recorded and shown. |
| `× CANCELLED, not approved` | You cancelled the turn after it had a candidate. |
| `× cancelled before candidate` | You cancelled the turn before the author finished. |

![An incomplete turn and an overridden turn](docs/screenshots/chat-outcomes.png)

## Requirements

- Linux or macOS. Windows is not supported.
- Go 1.25 or later to build.
- A running model server that speaks the OpenAI-compatible Chat Completions API (`/v1/chat/completions`), with the models you want to use already available on it. This is the only kind of participant syndic drives.
- For the `exec` tool and local MCP servers, an OS sandbox. On Linux: kernel 5.8 or later with unprivileged user namespaces enabled. On macOS: `/usr/bin/sandbox-exec`, and a build with cgo enabled, which is the default when the Xcode command line tools are installed.

## Install

```sh
go install github.com/boldfield/syndic/cmd/syndic@latest
go install github.com/boldfield/syndic/cmd/syndicd@latest
```

The binaries go into `GOBIN` when it is set, otherwise into `$(go env GOPATH)/bin`. That directory must be on your `PATH`.

Or build from a checkout and put its `bin` directory on your `PATH`:

```sh
git clone https://github.com/boldfield/syndic
cd syndic
go build -o bin/ ./cmd/syndic ./cmd/syndicd
export PATH="$PWD/bin:$PATH"
```

## Quick start

This example uses a local [Ollama](https://ollama.com) server with two models already pulled. Any OpenAI-compatible server works the same way.

### 1. Write a roster

The roster is a TOML file that names your endpoints, the participants on them, and the presets that say who authors and who reviews. Save this as `~/.config/syndic/syndic.toml`, creating the directory if it does not exist:

```toml
default_preset = "review"

[[endpoints]]
name = "ollama"
base_url = "http://localhost:11434/v1"
dialect = "chat_completions_v1"
models = ["qwen2.5-coder:14b", "llama3.1:8b"]
declared_location = "local"
declared_execution = "local"
declared_billing = "none"
network_dependency = "none"
tokens_per_byte_max = 1.0

[[participants]]
id = "coder"
model = "qwen2.5-coder:14b"
route = "api"
endpoint = "ollama"
eligible_roles = ["author", "reviewer"]
pool = "default"
context_tokens = 32768
bytes_per_token = 4.0

[[participants]]
id = "critic"
model = "llama3.1:8b"
route = "api"
endpoint = "ollama"
eligible_roles = ["author", "reviewer"]
pool = "default"
context_tokens = 32768
bytes_per_token = 4.0

[pools.default]
concurrency = 1

[presets.review]
mode = "review"
author = "coder"
required_reviewers = ["critic"]

[policy]
local_only = true
```

A profile's `dialect` is `chat_completions_v1`, `responses_v1` or `anthropic_messages_v1`. Under `responses_v1`, `max_tokens_field` is not allowed, a participant may set `reasoning_effort`, and a profile may set `referee_reasoning_effort`. Each takes `unset`, `none`, `minimal`, `low`, `medium`, `high`, `xhigh` or `max`, and is `high` when absent. Both fields are refused under `chat_completions_v1` and `anthropic_messages_v1`.

### The Anthropic Messages dialect

An Anthropic endpoint takes `dialect = "anthropic_messages_v1"`, with a `base_url` that ends in `/v1` (for example `https://api.anthropic.com/v1`). The server's OpenAI-compatible route caches nothing, so an Anthropic endpoint left on `chat_completions_v1` gets no prompt cache; use this dialect to get one.

- `prompt_cache` is valid only on a profile of this dialect and takes `off`, `5m` or `1h`. Absent, it is `5m`. `off` sends no cache marker; `5m` and `1h` mark the prefix of a request so the server keeps it for that long. The field on a profile of another dialect is refused at load.
- Refused at load on this dialect: `max_tokens_field`, `reasoning_effort` on a participant of the endpoint, `referee_reasoning_effort` on the profile, and an `extra_headers` entry named `x-api-key`, `anthropic-version`, `content-type` or `authorization` (in any letter case). The dialect sends no reasoning effort.
- The secret goes in the `x-api-key` header, taken from `auth` as for any endpoint; no `Authorization` header is sent. A profile with no `auth` sends no `x-api-key`.
- A participant whose profile changes to this dialect, or whose profile's `prompt_cache` changes, is unprobed until it is probed again: a record taken under another dialect or setting does not match.

A request can reuse a cached prefix in two cases: the steps of one tool loop (each request is the one before it with the model's step and the results appended), and requests that share tools and system text, such as a referee's decisions. It cannot reuse history across turns, a step whose tools changed from the step before, or a request that starts after the setting's time has passed since the last one that wrote or read the entry. Whether the server actually serves a hit is the server's behaviour; the engine only sends the markers. A cached token still counts in full against `turn_max_estimated_tokens`.

What to change for your own setup:

- `models` lists the models the endpoint may be asked for. Each participant's `model` must be one of them, and must exist on the server.
- `context_tokens` is the context length the server actually gives the model. syndic refuses a request it estimates will not fit, so set it to what the server is configured for, not to the model's advertised maximum.
- `tokens_per_byte_max` is the conservative bound used for that check: the most tokens a byte of prompt can cost. `bytes_per_token` is used to estimate token use when a probe has not measured the model. The values above are safe starting points.
- The author and the reviewer must be different participants. They may use the same model, but a model reviewing its own work is a weak check; use different models where you can.

### 2. Start the daemon

```sh
mkdir -p ~/.local/state
syndicd
```

The daemon loads the roster, probes each participant it has no record for, prints the socket it listens on, and waits. It runs in the foreground; stop it with Ctrl+C. Only one daemon runs per user: a second one exits with `an engine with PID <n> is already running`.

A probe learns what a model supports and how it counts tokens. It sends several requests, one of them deliberately longer than `context_tokens`, to see how the server handles an over-long prompt. A participant with no probe record cannot take part in a turn. A model that fails the probe's tool-call check cannot be used in a preset that grants tools. If the probe could not tell whether a server silently truncates over-long prompts, a turn that names that participant as a reviewer is refused until you set `accept_unknown_truncation = true` on it.

### 3. Start the client

In another terminal, from the project directory you want to work in:

```sh
syndic
```

Type a prompt and press Enter. The progress line shows the author and then each reviewer working; the answer appears with its outcome line when the turn ends.

![A turn in progress](docs/screenshots/chat-reviewing.png)

The client needs a real terminal. Below 80×24 the reviews drawer and the command list do not open. With `TERM=dumb` or `NO_COLOR` set, answers are shown as plain text and the mouse is unavailable.

### Using a hosted endpoint

To use a hosted API, add an endpoint for it, point participants at it by setting their `endpoint` and `model`, and replace the `[policy]` table:

```toml
[[endpoints]]
name = "hosted"
base_url = "https://api.example.com/v1"
dialect = "chat_completions_v1"
models = ["model-a", "model-b"]
auth = { source = "env", name = "EXAMPLE_API_KEY" }
declared_location = "cloud"
declared_execution = "remote"
declared_billing = "metered"
spending_control = "external"
network_dependency = "other"
tokens_per_byte_max = 1.0

[policy]
local_only = false
allowed_destinations = ["hosted"]
```

- The roster never holds a key, only a reference to one. `source = "env"` reads the variable from the daemon's environment, so export it before starting `syndicd`. `source = "file"` reads a file of that name in the secrets directory.
- `spending_control = "external"` states that you limit spending somewhere else. syndic bounds the tokens a turn may use but does not cap what you spend, and it will not probe or use a metered endpoint without that setting.
- The daemon does not probe metered endpoints on its own. Start it once with `syndicd --probe-missing`, or stop the daemon and run `syndic probe --endpoint hosted --model model-a` for each model.
- With `local_only = true`, only endpoints with `declared_execution = "local"` and a `declared_location` of `local` or `lan` are used. With `local_only = false`, an endpoint whose `declared_location` is `corporate` or `cloud` must be listed in `allowed_destinations`.

## The terminal interface

The client has three tabs, and a fourth when the turn on screen has staged changes. Tab and Shift+Tab move between them.

| Tab | Shows |
|---|---|
| chat | The conversation: your prompts, each answer rendered as Markdown, and its outcome line. |
| transcript | The record behind the current turn: each model call with its recorded messages and output, tool calls and results, verdicts and token counts. |
| participants | Each participant's model, state, roles and tools, and the detail of the one selected. |
| changes | The turn's staged change set, file by file, and whether it has been applied. |

On the chat tab, Ctrl+O opens the reviews drawer. It shows each reviewer's verdict for the selected turn, round by round, with the blocks they raised. Up and Down choose the turn; Left and Right choose the round.

![The reviews drawer on a turn that was blocked, revised and approved](docs/screenshots/reviews-drawer.png)

The transcript tab shows what was sent and what came back for each model call of the turn:

![The transcript tab](docs/screenshots/transcript.png)

The participants tab shows who is configured and what each is doing:

![The participants tab](docs/screenshots/participants.png)

### The terminal's title and tab status

The TUI sets the terminal's title to the shown conversation's name (`syndic <short id>` for one without a name, `syndic` when there is none) and restores the title on exit. In iTerm2 the tab also shows whether the shown conversation's turn is working, done, failed or idle; iTerm2 itself returns done and failed to idle at the next key press. Nothing is written when standard output is not a terminal or `TERM` is `dumb` or unset, and the other commands (`syndic run`, `syndic conversations` and the rest) write nothing. There is no setting. The test suite checks the bytes the TUI writes; it did not test the behaviour in a real iTerm2 or inside tmux. See `docs/acceptance/v6-addendum-10.md`.

### Keys

| Key | Action |
|---|---|
| Enter | Submit the prompt, or run the command. |
| Alt+Enter | Insert a newline. A multi-line paste is kept as typed. |
| Tab, Shift+Tab | Switch tabs. With the command list open, Tab completes the selected command. |
| Up, Down, PgUp, PgDn | Scroll the active tab. On the participants tab, Up and Down select a participant. |
| Home, End | In the transcript, go to the first or last line. |
| Ctrl+O | Open or close the reviews drawer on the chat tab. |
| `/` | Start a command; a list of matching commands opens. |
| `?` | On an empty input, show or hide a line of key hints. |
| Esc | Close a panel, a list or the drawer. Answers no to a question. |
| `y`, `n` | Answer a yes or no question. |
| `a`, `d`, `n` | In the apply prompt: apply, discard, not now. |
| Ctrl+A, Ctrl+E | Move to the start, to the end of the line. |
| Ctrl+B, Ctrl+F, Left, Right | Move back, forward one character. |
| Alt+B, Alt+F | Move back, forward one word. |
| Ctrl+H | Delete the character before the cursor. |
| Alt+D, Alt+Delete | Cut the word after the cursor. |
| Alt+Backspace | Cut the word before the cursor. |
| Ctrl+T | Transpose the characters around the cursor. |
| Alt+U, Alt+L, Alt+C | Upper-case, lower-case, capitalise the word. |
| Ctrl+K, Ctrl+U, Ctrl+W | Cut to the end of the line, to its start, or the word before the cursor. |
| Ctrl+Y | Paste what was cut; cuts made in a row add up. |
| Ctrl+_ | Undo the last change to the input. |
| Ctrl+P | On the first row of the input, recall the previous submission; on any other row, move up. |
| Ctrl+N | On the last row of the input, recall the next submission, or the draft after the newest; on any other row, move down. |
| Ctrl+R | Search the history backwards; Enter keeps the match, Esc cancels. |
| Ctrl+C | Clear the input. On an empty input, press twice to detach. |
| Ctrl+D | On an empty input, press twice to detach, as `/quit` does at once. With text typed, delete the character under the cursor. |

Up and Down scroll the active tab and do not move the cursor in the input; Ctrl+P and Ctrl+N move it by row.

The `Alt` keys (Alt+Enter, Alt+B, Alt+F, Alt+D, Alt+Backspace, Alt+Delete, Alt+U, Alt+L, Alt+C) reach the TUI only when the terminal sends Option or Alt as Meta. On macOS that is a setting of the terminal program.

Detaching never cancels a turn; only `/cancel` does. The daemon keeps working, and the next `syndic` started in that directory reopens the conversation.

### Commands

| Command | Action |
|---|---|
| `/new` | Start a new conversation. |
| `/conversations` | Choose among this directory's conversations. |
| `/name [<text>\|--clear]` | Show this conversation's name (`/name` alone), set it (`/name <text>`) or remove it (`/name --clear`). |
| `/hide` | Hide this conversation and leave it for an empty one the next submit creates; the notice names the id, and `/switch <id>` opens it again. A running turn or apply continues. |
| `/unhide` | Show this conversation again; it stays open. |
| `/sandbox [on\|off]` | `/sandbox` alone shows this conversation's sandbox opt-out and what its next turn would be recorded as. `/sandbox off` asks first, then takes the conversation out of the sandbox; with no conversation open it creates one, with no turn, and sets it. `/sandbox on` puts it back, with no question. Needs an engine that supports `conversation_sandbox`. |
| `/switch <id or name>` | Open the conversation with this id, a unique prefix of it, or this name. |
| `/workspaces` | List the workspaces that have a conversation, latest activity first. Read-only. |
| `/trim <turn>` | Leave the turns before this one out of later history, after a confirmation. |
| `/retry [<turn>]` | Submit the last turn of this conversation, or the named one, again: a new turn for the same request whose author is given the earlier candidate and what its reviewers said. The text in the input is left alone. |
| `/mode <preset>` | Use this preset for the next prompt only. |
| `/auto on\|off` | Let the selector choose the preset of each prompt, for this process. Needs a `[selector]` in the roster; a prompt with `/mode`, a quick profile or attachments is not selected. |
| `/quick <name>\|off` | Select or deselect a quick profile for this client. |
| `/rounds [n]` | Show the revisions allowed per turn, or set them for this client. |
| `/cancel` | Cancel the running turn. |
| `/why` | Show why the last turn ended, or the state of the running one. |
| `/override <reason>` | Accept an incomplete turn's candidate. A reason is required. |
| `/apply` | Show the staged changes, then apply, discard or leave them. |
| `/discard` | Discard the staged changes. |
| `/budget` | Show the tokens reserved and charged for the turn, and its limit. |
| `/participants` | Go to the participants tab. |
| `/release <pool> [attempt]` | Release capacity still held by a request that was cancelled without confirmation. |
| `/drafts on\|off` | Show or hide the author's draft while the review is still running. |
| `/raw on\|off` | Show answers as plain text instead of rendered Markdown. |
| `/notify on\|off` | Ring the terminal bell when a turn ends. Off by default. |
| `/mouse on\|off` | Enable the mouse for tabs and the drawer. Off by default. |
| `/reload [force]` | Ask the engine to check the roster file and, if it is accepted, end its run and start a new one under it in the same process. Refused: the refusal lines are shown in the chat, or the reason on the message line. Accepted: the strip shows `engine: reloading`, then `engine: reloading (probing)` while the new engine probes, and `engine: restart not confirmed` when no engine has answered for 15 seconds; the TUI reconnects as after any restart. `force` ends an open turn incomplete. No confirmation is asked. |
| `/resume [<participant> [clear-cooldown]\|participant <id> [clear-cooldown]\|endpoint <name>\|scope <name> clear-cooldown]` | Without an argument, reconnect to the daemon. With one, move a suspended participant's rows, or an endpoint's row, to trial. `clear-cooldown` also deletes the cooldowns that stop the participant, or every cooldown of the named scope, after a confirmation; with an endpoint it is not accepted, and nothing is sent (OQ-20). How the target is read is below the table. |
| `/suspend <participant>\|participant <id>\|endpoint <name> <reason>` | Suspend a participant's member row, or an endpoint's row, after a confirmation. Nothing is sent to it until `/resume`. Everything after the target is the reason. How the target is read is below the table. |
| `/quit` | Detach. A running turn keeps running. |
| `/help` | List commands, flags and keys. |

The target of `/resume` and `/suspend` is read by position, and the roster is not consulted (OQ-21). When the first word after the command is `participant`, `endpoint` or `scope`, the next word is the name of one, whatever it is; otherwise the first word is a participant's id. After the target, `/resume` takes one more word at most, `clear-cooldown`: it is accepted after a participant, required after a scope and refused after an endpoint (OQ-20). `/suspend` takes a participant or an endpoint, never a scope, and everything after the target is the reason. No name is reserved, so a participant whose id is `participant`, `endpoint` or `scope` is `/resume participant <id>` and `/suspend participant <id> <reason>`; the bare form cannot name it, and the participants tab prints the `participant` form for it. The participants tab prints a command line for a row only when that exact line, read as a typed line is read, is the row's own request, the same command, kind of target, name and `clear-cooldown` modifier (OQ-24); for any other row, such as one whose name holds whitespace, is escaped by the display or is empty, it prints no command line. Each confirmation, and the answer shown after the reply, names the kind of target with its name: `participant <id>`, `endpoint <name>` or `scope <name>`.

### Conversations

A conversation belongs to the directory the client was started in, and that directory is its workspace: the files the tools can see. `syndic` reopens the most recent conversation for the current directory, `syndic --new` starts an empty one, and `syndic conversations` lists them.

A conversation can be given a name once it exists, that is, after its first prompt. `/name <text>` sets it, `/name --clear` removes it and `/name` alone shows it. Spaces at either end of the text are dropped; a tab, a line break or a character that changes the direction of text is refused, and a name is at most 80 cells wide. The name is shown on the conversation line and in the conversation list, where the filter finds a conversation by it, and `syndic conversations` prints it in quotes.

`/switch` and both `--conversation` flags (`syndic --conversation` and `syndic run --conversation`) take a selector: an id, a unique prefix of one, or a name. A full id always wins. A name is looked up among the conversations of the directory and those with no workspace. Names need not be unique: when two of those conversations share the name, it is refused as ambiguous until one is chosen by id or renamed. A name of a conversation of another directory is not found. These need an engine that supports `conversation_select`; against an older one, only an id or a prefix is understood.

`/workspaces` and `syndic workspaces` list every workspace that has a conversation, latest activity first, whether or not its directory still exists. Conversations with no workspace are listed as `(no workspace)`. They need an engine that supports `workspaces`; without it `/workspaces` says so and `syndic workspaces` exits 2.

Hiding takes a conversation out of the lists and out of the default choice, and nothing else. `/hide` hides the open conversation and leaves it for an empty one, as `/new` does; `/unhide` shows it again and keeps it open. In the conversation list `h` changes between the default list and one that includes hidden conversations (marked), `x` hides the selected row's conversation or, on a hidden one, shows it, without moving the chat, and `Tab` gives the keyboard from the filter back to the list, keeping the filter's text and the selection (`/` gives it to the filter again). While the filter has the keyboard, `h` and `x` are text. In `/workspaces`, `h` adds the count of hidden conversations to each row. `syndic hide` and `syndic unhide` do the same from the command line, by name (hide only), id or prefix, or for a whole workspace with `--workspace <dir>` (the text as given, not made absolute) or `--no-workspace`; they print how many conversations changed. Exit codes: 0 for a success, a count of 0 included; 2 for a usage error, an engine without hiding, `not_found` and `ambiguous`; 1 for any other refusal or failure, and for a change that may have been sent and had no reply (it is reported as not known and is not sent again). All of this needs an engine that supports `conversation_hidden`; without it the TUI says hiding is not supported and the commands exit 2.

Hiding is not deleting, and it is not a control of access: nothing is removed, and anyone who has a conversation's id reaches it as before. A hidden conversation is reached by its id, or a prefix of it, and not by its name: it gives up its name for selection while it is hidden, and keeps it. Opening one by id with `/switch` or `syndic --conversation` leaves it hidden. A submit to a hidden conversation shows it again. Hiding a workspace hides the conversations it has now; a conversation created there later, or one that adopts the directory later, is not hidden and brings the workspace back into the list. Hiding changes nothing a model sees.

### Retrying a turn

`/retry` starts a new turn for the same request as a turn that ended `incomplete` or `cancelled` and has a candidate: with no argument the last turn of the open conversation, or the turn named by an id or unique prefix. The new turn is an ordinary turn with its own run, reviewers, rounds, budget and end. It takes the earlier turn's input, attachments and conversation, and, unless you pick a preset with `/mode` or a quick profile, its preset. Its author is also shown the earlier turn's last candidate and what its reviewers said of it, with the diffs of any change set; its reviewers see what the reviewers of any turn see. In the chat the new turn shows `retry of turn <id>` under its input.

The earlier turn stays as it ended. It keeps its candidate and its change set, and can still be overridden, applied after an override, or discarded; approval of the new turn is approval of its own candidate by its own reviewers. A turn that ended before any candidate was frozen cannot be retried (the engine refuses it as `not_retryable`); submit the request again. Text in the input is left alone. `/retry` needs an engine that supports `retry`; without it the TUI says so and sends nothing.

### For programs that drive the engine

A program that submits turns on a person's behalf, and keeps its own record of them, has four requests that the terminal interface does not need. `submission` looks a submit up by its `submission_id`, and closes an id so that a submit of it that is lost or late is never admitted. `conversation_create` makes a conversation, either a root with no turn or a fork of a finished turn, which continues from that turn and does not see the turns the parent has after it. `preset` reads what a preset resolves to, and `require_manifest_hash` on `submit` makes the engine refuse the submit unless its configuration is the one the program checked. An engine lists `submissions`, `forks` and `presets` in `hello` when it has them. They give no authorization (whoever can open the control socket can use them), they do not merge conversations, nothing is copied at a fork, and the length of a line of forks is not capped. See `docs/protocol.md`, section "v24: submissions, forks and presets", for the wire and for how to recover from a lost reply.

The daemon runs one turn at a time, across all conversations. A prompt submitted while another turn is running is refused as busy.

Every turn sends the conversation so far to the models. When it no longer fits a participant's context the prompt is refused; use `/trim` to leave older turns out, or `/new`.

## Presets and modes

A preset names a mode and the participants in it. `default_preset` is used unless a quick profile or `/mode` selects another, and it must be a review preset.

**Review.** One author and one or more required reviewers, as described above.

**Solo.** One author and no reviewers. The answer is marked `UNREVIEWED (solo)`. A solo preset cannot grant `write`, and cannot grant MCP effect tools. Add it beside the review preset and select it with `/mode solo`:

```toml
[presets.solo]
mode = "solo"
author = "coder"
```

**Deliberate.** For questions where you want alternatives before an answer. Every proposer writes a proposal without seeing the others. Each proposer then critiques the other proposals. The integrator, who is one of the proposers, writes a single candidate and records how each objection was handled. The required reviewers, by default every proposer except the integrator, then review that candidate as in review mode. The reviews drawer shows the proposals, the critiques and the dispositions.

```toml
[presets.deliberate]
mode = "deliberate"
proposers = ["coder", "critic"]
integrator = "coder"
```

A deliberate preset needs at least two proposers. Every proposer must list `reviewer` in `eligible_roles`, and the integrator must list `author` as well.

![The reviews drawer on a deliberate turn](docs/screenshots/deliberate-drawer.png)

**Quick profiles.** A quick profile is a named shortcut for a preset:

```toml
[quick.fast]
preset = "solo"
drafts = false
```

Select it for the running client with `/quick fast`. To select it for a project, put `profile = "fast"` in `.syndic/quick.toml` in the project directory; the client asks for your approval the first time it sees that file, and again if the file or the profile changes. `/mode` takes precedence over a quick profile, and a quick profile over `default_preset`.

## Tools

A participant has no tools unless its preset grants them. `tools` grants to the author and `reviewer_tools` to the reviewers. In a deliberate preset, `tools` applies to the integrator and `reviewer_tools` to everyone else.

| Grant | Tools | Who may have it |
|---|---|---|
| `read` | `read_file`, `list_dir`, `search_files` | Author and reviewers |
| `write` | `write_file`, `edit_file`, `unstage` | Author only; not in solo |
| `exec` | `bash` | Author and reviewers; requires `read` |
| `web` | `web_fetch`, `web_search` | Author and reviewers |
| `mcp:<server>` or `mcp:<server>/<tool>` | Tools of an MCP server | Read tools for anyone; effect tools for the author only, and not in solo |

`exec`, `web` and MCP grants each need a referee: a model that checks every command, request or call before it is sent. Name it on the endpoint the participant uses. To try the tools with the quick-start roster, add one line to the `ollama` endpoint and add a preset:

```toml
# in the [[endpoints]] table named "ollama"
referee_model = "llama3.1:8b"
```

```toml
[presets.code]
mode = "review"
author = "coder"
required_reviewers = ["critic"]
tools = ["read", "write", "exec"]
reviewer_tools = ["read", "exec"]
```

Restart the daemon and select the preset with `/mode code`.

### Reading files

The read tools work inside the workspace. Paths outside it are refused, and so is any path that passes through a symbolic link. Protected paths are never read. By default these are `.git/`, `.syndic/`, `.env*`, `**/*.key`, `**/*.pem`, `**/id_rsa`, `**/id_dsa`, `**/id_ecdsa`, `**/id_ed25519`, `**/id_ecdsa_sk`, `**/id_ed25519_sk` and `syndic.toml`. A non-empty `tools.protected_paths` replaces the list. A pattern that does not start with `/` matches at any depth, so `*.pem` and `**/*.pem` protect the same files.

A preset that lets file content reach a participant is refused unless that participant's endpoint is declared `declared_execution = "local"` or is named in `tools.file_egress_destinations`. This covers reviewers too, since they see what the author read.

### Writing files

`write_file` and `edit_file` do not touch your files. They stage changes in a change set that is frozen with the candidate, so the reviewers approve the exact diff. Once the turn is approved, or you have overridden it, `/apply` shows the diff and asks whether to apply it, discard it or leave it for later. Applying is the only way a staged change reaches the workspace.

If a file has changed on disk since the turn read it, the apply is refused and names the file.

![The apply prompt on the changes tab](docs/screenshots/changes-apply.png)

### Running commands

`bash` runs a command in a private copy of the workspace that includes the staged changes, so the author can run the tests against its own edits and the reviewers can run them again. `.git/` is left out of the copy by default, so git commands do not work there.

With the default settings, each command is checked by the referee and then run under the OS sandbox: no network, nothing readable outside the copy and a short list of system directories, a fixed minimal environment, a time limit and an output limit. Whatever the command writes is discarded when it ends. A command cannot change your files or the change set.

The main settings, in `[tools.exec]`:

| Key | Default | Meaning |
|---|---|---|
| `timeout_s` | `120` | Time limit of a command that asks for none. |
| `max_timeout_s` | `600` | The longest limit a command may ask for. |
| `max_output_bytes` | `61440` | How much output is kept. |
| `max_calls` | `20` | Commands per turn for the author. |
| `max_reviewer_calls` | `10` | Commands per round for a reviewer. |
| `network_allow` | `[]` | Hosts a command may reach, through a proxy that allows only these. |
| `env_passthrough` | `[]` | Environment variables of the daemon that a command receives. |
| `sandbox` | `"required"` | `"none"` turns the sandbox off. See [What approval does and does not mean](#what-approval-does-and-does-not-mean). |
| `conversation_opt_out` | `false` | `true` lets you take one conversation at a time out of the sandbox (`/sandbox off`). See [the roster reference](docs/roster-exec.md#a-conversation-without-the-sandbox). |

### Fetching web pages

`web_fetch` gets a public URL. Before a request is sent it is checked against fixed rules, which among other things look for content of files read during the turn inside the URL, and then by the referee. If the referee is unavailable or its reply is unclear, the request is refused. A redirect to another host is reported to the model and not followed.

`tools.web.allowed_hosts` restricts fetches to the hosts you list. Without it, any public host that passes the checks may be fetched.

#### Web with file content

A preset may give a participant web beside `read` or `write`. The participants view then says `web + file content: allowed, pre-send checks + referee`. Both layers are heuristics that reduce exposure; neither is prevention.

The first fixed rule refuses a URL or a query that holds 16 bytes of file content read in the turn, as they stand or in the encodings it undoes. Before v27 that was all or nothing; now the rule lets through bytes that are *public* for the turn:

- what the user wrote: the input of this submit and of the turns the submit includes (not an attachment);
- what the engine already sent, for the host it was sent to: the URL of every earlier `web_fetch` call in the conversation's line that the journal records as `executed`, in an earlier turn or earlier in this one, for a later fetch to the same scheme, host and port, and the query of every such `web_search` call, for a later query to the same search provider host. The URL is the first request as the engine sent it, scheme, host, path and query, and nothing else: a call that followed a redirect adds its first request alone, and the targets it was redirected to add nothing; the fragment, a zone of an address literal and any spelling the engine changed or dropped before sending were never sent and are not public. A call that was refused, that failed after it was sent, or that was abandoned adds nothing;
- what a search or a fetched page returned in this turn: the result of every `web_search` call of this turn that is recorded as `executed` and, unless the key below says not, of every such `web_fetch` call, less whatever the call's own request held. Only results of calls executed in this turn count: a result of an earlier turn is not public, and only its URL or query comes forward, by the item before; a call that was refused, that failed, or that was abandoned adds no result.

The result of an MCP call, a command's output, a git result, an instruction file and an attachment are never public. The referee is unchanged, and so is the audit: every call that passes the fixed rules is still put to the referee, and every call and every refusal is still journaled with its full URL. A call that the canary passes by a public window, in the URL the model gave, in a redirect target or in a query, is still put to the shape check, the limit of ten fetches to one host and the referee, and it is marked: its journal record and its reply carry `canary_public`, shown in the TUI as `canary: public`.

Of earlier turns' answers, only the answer of a file-tainted turn that the submit's history document includes reaches a later turn's corpus. The rest of an earlier turn is unchanged by v27: the `change` fields and `effect` fields of the turns the history document includes are corpus as before, whether or not the turn has the record described below, and a retry of a file-tainted turn seeds the corpus with the whole retry context, as v23 has it. A turn is file-tainted when it has attachments, when it granted `read` or `write` to any participant (a grant of a tool of a file-holding MCP server counts as `read`, see `docs/roster-mcp.md`), or when it follows one of these in the conversation's line, which a fork inherits up to its fork point. The answer of a turn that is not file-tainted adds nothing, before v27 as now, and a turn the history document leaves out adds no answer either. An included file-tainted turn's answer is protected in later turns only where it holds file bytes, as they stand or in the encodings the check undoes. Before v27 the whole of such an answer was protected; now a sentence the model wrote in its own words is not. This applies to an included file-tainted turn that has a usable record of what its answer kept, written when the turn finished. An included file-tainted turn without one keeps its whole answer protected, as before: a turn that finished before the journal was upgraded to v27, a turn whose record cannot be read, and a turn that finished when the engine did not hold its file content, such as an unfinished turn overridden after the engine was started again.

`tools.web.fetched_pages_public` (boolean, `true` when absent) says whether a fetched page counts as public. With `false`, a name that only a fetched page returned, and that a file also holds, cannot be searched for or fetched until a search result returns it. That is its cost. It closes two of the cases below (a fetched page that is not public, and a page returning what was sent earlier) and does not close a search response that is not all index. It is recorded in the run manifest when `false`, and the participants view says `fetched pages count as public` or `fetched pages do not count as public`. A value that is not a boolean is refused when the roster loads. `tools.allow_web_with_read = false` remains the setting that prevents the combination.

What this costs, plainly:

- **Names a file shares with the web.** A turn can search for, and fetch a page about, a name that occurs in a file once a search result or a page of the turn has returned it, the user has written it, or, for a request to the same host, the engine sent it there before. A search tells the search provider that someone is interested in the name. Where a file's list of the software it uses is itself confidential, that is a loss.
- **A fetched page that is not public.** A host on a public address that answers by where the request comes from (an organisation's own service), and a URL that is itself the grant (a presigned link the user pasted), return content that is not public. Where such a page holds bytes a file also holds, a later URL carrying them to another host passes the rule, which v5 refused. This is open whenever fetched pages count as public; `fetched_pages_public = false` closes it.
- **A search response that is not all index.** If the provider returns, in a successful response, bytes that are not from its public index and that a file also holds, a later call may carry them anywhere. The key does not close this. No such field is known in the provider the engine has; an operator who adds a provider should know it.
- **A host that repeats a request back, in another form.** The result of a call is public less the windows its own request held, in the views the check takes. A host that returns what it was sent in a form no view holds, reversed for one, makes those bytes public for every recipient.
- **What was sent stays with its recipient, unless a page returns it.** Bytes sent to one scheme, host and port are public only for a later request to the same three. A host keeps what it was sent and may return it in answer to a later request; a search provider may return an earlier query in answer to another. The bytes are then public for every recipient in that turn, and a value sent to one host before a file held it can go to a second host after the file is read. `fetched_pages_public = false` closes this for a fetched page and not for a search response.
- **Otherwise, no new way to move a secret.** Apart from those cases, a page that wants a secret out of a file cannot make the secret public: it would have to return the secret's own bytes, and it has them only where the cases above gave them to it. A page can return a list of guesses and learn which one a model then uses, but a model that follows such a page can already answer a question of that kind by its choice between two URLs the canary does not refuse, so the public set adds no channel.
- **What the user typed.** A string the user wrote that is also in a file, a secret included, is no longer refused in a web call.
- **File bytes the corpus holds no window of.** Bytes of a file that reached the turn in two pieces (a file read in two ranges whose boundary they cross, or two earlier answers that each held a part) are not a window of the corpus, and are kept only where a rule keeps them on other grounds. A later turn may then send them.
- **An earlier answer in the model's own words.** For an included file-tainted turn with a usable record of what its answer kept (see above), a later turn can quote a sentence the model wrote, to a search provider or in a URL, unless it holds 16 bytes of a file as they stand or in an encoding the check undoes. An answer that describes a private file in the model's words is no longer covered by the canary in later turns, nor is file content held in a form the rules do not keep (reversed, re-spelled, translated, encoded three levels deep).

The kept forms are a list, and a URL of a later turn can frame bytes it takes from an answer in a way the answer did not; where bytes no rule kept decode to file bytes only under that framing, the check does not refuse the URL.

### Searching the web

`web_search` sends a query to Brave Search and gives the model Brave's reply. The same fixed checks and the same referee that stand before a fetch stand before a query. The query itself is sent to Brave, so what the model writes in it leaves your machine.

It is offered only when the roster has a search table:

```toml
[tools.web.search]
provider = "brave"
host = "api.search.brave.com"
auth = { source = "env", name = "BRAVE_SEARCH_API_KEY" }
```

The key is read from the environment, or from a file if you use `source = "file"`, when a query is about to be sent, and is never written to the journal. Where `tools.web.allowed_hosts` is set, it must allow `api.search.brave.com`.

The model receives Brave's JSON reply as it came, ten results. A reply larger than `tools.max_result_bytes` is an error and not a cut result. When Brave refuses a query, the model is told `HTTP status <n> from the search provider`: 422 means Brave did not accept the key, and 429 means a rate limit or an exhausted quota.

Without the table, or with a provider name other than `brave`, `web_search` is not offered, and the participants tab says why.

### MCP servers

syndic can offer tools from Model Context Protocol servers. A local server is a command the daemon starts and talks to over stdio, under the same sandbox setting as `bash`:

```toml
[mcp.docs]
transport = "stdio"
command = "/usr/local/bin/docs-server"
args = ["--stdio"]

[mcp.docs.tools]
search = "read"
"pages.update" = "effect"
```

A remote server is reached over HTTPS:

```toml
[mcp.tracker]
transport = "http"
url = "https://tracker.example.com/mcp"

[mcp.tracker.tools]
"issues.list" = "read"
```

Only the tools you list are available, and you classify each as `read` or `effect`. What a server says about its own tools is not trusted for this.

- A **read** tool is called during the turn, after fixed checks and the referee.
- An **effect** tool is not called during the turn. The author stages the call with its exact arguments and the reviewers see it as part of the candidate. Staged calls are sent when you apply the turn's change set: `/apply` writes the files and, once they are written, sends the calls in order, stopping at the first one that is skipped, fails or has an uncertain result. The apply prompt lists the file changes and not the staged calls, so read the calls in the transcript before you apply. A turn that staged calls but no file changes cannot be applied from the terminal. syndic cannot undo a call once sent.

A tool is offered only after you have pinned its definition, and only while the server still presents the same definition:

```sh
syndic mcp inspect docs   # list the server's tools and their definitions
syndic mcp pin docs       # record the definitions of the tools in the roster
```

`syndic mcp status` checks every server at once: it lists each one and reports which tools the pins would withhold.

For a remote server that needs a login, run `syndic mcp login tracker` first. Then grant the tools in a preset: `mcp:docs` grants every listed tool of the server, `mcp:docs/search` grants one. Reviewers can be granted read tools only, so name them one by one in `reviewer_tools`. If a server changes a tool's definition, the tool is withheld until you pin again.

These commands read `./syndic.toml` if the current directory has one, and otherwise the roster in `~/.config/syndic`; pass `--roster` to name another.

## The roster

The daemon reads the roster when it starts. To change it, edit the file and restart the daemon; restarting ends a running turn as incomplete. A key the roster does not know is an error at load, so a misspelt key is never silently ignored. Durations are strings such as `"300s"`.

| Table | Holds |
|---|---|
| `default_preset` | The preset used when nothing else selects one. Must be a review preset. |
| `[[endpoints]]` | A model server: `base_url`, `auth`, the `models` it may be asked for, its `referee_model`, and what you declare about it: `declared_location` (`local`, `lan`, `corporate`, `cloud`), `declared_execution` (`local`, `remote`, `unknown`), `declared_billing` (`none`, `flat`, `metered`, `unknown`) and `network_dependency` (`none`, `vpn`, `other`). |
| `[[participants]]` | A model on an endpoint: `id`, `model`, `route = "api"`, `endpoint`, `eligible_roles`, `pool`, `context_tokens`. |
| `[presets.<name>]` | A mode, its participants and their tool grants, and `min_reviewers`, described below. `[presets.<name>.deadlines]`, `.budgets` and `.revision` override the tables below for that preset. |
| `[quick.<name>]` | A shortcut for a preset, with `drafts` and an optional `[quick.<name>.budgets]`. |
| `[policy]` | `local_only`, and `allowed_destinations` for endpoints declared `corporate` or `cloud`. |
| `[deadlines]` | `attempt`, the limit on one model call (`"300s"`); `turn`, the limit on a whole turn (`"900s"`); `delivery`, the limit on each final delivery of the outcome to a participant (`"60s"`); `provisional`, see below (`true`). |
| `[budgets]` | Output token limits per role, such as `author_max_output_tokens` and `reviewer_max_output_tokens`, and `turn_max_estimated_tokens`, the tokens one turn may use (2,000,000). |
| `[revision]` | `max_rounds`, the revisions allowed per turn (2), and `max_rounds_ceiling`, the most `/rounds` may ask for (5). |
| `[engine]` | `stop_grace`, how long a stop waits for adapters to cancel (`"5s"`), and `max_open_turns`, the most turns the engine keeps open at once, across all conversations (1); each open turn spends its own budget and shares the pools. |
| `[retry]` | How often a failed model call is retried, and how long to wait between tries. Settings are listed below. |
| `[suspend]` | When a participant or endpoint that keeps failing is suspended, and how often a suspended one is checked. Settings are listed below. |
| `[pools.<name>]` | `concurrency`: how many requests run at once against the participants in the pool (1). |
| `[tools]` | `protected_paths`, `file_egress_destinations`, call and size limits, and the `[tools.web]` and `[tools.exec]` tables. |
| `[mcp]` | Limits shared by all MCP servers, listed below, and one `[mcp.<server>]` table per server. |
| `[mcp.<server>]` | One MCP server and its `[mcp.<server>.tools]`. Settings are listed below. |

**Provisional deadlines.** `deadlines.provisional` defaults to `true`, which marks the deadlines as untuned. The daemon starts normally, but it refuses a prompt until the client confirms. The terminal client asks once per process, and the status strip shows `deadlines: provisional`. Set `provisional = false` in `[deadlines]`, or in a preset's `deadlines` table, once you have chosen deadlines that suit your models. Without that, the first prompt of every client session starts with this question.

**Retry and suspension settings.** Durations must be positive.

| Key | Default | Meaning |
|---|---|---|
| `retry.max` | `3` | How many times a failed model call is retried. With `0` nothing is retried, not even a call whose server could not be reached, and the daemon writes a warning to its log when it starts. |
| `retry.max_after_possible_work` | `1` | How many of those retries may follow a server error, because the server may already have done, and charged for, the failed call. It must be from `0` to `retry.max`; when `retry.max` is `0` and this key is absent, it is `0`. |
| `retry.base` | `"1s"` | The wait before the first retry. Each later wait is twice the one before, unless the server asks for a wait of its own. |
| `retry.max_delay` | `"60s"` | The longest wait between two tries. It must be at least `retry.base`. |
| `retry.max_server_wait` | `"120s"` | The longest wait a server may ask for before a retry. When a server asks for a longer one, the call fails at once instead of waiting. |
| `suspend.after` | `3` | How many calls in a row that still failed after their retries suspend a participant or an endpoint. It must be at least `1`. |
| `suspend.check_interval` | `"30s"` | The wait before a suspended participant or endpoint is first checked again. |
| `suspend.check_max_interval` | `"10m"` | The longest wait between two checks. The wait doubles after each failed check until it reaches this. It must be at least `suspend.check_interval`. |

**Fewest reviewers.** `min_reviewers` in a review or deliberate preset is the fewest required reviewers that may approve a turn when the others cannot review, because they are suspended or their calls keep failing. It must be from `1` to the number of required reviewers. Without it, every required reviewer must review. A reviewer with a block or a revision request still open is never left out, and an approval by fewer than every reviewer is always shown as a reduced review. A solo preset has no reviewers, so `min_reviewers` is an error there.

**MCP server settings.** Every `[mcp.<server>]` table accepts these:

| Key | Default | Meaning |
|---|---|---|
| `transport` | none | `"stdio"` for a local server, `"http"` for a remote one. |
| `tools` | none | The tools you offer, each classified `"read"` or `"effect"`. |
| `timeout_s` | `60` | Time limit of a call to the server. The most you may set is `300`. |
| `protocol` | `"auto"` | The MCP protocol revision. To pin one, use `"2026-07-28"` or `"2025-11-25"`. |
| `file_egress` | `false` | Whether file content may be sent to this server. |

A local (`stdio`) server also accepts `command`, `args`, `env` (secret references), `instance` (`"turn"` by default, or `"run"`), `state` (`"fresh"` by default, or `"persistent"`), `workspace` (`"none"` by default, or `"scratch"`) and `network_allow`. A remote (`http`) server also accepts `url`, `auth`, `address_allow`, `auth_origins`, `scopes` and `client_id`. A setting of one transport on the other is an error at load.

The `[mcp]` table also takes these limits, with their defaults: `max_definition_bytes` (16384), `max_tools` (256), `max_message_bytes` (4194304), `max_stderr_bytes` (1048576), `max_argument_bytes` (16384), `max_calls` (20, per turn for the author), `max_reviewer_calls` (10, per round for a reviewer), `max_effects` (8), `max_string_bytes` (2048) and `max_history_result_bytes` (4096).

## Command reference

### `syndicd`

| Flag | Meaning |
|---|---|
| `--roster <path>` | The roster file. |
| `--journal <path>` | The journal database. |
| `--secrets-dir <path>` | The directory for `source = "file"` secret references. |
| `--probe-missing` | At start, also probe unprobed participants on endpoints declared `unknown`, and on `metered` endpoints that set `spending_control = "external"`. |
| `--probe-raw-dir <path>` | Where start-time probes write raw records. |
| `--probe-export-dir <path>` | Where start-time probes write redacted exports. |
| `--version` | Print the version and exit. |

### `syndic`

| Command | Does |
|---|---|
| `syndic` | Open the terminal interface. Flags: `--new`, `--conversation <id, prefix or name>`, `--rounds <n>`, `--notify`, `--mouse`, `--auto`. |
| `syndic tui` | The explicit name of the same command, and it takes the same flags. Any other first argument that is not a subcommand and does not start with `-` is an `unknown subcommand` error. |
| `syndic conversations` | List this directory's conversations, with the name of a named one in quotes. `--all` lists every directory's. `--hidden` lists the hidden ones too and marks them; it exits 2 against an engine without hiding. |
| `syndic workspaces` | List the workspaces that have a conversation, latest activity first. Runs from any directory. `--hidden` also counts hidden conversations, printing `, <n> hidden` after the count where it is not zero, and lists a workspace that has only hidden ones; it exits 2 against an engine without hiding. |
| `syndic hide <selector>` | Hide a conversation: a name from this directory, or an id or prefix of any. Also `--workspace <dir>` (the text as given) and `--no-workspace` to hide a workspace's conversations; each prints how many changed. Exits 2 against an engine without hiding. |
| `syndic unhide <id>` | Show a hidden conversation again: a full id or a prefix, never a name. Also `--workspace <dir>` and `--no-workspace`. |
| `syndic reload [-force] [-wait <duration>]` | Ask the running engine to end its run and start a new one under the roster on disk, in the same process. Refused: prints the refusal lines or the error and exits 1. Accepted: prints the `reload_id`, then waits (default 120s, reconnecting as needed) for an engine that carries it to answer `started`, and prints the new run's id, `roster_hash` and `roster_file_sha256`, with a line when that file hash differs from the one checked; exits 0. An engine that is still probing is not success. Not confirmed within the wait: prints `restart not confirmed within <duration>` and what was last observed (no engine answering, probing, or another start) and exits 3; that does not say the engine failed. `-force` ends an open turn incomplete. |
| `syndic probe` | Probe one model: `--endpoint <name> --model <name>`. The daemon must be stopped. Also `--roster`, `--journal`, `--secrets-dir`, `--raw-dir`, `--export-dir`, `--context-tokens`, `--skip-overlength`, `--skip-calibration`. |
| `syndic mcp inspect <server>` | List an MCP server's tools without changing anything. |
| `syndic mcp pin <server>` | Record the tool definitions you accept. Asks before replacing one that changed. |
| `syndic mcp status [<server>...]` | List every MCP server, or the named ones, and report for each tool in the roster whether its pin matches. Changes nothing. Exits 1 if a server cannot be listed or a tool would be withheld for its pin. It does not apply the engine's schema check, which the participants reply reports. |
| `syndic mcp login <server>` | Log in to a remote MCP server. |
| `syndic mcp clear-provenance <server>` | State that the server no longer holds workspace content. Deletes the marked persistent directories of the server, under every roster name that shares its destination, and journals the start and the completion. The daemon must be stopped: with one running, it exits with status 5. It is refused, with status 4, while an instance of the server is unresolved; start the daemon so it can resolve the instance, stop it, and run the command again. If a deletion fails, every mark stays in force; run it again. Also `--roster` and `--journal`. |

Flags go before the server name, and each subcommand accepts `--help`.

## Files and locations

| What | Default |
|---|---|
| Roster | `./syndic.toml`, else `$XDG_CONFIG_HOME/syndic/syndic.toml` |
| Secrets directory | `$XDG_CONFIG_HOME/syndic/secrets` |
| MCP pins | `mcp-pins.json` beside the roster |
| Journal | `$XDG_DATA_HOME/syndic/journal.sqlite` |
| Probe records | `$XDG_DATA_HOME/syndic/evidence-raw` (raw) and `$XDG_DATA_HOME/syndic/evidence` (redacted) |
| Socket and lock | `engine.sock` and `engine.lock` in a `syndic` directory under the first of `$XDG_RUNTIME_DIR`, `$XDG_STATE_HOME` and `~/.local/state` that exists and is writable |

When the XDG variables are unset, `~/.config` and `~/.local/share` are used.

The journal holds every prompt, answer, verdict and tool result. It stays on your machine. syndic removes exact copies of the credentials it resolved itself before writing, and nothing else, so treat the journal as sensitive.

## What approval does and does not mean

- **Approval is agreement, not proof.** An approved answer is one that every required reviewer accepted. Reviewers can share the author's mistake, and two participants on the same model are barely independent.
- **`local_only` trusts your declarations.** syndic routes by what the roster says about each endpoint. It does not verify where a server sends your prompts.
- **A model endpoint sees what its participant sees.** That is the conversation, the candidates, and any file content the participant's tools read. The sandbox covers commands and local MCP servers, not model calls.
- **The web and MCP checks reduce leaks; they do not prevent them.** The fixed rules and the referee catch file content leaving in a request in obvious forms. A model set on moving data out in small, plausible pieces can get past them. Setting `tools.allow_web_with_read = false` refuses any preset that grants `web` together with `read` or `write`, unless the preset sets `allow_web_with_read = true` itself.
- **`network_allow` is an opening.** A command may send anything to a host you list there.
- **`sandbox = "none"` removes the sandbox.** Commands and local MCP servers then run as you. A command still starts in the private copy, but it can read and write your real files, use the network, and leave processes running.
- **A conversation taken out of the sandbox weakens the sandbox of the others.** With `conversation_opt_out = true`, `/sandbox off` runs the commands of one conversation as you, and the local MCP servers its turns start (those with `instance = "turn"`). A server with `instance = "run"` is one process shared by every conversation, and it stays confined. The other conversations stay sandboxed, but their sandbox promises nothing about what an unconfined neighbour can do to them. Any program of yours that can open the engine's socket, including a process of that conversation, can take other conversations out of the sandbox. An unconfined process can also read and write the journal, every workspace, the roster and the secret store. See [the roster reference](docs/roster-exec.md#a-conversation-without-the-sandbox).
- **Token budgets are not spending limits.** `turn_max_estimated_tokens` bounds the work one turn may request. It is not a price cap and does not span turns.

## Development

The Makefile has these targets:

| Target | Does |
|---|---|
| `make build` | `go build ./...` |
| `make test` | `go test ./...` with a per-package timeout (`GO_TEST_TIMEOUT`, 30 minutes by default). |
| `make lint` | Checks formatting with `gofmt`, then runs a pinned `golangci-lint`, which `go run` fetches on first use. |
| `make check` | Formatting, build, lint, `go vet` and the tests. |
| `make probe ENDPOINT=<name> MODEL=<name>` | Run `syndic probe` for one model. |

The `docs/` directory holds the design notes (`docs/design/`), the acceptance criteria (`docs/acceptance/`), the OAuth notes (`docs/oauth/`), `docs/roster-exec.md` and the README screenshots.

## License

Apache-2.0. See [LICENSE](LICENSE) and [NOTICE](NOTICE).
