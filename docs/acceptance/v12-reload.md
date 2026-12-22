# V12 reload acceptance ledger

This ledger records which tests prove each acceptance line of section 8 of the v12 delta
(`docs/design/v12-delta-reload.md`): its 45 lines, in order, followed by the first line of
section 7 (the lines that say what the delta does not add). Each row quotes a line and names, as
`package.TestName` with the package's directory, the tests that prove it; a line split across
tasks names each test. `internal/acceptance.TestV12ReloadLedger` fails if a line has no row, if a
row does not quote its line verbatim and in order, or if a named test does not exist. Every test
runs against the fake adapter, an `httptest` server, a journal in a temporary directory or a pure
function; none contacts a real endpoint or needs a credential. The tests of `cmd/syndicd` that
start the daemon run it as a real process (a test build of the binary) and bound it with a
deadline; on failure each ends what it started and nothing else. Every process group such a test
causes to exist is owned by the test from the moment it starts, and the test's cleanup ends it
within the test's bound whether or not the daemon is still alive: the daemon's group, with the
supervisors of its commands and servers in it; the check child's group; each command's and each
server's group, which a supervisor starts and is no child of the daemon's; and the group or
session of any child of theirs. With the daemon alive, cleanup stops the daemon's group and, once
the kernel reports the daemon stopped, so that no member of the group can start or reap a child,
kills every group led by a child the process table lists as a member's own (while the member is
stopped, no recycled identifier), a check child's and a command's or server's among them, then
the daemon's group, and waits for each, failing the test with the identifiers of any still live
at the bound. No record a child writes is consulted, so a check that has not yet recorded itself
is ended too; `TestReloadEndingTheDaemonEndsTheGroupOfACheckThatRecordedNothing` shows this end
on a check that records nothing, with a grandchild holding its pipes, and
`TestReloadEndingTheDaemonEndsTheGroupOfACommandItIsRunning` on a command, a grandchild of the
daemon through its supervisor. A daemon that exited unexpectedly, reaped or not, has left any
child of its reparented, where the process table lists it as no descendant of the daemon's, and a
group kill of the daemon has taken the supervisor that would have ended its command with it; such
a child is ended through the hold the test has on it: every child a daemon starts for a test
connects to the test's registry socket in the record directory as its first act, before any
record, names its role and identifiers, and kills its own group when the connection ends (a child
that does not lead its group ends only itself); a command, which becomes another program, starts
a holder in its group that holds the connection for it and exits when the command's image has
exited; and the test ends a child by closing the connection, so no identifier that might since
have been reused is signalled. A child that finds no registry, its test being over, exits at
once. The registry owns every connection from the moment it is accepted, before the child's hello
is read, so a child still registering is ended too; after the registry closes no connection is
listed, one accepted as it closed is closed instead; the end delists an entry as it closes the
connection, so it never returns with the entry listed, and fails the test with the identifiers of
a group still live at the bound; and the close waits, within the test's bound, for every accepted
connection's hold to finish. `TestReloadEndingADaemonAlreadyGoneEndsTheCheckItLeftBehind` shows
the end on a check whose daemon was killed and reaped while the check waited,
`TestReloadEndingADaemonAlreadyGoneEndsTheCommandItLeftBehind` on a command running when the
daemon's group, its supervisor in it, was killed and reaped,
`TestReloadEndingADaemonAlreadyGoneEndsTheServersChildItLeftBehind` on a local server's run
instance and the child it started in a session of its own when the daemon's group was killed and
reaped, `TestReloadEndingADaemonGoneWhileItsCheckRegistersEndsTheCheck` the end on a check whose
daemon was killed and reaped while the check's registration was held between its acceptance and
the reading of its hello, `TestReloadACheckAcceptedAsTheRegistryClosesIsEnded` the end of a
connection accepted just before the close whose hello arrives after it, and
`TestReloadACheckWithNoTestToHoldItExitsAtOnce` the exit of a check with no test to hold it. No
test stands a long sleep in for a running command: the command the tests run is the linger
fixture, which the test owns and never releases.

