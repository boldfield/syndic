package main

// `syndic mcp clear-provenance`: the operator's statement that a server no
// longer holds workspace content (v9 delta, section 8, "Clearing").

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/lockfile"
	"github.com/boldfield/syndic/internal/mcp/local"
)

// mcpRemoveAll deletes a marked directory. It is a variable so tests can fail
// a deletion.
var mcpRemoveAll = os.RemoveAll

// cmdMCPClearProvenance is `syndic mcp clear-provenance <server>`. It acts on
// the server's destination under every roster name that has it, and on every
// marked persistent directory of those servers.
func cmdMCPClearProvenance(args []string) int {
	fs := flag.NewFlagSet("mcp clear-provenance", flag.ContinueOnError)
	fs.Usage = func() {
		fmt.Fprintf(os.Stderr, "usage: syndic mcp clear-provenance [options] <server>\n")
		fs.PrintDefaults()
	}
	rosterFlag := fs.String("roster", "", "path to roster TOML file (default: ./syndic.toml or $XDG_CONFIG_HOME/syndic/syndic.toml)")
	journalFlag := fs.String("journal", "", "path to journal database (default: $XDG_DATA_HOME/syndic/journal.sqlite)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 1 {
		fs.Usage()
		return 2
	}
	name := fs.Arg(0)

	r, err := config.Load(resolveRosterPath(*rosterFlag))
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: failed to load roster: %v\n", err)
		return 2
	}
	if err := r.Validate(); err != nil {
		fmt.Fprintf(os.Stderr, "error: roster validation failed:\n%v\n", err)
		return 2
	}
	var srv config.MCPServer
	ok := false
	if r.MCP != nil {
		srv, ok = r.MCP.Servers[name]
	}
	if !ok {
		fmt.Fprintf(os.Stderr, "error: no mcp server %q in the roster\n", name)
		return 2
	}
	destination := config.MCPDestination(srv)
	var names []string
	for n, s := range r.MCP.Servers {
		if config.MCPDestination(s) == destination {
			names = append(names, n)
		}
	}
	sort.Strings(names)

	paths, err := lockfile.Resolve(os.Getenv, os.Getenv("HOME"))
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: failed to resolve runtime paths: %v\n", err)
		return 1
	}
	lock, err := lockfile.Acquire(paths.Lock, time.Now())
	if err != nil {
		var held *lockfile.HeldError
		if errors.As(err, &held) {
			fmt.Fprintf(os.Stderr, "error: an engine (PID %d) is running; stop it before clearing provenance\n", held.Holder.PID)
			return 5
		}
		fmt.Fprintf(os.Stderr, "error: failed to acquire engine lock: %v\n", err)
		return 1
	}
	defer func() {
		if err := lock.Release(); err != nil {
			fmt.Fprintf(os.Stderr, "warning: failed to release engine lock: %v\n", err)
		}
	}()

	jnl := resolveJournalPath(*journalFlag)
	if err := os.MkdirAll(filepath.Dir(jnl), 0o700); err != nil {
		fmt.Fprintf(os.Stderr, "error: failed to create journal directory: %v\n", err)
		return 1
	}
	db, err := journal.Open(jnl)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: failed to open journal: %v\n", err)
		return 1
	}
	defer func() { _ = db.Close() }()
	store := journal.NewStore(db)

	persistent := filepath.Join(paths.Dir, local.StateSubdir, "persistent")
	return clearProvenance(store, names, destination, persistent)
}

// clearProvenance refuses while an instance of any of the servers is
// unresolved, then journals the first record for each, deletes every marked
// directory, and only if every deletion succeeded journals the second.
func clearProvenance(store *journal.Store, servers []string, destination, persistentRoot string) int {
	var dirs []string
	refused := false
	err := store.Tx(func(tx *journal.Tx) error {
		for _, s := range servers {
			inst, err := tx.UnresolvedMCPInstances(s)
			if err != nil {
				return err
			}
			for _, i := range inst {
				refused = true
				if i.ContainmentUnverified() {
					fmt.Fprintf(os.Stderr, "error: server %q: containment of instance %s is unverified; an engine start must resolve it first\n", s, i.ID)
				} else {
					fmt.Fprintf(os.Stderr, "error: server %q: instance %s is unresolved; an engine start must resolve it first\n", s, i.ID)
				}
			}
		}
		if refused {
			return nil
		}
		marks, err := tx.MCPMarksInForce()
		if err != nil {
			return err
		}
		for _, d := range marks.Directories {
			for _, s := range servers {
				if d.Server == s {
					dirs = append(dirs, d.Directory)
				}
			}
		}
		for _, s := range servers {
			if err := tx.RecordMCPProvenanceClearStarted(s, destination); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}
	if refused {
		return 4
	}

	failed := false
	for _, key := range dirs {
		if key == "" || key != filepath.Base(key) || key == "." || key == ".." {
			fmt.Fprintf(os.Stderr, "error: marked directory key %q is not a valid key\n", key)
			failed = true
			continue
		}
		if err := mcpRemoveAll(filepath.Join(persistentRoot, key)); err != nil {
			fmt.Fprintf(os.Stderr, "error: delete directory %s: %v\n", key, err)
			failed = true
		}
	}
	if failed {
		fmt.Fprintln(os.Stderr, "error: not every directory was deleted; every mark stays in force; run the command again")
		return 1
	}

	if err := store.Tx(func(tx *journal.Tx) error {
		for _, s := range servers {
			if err := tx.RecordMCPProvenanceCleared(s, destination); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}
	fmt.Printf("cleared provenance of %s (%d directories deleted)\n", destination, len(dirs))
	return 0
}
