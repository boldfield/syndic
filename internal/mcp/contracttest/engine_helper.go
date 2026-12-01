package contracttest

// The first engine of an unclean stop. The clause on an engine start after
// an unclean stop needs an engine that dies with its server running, which
// no object of the test's own process can be: the suite re-executes the test
// binary as that engine, which starts an instance on the backend under test,
// says what it started, and is then killed outright by the test, so that the
// supervisor of the instance finds its engine gone as it does when a real
// one dies.

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/mcp"
	"github.com/boldfield/syndic/internal/mcp/local"
	"github.com/boldfield/syndic/internal/sandbox"
)

// engineFlag is the hidden argument that makes the test binary the first
// engine; the next is the path of its configuration.
const engineFlag = "-syndic-contract-engine"

// HelperBackend builds the backend under test in the re-executed binary. A
// test binary that runs the suite sets it where it is built, in an init
// function, since the re-executed binary runs init and not the test.
var HelperBackend func() sandbox.Backend

// engineConfig is what the first engine is told.
type engineConfig struct {
	Dir       string
	Server    config.MCPServer
	Path      string
	System    sandbox.SystemLocations
	StateRoot string
	TempRoot  string
	Root      string
}

// runEngineHelper is the first engine: it starts a turn instance of the
// fixture with a persistent state directory, has the server detach a child
// that beats in that directory, prints the instance's record as one line of
// JSON and waits to be killed.
func runEngineHelper(cfgPath string) int {
	fail := func(err error) int {
		fmt.Println("error " + err.Error())
		return 1
	}
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		return fail(err)
	}
	var cfg engineConfig
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return fail(err)
	}
	if HelperBackend == nil {
		return fail(fmt.Errorf("the test binary sets no HelperBackend"))
	}
	time.AfterFunc(serverLimit, func() { os.Exit(3) })
	db, err := journal.Open(filepath.Join(cfg.Dir, "first-engine.db"))
	if err != nil {
		return fail(err)
	}
	store := journal.NewStore(db)
	lister := local.NewLister(local.RunConfig{
		Launcher: &local.Launcher{
			Servers: map[string]config.MCPServer{serverName: cfg.Server},
			Path:    cfg.Path,
			System:  cfg.System,
			Secrets: resolver("listed-value"),
			Scrub:   mcp.NewScrubList(),
		},
		Backend: HelperBackend(), Sequence: sequence, Journal: store, Notice: func(string) {},
		StateRoot: cfg.StateRoot, TempRoot: cfg.TempRoot,
	})
	caller := local.NewCaller(lister)
	req := request(cfg.Server, "t1", "author", cfg.Root, "detach", map[string]string{"beat": "beat"})
	ctx, cancel := context.WithTimeout(context.Background(), callLimit)
	defer cancel()
	if reply := caller.Call(ctx, req); reply.Kind != mcp.CallResult {
		return fail(fmt.Errorf("detach: %+v", reply))
	}
	var open []journal.MCPInstance
	if err := store.Tx(func(tx *journal.Tx) (err error) {
		open, err = tx.UnresolvedMCPInstances("")
		return err
	}); err != nil || len(open) != 1 {
		return fail(fmt.Errorf("instances: %v, %v", open, err))
	}
	// The kill that follows must find the child running: wait for its first
	// beat, which the server wrote in its working directory, the state one.
	beat := filepath.Join(open[0].StateDir, "beat")
	for deadline := time.Now().Add(callLimit); ; time.Sleep(beatEvery) {
		if _, err := os.Stat(beat); err == nil {
			break
		}
		if time.Now().After(deadline) {
			return fail(fmt.Errorf("the detached child wrote no beat"))
		}
	}
	b, _ := json.Marshal(open[0])
	fmt.Println(string(b))
	time.Sleep(serverLimit)
	return 0
}

// firstEngine runs the first engine, waits for it to say what it started,
// and kills it outright. It returns the instance as that engine journaled it.
func (h *harness) firstEngine(t *testing.T) journal.MCPInstance {
	t.Helper()
	dir, err := os.MkdirTemp(h.root, "first-engine-")
	if err != nil {
		t.Fatal(err)
	}
	server := h.server
	server.Instance, server.State = config.MCPInstanceTurn, config.MCPStatePersistent
	cfg := engineConfig{
		Dir: dir, Server: server, Path: h.roster.ExecSettings().Path, System: h.system,
		StateRoot: filepath.Join(dir, "state"), TempRoot: dir, Root: filepath.Join(h.root, "workspace-crash"),
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(dir, "engine.json")
	if err := os.WriteFile(cfgPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, engineFlag, cfgPath)
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	killed := false
	kill := func() {
		if !killed {
			killed = true
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	}
	t.Cleanup(kill)
	line := make(chan string, 1)
	go func() {
		s, _ := bufio.NewReader(io.LimitReader(out, 1<<20)).ReadString('\n')
		line <- s
	}()
	var said string
	select {
	case said = <-line:
	case <-time.After(callLimit):
		t.Fatal("the first engine did not start its instance")
	}
	kill()
	var in journal.MCPInstance
	if err := json.Unmarshal([]byte(said), &in); err != nil {
		t.Fatalf("the first engine said %q", said)
	}
	return in
}