K-12 added, in `cmd/syndicd`, `TestReloadRefusalsLeaveTheRunUnchanged`,
`TestReloadBusyWithAnOpenTurnLeavesTheRunUnchanged`, `TestReloadExecutableChangedDuringTheCheckLeavesTheRunUnchanged`,
`TestReloadCheckChildFailuresLeaveTheRunUnchanged`, `TestReloadDuringStartTimeProbingIsRefusedProbingByARealDaemon`,
`TestReloadBusyWithADeliveryLeavesTheRunUnchanged`, `TestReloadBusyWithAnApplyLeavesTheRunUnchanged`,
`TestReloadTwoRequestsAtOnceStopAndStartOnce`, `TestReloadForcedHoldsAreListedByTheNewRun`,
`TestNoReloadOnASignalAndNoFileWatcher`, `TestReloadCLIAgainstTheWindow`,
`TestReloadCheckProbeFailOnThePlatformBackend`,
`TestReloadEndingTheDaemonEndsTheGroupOfACheckThatRecordedNothing`,
`TestReloadEndingTheDaemonEndsTheGroupOfACommandItIsRunning`,
`TestReloadEndingADaemonAlreadyGoneEndsTheCheckItLeftBehind`,
`TestReloadEndingADaemonAlreadyGoneEndsTheCommandItLeftBehind`,
`TestReloadEndingADaemonAlreadyGoneEndsTheServersChildItLeftBehind`,
`TestReloadEndingADaemonGoneWhileItsCheckRegistersEndsTheCheck`,
`TestReloadACheckAcceptedAsTheRegistryClosesIsEnded` and
`TestReloadACheckWithNoTestToHoldItExitsAtOnce`. They show every refusal
with a real daemon and the real check child, the run shown unchanged after each; the holds a forced
reload leaves; the CLI against the window and a failed start; and the two lines of section 7 that a
test can show. `TestReloadMarkCommittedAfterTheCheckRefusesTheNewStart` was extended: it stages
effects and a hold at the stop gate, before the new image starts, and ends with a manual start.
`internal/tui.TestReloadAgainstAnEngineWithoutTheRequest` was extended: it asserts that the view
shows the line of section 6, `this engine cannot reload; restart it by hand`, for `/reload` and
`/reload force`, and nothing of the engine's own error. The `internal/tui` tests of the strip fire
the observation deadline through the tick the App armed, which the test's rig records in place of
the clock (`App.tick`), and assert that it was armed for 15 seconds, the 15 seconds of the Clients
line, and that its message is the current deadline's; `TestReloadSecondTUIOnTheStoppingEvent` and
`TestReloadProbingThenGoneReachesNotConfirmed` so show the 15 seconds. The check's deadline is
reached through `engine.Options.ReloadCheckAfter`, a timer the daemon never sets, so no test waits
10 seconds. K-12 changed no behaviour.

Lines not covered, and lines that fail:

- Not covered: no test shows that nothing reloads on a timer, which no test can; the other five lines
  of section 7 state what no request does and have no row. For a signal and for a file watcher the
  first line of section 7 is shown by `TestNoReloadOnASignalAndNoFileWatcher`. Line 6 is shown on
  the platform's own backend (`linux-namespaces` on Linux, `macos-sandbox-exec` on macOS), its
  mechanism present and its support probe failing on a configured read-only location it cannot
  place, by `TestReloadCheckProbeFailOnThePlatformBackend`, which the macOS CI job runs with the
  other `TestReload` tests; `TestCheckProbeFail` shows the same with the fake backend.
