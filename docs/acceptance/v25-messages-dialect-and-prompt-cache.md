# V25 Messages dialect and prompt cache acceptance ledger

This ledger records which tests prove each acceptance line of section 9 of the v25 delta
(`docs/design/v25-delta-messages-dialect-and-prompt-cache.md`, revision 3, ratified on December 14,
2026). Section 9 is prose, not a numbered list, so its lines are its clauses: each paragraph is cut
after every `;` and every sentence end, in order, and each row quotes one clause verbatim. The two
opening sentences of the section (that every test runs against a fake server and none calls a real
endpoint) are rules for the whole ledger, not clauses to prove, and have no row. Each row names, as
`package.TestName` with the package's directory, the tests that prove it; a clause split across tests
names every test that proves a part. `internal/tui.TestV25MessagesDialectLedger` fails if section 9
has other than 86 clauses, if a row does not quote its clause verbatim and in order, or if a named
test does not exist. Every test runs against an `httptest` server the test controls, the fake
adapter, a journal in a temporary directory, or a pure function; none contacts a real endpoint or
needs a credential. No test asserts that a cache was hit (section 6): the tests fix request bytes.

MC-12 changed no behaviour. It added tests besides the ledger's where a clause had none asserting it: `internal/acceptance.TestCacheUsage_NoUsageLeavesColumnsNullAndReservationCharged` (Usage), `internal/transport/openai.TestMessagesNoRequestHasMoreThanTwoMarkers`, `internal/transport/openai.TestMessagesNextRequestHasNoThinkingAfterThinkingResponse`, `internal/transport/openai.TestMessagesErrorBodiesEachFailureClass` and `internal/engine.TestAllowanceWithEarlierLinesEqualsChatCompletionsFigure`.

Section 10's points O1 to O6 are open. No row settles one: the dialect sends no reasoning effort
(O1), `prompt_cache` is `5m` when absent (O2), `anthropic-version` is pinned (O3), no `thinking`
block is carried back (O4), a cache read is charged to the turn budget in full (O5), and a limited
caller's request holds calls and results with no `tools` (O6) as the sections state, each as built
and not as a decision.

Cases not covered, and cases that fail:

- Not covered: none. Each row was checked against what its named tests assert, not against their subject alone.
- Failing: none.

