# v12 delta: reloading the roster

Revision 4, DRAFT, dated November 29, 2026. Author: Fable. Not approved, not hash-bound. Revision 3 (38,732 bytes, SHA-256 `2436d1c6f879133674c210630fb0d5f81e255a76ad64742d8b37eecf7a347a6c`) was approved by Muse and blocked by Codex; revision 2 (30,117 bytes, SHA-256 `8b002b5bbc21028210cdaf5383892db694ad3125461d44c672fdda3957cc9cb8`) and revision 1 (13,623 bytes, SHA-256 `253a98e6831efeed3f825cafcbf5aead8ee8a38f0b6373d8d2d565e7b2780f33`) were each blocked by Codex and by Muse on November 29, 2026; section 10 records the rounds. It builds on the v4 delta (runs and the manifest, section 1a; roster changes and graceful stop, section 1b; the control socket and the lock, sections 2 and 2a; recovery, section 6) and on what later deltas add to a stop and a start (v5 start-time probing, v7 the exec supervisor and containment, v9 MCP servers, marks and provenance, v10 health and cooldown, v11 the `selecting` state) as ratified. It changes the clauses section 1 lists and no others. Peer review of this delta does not by itself authorize implementation.

## 0. Why

Operator direction, November 29, 2026: "There should be a way to reload the config without restarting syndicd."

Today a roster edit takes effect only when the operator finds the terminal the engine runs in, stops it and starts it again. If the edit is invalid the engine does not start, and nothing is running until the file is fixed.

v4 section 1b decided against changing the roster under a live run, and gave the reason: "A thing that is the same as a restart should be a restart." This delta keeps that decision. It adds a request that asks the engine to restart itself, after it has checked that the roster on disk would be accepted. The roster is still read once at a start, frozen into the manifest, and governs the run. What is new is who performs the restart, what is checked before it, and how one process hands the engine to its next image.

## 1. Clauses changed

- R1. v4 section 1b: "No request adds, removes or re-points a participant or edits a preset, pool, deadline or budget." Still true of every request. One new request, `reload`, ends the run and starts a new one in the same process (section 3). It edits nothing in the run it is sent to.
- R2. v4 section 1b: "the engine has no file watcher and never reloads." The engine still has no file watcher and never acts on a change to the file by itself. It restarts on `reload`.
- R3. v4 section 1b, the banner `roster file changed since start; restart the engine to apply`: the text becomes `roster file changed since start; /reload to apply`.
- R4. v4 section 2: the control protocol gains the request `reload`, the reply `reload_accepted`, the error codes `roster_invalid` and `reload_unavailable`, the member `reload_id` on `engine_stopping`, `engine_started` and `hello`, and the member `roster_file_sha256` on `hello`. Sections 3 and 6.
- R5. v4 sections 2 and 2a, the lock: a reload keeps the lock held across the replacement of the process image (section 4). Every other rule of the lock stands.
- R6. v4 section 1a, a start: the roster file is read once into one buffer, and that buffer is both what is parsed and what `roster_file_sha256` is the hash of. This holds for every start, not only one after a reload. It changes no start whose file is not edited while it is being read.
- R7. `syndicd` gains the flag `-check` (section 2), and `syndic` gains the command `reload` (section 6).
- R8. Roster validation at load, every start: a numeric roster value that is not finite is refused, naming the key. Today validation already refuses a value that is not a number and most infinite ones; positive infinity on `participants[].bytes_per_token` and `endpoints[].tokens_per_byte_max` passes it and fails the start later, when the manifest is serialized. The start fails either way; what changes is where, and that the failure is a refusal line.
- R9. v5 section 1a, `hello.state`, every start: `started` is reported only after every step of a start whose failure ends the start has succeeded (section 5). Until then `hello` reports the state it reported before that point. A start that succeeds reports `started` no earlier than it does today and is otherwise unchanged.

With no `reload` request sent and no `-check` run, nothing changes but R6, R8 and R9.

## 2. The check: `syndicd -check`

**The acceptance phase.** A start has one phase in which it can refuse the roster. This delta names it and fixes its content. In order:

