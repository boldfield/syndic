# Evidence

Redacted endpoint probe exports produced by the `syndic probe` command. Each file records what one endpoint and model were observed to support, under the redaction rule in `internal/evidence/RULE.md`. Raw probe records, which may contain model inventories, headers and infrastructure detail, are written outside the repository and are never committed.

## Running a probe

To generate a probe export for a new endpoint, use:

```bash
syndic probe --endpoint my-endpoint --model gpt-4o
```

The command requires a roster file (default `./syndic.toml` or `$XDG_CONFIG_HOME/syndic/syndic.toml`), writes the redacted export to `$XDG_DATA_HOME/syndic/evidence` (`$HOME/.local/share/syndic/evidence` when `XDG_DATA_HOME` is unset), and stores the raw record under `$XDG_DATA_HOME/syndic/evidence-raw`. The probe result is recorded in the journal database (default `$XDG_DATA_HOME/syndic/journal.sqlite`).

To produce an export meant for committing, name the repository directory explicitly:

```bash
syndic probe --endpoint my-endpoint --model gpt-4o --export-dir ./docs/evidence
```

`syndicd` writes its start-time probe exports to the same default directory; `--probe-export-dir` overrides it.

Flags:
- `--roster PATH`: path to the roster TOML file
- `--endpoint NAME`: endpoint profile name (required)
- `--model NAME`: model name (required)
- `--raw-dir PATH`: directory for raw records
- `--export-dir PATH`: directory for redacted exports (default `$XDG_DATA_HOME/syndic/evidence`)
- `--journal PATH`: path to journal database
- `--secrets-dir PATH`: directory for file secret references
- `--context-tokens N`: assumed context length for over-length test
- `--skip-overlength`: do not run the over-length test

## Other records

`forge-gh-2.102.0.md` is a different kind of record: a redacted log of one run of the `gh` program against a real forge, made by hand. It is not produced by `syndic probe`.
