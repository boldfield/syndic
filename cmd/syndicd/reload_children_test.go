package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"

	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/mcp"
	"github.com/boldfield/syndic/internal/wire"
)

// childrenRoster runs commands and local MCP servers unconfined, under
// sandbox = "none", so that they are real processes on every host: an exec
// preset, and a local server, the test binary as a stub, with one instance
// for the run.
func childrenRoster(e *procEnv) string {
	r := strings.Replace(procRoster(), `models = ["llama2", "llama3"]`, "models = [\"llama2\", \"llama3\", \"refmodel\"]\nreferee_model = \"refmodel\"", 1)
	return r + fmt.Sprintf(`
[tools.exec]
sandbox = "none"
kill_grace_s = 1
cleanup_deadline_s = 2

[presets.exec]
mode = "review"
author = "author"
required_reviewers = ["reviewer"]
tools = ["read", "exec"]

[mcp.stub]
transport = "stdio"
command = %q
args = [%q, %q]
instance = "run"
[mcp.stub.tools]
alpha = "read"

[presets.mcp]
mode = "solo"
author = "author"
required_reviewers = []
tools = ["mcp:stub"]
`, e.exe, mcpStubArg, e.records)
}

// newChildrenEnv is a process test of childrenRoster, with the stub's tool
// pinned beside the roster as the stub lists it, so that it is offered.
func newChildrenEnv(t *testing.T) *procEnv {
	t.Helper()
	return newChildrenEnvFor(t, childrenRoster)
}

// newChildrenEnvFor is newChildrenEnv with another roster naming the stub.
func newChildrenEnvFor(t *testing.T, roster func(*procEnv) string) *procEnv {
	t.Helper()
	e := newProcEnvFor(t, roster)
	path := filepath.Join(filepath.Dir(e.rosterPath), mcp.PinFileName)
	snap, _, err := mcp.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	def, err := mcp.BuildDefinition(stubTool, 0)
	if err != nil {
		t.Fatal(err)
	}
	if snap, err = snap.Set("stub", def); err != nil {
		t.Fatal(err)
	}
	if err := snap.Save(path); err != nil {
		t.Fatal(err)
	}
	return e
}

// recordCommand is the command of the exec scenario: the test binary records
// itself, then runs rest, if any.
func recordCommand(e *procEnv, rest string) string {
	cmd := fmt.Sprintf("'%s' %s '%s'", e.exe, recordArg, e.records)
	if rest != "" {
		cmd += " " + rest
	}
	return cmd
}

// submitExec submits a turn of the exec preset in workspace.
func submitExec(t *testing.T, p *procDaemon, id, workspace string) string {
	t.Helper()
	return submitTo(t, p, id, "exec", workspace)
}

// submitTo submits a turn of preset in workspace.
func submitTo(t *testing.T, p *procDaemon, id, preset, workspace string) string {
	t.Helper()
	c := p.dial()
	defer func() { _ = c.Close() }()
	ctx, cancel := context.WithTimeout(context.Background(), procBudget)
	defer cancel()
	reply, err := c.Submit(ctx, wire.SubmitRequest{SubmissionID: id, Input: "run it", Preset: &preset, Workspace: workspace})
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	return reply.TurnID
}

