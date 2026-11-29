package contracttest

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"sort"
	"strings"
	"syscall"
	"time"
)

// The hidden flags the test binary is re-executed with. The first makes it
// the fixture MCP server, the second the detached child the detach tool
// starts. No other argument is looked at.
const (
	fixtureFlag = "-syndic-fixture-mcp"
	childFlag   = "-syndic-fixture-child"
)

// Bounds on everything the fixture does: the server ends by itself after
// serverLimit, its child after childLimit, a connection attempt gives up
// after dialLimit, a file read stops after readLimit bytes, and the server
// starts at most one child.
const (
	serverLimit = 2 * time.Minute
	childLimit  = 30 * time.Second
	dialLimit   = 2 * time.Second
	readLimit   = 1 << 16
	beatEvery   = 50 * time.Millisecond
	// sleepLimit bounds the sleep tool, which a test cancels.
	sleepLimit = 20 * time.Second
	// stderrBanner is written to standard error as the server starts.
	stderrBanner = "fixture-banner: standard error is for the log"
)

// protocolRevision is the revision the fixture speaks: the legacy one, which
// answers nothing to server/discover but a method-not-found error.
const protocolRevision = "2025-11-25"

// toolNames lists the fixture's tools in the order it lists them.
// storedFile is where store and fetch keep the value. The state directory is
// the server's working directory under the Linux backend (it is mounted at
// the backend's scratch path, not at its host path), so a relative name is
// in it whatever HOME says.
const storedFile = "stored"

var toolNames = []string{"echo", "read_path", "write_path", "connect", "print_env", "store", "fetch", "stderr", "detach", "sleep"}

type rpcRequest struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}

type callParams struct {
	Name      string            `json:"name"`
	Arguments map[string]string `json:"arguments"`
}

// sawPrefix starts the line written to standard error for each request the
// server receives, so a test can tell which requests an instance was sent.
const sawPrefix = "fixture-saw: "

// fixture is one server's state: whether its one child has been started.
type fixture struct {
	errw     io.Writer
	detached bool
}

// runFixtureServer is the re-executed fixture server: it serves its
// standard input and output, and exits by itself after serverLimit.
func runFixtureServer() int {
	time.AfterFunc(serverLimit, func() { os.Exit(3) })
	serveFixture(os.Stdin, os.Stdout, os.Stderr)
	return 0
}

// serveFixture speaks the protocol on in and out, and writes the banner and
// whatever the stderr tool is given to errw. It returns when in ends.
func serveFixture(in io.Reader, out, errw io.Writer) {
	f := &fixture{errw: errw}
	_, _ = fmt.Fprintln(errw, stderrBanner)
	br := bufio.NewReaderSize(in, 1<<20)
	for {
		line, err := br.ReadBytes('\n')
		if len(strings.TrimSpace(string(line))) > 0 {
			var req rpcRequest
			if json.Unmarshal(line, &req) == nil && req.ID != nil {
				_, _ = fmt.Fprintln(errw, sawPrefix+req.Method)
				writeLine(out, f.reply(req))
			}
		}
		if err != nil {
			return
		}
	}
}

func writeLine(w io.Writer, v any) {
	b, _ := json.Marshal(v)
	_, _ = w.Write(append(b, '\n'))
}

func (f *fixture) reply(req rpcRequest) map[string]any {
	msg := map[string]any{"jsonrpc": "2.0", "id": req.ID}
	switch req.Method {
	case "initialize":
		msg["result"] = map[string]any{
			"protocolVersion": protocolRevision,
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]any{"name": "contracttest-fixture", "version": "1"},
		}
	case "tools/list":
		tools := make([]map[string]any, 0, len(toolNames))
		for _, n := range toolNames {
			tools = append(tools, map[string]any{
				"name":        n,
				"description": "fixture tool " + n,
				"inputSchema": map[string]any{"type": "object"},
			})
		}
		msg["result"] = map[string]any{"tools": tools}
	case "tools/call":
		var p callParams
		if err := json.Unmarshal(req.Params, &p); err != nil {
			msg["error"] = map[string]any{"code": -32602, "message": "bad params"}
			break
		}
		msg["result"] = map[string]any{"content": []map[string]any{{"type": "text", "text": f.runTool(p)}}}
	default:
		msg["error"] = map[string]any{"code": -32601, "message": "method not found"}
	}
	return msg
}

// runTool tries the one thing the tool named does and says what happened:
// "ok" and detail, or "denied" and the error.
func (f *fixture) runTool(p callParams) string {
	a := p.Arguments
	switch p.Name {
	case "echo":
		return a["text"]
	case "read_path":
		r, err := os.Open(a["path"])
		if err != nil {
			return denied(err)
		}
		defer func() { _ = r.Close() }()
		b, err := io.ReadAll(io.LimitReader(r, readLimit))
		if err != nil {
			return denied(err)
		}
		return "ok " + string(b)
	case "write_path":
		w, err := os.OpenFile(a["path"], os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return denied(err)
		}
		_, err = w.WriteString("written")
		if cerr := w.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return denied(err)
		}
		return "ok"
	case "connect":
		c, err := net.DialTimeout("tcp", a["addr"], dialLimit)
		if err != nil {
			return denied(err)
		}
		_ = c.Close()
		return "ok"
	case "print_env":
		env := os.Environ()
		sort.Strings(env)
		return strings.Join(env, "\n")
	case "store":
		if err := os.WriteFile(storedFile, []byte(a["value"]), 0o600); err != nil {
			return denied(err)
		}
		return "ok"
	case "fetch":
		b, err := os.ReadFile(storedFile)
		if err != nil {
			return denied(err)
		}
		return "ok " + string(b)
	case "stderr":
		_, _ = fmt.Fprintln(f.errw, a["text"])
		return "ok"
	case "sleep":
		time.Sleep(sleepLimit)
		return "ok"
	case "detach":
		if f.detached {
			return "denied the fixture starts at most one child"
		}
		f.detached = true
		cmd := exec.Command(os.Args[0], childFlag, a["beat"])
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		if err := cmd.Start(); err != nil {
			return denied(err)
		}
		// The child is never waited for: it is the engine's to end.
		return fmt.Sprintf("ok %d", cmd.Process.Pid)
	}
	return "denied unknown tool " + p.Name
}

func denied(err error) string { return "denied " + err.Error() }

// runChild is the detached child: it rewrites beat every beatEvery until
// childLimit, so a test can tell whether it still runs.
func runChild(beat string) {
	deadline := time.Now().Add(childLimit)
	for n := 0; time.Now().Before(deadline); n++ {
		_ = os.WriteFile(beat, []byte(fmt.Sprint(n)), 0o600)
		time.Sleep(beatEvery)
	}
}
