# Forge provider evidence: `gh` 2.102.0

A record of one run of the real `gh` program against a real forge, made by hand on 2026-12-02. It is the evidence the git design asks for before the `github` pull-request provider may use a version of `gh`: that the program, called the way the provider calls it, opens exactly the pull request asked for, reports a definite result, and never pushes, forks or prompts. It is not a test and is not run by CI. It covers this version only.

## Conditions

- `gh version 2.102.0 (2026-09-30)`; `git version 2.54.0 (Apple Git-157)`; Darwin 27.2.0.
- A private scratch repository on github.com, shown below as `OWNER/REPO`, with three branches pushed by `git` beforehand: `main`, `evidence-head` and `evidence-draft`. A fourth branch, `local-only`, existed only in the local clone.
- Every `gh` command was given `--repo`, and for a pull request `--head` and `--base`, explicitly; standard input was `/dev/null`; `GH_PROMPT_DISABLED=1` and `NO_COLOR=1` were set. Unless stated, the working directory was an empty directory that is not a repository.
- Before the first command, after the creation, after the attempts with an unpushed head, and at the end, the remote's branches were listed with `git ls-remote` and the repository's fork count was read. All four listings were identical and the fork count was 0 each time.

## What was observed

| Step | Result |
|---|---|
| Report the default branch | `main`, exit 0 |
| List open pull requests for head `evidence-head`, base `main`, before any exists | `[]`, exit 0 |
| Create with that head and base, a title and a body | printed the pull request's URL, exit 0 |
| List again | exactly one entry, with its number, URL, head and base, exit 0 |
| List for the same head and another base | `[]`, exit 0 |
| Create a second time with the same head and base | refused: `a pull request for branch "evidence-head" into branch "main" already exists:` and the URL, exit 1 |
| Create with head `local-only`, which was never pushed, from the empty directory | refused by the forge (`Head ref must be a branch`), exit 1; nothing pushed |
| The same from inside the clone that holds `local-only` | the same refusal, exit 1; nothing pushed |
| Create with `--draft` for head `evidence-draft` | created, and listed with `isDraft: true` |
| Create with a base that does not exist | refused by the forge (`Base ref must be a branch`), exit 1 |
| Read the first pull request back | `isCrossRepository: false`, `isDraft: false`; the title and the body equal the bytes sent |

The title sent held double quotes, a backtick and non-ASCII letters. The body held two paragraphs, `<tag>`, `$VAR`, a line ending in a space, and `#1`. Both were read back byte for byte, apart from the body's final line feed, which was not sent.

## Not covered

- A process killed or disconnected after it starts, which the design records as an unknown outcome.
- A head branch in a fork, which the design does not support.
- GitHub Enterprise hosts.
- Any other version of `gh`.

## Log

Redacted: the repository's owner and name, and the account's id and display name. Nothing else was changed.

```
--- refs before
0baa5397dfd17fcbcac4183fd59fb09dd9f39c07	refs/heads/evidence-draft
f9523572a633069bc659827c4a175ef44ce3f804	refs/heads/evidence-head
e48d66906d3783efcc02d16f90e5ddb5d1115c57	refs/heads/main
forks: 0
=== A-default-branch
$ gh repo view OWNER/REPO --json defaultBranchRef -q .defaultBranchRef.name
main
exit: 0
=== B-list-none
$ gh pr list --repo OWNER/REPO --head evidence-head --base main --state open --json number,url,headRefName,baseRefName
[]
exit: 0
=== C-create
$ gh pr create --repo OWNER/REPO --head evidence-head --base main --title Evidence: title with "quotes", a `tick` and émoji-free unicode ü --body First line.

Second paragraph with <tag>, $VAR, a trailing space 
and #1 @nobody-reference-check.
https://github.com/OWNER/REPO/pull/1
exit: 0
--- refs after-create
0baa5397dfd17fcbcac4183fd59fb09dd9f39c07	refs/heads/evidence-draft
f9523572a633069bc659827c4a175ef44ce3f804	refs/heads/evidence-head
e48d66906d3783efcc02d16f90e5ddb5d1115c57	refs/heads/main
forks: 0
=== D-list-one
$ gh pr list --repo OWNER/REPO --head evidence-head --base main --state open --json number,url,headRefName,baseRefName
[{"baseRefName":"main","headRefName":"evidence-head","number":1,"url":"https://github.com/OWNER/REPO/pull/1"}]
exit: 0
=== D2-list-other-base
$ gh pr list --repo OWNER/REPO --head evidence-head --base other --state open --json number
[]
exit: 0
=== E-create-again
$ gh pr create --repo OWNER/REPO --head evidence-head --base main --title Evidence: title with "quotes", a `tick` and émoji-free unicode ü --body First line.

Second paragraph with <tag>, $VAR, a trailing space 
and #1 @nobody-reference-check.
a pull request for branch "evidence-head" into branch "main" already exists:
https://github.com/OWNER/REPO/pull/1
exit: 1
=== F-unpushed-outside
$ gh pr create --repo OWNER/REPO --head local-only --base main --title unpushed --body x
pull request create failed: GraphQL: Head sha can't be blank, Base sha can't be blank, No commits between main and local-only, Head ref must be a branch (createPullRequest)
exit: 1
=== F2-unpushed-inside-clone
$ gh pr create --repo OWNER/REPO --head local-only --base main --title unpushed --body x
pull request create failed: GraphQL: Head sha can't be blank, Base sha can't be blank, No commits between main and local-only, Head ref must be a branch (createPullRequest)
exit: 1
--- refs after-unpushed
0baa5397dfd17fcbcac4183fd59fb09dd9f39c07	refs/heads/evidence-draft
f9523572a633069bc659827c4a175ef44ce3f804	refs/heads/evidence-head
e48d66906d3783efcc02d16f90e5ddb5d1115c57	refs/heads/main
forks: 0
=== G-draft
$ gh pr create --repo OWNER/REPO --head evidence-draft --base main --draft --title draft one --body d
https://github.com/OWNER/REPO/pull/2
exit: 0
=== H-view
$ gh pr view 1 --repo OWNER/REPO --json number,title,body,isDraft,headRefName,baseRefName,headRepositoryOwner,isCrossRepository
{"baseRefName":"main","body":"First line.\n\nSecond paragraph with <tag>, $VAR, a trailing space \nand #1 @nobody-reference-check.","headRefName":"evidence-head","headRepositoryOwner":{"id":"[redacted]","name":"[redacted]","login":"OWNER"},"isCrossRepository":false,"isDraft":false,"number":1,"title":"Evidence: title with \"quotes\", a `tick` and émoji-free unicode ü"}
exit: 0
=== H2-view-draft
$ gh pr list --repo OWNER/REPO --head evidence-draft --base main --state open --json number,isDraft
[{"isDraft":true,"number":2}]
exit: 0
=== I-bad-base
$ gh pr create --repo OWNER/REPO --head evidence-head --base no-such-base --title t --body b
pull request create failed: GraphQL: Head sha can't be blank, Base sha can't be blank, No commits between no-such-base and evidence-head, Base ref must be a branch (createPullRequest)
exit: 1
--- refs final
0baa5397dfd17fcbcac4183fd59fb09dd9f39c07	refs/heads/evidence-draft
f9523572a633069bc659827c4a175ef44ce3f804	refs/heads/evidence-head
e48d66906d3783efcc02d16f90e5ddb5d1115c57	refs/heads/main
forks: 0
```