// TestReloadChildrenOfTheNewRunDoNotHoldTheLock: a command and a local MCP server
// started by the run a reload started hold no descriptor of the lock, and
// neither environment addition, and nor does the check child of the next
// reload; a second reload after the first works; and when the reloaded
// engine exits while a child of its server survives it, the lock is free.
func TestReloadChildrenOfTheNewRunDoNotHoldTheLock(t *testing.T) {
	t.Parallel()
	e := newChildrenEnv(t)
	// Each instance of the server starts a child in a session of its own,
	// which outlives the engine until the file release exists.
	e.touch("detach")
	defer e.touch("release")
	p := e.start(procOpts{env: []string{procScenarioEnv + "=exec", procCommandEnv + "=" + recordCommand(e, "")}})
	p.waitStarted()
	reply := p.mustReload(false)
	p.waitReloaded(reply.ReloadID)

	turn := submitExec(t, p, "s1", t.TempDir())
	c := p.dial()
	if got := waitProcTurnState(t, c, turn, "approved", "incomplete", "failed"); got.State != "approved" {
		t.Fatalf("the turn ended %s: %v", got.State, *got.TerminalReason)
	}
	_ = c.Close()
	// The check child of a second reload is started by the reloaded run. A
	// reload refused while the turn's delivery ends is sent again, and each
	// request runs a check of its own: every one is validated below.
	reply2 := p.mustReload(false)

	lock := e.paths().Lock
	seen := map[string]int{}
	for _, r := range afterStart(e.recorded(), 2) {
		switch r.Role {
		case "command", "mcp", "check", "linger":
		default:
			continue
		}
		seen[r.Role]++
		if r.holdsFile(t, lock) {
			t.Errorf("a %s of the reloaded run holds the lock's descriptor: %+v", r.Role, r.FDs)
		}
		if r.has(reloadIDEnv) || r.has(reloadLockFDEnv) {
			t.Errorf("a %s of the reloaded run has the additions: %v", r.Role, r.Env)
		}
	}
	if seen["command"] != 1 || seen["mcp"] == 0 || seen["check"] == 0 || seen["linger"] == 0 {
		t.Fatalf("children of the reloaded run: %v; want a command, a check, a server and its child", seen)
	}
	p.waitReloaded(reply2.ReloadID)

	// The engine exits with the servers' children alive: the lock is free.
	p.stop()
	lingering := 0
	for _, r := range e.recorded("linger") {
		if syscall.Kill(r.PID, 0) == nil {
			lingering++
		}
	}
	if lingering == 0 {
		t.Fatal("no child of a server outlived the engine")
	}
	if !e.lockFree() {
		t.Fatal("the lock is held while a child of the reloaded run survives the engine")
	}
}

// afterStart is the records from the nth start of an image on.
func afterStart(recs []procRecord, n int) []procRecord {
	for i, r := range recs {
		if r.Role == "start" {
			if n--; n == 0 {
				return recs[i:]
			}
		}
	}
	return nil
}

// eventsByKind returns the journal's events of kind, in order.
func eventsByKind(evs []journal.Event, kind string) []journal.Event {
	var out []journal.Event
	for _, ev := range evs {
		if ev.Kind == kind {
			out = append(out, ev)
		}
	}
	return out
}

// gateEnv holds the handoff of every reload at the gate in the record
// directory until handOver opens it.
func gateEnv(e *procEnv) string {
	return procGateEnv + "=" + filepath.Join(e.records, "gate")
}

// handOver waits for the old image of the nth reload to reach the gate, its
// stop complete and its clients closed, and returns the last seq it
// journaled; then it opens the gate, and the image is replaced.
func handOver(t *testing.T, e *procEnv, p *procDaemon, n int) int64 {
	t.Helper()
	p.waitRole("gated", n)
	var last int64
	for _, ev := range e.events() {
		last = max(last, ev.Seq)
	}
	e.touch("gate")
	return last
}

// TestReloadForcedJournalsARunningCommandFirst: a forced reload with a
// command running does not replace the image before the command's outcome is
// journaled, and the command's process group is gone.
func TestReloadForcedJournalsARunningCommandFirst(t *testing.T) {
	t.Parallel()
	e := newChildrenEnv(t)
	p := e.start(procOpts{env: []string{gateEnv(e), procScenarioEnv + "=exec", procCommandEnv + "=" + recordCommand(e, "/bin/sleep 600")}})
	p.waitStarted()
	submitExec(t, p, "s1", t.TempDir())
	cmds := p.waitRole("command", 1)
	reply := p.mustReload(true)
	handed := handOver(t, e, p, 1)
	p.waitReloaded(reply.ReloadID)

	evs := e.events()
	var outcome []journal.Event
	for _, kind := range []string{wire.EventKindExecResult, wire.EventKindExecAbandoned, wire.EventKindExecContainmentUnverified} {
		outcome = append(outcome, eventsByKind(evs, kind)...)
	}
	if len(outcome) == 0 || outcome[0].Seq > handed {
		t.Fatalf("command outcomes %+v; the old image's last record was %d", outcome, handed)
	}
	if err := syscall.Kill(-cmds[0].PGID, 0); !errors.Is(err, syscall.ESRCH) {
		t.Fatalf("the command's process group %d remains: %v", cmds[0].PGID, err)
	}
	p.stop()
}

