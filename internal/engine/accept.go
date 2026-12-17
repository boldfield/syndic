package engine

import (
	"errors"
	"fmt"
	"sort"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/transport"
)

// The acceptance phase (v12 delta, section 2). A start has one phase in which
// it can refuse the roster; AcceptRoster is that phase, and a start and
// `syndicd -check` run it through this one function so they agree by
// construction. It sends no request, runs no self-test and probes no model.

// AcceptInput is what the acceptance phase reads. Each field is one of the
// inputs the phase depends on, given explicitly.
type AcceptInput struct {
	// RosterBytes is the roster file, read once. They are what is parsed.
	RosterBytes []byte
	// Marks reads the MCP marks in force from the journal (step 2). An error
	// is not a refusal of the roster.
	Marks func() (journal.MCPMarks, error)
	// Backend determines the sandbox backend and its capabilities by the
	// support probe, and returns the refusals that depend on the roster and
	// the backend (step 4) as a *RosterError.
	Backend func(*config.Roster) (*execState, error)
	// NewAdapter constructs the adapter of a participant (step 5).
	NewAdapter func(p config.Participant, ep config.EndpointProfile) (transport.Adapter, string, error)
}

// AcceptInput returns the acceptance inputs of this engine for the roster
// bytes: the journal's marks, the engine's backend determination and its
// adapter constructor. A start and the check give the phase the same ones.
func (e *Engine) AcceptInput(rosterBytes []byte) AcceptInput {
	return AcceptInput{
		RosterBytes: rosterBytes,
		Marks:       e.readMCPMarks,
		Backend:     e.prepareExec,
		NewAdapter:  e.newAdapter,
	}
}

// Accepted is the result of an accepting phase.
type Accepted struct {
	Roster   *config.Roster
	Exec     *execState
	Adapters map[string]transport.Adapter
	Versions map[string]string
}

// AcceptRoster runs the five steps in order and returns the accepted roster or
// an error. A refusal of the roster is a *RosterError whose lines are sorted
// bytewise (RefusalLines); any other error is not a refusal of the roster.
func AcceptRoster(in AcceptInput) (*Accepted, error) {
	// 1. Parse the buffer.
	roster, err := config.Parse(in.RosterBytes)
	if err != nil {
		return nil, refusalOf([]error{err})
	}
	// 2. The marks, before any preset is checked.
	marks, err := in.Marks()
	if err != nil {
		return nil, fmt.Errorf("read file-holding marks: %w", err)
	}
	setMCPMarks(roster, marks)
	// 3. Validate against the marks.
	if err := roster.Validate(); err != nil {
		return nil, refusalOf([]error{err})
	}
	// 4. Refusals of exec preparation.
	execSt, err := in.Backend(roster)
	if err != nil {
		return nil, err
	}
	// 5. The adapter of every participant; a referee or selector identity is
	// not built here and degrades at a start.
	adapters := make(map[string]transport.Adapter, len(roster.Participants))
	versions := make(map[string]string, len(roster.Participants))
	var refused []error
	for _, p := range roster.Participants {
		var ep config.EndpointProfile
		for _, candidate := range roster.Endpoints {
			if candidate.Name == p.Endpoint {
				ep = candidate
				break
			}
		}
		adapter, version, err := in.NewAdapter(p, ep)
		if err != nil {
			refused = append(refused, fmt.Errorf("adapter for participant %q: %w", p.ID, err))
			continue
		}
		adapters[p.ID] = adapter
		versions[p.ID] = version
	}
	if len(refused) > 0 {
		return nil, refusalOf(refused)
	}
	return &Accepted{Roster: roster, Exec: execSt, Adapters: adapters, Versions: versions}, nil
}

// leafErrors flattens err to its leaf errors.
func leafErrors(err error, into []error) []error {
	if err == nil {
		return into
	}
	if j, ok := err.(interface{ Unwrap() []error }); ok {
		for _, inner := range j.Unwrap() {
			into = leafErrors(inner, into)
		}
		return into
	}
	return append(into, err)
}

// refusalOf flattens errs to their leaf refusals, sorted bytewise.
func refusalOf(errs []error) *RosterError {
	var leaves []error
	for _, err := range errs {
		leaves = leafErrors(err, leaves)
	}
	sort.SliceStable(leaves, func(i, j int) bool { return leaves[i].Error() < leaves[j].Error() })
	return &RosterError{Err: errors.Join(leaves...)}
}

// RefusalLines returns the sorted refusal lines of err when it is a refusal of
// the roster, and nil otherwise.
func RefusalLines(err error) []string {
	var re *RosterError
	if !errors.As(err, &re) {
		return nil
	}
	var lines []string
	for _, leaf := range leafErrors(re.Err, nil) {
		lines = append(lines, leaf.Error())
	}
	return lines
}

// setMCPMarks sets the marks of the journal on the roster.
func setMCPMarks(roster *config.Roster, marks journal.MCPMarks) {
	dirs := map[string][]string{}
	for _, d := range marks.Directories {
		dirs[d.Server] = append(dirs[d.Server], d.Directory)
	}
	roster.SetMCPMarks(config.NewMCPMarks(marks.Destinations, dirs))
}
