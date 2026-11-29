package acceptance

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Acceptance of the "Referee", "Lifecycle", "Evidence" and "Freeze"
// paragraphs of section 9 of docs/design/v7-delta-exec-tool.md.
//
// Each clause is proved by the test the table names, in the package named.
// Those tests run the real engine against the fake adapter and the fake
// sandbox backend; none contacts a model endpoint, a remote host or an MCP
// server. TestV7EngineClauseTable fails when a named test does not exist, so
// the table cannot rot.
//
//	Paragraph   Clause                                                         Test
//	Referee     first request matches the command template, no output/file     referee.TestCommandFirstRequestGolden
//	Referee     ... and contains no output and no file content                 referee.TestCommandFirstRequestHasNoOutputOrFileContent
//	Referee     ... the payload has no other field                             referee.TestCommandPayloadFieldSetPinned
//	Referee     read step accepted, served from record and overlay; next request engine.TestCommandRefereeReadStep
//	Referee     read of a path not in the record: not found, no observation    engine.TestCommandRefereeReadStep
//	Referee     snapshot_version unchanged by any referee read                 engine.TestCommandRefereeReadStep
//	Referee     read of a protected path refused                               engine.TestCommandRefereeReadStep
//	Referee     each read is journaled under its decision                      engine.TestCommandRefereeReadStep
//	Referee     seventh read answered with a tool error; no definitions after  engine.TestCommandRefereeReadBound
//	Referee     ... the bound as the roster configures it                      engine.TestCommandRefereeMaxReadsIsConfigured
//	Referee     reservation over the rendered request; failure: budget:turn    engine.TestCommandRefereeReservationFailureEndsBudgetTurn
//	Referee     deny, timeout, adapter error, malformed, cut-off, wrong status engine.TestCommandRefereeDenies
//	Referee     ... each yields a tool error to the caller and runs nothing    engine.TestBashRefereeDenyYieldsToolErrorAndRunsNothing
//	Referee     a late referee allow runs nothing                              engine.TestCommandRefereeLateAllowRunsNothing
//	Referee     a referee attempt's deadline passing yields a deny (timeout)   engine.TestBashRefereeAttemptDeadlinePassingDenies
//	Lifecycle   cancelled turn terminates the command, abandoned, no result    engine.TestBashCancelTerminatesRunningCommand
//	Lifecycle   the turn deadline does the same                                engine.TestBashTurnDeadlineTerminatesRunningCommand
//	Lifecycle   calling attempt's deadline does not terminate the command      engine.TestBashAttemptDeadlineDoesNotTerminateCommand
//	Lifecycle   budget exhausted: command finishes, next reservation ends turn engine.TestBashBudgetExhaustionDoesNotTerminateCommand
//	Lifecycle   recovery reruns nothing, terminates a survivor first           engine.TestBashRecoveryTerminatesSurvivorBeforeRemovingDirectory
//	Lifecycle   recovery unverified: directory left, exec not offered          engine.TestBashRecoveryUnverifiedLeavesDirectory
//	Lifecycle   ... no continuation is dispatched to any caller            engine.TestBashRecoveryUnverifiedLeavesDirectory
//	Lifecycle   ... a backend that cannot find leftovers is unverified         engine.TestBashRecoveryWithoutRecovererIsUnverified
//	Lifecycle   recovery adds no outcome to a call the gate refused            engine.TestBashRecoveryLeavesGateRefusedCall
//	Evidence    author's result reaches every reviewer verbatim                engine.TestBashAuthorResultIsEvidenceAndTurnTainted
//	Evidence    changing the author's result changes the candidate hash        engine.TestBashAuthorResultBindsCandidateHash
//	Evidence    reviewer's result reaches no other unless cited                engine.TestBashReviewerResultReachesOthersOnlyWhenCited
//	Evidence    a turn with exec is file-tainted                               engine.TestBashAuthorResultIsEvidenceAndTurnTainted
//	Evidence    web_fetch with 16 bytes of earlier output refused; same step   engine.TestBashOutputCanaryRefusesWebFetch
//	Evidence    ... a fetch by another role while the command's result is exposed engine.TestBashOutputCanaryRefusesConcurrentFetchOfOtherRole
//	Evidence    non-UTF-8 output: raw and rendered 16-byte URLs refused        engine.TestCommandOutputCanaryBothForms
//	Evidence    the same bytes sent through the proxy are not inspected        execproxy.TestPlainHTTPCarryingCommandOutputNotInspected
//	Freeze      reviewer's first bash call: snapshot_hash unchanged            engine.TestBashReviewerFreeze
//	Freeze      ... higher snapshot_version, same overlay_sha256               engine.TestBashReviewerFreeze
//	Freeze      ... observations recorded on that reviewer's verdict           engine.TestBashReviewerFreeze
//	Freeze      a file the reviewer's command wrote reaches no one else        engine.TestBashRevisionRounds