| Clause | Tests |
| --- | --- |
| Roster: `anthropic_messages_v1` loads; | `internal/config.TestMessagesDialectLoads` |
| with `max_tokens_field` set it is refused; | `internal/config.TestMessagesDialectRefusesMaxTokensField` |
| `reasoning_effort` on a participant of such an endpoint, and `referee_reasoning_effort` on such a profile, are refused; | `internal/config.TestMessagesDialectRefusesReasoningEffort` |
| `prompt_cache` absent is `5m`; | `internal/config.TestPromptCacheEffectiveAndValues` |
| `off`, `5m` and `1h` load and any other value is refused; | `internal/config.TestPromptCacheEffectiveAndValues` |
| `prompt_cache` on a profile of either other dialect is refused; | `internal/config.TestPromptCacheRefusedOnOtherDialects` |
| changing `prompt_cache` changes the configuration fingerprint and leaves the pair unprobed; | `internal/evidence.TestConfigFingerprint_MessagesPromptCacheChangesIt`; `internal/manifest.TestBuild_MessagesPromptCacheChangeLeavesParticipantUnprobed` |
| a record taken under another dialect does not satisfy the profile. | `internal/manifest.TestBuild_RecordOfAnotherDialectDoesNotSatisfyMessagesProfile` |
| Nothing changes without the new dialect: for a roster with none, the existing tests that fix request bodies, probe records, fingerprints, prompt-byte counts and manifests pass unchanged, and both existing adapter version strings are unchanged. | `internal/evidence.TestConfigFingerprint_ResponsesBytesUnchanged`; `internal/evidence.TestConfigFingerprint_OtherDialectsIgnorePromptCache`; `internal/manifest.TestRosterToMap_WritesEffectivePromptCacheOnlyForMessages`; `internal/transport/openai.TestForDialectChoosesAdapterByDialect`; `internal/transport/openai.TestAdapterVersionEqualsProbeVersion`; `internal/transport/openai.TestResponsesAdapterVersion` |
| Request: the headers are section 3's, the secret is in `x-api-key`, and no `Authorization` header is sent, on an attempt, on each probe step, on the model listing and on the model check; | `internal/transport/openai.TestMessagesHeaders`; `internal/transport/openai.TestMessagesProbeHeadersOnEveryRequest`; `internal/transport/openai.TestMessagesCheckModelsHeaders` |
| a profile with no `auth` sends no `x-api-key`; | `internal/transport/openai.TestMessagesNoAuthSendsNoAPIKey`; `internal/transport/openai.TestMessagesProbeWithoutAuthSendsNoAPIKey` |
| `extra_headers` naming `X-Api-Key`, `Anthropic-Version`, `content-type` or `AUTHORIZATION` is refused at roster load; | `internal/config.TestMessagesDialectRefusesReservedExtraHeaders` |
| a written `prompt_cache = "5m"` and an absent one give the same fingerprint; | `internal/evidence.TestConfigFingerprint_MessagesAbsentPromptCacheEqualsWrittenDefault` |
| the body holds exactly section 3's members with `stream: false` present; | `internal/transport/openai.TestMessagesBodyMembers` |
| two leading `system` messages give two `system` blocks; | `internal/transport/openai.TestMessagesBodyMembers` |
| with no tools `tools` is absent; | `internal/transport/openai.TestMessagesNoToolsNoSystemOmitsMembers` |
| a `system` message after a `user` message, a first non-system message of role `assistant`, an empty `user` message, an `assistant` message with no content and no calls, and call arguments that are a JSON array or not JSON are each a pre-send failure and nothing is sent; | `internal/transport/openai.TestMessagesPreSendFailures` |
| three consecutive `tool` messages and a `user` message give one native `user` message of three `tool_result` blocks and then one `text` block; | `internal/transport/openai.TestGroupMessagesToolResultsFirst` |
| a `user` message between two `tool` messages still gives the `tool_result` blocks first; | `internal/transport/openai.TestGroupMessagesUserBetweenToolsStillResultsFirst` |
| an `assistant` message with empty content and two calls gives two `tool_use` blocks and no `text` block; | `internal/transport/openai.TestMessagesAssistantWithCallsOnlyHasNoTextBlock` |
| `input` in the HTTP body as sent is the stored arguments byte for byte, for arguments holding insignificant whitespace, an escaped `<`, a `\u` escape and keys out of order; | `internal/transport/openai.TestMessagesInputIsStoredBytes` |
| no request holds a `thinking` block, including one built from a conversation whose earlier raw outputs held them. | `internal/transport/openai.TestMessagesNeverSendsThinking`; `internal/transport/openai.TestMessagesNextRequestHasNoThinkingAfterThinkingResponse` |
| Markers: under `off` no block has `cache_control`; | `internal/transport/openai.TestMessagesMarkersOffSendsNone` |
| under `5m` the static marker is `{"type":"ephemeral"}` on the last `system` block, and under `1h` it has `"ttl":"1h"`; | `internal/transport/openai.TestMessagesStaticMarkerOnLastSystemBlock` |
| with tools and no `system` it is on the last tool definition; | `internal/transport/openai.TestMessagesStaticMarkerOnLastToolWithoutSystem` |
| with neither there is none; | `internal/transport/openai.TestMessagesNoStaticMarkerWithoutSystemAndTools` |
| a request with tools has the tail marker on the last block of the last message, whether that block is a `text` or a `tool_result`, and a request without tools has none; | `internal/transport/openai.TestMessagesTailMarkerOnTextBlockWithTools`; `internal/transport/openai.TestMessagesTailMarkerOnToolResultBlock`; `internal/transport/openai.TestMessagesNoTailMarkerWithoutTools` |
| no request has more than two. | `internal/transport/openai.TestMessagesNoRequestHasMoreThanTwoMarkers`; `internal/transport/openai.TestMessagesMarkersChangeOnlyMarkedBlocks` |
| The appending property: for a request and the request the engine builds from it after a tool step, the second body's `tools` and `system` equal the first's, and the second's native messages, with markers removed, are the first's native messages, each with the same blocks in the same order, followed by new native messages; | `internal/transport/openai.TestMessagesAppendingProperty`; `internal/transport/openai.TestMessagesAppendingPropertyToolsAndSystemEqual` |
| the same after a second step; | `internal/transport/openai.TestMessagesAppendingProperty` |
| and the same when the step's messages end with the allowance line of v18. | `internal/transport/openai.TestMessagesAppendingProperty` |
| The comparison is of the ordered blocks, not of the bodies as strings. | `internal/transport/openai.TestMessagesAppendingProperty` |
| A `tool` message appended directly after a `user` message is not a continuation and is not part of this test; | Not a test: it states what the property does not cover, and the grouping test of the row above it fixes the rendering (`internal/transport/openai.TestGroupMessagesToolResultsFirst`) |
| the grouping test above fixes what it renders. | `internal/transport/openai.TestGroupMessagesToolResultsFirst`; `internal/transport/openai.TestGroupMessagesUserBetweenToolsStillResultsFirst` |
| Response: each of the seven rules and its native-finish string. | `internal/transport/openai.TestMessagesResponseStatusRules` |
| In particular: calls beside `max_tokens` (truncated, none returned); | `internal/transport/openai.TestMessagesResponseStatusRules` |
| calls beside `refusal` (refused); | `internal/transport/openai.TestMessagesResponseStatusRules` |
| `pause_turn`, `stop_sequence`, a null and an unknown `stop_reason` (error, with the `other:` string; | `internal/transport/openai.TestMessagesResponseStatusRules` |
| a 200-byte value cut to 64, a multibyte character crossing byte 64 cut before it); | `internal/transport/openai.TestMessagesResponseStatusRules` |
| a `stop_reason` of `unrecognized` gives `other:"unrecognized"`; | `internal/transport/openai.TestMessagesResponseStatusRules` |
| a block of an unknown type beside a valid verdict is an error with the raw body kept; | `internal/transport/openai.TestMessagesResponseStatusRules` |
| a `tool_use` block with a missing `id`, an empty `name`, or an `input` that is a string is an error; | `internal/transport/openai.TestMessagesResponseStatusRules` |
| a `text` block with no `text`, a null or a number is an error and one with an empty string is well formed; | `internal/transport/openai.TestMessagesResponseStatusRules` |
| `tool_use` with no call and `end_turn` beside a call are errors with their `inconsistent:` strings; | `internal/transport/openai.TestMessagesResponseStatusRules` |
| a `thinking` block and a `redacted_thinking` block, with any fields, change nothing but the raw output; | `internal/transport/openai.TestMessagesResponseStatusRules` |
| a response holding only a `thinking` block is `complete` with empty text; | `internal/transport/openai.TestMessagesResponseStatusRules` |
| text is concatenated across two `text` blocks; | `internal/transport/openai.TestMessagesResponseStatusRules` |
| a returned call has `Type` equal to `"function"` and arguments equal to the bytes of `input` as sent, whitespace and key order included; | `internal/transport/openai.TestMessagesResponseCallBytesAndScrub` |
| a response with one well-formed and one malformed `tool_use` block returns no call and empty text; | `internal/transport/openai.TestMessagesResponseStatusRules` |
| `end_turn` beside a call returns the call as data with status `error`; | `internal/transport/openai.TestMessagesResponseStatusRules` |
| a `stop_reason` that is a number or an object gives `other:null`; | `internal/transport/openai.TestMessagesResponseStatusRules` |
| a credential echoed inside `input` and inside a call's `id` is scrubbed from the returned arguments and the returned `ID`; | `internal/transport/openai.TestMessagesResponseCallBytesAndScrub` |
| the reported model and the native finish are returned as sent; | `internal/transport/openai.TestMessagesResponseModelAndFinishNotScrubbed` |
| with `max_tokens`, one well-formed `text` block and one whose `text` is null, the status is `truncated` and the text is the well-formed block's; | `internal/transport/openai.TestMessagesResponseStatusRules` |
| arguments the scrub left as something other than a JSON object are a pre-send failure when next sent. | `internal/transport/openai.TestMessagesScrubbedArgumentsNotAJSONObjectRefusedWhenSent` |
| Usage: with all four members the prompt count is the sum of the three input members and the two cache figures are reported; | `internal/transport/openai.TestMessagesResponseUsage` |
| with the cache members absent or null they are zero and reported; | `internal/transport/openai.TestMessagesResponseUsage` |
| with `usage` absent nothing is reported; | `internal/transport/openai.TestMessagesResponseUsageAbsent` |
| a `usage` whose counts are `9007199254740993` is reported with exactly those counts; | `internal/transport/openai.TestMessagesResponseUsage` |
| one whose `output_tokens` is `9223372036854775808`, and one whose four members each fit and whose sum does not, is unavailable; | `internal/transport/openai.TestMessagesResponseUsage` |
| a `usage` of `{}`, one without `input_tokens`, and one whose `input_tokens` is negative, a string, `1.5` or `1e3`, or whose cache member is negative or a string, is unavailable: no figure is reported, the status is what it would have been, and the reservation is not reconciled; | `internal/transport/openai.TestMessagesResponseUsage`; `internal/acceptance.TestCacheUsage_NoUsageLeavesColumnsNullAndReservationCharged` |
| the budget is charged the sum; | `internal/acceptance.TestCacheUsage_JournalReplyAndBudget` |
| the journal's two columns hold the figures for this dialect; | `internal/acceptance.TestV25_EngineRunsToolStepsOnMessagesEndpoint`; `internal/acceptance.TestCacheUsage_JournalReplyAndBudget`; `internal/journal.TestCacheFiguresOnePresentOneAbsentRoundTrip` |
| for each existing adapter, a response whose details member holds `cached_tokens: 1200` reports a cache-read figure of 1200 and no cache-write figure, the prompt count is the server's `prompt_tokens` or `input_tokens` unchanged, and the journal holds 1200 and null; | `internal/transport/openai.TestChatCompletionsCachedTokens`; `internal/transport/openai.TestResponsesCachedTokens`; `internal/acceptance.TestCacheUsage_ReadOnlyFigure` |
| with the details object absent, null, a string or an array, or holding a null, a string, a negative or a fractional `cached_tokens` or one of `9223372036854775808`, no figure is reported, the attempt's status is what it would have been, and both columns are null; | `internal/transport/openai.TestChatCompletionsCachedTokens`; `internal/transport/openai.TestResponsesCachedTokens`; `internal/acceptance.TestCacheUsage_NoUsageLeavesColumnsNullAndReservationCharged`; `internal/acceptance.TestCacheUsage_JournalReplyAndBudget` |
| the `turn` reply carries the two members exactly when the journal holds them; | `internal/acceptance.TestCacheUsage_JournalReplyAndBudget`; `internal/acceptance.TestCacheUsage_ReadOnlyFigure` |
| `hello.features` holds `cache_usage`. | `internal/acceptance.TestCacheUsage_JournalReplyAndBudget` |
| Contract suite of v3 delta section 1, run for this adapter, including an error body in this dialect's shape for each failure class, a `retry-after` header on a 429 and on a 529, and an echoed credential scrubbed with a count of one. | `internal/transport/openai.TestContractMessages`; `internal/transport/openai.TestMessagesErrorBodiesClassifyOnErrorType`; `internal/transport/openai.TestMessagesErrorBodiesEachFailureClass`; `internal/transport/openai.TestMessagesServerWaitOn429And529` |
| Probe: the model listing has no body; | `internal/transport/openai.TestMessagesCheckModelsHeaders`; `internal/transport/openai.TestMessagesCheckModelsIncompleteListing` |
| every `POST` of the probe has a `system` array and carries the static marker under `5m` and `1h` and none under `off`, the first `POST` included; | `internal/transport/openai.TestMessagesProbeMarkersByPromptCache`; `internal/transport/openai.TestMessagesProbeSystemTexts` |
| a first `POST` refused for the marker fails the probe at that step and records nothing as `no`; | `internal/transport/openai.TestMessagesProbeOutputBoundRefusedFailsProbe` |
| an output-bound request answered 400 under `5m` fails the probe at that step, whatever the message; | `internal/transport/openai.TestMessagesProbeOutputBoundRefusedFailsProbe` |
| the retry of a refused forced choice carries the same markers; | `internal/transport/openai.TestMessagesProbeForcedChoiceRetryDiffersInToolChoiceAlone` |
| both tool-call requests carry the tail marker; | `internal/transport/openai.TestMessagesProbeMarkersByPromptCache` |
| calibration sends a one-byte baseline and no empty one, records a baseline of one byte, and computes with 4095; | `internal/transport/openai.TestMessagesProbeCalibrationBaseline`; `internal/transport/openai.TestMessagesProbeCalibrationUnavailableUsage`; `internal/transport/openai.TestMessagesProbeCalibrationCountNotAboveBaseline` |
| the tool-call outcomes of v16 section 9, restated with this dialect's blocks, including a refused forced choice that falls back to `auto` and records the restriction, and a second request that holds no `thinking` block when the first response held one; | `internal/transport/openai.TestMessagesProbeToolCallsYes`; `internal/transport/openai.TestMessagesProbeToolCallsNoAndUnknown`; `internal/transport/openai.TestMessagesProbeToolCallsUnknownOutcomes`; `internal/transport/openai.TestMessagesProbeToolChoiceOnlyInFirstToolRequest` |
| the record's `max_tokens_field` is `max_tokens`; | `internal/transport/openai.TestMessagesProbeRecordsDialectValues` |
| the over-length reply of section 7 is `rejected:context`. | `internal/transport/openai.TestMessagesProbeOverLengthRejectedContext`; `internal/transport/openai.TestMessagesProbeOverLengthOtherRefusal` |
| Admission: the count equals the bytes the adapter sends for the counted parts, checked against a rendered request with three definitions, an assistant message with content and three calls, and their three results; | `internal/transport/openai.TestMessagesPromptBytesMatchRenderedRequest` |
| a request holding two earlier allowance lines and a new one is counted with each line's content length; | `internal/engine.TestAllowanceWithTwoEarlierLinesCountsEachByContentLength` |
| the allowance figure computed before the new line is written prices that one line at 96 bytes and the two earlier ones at their content length, and equals the figure the same arithmetic gives on `chat_completions_v1` for the same messages; | `internal/engine.TestAllowanceWithEarlierLinesEqualsChatCompletionsFigure`; `internal/engine.TestAllowanceWithTwoEarlierLinesCountsEachByContentLength` |
| a request one byte under the bound is admitted and one byte over refused, with the boundary placed by this dialect's count; | `internal/transport/openai.TestMessagesAdmissionBoundary`; `internal/engine.TestAllowanceMessagesDialectIsTheBoundaryOfItsOwnCount` |
| the referee's request to an endpoint of this dialect is counted the same way. | `internal/engine.TestRefereeReservationUsesMessagesDialect`; `internal/engine.TestRefereeReservationUsesRefereeEndpointDialect` |
| Engine: with a participant on such an endpoint whose record says `tool_calls: yes`, a turn with tools runs to a result through at least two tool steps; | `internal/acceptance.TestV25_EngineRunsToolStepsOnMessagesEndpoint` |
| the fake server sees each later request begin with the one before it as the appending property states, and reports cache figures that reach the journal and the `turn` reply; | `internal/acceptance.TestV25_EngineRunsToolStepsOnMessagesEndpoint`; `internal/acceptance.TestCacheUsage_JournalReplyAndBudget` |
| the referee of such an endpoint decides a call. | `internal/acceptance.TestV25_RefereeOfAMessagesEndpointDeniesACall` |
