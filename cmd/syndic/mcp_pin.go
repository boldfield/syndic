package main

// `syndic mcp inspect` and `syndic mcp pin`: the operator's commands to see a
// server's tools and to pin them (v9 delta, section 2, "Pins"). Neither runs
// inside a turn, and neither calls a tool: they only list.

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/mcp"
	"github.com/boldfield/syndic/internal/mcp/client"
	"github.com/boldfield/syndic/internal/mcp/local"
	"github.com/boldfield/syndic/internal/sandbox"
)

// mcpLister lists one server's tools. It is a variable so tests list without
// a server.
var mcpLister = listServer

// mcpTarget is a roster, the server named on the command line and the bounds
// a listing is held to.
type mcpTarget struct {
	name    string
	srv     config.MCPServer
	roster  *config.Roster
	opts    mcp.ListOptions
	pinPath string
	secrets config.SecretResolver
	// secretsDir holds the secret store `syndic mcp login` writes.
	secretsDir string
}

// loadMCPRoster loads and validates the roster and builds the target's shared
// parts: everything but the server.
func loadMCPRoster(rosterFlag, secretsFlag string) (*mcpTarget, int) {
	rosterPath := resolveRosterPath(rosterFlag)
	r, err := config.Load(rosterPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: failed to load roster: %v\n", err)
		return nil, 2
	}
	if err := r.Validate(); err != nil {
		fmt.Fprintf(os.Stderr, "error: roster validation failed:\n%v\n", err)
		return nil, 2
	}
	t := &mcpTarget{
		roster:  r,
		pinPath: filepath.Join(filepath.Dir(rosterPath), mcp.PinFileName),
		secrets: config.NewEnvFileResolver(resolveSecretsDir(secretsFlag)),

		secretsDir: resolveSecretsDir(secretsFlag),
	}
	if r.MCP != nil && r.MCP.MaxTools != nil {
		t.opts.MaxTools = *r.MCP.MaxTools
	}
	if r.MCP != nil && r.MCP.MaxDefinitionBytes != nil {
		t.opts.MaxDefinitionBytes = *r.MCP.MaxDefinitionBytes
	}
	return t, 0
}

// forServer returns a copy of the target for one server of the roster.
func (t *mcpTarget) forServer(name string) (*mcpTarget, bool) {
	if t.roster.MCP == nil {
		return nil, false
	}
	srv, ok := t.roster.MCP.Servers[name]
	if !ok {
		return nil, false
	}
	c := *t
	c.name, c.srv = name, srv
	return &c, true
}

// loadMCPTarget loads and validates the roster and finds the named server.
func loadMCPTarget(rosterFlag, secretsFlag, name string) (*mcpTarget, int) {
	base, code := loadMCPRoster(rosterFlag, secretsFlag)
	if base == nil {
		return nil, code
	}
	t, ok := base.forServer(name)
	if !ok {
		fmt.Fprintf(os.Stderr, "error: no mcp server %q in the roster\n", name)
		return nil, 2
	}
	return t, 0
}

func (t *mcpTarget) list() (*mcp.Listing, error) {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	return mcpLister(ctx, t)
}

func mcpFlags(name string) (*flag.FlagSet, *string, *string) {
	fs := flag.NewFlagSet("mcp "+name, flag.ContinueOnError)
	fs.Usage = func() {
		fmt.Fprintf(os.Stderr, "usage: syndic mcp %s [options] <server>\n", name)
		fs.PrintDefaults()
	}
	roster := fs.String("roster", "", "path to roster TOML file (default: ./syndic.toml or $XDG_CONFIG_HOME/syndic/syndic.toml)")
	secrets := fs.String("secrets-dir", "", "directory for the secret store (default: $XDG_CONFIG_HOME/syndic/secrets)")
	return fs, roster, secrets
}

// cmdMCPInspect is `syndic mcp inspect <server>`.
func cmdMCPInspect(args []string) int {
	fs, roster, secrets := mcpFlags("inspect")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 1 {
		fs.Usage()
		return 2
	}
	t, code := loadMCPTarget(*roster, *secrets, fs.Arg(0))
	if t == nil {
		return code
	}
	ls, err := t.list()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}
	writeInspect(os.Stdout, t, ls)
	return 0
}

// writeInspect prints each listed tool with its class in the roster, its
// annotations and its definition.
func writeInspect(w io.Writer, t *mcpTarget, ls *mcp.Listing) {
	say(w, "%s: %d tools\n", t.name, len(ls.Tools))
	for _, lt := range ls.Tools {
		name := lt.Name
		if name == "" {
			name = "(unnamed)"
		}
		class := t.srv.Tools[lt.Name]
		if class == "" {
			class = "not in the roster"
		}
		say(w, "\n%s [%s]\n", name, class)
		if ann := lt.Annotations(); ann != nil {
			say(w, "  annotations: %s\n", ann)
		}
		if lt.NotOffered != nil {
			say(w, "  not offered: %s\n", lt.NotOffered.Error())
			continue
		}
		say(w, "  pin: %s\n  definition: %s\n", lt.Definition.Pin, lt.Definition.Bytes)
	}
}

// cmdMCPPin is `syndic mcp pin <server>`.
func cmdMCPPin(args []string) int {
	fs, roster, secrets := mcpFlags("pin")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 1 {
		fs.Usage()
		return 2
	}
	t, code := loadMCPTarget(*roster, *secrets, fs.Arg(0))
	if t == nil {
		return code
	}
	ls, err := t.list()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}
	return runPin(t, ls, bufio.NewReader(os.Stdin), os.Stdout, os.Stderr)
}

