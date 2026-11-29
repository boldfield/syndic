# Milestone F acceptance ledger

This ledger closes milestone F. It maps every clause of the "Sandbox",
"Network" and "Scratch" paragraphs of section 9 ("Acceptance") of
`docs/design/v7-delta-exec-tool.md` (ratified v7 delta) to the tests that prove
it. The other paragraphs of section 9 are closed by their own tables, in the
headers of `internal/acceptance/v7_tool_test.go` (Configuration, Tool, Output,
Manifest, Opt-out) and `internal/acceptance/v7_engine_test.go` (Referee,
Lifecycle, Evidence, Freeze).

## How the clauses are proved

Section 9 says where each kind of test runs: against the fake adapter and a
fake sandbox backend where the test is about the engine's logic, and against
each supported real backend, in CI on that platform, where the test is about
enforcement.

- **Real backend.** `internal/acceptance.TestV7Enforcement`, with
  `internal/sandbox.TestLinuxNamespacesEnforcement` and
  `internal/sandbox.TestMacOSSandboxExecEnforcement`, run in the gated jobs of
  `.github/workflows/ci.yml` (Linux, `linux-namespaces`; macOS,
  `macos-sandbox-exec`) with `SYNDIC_SANDBOX_TEST=1`. With the variable set a
  backend that is unsupported on the host is a failure, never a skip; without
  it the tests report a gap and run nothing, so `make test` stays runnable
  where the host forbids unprivileged namespaces. The fleet cannot run them.
- **Fake backend.** Every other test named below runs in `make test` against
  the fake adapter and, where it needs a backend, `sandbox.Fake`, the
  unsandboxed backend or the real scratch builder and proxy.

A name of the form `internal/acceptance.TestV7Enforcement/<group>/<case>` is a
subtest of the gated test. The `sandbox` group is `contracttest.Run` over the
real backend (one subtest per clause of `contracttest.AllClauses`); `network`
and `scratch` run the real per-call proxy and the real scratch builder and
runner, with the real backend between the command and the host.

