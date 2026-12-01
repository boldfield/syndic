# Milestone G acceptance ledger

This ledger closes milestone G. It maps every clause of section 7
("Acceptance") of `docs/design/v8-delta-deliberate-mode.md` (ratified v8
delta) to the test that proves it. Every test runs against the fake adapter;
none contacts a real model endpoint, a real remote host or a real MCP server,
and none needs a credential.

A test is named `<package>.<Test>`, the package being a directory under
`internal/`. `acceptance.TestV8LedgerNamesExist` fails when a name below does
not match a test function, so the ledger cannot rot. The three end-to-end
tests owned by the budgets task are in `internal/acceptance/v8_deliberate_test.go`;
`internal/acceptance/v8_mcp_test.go` checks that no clause is left unrun.

## Roster

| Clause | Test |
|---|---|
| a preset with one proposer, an integrator that is not a proposer, the integrator among the required reviewers, or no required reviewer is refused at load; a required reviewer that is not a proposer is accepted | `config.TestDeliberatePresetValidation` |
| the displays carry `one non-author reviewer` with two proposers and the default reviewers, not with two explicit outside reviewers, and do with three proposers and one explicit reviewer; the two left out are each `critic without a vote` | `tui.TestDeliberatePresetEveryDisplay`, `tui.TestDeliberateParticipantsTab`, `engine.TestParticipantsDeliberateParts` |
| a proposal, critique or disposition that would cross a forbidden route is refused at validation and nothing is dispatched | `config.TestDeliberateRoutingPolicy`, `config.TestDeliberateTextRoutes`, `engine.TestDeliberateRoutingViolationRefusedBeforeDispatch` |

## Phases

| Clause | Test |
|---|---|
| no proposal request contains any peer's text | `prompt.TestProposalNoPeerText` |
| each critique request contains every proposal verbatim, numbered in roster order, the recipient's own as `your proposal`, and no participant id | `prompt.TestCritiqueEachRecipient`, `engine.TestDeliberateCritiquesCompleteOnFirstReply` |
| the integration request contains every proposal and every critique verbatim | `prompt.TestIntegrationCarriesEverything` |
| each final review request contains every proposal, every critique, the candidate and its disposition verbatim | `prompt.TestDeliberateReviewCarriesEverything`, `engine.TestDeliberateFinalReviewDispatch` |
| the integrator receives no final review request | `engine.TestDeliberateFinalReviewDispatch` |
| a proposal or critique completes on the first reply without a tool call, and no verdict parser or repair runs on it | `engine.TestDeliberateProposalsCompleteOnFirstReply`, `engine.TestDeliberateCritiquesCompleteOnFirstReply` |
| a failed, incomplete or late proposal ends the turn `incomplete` with `proposal_failed:<id>` and no critique is dispatched | `engine.TestDeliberateProposalFailureEndsTurn`, `engine.TestDeliberateLateProposalEndsTurn` |
| a failed critique ends it with `critique_failed:<id>` and no integration is dispatched | `engine.TestDeliberateCritiqueFailureEndsTurn`, `engine.TestDeliberateLateCritiqueEndsTurn` |
| an integration attempt that fails the gate, does not complete or is late ends it with `integration_failed:<id>` and no repair is dispatched | `engine.TestDeliberateIntegrationFailureEndsTurn`, `engine.TestDeliberateLateIntegrationEndsTurn` |
| approval requires a valid `approve` from every required reviewer on the current candidate hash | `engine.TestDeliberateFinalReviewDispatch`, `engine.TestDeliberateFinalReviewBlockIsNotApproval` |
| a turn that ended before a candidate was frozen cannot be overridden | `engine.TestDeliberateOverrideRefusedWithoutCandidate` |

## Envelope

