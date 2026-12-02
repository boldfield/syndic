# v14 delta: git, by the engine

Revision 6, DRAFT, dated December 2, 2026. Author: Fable. Not approved, not hash-bound. Revision 5 (94,131 bytes, SHA-256 `2635168cae5a6ec49bf2fbb015129fc0320fa664a33c622cf3b3c0eec3f889cd`) was approved by Codex on December 1, 2026; the operator then answered the open points of section 15, and this revision records the answers there and in section 16 and changes nothing else. Revision 4 (89,373 bytes, SHA-256 `df6c8dc6b2eee853ebe56de29f5f2b9742c1eb66be7fcde5805487dec30499e7`), revision 3 (74,646 bytes, SHA-256 `92e9c069d070439cc6590802622f30977d9d3ab1a372305bad7cb686c469053b`), revision 2 (56,846 bytes, SHA-256 `ecf278b6fae6549b0d33494becc7b2701d76e161b5867a9a397c5034735c9b89`) and revision 1 (32,292 bytes, SHA-256 `8d7f2c623e4e28b29ff937eb3428659d1cad957e01750f498562531d75f02508`) were each blocked by Codex on December 1, 2026; Muse reviewed none of the five; section 16 records the rounds. It builds on the v5 delta (tools, the snapshot, staged writes, the change set, apply, history, the revision loop), the v7 delta (commands and the sandbox), the v8 delta (deliberate mode), the v9 delta (MCP effects at apply, the canary set) and the v12 delta (reload) as ratified. It changes the clauses section 1 lists and no others. Peer review of this delta does not by itself authorize implementation.

## 0. Why

Operator direction, December 1, 2026: working with git repositories is a key part of working with agents, and syndic cannot read a repository's history, commit, make a branch, push, or open a pull request. The first version must do all five.

It cannot today, for three reasons that each hold alone. A command runs in a scratch copy of the workspace that leaves out `.git/` (v7 section 5: `.git/` is protected and is the default of `tools.exec.exclude`). Whatever a command writes is discarded (v7 section 5, O3). And under the required sandbox a command has no unrestricted network, and no credential unless the roster passes one in by name (v7 sections 3 and 4). Workspace files change only through `apply` (v5 section 6; v9 section 5 adds effects), and nothing in `apply` touches the repository.

Letting a model run `git` against the live repository would undo each of those protections: it would need the live tree and `.git/` writable from a command, and the operator's credentials inside the sandbox. This delta does not do that. It gives the work to the engine, as v5 gave it tool execution:

- A model reads the repository through three engine tools: status, log and diff.
- The author proposes a commit message, and may propose a branch name and a pull request. All three are part of the candidate, so the reviewers judge them with the diff.
- After the change set is applied, the engine makes one commit that holds that change set's reviewed bytes and nothing else, on a new branch where one is called for.
- The engine pushes the branch and opens the pull request.

No model can cause a branch, a commit, a fetch, a push or a pull request. A model proposes text; the operator's command, or the operator's roster setting acting on the operator's `/apply`, causes the rest.

## 1. Clauses changed

- G1. v5 section 6, "The tools": three read tools, `git_status`, `git_log` and `git_diff` (section 3), and two author tools, `commit_message` and `pull_request` (section 4).
- G2. v5 section 6, "Change set": `changes_hash` gains up to three lines when the turn has proposals (section 4).
- G3. v5 section 4, "Unchanged revision", and v8 section 2, "An unchanged revision": the comparison also compares the proposals (section 4).
- G4. v5 section 6, "What reviewers receive": the proposals (section 4).
- G5. v5 section 6, "Apply", and v9 section 5, "Apply": once a change set is applied, the engine may make a branch and a commit (section 5), push (section 6) and open a pull request (section 7), on the operator's command; and by itself, on the operator's setting, only after an apply that ended with everything applied, effects included (section 10).
- G6. v5 section 6, "Workspace and confinement", protected paths: the rule binds the tools. The engine's own `git` process reads and writes `.git/` (section 8). No tool is given a file under a protected path, from the work tree or from history (section 3).
- G7. v5 section 6, "Egress of file-derived content", and v9 section 8, "The canary set": the result of a git read tool is file-derived content, a turn that offers one is file-tainted, and the result enters the canary set (section 3).
- G8. v5 section 6, "History": `commit` and `pull_request` fields (section 9).
- G9. v2 section 8, arbitrary tool egress: a fetch contacts a remote, a push sends repository content to one, and a pull request sends a title and a body to a forge. None is a tool and no model chooses the destination. They are recorded here as operator-authorized egress (sections 6 and 7).
- G10. v2 section 8, repository configuration as untrusted: for a signed commit, a fetch, a push and a pull request, the engine runs programs the operator's git configuration names, unconfined, as the engine's user. Section 8 lists exactly which, and which configuration is refused. This is a separate exception from G9.
- G11. v12 section 3, admission and stop: the operations of this delta are admitted and drained as an apply is (section 10).
- G12. v7 section 3: the engine runs its own git and forge processes under a second stated configuration of each backend, one that enforces capability P in full and grants the filesystem, the network and the operator's agents (section 8).

With no `[git]` table on the roster, nothing changes: no tool, request or event of this delta exists, and the same requests, candidate hashes and manifest are built, byte for byte.

## 2. Configuration

```toml
[git]
read = false                      # the three read tools
log_emails = false                # identity addresses in git_log
commit = "off"                    # "off" | "manual" | "on_apply"
new_branch = "manual"             # "manual" | "proposed"
base_branches = ["main", "master"]
commit_to_base = false
push = "off"                      # "off" | "manual" | "on_commit"
forge = "github"                  # the provider for pull requests
pull_request = "off"              # "off" | "manual" | "on_push"
pull_request_draft = false
remote = "origin"                 # used only when the branch has no upstream
push_hooks = false
timeout = "120s"                  # limit on each git or forge process
max_view_bytes = 1073741824       # bounds on building a work-tree view (section 3)
max_view_entries = 100000
allow_unverified_git = false      # run a git newer than the verified range
```

Checked at roster load:

- `push` other than `off` requires `commit` other than `off`. `push = "on_commit"` pushes after each commit the engine makes, whether that commit came from `/commit` or from `on_apply`.
- `pull_request` other than `off` requires `push` other than `off`.
- `forge` names a provider this engine has (section 7). In this version the only one is `github`.
- `timeout` is at least one second. No name appears twice in `base_branches`, and each is a valid branch name.

The table is on the roster, not on a preset: what happens to the operator's repository does not depend on which preset a turn used.

**Which requests exist.** With the table present: `branch`. With `commit` not `off`: `commit`. With `push` not `off`: `push`, `git_state` and `fetch`. With `read = true`: `fetch` also. With `pull_request` not `off`: `pull_request_state` and `pull_request`. Any other request of this delta is refused with `git_off`.

**Binaries.** With the table present, engine start finds a `git` binary on the engine's `PATH`, and with `pull_request` other than `off` the forge provider's binary, and records each one's path and version in the run manifest with the `[git]` values. If one is missing the engine starts, logs it, and every operation that needs it is refused with `git_unavailable` or `forge_unavailable`; a read tool returns a tool error.

**Versions.** This delta relies on behaviour of particular versions. The implementation records a range of `git` versions, from a minimum (it must have ref transactions that verify and update a symbolic ref, and a switch that forbids fetching a missing object) to the newest version against which section 8's table of configuration keys was checked. A `git` older than the minimum is `git_unsupported`, for the read tools as well, whatever the roster says: the protocol of section 5 and the inert reads of section 8 need those abilities, and there is no weaker way of doing either. A `git` newer than the newest checked version is also `git_unsupported`, unless `allow_unverified_git = true`, which lifts the upper bound and nothing else; the roster reference states that a newer git may run programs the table does not know of. A forge program is used only at a version for which the evidence of section 15, O3, is recorded; another version is `forge_unsupported`.

**Containment.** Every process of this delta needs a backend that supports the configuration of section 8, "Containment and time", on this platform. Without one the operations are refused with `containment_unavailable` and the read tools are not offered.

**Self-test.** With `read = true`, engine start runs the test of section 8, "Reads are inert". If it fails, the engine starts, logs it, and the read tools are not offered.

## 3. Reading the repository

**Who has the tools.** With `git.read = true`, every role whose set holds `read` is offered `git_status`, `git_log` and `git_diff`, in whatever phase that set applies. Class `read`. No referee is asked, as for `read_file`. Calls count toward the caller's call bound and results fall under `tools.max_result_bytes`, as any result does.

**The repository.** The one whose work tree contains the workspace root. If there is none, each tool returns the tool error `no_repository`. Every path a tool takes or returns is relative to the workspace root, and a path of the repository outside the workspace root is never returned. A commit that touched only paths outside the workspace root is still listed by `git_log`, with its message and identity; section "What this does not protect" says so.

**`git_status{}`.** The checked-out branch or `detached`; the tip's commit id; the upstream if any, with the counts ahead and behind as the local remote-tracking ref stands and the time that remote was last fetched; and one line per path whose state differs from the tip commit, with which: `changed`, `deleted` or `untracked`, decided by the engine from the caller's view as for the work-tree diff below, under the same bounds; and, from git's index by object id alone, `staged` (the index entry differs from the tip's) and `conflict`. Ignored paths are not listed. The comparison is of raw bytes: a path the repository converts on commit can be reported `changed` where git would call it clean.

**`git_log{rev?, path?, max_count?}`.** Commits reachable from `rev` (default `HEAD`), newest first, limited to those touching `path` if given; `max_count` defaults to 20 and is at most 100. For each: the commit id, the parents' ids, the author's name, the author date, and the message.