- Every refusal is shown against a real daemon, the run unchanged afterwards: `roster_invalid`,
  `no_executable`, `executable_changed`, `check_not_started`, `check_output`, `check_error`,
  `check_timeout`, `probing`, and `busy` with an open turn, a reload, a delivery and an apply. Busy
  with an apply is shown at file writing only; at an apply-time listing and at an effect dispatch it
  is shown at engine level (`internal/engine`).
- Failing: none.

Notes on rows: line 38's marks are the `mcp_provenance` rows `file_holding` and
`state_file_holding`, which `TestReloadKeepsMCPState` compares before and after the reload.
A roster that drops `workspace` from a marked server (line 5) is refused as one that drops
`file_egress` is: a mark makes the server file-holding whatever the roster says, so the case
`journal mark with file_egress dropped` has a roster with neither key.

| Line | Tests |
| --- | --- |
| On a valid roster it prints the two lines with the right hash and exits 0. With no engine running, the roster, the lock file, the journal's main file and every file outside the journal's directory are byte for byte as they were, and no temporary file of the backend probe remains. It succeeds while an engine holds the lock; then the comparison is of what the check itself changed, since the engine may write. | `cmd/syndicd.TestCheckValidRosterChangesNothing`; `cmd/syndicd.TestCheckRunByHandLeavesNoProbeFile`; `cmd/syndicd.TestCheckSucceedsWhileAnEngineHoldsTheLock`; `cmd/syndicd.TestCheckBesideEngine` |
| Marks: a mark committed and still in the write-ahead log is seen; with a commit forced between the two queries, the two sets are from one snapshot; a journal file that is present but unreadable, or of a schema that does not hold the marks, exits 2 and is never read as no marks; the read runs no migration (a journal of an older schema is byte for byte unchanged). | `internal/journal.TestReadMCPMarksReadOnlySeesMarksInTheWriteAheadLog`; `internal/journal.TestReadMCPMarksReadOnlyIsOneSnapshot`; `internal/journal.TestReadMCPMarksReadOnlyUnreadableOrWrongSchemaIsAnError`; `internal/journal.TestReadMCPMarksReadOnlyDoesNotMigrate`; `cmd/syndicd.TestCheckFailuresThatAreNotRefusalsExitTwo` |
| Sidecars: a journal closed cleanly in write-ahead-log mode with both sidecar files absent is read correctly, and the check creates at most those two files; marks committed and still in the write-ahead log with the shared-memory file absent are seen; with the journal's directory made unwritable so that a sidecar can be neither opened nor created, the check exits 2 and never reports no marks. In each, the journal's main file is byte for byte unchanged, the write-ahead log holds no frame the check wrote, and no checkpoint ran. | `internal/journal.TestReadMCPMarksReadOnlySidecars`; `cmd/syndicd.TestCheckFailuresThatAreNotRefusalsExitTwo` |
| The check killed while the backend support probe's temporary files exist: after the engine has reaped it, none of them remains. | `internal/reload.TestKilledCheckLeavesNoTemporaryFile`; `cmd/syndicd.TestCheckKilledDuringTheSupportProbeLeavesOnlyFilesTheCallerCanRemove`; `cmd/syndicd.TestCheckDeadlineBoundsTheSupportProbe`; `internal/reload.TestCancelKillsTheGroupAndReaps` |
| It exits 1 with the start's own lines, sorted, for: a TOML syntax error; an unknown key; a preset naming an unknown participant; a role-eligibility refusal; a `web` grant on an endpoint with no `referee_model`; a roster that drops `workspace` or `file_egress` from a server the journal marks (v9 section 8); a non-empty `network_allow` on a backend without the capability; a participant on a route this build does not serve; `bytes_per_token = inf` on a participant; `tokens_per_byte_max = inf` on an endpoint. For each, a start with the same roster and journal refuses with the same lines. | `cmd/syndicd.TestCheckAndAStartRefuseEachListedRosterWithTheSameLines`; `internal/engine.TestAcceptanceRefusalsAreReturnedByTheCheckAndAStart`; `internal/config.TestValidateRefusesInfiniteNumbers`; `internal/config.TestEveryRosterFloatIsRefusedWhenInfinite`; `internal/engine.TestStartRefusesNonFiniteRosterNumbers` |
| On each supported platform, a backend whose mechanism exists but whose support probe fails, with a non-empty `network_allow` and without one: the check and a start give the same result in each case. | `cmd/syndicd.TestCheckProbeFail`; `cmd/syndicd.TestReloadCheckProbeFailOnThePlatformBackend` |
| A referee identity whose adapter cannot be built: the check passes and a start succeeds, degraded as today. | `cmd/syndicd.TestCheckRefereeUnbuilt`; `internal/engine.TestAcceptanceRefereeAdapterThatCannotBeBuiltIsNotARefusal` |
| More than 64 refusals: 63 lines and the `… <m> more` line; a refusal containing a control character and one longer than 512 bytes with a multi-byte character at the cut are printed as section 2 says. | `internal/engine.TestCheckRefusalLinesCapAtSixtyFour`; `internal/engine.TestCheckRefusalLinesSanitizeSortAndCut` |
| Two runs on the same invalid roster print identical bytes. | `cmd/syndicd.TestCheckAndAStartRefuseEachListedRosterWithTheSameLines` |
| A roster whose only fault is a secret reference that does not resolve passes the check, and a start accepts it. | `cmd/syndicd.TestCheckSecretRef` |
| One test enumerates every refusal the acceptance phase can return and asserts each is returned by both the check and a start; another asserts that a start returns no refusal of the roster after that phase. | `internal/engine.TestAcceptanceRefusalsAreReturnedByTheCheckAndAStart`; `internal/engine.TestStartReturnsNoRefusalOfTheRosterAfterThePhase`; `cmd/syndicd.TestCheckAndAStartRefuseEachListedRosterWithTheSameLines` |
| R6: the file replaced between the two reads the current start performs yields a manifest whose `roster_file_sha256` is the hash of the roster actually parsed. | `internal/engine.TestStartReadsTheRosterOnce`; `internal/engine.TestStartManifestHashesTheRosterParsed` |
| Invalid roster on disk: `roster_invalid` with the lines; the run identifier, the manifest hash and the journal's event count are unchanged; a `submit` afterwards runs under the old roster. | `cmd/syndicd.TestReloadRefusalsLeaveTheRunUnchanged`; `internal/engine.TestReloadRefusedByTheCheckLeavesTheRunUnchanged` |
| Valid edited roster, nothing open: `reload_accepted`; `engine_stopping` carries the `reload_id`; the next `engine_started` and `hello` carry it, with a new run identifier and a manifest of the new roster; the process identifier is the same; a subscriber reconnecting from its last `seq` sees both events in order. | `cmd/syndicd.TestReloadReplacesTheImageUnderTheLock`; `internal/engine.TestReloadAcceptedWhenNothingIsOpen` |
| Unchanged file: accepted, new run identifier, same roster hash. | `cmd/syndicd.TestReloadReplacesTheImageUnderTheLock`; `internal/engine.TestReloadAcceptedWhenNothingIsOpen` |
| A turn open in each of `selecting`, an author attempt in flight, and waiting between retries: `busy` with the turn's identifier; the turn completes normally afterwards. | `internal/engine.TestReloadBusyWhileATurnIsOpen`; `cmd/syndicd.TestReloadBusyWithAnOpenTurnLeavesTheRunUnchanged` |
| `force` with a turn open: the turn ends `incomplete` `engine_stop` through the terminal path, no terminal delivery is sent, holds are recorded as a graceful stop records them and the new run lists them. `force` with a turn waiting between retries records no hold. | `internal/engine.TestReloadForceEndsTheOpenTurnAsAStopDoes`; `internal/engine.TestReloadForceWithAWaitingRetryRecordsNoHold`; `cmd/syndicd.TestReloadForcedHoldsAreListedByTheNewRun` |
| A delivery of an earlier turn in flight: `busy` with `delivery` without `force`; with `force` it is ended as a stop ends it. | `internal/engine.TestReloadWithADeliveryInFlight`; `internal/engine.TestReloadBusyWithADeliveryAfterARecipientWasNotSent`; `internal/engine.TestReloadForceEndsADeliveryAfterARecipientWasNotSent`; `cmd/syndicd.TestReloadBusyWithADeliveryLeavesTheRunUnchanged` |
| During an apply, with and without `force`, at file writing, at an apply-time listing and at an effect dispatch: `busy` with `apply`; the apply completes; no apply is admitted after admission of a reload. | `internal/engine.TestReloadDuringAnApplyAtFileWriting`; `internal/engine.TestReloadDuringAnApplyAtListingAndEffectDispatch`; `internal/engine.TestReloadDecidedAsAnApplyCompletes`; `cmd/syndicd.TestReloadBusyWithAnApplyLeavesTheRunUnchanged` |
| Admission: an unforced reload never commits while a turn is open; after the commit no new turn is created, and a repeated submission still receives its stored reply. | `internal/engine.TestReloadAfterTheCommitReplaysAStoredReplyAndAdmitsNoTurn`; `internal/engine.TestReloadBusyWhileATurnIsOpen`; `internal/engine.TestReloadDecidedAsATurnCompletes` |
| Two `reload` requests at once: exactly one stop and one start happen; the other request is refused `busy` or `stopping`. | `internal/engine.TestTwoReloadsAtOnce`; `cmd/syndicd.TestReloadTwoRequestsAtOnceStopAndStartOnce` |
| During start-time probing: `probing`. | `internal/engine.TestReloadDuringStartTimeProbingIsRefusedProbing`; `cmd/syndicd.TestReloadDuringStartTimeProbingIsRefusedProbingByARealDaemon` |
| The requesting client disconnects before `reload_accepted` is written: the reload completes. | `cmd/syndicd.TestReloadCompletesWhenTheRequestingClientDisconnects`; `internal/engine.TestReloadCompletesWhenTheCallerGoesAfterAdmission` |
| Executable removed before the request: `reload_unavailable` with `no_executable`, run unchanged. Replaced between step 3 and admission: `executable_changed`. Replaced after admission by another valid build: that build starts and the reload is confirmed. | `internal/reload.TestNoExecutable`; `cmd/syndicd.TestReloadRefusalsLeaveTheRunUnchanged`; `internal/engine.TestReloadRefusedWhenTheExecutableChangedBeforeAdmission`; `cmd/syndicd.TestReloadExecutableChangedDuringTheCheckLeavesTheRunUnchanged`; `cmd/syndicd.TestReloadStartsTheBuildThatReplacedTheExecutable` |
| A `submit` sent while the check child runs is admitted and its turn runs; the lifecycle lock is not held during the check. | `internal/engine.TestSubmitDuringTheCheckIsAdmitted`; `cmd/syndicd.TestReloadMarkCommittedAfterTheCheckRefusesTheNewStart` |
| A binary without `-check`: `reload_unavailable`. A check exiting 0 with malformed output, exiting 1 with a line count that does not match, printing another first line, or writing more than the caps: `reload_unavailable`, the group killed, nothing of its output in the reply. | `internal/reload.TestOtherwiseADetailWord`; `internal/reload.TestOversizedOutputKillsTheGroup`; `internal/reload.TestStderrAtItsCapIsNotExcessAndIsNeverReturned`; `internal/reload.TestImageWithoutTheTrampolineDoesNotStartNormally`; `internal/server.TestReloadIsAnsweredByTheEngine`; `internal/engine.TestReloadRefusedByTheCheckLeavesTheRunUnchanged`; `cmd/syndicd.TestReloadCheckChildFailuresLeaveTheRunUnchanged` |
| A check that does not return in 10 seconds, with a grandchild holding its pipes open: `reload_unavailable`, the whole group gone. | `internal/reload.TestDeadlineKillsTheWholeGroupWithAGrandchildHoldingThePipes`; `internal/reload.TestKilledCheckLeavesNoTemporaryFile`; `internal/engine.TestReloadRefusedByTheCheckLeavesTheRunUnchanged`; `cmd/syndicd.TestReloadCheckChildFailuresLeaveTheRunUnchanged` |
| The child inherits no descriptor but its three. | `internal/reload.TestChildGetsArgumentsDirectoryEnvironmentAndOnlyItsThreeDescriptors`; `internal/reload.TestDescriptorOpenedJustBeforeTheStartDoesNotReachTheChild`; `cmd/syndicd.TestReloadChildrenOfTheNewRunDoNotHoldTheLock` |
| `SIGTERM` during the check: the request is answered `stopping`, the child's group is killed, the engine stops and exits, no new run starts. | `cmd/syndicd.TestReloadSignalDuringTheCheckAnswersStopping`; `internal/engine.TestReloadStopSignalDuringTheCheck` |
| `SIGTERM` after admission, during the stop: the stop completes, the process exits, no new run starts; a second signal exits at once. | `cmd/syndicd.TestReloadSignalAfterAdmissionCancelsTheReplacement`; `cmd/syndicd.TestReloadSecondSignalAfterAdmissionExitsAtOnce`; `cmd/syndicd.TestReloadSignalAtTheReplacementCancelsIt`; `cmd/syndicd.TestReloadSignalWhileTheReplacementIsHeldCancelsIt` |
| Across a reload the lock is held at every instant: a second `syndicd` and a `syndic probe` started in a loop throughout never acquire it. | `cmd/syndicd.TestReloadReplacesTheImageUnderTheLock`; `cmd/syndicd.TestReloadAfterAnAbsentLockDescriptorKeepsTheLockThroughTheListing` |
| After a reload the new image holds exactly the three standard descriptors and the lock from the old one; the socket file was absent between the two listeners; the holder record names the same process identifier and a later start time; the two environment additions are absent from a command the new run executes. | `cmd/syndicd.TestReloadReplacesTheImageUnderTheLock`; `cmd/syndicd.TestReloadChildrenOfTheNewRunDoNotHoldTheLock`; `cmd/syndicd.TestReloadClosesClientsAndListenerOnlyOnceEngineWorkHasEnded`; `cmd/syndicd.TestReloadReplacementInheritsNoOtherDescriptor`; `cmd/syndicd.TestReloadReplaceImageHandsTheLockOn`; `cmd/syndicd.TestReloadTakeHandoffRemovesBothAdditions` |
| A new image started with a descriptor number that is not the lock file acquires the lock in the ordinary way. One started with a descriptor that is the lock file but does not hold the lock, while another engine holds it, exits as a second engine does. In both, the environment additions are gone. | `cmd/syndicd.TestReloadNewImageThatCannotAdoptTheLockAcquiresItOrExits`; `cmd/syndicd.TestReloadAdoptionFallsBackToAnOrdinaryAcquisition` |
| A command and a local MCP server started by the new run do not hold the lock's descriptor; a second reload after the first works; and when the reloaded engine later exits while such a child survives it, the lock is free. | `cmd/syndicd.TestReloadChildrenOfTheNewRunDoNotHoldTheLock` |
| The replacement fails (the executable is removed after admission): the process releases the lock, exits non-zero with the reason, and a manual start succeeds. | `cmd/syndicd.TestReloadWhoseReplacementFailsReleasesTheLock` |
| A forced reload with a command running does not replace the image before the command's outcome is journaled. A reload with only an MCP run instance alive leaves no process of it behind, and the new run lists that server normally. Containment left unverified at the stop is journaled, the image is replaced, and the next start recovers it before reuse. | `cmd/syndicd.TestReloadForcedJournalsARunningCommandFirst`; `cmd/syndicd.TestReloadWithAnMCPRunInstanceLeavesNoProcess`; `cmd/syndicd.TestReloadUnverifiedContainmentIsRecoveredByTheNewStart` |
| v10: a health check in flight is cancelled; a cooldown and a suspension in force before the reload are in force after it; trial ownership is cleared as recovery clears it. | `cmd/syndicd.TestReloadKeepsHealth` |
| v9: marks, provenance and persistent server state are unchanged across a reload. | `cmd/syndicd.TestReloadKeepsMCPState` |
| The roster edited during the stop to another valid roster: the new run is governed by it, and the CLI prints the line saying the file changed after the check. | `cmd/syndicd.TestReloadRosterEditedDuringTheStop`; `cmd/syndic.TestReloadPrintsChangedFileLine`; `cmd/syndicd.TestReloadCLIAgainstTheWindow` |
| The roster edited during the stop to an invalid one: the process exits non-zero with the refusal, the CLI reports `restart not confirmed` with no engine answering, and a manual start after the file is fixed succeeds with no effect repeated and no hold lost. | `cmd/syndicd.TestReloadRosterEditedDuringTheStop`; `cmd/syndic.TestReloadNoEngineAnsweringExits3`; `cmd/syndicd.TestReloadCLIAgainstTheWindow` |
| A start that fails after `run_opened` (a test hook): the same, and the next start abandons that run. | `cmd/syndicd.TestReloadStartFailingAfterRunOpenedIsAbandonedByTheNext`; `cmd/syndicd.TestReloadCLIAgainstTheWindow` |
| A mark committed after the check's snapshot and before admission, the file unchanged: the new start refuses the roster, the process exits non-zero, nothing falls back, and clients report only that the restart is not confirmed. | `cmd/syndicd.TestReloadMarkCommittedAfterTheCheckRefusesTheNewStart`; `cmd/syndic.TestReloadNoEngineAnsweringExits3` |
| A start made to fail in hold loading, and one in apply recovery, after `engine_started` is journaled, with a client polling `hello` throughout: no `hello` reports `started`, and the CLI does not exit 0. | `cmd/syndicd.TestReloadStartFailingAfterEngineStartedNeverReportsStarted`; `cmd/syndicd.TestReloadCLIAgainstTheWindow`; `cmd/syndic.TestReloadConfirmedAtStartedNotWhileProbing` |
| The CLI does not report success while the new engine answers `probing`; it reports success at `started`; with probing held past the wait it exits 3 naming probing; an engine answering without the `reload_id` is not reported as the reload. | `cmd/syndic.TestReloadConfirmedAtStartedNotWhileProbing`; `cmd/syndic.TestReloadProbingHeldPastWaitExits3NamingProbing`; `cmd/syndic.TestReloadAnotherStartIsNotTheReload`; `internal/client.TestClassifyReloadHello` |
| TUI: refused shows the lines; accepted shows `engine: reloading`, then `engine: reloading (probing)`, reconnects, and the banner clears; a second TUI shows the same on the event; with no engine after 15 seconds it shows `engine: restart not confirmed`; against an engine without the request it shows the line of section 6. | `internal/tui.TestReloadRefusedShowsEveryLineInOrderAsSafeText`; `internal/tui.TestReloadAcceptedStripStates`; `internal/tui.TestReloadSecondTUIOnTheStoppingEvent`; `internal/tui.TestReloadProbingThenGoneReachesNotConfirmed`; `internal/tui.TestReloadAgainstAnEngineWithoutTheRequest` |
| No file watcher, no reload on a signal, no reload on a timer. | `cmd/syndicd.TestNoReloadOnASignalAndNoFileWatcher`; `internal/acceptance.TestRoster_FileChanged`; `internal/engine.TestStopOnASignalReportsNoReload` |
