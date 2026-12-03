# V5 addendum 2 acceptance ledger

This ledger records which test proves each acceptance line of v5 addendum 2
(`docs/design/v5-addendum-2-referee-earlier-inputs.md`, ratified on `main` at
`ef328aa37e79189dacfb8ea1e37bd799d4b892e0`, SHA-256
`b0f2adb9c67a16854a01b15366143c874442d313ffdf85eceb59c8232122ba66`): the 23 lines of
section 5. The tests are those of RI-01 to RI-08. Each row quotes a line and names, as
`package.TestName`, the tests that prove it; a line split across tests names every test
that proves a part. `internal/engine.TestRefereeEarlierInputsLedger` fails if a line of
section 5 has no row, if a row does not quote its line verbatim, or if a named test does
not exist. Whether a test proves its line was decided by reading it. Every test uses the
fake adapter; none contacts a real endpoint or needs a credential.

Two lines name a case the code at this commit does not have. No mode selection exists, so
no turn ends "not selected": the third line's tests cover the other four states and the
input stored at creation, which is what a not-selected turn's input rests on (v11 section
4, "Creation", item 3). No selector exists either, so the last-but-one line is held by
`internal/engine.TestRefereeEarlierInputsLeaveNoSelectorRequestToChange`, which fails when
a selector appears and so obliges the change that adds it to prove the line.