1. read the roster file once into one buffer and parse it (R6);
2. load from the journal the MCP marks that v9 section 8 requires to be in force before presets are validated;
3. validate the roster against those marks: every rule a ratified delta says is "refused at load", and R8. Every value of the roster that the manifest or a fingerprint is built from must be serializable in their canonical form; a value that is not is refused here;
4. the refusals of exec preparation that depend on the roster and the sandbox backend, such as a non-empty `network_allow` where the backend lacks the capability (v7 section 3). The backend's capabilities are determined exactly as a start determines them, by the same support probe (below). The self-test of v7 is not run: its failure leaves `exec` unoffered and refuses nothing;
5. construct the adapter of every participant, which refuses a route this build does not serve. No request is sent. A referee or selector identity whose adapter cannot be built is not a refusal: it degrades as it does at a start today (the endpoint's web tools unoffered as `referee_no_adapter`; the selector unusable, v11), and the check does not report it.

A start and `-check` run this phase through the same code, so that they agree by construction. After this phase a start refuses nothing that depends only on the roster's text: a later failure depends on the journal's contents, on input and output, or on other state of the machine (section 5).

**What agreement requires.** The check and a start agree when they are given the same four inputs: the roster's bytes, the executable, the marks committed in the journal, and the state of the sandbox backend on the host. Each is read by the check and read again by the start. Section 3 says what follows when one changes between the two.

**The backend support probe.** Determining the backend's capabilities runs the probe the platform backend's construction runs today: a short-lived process under the sandbox mechanism, with temporary files of its own, which it removes. It is the one exception to "runs no command and writes no file" below, for a start and for the check alike. In the check it runs inside the check child's process group and takes what remains of the child's deadline (section 3 step 4). Its temporary files are removed even when the check is killed while the probe runs: the engine that ran the check removes what the child left, and a check run by hand leaves nothing behind when it exits normally.

Secret references are not resolved in this phase, by a start or by the check. A reference that does not resolve fails at the dispatch, the probe or the listing that needs it, as v4 and v5 have it.

**What `-check` does.** Given the arguments of a start, it runs the acceptance phase and reports the result. It takes no engine lock, contacts no endpoint, starts no MCP server, runs no self-test and probes no model. Apart from the backend support probe it runs no command, and apart from that probe's temporary files and the files the journal read below permits it writes no file. It may run beside a running engine.

**Reading the marks.** The check reads the journal through a path of its own that runs no migration and changes no setting of the database. Both sets of marks are read in one read transaction, so they are one committed snapshot: marks committed and still in the write-ahead log are seen, and a commit that lands between the two queries is not half seen. What the read may do to the file system is exactly what SQLite needs to give a reader a committed snapshot of a database in write-ahead-log mode: create the write-ahead-log file and the shared-memory file beside the journal when they are absent, and take and update its reader coordination in them. It writes no transaction to the write-ahead log, runs no checkpoint, changes no content of the database, and runs no migration. The database is never treated as immutable to avoid the coordination. Where that coordination cannot be had, because a sidecar file can be neither opened nor created, the snapshot cannot be obtained safely and the result is exit status 2. If there is no journal file there are no marks. A journal that is present but cannot be read, or whose schema as found does not allow the marks to be read, is the exit status 2 of "Output" below, never "no marks". A mark committed after the snapshot is not seen; section 3 covers it.

**Output.** On standard output, and nothing else there:

- first line `syndic-check/1`;
- then either `ok <sha256>`, the lowercase hexadecimal SHA-256 of the buffer of step 1, with exit status 0;
- or `refused <n>`, followed by exactly n lines, with exit status 1. The lines are the refusals in the wording a start uses, as UTF-8, with every byte below 0x20 and the byte 0x7F replaced by a space, sorted bytewise, each cut to at most 512 bytes at a character boundary. At most 64 refusals are printed; when there are more, the first 63 in sorted order are printed and the last line is `… <m> more`. n counts every line printed.

Any failure that is not a refusal of the roster (the file cannot be read, the journal cannot be read, an internal error) is reported on standard error with exit status 2. A start prints its refusals in the same sorted order.

## 3. The request

`reload{force?: bool}`. The engine has one lifecycle state, changed only under one lifecycle lock: `running`, then `stopping`. A stop signal and step 5 below both move it to `stopping` under that lock, and nothing moves it back.

1. **Stopping.** If the state is `stopping`, the reply is `error{code: "stopping"}`. If another `reload` is in steps 2 to 4, the reply is `error{code: "busy", detail: "reload"}`.
2. **Start-time probing.** While start-time probing is in progress the reply is `error{code: "probing"}`, as for `submit`.
3. **The executable.** The engine resolves the path of its own executable and records the file's device, inode, size and modification time. If the path cannot be resolved, or no regular executable file is there, the reply is `error{code: "reload_unavailable", detail: "no_executable"}` and nothing changes.
4. **The check.** The engine runs that executable with `-check` and the arguments it was itself started with, in its own working directory and environment, as a child:
   - standard input is the null device; standard output and standard error are private pipes; the child inherits no other descriptor of the engine;
   - the child is in its own process group; at a deadline of 10 seconds, or when the engine begins to stop, the whole group is killed and the child is reaped;
   - the engine reads at most 64 KiB of standard output and 16 KiB of standard error, and kills the group if either is exceeded. Standard error is never relayed to a client;
   - the result is `ok` only when the exit status is 0 and the output is exactly the two lines of section 2 with a well-formed hash; it is a refusal only when the exit status is 1 and the output is exactly `syndic-check/1`, `refused <n>` and n lines. Then the reply is `error{code: "roster_invalid", refusals: [...]}`;
   - anything else gives `error{code: "reload_unavailable", detail}`, where `detail` is one of these words and never the child's output: `check_not_started` (the child could not be started), `check_timeout`, `check_output` (another first line, a malformed or oversized output, or output that does not agree with the exit status), `check_error` (any other exit status, which includes a binary that does not know the flag). Step 3 gives `no_executable`, and step 5 `executable_changed`.

   Neither the lifecycle lock nor any lock a request needs is held while the child runs: requests, turns and the signal rule proceed during the check. In every failing case nothing changes: the run continues under its roster and no event is journaled. The check is run from the file on disk, not from the image in memory, so a rebuilt binary is checked by its own rules.
5. **Admission.** Under the lifecycle lock, and serialized with `submit`, `apply` and the terminal transactions:
   - if the state is `stopping` (a signal arrived during the check), the reply is `error{code: "stopping"}`;
   - if the executable's recorded device, inode, size or modification time no longer match the file at the path, the reply is `error{code: "reload_unavailable", detail: "executable_changed"}`;
   - if an apply is in progress, at any point from its admission to the recording of its last outcome, the reply is `error{code: "busy", detail: "apply"}`, whatever `force` is: a reload never interrupts an apply;
   - if `force` is not true and a turn is open, in any non-terminal state, `selecting` and a turn waiting between retries included, the reply is `error{code: "busy", turn_id}`;
   - if `force` is not true and a terminal delivery of an earlier turn is in flight, the reply is `error{code: "busy", detail: "delivery"}`: ending it would record a capacity hold for a request the operator did not ask to end;
   - otherwise the state becomes `stopping`, with a reload pending and a fresh `reload_id` (128 random bits, hexadecimal). This is the commit: from here the stop and the start happen whether or not the requesting client is still connected.
6. **Accepted.** The reply `reload_accepted{run_id, reload_id, roster_file_sha256}` is written to the requesting client under the connection's ordinary write deadline: the run that is ending, the identifier the next run will carry, and the hash the check printed. A failure to write it changes nothing.
7. **Stop.** The engine performs the graceful stop of v4 section 1b in full, with `stop_grace`. The engine is in exactly the state a stop signal puts it in, and every request is answered as in that state; in particular `submit` is refused `stopping` except for the replay of a stored reply to a repeated submission, and no apply is admitted. An open turn (possible only with `force`) ends `incomplete` with reason `engine_stop` through the existing terminal path, with no terminal delivery; a turn waiting between retries has no request outstanding and records no hold (v10 section 2). `engine_stopping` carries `reload_id`. Section 4 says what the stop must have finished before the image is replaced.
8. **Start.** The process replaces its own image (section 4) and the new image starts. It is a start: recovery, the roster read from the file, the manifest and a new run identifier, start-time probing under the original flags, `engine_started`. Nothing is carried in memory from the old run. What survives is what survives any restart: the journal, capacity holds, v9's marks, provenance and persistent server state, and what v10 says a restart keeps and clears. `engine_started` and `hello` of the new run carry the `reload_id`.

A reload with an unchanged roster file is allowed and is the same sequence. It is how new probe records, or a rebuilt binary, are picked up.

**The reason of a forced turn.** It is `engine_stop`, not a reason of its own. v4 distinguishes a stop the operator asked for from a death; a forced reload is a stop the operator asked for, the turn's record needs no more, and `engine_stopping.reload_id` says what followed.

**Stop signals.** `SIGTERM` or `SIGINT` received at any time after a `reload` request arrives and before the image is replaced cancels the replacement, and the engine stops and exits as it does on that signal today:

- during the check (steps 2 to 4): the check's group is killed, the request is answered `stopping`, and the signal's graceful stop proceeds;
- after admission, during the stop: the pending reload is cleared, the graceful stop continues and the process exits when it completes. A further signal exits at once, as v4 has it for a second signal;
- after the image is replaced and before the new image has installed its handlers: the signal's default action ends the process. That is a crash, and recovery handles it.

**The window between the check and the start.** Each of the four inputs of section 2 is read by the check and read again by the new start. The window runs from the moment the check reads an input to the moment the new start's acceptance phase reads it again: the rest of the check, the wait for admission, and the stop. This delta does not close it, because closing it would turn a harmless second edit into an engine that is down. What follows a change in the window:

- The roster is edited: the start reads the edited file. If valid, it governs the new run, and the new run's `roster_file_sha256` differs from the one in `reload_accepted`; if invalid, the start refuses it (section 5).
- The executable is replaced after admission: the file then at the path is what starts, and it applies its own acceptance phase to the roster.
- A mark is committed after the check's snapshot, for instance by a turn that was open during the check and finished before admission: the new start validates against the marks then committed, and can refuse a roster whose file and executable have not changed. This needs no `force`.
- The backend's state on the host changes: the start's probe decides.

In each case the new start is right about the inputs as they are when it runs, and the check was right about them as they were.

## 4. The handoff

The daemon's top level owns the handoff. The engine reports that its stop is complete and a reload is pending; nothing below the top level replaces the image. In order:

1. **Engine work has ended.** The graceful stop has returned. Every running command and every MCP instance, the run instance included, has been ended, and the engine has waited for each to be confirmed terminated or for the cleanup deadline v7 and v9 give. Where containment could not be verified by then, that is journaled as v7 and v9 specify, directories are retained as they specify, the handoff proceeds, and the next start recovers unresolved containment before reuse, as after any stop. v10's health checks are cancelled.
2. **Clients.** Every client connection is closed with `error{code: "stopping"}`, the listener is closed, and the socket file is removed, while the lock is held.
3. **Descriptors and children.** Proxy listeners and supervisor control descriptors are closed; the check child was reaped at step 4 of section 3. No child of the engine is left running except one whose containment v7 or v9 has recorded as unverified.
4. **Journal.** Every journal connection is closed; the last write is durable.
5. **Replacement.** The process executes the executable at the path of section 3 step 3, with the arguments, environment and working directory of the original start, and two additions to the environment: the `reload_id`, and the number of the lock's descriptor. Signals are unblocked. Exactly four descriptors are inherited: standard input, standard output, standard error, and the lock; every other descriptor is closed by the replacement. The process identifier does not change, so a supervisor that started the engine still supervises it. The new image prints its startup line to the same standard output as the first.

**The lock is never unheld.** The lock is an advisory lock on an open file, and the open file survives the replacement. The descriptor is close-on-exec at all times except one: the old image clears the flag at step 5, immediately before the replacement. The new image, finding the descriptor named in its environment, verifies that it refers to the lock file at the resolved path and that the lock is held through it (a non-blocking exclusive lock request on that same descriptor succeeds, which neither releases nor waits), adopts it without reacquiring, and rewrites the holder record with its start time. Before it starts any child it sets close-on-exec on the descriptor again and removes both additions from its environment, so that no command, supervisor, MCP server or later check child inherits either. If the descriptor is absent, is not that file, or the lock is not held through it, the new image closes it, removes the additions all the same, and acquires the lock in the ordinary way, exiting as any start does if another holder has it. Because the lock is held throughout, no second engine, no `syndic probe` and no command that requires a stopped engine can run between the old run and the new.

**If the replacement itself fails** (the file has gone or is not executable), the old image still holds the lock and has stopped the run. It releases the lock and exits non-zero with the reason on standard error.

**Clients during the handoff.** From step 2 until the new image listens there is no socket file, and a connection attempt fails as it does when no engine is running. v5 section 1a has the new image answer `hello` with `state: "probing"` before start-time probing completes.

## 5. When the new start fails

After admission the old run ends. If the new start then fails, the process exits non-zero with the reason on standard error, exactly as a failed start does today, and no engine is running. The remedy is the remedy for any failed start. The design does not fall back to the old roster: the old run has ended, and an engine that came back under a roster other than the one on disk would be the thing v4 section 1b refused.

What can fail it:

- the acceptance phase, only when one of its four inputs changed in the window of section 3: the roster was edited, the executable was replaced by one whose acceptance phase differs, a mark was committed after the check read the marks, or the backend's state changed;
- things outside that phase: the journal cannot be opened or recovered, the manifest cannot be built for a reason that is not the roster's text, the socket cannot be listened on, hold loading or apply recovery fails, or recovery of containment fails in a way v7 or v9 already makes fatal to a start. Containment that merely cannot be confirmed keeps the degraded outcome v7 and v9 give it, and ends no start.

**`started` is a barrier.** R9: `hello` reports `state: "started"` only when every step of the start whose failure ends the start has succeeded, hold loading, apply recovery and the publication that follows them included, and the finalized manifest is available. A start that fails before that never answers a `hello` with `started`, even when `engine_started` has already been journaled. So a client that sees `started` with its `reload_id` has seen a start that succeeded.

What does not fail a start, here as before: a sandbox self-test that fails leaves `exec` unoffered (v7), an MCP server that does not start or list leaves its tools unoffered (v9), and a probe that fails leaves a participant unprobed (v5). The new run is then degraded in the way those deltas describe, and the participants reply says so.

Recovery commits before the roster is validated (v4 section 6), so a start that fails in the acceptance phase leaves the journal as recovery left it. A start that fails after `run_opened` leaves a run that the next start abandons, as today. In neither case is an effect repeated or a hold lost; the acceptance list fixes this.

## 6. Clients

**`hello`.** It gains `reload_id`, present when the run was started by a reload, and `roster_file_sha256`, the manifest's.

**Confirming a reload.** A reload is confirmed when an engine answers `hello` with the `reload_id` of `reload_accepted` and `state: "started"`. An engine answering with that `reload_id` and `state: "probing"` is restarting, not failed and not confirmed. An engine answering without that `reload_id` is some other start. No engine answering is not proof of failure: `stop_grace`, containment cleanup and probing take the time they take. Clients therefore report what they observe against an observation deadline, and never assert that the engine failed.

**CLI.** `syndic reload [-force] [-wait <duration>]`, default wait 120 seconds.

- Refused: prints the refusal lines or the error, exits 1.
- Accepted: prints the `reload_id`, then waits. On confirmation it prints the new run's identifier, its `roster_hash` and its `roster_file_sha256`, and, when that last differs from the accepted one, a line saying the file changed after the check; exits 0.
- Not confirmed within the wait: prints `restart not confirmed within <duration>` and what was last observed (no engine answering, or probing, or another start), exits 3.

**TUI.** `/reload` and `/reload force`.

- Refused `roster_invalid`: the refusal lines are shown in the chat as an engine notice, in the order received, as safe text. Nothing else changes.
- Refused `busy` with a turn: `a turn is open; /reload force ends it incomplete`. With `delivery`: `a delivery is in flight; retry shortly, or /reload force`. With `apply`: `an apply is in progress; reload when it has finished`. There is no confirmation prompt.
- Refused `bad_request` by an engine that predates this delta: `this engine cannot reload; restart it by hand`.
- Accepted, and for every other connected TUI on `engine_stopping` carrying a `reload_id`: the strip shows `engine: reloading` in place of `engine: reconnecting`, and the TUI reconnects and subscribes from its last `seq` as it does after any restart. While the new engine answers `probing` the strip shows `engine: reloading (probing)`. If no engine has answered at all after 15 seconds the strip shows `engine: restart not confirmed` and the TUI keeps trying.
- After reconnecting, the banner of R3 is gone when the file's hash matches the new manifest.

A client that does not know `reload_id` sees an ordinary stop followed by an ordinary start.

**Who may reload.** Any client of the control socket, which v4 section 2 restricts to the engine's user by file mode.

## 7. What this delta does not add

- No file watcher, no reload on a signal, no reload on a timer.
- No change of any roster value inside a run, and no partial reload of one table.
- No request that stops the engine without starting it.
- No fallback to the previous roster.
- No resolution of secrets at a start or at the check.
- No effect on `syndic mcp login` or any other command the engine does not run.

## 8. Acceptance

Endpoints are the fake adapter throughout; nothing contacts a real endpoint. The handoff cases run a test build of the daemon as a real process on each supported platform, because descriptors, the lock and signals cannot be shown with fakes.

The check:

- On a valid roster it prints the two lines with the right hash and exits 0. With no engine running, the roster, the lock file, the journal's main file and every file outside the journal's directory are byte for byte as they were, and no temporary file of the backend probe remains. It succeeds while an engine holds the lock; then the comparison is of what the check itself changed, since the engine may write.
- Marks: a mark committed and still in the write-ahead log is seen; with a commit forced between the two queries, the two sets are from one snapshot; a journal file that is present but unreadable, or of a schema that does not hold the marks, exits 2 and is never read as no marks; the read runs no migration (a journal of an older schema is byte for byte unchanged).
- Sidecars: a journal closed cleanly in write-ahead-log mode with both sidecar files absent is read correctly, and the check creates at most those two files; marks committed and still in the write-ahead log with the shared-memory file absent are seen; with the journal's directory made unwritable so that a sidecar can be neither opened nor created, the check exits 2 and never reports no marks. In each, the journal's main file is byte for byte unchanged, the write-ahead log holds no frame the check wrote, and no checkpoint ran.
- The check killed while the backend support probe's temporary files exist: after the engine has reaped it, none of them remains.
- It exits 1 with the start's own lines, sorted, for: a TOML syntax error; an unknown key; a preset naming an unknown participant; a role-eligibility refusal; a `web` grant on an endpoint with no `referee_model`; a roster that drops `workspace` or `file_egress` from a server the journal marks (v9 section 8); a non-empty `network_allow` on a backend without the capability; a participant on a route this build does not serve; `bytes_per_token = inf` on a participant; `tokens_per_byte_max = inf` on an endpoint. For each, a start with the same roster and journal refuses with the same lines.
- On each supported platform, a backend whose mechanism exists but whose support probe fails, with a non-empty `network_allow` and without one: the check and a start give the same result in each case.
- A referee identity whose adapter cannot be built: the check passes and a start succeeds, degraded as today.
- More than 64 refusals: 63 lines and the `… <m> more` line; a refusal containing a control character and one longer than 512 bytes with a multi-byte character at the cut are printed as section 2 says.
- Two runs on the same invalid roster print identical bytes.
- A roster whose only fault is a secret reference that does not resolve passes the check, and a start accepts it.
- One test enumerates every refusal the acceptance phase can return and asserts each is returned by both the check and a start; another asserts that a start returns no refusal of the roster after that phase.
- R6: the file replaced between the two reads the current start performs yields a manifest whose `roster_file_sha256` is the hash of the roster actually parsed.

The request:

- Invalid roster on disk: `roster_invalid` with the lines; the run identifier, the manifest hash and the journal's event count are unchanged; a `submit` afterwards runs under the old roster.
- Valid edited roster, nothing open: `reload_accepted`; `engine_stopping` carries the `reload_id`; the next `engine_started` and `hello` carry it, with a new run identifier and a manifest of the new roster; the process identifier is the same; a subscriber reconnecting from its last `seq` sees both events in order.
- Unchanged file: accepted, new run identifier, same roster hash.
- A turn open in each of `selecting`, an author attempt in flight, and waiting between retries: `busy` with the turn's identifier; the turn completes normally afterwards.
- `force` with a turn open: the turn ends `incomplete` `engine_stop` through the terminal path, no terminal delivery is sent, holds are recorded as a graceful stop records them and the new run lists them. `force` with a turn waiting between retries records no hold.
- A delivery of an earlier turn in flight: `busy` with `delivery` without `force`; with `force` it is ended as a stop ends it.
- During an apply, with and without `force`, at file writing, at an apply-time listing and at an effect dispatch: `busy` with `apply`; the apply completes; no apply is admitted after admission of a reload.
- Admission: an unforced reload never commits while a turn is open; after the commit no new turn is created, and a repeated submission still receives its stored reply.
- Two `reload` requests at once: exactly one stop and one start happen; the other request is refused `busy` or `stopping`.
- During start-time probing: `probing`.
- The requesting client disconnects before `reload_accepted` is written: the reload completes.

The check child and the executable:

- Executable removed before the request: `reload_unavailable` with `no_executable`, run unchanged. Replaced between step 3 and admission: `executable_changed`. Replaced after admission by another valid build: that build starts and the reload is confirmed.
- A `submit` sent while the check child runs is admitted and its turn runs; the lifecycle lock is not held during the check.
- A binary without `-check`: `reload_unavailable`. A check exiting 0 with malformed output, exiting 1 with a line count that does not match, printing another first line, or writing more than the caps: `reload_unavailable`, the group killed, nothing of its output in the reply.
- A check that does not return in 10 seconds, with a grandchild holding its pipes open: `reload_unavailable`, the whole group gone.
- The child inherits no descriptor but its three.

Signals and the handoff, as real processes:

- `SIGTERM` during the check: the request is answered `stopping`, the child's group is killed, the engine stops and exits, no new run starts.
- `SIGTERM` after admission, during the stop: the stop completes, the process exits, no new run starts; a second signal exits at once.
- Across a reload the lock is held at every instant: a second `syndicd` and a `syndic probe` started in a loop throughout never acquire it.
- After a reload the new image holds exactly the three standard descriptors and the lock from the old one; the socket file was absent between the two listeners; the holder record names the same process identifier and a later start time; the two environment additions are absent from a command the new run executes.
- A new image started with a descriptor number that is not the lock file acquires the lock in the ordinary way. One started with a descriptor that is the lock file but does not hold the lock, while another engine holds it, exits as a second engine does. In both, the environment additions are gone.
- A command and a local MCP server started by the new run do not hold the lock's descriptor; a second reload after the first works; and when the reloaded engine later exits while such a child survives it, the lock is free.
- The replacement fails (the executable is removed after admission): the process releases the lock, exits non-zero with the reason, and a manual start succeeds.
- A forced reload with a command running does not replace the image before the command's outcome is journaled. A reload with only an MCP run instance alive leaves no process of it behind, and the new run lists that server normally. Containment left unverified at the stop is journaled, the image is replaced, and the next start recovers it before reuse.
- v10: a health check in flight is cancelled; a cooldown and a suspension in force before the reload are in force after it; trial ownership is cleared as recovery clears it.
- v9: marks, provenance and persistent server state are unchanged across a reload.

The window and failed starts:

- The roster edited during the stop to another valid roster: the new run is governed by it, and the CLI prints the line saying the file changed after the check.
- The roster edited during the stop to an invalid one: the process exits non-zero with the refusal, the CLI reports `restart not confirmed` with no engine answering, and a manual start after the file is fixed succeeds with no effect repeated and no hold lost.
- A start that fails after `run_opened` (a test hook): the same, and the next start abandons that run.
- A mark committed after the check's snapshot and before admission, the file unchanged: the new start refuses the roster, the process exits non-zero, nothing falls back, and clients report only that the restart is not confirmed.
- A start made to fail in hold loading, and one in apply recovery, after `engine_started` is journaled, with a client polling `hello` throughout: no `hello` reports `started`, and the CLI does not exit 0.

Clients:

- The CLI does not report success while the new engine answers `probing`; it reports success at `started`; with probing held past the wait it exits 3 naming probing; an engine answering without the `reload_id` is not reported as the reload.
- TUI: refused shows the lines; accepted shows `engine: reloading`, then `engine: reloading (probing)`, reconnects, and the banner clears; a second TUI shows the same on the event; with no engine after 15 seconds it shows `engine: restart not confirmed`; against an engine without the request it shows the line of section 6.

## 9. Settled by the operator

- S1. There is a way to apply a roster change without the operator stopping and starting the engine by hand.

Everything else here is the author's proposal and open to review, in particular: restart in place rather than an in-process swap of the roster; the check run through the executable on disk; `force`; no confirmation; no signal.

## 10. Record of review

Revision 3, November 29, 2026: approved by Muse with no required change; blocked by Codex with one, four of its five from revision 2 satisfied. Revision 4 concedes it and takes the optional notes:

- The journal read may create both SQLite sidecar files, not only the shared-memory one, and the cases with absent and unavailable sidecars were missing (Codex 1; Muse optional). Section 2, "Reading the marks", and section 8.
- Optional notes taken: R8's rationale narrowed to the two keys it changes (both); unconfirmed containment is not a new fatal condition (Codex); cleanup of the probe's files when the check is killed, and the probe taking what remains of the child's deadline (Codex; Muse).

Revision 2, November 29, 2026: blocked by Codex (5 new required changes; 6 of its 8 from revision 1 satisfied) and by Muse (4 new; 10 of its 11 satisfied). Revision 3 concedes all nine:

- The backend's capabilities cannot be determined without running its support probe (Codex 1; Muse 1). Section 2 names the probe as the one exception, for a start and the check alike, inside the check child's group and deadline. No ordinary start changes.
- Referee and selector adapters are not start refusals (Muse 2). Step 5 is participants only; the others degrade as today.
- A non-finite number passes validation and fails manifest serialization (Codex 2). R8 and step 3.
- Marks are an input read twice (Codex 3; Muse 3). Section 2 names the four inputs; section 3's window covers each and runs from the check's read to the start's; section 5 and section 8 follow.
- The journal read (Codex 4; Muse optional). A non-migrating path, one read transaction, SQLite's reader coordination permitted and nothing else, an unreadable journal is exit 2.
- `started` could be observed on a start that then fails (Codex 5). R9 and section 5.
- The adopted lock descriptor stayed inheritable (Muse 4; Codex optional on ownership). Close-on-exec at all times but the replacement; ownership verified; additions removed on both paths.
- Optional notes taken: the `detail` vocabulary and the form of refusal lines (Codex); no lock held during the check (Muse); the executable replaced after admission (both).

Revision 1, November 29, 2026: blocked by Codex (8 required changes) and by Muse (11). Both found the same core faults, and revision 2 concedes all of them:

- The check could not match a start: marks come from the journal, some refusals sit outside roster validation, and a start does not resolve secrets (Codex 1; Muse 1, 2, 3). Section 2 now names an acceptance phase shared by a start and the check, opens the journal read-only for the marks, includes the backend-dependent and adapter refusals, sorts the lines, and drops secret resolution.
- One start could hash and parse different bytes (Codex 2). R6.
- The checker's output and the executable's identity were unspecified (Codex 3; Muse 6). Section 2's versioned output; section 3 step 4's child rules; the identity recorded at step 3 and compared at admission, with the remaining window stated.
- "A start, in every respect" hid the process handoff (Codex 4; Muse 5, 10). Section 4.
- The lock was released across the replacement (Codex 5; Muse 4). It is now held throughout, and a reload carries a `reload_id` so that a client can tell its successor from another start.
- Lifecycle serialization and signals (Codex 6; Muse 5, 7). One lifecycle state under one lock; admission rechecks it; the rules for a signal at each point; the commit does not depend on the requesting client; no apply after admission.
- Work other than the open turn (Muse 7; Codex optional, contrary). A delivery in flight refuses an unforced reload, because ending it records a hold. Commands and MCP instances are ended by the stop, with the handoff waiting as section 4 says.
- The window between check and start (Codex optional: keep; Muse 8: decide). Kept, stated, and tested both ways.
- Slow and late-failing starts (Codex 7; Muse 9). Section 6's rule for confirming a reload; deadlines are observation deadlines; section 5's examples corrected.
- The race assertion and missing acceptance (Codex 8; Muse 11). Section 8.
- Optional notes taken: the reason stays `engine_stop`, with the argument in section 3 (Codex; Muse asked for the argument); old engines, other TUIs and the second startup line (Muse); `syndic mcp login` is untouched (Codex).
**Revision 4 terminal votes.** Codex: APPROVE ("SQLite sidecar contract and acceptance cases — Satisfied."; "New required changes: None."). Muse: APPROVE ("New required changes: none."). Neither objected to S1. On the questions of section 11, Codex stated in its revision 4 verdict, and Muse in the optional notes of its revision 3 verdict, that no failure of a start that depends only on the roster's text was found outside the acceptance phase and that R8 and R9 are stated narrowly enough; Muse's revision 4 verdict did not return to section 11. There are no open points. Operator, November 29, 2026: "Please push v12 through ratification and task creation". Voted on the text of revision 4 at 41,227 bytes, SHA-256 `7caddfe06c3cece0042566247455dfd70e2eabd4c01245cf4830d48e8fba64cb`; this paragraph is the only difference between that text and this one. The record is `review/2026-11-29-v12-delta-rev4-review.md`.

## 11. Open for reviewers

- Whether any failure of a start that depends only on the roster's text remains outside the acceptance phase.
- Whether R8 and R9, which change every start, are stated narrowly enough.