// TestReloadCommandsOfTheNewRunKeepTheOpenFileLimit: a command run by the
// reloaded engine has the same soft limit on open descriptors as one run
// before the reload, which is the limit the engine was started with. The
// runtime raises the limit for itself at each start and gives every child
// the original; the replacement, syscall.Exec, restores the original before
// the system call, so the new image is started with it as the first was
// (OQ-25 records why a raw execve, which would leave the raised limit to the
// new image and its children, is not used). The runtime forgets the
// original on any change of the limit made through it, so the handoff
// changes no limit: when it must list the descriptors with the process at
// its soft limit, it lists them on the descriptors it reserved at start.
// "listed_at_the_limit" is that handoff, as on macOS, or on Linux without
// close_range, with the process at its soft limit when the listing begins.
func TestReloadCommandsOfTheNewRunKeepTheOpenFileLimit(t *testing.T) {
	t.Parallel()
	var lim unix.Rlimit
	if err := unix.Getrlimit(unix.RLIMIT_NOFILE, &lim); err != nil {
		t.Fatal(err)
	}
	// A soft limit below the hard one, and below the hard one less one the
	// runtime raises to, so that a command of an image started with the
	// raised limit would show it.
	soft := uint64(1024)
	if lim.Max != unix.RLIM_INFINITY && lim.Max/2 < soft {
		soft = lim.Max / 2
	}
	if soft < 64 {
		t.Skipf("the hard limit on open descriptors, %d, leaves no room below it", lim.Max)
	}
	t.Run("range", func(t *testing.T) {
		t.Parallel()
		commandsKeepTheOpenFileLimit(t, soft, 0, nil)
	})
	t.Run("listed_at_the_limit", func(t *testing.T) {
		t.Parallel()
		// A hard limit the process can be brought to by opening the null
		// device: the runtime raises the soft limit to one below it at
		// start, and the fixture fills the table to that.
		hard := soft * 2
		recs := commandsKeepTheOpenFileLimit(t, soft, hard, []string{procSweepEnv + "=list_full"})
		var filled []procRecord
		for _, r := range recs {
			if r.Role == "at-limit" {
				filled = append(filled, r)
			}
		}
		if len(filled) != 1 || filled[0].Build != "" || filled[0].Count == 0 {
			t.Fatalf("the first image reaching its limit on open descriptors before the listing: %+v, want one record of it with descriptors opened and no error", filled)
		}
	})
}

// commandsKeepTheOpenFileLimit starts the daemon under the soft limit soft
// on open descriptors, and the hard limit hard unless that is 0, with the
// additions env to its environment; runs a command, reloads, and runs
// another; and requires both to have run with soft. It returns every record
// of the test's processes.
func commandsKeepTheOpenFileLimit(t *testing.T, soft, hard uint64, env []string) []procRecord {
	t.Helper()
	e := newChildrenEnv(t)
	// Each command appends its pid and its soft limit from a shell, which
	// the test binary becomes: the binary raises its own limit at start, and
	// what it gives the shell is the one it was given.
	limits := filepath.Join(e.records, "nofile")
	cmd := recordCommand(e, fmt.Sprintf("/bin/sh -c 'echo $$ $(ulimit -n) >> %s'", limits))
	env = append(env, procScenarioEnv+"=exec", procCommandEnv+"="+cmd)
	p := e.start(procOpts{nofile: soft, nofileMax: hard, env: env})
	p.waitStarted()
	runCommand := func(id string) {
		t.Helper()
		turn := submitExec(t, p, id, t.TempDir())
		c := p.dial()
		defer func() { _ = c.Close() }()
		if got := waitProcTurnState(t, c, turn, "approved", "incomplete", "failed"); got.State != "approved" {
			t.Fatalf("the turn %s ended %s: %v", id, got.State, *got.TerminalReason)
		}
	}
	runCommand("s1")
	reply := p.mustReload(false)
	p.waitReloaded(reply.ReloadID)
	runCommand("s2")
	p.stop()

	recs := e.recorded()
	cmds := e.recorded("command")
	after := afterStart(recs, 2)
	if len(cmds) != 2 || len(after) == 0 || after[len(after)-1].Role != "command" {
		t.Fatalf("commands %+v: want one before the reload and one run by the reloaded engine", cmds)
	}
	before, reloaded := cmds[0], cmds[1]
	limitOf := map[int]uint64{}
	b, err := os.ReadFile(limits)
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		f := strings.Fields(line)
		if len(f) != 2 {
			t.Fatalf("limit line %q, want a pid and a limit", line)
		}
		pid, err1 := strconv.Atoi(f[0])
		n, err2 := strconv.ParseUint(f[1], 10, 64)
		if err1 != nil || err2 != nil {
			t.Fatalf("limit line %q: %v %v", line, err1, err2)
		}
		limitOf[pid] = n
	}
	if got, ok := limitOf[before.PID]; !ok || got != soft {
		t.Fatalf("the command before the reload (pid %d) ran with soft limit %d (%v), want %d, the engine's at start; all %v", before.PID, got, ok, soft, limitOf)
	}
	if got, ok := limitOf[reloaded.PID]; !ok || got != soft {
		t.Fatalf("the command of the reloaded engine (pid %d) ran with soft limit %d (%v), want %d as before the reload; all %v", reloaded.PID, got, ok, soft, limitOf)
	}
	return recs
}