| Line | Tests |
| --- | --- |
| First turn of a conversation: the rendered payload of each of the three referees has no earlier-input header and no count line, and equals today's payload. | `internal/engine.TestRefereeFirstTurnCarriesNoEarlierInputs`, `internal/referee.TestRenderersWithoutEarlierInputsUnchanged` |
| Second turn: each referee's first request carries the first turn's input under `earlier input 1 of 1[<length>]:`, before the current input, and no byte of the first turn's answer, label, change lines, effect lines or results. | `internal/engine.TestRefereeSecondTurnCarriesFirstInputOnly`, `internal/engine.TestRefereeCarriesNoMoreThanInputOfEarlierTurn`, `internal/engine.TestMCPRefereeCarriesNoMoreThanInputOfEarlierTurn`, `internal/referee.TestRenderersOneEarlierInputPrecedesCurrent` |
| A first turn that ended `incomplete`, one that was `solo_complete`, one that was cancelled, one that was not selected, and one that ended before any dispatch: the input of each is carried. | `internal/engine.TestRefereeCarriesInputOfEarlierTurnInAnyState`, `internal/engine.TestSubmitStoresInputWhenTurnIsCreated`, `internal/engine.TestHistoryDocumentCarriesInputOfTurnEndedBeforeDispatch`, `internal/journal.TestStoredTurnInputIsKeptAndImmutable`, `internal/journal.TestHistoryCarriesStoredInputOfTurnEndedBeforeDispatch` |
| After a deliberate first turn: its input is carried and no byte of a proposal, critique or disposition. | `internal/engine.TestRefereeCarriesInputOfDeliberateTurnOnly` |
| With `context_from_turn` naming the second of three earlier turns, the first turn's input is absent and so is the count line, since the trimmed turn is not in the history. | `internal/engine.TestRefereeEarlierInputsFollowContextFromTurn` |
| Inputs over the bound, five earlier turns: the first input and the most recent that fit are carried whole, byte for byte; the run between them is left out; the count line stands directly after the first input's field and states how many; and the headers carry each input's position of five. | `internal/engine.TestRefereeEarlierInputsOverBound`, `internal/referee.TestRenderEarlierInputs`, `internal/referee.TestRenderEarlierInputsFiveHeaders` |
| The same with a first input that alone exceeds the bound: it is left out with the run after it, the count line stands before every header, and the most recent inputs that fit are carried. | `internal/referee.TestRenderEarlierInputs` |
| An input in the middle that would fit, lying older than one that did not: it is left out, so the run is unbroken. | `internal/referee.TestRenderEarlierInputs` |
| A single earlier input over the bound: none carried, count line present. The bound counts input bytes only. | `internal/referee.TestRenderEarlierInputs` |
| After a trim with `context_from_turn`, the first input kept by the trim is the one rule 1 carries. | `internal/engine.TestRefereeEarlierInputsFollowContextFromTurn` |
| `earlier_inputs_max_bytes = 0`: no header and no count line. | `internal/engine.TestRefereeEarlierInputsMaxBytesZeroTurnsItOff`, `internal/referee.TestRenderersWithoutEarlierInputsUnchanged` |
| An earlier input whose text is shaped like a header, a count line or the current input's header is carried whole, and the payload parses to the same fields. | `internal/referee.TestRenderEarlierInputsFramingShapedText` |
| A turn's attachment content appears in no referee request. | `internal/engine.TestRefereeRequestsCarryNoAttachmentContent`, `internal/engine.TestMCPRefereeRequestsCarryNoAttachmentContent` |
| A reviewer's web call in a second turn, a solo author's, and a deliberate turn's proposer's, critic's and integrator's are each refereed with the same item as a review author's. | `internal/engine.TestRefereeCarriesTheSameItemForEveryCaller` |
| With `referee_endpoint` naming a local endpoint, that endpoint's request carries the item, and no other endpoint receives a referee request. | `internal/engine.TestRefereeEndpointRequestCarriesTheItemAndNoOtherEndpointReceivesOne` |
| A participant not in the roster during the first turn receives the history in the second, and its referee request carries the item. | `internal/engine.TestRefereeOfParticipantAddedAfterTheFirstTurnCarriesTheItem` |
| The later requests of one decision carry the first request's bytes unchanged, the item included, and add only the referee's own reads and results. | `internal/engine.TestCommandRefereeLaterRequestsKeepFirstRequestBytes`, `internal/engine.TestCommandRefereeLaterRequestIsFirstRequestPlusRead` |
| A referee request that fits without the item and exceeds the referee model's context with it: the turn ends `incomplete` with `budget:context:<referee identity>`, no referee request reaches the adapter, the tool call is abandoned and has no effect. For a command decision's later request, the failing request is not dispatched; the earlier requests and reads of that decision already happened. | `internal/engine.TestRefereeEarlierInputsExceedRefereeContext`, `internal/engine.TestCommandRefereeLaterRequestExceedsRefereeContext`, `internal/engine.TestRefereeContextAdmissionStopsTheCall`, `internal/engine.TestCommandRefereeLaterRequestContextAdmissionStopsTheCommand` |
| The same with the turn budget exhausted by the item: `budget:turn`. | `internal/engine.TestRefereeEarlierInputsExhaustTurnBudget` |
| After the journal is closed and reopened, the complete messages and the tool definitions rebuilt from the record of each referee attempt equal what the fake adapter received, field for field. The cases include a command decision's later request whose assistant message has empty content and more than one read call: the provider call ids, the exact argument strings, the order of the calls, each tool message's call id and the fenced results are all compared. | `internal/engine.TestWebRefereeRequestIsStoredAndRebuilds`, `internal/engine.TestMCPRefereeRequestIsStoredAndRebuilds`, `internal/engine.TestCommandRefereeRequestsAreStoredAndRebuild`, `internal/journal.TestRefereeRequestRoundTripAcrossReopen` |
| Each of the three templates holds the paragraph of section 2 directly before the paragraph beginning "Your response must be exactly one line", and each template hash differs from its value before this addendum and is the same on every run. A change to a header, to the count line or to the order of fields changes the hash. The first-request golden files are regenerated. | `internal/referee.TestTemplatesHoldInstructionBeforeResponseParagraph`, `internal/referee.TestTemplateHashCoversEarlierInputsFraming`, `internal/referee.TestTemplateHashCoversFieldOrder`, `internal/referee.TestEarlierInputsSentinelsCoverFiveCases`, `internal/referee.TestGoldenFilesCarryInstruction`, `internal/referee.TestGoldenPayload`, `internal/acceptance.TestReferee_PayloadMatchesGoldenAndAuthorizedFieldsOnly`, `internal/referee.TestCommandFirstRequestGolden`, `internal/referee.TestMCPFirstRequestGolden` |
| The selector's request and its template hash are unchanged. | `internal/engine.TestRefereeEarlierInputsLeaveNoSelectorRequestToChange` |
| The manifest records the setting. | `internal/manifest.TestBuild_RefereeEarlierInputsMaxBytes` |
