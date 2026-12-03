package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

const runStageRoster = enginetest.RosterTOML + `
[presets.stage]
mode = "review"
author = "author"
required_reviewers = ["reviewer"]
tools = ["read", "write"]

[tools]
max_calls_per_turn = 10
`

// runWriteStep is an author step that stages one write_file call per entry
// of files, in path order.
func runWriteStep(paths []string, files map[string]string) fake.Step {
	var calls []transport.ToolCall
	for i, p := range paths {
		args, _ := json.Marshal(map[string]string{"path": p, "content": files[p]})
		calls = append(calls, transport.ToolCall{ID: "w" + string(rune('1'+i)), Type: "function", Function: transport.ToolCallFunction{Name: "write_file", Arguments: string(args)}})
	}
	return fake.Step{
		Kind:            fake.StepKindReply,
		Status:          transport.StatusToolCalls,
		TransportStatus: transport.TransportStatusOK,
		ToolCalls:       calls,
		Build:           func(transport.CompleteRequest) string { return "using tools" },
	}
}

func writeWorkspace(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for p, c := range files {
		if err := os.WriteFile(filepath.Join(dir, p), []byte(c), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// noApplyOrDiscard asserts that the engine journaled no apply and no discard.
func noApplyOrDiscard(t *testing.T, h *enginetest.Harness) {
	t.Helper()
	for _, ev := range h.Events() {
		switch ev.Kind {
		case wire.EventKindApplyStarted, wire.EventKindApplyFile, wire.EventKindApplyFinished, wire.EventKindChangeSetDiscarded:
			t.Fatalf("the engine journaled %s", ev.Kind)
		}
	}
}

func changeSetState(t *testing.T, socket, turnID string) string {
	t.Helper()
	turn, err := dialRun(t, socket).Turn(context.Background(), turnID)
	if err != nil {
		t.Fatal(err)
	}
	if turn.ChangeSet == nil {
		t.Fatal("the turn has no change set")
	}
	return turn.ChangeSet.State
}

func stageRun(t *testing.T, paths []string, files map[string]string, reviewer fake.Step) (*enginetest.Harness, string) {
	t.Helper()
	steps := map[string][]fake.Step{
		"author":   {runWriteStep(paths, files), enginetest.Reply(runAnswer), enginetest.Reply(runAnswer)},
		"reviewer": {reviewer, reviewer},
	}
	h := enginetest.New(t, runStageRoster, steps)
	return h, serveRun(t, h)
}

const goldenPatch = `diff --git a/a.txt b/a.txt
--- a/a.txt
+++ b/a.txt
@@ -1,3 +1,3 @@
 one
-two
+TWO
 three
diff --git a/new.txt b/new.txt
new file mode 100644
--- /dev/null
+++ b/new.txt
@@ -0,0 +1,2 @@
+hello
+world
`

func TestRunPatchModifyAndCreate(t *testing.T) {
	ws := writeWorkspace(t, map[string]string{"a.txt": "one\ntwo\nthree\n"})
	staged := map[string]string{"a.txt": "one\nTWO\nthree\n", "new.txt": "hello\nworld\n"}
	h, socket := stageRun(t, []string{"a.txt", "new.txt"}, staged, runApprove())
	patch := filepath.Join(t.TempDir(), "out.patch")

	r := runWith(t, socket, runOptions{preset: "stage", workspace: ws, patch: patch, args: []string{"q"}}, "")
	if r.code != 0 {
		t.Fatalf("status %d; stderr:\n%s", r.code, r.stderr)
	}
	got, err := os.ReadFile(patch)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != goldenPatch {
		t.Fatalf("patch:\n%s\nwant:\n%s", got, goldenPatch)
	}
	if b, _ := os.ReadFile(filepath.Join(ws, "a.txt")); string(b) != "one\ntwo\nthree\n" {
		t.Fatalf("the workspace changed: %q", b)
	}
	if _, err := os.Stat(filepath.Join(ws, "new.txt")); err == nil {
		t.Fatal("new.txt exists in the workspace")
	}
	_, turnID, _ := stderrLines(t, r, "stage")
	if st := changeSetState(t, socket, turnID); st != "appliable" {
		t.Fatalf("change set state %q, want appliable", st)
	}
	noApplyOrDiscard(t, h)
	gitApplies(t, patch, map[string]string{"a.txt": "one\ntwo\nthree\n"}, staged)
}

// gitApplies checks the patch in a copy of the workspace and applies it.
func gitApplies(t *testing.T, patch string, before, after map[string]string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not on the path")
	}
	dir := writeWorkspace(t, before)
	for _, args := range [][]string{{"apply", "--check", patch}, {"apply", patch}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	for p, want := range after {
		got, err := os.ReadFile(filepath.Join(dir, p))
		if err != nil || string(got) != want {
			t.Fatalf("%s after apply: %q, %v; want %q", p, got, err, want)
		}
	}
}

func TestRunPatchNoNewlineMarkers(t *testing.T) {
	before := map[string]string{"x.txt": "a\nb", "y.txt": "a\nb\n"}
	ws := writeWorkspace(t, before)
	staged := map[string]string{"x.txt": "a\nb\n", "y.txt": "a\nb"}
	h, socket := stageRun(t, []string{"x.txt", "y.txt"}, staged, runApprove())
	patch := filepath.Join(t.TempDir(), "out.patch")

	r := runWith(t, socket, runOptions{preset: "stage", workspace: ws, patch: patch, args: []string{"q"}}, "")
	if r.code != 0 {
		t.Fatalf("status %d; stderr:\n%s", r.code, r.stderr)
	}
	got, err := os.ReadFile(patch)
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(got), `\ No newline at end of file`); n != 2 {
		t.Fatalf("%d markers, want 2:\n%s", n, got)
	}
	noApplyOrDiscard(t, h)
	gitApplies(t, patch, before, staged)
}

// A staged file is not text when its base is not valid UTF-8 (a JSON tool
// argument cannot carry such bytes, so the workspace holds them) or when its
// content holds a NUL byte: each is left out and named, the text file kept.
func TestRunPatchLeavesOutBinary(t *testing.T) {
	before := map[string]string{"a.txt": "one\n", "latin1.txt": "caf\xe9\n"}
	ws := writeWorkspace(t, before)
	staged := map[string]string{"latin1.txt": "café\n", "nul.dat": "ab\x00cd\n", "a.txt": "two\n"}
	h, socket := stageRun(t, []string{"latin1.txt", "nul.dat", "a.txt"}, staged, runApprove())
	patch := filepath.Join(t.TempDir(), "out.patch")

	r := runWith(t, socket, runOptions{preset: "stage", workspace: ws, patch: patch, args: []string{"q"}}, "")
	if r.code != 0 {
		t.Fatalf("status %d; stderr:\n%s", r.code, r.stderr)
	}
	for _, p := range []string{"latin1.txt", "nul.dat"} {
		if !strings.Contains(r.stderr, "not in patch (binary): "+p+"\n") {
			t.Fatalf("stderr does not name %s:\n%s", p, r.stderr)
		}
	}
	got, err := os.ReadFile(patch)
	if err != nil {
		t.Fatal(err)
	}
	const want = "diff --git a/a.txt b/a.txt\n--- a/a.txt\n+++ b/a.txt\n@@ -1 +1 @@\n-one\n+two\n"
	if string(got) != want {
		t.Fatalf("patch:\n%s\nwant:\n%s", got, want)
	}
	noApplyOrDiscard(t, h)
	gitApplies(t, patch, before, map[string]string{"a.txt": "two\n", "latin1.txt": "caf\xe9\n"})
}

type fakeContent map[string]string

func (f fakeContent) Content(_ context.Context, ref string) ([]byte, error) {
	return []byte(f[ref]), nil
}

// Each staged effect is reported, and a change set whose every path is left
// out still writes the patch file, empty.
func TestWriteRunPatchEffectsAndOnlyBinary(t *testing.T) {
	base := "base:1"
	turn := wire.TurnReply{
		ChangeSet: &wire.ChangeSetRecord{Paths: []wire.ChangeSetPathRecord{{Path: "x.bin", Op: "modify", BaseRef: &base, NewRef: "new:1"}}},
		Effects:   []wire.EffectResult{{Server: "tracker", Tool: "create_issue", State: "staged"}},
	}
	file := filepath.Join(t.TempDir(), "out.patch")
	if err := os.WriteFile(file, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	written, err := writeRunPatch(context.Background(), fakeContent{"base:1": "a\x00", "new:1": "b"}, turn, file, &stderr)
	if err != nil || !written {
		t.Fatalf("written %v, err %v", written, err)
	}
	want := "not in patch (effect): tracker create_issue staged\nnot in patch (binary): x.bin\n"
	if stderr.String() != want {
		t.Fatalf("stderr %q, want %q", stderr.String(), want)
	}
	if b, err := os.ReadFile(file); err != nil || len(b) != 0 {
		t.Fatalf("patch %q, %v; want an empty file", b, err)
	}
}

func TestRunPatchNoChanges(t *testing.T) {
	for _, name := range []string{"no workspace", "nothing staged"} {
		t.Run(name, func(t *testing.T) {
			h := enginetest.New(t, runStageRoster, map[string][]fake.Step{
				"author":   {enginetest.Reply(runAnswer)},
				"reviewer": {runApprove()},
			})
			socket := serveRun(t, h)
			o := runOptions{preset: "stage", args: []string{"q"}}
			if name == "nothing staged" {
				o.workspace = writeWorkspace(t, map[string]string{"a.txt": "one\n"})
			}
			o.patch = filepath.Join(t.TempDir(), "out.patch")
			if err := os.WriteFile(o.patch, []byte("keep me"), 0o600); err != nil {
				t.Fatal(err)
			}
			r := runWith(t, socket, o, "")
			if r.code != 0 {
				t.Fatalf("status %d; stderr:\n%s", r.code, r.stderr)
			}
			if !strings.Contains(r.stderr, "no changes\n") {
				t.Fatalf("stderr lacks no changes:\n%s", r.stderr)
			}
			if b, _ := os.ReadFile(o.patch); string(b) != "keep me" {
				t.Fatalf("the existing file was changed: %q", b)
			}
			noApplyOrDiscard(t, h)
		})
	}
}

func TestRunPatchIncompleteNeedsUnapproved(t *testing.T) {
	for _, unapproved := range []bool{false, true} {
		ws := writeWorkspace(t, map[string]string{"a.txt": "one\n"})
		h, socket := stageRun(t, []string{"a.txt"}, map[string]string{"a.txt": "two\n"}, runBlock())
		patch := filepath.Join(t.TempDir(), "out.patch")

		r := runWith(t, socket, runOptions{preset: "stage", workspace: ws, patch: patch, unapproved: unapproved, args: []string{"q"}}, "")
		if r.code != 3 {
			t.Fatalf("unapproved=%v: status %d, want 3; stderr:\n%s", unapproved, r.code, r.stderr)
		}
		_, err := os.Stat(patch)
		if unapproved && err != nil {
			t.Fatalf("no patch with --unapproved: %v\nstderr:\n%s", err, r.stderr)
		}
		if !unapproved && err == nil {
			t.Fatal("a patch was written without --unapproved")
		}
		noApplyOrDiscard(t, h)
	}
}

func decodeRunJSON(t *testing.T, stdout string) map[string]any {
	t.Helper()
	if strings.Count(stdout, "\n") != 1 || !strings.HasSuffix(stdout, "\n") {
		t.Fatalf("stdout is not one line: %q", stdout)
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(stdout), &m); err != nil {
		t.Fatalf("stdout is not JSON: %v\n%s", err, stdout)
	}
	for _, k := range []string{"turn_id", "conversation_id", "state", "reason", "preset", "answer", "change_set", "patch"} {
		if _, ok := m[k]; !ok {
			t.Fatalf("object lacks %q: %s", k, stdout)
		}
	}
	if len(m) != 8 {
		t.Fatalf("object has extra members: %s", stdout)
	}
	return m
}

func TestRunJSON(t *testing.T) {
	t.Run("approved with a patch", func(t *testing.T) {
		ws := writeWorkspace(t, map[string]string{"a.txt": "one\n"})
		h, socket := stageRun(t, []string{"a.txt"}, map[string]string{"a.txt": "two\n"}, runApprove())
		patch := filepath.Join(t.TempDir(), "out.patch")
		r := runWith(t, socket, runOptions{preset: "stage", workspace: ws, patch: patch, json: true, args: []string{"q"}}, "")
		if r.code != 0 {
			t.Fatalf("status %d; stderr:\n%s", r.code, r.stderr)
		}
		m := decodeRunJSON(t, r.stdout)
		_, turnID, conv := stderrLines(t, r, "stage")
		if m["turn_id"] != turnID || m["conversation_id"] != conv || m["state"] != "approved" || m["preset"] != "stage" || m["reason"] != "all_approved" {
			t.Fatalf("object %v", m)
		}
		if m["answer"] != runAnswer+"\n" || m["patch"] != patch {
			t.Fatalf("object %v", m)
		}
		cs, _ := m["change_set"].(map[string]any)
		paths, _ := cs["paths"].([]any)
		if cs["state"] != "appliable" || cs["id"] == "" || len(paths) != 1 {
			t.Fatalf("change_set %v", cs)
		}
		if p, _ := paths[0].(map[string]any); p["path"] != "a.txt" || p["op"] != "modify" {
			t.Fatalf("paths %v", paths)
		}
		noApplyOrDiscard(t, h)
	})

	t.Run("incomplete", func(t *testing.T) {
		for _, unapproved := range []bool{false, true} {
			h := enginetest.New(t, enginetest.RosterTOML, map[string][]fake.Step{
				"author":   {enginetest.Reply(runAnswer)},
				"reviewer": {runBlock()},
			})
			socket := serveRun(t, h)
			r := runWith(t, socket, runOptions{json: true, unapproved: unapproved, args: []string{"q"}}, "")
			if r.code != 3 {
				t.Fatalf("status %d; stderr:\n%s", r.code, r.stderr)
			}
			m := decodeRunJSON(t, r.stdout)
			if m["state"] != "incomplete" || m["reason"] == nil || m["change_set"] != nil || m["patch"] != nil {
				t.Fatalf("object %v", m)
			}
			if unapproved != (m["answer"] == runAnswer+"\n") || (!unapproved && m["answer"] != nil) {
				t.Fatalf("unapproved=%v answer %v", unapproved, m["answer"])
			}
			noApplyOrDiscard(t, h)
		}
	})

	t.Run("solo", func(t *testing.T) {
		h := enginetest.New(t, enginetest.RosterTOML+`
[presets.plain]
mode = "solo"
author = "author"
required_reviewers = []
`, map[string][]fake.Step{"author": {enginetest.Reply(runAnswer)}})
		socket := serveRun(t, h)
		r := runWith(t, socket, runOptions{preset: "plain", json: true, args: []string{"q"}}, "")
		if r.code != 0 {
			t.Fatalf("status %d; stderr:\n%s", r.code, r.stderr)
		}
		m := decodeRunJSON(t, r.stdout)
		if m["state"] != "solo_complete" || m["answer"] != runAnswer+"\n" || m["change_set"] != nil || m["patch"] != nil {
			t.Fatalf("object %v", m)
		}
		noApplyOrDiscard(t, h)
	})

	t.Run("refusal prints no object", func(t *testing.T) {
		h := enginetest.New(t, enginetest.RosterTOML, nil)
		socket := serveRun(t, h)
		var stdout bytes.Buffer
		code := runCommand(context.Background(), socket, runOptions{preset: "nosuch", json: true, args: []string{"q"}}, strings.NewReader(""), &stdout, &bytes.Buffer{})
		if code != 1 || stdout.Len() != 0 {
			t.Fatalf("status %d, stdout %q", code, stdout.String())
		}
	})
}

func TestRunPatchSpecialCharacterPaths(t *testing.T) {
	staged := map[string]string{"weird\nname.txt": "one\n", "tab\t\"q\" \\.txt": "two\n"}
	h, socket := stageRun(t, []string{"weird\nname.txt", "tab\t\"q\" \\.txt"}, staged, runApprove())
	patch := filepath.Join(t.TempDir(), "out.patch")

	r := runWith(t, socket, runOptions{preset: "stage", workspace: writeWorkspace(t, nil), patch: patch, args: []string{"q"}}, "")
	if r.code != 0 {
		t.Fatalf("status %d; stderr:\n%s", r.code, r.stderr)
	}
	got, err := os.ReadFile(patch)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), `diff --git "a/weird\nname.txt" "b/weird\nname.txt"`) {
		t.Fatalf("path not quoted:\n%s", got)
	}
	noApplyOrDiscard(t, h)
	gitApplies(t, patch, nil, staged)
}

// A staged write whose bytes equal the base is still a path of the change
// set: the patch file is written, and it holds no section for it.
func TestRunPatchIdenticalContentIsWritten(t *testing.T) {
	ws := writeWorkspace(t, map[string]string{"same.txt": "same\n"})
	h, socket := stageRun(t, []string{"same.txt"}, map[string]string{"same.txt": "same\n"}, runApprove())
	patch := filepath.Join(t.TempDir(), "out.patch")
	if err := os.WriteFile(patch, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}

	r := runWith(t, socket, runOptions{preset: "stage", workspace: ws, patch: patch, args: []string{"q"}}, "")
	if r.code != 0 {
		t.Fatalf("status %d; stderr:\n%s", r.code, r.stderr)
	}
	if strings.Contains(r.stderr, "no changes") {
		t.Fatalf("stderr says no changes:\n%s", r.stderr)
	}
	got, err := os.ReadFile(patch)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("patch not replaced by an empty file: %q", got)
	}
	noApplyOrDiscard(t, h)
}