| Clause | Test |
|---|---|
| a well-formed result yields the answer and the disposition without the adjoining line breaks | `deliberate.TestParseEnvelopeWellFormed` |
| text before the marker, a missing, repeated or misordered marker, an empty answer and an empty disposition are each malformed | `deliberate.TestParseEnvelopeMalformed`, `deliberate.TestReasonsDistinct` |
| the raw result is in the journal in every case | `engine.TestDeliberateIntegrationFreezesCandidate`, `engine.TestDeliberateIntegrationMalformedTwice` |
| a result that fails the gate is not parsed | `engine.TestDeliberateIntegrationFailureEndsTurn` |
| a malformed result is repaired once, by a request that carries the original messages and the malformed result, offers no tool and records the attempt it repairs | `engine.TestDeliberateIntegrationRepaired`, `prompt.TestIntegrationRepairMessages` |
| a tool call in the repair reply is a failure | `engine.TestDeliberateIntegrationRepairToolCall` |
| writes and effects staged by the original attempt are unchanged by the repair | `engine.TestDeliberateIntegrationRepairStagesNothing` |
| a second malformed result ends the turn `incomplete` with `integration_malformed:<id>` | `engine.TestDeliberateIntegrationMalformedTwice` |
| a revision gets its own one repair | `engine.TestDeliberateRevisionGetsOwnRepair`, `engine.TestDeliberateRevisionSecondMalformedEnds` |

## Binding

| Clause | Test |
|---|---|
| the deliberation document parses back to its proposals, critiques and disposition | `deliberate.TestRoundTrip` |
| changing one byte of a proposal, critique or disposition changes `deliberation_hash` and the candidate hash | `deliberate.TestHashChangesWithEachByte`, `candidate.TestV5ByteChangeInDeliberationChangesBothHashes` |
| the candidate form begins `syndic-candidate/v5` and carries the `attachments`, `effects` and `deliberation` lines | `candidate.TestCanonicalV5Lines`, `candidate.TestCanonicalV5Exact` |
| a candidate outside deliberate mode has `deliberation:none` | `candidate.TestCanonicalV5Lines` |
| each disposition's record names its round and candidate | `journal.TestDispositionNamesItsRoundAndCandidate` |
| an approval of round 1's candidate does not match round 2's hash when only the disposition changed | `engine.TestDeliberateDispositionChangesCandidateHash` |

## Revision

| Clause | Test |
|---|---|
| a block in final review starts a revision round in which no proposal or critique is dispatched again | `engine.TestDeliberateRevisionAndReReview` |
| the revision request carries every proposal, every critique, the previous answer and disposition in the envelope, and the reviewers' outputs | `prompt.TestIntegratorRevisionOrderAndContent`, `engine.TestDeliberateRevisionAndReReview` |
| a revised result with the same answer and change set and a new disposition ends the turn `revision_unchanged` | `engine.TestDeliberateRevisionUnchanged` |
| a re-review request carries every proposal, every critique, the new disposition and that reviewer's own open blocks, and no other reviewer's block | `prompt.TestDeliberateReReview`, `engine.TestDeliberateRevisionAndReReview` |

## Tools

