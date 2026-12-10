# `syndic run`: one turn from the command line

`syndic run` submits one prompt to the running engine, shows the turn's progress while it runs, prints the answer and exits. It is the same turn the TUI would run: the same presets, reviewers, tools and journal. It starts no engine of its own and changes nothing in the engine's protocol.

```
syndic run [flags] <prompt>...
syndic run [flags] -          # the prompt is read from standard input
```

Several prompt arguments are joined with one space. With `-`, or with no prompt argument and standard input that is not a terminal, the prompt is everything on standard input.

## Flags

| Flag | Meaning |
|---|---|
| `--preset <name>` | The preset to run, which is what selects solo, review or deliberate. Without it, the engine's default preset. |
| `--quick <profile>` | A quick profile, by name. |
| `--workspace <dir>` | The turn's workspace. Without it the turn has none. |
| `--conversation <selector>` | Continue a conversation. The selector is an id, an unambiguous prefix of one, or a name; a full id always wins. A name is looked up among the conversations of the `--workspace` directory, or of the current directory when the flag is absent or empty, and among those with no workspace; a name that two of them share is refused as ambiguous. Against an engine without `conversation_select`, a name is not found and only an id or prefix is read. Without it a new conversation is created. |
| `--rounds <n>` | The revisions allowed for this turn, 0 to 5. Without it, the roster's limit. The engine refuses a value above the roster's ceiling. |
| `--patch <file>` | Write the turn's change set to `<file>` as a unified diff. |
| `--unapproved` | Print the candidate, and write the patch, when the turn ended without approval. |
| `--quiet` | No progress. |
| `--json` | One JSON object on standard output in place of the answer text. |

## Workspace

By default the turn has no workspace. The file and command tools are then not offered, no file may be attached, and nothing of the directory the command was run in reaches a model. Web tools and MCP servers work as the preset allows.

`--workspace <dir>` gives the turn that directory, made absolute. The turn then behaves as one submitted from the TUI started there.

A conversation records its workspace. Continuing a conversation that has one uses it, whether or not `--workspace` is given, and the command says so in its progress. Naming a different directory for it is refused by the engine.

## Output

Standard output carries the answer and nothing else, so it can be redirected or piped. Everything else goes to standard error.

- **Progress.** First the turn's id and its conversation's id, so the conversation can be continued. Then one line for each thing that happens: the turn's state changes, each attempt as it starts and ends with its participant, and with the transport's status when the attempt failed there, each tool call with its name and its outcome, each reviewer's verdict, each block opened, each revision round, and last the outcome with its reason. `--quiet` leaves out all of it; an error, and the reason a turn gave no answer, are still printed.
- **The answer.** Printed when the turn is approved, or completes under a solo preset. A solo answer is unreviewed, and the progress says so. When the turn ends any other way nothing is printed on standard output; standard error gives the reason and the open blocks. `--unapproved` prints the unapproved candidate where there is one.

## Changes

`syndic run` never applies and never discards a change set. Whatever the turn staged stays in the engine, where it can be reviewed and applied from the TUI.

With `--patch <file>`, the change set is written to the file as a unified diff that `git apply` accepts, with paths relative to the workspace. Two things cannot be in a patch and are reported on standard error instead: a file whose content is not text, and a staged MCP effect. When the turn has no change set, no file is written and the progress says so. A change set exists only where the turn had a workspace and tools that write.

## Exit status

| Status | Meaning |
|---|---|
| 0 | An answer was printed: approved, or complete under a solo preset. |
| 1 | The turn could not be run or followed: no engine, a refused submission (the engine is busy, an unknown preset, a budget that does not fit), or a lost connection. |
| 2 | The command line was wrong. |
| 3 | The turn ended without an approved answer. |
| 130 | Interrupted. The turn is cancelled before the command exits. |

A refused submission is reported with the engine's reason. The command does not wait and does not retry. When the connection is lost after the turn was submitted, the turn goes on in the engine; the command prints the turn's id and exits 1.

## `--json`

One object, written when the turn ends: `turn_id`, `conversation_id`, `state`, `reason`, `preset`, `answer` (the text, or null where none is printed), `change_set` (null, or its `id`, `state` and `paths`), and `patch` (the file written, or null). Progress is unchanged and stays on standard error.
