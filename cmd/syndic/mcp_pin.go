package main

// `syndic mcp inspect` and `syndic mcp pin`: the operator's commands to see a
// server's tools and to pin them (v9 delta, section 2, "Pins"). Neither runs
// inside a turn, and neither calls a tool: they only list.

import (
	"bufio"
	"context"
	"encoding/json"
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
	"github.com/boldfield/syndic/internal/mcp"
	"github.com/boldfield/syndic/internal/mcp/client"
	"github.com/boldfield/syndic/internal/mcp/remote"
)

// mcpListTimeout bounds one listing.
const mcpListTimeout = 2 * time.Minute

// mcpLister lists one server's tools. It is a variable so tests list without
// a server.
var mcpLister = listRemoteServer

// mcpTarget is a roster, the server named on the command line and the bounds
// a listing is held to.
type mcpTarget struct {
	name    string
	srv     config.MCPServer
	opts    mcp.ListOptions
	pinPath string
	secrets config.SecretResolver
}

// loadMCPTarget loads and validates the roster and finds the named server.
func loadMCPTarget(rosterFlag, secretsFlag, name string) (*mcpTarget, int) {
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
	var srv config.MCPServer
	ok := false
	if r.MCP != nil {
		srv, ok = r.MCP.Servers[name]
	}
	if !ok {
		fmt.Fprintf(os.Stderr, "error: no mcp server %q in the roster\n", name)
		return nil, 2
	}
	t := &mcpTarget{
		name:    name,
		srv:     srv,
		pinPath: filepath.Join(filepath.Dir(rosterPath), mcp.PinFileName),
		secrets: config.NewEnvFileResolver(resolveSecretsDir(secretsFlag)),
	}
	if r.MCP.MaxTools != nil {
		t.opts.MaxTools = *r.MCP.MaxTools
	}
	if r.MCP.MaxDefinitionBytes != nil {
		t.opts.MaxDefinitionBytes = *r.MCP.MaxDefinitionBytes
	}
	return t, 0
}

func (t *mcpTarget) list() (*mcp.Listing, error) {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, mcpListTimeout)
	defer cancel()
	return mcpLister(ctx, t.name, t.srv, t.secrets, t.opts)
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

// listRemoteServer lists a remote server's tools through the remote
// transport, under the revision the roster names or the one detected.
func listRemoteServer(ctx context.Context, name string, cfg config.MCPServer, secrets config.SecretResolver, opts mcp.ListOptions) (*mcp.Listing, error) {
	if cfg.Transport != "http" {
		return nil, fmt.Errorf("mcp server %q is a local server; only a remote server can be listed here", name)
	}
	var cred *mcp.Credential
	if cfg.Auth != nil {
		val, err := secrets.Resolve(*cfg.Auth)
		if err != nil {
			return nil, fmt.Errorf("auth secret: %w", err)
		}
		if cred, err = mcp.ParseStaticCredential(cfg.URL, val); err != nil {
			return nil, fmt.Errorf("auth secret: %w", err)
		}
	}
	tr, err := remote.NewTransport(remote.Config{URL: cfg.URL, AddressAllow: cfg.AddressAllow, AuthOrigins: cfg.AuthOrigins, Credential: cred})
	if err != nil {
		return nil, err
	}
	protocol := cfg.Protocol
	if protocol == "" {
		protocol = mcp.ProtocolAuto
	}
	info := client.DefaultClientInfo()
	var n int64
	next := func() int64 { n++; return n }
	cur := &client.CurrentHTTP{URL: cfg.URL, Transport: tr, Info: info}
	d := client.DiscoverHTTP(ctx, protocol, cur)
	switch d.Outcome {
	case mcp.OutcomeCurrent:
		return mcp.ListTools(func(cursor string) (json.RawMessage, error) {
			rep, err := cur.Send(ctx, next(), "tools/list", mcpListParams(cursor))
			if err != nil {
				return nil, err
			}
			return mcpResult(rep)
		}, opts)
	case mcp.OutcomeLegacy:
		sess, err := client.OpenLegacyHTTP(ctx, client.LegacyHTTPConfig{URL: cfg.URL, Transport: tr, Info: info})
		if err != nil {
			return nil, err
		}
		defer sess.Close(context.WithoutCancel(ctx))
		return mcp.ListTools(func(cursor string) (json.RawMessage, error) {
			rep, err := sess.Call(ctx, "tools/list", mcpListParams(cursor))
			if err != nil {
				return nil, err
			}
			return mcpResult(rep)
		}, opts)
	}
	if d.Err != nil {
		return nil, d.Err
	}
	return nil, errors.New(d.Reason)
}

func mcpListParams(cursor string) json.RawMessage {
	if cursor == "" {
		return json.RawMessage(`{}`)
	}
	b, _ := json.Marshal(map[string]string{"cursor": cursor})
	return b
}

func mcpResult(rep client.HTTPReply) (json.RawMessage, error) {
	if e := rep.Response.Error; e != nil {
		return nil, fmt.Errorf("server error: %w", e)
	}
	return rep.Response.Result, nil
}

// say writes to a command's output; a failed write to the terminal has no
// recovery.
func say(w io.Writer, format string, args ...any) {
	_, _ = fmt.Fprintf(w, format, args...)
}