// runPin records the pin of each tool the roster names. Where a tool has a
// different pin it shows the difference and asks before replacing it; a
// pin not confirmed is left as it was. The pin file is written once, and only
// when something changed.
func runPin(t *mcpTarget, ls *mcp.Listing, in *bufio.Reader, out, errw io.Writer) int {
	snap, _, err := mcp.LoadMax(t.pinPath, t.opts.MaxDefinitionBytes)
	if err != nil {
		say(errw, "error: %v\n", err)
		return 1
	}
	listed := map[string]mcp.ListedTool{}
	for _, lt := range ls.Tools {
		if lt.Name != "" {
			listed[lt.Name] = lt
		}
	}
	names := make([]string, 0, len(t.srv.Tools))
	for n := range t.srv.Tools {
		names = append(names, n)
	}
	sort.Strings(names)

	status, changed := 0, false
	for _, name := range names {
		lt, ok := listed[name]
		switch {
		case !ok:
			say(errw, "%s: not in the server's listing; not pinned\n", name)
			status = 1
			continue
		case lt.Definition == nil:
			say(errw, "%s: %v; not pinned\n", name, lt.NotOffered)
			status = 1
			continue
		}
		old, oldPin, had := snap.Lookup(t.name, name)
		switch {
		case !had:
			say(out, "%s: pinned %s\n", name, lt.Definition.Pin)
		case oldPin == lt.Definition.Pin:
			say(out, "%s: already pinned\n", name)
			continue
		default:
			say(out, "%s: the server's definition differs from the pin\n%s", name, mcp.Diff(old, lt.Definition.Bytes))
			if !confirm(in, out, fmt.Sprintf("Replace the pin of %s? [y/N] ", name)) {
				say(out, "%s: pin unchanged\n", name)
				continue
			}
			say(out, "%s: pin replaced %s\n", name, lt.Definition.Pin)
		}
		next, err := snap.Set(t.name, lt.Definition)
		if err != nil {
			say(errw, "error: %v\n", err)
			return 1
		}
		snap, changed = next, true
	}
	if changed {
		if err := snap.Save(t.pinPath); err != nil {
			say(errw, "error: %v\n", err)
			return 1
		}
	}
	return status
}

// confirm asks a yes/no question; only "y" or "yes" confirms, and end of
// input does not.
func confirm(in *bufio.Reader, out io.Writer, prompt string) bool {
	say(out, "%s", prompt)
	line, _ := in.ReadString('\n')
	switch strings.ToLower(strings.TrimSpace(line)) {
	case "y", "yes":
		return true
	}
	return false
}

// listServer lists a server's tools: a remote server through the remote
// transport, a local one through a listing instance that ends after the
// listing and receives no tool call. Each is bound by the server's timeout_s.
func listServer(ctx context.Context, t *mcpTarget) (*mcp.Listing, error) {
	switch t.srv.Transport {
	case "http":
		timeout := time.Duration(config.DefaultMCPTimeoutS) * time.Second
		if t.srv.TimeoutS != nil {
			timeout = time.Duration(*t.srv.TimeoutS) * time.Second
		}
		ctx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		l := &client.RemoteLister{Secrets: t.secrets, Tokens: client.LoginTokens(client.NewLoginStore(t.secretsDir), nil)}
		got, err := l.List(ctx, t.name, t.srv, t.opts)
		return got.Listing, err
	case "stdio":
		return listLocalServer(ctx, t)
	}
	return nil, fmt.Errorf("mcp server %q has no transport that can be listed", t.name)
}

// adjustListing, when set, changes the options a local listing is built from.
// It is nil outside tests, which replace the sandbox backend.
var adjustListing func(*local.RunOptions)

// listLocalServer lists a local server through the run's local lister, built
// here with no engine: its journal and state directories are temporary, and
// the daemon's journal is not touched.
func listLocalServer(ctx context.Context, t *mcpTarget) (*mcp.Listing, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	if exe, err = filepath.Abs(exe); err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp("", "syndic-mcp-")
	if err != nil {
		return nil, err
	}
	keep := false
	defer func() {
		if keep {
			say(os.Stderr, "a server may still be running; its directories are kept in %s\n", dir)
			return
		}
		_ = os.RemoveAll(dir)
	}()
	db, err := journal.Open(filepath.Join(dir, "journal.sqlite"))
	if err != nil {
		return nil, fmt.Errorf("journal: %w", err)
	}
	defer func() { _ = db.Close() }()
	o := local.RunOptions{
		Roster:     t.roster,
		Supervisor: sandbox.Supervisor{Command: []string{exe, sandbox.SupervisorArg}},
		NewBackend: platformBackend,
		SelfTest: sandbox.SelfTestConfig{StateDir: dir, Helper: exe, Network: func() (sandbox.NetworkFixture, error) {
			return sandbox.SelfTestNetwork(listingProxyNetwork == "unix", listingProxyAddr)
		}},
		Journal:      journal.NewStore(db),
		Secrets:      t.secrets,
		StateDir:     dir,
		TempRoot:     dir,
		ProxyNetwork: listingProxyNetwork,
		ProxyAddr:    listingProxyAddr,
		Notice:       func(line string) { say(os.Stderr, "%s\n", line) },
	}
	if adjustListing != nil {
		adjustListing(&o)
	}
	l, err := local.NewRun(ctx, o)
	if err != nil {
		return nil, err
	}
	got, err := l.List(ctx, t.name, t.srv, t.opts)
	keep = errors.Is(err, mcp.ErrContainmentUnverified)
	return got.Listing, err
}

// say writes to a command's output; a failed write to the terminal has no
// recovery.
func say(w io.Writer, format string, args ...any) {
	_, _ = fmt.Fprintf(w, format, args...)
}
