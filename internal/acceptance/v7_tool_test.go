package acceptance

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Acceptance of the "Configuration", "Tool", "Output", "Manifest" and
// "Opt-out" paragraphs of section 9 of docs/design/v7-delta-exec-tool.md.
//
// Each clause is proved by the test the table names, in the package named.
// Those tests run the real roster load, the real engine, the real runner and
// manifest builder against the fake adapter and the fake sandbox backend (or,
// for the shell itself, the unsandboxed backend); none contacts a model
// endpoint, a remote host or an MCP server. TestV7ToolClauseTable fails when
// a named test does not exist, so the table cannot rot.
//
// Under sandbox = "none" the tests of the "Sandbox", "Network" and "Scratch"
// paragraphs are not asserted, because the guarantees they test do not hold:
// the opt-out line says that filesystem and network confinement are
// unenforced, and the paragraphs of this file assert only what holds under
// either setting.
//
//	Paragraph      Clause                                                   Test
//	Configuration  participant without tool_calls refused exec              engine.TestExecRefusedWithoutParticipantToolCalls
//	Configuration  exec without read invalid at load                        config.TestExecRules
//	Configuration  no referee_model on the endpoint refused at load         config.TestExecRules
//	Configuration  referee without tool_calls: exec off, web offered        engine.TestExecUnofferedWhenRefereeLacksToolCallsButWebIs
//	Configuration  max_output_bytes above the result bound less 1,024      config.TestExecRules
//	Configuration  read_only_paths is, contains or lies inside the home,    config.TestExecRules
//	               temporary or a syndic area
//	Configuration  ... syndic areas outside the home                        config.TestExecSyndicAreasOutsideHome
//	Configuration  ... the workspace                                        config.TestCheckExecWorkspaceRoot
//	Configuration  with neither shell present exec is unoffered             engine.TestExecUnofferedWithNeitherShell
//	Tool           no profile, no rc file, BASH_ENV and ENV unset           command.TestRealNoStartupFiles
//	Tool           standard input reads end of file; no terminal            command.TestRealStdinAndTerminal
//	Tool           command over 4,096 bytes refused before scratch build    engine.TestBashOverlongCommandRefusedBeforeScratchBuild
//	Tool           twenty-first author call refused, attempt continues      engine.TestBashAuthorTwentyFirstCallRefused
//	Tool           eleventh reviewer call refused                           engine.TestBashReviewerEleventhCallRefused
//	Tool           900 seconds records an effective timeout of 600          command.TestEffectiveTimeout
//	Tool           timeout terminates descendants and reports timed_out     command.TestRealTimeoutTerminatesChildren
//	Tool           ... and the timed_out result fields                      command.TestTimedOut
//	Tool           signal 9 reports signal: 9 and exit_code: 137            command.TestExitStatus
//	Tool           a non-zero exit is a result                              command.TestExitStatus
//	Output         stdout and stderr appear in the order written            command.TestRealInterleaving
//	Output         invalid UTF-8 renders U+FFFD, sha256 of the raw bytes    command.TestInvalidUTF8
//	Output         truncation reports kept and total                        command.TestTruncated
//	Output         a rendered result at the maximum is within the bound     engine.TestCommandResultWithinResultBound
//	Output         descendant holding the pipe: capture_complete false      command.TestCaptureCutoff
//	Output         a cut splitting a multi-byte sequence yields U+FFFD      command.TestKeeperCases
//	Output         a gigabyte neither blocks nor is buffered whole          command.TestRealGigabyte
//	Output         ... without holding more than a multiple of the limit    command.TestCaptureGigabyte
//	Manifest       policy object lists paths, devices, env names, network;  manifest.TestBuild_SandboxPolicyObjectAndHash
//	               the hash is the SHA-256 of its canonical JSON
//	Manifest       ... as the engine writes it into the run manifest        engine.TestRunManifestRecordsSandboxPolicy
//	Opt-out        participants reply carries the stated line               engine.TestStatusExecOptOutAndOffReason
//	Opt-out        manifest carries the stated line                         engine.TestRunManifestCarriesSandboxNoneLine
//	Opt-out        start log carries the stated line                        cmd/syndicd.TestStartLogCarriesSandboxNoneLine
//	Opt-out        non-empty network_allow refused at load                  config.TestExecRules
//	Opt-out        exec in a solo preset refused at load                    config.TestExecRules

// v7ToolClauses lists the tests of the table above, as <package>.<Test>.
var v7ToolClauses = []string{
	"engine.TestExecRefusedWithoutParticipantToolCalls",
	"config.TestExecRules",
	"engine.TestExecUnofferedWhenRefereeLacksToolCallsButWebIs",
	"config.TestExecSyndicAreasOutsideHome",
	"config.TestCheckExecWorkspaceRoot",
	"engine.TestExecUnofferedWithNeitherShell",
	"command.TestRealNoStartupFiles",
	"command.TestRealStdinAndTerminal",
	"engine.TestBashOverlongCommandRefusedBeforeScratchBuild",
	"engine.TestBashAuthorTwentyFirstCallRefused",
	"engine.TestBashReviewerEleventhCallRefused",
	"command.TestEffectiveTimeout",
	"command.TestRealTimeoutTerminatesChildren",
	"command.TestTimedOut",
	"command.TestExitStatus",
	"command.TestRealInterleaving",
	"command.TestInvalidUTF8",
	"command.TestTruncated",
	"engine.TestCommandResultWithinResultBound",
	"command.TestCaptureCutoff",
	"command.TestKeeperCases",
	"command.TestRealGigabyte",
	"command.TestCaptureGigabyte",
	"manifest.TestBuild_SandboxPolicyObjectAndHash",
	"engine.TestRunManifestRecordsSandboxPolicy",
	"engine.TestStatusExecOptOutAndOffReason",
	"engine.TestRunManifestCarriesSandboxNoneLine",
	"cmd/syndicd.TestStartLogCarriesSandboxNoneLine",
}

// Every test the table names exists, and the header's table names the same
// set, so that neither can drift from the other.
func TestV7ToolClauseTable(t *testing.T) {
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	root, err := moduleRoot(wd)
	if err != nil {
		t.Fatal(err)
	}
	src, err := os.ReadFile("v7_tool_test.go")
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
	for _, ref := range v7ToolClauses {
		pkg, name, ok := strings.Cut(ref, ".")
		if !ok {
			t.Fatalf("malformed reference %q", ref)
		}
		if tests[pkg] == nil {
			dir := filepath.Join(root, "internal", pkg)
			if strings.HasPrefix(pkg, "cmd/") {
				dir = filepath.Join(root, pkg)
			}
			files, err := parseFiles(dir, "*_test.go")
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
