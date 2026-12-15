package main

// `syndic mcp status`: one report of every MCP server's listing against the
// pin file. It is the listing `syndic mcp inspect` performs and the comparison
// `syndic mcp pin` and the engine make, run for each server and printed
// briefly. It reads the roster, the pin file and the secret store and contacts
// the servers; it writes no file, opens no journal and does not contact the
// daemon. It does not apply the engine's unsupported_schema check, which is
// reported in the participants reply.

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"sort"

	"github.com/boldfield/syndic/internal/mcp"
)

// The states of a tool the roster names, in the order of precedence; the
// words are the engine's where it has one.
const (
	statusListingFailed = "listing_failed"
	statusAbsent        = "absent_from_listing"
	statusNotOffered    = "not_offered"
	statusPinFileBad    = "pin_file_invalid"
	statusNoPin         = "no_pin"
	statusPinMismatch   = "pin_mismatch"
	statusOK            = "ok"
)

// statusOrder is the order the summary names the non-ok states in.
var statusOrder = []string{statusAbsent, statusNotOffered, statusPinFileBad, statusNoPin, statusPinMismatch}

// classifyMCPTools gives each tool the roster names for the server exactly one
// state. A nil snap means the pin file could not be loaded.
func classifyMCPTools(server string, tools map[string]string, ls *mcp.Listing, listErr error, snap *mcp.Snapshot) map[string]string {
	states := make(map[string]string, len(tools))
	listed := map[string]mcp.ListedTool{}
	if ls != nil {
		for _, lt := range ls.Tools {
			if lt.Name != "" {
				listed[lt.Name] = lt
			}
		}
	}
	for name := range tools {
		lt, ok := listed[name]
		switch {
		case listErr != nil:
			states[name] = statusListingFailed
		case !ok:
			states[name] = statusAbsent
		case lt.Definition == nil:
			states[name] = statusNotOffered
		case snap == nil:
			states[name] = statusPinFileBad
		default:
			_, pin, had := snap.Lookup(server, name)
			switch {
			case !had:
				states[name] = statusNoPin
			case pin != lt.Definition.Pin:
				states[name] = statusPinMismatch
			default:
				states[name] = statusOK
			}
		}
	}
	return states
}

// writeMCPStatus prints one server's summary line and a line for each tool
// that is not ok. It reports whether everything was ok.
func writeMCPStatus(w io.Writer, server string, ls *mcp.Listing, listErr error, states map[string]string) bool {
	if listErr != nil {
		say(w, "%s: %s: %v\n", server, statusListingFailed, listErr)
		return false
	}
	counts := map[string]int{}
	var bad []string
	for name, st := range states {
		counts[st]++
		if st != statusOK {
			bad = append(bad, name)
		}
	}
	sort.Strings(bad)
	line := fmt.Sprintf("%s: %d listed, %d in the roster, %d ok", server, len(ls.Tools), len(states), counts[statusOK])
	for _, st := range statusOrder {
		if counts[st] > 0 {
			line += fmt.Sprintf(", %d %s", counts[st], st)
		}
	}
	say(w, "%s\n", line)
	notOffered := map[string]error{}
	for _, lt := range ls.Tools {
		if lt.Definition == nil {
			notOffered[lt.Name] = lt.NotOffered
		}
	}
	for _, name := range bad {
		if states[name] == statusNotOffered && notOffered[name] != nil {
			say(w, "  %s: %s: %v\n", name, states[name], notOffered[name])
			continue
		}
		say(w, "  %s: %s\n", name, states[name])
	}
	if counts[statusNoPin] > 0 || counts[statusPinMismatch] > 0 {
		say(w, "  run: syndic mcp pin %s\n", server)
	}
	return len(bad) == 0
}

// cmdMCPStatus is `syndic mcp status [<server>...]`.
func cmdMCPStatus(args []string) int {
	fs, roster, secrets := mcpFlags("status")
	fs.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: syndic mcp status [options] [<server>...]")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return 2
	}
	base, code := loadMCPRoster(*roster, *secrets)
	if base == nil {
		return code
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	return runMCPStatus(ctx, base, fs.Args(), os.Stdout, os.Stderr)
}

// runMCPStatus lists each server and reports it against the pin file.
func runMCPStatus(ctx context.Context, base *mcpTarget, names []string, out, errw io.Writer) int {
	if base.roster.MCP == nil || len(base.roster.MCP.Servers) == 0 {
		if len(names) == 0 {
			say(out, "no mcp servers in the roster\n")
			return 0
		}
	}
	if len(names) == 0 {
		for n := range base.roster.MCP.Servers {
			names = append(names, n)
		}
		sort.Strings(names)
	}
	targets := make([]*mcpTarget, 0, len(names))
	for _, n := range names {
		t, ok := base.forServer(n)
		if !ok {
			say(errw, "error: no mcp server %q in the roster\n", n)
			return 2
		}
		targets = append(targets, t)
	}
	snap, _, err := mcp.LoadMax(base.pinPath, base.opts.MaxDefinitionBytes)
	if err != nil {
		say(errw, "error: %v\n", err)
		snap = nil
	}
	status := 0
	for _, t := range targets {
		ls, listErr := mcpLister(ctx, t)
		if listErr != nil && ctx.Err() != nil {
			say(errw, "error: interrupted\n")
			return 1
		}
		if listErr == nil && ls == nil {
			ls = &mcp.Listing{}
		}
		states := classifyMCPTools(t.name, t.srv.Tools, ls, listErr, snap)
		if !writeMCPStatus(out, t.name, ls, listErr, states) {
			status = 1
		}
	}
	return status
}