**Addresses.** With `git.log_emails = false`, the default, the engine returns no author or committer address, and in each message it removes the address from every line of the trailer block that has the form `<token>: <name> <address>`. That is the whole of the rule. An address written anywhere else in a message is returned, and the roster reference says so. With `true`, the author's address is returned and messages are returned whole; the roster reference states that contributors' addresses are then sent where file content is sent.

**`git_diff{from?, to?, path?}`.**

- With `to`: the unified diff from commit `from` (default the first parent of `to`) to commit `to`.
- Without `to`: the diff from commit `from` (default `HEAD`) to the caller's view of the work tree, which is what `read_file` returns for that caller: the snapshot record with the staging overlay laid over it (for a reviewer, the frozen candidate's overlay, as v7 section 5 has it). Git does not read the work tree for this, and no size or time recorded in git's index is trusted in place of content.
- **The paths compared.** Required paths are every path, under the workspace root or the subtree of `path`, that `from`'s tree holds, that the index holds, for which the record holds a content or an absence, or that is staged in the caller's overlay. Discovered paths are those the walk below finds. Protected paths and `.git/` are in neither set.
- **Required paths.** The engine obtains the view content of every required path, observing through the mechanism of v5 section 6 any path the record does not yet hold, whether or not git would ignore it. Only an observed absence, or an overlay that removes nothing (v5 stages no deletion), makes a path absent: a path is never treated as absent because it was not looked at.
- **Discovery.** To find untracked files the engine walks directories through the same mechanism, as v7 section 5 builds a scratch directory, with the same treatment of links and special files. It does not descend into, or read, a path that the ignore rules exclude and that is not required. The ignore rules are evaluated by the engine, by git's documented rules for ignore files, over the `.gitignore` files as the caller's view holds them, so a staged `.gitignore` governs for the participant whose overlay holds it. Where the workspace root is below the repository's root, the `.gitignore` files of the directories above it, up to the repository's root, govern as git has them; the engine reads those through git, from the index or the tip and not from the work tree, since v5's observations do not reach above the workspace root, and the result says so. With these go the repository's exclude file and the excludes file the captured configuration names, each read once for the call and recorded with the result.
- **What is reported.** Every path whose view content differs from the commit's, every path the commit has and the view lacks, and every path the view has and the commit lacks.
- **Bounds.** Counted for one call, against `git.max_view_entries`: every path of the required set, from whichever source it came (the commit's tree, the index, the record, the overlay), and every directory entry the walk enumerates; a path counts once, and an empty file counts. Against `git.max_view_bytes`: bytes of content compared, the commit's side and the view's side alike, whether read now or served from the record, and every byte of ignore rules read, the `.gitignore` files, the repository's exclude file and the configured excludes file among them. A file's size is checked before it is read, content is read and compared in bounded pieces, and ignore rules are parsed and evaluated under the same cancellation. When a bound would be passed the call stops with the tool error `view_too_large` and returns no partial result. Observations completed before that stay in the record. The turn's deadline and a cancellation stop the work between entries and between pieces.
- Observations a reviewer's call makes extend the record under v5's rule for an observation after freeze and change nothing about the frozen candidate.
- Renames are not detected. A file git treats as binary is reported by name with `binary`. No external diff program, no text conversion and no filter runs (section 8).

**Revisions.** `rev`, `from` and `to` are each at most 200 bytes and have the form of a base followed by any number of steps. A base is `HEAD`, or 4 to 64 hexadecimal digits, or a name the engine resolves itself, in this order and no other, as `refs/heads/<name>`, `refs/remotes/<name>` or `refs/tags/<name>`; the name is made of `A-Z a-z 0-9 . _ / -`, does not begin with `-` or `refs/`, and contains no `..`. A step is `~` or `^`, optionally followed by decimal digits. Nothing else is a revision: no range, no `^-`, no `^!`, no `^@`, no `@{`, no path after a colon. The engine resolves the revision once to a single commit id, requires that commit to be reachable from a local branch, a remote-tracking branch or a tag, and uses that id, not the text, in every git process of the call. Replacement objects and grafts are disabled. Anything else is the tool error `bad_revision`. So the stash, the reflog and unreachable objects cannot be named, and a hexadecimal id of such an object is refused by the reachability rule.

**Paths.** A `path` argument is normalized as `read_file` normalizes one, must stay under the workspace root, and is passed to git as a literal path: pathspec magic and wildcards are off.

**Protected paths.** The protected patterns in force for the turn are applied to every path that appears in any result, on either side of a diff and in every commit of a log limited by path. A matching path is left out: no status line, no diff, and it does not count as a path a commit touched. A `path` argument that matches one is the tool error `not_found`, as for `read_file`. A result that left paths out ends with one line giving their number.

**What this does not protect.** The patterns are a rule about paths. They are not a guarantee about content.

- A secret once committed under a path the patterns do not match is in history, and a diff can return it. So is a protected file's content that was copied or renamed to an unprotected path in some commit.
- A commit message, an author name, a branch name and a tag name can hold anything their authors wrote, from commits anywhere in the repository, a subdirectory workspace included.
- After a fetch, remote-tracking branches hold what anyone with push access to the remote wrote.

The operator who turns `read` on is stating that the reachable history of the repository may be sent where file content is sent. The roster reference says so in those words.

**Results and the snapshot.** A git result is a tool result, taken when the call runs, stored by hash and journaled like any other. It is not an observation and the snapshot record makes no claim about it, with the one exception above: the view side of a work-tree diff and of `git_status` is made of observations.

**Egress and evidence.** A git result is file-derived content: it goes to the caller's endpoint, an author's results go to the reviewers as evidence, and a turn in which any role is offered the tools is file-tainted, with every consequence v5 section 6 gives that, the rule for web with file content included.

**The canary set.** File taint decides where content may go; it does not put history into the deterministic check. So a git result enters the turn's canary set when it is recorded, as the bytes git returned and as the rendered bytes given to the model, before any later pre-send check of any role, a later call in the same tool step included, without waiting for delivery to a model. It is part of the canary set stored with an effect set for apply-time checks (v9 section 5).

**Commands.** Nothing here changes what a command sees: no scratch directory holds `.git/`.

## 4. What the author proposes

**The tools.** Both class `write`, offered only to an author whose set holds `write`. A reviewer never has them. A call counts toward `tools.max_calls_per_turn`.

- `commit_message{message, branch?}`, offered when `git.commit` is not `off`. The `branch` argument is in the tool's schema only when `git.new_branch = "proposed"`.
- `pull_request{title, body}`, offered when `git.pull_request` is not `off`.

**Rules for the text.** All text is UTF-8 with no control character other than line feed, and in a body, tab.

- `message`: at most 4,096 bytes; a first line that is not empty and is at most 100 bytes. A message that does not end with a line feed is given one when the call is accepted. The bytes after that step are the message: they are what is staged, hashed, shown to reviewers, journaled and committed.
- `branch`: at most 100 bytes of `A-Z a-z 0-9 . _ / -`, not beginning with `-` or `refs/`, not `HEAD`, and a valid branch name by git's own check. The branch is always `refs/heads/<branch>`.
- `title`: one line, not empty, at most 200 bytes. `body`: at most 16,384 bytes.

The one exception to "not empty" is removal, below. A call that breaks a rule is a tool error and changes nothing. The same rules bind text the operator supplies in a request (sections 5 and 7). Apart from that final line feed, the engine never edits what was proposed and never adds to it: no prefix on a branch name, no trailer in a message, no line in a pull request. Nothing the engine creates in the repository or on the forge names syndic, a turn, a conversation or a candidate.

**Staging.** Each proposal is held with the turn's staging map. A later call replaces the earlier one whole. `commit_message` with an empty `message` removes the message and the branch; `pull_request` with an empty `title` removes the pull request. Proposals persist across revision rounds, as staged writes do.

**In the candidate.** At candidate freeze, when the turn has a change set, the proposals are stored with the candidate, and every later use reads them from the candidate, never from the staging map. `changes_hash` is computed over the canonical lines, the `snapshot:` line, and then, for each proposal present, in this order, one line ended by a line feed: `message:<lowercase hex SHA-256 of the message bytes>`, `branch:<name>`, `pull_request:<lowercase hex SHA-256 of the title bytes, one line feed, and the body bytes>`. With no proposal the hash is computed exactly as v5 defines it. v7's `overlay_sha256` is over file entries only and does not change.

**No change set.** Proposals of a turn with no change set are dropped at freeze, the candidate records that they were dropped, and the transcript says so. A turn with effects and no file change has nothing to commit.

**Unchanged revision.** v5's comparison (answer bytes and change-set lines, and under v9 the effects) also compares the three proposals: a proposal added, replaced or removed makes the revision changed. So a reviewer who blocks only a commit message can be answered by a revision that changes only the message.

**What reviewers receive.** Each proposal, fenced and labelled (`proposed commit message`, `proposed branch`, `proposed pull request`), before the diffs. A reviewer may block on any of them.

## 5. Branch and commit

**When.** `commit{turn_id, message?, branch?}` is accepted when `git.commit` is not `off`, the turn's change set is in state `applied`, and it has no published commit. The TUI sends it on `/commit`. The operator's own `/commit` needs only the change set applied: where the turn also has effects that are stopped or uncertain, the confirmation shows their state and the operator may still commit the files. Section 10 says when a commit follows an apply by itself, which is stricter.

**The repository.** As in section 3. Its identity, recorded with every operation of this delta, is the absolute path of its git directory.

**The message and the branch.** The message is the request's if it has one, recorded as `operator`, otherwise the candidate's, recorded as `candidate`; with neither, `no_message`. The branch is decided in this order:

1. The request names a `branch`: a new branch of that name. The operator's word, in any setting.
2. `new_branch = "proposed"`, the candidate carries a branch, and the checked-out branch is one of `base_branches` or nothing is checked out: a new branch of the proposed name.
3. Otherwise the checked-out branch, and a branch the candidate proposed is not used. So the first approved change of a piece of work starts a branch from the base, and later ones continue on it.

**Which paths.** Every path of the change set whose outcome is `applied`, except, each reported by name in the reply:

- `nested_repository`: a path inside a nested repository or a submodule;
- `ignored`: a path git ignores;
- `not_regular`: a path that the parent commit holds as a symbolic link, a submodule entry or a directory, or one of whose leading components the parent holds as a file. The engine commits regular files only, and will not turn another kind of entry into one;
- `converted`: a path the repository would convert on commit, decided as below;
- `unchanged`: a path whose reviewed bytes and mode equal what the parent commit already holds.

**Deciding `converted`.** No program runs. The engine asks git for the attributes of each path as the new tree's own attribute files give them, together with the attribute files outside the tree that the captured configuration names (section 8), and reads the line-ending settings from the captured configuration. Those attribute files are among the files whose hashes section 8 checks. A path is `converted` when it has a `filter` attribute, an `ident` attribute or a `working-tree-encoding` attribute, or when line-ending conversion applies to it and its reviewed bytes hold a carriage return followed by a line feed.

**Checks before anything is written.** All of them, in one pass, so that a refusal that can be foreseen leaves nothing behind:

- `no_repository`; `unborn_branch` (the repository has no commit yet); `operation_in_progress` (a merge, rebase, cherry-pick, revert or bisect is unfinished); `detached_head` (nothing is checked out and no new branch is to be made);
- `config_refused` (section 8);
- `no_message`; a message or branch that breaks section 4's rules;
- `branch_exists`: a new branch is to be made and `refs/heads/<name>` exists, or the remote a push would use advertised a branch of that name at its last fetch (section 6);
- `on_base_branch`: with `commit_to_base = false`, the commit would land on a branch named in `base_branches`;
- `nothing_to_commit`: no path remains;
- `content_changed{paths}`: a remaining path whose work-tree content, read through the confined open of v5 section 6, does not hash to the change set's `new_sha256`. So a commit is refused when the file was edited after the apply, or when a later change set was applied over it;
- `path_staged{paths}`: a remaining path whose entry in the operator's index differs from the parent commit's, or for which the index holds an entry at one of its leading components or beneath it (a file where the commit needs a directory, or the reverse). The operator has staged something of their own there, and the engine will not replace it.

**How the commit is made.** The engine does not ask git to commit the work tree.

1. It writes one blob for each remaining path from the bytes the journal holds for the change set, the bytes the reviewers saw, with no filter and no conversion. Each entry is a regular file. Its mode is the parent's for a path the parent has, and for a created path the mode v7's mode record gives it.
2. It builds the tree in an index file of its own, in the engine's temporary area, started from the parent's tree. The operator's index is not read into it.
3. It checks that the new tree differs from the parent's in exactly the remaining paths.
4. It creates the commit object: that tree, the one parent, the message bytes of section 4 unchanged, and the operator's identity from the captured configuration. No message cleanup runs. With signing configured, the commit is signed by the configured program. A repository with no identity is refused, and the reason is reported.
5. It journals `commit_intended` with the commit's id (section 9).
6. It takes git's lock on the operator's index and holds it to the end of step 9. Under the lock it reads the index and requires, again, everything `path_staged` requires; otherwise it releases the lock, records `commit_failed`, and nothing has changed.
7. It journals `commit_publishing`.
8. In one ref transaction it requires that `HEAD` still names the branch that was checked out when the checks ran, or is still detached, and that that branch, or the detached `HEAD`, is still at the parent; and then: for the checked-out branch, moves it from the parent to the commit; for a new branch, creates `refs/heads/<name>` at the commit and points `HEAD` at it. If a requirement fails the transaction changes nothing, the lock is released, and `commit_failed` is recorded. Otherwise it journals `commit_published`.
9. Still under the lock, it writes the index with the entry of each committed path set to the committed blob and every other entry as it was, and releases the lock by putting the new index in place. It then reads `HEAD` and the branch once more and journals `commit_finished{head}`, where `head` is `as_left` or `moved`.

**What the lock and the transaction do and do not exclude.** Any program that changes the index, a checkout or a switch among them, must take the same lock, so from step 6 to step 9 no such program can change the index or switch the checkout. A program that only repoints `HEAD` or moves the branch is refused by step 8 if it acted before the transaction. If it acts after the transaction and before step 9 ends, the engine cannot prevent it: the engine still writes the index it prepared, which is the right index for the branch it published, records `head: moved`, reports it, and counts the commit as published and not as finished for the purposes of section 10. The operator's checkout is then what that other program made of it.

No `pre-commit`, `commit-msg` or `post-commit` hook runs, under any setting, because git's commit command is not used, and no hook runs for the ref or index writes either (section 8). The work tree is never written.

**What the commit holds.** One commit whose parent was the tip of what was checked out, and whose tree differs from the parent's in exactly the remaining paths, each a regular file holding the reviewed bytes. Whatever else the operator has staged or modified is neither committed nor changed.

**The residual window.** Between the content check and step 8 the operator, or another program, can edit a committed path in the work tree. The commit still holds the reviewed bytes; the work tree then shows that edit as an uncommitted change, which is what it is.

**`branch{conversation_id, name}`.** The operator's own request, on `/branch <name>`: holding the index lock, and in one ref transaction that requires `HEAD` to name the same branch at the same tip as when the request was checked, create `refs/heads/<name>` at that tip and point `HEAD` at it, with no commit. The lock is released with the index unchanged. The name is checked under section 4's rule; `branch_exists`, `unborn_branch`, `operation_in_progress` and `config_refused` apply. It changes no file of the work tree and nothing in the index.

**Deletions.** v5 stages no deletion, so a commit never removes a path.

**An overridden turn.** Committed like any other; the journal's commit record carries that the change set was applied under human override. The commit itself does not.

## 6. Fetch and push

**The plan.** Every fetch and push acts on a plan the engine resolves first and records:

- the repository's identity;
- the source: the full name of the checked-out branch and the commit id at its tip;
- the remote: the branch's upstream remote, or `git.remote` if it has none;
- the effective fetch URL and the effective push URL of that remote, after every rewrite the captured configuration applies (`insteadOf`, `pushInsteadOf`, `pushurl`);
- the destination ref: the upstream's branch, or `refs/heads/<same name>`;
- for a push, the evidence below: the fetch it rests on, and the destination's commit id in that fetch, or that the destination was absent.

Refused while resolving: `no_remote`; `multiple_push_urls` (the remote has more than one push URL); `split_endpoints` (the effective fetch URL and push URL differ, so nothing fetched can be evidence of the place pushed to; not supported in this version); `mirror_remote` (the remote is configured as a mirror); `config_refused` (section 8), which includes a resolved URL that the configuration would rewrite a second time. The plan has a hash over those values.

**Fetch.** `fetch{conversation_id}`, on `/fetch`. It contacts the plan's fetch URL, records the branches that endpoint advertises, each with its commit id, and updates the remote-tracking refs of that remote under `refs/remotes/<remote>/` to match, with a refspec the engine supplies; the repository's configured fetch refspecs are not used. It fetches no tag, removes no ref, does not enter submodules, starts no maintenance, and writes only the objects received, those remote-tracking refs and their reflogs. No local branch, no index entry and no work-tree file changes. A fetch that completes is given the next fetch number for that repository and endpoint. No model can cause a fetch, and the read tools never fetch.

**Evidence.** What the engine knows of a remote is the advertised branch set of the latest completed fetch from that same endpoint: which branches exist there and at which commits. Remote-tracking refs are not evidence: one can be left over from a branch since deleted. A fetch that failed or was interrupted is not evidence, and neither is one from a different URL.

**One fetch, when the plan is prepared.** `git_state` fetches, and an automatic push fetches when it prepares its plan. There is no setting for this. Executing a push performs no second fetch: it uses the evidence of the plan it was given, by that fetch's number. Every push the engine sends therefore rests on a completed fetch of its own endpoint, and names either a commit the destination is expected to be at or that it is expected to be absent. Without that, the push is refused with `no_evidence`; there is no way to push on older or missing evidence.

**What the operator is shown.** `git_state{conversation_id}` fetches and returns the plan with its hash, both URLs without user-info, the fetch it rests on and whether it succeeded, whether the destination exists and at which commit, whether the branch is behind it, and the commits the push would send, each with its subject and whether the engine made it. "The engine made it" means the commit's id is one the engine journaled as its own (section 9).

**The commits a push would send.** The commits reachable from the source commit and not from any commit in the evidence's advertised set. This describes the remote as the fetch saw it; other branches there may move before the push, so it is the engine's best account and not a statement of what the remote will receive. The engine cannot establish the set, and says `outgoing_unknown`, when the repository is shallow.

**Push.** `push{conversation_id, plan}` carries the hash of the plan the operator saw. The engine resolves the plan again without fetching, against the same recorded fetch; if any value differs the push is refused with `plan_changed`. It requires that the destination's recorded commit is an ancestor of the source commit, or that the destination was absent; otherwise `behind`, and nothing is sent. It then sends the plan's commit id, not the branch name, to the plan's push URL and destination ref, on the condition, enforced by the remote, that the destination is still at the recorded commit or still absent. A destination that someone created or moved since the fetch fails that condition, and the push is `rejected`. Because the engine has already required ancestry, the condition can never cause a rewind. Tags are not followed, submodules are not pushed, and no configuration that adds a ref to a push is honoured. With no upstream, the destination is recorded as the branch's upstream after a successful push. The engine never pulls, merges or rebases. A branch that is behind its destination is the operator's to bring up to date.

**Under `manual`.** `/push` shows the `git_state` reply and asks for confirmation. With a failed fetch there is nothing to confirm: the reply carries the failure and `no_evidence`. With `outgoing_unknown` the list is marked as possibly incomplete and the operator decides.

**Under `on_commit`.** After a commit the engine made and finished, it fetches, resolves the plan and pushes without asking, only if all of these hold; otherwise nothing is pushed, the reply names the reason, and `/push` remains available:

- the fetch succeeded;
- the outgoing set is established, and every commit in it is one the engine made (`unrecorded_commits` otherwise);
- the destination is absent from the advertised set, or is the branch's recorded upstream (`remote_branch_exists` for a same-named branch the local branch does not track).

**Outcome.** A push has one of three recorded outcomes: `pushed`, a definitive refusal (`rejected`, `behind`, an authentication failure, a refused plan), or `unknown`, when the process was started and ended without a definitive answer (a timeout, a lost connection, output the engine cannot read). An `unknown` push stops the automatic steps after it. It is settled only by a later completed fetch from the push's own recorded endpoint: the destination advertised at the source commit or a descendant records it as `pushed`. A fetch from another URL, or an unchanged remote-tracking ref, settles nothing.

**Credentials and prompts.** Fetch and push run as the engine's user with the credential helpers and SSH command the captured configuration names. Nothing may prompt: terminal prompts and ask-pass programs are off and SSH runs in batch mode. An operation that needs an answer fails, and the reason is reported.

**Egress.** A fetch contacts the fetch URL. A push sends every object reachable from the source commit that the remote lacks to the push URL. Both URLs come from the operator's configuration, are shown, and are recorded; the cause is the operator's command or setting. No model input selects a remote, a URL or a destination ref, with one exception that is reviewed: a proposed branch name becomes the destination ref of a new branch.

## 7. Pull request

**The forge.** `git.forge` names a provider. A provider is a fixed part of the engine, not a command the roster supplies, and each one meets the same contract:

- it is given a forge host and a target repository, both derived by the engine from the push URL of the plan under which the branch was pushed; a head branch in that same repository; a base branch; a title; a body; and a draft flag. It opens one pull request with exactly those and returns its URL and number;
- it can report the default branch of that same target repository, and can list the open pull requests of that repository with a given head and base;
- it does not push, create a fork, choose another repository, or prompt. A head in a fork is not supported in this version;
- it uses a login the operator already holds outside syndic, so the roster carries no forge credential;
- it runs under the rules of section 8, and its binary and version are recorded in the manifest.

A push URL the provider cannot read as a host and repository of its forge is refused with `forge_mismatch`. Everything else in this section is the same for every provider. This version has one, `github`, which runs the `gh` binary. Another forge is a new value of `git.forge` and a provider that meets the contract, with no change to the rest of this delta; the roster key, the tool and the commands keep the name `pull_request` for every provider.

**The prepared pull request.** `pull_request_state{conversation_id, title?, body?}` prepares and returns, with a hash over all of it: the repository's identity; the host and target repository; the head branch and the `pushed` record that supports it; the base, which the engine asks the provider for at this moment; the title and body, the request's if it carries them and otherwise those of the candidate of the last engine commit on the branch; and the draft flag. The engine journals the whole prepared pull request, the texts and where each came from included, under that hash. The TUI shows all of it on `/pr`. `pull_request{conversation_id, plan}` carries the hash. The engine takes the stored preparation, never rebuilding the texts from the candidate; checks again what can have changed (the checked-out branch, the `pushed` record of its tip, that no pull request is recorded, and the base as the provider reports it now); refuses with `plan_changed` if any differs; and sends the stored values. A hash the engine has no preparation for, one already used, and one made before the engine last started are refused with `plan_expired`.

**Conditions.** Each refusal when preparing, before anything is sent:

- `on_base_branch`: the checked-out branch is one of `base_branches`.
- `not_pushed`: the engine has no `pushed` record of the branch's tip commit to this branch's destination.
- `exists`: the engine has recorded a pull request for this repository, head and base, or an `unknown` one (below). Later pushes update the pull request by being pushed; the engine opens no second one and does not edit the first.
- `no_proposal`: neither the request nor the candidate of the last engine commit on this branch carries a title.
- text that breaks section 4's rules.

**Outcome.** `opened`, with the URL and number; a definitive refusal by the forge; or `unknown`, when the provider's process was started and ended without a definitive answer. An `unknown` pull request may exist. It keeps its recorded host, repository, head and base, and blocks every automatic attempt for them.

**`/pr --retry`.** The engine asks the provider for the open pull requests with exactly the recorded host, repository, head and base.

- Exactly one: it is recorded as the engine's and nothing is created.
- None: the TUI says that the earlier attempt may still have succeeded, for instance as a pull request already closed or merged, and creates one only on the operator's confirmation of that sentence.
- More than one, or the listing fails: the state stays `unknown`, the TUI shows what was found, and `/pr --retry <number>` records the one the operator names, after the engine has checked that it has the recorded head and base.

**Egress.** The title and body go to the forge and may be public. They are reviewed text or the operator's text.

## 8. How git and a forge provider are run

**In general.**

- The engine runs the binaries recorded at start, as the engine's user, with the repository's work tree as the directory. For the operations of sections 5 to 7 no referee is asked.
- Every value that came from a model or a client is passed through standard input, or as the value of a named option, or after the marker that ends options, never where it could be read as an option. Revisions are passed as resolved commit ids, branches as full ref names, paths as literal paths.
- Aliases are never used: the engine names git's own commands.
- A lock held by another git process makes the operation fail as git fails. Nothing is retried.

**Containment and time.** v7 supports a backend at a stated configuration. This delta adds one configuration per backend, `git-process`, and a backend supports it only if contract tests show that, under it, capability P holds in full: every descendant is contained, one that starts a new session or detaches included; nothing contained can signal, trace or inspect a process outside; no new privileges; the containment's own control files cannot be changed from inside; nothing can be started outside the containment through a service of the platform; and a supervisor ends everything if the engine dies. The configuration grants what the work needs and the command sandbox withholds: the engine user's filesystem, the network, and the sockets of the operator's agents (an SSH agent, a signing agent, a credential store). It keeps whatever filesystem and service restrictions the backend needs in order to enforce P. Where a grant and P cannot both be had, P wins and the grant is withheld: if, on a platform, a credential helper can only work through a service that would also let a process escape, that helper does not work under this delta, and the roster reference names it. A service started inside an operation ends with it.

Each process has the limit `git.timeout`. Termination, for every cause, is v7 section 3's sequence, with its grace period and its cleanup deadline. If the backend does not confirm within the deadline that nothing contained remains, the engine does not wait further: it journals `git_containment_unverified` with the operation, records the operation's outcome as `unknown` (for a commit, as section 9 classifies what it finds), and closes a gate for the whole engine. The configuration grants the engine user's filesystem, so a surviving process can write to any repository and any workspace, not only the one it was started for. While any such containment is unverified, the engine admits no turn, no apply and no operation of this delta, in any conversation, and starts no further process for work already admitted: a turn that is open gets a tool error for its next tool call that would start one. The gate is closed and checked under the same lock as admission and process start, is journaled, and is still closed after a restart, until the supervisor or the start confirms that nothing contained remains.

**The environment.** Fixed by the engine: a fixed locale, no editor, no pager, prompts off. Every variable by which git, SSH or the forge program selects a program, a configuration file, a repository, an index, an object store or a trace output is unset or set by the engine; none is inherited. The variables the operator's agents need to be reached (the SSH agent's socket and the like) are passed, and the implementation lists them in the manifest.