| Clause | Test |
|---|---|
| `read` tools in `reviewer_tools` are offered in the proposal, critique and final review phases with results to that participant only, and the one-call bound is taken again in each | `engine.TestDeliberateMCPReviewerToolsByPhase`, and for the integrator's own proposal and critique `engine.TestDeliberateMCPIntegratorReviewerBoundInProposalAndCritique` |
| a proposer's and a critic's requests carry the definitions of `reviewer_tools` and never a write or `effect` tool; only the integrator's requests carry `tools` | `engine.TestDeliberateToolsByPhase`, `engine.TestIntegratorReviewerSetOffersNoEffectTool`, `engine.TestDeliberateProjectionCarriesPhaseTools` |
| a tool result from the proposal or critique phase appears in no other participant's request and not in that participant's own later requests | `engine.TestDeliberateProposalAndCritiqueResultsStayPrivate` |
| the integrator's tool results reach every required reviewer verbatim and changing one changes the candidate hash | `engine.TestDeliberateIntegratorResultBindsCandidate`, for the command's output in integration and in a revision `engine.TestDeliberateIntegratorBashInIntegrationAndRevision`, and for an MCP result in integration `engine.TestDeliberateMCPIntegratorResultBindsCandidate` and in a revision `engine.TestDeliberateMCPIntegratorResultInRevisionBindsCandidate` |
| a result cited by a final-review block is in the integrator's revision request after that block | `engine.TestDeliberateCitedReviewResultReachesRevision` |
| a final-review block citing a result from an earlier phase is refused as v5 refuses a citation it cannot resolve | `engine.TestDeliberateCitationOfEarlierPhaseRefused`, `engine.TestDeliberateCitationOfEarlierRoundRefused` |
| a participant that reaches `tools.max_reviewer_calls` in its proposal has the full bound again in its critique; a reviewer that reaches it in the first review has it again in the first revision's review | `engine.TestDeliberateReviewerBoundResetsPerPhaseAndRound` |
| a per-turn bound reached in the proposal phase is still reached in the critique phase | `engine.TestDeliberatePerTurnBoundHoldsAcrossPhases` |
| with `exec` in `reviewer_tools` a proposer's command runs in its own scratch copy; with it only in `tools` no proposer is offered it | `engine.TestDeliberateExecReviewerTools`, `engine.TestDeliberateExecOnlyInTools`, `engine.TestDeliberateIntegratorBashInIntegrationAndRevision` |
| an MCP `effect` staged in integration is in the candidate and is sent only on apply | `engine.TestDeliberateMCPEffectStagedInIntegration` |
| two proposers reading one path are served the same bytes | `engine.TestDeliberateProposersServedSameBytes` |
| a deliberate preset granting `read` with a participant outside the egress destinations is refused at load | `config.TestDeliberateFileEgress`, `config.TestDeliberateWebWithFile` |

## Budgets

| Clause | Test |
|---|---|
| each output bound is taken from the table, overridden by a quick profile, and clamped to the probe's bound | `config.TestDeliberateOutputBoundsDefaultsAndPrecedence`, `engine.TestDeliberateOutputBoundsClampedToProbe` |
| the integration request and its repair carry `integrator_max_output_tokens` | `engine.TestDeliberateOutputBoundsClampedToProbe`, `engine.TestDeliberateIntegrationRepaired` |
| a roster whose integration prompt cannot fit the integrator's bound is refused at submit with `error{code: "budget", budget: "context", participant, phase}` | `engine.TestDeliberateIntegrationOverContextRefused` |
| the projection lists each phase and includes the integration repair | `engine.TestDeliberateProjectionListsEveryPhase` |
| a critique dispatch that does not fit its recipient ends the turn `budget:context:<participant>`; one that would pass the turn total ends it `budget:turn` | `engine.TestDeliberateCritiqueOverContextEndsTurn`, `engine.TestDeliberateCritiqueOverTurnTotalEndsTurn` |
| the dispatch count for three proposers approved without revision is twelve, deliveries included | `acceptance.TestV8DeliberateTwelveDispatches` |
| no proposal is truncated for any recipient | `acceptance.TestV8DeliberateNoProposalTruncated` |

## Records and TUI

| Clause | Test |
|---|---|
| `deliberation` returns each proposal and critique once with its numbered label, one disposition per candidate with its round, and pages with `cursor` | `server.TestDeliberationRequest`, `journal.TestDeliberationItemsOrderAndPaging` |
| a later turn's requests contain no proposal, critique or disposition of an earlier turn | `acceptance.TestV8DeliberateLaterTurnCarriesNoDeliberation` |
| the chat tab shows no proposal or critique | `tui.TestChatShowsNoProposalOrCritique` |
| the drawer shows them under the unreviewed line while the turn runs | `tui.TestDrawerDeliberateSections`, `tui.TestDrawerDeliberationRefreshesWhileOpen` |
| the outcome banner strings are review mode's verbatim, followed by `integrated by <id> from <n> proposals` | `tui.TestDeliberateOutcomeLine`, `tui.TestDeliberateIntegratedLineNeedsCandidate` |
