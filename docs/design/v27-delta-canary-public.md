# v27 delta: the canary and what is already public

Revision 14, DRAFT, dated December 16, 2026. Author: Fable. Not approved, not hash-bound. Revision 1 (21,227 bytes, SHA-256 `4d602ec27dc990d98288292f3a7bde2c17e9e30ab57d1a655511ce36e8fcf777`) was blocked by Codex with one required change; syndic did not review it. Revision 2 (25,127 bytes, SHA-256 `4df5728a626478e44b96fa83f1b5911521dcefe3fb5306c8b5b94b4b45f1ea45`) was blocked by Codex with two; syndic's review of it was withdrawn when Codex's verdict came. Revision 3 (31,411 bytes, SHA-256 `e257125abd60e2b373c65b896a22f853193b1f8e39e8926f76c45c650dd6a65d`) was approved by Codex with two optional notes, both taken in revision 4 before syndic read it. Revision 4 (32,347 bytes, SHA-256 `dcf6f617ead8ac7fe786fcb12815b811b234bb58dc9df9376f00e4eab218a546`) was approved by Codex and blocked by syndic, in its first reading, with five required changes. Revision 5 (37,448 bytes, SHA-256 `432ceb1fd20a4831e0e381ce400be4896f55260ce1619e0a9dcefd8e4fa3bdb6`) was blocked by Codex with three, revision 6 (41,148 bytes, SHA-256 `0a0c36a6281a9c3bf47ab1c1f80309ff5fea1c99f44f8da5d430a4302e619261`) with two, revision 7 (43,836 bytes, SHA-256 `e715ff730330c0974a4b6b98543a4bce673c02eae08ad5b966b53645ea15a356`) with two, revision 8 (46,048 bytes, SHA-256 `df4eac01dc83223c63559fca4630a724de7e1dc5cd8e6965d005078e38467214`) with one, revision 9 (47,562 bytes, SHA-256 `7789c774a9ab99d2b97a3ca10d380e669d811c7a0116eea2e9363fa079506b1f`) with two, and revision 10 (49,022 bytes, SHA-256 `352c57311342dfd26dbf71cd2a19a5be7977e8e6b94a439be3bb659ed87e9f77`) with one; syndic's reviews of the six were withdrawn when Codex's verdicts came. Revision 11 (51,054 bytes, SHA-256 `bed0fd67303decdc386c9b0465647baaac941d56dcfeaf2069f60f46bebc98f5`) was approved by Codex with optional notes, two of them taken in revision 12 before syndic read it. Revision 12 (51,966 bytes, SHA-256 `995004102bf00827387e3399e5c1ac526a13cc254a614e22decb40c60c27213e`) was approved by Codex and blocked by syndic with two required changes. Revision 13 (55,444 bytes, SHA-256 `8dccff30dc6c8e9d6339974bdee7aa68b2133215089e8c10138e76345d6c14a3`) was blocked by Codex with one; syndic's review of it was withdrawn when the verdict came. Section 12 has each. It amends pre-send check 1 of the v5 delta, section 6, and the part of that check's corpus that comes from the history document. It relies on the v5 delta (web egress, the pre-send checks, the referee, the history document), the v6 delta (attachments), the v7 delta (command output), the v9 delta (the canary set for MCP arguments and the set stored with an effect set), v14 (git results), v15 (instructions), v23 (the retry context) and v24 (a conversation's line).

## 0. Why

v5's canary refuses a `web_fetch` URL or a `web_search` query that carries 16 bytes the turn's participants have been given from a file. It was written to stop one thing: a page telling a model to put file content into the address of its next fetch. It stops a second thing that nobody wanted stopped. A model that has read a file cannot look up anything the file names.

Three cases, all from the operator's own use.

- December 3, 2026. A turn read a file and then tried to fetch a page about a library the file named. Refused: `canary`.
- The same day. Six fetches to package registries were refused as the first tool calls of a turn that had read no file. The corpus is also seeded at submit with the answers of the conversation's earlier file-tainted turns, and those answers named the registries' hosts.
- December 16, 2026. One turn of a research conversation made 53 web calls. 43 were refused: 36 by the canary, 5 by the per-host count and 2 by the referee. The turn had made one `read_file` and one `list_dir`.

The third case is the ordinary shape of the fault. A conversation about some piece of software reads a file about it, answers, and is asked a follow-up. Every name the file holds, and every name the earlier answers hold, is now unusable in a search: a product name of 16 bytes, a documentation host, a path. The longer the conversation runs, the less of its own subject it can search for.

The canary cannot tell a secret from a name. Both are 16 bytes that occur in a file. This delta gives it one more fact to go on: whether the bytes have already been seen outside the workspace, by a route the engine itself observed. Bytes a public page returned, bytes the engine already sent, and bytes the user typed are not a file's secret. And it stops treating the whole of an earlier answer as file content, keeping the parts that are.

## 1. Clauses changed

- C1. v5 section 6, pre-send check 1, "it contains any run of at least 16 bytes that occurs in that set": a 16-byte run that also occurs in the turn's *public set* (section 3) does not count (section 4).
- C2. v5 section 6, pre-send check 1, the corpus: "the `answer` and `change` fields of the history document". For the `answer` of a turn that became terminal under this delta, read "the kept runs of the answer and its found bytes" (section 5). The `change` fields are as v5 has them. v9's `effect` fields are as v9 has them.
- C3. v5 section 6, pre-send check 6: a query is checked "exactly as a URL is", and so by the check as C1 amends it.
- C4. v5 section 6, "Every refusal is journaled with the rule that fired": stands. A call that passed check 1 only because of C1 is journaled as such (section 6).
- C5. v9 section 8, "The canary set, for MCP arguments": the set is v5's as C2 amends it. C1 does not apply to v9's check: an MCP argument is not compared with the public set (section 4).

Nothing else of v5's egress rules changes: the scheme and address rules, the shape check, the counts, redirects, the allowlist, `tools.allow_web_with_read`, file taint, and the referee, which is asked about every call that passes the checks, as today.

## 2. Terms

- *The corpus* is v5's set for the turn: every file-derived byte sequence any participant has been exposed to, by the routes v5, v6, v7, v9, v14 and v23 name. It is kept, as today, as the set of its 16-byte windows.
- *A window* is 16 consecutive bytes.
- *A view* of a URL or a query is one of the byte strings the check examines today, whichever they are. Among them: the whole string, raw and percent-decoded and with the query form-decoded, and each hostname label, path segment and query value, raw and under v5's bounded decoding. This delta adds no view and removes none.

## 3. The public set

A turn has a *public set*, a set of windows, built for the turn as the corpus is and discarded with it. It holds the windows of three kinds of bytes, and of nothing else. Items 1 and 3 are public for every web call of the turn. Item 2 is public only for a call to the recipient that already has the bytes.

1. **What the user wrote.** The `input` field of every turn of the history document the submit includes, and the input of this submit. v5 already keeps these out of the corpus, as "the user's own words". They are added at submit. An attachment is not input and is not added; v6 puts it in the corpus.
2. **What the engine already sent, for the host it was sent to.** For every `web_fetch` call that the journal records with the status `executed`, by any role, in any turn of the conversation's line (v24), whether or not the history document includes the turn: what the request carried to its recipient, and nothing of the model's URL that it did not carry. That is one byte string, the URL of the request as it was sent: the scheme, `://`, the value of the `Host` header the engine wrote, and the request target the engine wrote on the request line, the path and the query, in that order with nothing between. It is one sequence, so a window that runs from the host into the path is public as the rest is. The fragment, a zone of an address literal, and any spelling of the model's that the engine changed or dropped before sending are not in it. It is the first request of the call and no other: a call that followed a redirect adds its first request alone, and the targets it was redirected to add nothing, in this turn or a later one. The engine derives the string from the call's recorded URL as it derives the request, so it is the same after the engine is started again. It is public for a later `web_fetch` whose URL has the same *recipient*, and for no other call. A URL's recipient is its scheme, its hostname, in lower case and punycode with a trailing dot removed, and its port: the port the URL names, or 80 for `http` and 443 for `https` where it names none. So `https://example.test/` and `https://example.test:443/` have one recipient, and `https://example.test:8443/`, `http://example.test/` and `http://example.test:443/` each have another. The scheme is part of it because bytes sent under TLS have not been shown to whoever can read the same host's traffic in the clear. This is not the allowlist's comparison, which ignores the port, and it changes nothing in the allowlist, the redirect rule or the counts. A redirect target is examined under its own recipient. For every `web_search` call so recorded: the query as the model gave it, with the search provider's host of the run that sent it, which that run's manifest records. It is public for a later `web_search` of a run whose provider host is the same, compared in the same way, and for no fetch and no search of a run with another provider host. Both are added at submit for earlier turns, and for a call of this turn when its result is recorded as `executed`. A call that was refused, that failed, or that was abandoned adds nothing. So what one host was sent is never public for a request to another: the first host has the bytes, and the second does not.
3. **What a search or a fetched page returned, in this turn.** The result of every `web_search` call of this turn that is recorded as `executed`, by any role, and, unless the roster sets `tools.web.fetched_pages_public = false`, the result of every such `web_fetch` call: the result's bytes as they are recorded for the model, after any cut the result limit made. One thing is left out of every result: what the call itself sent. A window of a result is not added where it occurs in a view the check takes of a URL of that call, the model's or a redirect target the engine requested, or of that call's query. A host that repeats a request back has shown those bytes to no one but itself, and they stay with that recipient under item 2. The exclusion is of the call's own request and reaches no further. A host that returns, in answer to one request, bytes it was sent in an earlier one puts them in the public set for every recipient, and so item 2's binding to a recipient does not bound what item 3 may later add. Section 7 states that case and why it is left open. The rest of the result is added when the result is recorded, before any later pre-send check of any role, a later call in the same tool step included, and without waiting for the result to reach a model. That is v7's timing for command output entering the corpus.

Not in the public set, whatever they hold:

- The result of an MCP call, of any server, remote or local. A server may answer with a login, and what it returns is not known to be public.
- A command's output, even of a command that fetched a page. A command's traffic goes through v7's proxy, which may carry credentials the command holds.
- A git result, an instruction file, an attachment, and any answer or candidate a model wrote.
- The results of web calls of earlier turns. Only their URLs and queries come forward, by item 2. Section 10, O1, has why.

**What item 3 rests on, and where it fails.** A `web_search` result comes from the provider's index of the public web. A `web_fetch` goes to a public address with no cookie, no credential and no body (v5), and for nearly every URL what it returns could be had by anyone who sent the same request. That premise fails in three ways, and the engine can detect none of them.

- *A host that answers by where the request comes from.* A server on a public address can serve one network and refuse everyone else: an organisation's own service. A fetch from the operator's machine then returns content that is not public.
- *A URL that is itself the grant.* A presigned or unlisted link carries its authority in its path or query, with no cookie and no header. The user may paste one. What it returns is not public either.
- *A search response that is not all index.* The engine sends the provider the operator's credential and records the whole of a successful response. Nothing in the provider's interface promises that every byte of it comes from the public index; a provider could return a value of the operator's account.

In each case item 3 puts the returned bytes in the public set all the same. Section 7 states what follows. For the first two the key is the operator's remedy: with `tools.web.fetched_pages_public = false` no fetched page enters the public set, and items 1 and 2 and search results still do. The key does not reach the third. The key is a boolean of the `[tools.web]` table, `true` when absent, read at roster load and recorded in the run manifest when it is `false`. No other tool's result is in the set under either value.

## 4. The check

v5's pre-send check 1 is applied as today, to every view of the URL or the query, with one change. Where it asks whether a view contains a window that occurs in the corpus, a window that also occurs in the public set is passed over. For this the public set of a call is items 1 and 3 of section 3 and that part of item 2 which is public for the call: for a fetch, what was sent to the recipient of the URL under examination; for a search, the earlier queries sent to the present run's provider host. The call is refused by the canary when some view contains a window that is in the corpus and not in that set, and otherwise it passes the canary and goes on to the shape check, the counts, the allowlist and the referee.

The test is by window, not by run. One window that is in the corpus and not in the public set refuses the call, whatever the windows around it are. So a view that holds a public name followed by bytes that only a file holds is refused on the windows that reach into those bytes. Each window is judged by itself, and the windows of one view may be public by different items.

The public set is compared with the view's bytes as the corpus is. Its sources are not decoded: a window is public when it occurs, byte for byte, in what the user wrote, in what was sent, or in what a page returned.

**MCP arguments.** v9's check of the arguments of a call to a server without `file_egress` uses the corpus and not the public set. An argument goes to one named server, not to a search provider or a page of the model's choosing, and v9's setting for a server that may be sent file content is `file_egress`. The canary set stored with an effect set is the corpus, as v9 has it, and an apply checks against that.

**The refusal's text.** It does not change. A call the canary refuses gives the model the tool error it gives today, with today's words, fitted to its slot as v18 fits every tool error, and the refusal is journaled with its rule as today. Earlier revisions of this delta lengthened the text to tell the model what is not refused; the longer text did not fit the smallest result a roster may set, and v18 would have replaced it with `too_large` and lost the rule from what the participant is told. What a model may do after a refusal belongs in the tool's description, which is a matter for the task that builds this and changes no rule.

## 5. An earlier answer

v5 puts the `answer` field of the history document in the corpus. The engine adds the answer of each included turn that is file-tainted, since only such a turn's answer can carry workspace bytes. The whole answer is added: every sentence the model wrote, about the files or not. That is the route of the second and third cases of section 0.

**Kept runs.** When a file-tainted turn becomes terminal with an answer that the history document will carry, the engine computes the answer's *kept runs* against the corpus as it stands at that moment, and stores them with the turn. The rules below are meant to keep every part of the answer that holds file bytes in a form v5's check undoes: as they stand, percent-encoded, form-encoded, in another letter case, or in base64, base64url or hex, one of those nested once in another included. An answer is not a URL, so rules 2 and 3 decode without a URL's framing, and rule 4 applies the check's own framing to a token that is one. The rules are broad on purpose, and they are still a list: section 7 says what follows where a form escapes them.

Three terms first.

- A *token* is a maximal run of bytes of the answer other than space, tab, carriage return and line feed.
- For each of the three encodings, an *encoded run* of a byte string is a maximal run of bytes each of which is in that encoding's alphabet or is one of those four whitespace bytes, beginning and ending with a byte of the alphabet. The alphabets are without padding: base64 is `A` to `Z`, `a` to `z`, `0` to `9`, `+` and `/`; base64url is the same with `-` and `_` in place of `+` and `/`; hex is `0` to `9`, `a` to `f` and `A` to `F`. So `=`, `&`, `?`, `:` and `.` end a run of every encoding, and a key and its value in a query are not one run.
- The *decodings* of an encoded run are taken from its bytes with the whitespace removed. For base64 and base64url there are four, one for each offset 0, 1, 2 and 3: the bytes from that offset on, decoded in groups of four, with a last group of three bytes decoded to two and a last group of two decoded to one, as unpadded base64 is, and a last group of one byte dropped. For hex there are two, for offsets 0 and 1, in groups of two, a last single byte dropped. A decoding of fewer than 16 bytes is dropped. The offsets make a run decode whatever stands before the encoded bytes within it. The *decodings to two levels* of a byte string are the decodings of its encoded runs, of all three encodings, and the decodings of the encoded runs of each of those; a third level is not taken.

A byte of the answer is kept when any of these holds:

1. It lies in a window of the answer that occurs in the corpus.
2. It lies in an encoded run of the answer, of any of the three encodings, of which some decoding to two levels contains a window that occurs in the corpus.
3. It lies in a token of which one of four forms contains a window that occurs in the corpus, or has a decoding to two levels that does. The forms are the token percent-decoded; the token with each `+` read as a space and then percent-decoded; the token with each `+` after its first `?` read as a space, and no other, and then percent-decoded; and the token in lower case.
4. It lies in a token that pre-send check 1, as the engine applies it to a URL, would refuse against the corpus if the token were the URL of a `web_fetch`. Where the token does not parse as a URL, the check's views of the whole string are taken and its views of the parts are not.

The kept runs are the maximal runs of kept bytes, each stored as an offset and a length in the answer's bytes, in ascending order. The public set plays no part in computing them.

**Found bytes.** Rules 2, 3 and 4 keep a part of the answer because some other byte string, got from it, holds corpus windows: a decoding of a run, a form of a token or a decoding of that form, or a view the check takes of the token. For each such string the engine also stores its *found bytes*: each maximal run of the string's bytes that is covered by windows occurring in the corpus. These are the file's bytes as the corpus held them, which the answer carried in another form. They are stored with the kept runs, as a set: each distinct byte string once, in bytewise order.

**In a later turn.** At the submit of a later turn whose history document includes that turn, the engine adds to the corpus the bytes of each kept run, each run as one sequence, and each of the found bytes, each as one sequence, in place of the whole answer. The found bytes are why a change of form between answers loses nothing: where one answer carries file bytes in base64 and the next turn's answer carries the same bytes as they stand, the second turn's corpus holds those bytes, rule 1 keeps them in its answer, and a third turn refuses them. A run can hold a window that the earlier corpus did not, where two kept windows overlap or stand end to end: an answer that quotes in order two ranges of a file, each of 16 bytes or more and each kept, has one run across both, and the later corpus then holds the windows across their boundary though the earlier one did not. That errs toward refusing. Rules 2, 3 and 4 keep the encoded form itself in the corpus, so a URL that carries 16 bytes of that form is refused as it is today, wherever in the URL it stands.

**Where this does not apply.** A turn that became terminal before this delta has no stored runs, and its whole answer is added, as today. So is the answer of a turn whose runs cannot be read, and of a turn that became terminal when the engine did not hold its corpus: an incomplete turn overridden after the engine was started again is one. Such a turn gets no row. The `change` fields and v9's `effect` fields of every turn are added as today. v23's retry context is added whole, as v23 has it. A turn that is not file-tainted adds no answer, as today.

**In the journal.** A table `answer_canary{turn_id, runs, found, recorded_at}`, one row for a turn, written in the transaction that makes the turn terminal, never updated or deleted. `runs` is a JSON array of `[offset, length]` pairs, and `[]` for an answer with no kept byte. `found` is a JSON array of the found bytes, each as a base64 string, and `[]` where there are none. The table is added by an additive migration. A turn of a fork's line has its own row, and a child that inherits the turn reads it.

**What is no longer kept: the rule.** Today every byte of an earlier file-tainted answer is corpus in a later turn. From this delta the bytes of such an answer are corpus in a later turn only where a rule above keeps them, and a rule keeps them only where the answer, or a decoding or form of it that the rules take, holds 16 bytes that the corpus of the turn that wrote the answer held as a window. Everything else in the answer is not kept, and a later turn may send it. That is the whole of the change and it is meant as a rule, not as a list: no byte of an answer is protected in a later turn on any ground other than such a match. The cases below are the ones known. They are examples, and a case not listed that follows from the rule is given up as they are.

- *The model's own words.* A sentence the model wrote is not kept, whatever it is about, except where it stands inside a kept run or token: an encoded run can reach across whitespace, and a token is kept whole when a part of it matches.
- *File bytes the corpus holds no window of.* The corpus holds the windows of each thing a participant was given, one sequence at a time, and no window that runs from one sequence into the next. So 16 bytes of a file are not in it where they reached the turn in two pieces: a file read in two ranges whose boundary the bytes cross; or two earlier answers, each kept, of which one holds the first part and the other the rest, each seeded as its own sequence. An answer that joins the pieces holds 16 bytes of the file across the join, and those bytes are kept only where a rule keeps them on other grounds: where each piece is itself kept, as when each holds a window of its own, the run reaches across the join and they are kept; where a piece is shorter than a window and nothing else keeps it, they are not. This is so however the file was first read, whole or in ranges.
- *A form the rules do not undo.* File content reversed, re-spelled, translated, encoded three levels deep, or in an encoding other than the three.
- *A framing only a later URL gives.* The rules are a list of forms. A URL of a later turn can frame bytes it takes from the answer in a way the answer did not, and where bytes that no rule kept decode to file bytes only under that framing, the check does not refuse the URL.

v5's check does not refuse most of these in the turn that wrote the answer either. In all of them today's check refuses a later URL that copies 16 bytes from the answer as they stand there, because the whole answer is corpus; from this delta it does not. Section 7 states the cost.

## 6. What is recorded and shown

- **Journal.** The record of a web call's result gains `canary_public`. It is set when check 1 passed some URL or query of the call, the URL the model gave, a redirect target the engine examined, or the query of a search, and a view of it held a window that is in the corpus and in the public set of the call. It is a fact of the call and not of one hop: once set it stays set, whatever a later check, the referee, or the check of a later hop then decided, a later hop's refusal by the canary included. A call refused by the canary is journaled as today, with the rule and the full URL.
- **Replies.** Where a reply carries a web call, the call gains `canary_public: true`, omitted otherwise.
- **The TUI.** The line of such a call carries `canary: public`, drawn as a notice.
- **The roster reference.** The section on web with file content states this delta's rule with the limits of section 7, beside v5's words. The line `web + file content: allowed, pre-send checks + referee` stands.
- **Discovery.** One feature name, `canary_public`, for the member.
- **The one key.** `tools.web.fetched_pages_public` (section 3). The roster reference documents it with the cases of section 7 that it closes and the one it does not. The participants reply says, for a preset where web with file content is in effect, `fetched pages count as public` or `fetched pages do not count as public`.

`tools.allow_web_with_read = false` remains the setting that prevents the combination, and it is unchanged.

## 7. What this costs

v5 says of its two layers: "Both are heuristics that reduce exposure. Neither is prevention." That stays true, and this delta makes the first layer refuse less. What it gives up, plainly:

- **Names a file shares with the web.** A turn can now search for, and fetch a page about, a name that occurs in a file, once a search result or a page of the turn has returned it, or the user has written it, or, for a request to the same host, the engine has sent it there before. A search for a name tells the search provider that someone is interested in it. Where a file's list of the software it uses is itself confidential, that is a loss. It is the loss the operator asked for: a model that may research what a file mentions.
- **A fetched page that is not public.** Section 3 names two ways a fetch returns content that is not public: a host on a public address that serves the operator's network and no one else, and a URL that is itself the grant, such as a presigned link the user pasted. Where such a response holds bytes a file of the workspace also holds, the same key in a service's page and in a configuration file for one, those bytes are in the public set once the fetch is recorded, and a later URL that carries them to another host passes the canary. A page can send a model to the first kind of host without knowing the bytes. Today's check refuses that later URL. This is a way for 16 bytes of a file to leave that v5 refuses, and it is open whenever fetched pages count as public. `tools.web.fetched_pages_public = false` closes it, at the cost that a name learned from a fetched page, and held by a file, cannot be searched until a search result returns it.
- **A search response that is not all index.** If the provider returns, in a successful response, bytes that are not from its public index and that a file also holds, those bytes are in the public set and a later call may carry them anywhere. The key does not close this. The author knows of no such field in the provider the engine has; the design does not rule one out, and an operator who adds a provider should know it.
- **A host that repeats a request back, in another form.** Section 3 keeps out of the public set the windows of a result that the call's own URL or query held, in any view the check takes. A host that returns what it was sent in a form no view of the request holds, reversed for one, puts bytes in the public set that only it was given. For those to be 16 bytes of a file, the request must have carried the file's bytes in a form the check did not undo, and v5 does not refuse such a request either; it does refuse a later request that carries the returned bytes as they stand.
- **What was sent stays with its recipient, unless a page returns it.** Under item 2 of section 3, bytes sent to one scheme, host and port are public only for a later request to the same three, so what went under TLS is never public for a request in the clear, and a query only for a later query to the same provider host. An operator who moves the search provider to another host starts with no earlier query public. That binding is of item 2 alone. A host keeps what it was sent, and it can return those bytes in answer to a later request that does not hold them; a search provider can return an earlier query in answer to another. Item 3 then makes them public for every recipient in that turn, and a value sent to one host before any file held it can go to a second host after a file is read. Today's check refuses that. `tools.web.fetched_pages_public = false` closes it for a fetched page and not for a search response. It is left open because the other course, keeping out of item 3 every window the conversation ever sent, would make a name unusable for good once it had been searched for, which is the fault this delta is written to mend.
- **Otherwise, no new way to move a secret.** Apart from those cases, a page that wants a secret out of a file cannot make the secret public, since it would have to return the secret's own bytes, and it has them only where the cases above gave them to it. A page can return a list of guesses and learn which one a model then uses. A model that follows such a page can already answer a question of that kind by its choice between two URLs the canary does not refuse, so the public set adds no channel.
- **What the user typed.** If the user writes into the conversation a string that is also in a file, a secret included, a web call carrying it is no longer refused by the canary. v5 already held that the user's words are not file content.
- **File bytes the corpus holds no window of.** Where an answer holds 16 bytes of a file that the corpus of its turn did not hold as one window, those bytes are kept only where the rules of section 5 keep them on other grounds, and where they do not a later turn may send them. Today the later turn is refused. Section 5 has the known ways: a file read in ranges, with the bytes across a boundary; and bytes put together from two earlier answers that each held a part. Neither needs an encoding or a paraphrase, and the second can happen to a file that was read whole.
- **An earlier answer in the model's own words.** v5 protected the whole of an earlier answer in later turns. From this delta a later turn can quote a sentence the model wrote, to a search provider or in a URL, unless the sentence holds 16 bytes of a file as they stand or in one of the encodings section 5 undoes. The rule of section 5 is that an earlier answer is covered in later turns only where it matches the corpus of its own turn, and by nothing else. An answer that describes a private file in the model's own words is no longer covered by the canary in later turns, and neither is file content the answer holds in a form section 5 does not keep. Some of those forms the check never undid, reversed text for one. Others it may undo in a URL though section 5's rules missed them in the answer; the rules were written to leave none, and a form found later that they miss is a loss from today and a fault to be mended in them.
- **The referee is unchanged, and so is the audit.** Every call that passes is still put to the referee, every call and every refusal is still journaled with its full URL, and a call that passed by this delta's rule is marked.

## 8. Compatibility

- A turn that became terminal before this delta: its whole answer is corpus, as today.
- The history document's bytes do not change. Kept runs are stored beside it and are offsets into the answer it carries.
- The referee's template, payload and hashes do not change.
- v9's stored canary sets, its apply-time check and its check of MCP arguments do not change, except that the corpus they use holds kept runs and found bytes in place of whole answers for turns that have them. Found bytes are in the corpus of the later turn for every check that uses it, v9's included.
- A client that does not know `canary_public` ignores it.
- The constants do not change: a window is 16 bytes; the shape limits and the counts are v5's.

## 9. Acceptance

Against the fake adapter, `httptest` servers and a stub search provider. No test contacts a real model endpoint or a real remote host.

The public set and the check:

1. A turn reads a file holding a 20-byte name. A `web_search` for that name is refused by the canary. After a `web_search` in other words whose stubbed result returns the name, the same search is allowed, and so is a `web_fetch` whose path holds the name.
2. In one tool step carrying a `web_fetch` whose result returns the name and then a `web_fetch` whose URL holds it, the second is allowed: the result enters the public set when it is recorded.
3. A name the user wrote in this submit's input, and one in the `input` of an included earlier turn, are allowed in a URL though a file read this turn holds them. A name in an attachment is refused.
4. A URL executed in an earlier turn of the conversation, and one executed in a parent's turn before a fork point, are allowed in a later turn that has read a file holding them. A URL of an earlier call that was refused or failed is not public.
4a. A 20-byte path segment of a URL executed to one host, also held by a file read since, is refused in a URL to another host, in a URL to the first host on port 8443, in an `http` URL to the first host on the port the `https` one used, and in a query, and allowed in another URL to the first host, written there in another letter case and with the port 443 named. An earlier query, also held by a file, is allowed as a later query and refused in the URL of a fetch; after the engine is started again with another search provider host it is refused as a query too. Bytes that stood only in the fragment of an executed URL, and bytes that stood only in the zone of an address literal in one, are refused in a later URL to the same recipient. A URL executed in an earlier turn, held whole by a file read since, is allowed again whole, the windows across its scheme, host and path included. After a fetch that followed a same-host redirect to a path holding a 20-byte name, a later URL to that recipient holding the name, also held by a file, is refused, in the same turn and in the next.
5. A URL whose path holds a public name followed at once by 16 bytes of a file is refused. A URL holding the public name alone is allowed.
6. A name that is in the corpus and in the public set is allowed when the URL carries it base64-encoded, and a window of the corpus that is not public is refused in every encoding v5's acceptance names.
7. The result of an MCP call, the output of a command that printed a fetched page, a git result and an instruction file put nothing in the public set: a name each returned, also held by a file read this turn, is refused.
8. A call that is refused, and one that fails after it is sent, add neither their URL nor a result to the public set.
9. A call that passes check 1 by this rule is still refused by the shape check, by the eleventh fetch to one host and by the referee's deny, each as today.
10. An MCP argument holding a name that is in the corpus and in the public set is refused under `file_egress = false`, as today.
10a. With `tools.web.fetched_pages_public = false`, a name a fetched page returned, also held by a file read this turn, is refused in a later URL and in a later query; a name a search result returned is allowed; the user's words and an executed URL are allowed; the run manifest records the key and the participants reply carries `fetched pages do not count as public`. With the key absent, case 2 holds and the reply carries `fetched pages count as public`. A value of the key that is not a boolean is refused at roster load.
10b. An `httptest` host returns 16 bytes that a file read this turn also holds. With the key absent, a later URL carrying them to another host passes the canary and is journaled with `canary_public`; with the key `false` it is refused.
11. A URL and a query refused by the canary give the model the tool error they give today, byte for byte, under either value of the key, and under a roster with `tools.max_result_bytes = 256` the error is delivered whole.
11a. A fetch to one host whose URL holds a 20-byte name, public for that host by an earlier request and held by a file read since, returns a page that repeats the name. A later URL holding the name to another host is refused. Where the page also returns a second name that the request did not hold, also held by the file, a later URL holding the second name to another host is allowed. The same holds where the request held the first name percent-encoded and the page returned it decoded, and for a search whose response repeats its query.
11b. A fetch made before any file is read, whose page repeats a name its URL held, puts no window of that name in the public set: after a file holding the name is read, a URL holding it to another host is refused.
11c. A fetch to one host holding a 20-byte name, made before any file holds it. In a later turn a file holding the name is read, and a fetch to the same host whose URL does not hold the name returns a page that does. A later URL holding the name to another host passes the canary and carries `canary_public`; with `tools.web.fetched_pages_public = false` it is refused.

An earlier answer:

12. A file-tainted turn's answer holds a sentence in the model's words with a 20-byte name that no file holds, a 40-byte line quoted from a file, the base64 of 30 bytes of a file, and a percent-encoded form of 20 bytes of a file. Its row holds runs covering the quoted line, the base64 token and the percent-encoded token, and no byte of the sentence.
12a. An answer holding the URL `https://example.test/?q=` followed by the padded base64 of 26 bytes of a file has a row whose runs cover the encoded value, and in the next turn a fetch of that URL is refused. The same holds where the value follows `/path/` with no query, where it is base64url, where it is hex, where it is the base64 of the hex, where it is broken by a line feed after its twentieth byte, and where 20 bytes of a file stand in it with each space written as `+`. A value encoded three levels deep is not kept.
12b. An answer holding `https://example.test/?q=c2VjcmV0LXRva2VuLTEyMw==`, where a file holds the 16 bytes `secret-token-123`, has a row whose runs cover the value. An answer holding `https://example.test/ab+cd?q=ef+ghijk`, where a file holds the 16 bytes `ab+cd?q=ef ghijk`, has a row whose runs cover that token. In each case a fetch of the URL in the next turn is refused.
12c. For each case of v5's acceptance line for the pre-send checks in which a URL is refused by the canary, an answer that holds that URL as one token has a row whose runs cover the token.
12d. Three file-tainted turns, each including the ones before. The first reads a file holding `secret-token-123` and answers with its base64 alone. The second reads nothing and answers with `secret-token-123` alone. The first turn's row has the base64 in `runs` and `secret-token-123` in `found`; the second's has the literal in `runs`; and the third refuses a query holding `secret-token-123`, and one holding the base64.
12e. A turn reads a file holding `secret-token-123` in two ranges of eight bytes and answers with those 16 bytes alone. Its row has no run and no found bytes, and the next turn is not refused a query holding them. Where the turn read the file in one range, the row has the run and the next turn refuses the query.
12f. A turn reads 32 bytes of a file in two ranges of 16 and answers with the 32 in order. Its row has one run of 32 bytes, and the next turn refuses a query holding the 16 bytes across the boundary.
13. In the next turn, before any tool call, a search for the name in the sentence is allowed; a URL holding 16 bytes of the quoted line is refused; a URL holding the base64 token is refused; a URL holding the percent-encoded token is refused.
14. An answer with no kept byte stores `[]`, and the next turn's corpus holds nothing of it.
15. A turn that became terminal before the migration has no row, and the next turn refuses a URL holding 16 bytes of any sentence of its answer, as today.
16. A turn's `change` fields and `effect` fields are corpus in the next turn whether or not the turn has a row.
17. A child conversation forked after a turn with a row seeds its corpus from that row.
18. A retry of a file-tainted turn seeds the corpus with the whole retry context, as v23 has it.
19. The row is written in the transaction that makes a turn terminal with its answer while the engine holds the turn's corpus: where that transaction does not complete, neither the terminal state it would have written nor the row exists. A turn that the engine finds open at start is ended `incomplete` with the reason `engine_restart`, as v4 section 6 has it, and that recovery writes no row.
19a. An incomplete file-tainted turn overridden after the engine was started again has no row, and the next turn refuses a URL holding 16 bytes of any sentence of its answer.

Recorded and shown:

20. A call allowed by this rule is journaled with `canary_public` set, and its reply carries `canary_public: true`; a call that held no corpus window carries neither; a call allowed by this rule and then denied by the referee carries it.
20a. A fetch whose own URL holds no corpus window and whose same-host redirect target passes check 1 by this rule carries `canary_public`. A fetch whose first hop passes by this rule and whose second is refused by the canary carries it too, with the refusal journaled as today.
20b. A search whose query passes check 1 by this rule carries `canary_public`.
21. The TUI's line for such a call carries `canary: public`. An engine without the feature shows nothing new.

## 10. Open points

Each has the author's position. None is ruled.

- **O1. Results of earlier turns are not public.** Only this turn's web results enter the public set; from earlier turns only the URLs and queries do. Bringing forward every page a conversation ever fetched means reading all of them at each submit. Position: leave them out. A name an earlier page returned can be searched again in other words, and then it is public for the turn.
- **O2. Fetched pages count as public unless the operator says not.** Section 3's key, and section 7's case of a fetched page that is not public: a host that answers by where the request comes from, or a link that is itself the grant. The default could be either. With `false` as the default the delta closes that case for everyone and a turn can use a name from a file only when the user, an earlier request or a search result has given it; a model that follows links through documentation will still be refused now and then. Position: `true` by default, as v5 made web with file content allowed by default, with the case stated in the roster reference. The operator whose network has such hosts, or who pastes such links into conversations that read files, sets `false`.
- **O3. MCP arguments are not given the public set.** Position: leave v9's check as it is. A server that should receive names from files has `file_egress`.
- **O4. What the user wrote is public.** Position: yes. v5 already treats the user's words as not file content.
- **O5. An earlier answer is no longer corpus as a whole.** This is the one place where the delta removes a protection that later turns have today. Position: accept it. Without it the second and third cases of section 0 stand, since an answer about a file is mostly the model's own sentences about the subject the user will ask about next.
- **O6. The window stays 16 bytes.** A longer window would pass more names and more of a secret alike. Position: no change.

## 11. Task shape

About seven tasks, in this order, each serialised on the files it shares with the one before:

1. The screener: a public set beside the corpus, the check by window; the roster key.
2. The engine at submit: the user's inputs and the line's executed URLs and queries enter the public set.
3. The engine at a result: an executed web call's URL or query and its result enter the public set, with v7's timing.
4. The journal: the `answer_canary` table and its migration; computing and storing kept runs at the terminal write.
5. The engine at submit: seeding the corpus from kept runs and found bytes, and from the whole answer where there is no row.
6. `canary_public`: the journal's record, the reply member, the feature name and the TUI's line.
7. The roster reference, the protocol document and the acceptance ledger.

## 12. Record of review

**Round 1, December 16, 2026, revision 1.** Codex blocked with one required change. Syndic's review was withdrawn before it started, so that it would read the revised text.

- Codex 1 (section 5 took a query's key and `=` into one run with its base64 value, kept nothing of such a URL in an answer, and said wrongly that today's check does not catch it): the encoded runs are of alphabets without padding and are decoded at every offset, so a run decodes whatever stands before the encoded bytes; whitespace within a run is passed over; a form-decoded and a lower-case form of a token are examined. Section 5, "Kept runs"; section 5's last paragraph and section 7 now say what a later turn loses that it has today. Acceptance 12a.
- Optional notes taken: section 0 no longer says the per-host count was used up by retries of refused calls, since a refused call is not counted; a turn overridden when the engine does not hold its corpus gets no row (section 5, acceptance 19a).

**Round 2, December 16, 2026, revision 2.** Codex found the change of round 1 closed and blocked with two required changes. Syndic's review of revision 2 was withdrawn when the verdict came.

- Codex 1 (two forms the check undoes and section 5 did not keep: a base64 value whose last group is short, and a `+` read as a space in the query alone; and the claim that the rules decode never less than the check): a last group of three or two bytes is decoded; a fourth form of a token reads `+` as a space after the first `?` only; rule 4 keeps any token the check itself would refuse as a URL. The claim is withdrawn. Section 5 and section 7 say that the rules are a list, and that a form they miss is a loss from today. Acceptance 12b, 12c.
- Codex 2 (a host on a public address that answers by the requester's address returns content that is not public, and section 3 called it public): section 3 states the case and no longer says that any fetched page could be had by anyone; section 7 states the leak; the key `tools.web.fetched_pages_public` keeps fetched pages out of the public set, and its default is open point O2. Acceptance 10a, 10b.

**Round 3, December 16, 2026, revision 3.** Codex found both changes of round 2 closed and approved, with two optional notes. Syndic had not begun; its review was withdrawn so that both reviewers read the same bytes.

- Optional notes taken: the refusal's text named fetched pages whatever the key and left out a request already sent, and now follows the key and names it (section 4, acceptance 11); rule 3 of section 5 said three forms and lists four.

**Round 4, December 16, 2026, revision 4.** Codex approved. Syndic, on the `deliberate` preset and reading the delta for the first time, blocked with five required changes.

- Syndic 1 (a URL that is itself the grant returns content that is not public): named in section 3 beside the host that answers by address, stated in section 7, closed by the same key. O2.
- Syndic 2 (the provider's response is recorded whole and need not be all public index): stated in sections 3 and 7, with the fact that the key does not reach it.
- Syndic 3 (a fragment is not sent, and the model's URL was public whole): item 2 takes the URL without its fragment. Acceptance 4a.
- Syndic 4 (bytes sent to one recipient were public for every other): item 2 is public only for a request to the same host, and a query only for a later query. Sections 3, 4 and 7; the refusal's text; acceptance 4a.
- Syndic 5 (what `canary_public` says of a fetch with redirects): it is a fact of the call, set when any URL of the call passed by this rule, and it stays set. Section 6; acceptance 20a.
- Optional notes taken: section 2's list of views is given as examples; section 4 says each window is judged by itself.

**Round 5, December 16, 2026, revision 5.** Codex blocked with three required changes. Syndic's review of revision 5 was withdrawn when the verdict came.

- Codex 1 (the search provider's host can change between runs, so an earlier query's recipient is not always the present one): a query is public only for a search of a run with the same provider host. Sections 3, 4 and 7; acceptance 4a.
- Codex 2 (file bytes carried in base64 by one answer and as they stand by the next were kept by neither rule in the second, since its corpus held only the encoded form): the row stores the found bytes, the file's own bytes that a decoding or a form turned up, and a later turn's corpus is seeded with them. Section 5, "Found bytes", "In a later turn", "In the journal"; acceptance 12d.
- Codex 3 (the allowlist's comparison ignores every port, and the text said the default port is stripped): the recipient is the hostname and the port, defined in section 3, apart from the allowlist. Acceptance 4a.
- Optional note taken: a search's query sets `canary_public` as a URL does (section 6, acceptance 20b).

**Round 6, December 16, 2026, revision 6.** Codex found the changes of rounds 4 and 5 closed and blocked with two required changes. Syndic's review of revision 6 was withdrawn when the verdict came.

- Codex 1 (an answer can hold 16 bytes of a file that the corpus holds no window of, because the file was read in ranges and the corpus keeps no window across two observations): stated as a loss in section 5, "What is no longer kept", and in section 7. It is disclosed and not closed: the engine does not know that two observations adjoin. Acceptance 12e.
- Codex 2 (a request under TLS made its bytes public for a request in the clear to the same host and port): the recipient includes the scheme. Section 3, item 2; acceptance 4a.
- Optional notes taken: C2, section 8 and task 5 name found bytes with kept runs.

**Round 7, December 16, 2026, revision 7.** Codex found the changes of round 6 closed and blocked with two required changes. Syndic's review of revision 7 was withdrawn when the verdict came.

- Codex 1 (16 bytes of a file read whole can be put together from two earlier answers that each held half, and section 7 said a file read whole was not affected): section 5 now states what is no longer kept as one rule, that an answer's bytes are corpus in a later turn only where they match the corpus of the turn that wrote it, with the known cases as examples, this one among them. Section 7 follows, and its sentence on a file read whole is gone. Disclosed, not closed.
- Codex 2 (acceptance 19 asked that a recovered turn have a terminal state and a row or neither, against v4's recovery, which ends it `incomplete` with no corpus at hand): acceptance 19 is of the ordinary terminal transaction alone, and says that recovery writes no row.

**Round 8, December 16, 2026, revision 8.** Codex found the changes of round 7 closed and blocked with one required change. Syndic's review of revision 8 was withdrawn when the verdict came.

- Codex 1 (the model's URL can hold bytes other than a fragment that the request never carries, the zone of an address literal for one): item 2 no longer starts from the model's URL. It takes what the request carried, the canonical hostname and the request target as written on the request line, and nothing else. Section 3; acceptance 4a.
- Optional note taken: a sentence of the model's can be kept where it stands inside a kept run or token (section 5).

**Round 9, December 16, 2026, revision 9.** Codex found the change of round 8 closed and blocked with two required changes, both in the rule that replaced it. Syndic's review of revision 9 was withdrawn when the verdict came.

- Codex 1 (a hostname and a request target as two byte strings leave the windows across them unpublic, so acceptance 4's repeated fetch would be refused): item 2 is one byte string, the request's URL as sent: scheme, `://`, the `Host` header, the request target. Section 3; acceptance 4 and 4a.
- Codex 2 (whether the requests a call sent after a redirect add to item 2): they do not. The first request of an executed call is the only one. Section 3; acceptance 4a.

**Round 10, December 16, 2026, revision 10.** Codex found the changes of round 9 closed and blocked with one required change. Syndic's review of revision 10 was withdrawn when the verdict came.

- Codex 1 (a host that repeats a request back makes bytes that item 2 held to one recipient public for all, by item 3): a window of a result that a view of the call's own URL or query holds is not added to the public set. Section 3, item 3; section 7 states the form the rule does not reach; acceptance 11a.

**Round 11, December 16, 2026, revision 11.** Codex found the change of round 10 closed and approved, with optional notes. Syndic had not begun; its review was withdrawn so that both reviewers read the same bytes.

- Optional notes taken: the refusal's text says that what the request itself carried is not made public by the result (section 4); a result that repeats its request while the corpus is still empty adds none of those windows either (acceptance 11b).

**Round 12, December 17, 2026, revision 12.** Codex approved. Syndic, on the `deliberate` preset, found its five changes of round 4 and Codex's of rounds 5 to 10 answered, and blocked with two required changes.

- Syndic 1 (a host can return, in answer to a later request, bytes it was sent in an earlier one, and item 3 then makes them public for every recipient, against section 7's "what was sent stays with its recipient"): stated in section 3 and in section 7, with the key that closes it for fetched pages and the reason it is not closed by rule. Disclosed, not closed. Acceptance 11c.
- Syndic 2 (two kept ranges that stand end to end become one run, so the later corpus holds windows across their boundary, against the text that said such bytes are not kept): sections 5 and 7 say the bytes across a join are kept where each side is kept and not otherwise. Acceptance 12f.
- Optional notes taken: section 7's sentence on a request returned in another form; acceptance 11a stands with the cases of the public set, where it belongs.

**Round 13, December 17, 2026, revision 13.** Codex found both changes of round 12 answered and blocked with one required change. Syndic's review of revision 13 was withdrawn when the verdict came.

- Codex 1 (the longer refusal text does not fit the smallest result v18 lets a roster set, and v18 would replace it with `too_large`): the refusal's text is left as it is today. Section 4; acceptance 11. The notes of rounds 3 and 11 on that text are moot.