// v7EngineClauses lists the tests of the table above, as <package>.<Test>.
var v7EngineClauses = []string{
	"referee.TestCommandFirstRequestGolden",
	"referee.TestCommandFirstRequestHasNoOutputOrFileContent",
	"referee.TestCommandPayloadFieldSetPinned",
	"engine.TestCommandRefereeReadStep",
	"engine.TestCommandRefereeReadBound",
	"engine.TestCommandRefereeMaxReadsIsConfigured",
	"engine.TestCommandRefereeReservationFailureEndsBudgetTurn",
	"engine.TestCommandRefereeDenies",
	"engine.TestBashRefereeDenyYieldsToolErrorAndRunsNothing",
	"engine.TestBashRefereeAttemptDeadlinePassingDenies",
	"engine.TestCommandRefereeLateAllowRunsNothing",
	"engine.TestBashCancelTerminatesRunningCommand",
	"engine.TestBashTurnDeadlineTerminatesRunningCommand",
	"engine.TestBashAttemptDeadlineDoesNotTerminateCommand",
	"engine.TestBashBudgetExhaustionDoesNotTerminateCommand",
	"engine.TestBashRecoveryTerminatesSurvivorBeforeRemovingDirectory",
	"engine.TestBashRecoveryUnverifiedLeavesDirectory",
	"engine.TestBashRecoveryWithoutRecovererIsUnverified",
	"engine.TestBashRecoveryLeavesGateRefusedCall",
	"engine.TestBashAuthorResultIsEvidenceAndTurnTainted",
	"engine.TestBashAuthorResultBindsCandidateHash",
	"engine.TestBashReviewerResultReachesOthersOnlyWhenCited",
	"engine.TestBashOutputCanaryRefusesWebFetch",
	"engine.TestBashOutputCanaryRefusesConcurrentFetchOfOtherRole",
	"engine.TestCommandOutputCanaryBothForms",
	"execproxy.TestPlainHTTPCarryingCommandOutputNotInspected",
	"engine.TestBashReviewerFreeze",
	"engine.TestBashRevisionRounds",
}

// Every test the table names exists, and the header's table names the same
// set, so that neither can drift from the other.
func TestV7EngineClauseTable(t *testing.T) {
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	root, err := moduleRoot(wd)
	if err != nil {
		t.Fatal(err)
	}
	src, err := os.ReadFile("v7_engine_test.go")
	if err != nil {
		t.Fatal(err)
	}
	var doc strings.Builder
	for _, line := range strings.Split(string(src), "\n") {
		if strings.HasPrefix(line, "//") {
			doc.WriteString(line + "\n")
		}
	}
	tests := map[string]map[string]bool{}
	for _, ref := range v7EngineClauses {
		pkg, name, ok := strings.Cut(ref, ".")
		if !ok {
			t.Fatalf("malformed reference %q", ref)
		}
		if tests[pkg] == nil {
			files, err := parseFiles(filepath.Join(root, "internal", pkg), "*_test.go")
			if err != nil {
				t.Fatalf("package %s: %v", pkg, err)
			}
			tests[pkg] = testFuncs(files)
		}
		if !tests[pkg][name] {
			t.Errorf("%s: package %s has no test %s", ref, pkg, name)
		}
		if !strings.Contains(doc.String(), ref) {
			t.Errorf("%s is not in the header table", ref)
		}
	}
}