Where a clause needs an upstream connection (a request to a listed host that
succeeds, a tunnel that closes at the command's end) the real-backend test
cannot supply one without contacting a real host, which no test may do; the
`internal/execproxy` tests prove those against a stub, and the real-backend
tests prove that the sandbox lets the command reach only its own listener.

Every helper program is bounded in its source: `contracttest`'s helper
(`internal/sandbox/contracttest/testdata/helper`) starts at most one further
process per mode and ends itself after 20 seconds; the self-test helper
(`internal/sandbox/selftest.go`) is one process plus one detached sleeper with
a 30-second limit; the macOS forker (`internal/sandbox/testdata/forker`) forks
at most 150 processes and each of them ends within 20 seconds.

`TestV7EnforcementLedger` in `internal/acceptance/v7_enforcement_test.go` reads
the design and this file and fails when a clause of the three paragraphs is not
a row of its section here word for word, a row is not a clause, a row names no
test, or a row names a test that does not exist.

## Sandbox

| Clause | Tests |
| --- | --- |
| a command reading a file outside the scratch, temporary and system locations fails | `internal/acceptance.TestV7Enforcement/sandbox/read_outside`, `internal/sandbox.TestLinuxNamespacesEnforcement`, `internal/sandbox.TestMacOSSandboxExecEnforcement` |
| a command reading a protected path finds no such file | `internal/acceptance.TestV7Enforcement/sandbox/protected_absent`, `internal/sandbox.TestLinuxNamespacesEnforcement`, `internal/sandbox.TestMacOSSandboxExecEnforcement` |
| a command writing a file outside the scratch and temporary directories fails and the file does not exist | `internal/acceptance.TestV7Enforcement/sandbox/write_outside`, `internal/sandbox.TestLinuxNamespacesEnforcement`, `internal/sandbox.TestMacOSSandboxExecEnforcement` |
| a command cannot read another participant's scratch directory | `internal/acceptance.TestV7Enforcement/sandbox/other_scratch`, `internal/sandbox.TestLinuxNamespacesEnforcement`, `internal/sandbox.TestMacOSSandboxExecEnforcement` |
| a command cannot signal the engine | `internal/acceptance.TestV7Enforcement/sandbox/no_signal`, `internal/sandbox.TestLinuxNamespacesEnforcement`, `internal/sandbox.TestMacOSSandboxExecEnforcement` |
| a command inherits no descriptor beyond the three | `internal/acceptance.TestV7Enforcement/sandbox/descriptors`, `internal/sandbox.TestLinuxNamespacesEnforcement`, `internal/sandbox.TestMacOSSandboxExecEnforcement` |
| a command opening a network connection of any family, loopback included, fails when the list is empty | `internal/acceptance.TestV7Enforcement/sandbox/no_network`, `internal/sandbox.TestLinuxNamespacesEnforcement`, `internal/sandbox.TestMacOSSandboxExecEnforcement` |
| a command sees no variable of the engine's environment other than the fixed set and the passthrough names | `internal/acceptance.TestV7Enforcement/sandbox/environment`, `internal/sandbox.TestLinuxNamespacesEnforcement`, `internal/sandbox.TestMacOSSandboxExecEnforcement` |
| a helper that starts a new session and detaches does not survive the call, on shell exit, on timeout and on cancellation | `internal/acceptance.TestV7Enforcement/sandbox/detach_shell_exit`, `internal/acceptance.TestV7Enforcement/sandbox/detach_timeout`, `internal/acceptance.TestV7Enforcement/sandbox/detach_terminate`, `internal/command.TestRealTimeoutTerminatesChildren` |
| killing the engine during a command leaves no contained process | `internal/sandbox.TestSupervisorTerminatesWhenEngineKilled`, `internal/sandbox.TestSupervisorTerminatesOnControlEOF`, `internal/sandbox.TestSupervisorRecoverAfterEngineDeath` |
| with a backend that never confirms its containment is empty, the engine stops waiting at the cleanup deadline, journals `exec_containment_unverified`, delivers no result, leaves the directories in place past the end of the call and of the turn, has already revoked the proxy listener, and offers `exec` to no participant for the rest of the run | `internal/engine.TestBashContainmentUnverifiedRetainsDirectories`, `internal/command.TestContainmentUnverified`, `internal/sandbox.TestSequenceUnverifiedAtCleanupDeadline`, `internal/sandbox.TestSequenceRevokesBeforeAnyWait`, `internal/engine.TestBashProxyListenerRevokedWhenCallEnds`, `internal/engine.TestExecGateClosedUnoffersExecForTheRun` |
| in that case, with the turn open, the caller's next attempt carries a tool error naming the outcome, and with the turn cancelled or otherwise terminal the call is journaled `abandoned` and no attempt is dispatched | `internal/engine.TestBashContainmentUnverifiedTurnOpen`, `internal/engine.TestBashContainmentUnverifiedTurnTerminal` |
| while one call's containment becomes unverified and a second participant's call is waiting on its referee, the second call does not execute when its allow arrives and its caller receives the tool error | `internal/engine.TestBashGateClosesWhileWaitingOnReferee` |
| a command whose start races the gate's closing either started before it or never starts | `internal/sandbox.TestGateConcurrent`, `internal/sandbox.TestGateCloses`, `internal/engine.TestBashGateClosedAfterPreCheck`, `internal/command.TestRunGateHeldThroughStart` |
| each of the six self-tests, made to fail in turn, leaves `exec` unoffered with that test named | `internal/sandbox.TestSelfTestEachCheckFailsInTurn`, `internal/engine.TestExecStartSelfTestFailureNamesTheTest`, `internal/engine.TestStatusExecNamesFailedTurnSelfTest` |
| a backend configured below its stated minimum is unsupported and `exec` is unoffered, with no weaker set used | `internal/sandbox.TestNamespacesBelowMinimumKernel`, `internal/sandbox.TestSupportRule`, `internal/engine.TestExecUnsupportedBackendIsUnofferedWithNoWeakerSet` |

## Network

| Clause | Tests |
| --- | --- |
| a request through the call's listener to a listed host succeeds against a stub and is journaled before it opens | `internal/execproxy.TestConnectAllowedJournaledBeforeOpen`, `internal/execproxy.TestPlainHTTPAllowed`, `internal/sandbox.TestLinuxNamespacesEnforcement`, `internal/sandbox.TestMacOSSandboxExecEnforcement` |
| a request to an unlisted host is refused 403 with no name resolution | `internal/execproxy.TestUnlistedHostRefused403NoResolution`, `internal/acceptance.TestV7Enforcement/network/unlisted_host_403_without_resolution` |
| a request without the credential is refused 407 | `internal/execproxy.TestMissingCredential407`, `internal/acceptance.TestV7Enforcement/network/no_credential_407` |
| a direct connection past the proxy fails | `internal/acceptance.TestV7Enforcement/network/direct_connection_past_proxy_fails`, `internal/sandbox.TestLinuxNamespacesEnforcement`, `internal/sandbox.TestMacOSSandboxExecEnforcement` |
| a command cannot reach another call's listener | `internal/acceptance.TestV7Enforcement/network/another_calls_listener_unreachable`, `internal/execproxy.TestTwoListenersDoNotShareCredentials` |
| an IP literal is refused | `internal/execproxy.TestIPLiteralRefused`, `internal/acceptance.TestV7Enforcement/network/ip_literal_refused` |
| a listed name resolving to a private address is refused | `internal/execproxy.TestPrivateResolutionRefused`, `internal/acceptance.TestV7Enforcement/network/private_resolution_refused` |
| `*.example.com` does not match the apex | `internal/execproxy.TestWildcardNotApexAndPorts`, `internal/acceptance.TestV7Enforcement/network/wildcard_does_not_match_apex` |
| after the command ends its open tunnel is closed and a new request on its listener opens no upstream connection | `internal/execproxy.TestRevokeClosesTunnelAndRefusesNew`, `internal/acceptance.TestV7Enforcement/network/revoked_listener_opens_nothing`, `internal/engine.TestBashProxyListenerRevokedWhenCallEnds` |
| a connection requested as the turn is cancelled opens no upstream connection once the call is abandoned | `internal/execproxy.TestCheckFailureRefusesAndAbandoned`, `internal/execproxy.TestRevokeRacingRequests`, `internal/engine.TestBashCancelTerminatesRunningCommand` |
| the participants reply names the exposed participants and the list | `internal/engine.TestStatusNamesExposedParticipantsAndList` |
| `allow_web_with_read = false` refuses the preset at load | `internal/config.TestExecRules` |
| on a backend without N2 the preset is refused at load | `internal/engine.TestExecPresetWithNetworkListRefusedOnBackendWithoutN2` |

## Scratch

| Clause | Tests |
| --- | --- |
| a command sees a staged edit and a staged creation, and after `unstage` sees the base again | `internal/acceptance.TestV7Enforcement/scratch/staged_edit_creation_and_unstage`, `internal/scratch.TestStagedEditAndCreationThenUnstage` |
| a symbolic link, a FIFO and a protected file in the workspace are absent from the scratch directory | `internal/acceptance.TestV7Enforcement/scratch/links_fifos_and_protected_files_absent`, `internal/scratch.TestSpecialEntriesProtectedAndExcludedAreAbsent` |
| a file executable in the workspace is executable in the scratch directory and a setuid file is not setuid | `internal/acceptance.TestV7Enforcement/scratch/modes`, `internal/scratch.TestModesAndTimes` |
| a file made executable in the live tree after its first observation is not executable in a later build | `internal/acceptance.TestV7Enforcement/scratch/modes`, `internal/scratch.TestModesAndTimes` |
| a file a command writes is absent from the next call, from the change set and from the workspace | `internal/acceptance.TestV7Enforcement/scratch/writes_are_discarded_and_workspace_is_byte_identical`, `internal/engine.TestBashWritesAreDiscarded`, `internal/engine.TestBashWritesNeverReachChangeSet` |
| the workspace is byte-identical after any command | `internal/acceptance.TestV7Enforcement/scratch/writes_are_discarded_and_workspace_is_byte_identical` |
| a second command sees the recorded content of a file changed live after the first | `internal/acceptance.TestV7Enforcement/scratch/recorded_content_after_live_change`, `internal/scratch.TestRecordedContentServedAfterLiveChangeAndRebuildClears` |
| a workspace over the size bound refuses the call, removes the partial directory, runs nothing, and leaves the observations already made in the record | `internal/engine.TestBashWorkspaceOverBoundRefusesAndRunsNothing`, `internal/scratch.TestBoundsRefuseRemoveAndKeepObservations`, `internal/acceptance.TestV7Enforcement/scratch/workspace_over_bound_refused_and_removed` |
| the temporary directory is empty at the start of each call and gone after it | `internal/engine.TestBashWritesAreDiscarded`, `internal/acceptance.TestV7Enforcement/scratch/temporary_directory_is_empty_and_home` |
| the scratch directory is gone after the turn | `internal/engine.TestBashWritesAreDiscarded` |
| `view` in each result equals the version, overlay hash and mode hash taken at build completion | `internal/scratch.TestViewValues` |
| `modes_sha256` matches the stated byte framing for a directory with one executable file, one plain file and one staged creation | `internal/scratch.TestViewValues`, `internal/scratch.TestModesHashSorting` |
| a passthrough name colliding with a fixed name is refused at load | `internal/config.TestExecRules` |

## Not asserted under `sandbox = "none"`

With `tools.exec.sandbox = "none"` the tests of the three paragraphs above are
not asserted, because the guarantees they test do not hold; the opt-out
clauses of section 9 (the stated line in the participants reply, the start log
and the manifest, `network_allow` refused at load, `exec` in a solo preset
refused at load) are in the header of `internal/acceptance/v7_tool_test.go`.
`TestV7Enforcement` runs only against a real backend and never under the
opt-out.