**The captured configuration.** Git offers no way to withhold a repository's own configuration file from a git process, so the configuration cannot be frozen by construction. It is captured, overridden where a key allows it, refused where a key does not, and checked. This applies to every git process of this delta: the operations, the read tools, and recovery's checks. Before each operation or read call the engine reads the effective configuration once, with the file each value came from, and builds from it what the processes will run under:

- System and user configuration are replaced by a file the engine writes for the operation, holding only the values this delta uses: identity; signing key, format and program; the remote's URLs; URL rewrites; the SSH command; credential helpers with their URL scoping; attribute and line-ending settings; and the paths of attribute files outside the tree.
- **The table of keys.** The implementation holds a table, checked against each git version in the supported range, of every configuration key by which git runs a program, selects a host, or adds an effect to a command this delta uses. Each key has one of two treatments. Overridden: the engine passes an explicit value that takes precedence over the repository's file, using the reset that the key itself documents where the key is a list. Refused: the key's presence, in any file, is `config_refused`. A key that cannot be overridden reliably is refused. Hooks registered through configuration (`hook.<name>.command` and its companions) are refused, under every setting.
- **The hash check.** The engine records the hash of every configuration file in effect, and of every attribute file outside the tree that conversion uses (the repository's own attributes file and the one the configuration names), and compares them immediately before each process; a difference is `config_refused`.
- **The window that remains.** Between that comparison and git's own reading of its files, a program running as the operator can change the repository's configuration: add an include, a hook registration, or a URL rewrite the overrides do not cover. The engine cannot close this. Such a program already has the operator's authority over the repository; section 15, O6, states the consequence.
- A URL the engine has resolved is passed as resolved, and the operation is refused if the configuration would rewrite it again.

**Configuration the engine refuses.** With `config_refused`, naming the key:

- a configuration file in effect, or a file named by an include, whose real location, after symbolic links are resolved, lies inside the work tree outside `.git/`. A change set can write such a file, and it must not gain the operator's authority;
- an include conditioned on the branch name (`onbranch`). A proposed branch name must not select configuration;
- a program this section authorizes (the signing program, the SSH command, a credential helper, a remote helper, the `pre-push` hook) whose real location lies inside the work tree outside `.git/`;
- `core.gitProxy`, and any other key that names a transport program this section does not authorize.

**Programs the operator's configuration names.** The engine lets git run these, unconfined apart from process containment, as the engine's user, and no others:

- for a commit: the signing program, when signing is configured;
- for a fetch and a push: the SSH command, credential helpers, and a remote helper for the URL's scheme;
- for a push, only with `push_hooks = true`: the `pre-push` hook.

Everything else that git could run is turned off for every process: every hook kept in a hooks directory, by giving git an empty one the engine owns, the hooks of ref updates and index writes included (hooks registered through configuration are refused above); the filesystem monitor; filters, external diff and text conversion; signature verification when showing history; ask-pass programs; automatic maintenance and commit-graph writing. With `push_hooks = true`, the push alone is given a hooks directory the engine makes that holds the `pre-push` hook of the repository's hooks directory and nothing else. That is the only hook the setting authorizes.

**The residual the operator accepts.** Three things, which section 15, O6, puts to the operator:

- An authorized program can read files the engine does not control. A signing program reads its own configuration and keyring; SSH reads its configuration files; a credential helper or a remote helper reads what it reads; a `pre-push` hook can run the repository's tests. Where any of those files is in the work tree, an applied change set can change what the program does without changing any git configuration. Refusing programs located in the work tree removes the plainest case and not this one.
- An authorized program runs with the engine user's access to the repository. During a push or a fetch it can change the index, the checkout or the work tree. The engine's rules describe what the engine does; they are not a promise about what the operator's helpers do.
- The window in the hash check above. Configuration added in that window can undo the restrictions this section sets: it can name a program, a hook or a destination the engine did not capture, for a read as much as for a push. So "Reads are inert" and the limits on programs and destinations hold on condition that the captured configuration is still the one in force when git reads its files; the hash check narrows the chance that it is not and does not enforce it. This is a limit of this design, which runs git against the operator's own repository directory, and not of every possible design.

**Reads are inert.** A read tool call, every check of section 5 and every check of recovery run git under the captured configuration, with its refusals, so that it executes no configured program and contacts no host: everything turned off above is off; replacement objects are off; submodules are not entered; an object missing from a partial clone is not fetched, and the call returns the tool error `object_unavailable`; optional locks are off, so nothing is written to `.git/`. The engine compares work-tree content itself (section 3), so git is never asked to. No program of the list above is authorized for a read.

**The start self-test.** In a repository made for the test, with a filesystem monitor, a filter, a text conversion, an external diff, a signature verifier, an ask-pass program and every hook of a hooks directory each set to a program that leaves a mark, and a missing object, the engine runs each read operation and requires no mark, no change under `.git/`, and no connection attempt. It is a check that the recorded binary behaves as the implementation expects. It is not a proof that no other route exists; the supported version range and the table of keys are the contract.

**What a change set can and cannot influence.** An applied change set can write `.gitattributes`, `.gitmodules` and any other work-tree file. The engine reads attributes only to leave a path out of a commit (`converted`), and never enters a submodule. Beyond that, the residual above is the whole of it.

**Recorded output.** Exit status and messages are journaled and shown to the operator after the engine's scrubber for known secret values has run and the user-info part of any URL is removed. This is not a claim that the output holds no credential: a helper can print one in another form. Output of these processes is never given to a model.

## 9. Recording, recovery and history

**Journal.** Each record carries the repository's identity.

- `commit_intended{turn_id, head, branch, new_branch, parent, commit, paths, message_sha256, message_source}`, written after the commit object exists and before the index lock is taken; `commit_publishing`, written under the lock immediately before the ref transaction; `commit_published`, after it; `commit_finished{head}`, after the index is in place; or `commit_failed{reason}`.
- `branch_created{name, at}` for `/branch`, written before the ref transaction, then `branch_finished`.
- `fetch_started{plan}`, then `fetch_finished{result, number, advertised}`.
- `push_started{plan}`, then `push_finished{outcome}`.
- `pull_request_started{plan}`, then `pull_request_finished{outcome, url, number}`.

Texts are stored by hash.

**The engine's commits.** A commit is the engine's when its id is in a `commit_intended` record whose commit was published. Nothing else makes it so; in particular not its parent, message or author.

**Two facts.** The journal keeps two facts about a commit apart. Publication is `none`, `established` or `unresolved`. The index is `written`, `pending` or `unresolved`. A change set may be given a new commit only when publication is `none`.

**Recovery.** It moves no ref, writes no index, removes no file and contacts no host. For each unfinished commit:

- `commit_intended` with no `commit_publishing`: the ref transaction was never started. Publication `none`; `commit_failed{reason: "interrupted"}`; the unreferenced object is left for git to collect.
- `commit_published` is in the journal: publication `established`, whatever the refs say now. A branch reset or deleted since does not undo the record.
- `commit_publishing` with no `commit_published`: the transaction may have run in part or in full. If the commit is the recorded branch's tip or an ancestor of it, publication is `established`. Otherwise it is `unresolved`: the commit may have been published and then removed, or never published, and the engine cannot tell. No new commit is made for that change set until the operator, shown what was found, says with `/commit --abandon` that the earlier attempt is to be disregarded; the confirmation says plainly that the earlier attempt may in fact have been published and that a new commit may then duplicate it. That statement is journaled and sets publication to `none`; it is the operator's waiver, not evidence that nothing was published.

For a commit whose publication is `established` and that has no `commit_finished`, the index is classified in this order:

1. `HEAD` does not name the recorded branch, or that branch's tip is not exactly the commit: `unresolved`. The engine never touches the index for this commit again.
2. Each committed path's index entry equals the commit's: `written`.
3. Each committed path's index entry equals the parent's, and no entry conflicts with a committed path: `pending`.
4. Otherwise: `unresolved`.

**Finishing a pending index.** A `commit` request for a change set whose index is `pending` takes the index lock, checks rule 1 and rule 3 again under it, writes the index as step 9 of section 5 does, and journals `commit_finished`. If a check fails the index becomes `unresolved` and nothing is written. No commit is created and no ref is moved.

**An index lock left behind.** If the engine stopped while it held the index lock, a lock file may remain and the operator's git will refuse to write the index. The engine does not remove it: it cannot prove that the file now at that name is the one it made. Recovery reports that an unfinished commit attempt exists and that an index lock file is present, without claiming the file is that attempt's, and the operator removes it.

In every case but publication `none`, a `commit` request for the change set returns the recorded commit and creates none.

- A `/branch` with no `branch_finished`: reported with whether the ref exists and whether `HEAD` names it.
- A `fetch_started` with no ending: `interrupted`. It gets no fetch number and is not evidence, whatever refs it moved.
- An unfinished push or pull request: `unknown` (sections 6 and 7).

**History.** In the canonical history document, after the fields v5 and v9 define for a turn, in this order: for a change set with a published commit, one field `commit`, whose value is the full commit id, one space, and the branch's short name; and for the turn whose candidate supplied the title of a pull request the engine opened, or, where the operator supplied it, the turn of the last engine commit on that branch at the time, one field `pull_request` whose value is the URL. Both are framed as v5 frames a field and are under `context_hash`. A turn with neither has no such field and its history is byte for byte as today; history documents already recorded are not recomputed. Push state is not in history.

## 10. Apply, exclusivity and the engine's lifecycle

**Operations.** The operations of this delta are `commit`, `branch`, `fetch`, `git_state`, `push`, `pull_request_state` and `pull_request`. A read tool call is not one: it is a tool call of a turn, runs under the turn's rules, and ends with the turn, a turn ended by a forced reload included.

**Exclusivity.**

| Operation | Not while | May run during a turn |
|---|---|---|
| `commit`, `branch` | a turn, an apply, any other operation | no |
| `push` with `push_hooks = true` | a turn, an apply, any other operation | no |
| `fetch`, `git_state`, `push` otherwise, `pull_request_state`, `pull_request` | an apply, any other operation | yes |

`submit` and `apply` are refused `busy` while an operation of the first two rows runs, and `apply` while any operation runs. So the engine itself does not change the checked-out branch or the index under a turn, and does not run a `pre-push` hook beside one, while a fetch or a push without hooks can run beside a turn; a read tool then sees remote-tracking refs as they are at the moment of its call. What the operator's SSH command or helpers do during a fetch or a push is outside this rule (section 8, the residual).

**After an apply.** v9 section 5 makes an apply a file phase followed by effects in order. The automatic chain starts only when all of these hold:

- the `apply` request is the one whose own work brought the change set to `applied`, and, where the turn has an effect set, that set to `applied`: every effect done, none stopped, refused, closed or uncertain;
- no chain was started for that turn before.

`chain_started{turn_id}` is journaled, and the chain runs inside the apply's exclusive section, after the last effect's outcome is recorded.

**The steps.** Each step runs only when its setting asks for it and the step before it ended as stated; the first that does not ends the chain, and the reply names it and why.

1. Commit, with `commit = "on_apply"`. It counts as done only at `commit_finished` with `head: as_left`: a commit that was published but whose index step failed or is pending, or after which `HEAD` was found moved, ends the chain with `index_pending` or `head_moved`.
2. Push, with `push = "on_commit"`, under section 6's conditions. It counts as done only with the outcome `pushed`.
3. Pull request, with `pull_request = "on_push"`, when no pull request, and no `unknown` one, is recorded for the repository, head and base, and the candidate of the last engine commit on the branch carries a title. The engine prepares it as section 7 says and sends it without asking.

**After the operator's own commands.** A `/commit` that ends at `commit_finished` with `head: as_left` is followed by step 2, and a `/push`, or a step 2, that ends `pushed` is followed by step 3, each under the same conditions. So with `pull_request = "on_push"` the first successful push of a branch opens its pull request however that push was started, and no later push opens another.

**What starts no chain.** A repeated `apply`, an `apply` that resumes after a stopped effect, an `apply` on a set that is already final, and recovery. A chain that was interrupted is not resumed by the engine. In each case the operator has `/commit`, `/push` and `/pr`. An apply that succeeds while its commit is refused still succeeded; its reply says the commit was not made and why.

**Admission, stop and reload.** Each operation is admitted under the lifecycle lock as an apply is (v12 section 3): none is admitted after a stop or a reload is admitted, and a reload requested while one runs is refused `busy` with detail `git`, whatever `force` is. On a stop signal the engine lets a running operation reach its next recorded point within `stop_grace`, then terminates everything it contains by section 8's sequence; what was in flight is recorded as section 9 gives, and a containment that could not be confirmed empty is carried to the next start as section 8 says.

## 11. Wire and clients

- Requests `commit`, `branch`, `fetch`, `git_state`, `push`, `pull_request_state` and `pull_request`, and events for each start and ending. The protocol version is raised; an older client sees neither the commands nor the events.
- The `apply` reply gains the outcome of each automatic step that followed it.
- TUI: `/commit` shows the message, the branch and the paths, with the paths left out and why, and asks for confirmation; `-m <text>` and `--branch <name>` supply the operator's. `/branch <name>`. `/fetch`. `/push` shows the `git_state` reply and asks for confirmation. `/pr` shows the prepared pull request and asks for confirmation; `/pr --retry` as section 7 has it. `/commit --abandon` as section 9 has it. The `changes` tab shows, per change set, the branch, the commit id, the push outcome and the pull request.
- The progress line shows a git read call like any tool call.
- The participants reply and the start log carry one line with the `[git]` values in force.

## 12. What does not change

- What a command sees, the sandbox, and that a command's writes are discarded.
- Protected paths for every tool. `.git/` stays out of every scratch directory, and no tool returns a file from it.
- Staging, the base check, the file phase and the effect phase of `apply`, their states, and `discard`.
- The referee, admission of model requests, budgets and capacity.
- A solo preset has no write tools, so a solo turn has nothing to commit; a solo role that holds `read` may have the read tools. In a deliberate preset the integrator holds the author's write set while integrating (v8 section 3), and the two author tools of section 4 with it.

## 13. Acceptance

Tests use the real `git` binary on repositories made in temporary directories, repositories on the filesystem as remotes, marker programs for configured commands, and a stub program in place of the forge provider's binary. No test uses the network or a credential. The stub proves what the engine asks of a provider, not what the real program does; section 15, O3, is about that.

Read, behaviour: status of a clean tree and of staged, modified, untracked, conflicted and ignored paths; log with and without `path` and at the `max_count` limit; diff between two commits; a work-tree diff equal, path for path, to what `read_file` returns in the same turn, with the author's staged writes in it and a reviewer's showing the frozen candidate; in a turn that has observed nothing, an untracked file and a file in a nested untracked directory are reported, and an ignored directory is neither entered nor read; a clean work tree compared with an older `from` shows that commit's difference; a file whose content the operator staged is reported `staged` and compared by content with the commit; a file that differs from the commit only in line endings is reported as changed; a role without `read` is not offered the tools; a turn that offers them is file-tainted.

Read, the record: a file the turn observed as modified and that an editor then restored to the commit's content is still shown as modified; a recorded absence of a tracked file is shown as a deletion; every file whose content the diff relied on is in the record afterwards; `view_too_large` at the entry bound in a tree of empty directories, at the byte bound counting content already in the record and the commit's side, and for one file larger than the bound without that file being read into memory, each with no partial result and with completed observations kept; work cancelled by the turn's deadline during a walk and during a comparison; with `from` an older commit that tracks a file which is now untracked and ignored, the file is compared by content and not reported deleted; a `.gitignore` staged by the author governs the author's discovery and not a reviewer's of an earlier candidate; the engine's ignore evaluation agrees with git's on a fixture of negations, directory patterns, anchored patterns and nested files, and, for a workspace below the repository's root, on a rule in a `.gitignore` above the workspace; `view_too_large` for an exclude file larger than the byte bound, for `.gitignore` files that together pass it, and for a commit whose tree holds more paths than the entry bound though every file is empty; a reviewer's diff adds observations bound to its verdict and leaves the candidate's `snapshot_hash` unchanged.

Read, bounds: with `log_emails = false` no author or committer address, and none in a `Co-authored-by` trailer, while an address in the body of a message is returned; with `true` the author's address and the whole message. Each refused revision form: a range with two and with three dots, `^-1`, `^!`, `^@`, `@{1}`, a path after a colon, `refs/stash`, `stash`, a name beginning with `-`, the hexadecimal id of a stash commit and of an unreachable commit. A replacement object does not change what a reachable commit shows. A `path` holding pathspec magic or a wildcard is taken literally. A workspace root below the repository root returns no path outside it. A protected path is absent from status, from both sides of a diff of a commit that changed or renamed it, from a log limited to it, and refused as `path`, with the count line.

Read, inert: the start self-test fails when any one of its marks is allowed to appear, and the tools are then not offered; with a filesystem monitor, a clean filter, a text conversion, an external diff, `log.showSignature` with a verifier, an ask-pass program and hooks configured to leave marks, every read tool leaves none and leaves `.git/` byte for byte unchanged; in a partial clone a call needing a missing object returns `object_unavailable` and makes no connection.

Canary: a string of 16 bytes that exists only in an old commit and was returned by `git_diff` is refused in a later `web_fetch` URL of the same tool step, in an MCP argument of a later step, and in an effect's arguments at apply.

Proposals: each is staged, shown to reviewers, and changes `changes_hash` by exactly the stated line; each rule of section 4 refused, for the author and for the operator's text; removal by empty message and by empty title; a message without a final line feed is staged, hashed, shown and committed with one, and one with a final line feed is unchanged; no proposal leaves `changes_hash` as v5 computes it and `overlay_sha256` is unchanged by any proposal; proposals with no change set are dropped and the transcript says so; `branch` is absent from the schema unless `new_branch = "proposed"`; a revision that changes only the message, only the branch, or only the pull request is not `revision_unchanged`, and one that changes none of them and nothing else is; a commit after a later staging change uses the candidate's stored proposal.

Commit: the tree differs from the parent's in exactly the remaining paths and each holds the reviewed bytes, also when the work-tree file is replaced by other content, and by a symbolic link, between the check and the commit; the message bytes in the commit equal the staged message, with trailing spaces, blank lines inside it and a line beginning with `#` preserved; nothing the engine added appears in the message or identity; a file the operator staged and one the operator modified are untouched in the index and the work tree; `path_staged` for a path staged whole and for one staged in part; `converted` for a path with a filter attribute, with `ident`, with a working-tree encoding, and for line-ending conversion, with no program run, and where the change set itself adds the attribute; `not_regular` for a path the parent holds as a symbolic link that the operator replaced with a file, for a submodule entry and for a file-and-directory conflict; `unchanged` and `nothing_to_commit`; each other refusal of section 5, and after each one no branch, no ref change and no index change; an unborn repository; the branch moved by another process between the check and publication is refused and nothing is published; `HEAD` repointed to another branch at the same commit between the check and publication is refused; an index write by another process is excluded while the engine holds the lock, and one made before the lock that stages a committed path is refused under it; a staged `a/b` where the commit needs the file `a`, and the reverse, are `path_staged`; for a new branch, the old branch advanced by another process before the transaction is refused and no branch is created; `HEAD` repointed after the transaction and before the index is written gives `head: moved`, the index as prepared, and no automatic push; `/branch` against a checkout that holds the index lock fails as git's lock does and never interleaves; a second `commit` returns the first; no commit hook, no `reference-transaction` hook and no `post-index-change` hook runs.

Branch: each of the three cases; a proposed branch used from a base branch and not used from a work branch; `branch_exists` for a local name and for a name the remote advertised; a new branch exists only at its commit; `on_base_branch` with `commit_to_base = false` and a commit on the base with it `true`; `/branch` changes no work-tree file and no index entry; a configuration with an `onbranch` include, one including a tracked file, one including a tracked file through a symbolic link outside the work tree, a signing program, an SSH command and a credential helper located in the work tree, `core.gitProxy`, and a hook registered through configuration for `reference-transaction` and for `pre-push`, with `push_hooks` both ways, are each `config_refused` for every operation and for every read tool.

Configuration and environment: a second credential helper added to the repository's configuration file after capture is refused by the hash comparison, and one present at capture is passed once and not twice; an inherited `GIT_SSH_COMMAND`, `GIT_ASKPASS`, `GIT_DIR` and `GIT_CONFIG_GLOBAL` in the engine's environment have no effect; a resolved URL that the configuration would rewrite again is refused; a change to the repository's attributes file after capture is refused; a `git` newer than the verified range is `git_unsupported` and runs with `allow_unverified_git = true`; a `git` older than the minimum is `git_unsupported` with the setting both ways, and no operation or read falls back to another method; a fixture that changes the configuration after the hash comparison shows the stated window and is recorded as a known residual, not as a pass.

Containment: under the `git-process` configuration of each backend, a contained process cannot signal or trace the engine, cannot change the containment's control files, and cannot start a process outside through a platform service, while it can read the repository, reach a filesystem remote and reach an agent socket; a helper that starts a new session and detaches is gone when the operation ends, at the timeout, and after the engine is killed; a containment made never to confirm gives `git_containment_unverified` within the cleanup deadline, an `unknown` outcome, and no turn, apply or operation admitted until it is confirmed empty, across a restart; with two conversations in two repositories, an unverified containment from the first refuses a turn, an apply and an operation in the second, before and after a restart, and a turn already open in the second gets a tool error for its next tool call that would start a process.

Fetch: a commit pushed to the remote by another clone appears under the remote-tracking ref and in the advertised set while the local branch, the index and the work tree are unchanged; a configured fetch refspec that would write outside the remote's namespace, a configured tag fetch, pruning, a submodule and automatic maintenance are each without effect, and nothing is written but objects, the remote-tracking refs and their reflogs; a fetch stopped after it moved one ref is `interrupted`, has no number, and is not used as evidence; a read tool call causes no fetch.

Push: the commit reaches the remote; no upstream uses `git.remote` and records the upstream; a rejected push leaves the branch unchanged; `plan_changed` when, with the tip unchanged, the branch is switched to another branch at the same commit, the upstream is changed, and the remote's URL is changed; a `pushurl` and a `pushInsteadOf` rewrite are shown as the effective URL and used; `multiple_push_urls`; `mirror_remote`; configured tag following and submodule pushing add nothing to what is sent; `outgoing_unknown` for a shallow repository; `split_endpoints`; `no_evidence` when the first fetch of a repository fails, with nothing sent; a destination the fetch recorded as absent is pushed on the condition of absence and is `rejected` if it has appeared; executing a push performs no fetch and uses the plan's recorded fetch; `on_commit` pushes when only the engine's commits are outgoing, and reports `unrecorded_commits` for a commit with the same parent and message as an engine commit and a different tree, and for a commit that only a stale remote-tracking ref of a deleted remote branch would have hidden; `remote_branch_exists`; a destination created at an ancestor of the source, and one rewound, between the fetch and the push are each `rejected` by the remote's condition and nothing is updated; `behind`; an `unknown` push is not settled by a fetch after the remote's URL was changed and is settled by one from the recorded endpoint; a push whose process is killed after it starts is `unknown`, stops the chain, and is settled by the next fetch; `pre-push` does not run with `push_hooks = false` and runs with `true`; a remote URL with user-info is journaled without it.

Pull request: a `forge` value the engine does not have is refused at roster load; the stub receives the host, the repository, the head, the base, the title and body unchanged, and the draft flag when set, and is never asked to push or fork; `forge_mismatch`; each refusal of section 7; `on_push` opens one after the first push and none after the second; the operator's text replaces the candidate's; `plan_changed` when the branch or the base the provider reports changes between `/pr` being shown and confirmed; the operator's title and body given at preparation are the ones sent, though the candidate carries others; `plan_expired` for an unknown hash, a used one, and one from before a restart; a stub that creates the pull request and then fails to answer leaves `unknown`, no automatic attempt follows, `/pr --retry` records the existing one; with a stub that lists none it creates only after the confirmation; with a stub that lists one for the same head and a different base it is not adopted; with two, and with a failed listing, the state stays `unknown` until the operator names one; a provider version without recorded evidence is `forge_unsupported`.

Apply and lifecycle: with effects, the chain starts after the last effect and not when one stops or is uncertain; resuming the apply afterwards starts no chain; a repeated `apply` on an applied set starts none; `/commit` is accepted with a stopped effect and starts no automatic commit; a commit whose index step is made to fail ends the chain with `index_pending` and no push follows; with `on_push`, a manual `/push` opens the pull request once and a second push opens none; a reload and a stop requested during a commit, a fetch, a push and a pull request are each handled as section 10 says, and no process of the operation remains afterwards; `submit` during a commit is `busy`, during a push without hooks is admitted, and during a push with `push_hooks = true` is `busy`; a forced reload during a turn ends a running read tool call with the turn.

Recovery, by stopping the engine at each point with a barrier: after `commit_intended` and before `commit_publishing`, publication `none` and a new commit possible; after `commit_publishing` with the ref moved, `established`; after `commit_publishing` with the ref not moved, and with the ref moved and then reset before restart, `unresolved` in both, no new commit until `/commit --abandon`, and a new commit after it; `commit_published` followed by a branch reset stays `established`; an index left at the parent's entries is `pending` and the next `commit` writes it under the lock and creates no commit; the same after another branch was checked out is `unresolved` and nothing is written; the confirmation of `/commit --abandon` says that the earlier attempt may have been published and that a new commit may duplicate it; a descendant commit that leaves every committed entry equal is `unresolved` by rule 1, not `written`; a new branch whose ref exists while `HEAD` does not name it is `unresolved`; an index lock file present at start is reported and not removed, whoever made it; an interrupted `/branch` is reported; an unfinished push and pull request are `unknown`.

Unchanged: with no `[git]` table, the requests, candidate hashes and manifest of an existing test turn are byte for byte what they were, and every request of this delta is refused.

## 14. Left out

- A file's content at a commit, `blame`, and searching history.
- Switching to an existing branch, deleting a branch, and a branch per conversation.
- Committing a path the repository converts or filters (Git LFS among them). The operator commits those.
- Editing, closing or merging a pull request, and reading its reviews or checks. An MCP server granted under v9 can do these. A head branch in a fork.
- Providers for forges other than GitHub. Section 7 gives the contract one must meet.
- Pull, merge, rebase, amend, tags, stash and force push.
- A first commit in a repository that has none.
- Applying without the operator's `/apply`.

## 15. Settled, and open, for the operator

Settled, December 1, 2026:

- The automatic modes (`on_apply`, `on_commit`, `on_push`) are in the first version, with `manual`.
- Nothing about syndic's operation goes into a commit. This draft extends that to branch names and pull requests (section 4).
- Status, log and diff are in the first version.
- Hooks are off by default.
- Branch creation and pull requests are in the first version.
- An engine commit does not land on a base branch unless the roster allows it (`commit_to_base`).
- Pull requests go through the forge's own command-line tool, and the design must admit other forges (section 7).
- Whether `git_log` returns email addresses is the operator's setting (`log_emails`).
- The engine fetches.

Codex said of O1 to O5 as revision 2 had them that it would ratify each. They stay here because they are the operator's.

Answered by the operator, December 2, 2026. Each of O1 to O11 below is accepted as written, with what the operator added noted at the point:

- O1. Revision 2 changes what "hooks" means. The engine now builds the commit itself, so commit hooks never run, and the setting, renamed `push_hooks`, covers only `pre-push`. A repository's lint or format hook cannot be made to run on an engine commit. Reviewers asked for a commit that holds exactly the reviewed bytes; a commit hook that rewrites files is at odds with that. Accepted for now; the operator means to revisit whether a repository's commit hooks can be honoured.
- O2. For the same reason, a path the repository filters or converts (Git LFS, line-ending normalization that would change the bytes) is left out of the engine's commit and reported, for the operator to commit by hand. Accepted.
- O3. The tests use a stub for the forge program. Evidence that the real `gh`, at a stated version, behaves as the provider contract needs (no implicit push or fork, a definite result) has to come from a run against a real forge by the operator. It would be a redacted record under `docs/evidence/`, not a test, and the provider is enabled only for versions that have it (section 2, "Versions"). Accepted. The operator has directed the author to make the run on the operator's account; the record is required as stated before the provider is enabled, whoever makes the run.
- O4. With `log_emails = false` an address written in the body of a commit message is still returned. S8 is read here as covering identity fields and trailers. If the operator wants every address-like string removed from messages, that is a different and lossier rule. Accepted.
- O5. A configuration that includes a file tracked in the repository, or that names a signing program, SSH command or credential helper located in the work tree, is refused for every engine operation. An operator whose setup depends on that cannot use this delta's commit, push or pull request until they change it. Accepted.
- O6. The residual of section 8, in three parts. First: a signing program, SSH, a credential helper, a remote helper or a `pre-push` hook reads files the engine does not control, its own configuration among them, and where such a file is in the work tree an applied change set can change what the program does. Second: those programs run with the operator's access and can change the index, the checkout or the work tree while they run. Third: a program running as the operator can change the repository's git configuration in the moment between the engine's check and git's reading of it, and configuration added then can name a program, a hook or a destination the engine did not capture, so the limits on programs and destinations, and that reads run nothing, hold only while the captured configuration stays in force. The engine cannot detect or prevent any of the three. Reducing them would take a more restrictive design, for instance one that runs git only in a repository directory the engine owns, and that design would exclude some existing setups. Accepted.
- O7. Revision 3 removes the `fetch` setting: the engine always fetches before `/push` shows its list and before any push, because the rules for an automatic push need current evidence of the remote. `/push` therefore always contacts the remote before the operator confirms. Accepted.
- O8. The engine's git and forge processes need a containment backend that passes contract tests under a new configuration (section 8). On a platform where syndic has none, this delta's operations and read tools are unavailable. On a platform where a credential helper can only work through a service that would let a process escape containment, that helper does not work; on macOS this may include the Keychain helper, and that has to be found out by the contract tests. Accepted. The operator's repositories all use SSH, so no credential helper is relied on; what the contract tests find for the Keychain helper is still to be recorded.
- O9. A `git` newer than the newest version the implementation was checked against turns the git features off until syndic is updated, unless `allow_unverified_git = true`. This is the cost of Codex's point that a later git can add a way to run a program. Accepted.
- O10. A push needs a successful fetch first, with no exception, and a remote whose fetch and push URLs differ is not supported. So `/push` cannot be used while the remote is unreachable for reading. Accepted.
- O11. After a crash at the one point where the engine cannot tell whether its commit was published, it makes no further commit for that change set until the operator runs `/commit --abandon`. And a lock file left on the index by a crash is reported, not removed. Accepted.

## 16. Record of review

**Revision 1** was reviewed on December 1, 2026. Codex: **BLOCK**, seventeen required changes (C1 to C17), having verified the bytes and inspected `d5fa6cfeb4ac20e2fc46edf3d90b5aaf8e753e1b`. Codex objected to none of the settled points. Muse did not review: its service refused the request for quota. The verdict is filed verbatim in the private review record.

| | Required change | Where it is met |
|---|---|---|
| C1 | Reads must run no configured program and fetch nothing; name the programs writes may run; a separate exception to v2 section 8 | Section 8, "Reads are inert" and "Programs the operator's configuration names"; the start self-test; G10 |
| C2 | Applied content and a proposed branch name must not change configuration, commands or destinations | Section 8, "Configuration the engine refuses" and "What a change set can and cannot influence"; section 5, `converted`; no filter runs |
| C3 | Revisions resolve to one commit id used throughout; replacement objects off; literal paths; protected patterns on every historical path | Section 3, "Revisions", "Paths", "Protected paths" |
| C4 | Work-tree diff enumeration from the record; the staging overlay | Section 3, `git_diff` without `to`: the caller's view, the union of paths, the overlay included |
| C5 | Git results in the canary set | Section 3, "The canary set"; G7 |
| C6 | Unchanged-revision detection must see proposals | Section 4, "Unchanged revision"; G3 |
| C7 | Commit built from retained bytes; index isolation and compare-and-swap; partly staged paths; paths equal to the parent | Section 5, "How the commit is made", `path_staged`, `unchanged` |
| C8 | Recovery by exact commit id | Section 9, `commit_intended`, "The engine's commits", "Recovery" |
| C9 | Unborn repositories, full ref names, remote name collision, preflight before branch creation | Section 5, the checks; a new branch is created at its commit |
| C10 | Push confirmation bound to the whole operation | Section 6, "The plan", `plan_changed`, "The commits a push would send" |
| C11 | Effective endpoints; engine-owned fetch refspec; no added push effects | Section 6, "The plan", "Fetch", "Push" |
| C12 | Provider contract carries host and repository; no implicit push, fork or prompt | Section 7, the contract, `forge_mismatch` |
| C13 | Possibly completed external operations are uncertain | Sections 6 and 7, "Outcome"; `/pr --retry` |
| C14 | Integration with MCP effects at apply and with stop and reload | Section 10; G5, G11 |
| C15 | Exact proposal and history encoding; message bytes preserved | Section 4, "In the candidate"; section 5, step 4; section 9, "History" |
| C16 | The address rule stated without contradiction; binary discovery and request gating | Section 3, "Addresses"; section 2, "Which requests exist" and "Binaries"; O4 |
| C17 | Adversarial acceptance cases; evidence for the real forge program | Section 13 throughout; O3 |

Codex's audit of this table in round 2: C3, C5, C6 and C16 addressed; C12 addressed in the contract, with the confirmation and retry flow still open; the rest addressed in part. The sections named above are those of revision 2; revision 3 changed several of them again, as the next table shows.

Optional notes taken: the residual of pattern-based protection is expanded (section 3); dropped proposals are reported (section 4); the claim about recorded output is narrowed (section 8); the fetch before confirmation is described as contacting the fetch URL, which is shown (section 6).

**Revision 2** was reviewed on December 1, 2026. Codex: **BLOCK**, twelve required changes (D1 to D12), having verified the bytes and inspected the same commit. Codex objected to none of the settled points and said it would ratify each of O1 to O5. Muse did not review, for the same reason as before.

| | Required change | Where it is met |
|---|---|---|
| D1 | Complete enumeration through observations; no size-and-time shortcut; bounds on the walk | Section 3, the work-tree diff and "Bounds"; `git_status`; section 2, `max_view_bytes`, `max_view_entries` |
| D2 | One recoverable protocol for ref publication, `HEAD` and the index | Section 5, steps 5 to 8; section 9, "Recovery" |
| D3 | Regular-file entries only; `ident`; a classification that runs nothing | Section 5, `not_regular` and "Deciding `converted`" |
| D4 | Configuration frozen by construction; the remaining dependency risk stated; G10 names signing | Section 8, "The environment", "The captured configuration", "Configuration the engine refuses", "The residual the operator accepts"; G10; O5, O6 |
| D5 | The full list of programs turned off; what the self-test shows; what a fetch writes | Section 8, "Programs the operator's configuration names" and "The start self-test"; section 2, "Versions"; section 6, "Fetch" |
| D6 | Pushes bound to authoritative remote state, expected absence included | Section 6, "Evidence", "The plan", "Push", "Outcome"; the `fetch` setting removed (O7) |
| D7 | Pull request confirmation and retry bound to the whole operation | Section 7, "The prepared pull request" and "`/pr --retry`" |
| D8 | Termination of every descendant; a fetch start record; the exclusivity matrix | Section 8, "Containment and time"; G12; section 9, `fetch_started`; section 10, "Operations" and "Exclusivity" |
| D9 | Chain transitions: manual push, unfinished index step, manual commit with stopped effects | Section 10, "The steps", "After the operator's own commands"; section 5, "When"; G5 |
| D10 | One byte contract for the message | Section 4, the rule for `message`; section 5, step 4 |
| D11 | Acceptance for the remaining failures | Section 13 throughout |
| D12 | Corrected claims about v7 and v8; an honest table | Section 0; section 12; the note above this table |

Optional notes taken: the evidence for the real forge program gates the provider by version (section 2, "Versions"; O3).

Codex's audit of this table in round 3: D9 and D10 addressed; D3, D6 and D7 addressed in their main rule with a remainder; D1, D2, D4, D5, D8, D11 and D12 addressed in part. The section names above are those of revision 4.

**Revision 3** was reviewed on December 1, 2026. Codex: **BLOCK**, ten required changes (E1 to E10), same commit. Codex objected to none of the settled points, said it would ratify O7 and O8, and would not ratify O6 as worded. Muse did not review.

| | Required change | Where it is addressed |
|---|---|---|
| E1 | New-branch source tip; `/branch` and the index lock; `HEAD` moved after the transaction; index entries above and below a committed path | Section 5, steps 6 to 9, "What the lock and the transaction do and do not exclude", `path_staged`, `/branch` |
| E2 | Recovery separates established publication, possible publication and index completion | Section 9, "Two facts", "Recovery", "Finishing a pending index"; `commit_publishing`; `/commit --abandon` |
| E3 | No automatic removal of a lock without proven ownership | Section 9, "An index lock left behind": the engine never removes one |
| E4 | Ignored paths must not become deletions; bounds on the real work | Section 3, "The paths compared", "Required paths", "Discovery", "Bounds" |
| E5 | Captured and checked, not frozen; hooks registered through configuration; per-key treatment; the window; reads and recovery; attribute inputs; a wider residual | Section 8, "The captured configuration"; "The residual the operator accepts"; section 2, "Versions"; O6, O9 |
| E6 | A supported containment configuration under the new grants, and bounded cleanup failure | Section 8, "Containment and time"; G12; section 2, "Containment"; O8 |
| E7 | Every push has an expected commit or expected absence; one fetch, at preparation | Section 6, "One fetch, when the plan is prepared", `no_evidence`, `split_endpoints`; O10 |
| E8 | The prepared pull request keeps the operator's text | Section 7, "The prepared pull request", `plan_expired` |
| E9 | The exclusivity guarantee scoped to what is controlled | Section 10, the table and the paragraph after it; section 8, the residual |
| E10 | Tests for the above; an honest table | Section 13; the audit notes in this section |

This table says where each change is addressed. Whether it is met in full is for the reviewers to say.

Codex's audit of this table in round 4: E1, E2, E3, E7, E8 and E9 addressed; E4, E5, E6 and E10 addressed except for the four changes below. Codex found no remaining blocker in the publication and index protocol.

**Revision 4** was reviewed on December 1, 2026. Codex: **BLOCK**, four required changes (F1 to F4), same commit. Codex objected to none of the settled points, would ratify O8 to O11, and would ratify O6 once F4 is made. Muse did not review.

| | Required change | Where it is addressed |
|---|---|---|
| F1 | The unverified-containment gate must cover everything the granted filesystem reaches | Section 8, "Containment and time": the gate is engine-wide, under the admission lock, and survives a restart |
| F2 | The capability minimum is not overridable; the setting lifts only the upper bound | Section 2, "Versions" |
| F3 | Bounds on ignore-rule input and on the required-path set | Section 3, "Bounds"; "Discovery" for ignore files above the workspace |
| F4 | O6's false alternative removed; the consequence of the configuration window stated | Section 8, "The residual the operator accepts"; section 15, O6 |

Optional notes taken: the wording of `/commit --abandon`'s confirmation and of the lock report (section 9); ignore files above a workspace below the repository's root (section 3).

**Revision 5** was reviewed on December 1, 2026. Codex: **APPROVE**, no required change. Muse did not review. On December 2, 2026 the operator accepted O1 to O11, with the notes section 15 records. Revision 6 differs from revision 5 in the header, in section 15 from "Answered by the operator" on, and in this paragraph, and in nothing else.