// serverStatus is the participants reply's account of the stub server.
func serverStatus(t *testing.T, p *procDaemon) wire.MCPServerStatus {
	t.Helper()
	c := p.dial()
	defer func() { _ = c.Close() }()
	ctx, cancel := context.WithTimeout(context.Background(), procBudget)
	defer cancel()
	st, err := c.Status(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range st.MCPServers {
		if s.Name == "stub" {
			return s
		}
	}
	t.Fatalf("no stub server in %+v", st.MCPServers)
	return wire.MCPServerStatus{}
}

// runInstance runs a turn that calls the stub server's tool, so that the
// server's run instance is alive when the turn has ended, and returns the
// instance's id and what its process recorded.
func runInstance(t *testing.T, e *procEnv, p *procDaemon) (string, procRecord) {
	t.Helper()
	turn := submitTo(t, p, "m1", "mcp", t.TempDir())
	c := p.dial()
	got := waitProcTurnState(t, c, turn, "solo_complete", "incomplete", "failed")
	_ = c.Close()
	if got.State != "solo_complete" {
		t.Fatalf("the turn ended %s: %v", got.State, *got.TerminalReason)
	}
	var id, dir string
	for _, ev := range eventsByKind(e.events(), "mcp_instance_started") {
		var body struct {
			InstanceID string `json:"instance_id"`
			Kind       string `json:"kind"`
			StateDir   string `json:"state_dir"`
		}
		if err := json.Unmarshal(ev.Data, &body); err != nil {
			t.Fatal(err)
		}
		if body.Kind == "run" {
			id, dir = body.InstanceID, body.StateDir
		}
	}
	if id == "" {
		t.Fatal("no run instance was started")
	}
	// The server runs in its instance's state directory.
	for _, r := range e.recorded("mcp") {
		if same, _ := sameFile(r.Dir, dir); same {
			return id, r
		}
	}
	t.Fatalf("no server process ran in the run instance's directory %s", dir)
	return "", procRecord{}
}

// sameFile reports whether a and b name the same file.
func sameFile(a, b string) (bool, error) {
	ai, err := os.Stat(a)
	if err != nil {
		return false, err
	}
	bi, err := os.Stat(b)
	if err != nil {
		return false, err
	}
	return os.SameFile(ai, bi), nil
}

// TestReloadWithAnMCPRunInstanceLeavesNoProcess: a reload with only the run
// instance of a local server alive leaves no process of it behind, its end is
// journaled before the new run opens, and the new run lists the server
// normally.
func TestReloadWithAnMCPRunInstanceLeavesNoProcess(t *testing.T) {
	t.Parallel()
	e := newChildrenEnv(t)
	p := e.start(procOpts{env: []string{gateEnv(e), procScenarioEnv + "=mcp"}})
	p.waitStarted()
	before := serverStatus(t, p)
	if before.ServerIdentity == "" {
		t.Fatalf("the server was not listed: %+v", before)
	}
	id, server := runInstance(t, e, p)
	if err := syscall.Kill(-server.PGID, 0); err != nil {
		t.Fatalf("the run instance is not alive after its turn: %v", err)
	}
	reply := p.mustReload(false)
	handed := handOver(t, e, p, 1)
	// Before the replacement, nothing of the instance remains.
	if err := syscall.Kill(-server.PGID, 0); !errors.Is(err, syscall.ESRCH) {
		t.Fatalf("the run instance's process group %d remains: %v", server.PGID, err)
	}
	p.waitReloaded(reply.ReloadID)
	endedAt := int64(0)
	for _, ev := range eventsByKind(e.events(), "mcp_instance_ended") {
		if instanceIDOf(t, ev) == id {
			endedAt = ev.Seq
		}
	}
	if endedAt == 0 || endedAt > handed {
		t.Fatalf("the run instance ended at %d; the old image's last record was %d", endedAt, handed)
	}
	after := serverStatus(t, p)
	if after.ServerIdentity != before.ServerIdentity {
		t.Fatalf("the new run lists the server as %+v (before %+v)", after, before)
	}
	// The new run lists it with a process of its own.
	if n := len(afterStart(e.recorded("start", "mcp"), 2)); n < 2 {
		t.Fatalf("the new run started %d server processes", n-1)
	}
	p.stop()
}

// TestReloadUnverifiedContainmentIsRecoveredByTheNewStart: containment
// that cannot be verified at the stop, of a running command and of a server's
// run instance, is journaled; the image is replaced all the same; and the
// new start recovers it before it starts anything again.
func TestReloadUnverifiedContainmentIsRecoveredByTheNewStart(t *testing.T) {
	t.Parallel()
	e := newChildrenEnv(t)
	p := e.start(procOpts{env: []string{gateEnv(e), procContainEnv + "=unverifiable", procScenarioEnv + "=mcp-exec", procCommandEnv + "=" + recordCommand(e, "/bin/sleep 600")}})
	p.waitStarted()
	id, _ := runInstance(t, e, p)
	submitExec(t, p, "s1", t.TempDir())
	p.waitRole("command", 1)
	// From here nothing of the first image's is confirmed gone.
	e.touch("unverifiable")
	reply := p.mustReload(true)
	handed := handOver(t, e, p, 1)
	p.waitReloaded(reply.ReloadID)

	evs := e.events()
	for _, kind := range []string{wire.EventKindExecContainmentUnverified, "mcp_containment_unverified"} {
		got := eventsByKind(evs, kind)
		if len(got) == 0 || got[0].Seq > handed {
			t.Fatalf("%s events %+v; the old image's last record was %d", kind, got, handed)
		}
	}
	// The new start recovers the run instance, which ends, before it starts
	// an instance of its own.
	var endedAt, restartedAt int64
	for _, ev := range evs {
		switch {
		case ev.Kind == "mcp_instance_ended" && instanceIDOf(t, ev) == id:
			endedAt = ev.Seq
		case ev.Kind == "mcp_instance_started" && ev.Seq > handed && restartedAt == 0:
			restartedAt = ev.Seq
		}
	}
	if endedAt <= handed || restartedAt == 0 || endedAt > restartedAt {
		t.Fatalf("the run instance ended at %d; the old image's last record was %d, and the new start started an instance at %d", endedAt, handed, restartedAt)
	}
	// Commands are offered again: their containment was recovered.
	c := p.dial()
	ctx, cancel := context.WithTimeout(context.Background(), procBudget)
	defer cancel()
	st, err := c.Status(ctx)
	_ = c.Close()
	if err != nil {
		t.Fatal(err)
	}
	if st.Exec == nil || !st.Exec.Offered {
		t.Fatalf("exec after recovery: %+v", st.Exec)
	}
	p.stop()
}

func instanceIDOf(t *testing.T, ev journal.Event) string {
	t.Helper()
	var body struct {
		InstanceID string `json:"instance_id"`
	}
	if err := json.Unmarshal(ev.Data, &body); err != nil {
		t.Fatal(err)
	}
	return body.InstanceID
}
