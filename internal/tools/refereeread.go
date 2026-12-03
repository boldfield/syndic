package tools

import (
	"encoding/json"
	"fmt"

	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/workspace"
)

// RefereeReader serves a command referee's reads (v7 delta section 6,
// "Reads"). It answers read_file, list_dir and search_files from the turn's
// record and its staged overlay as they stand, under the same confinement,
// protected-path and size rules as a participant's read. It never reads the
// live tree: a path the record does not hold reads "not found", nothing is
// observed, and no snapshot_version changes. It journals nothing; the engine
// journals each read under its decision.
type RefereeReader struct {
	t   *ReadTools
	lim CallLimit
}

// NewRefereeReader returns a reader for turnID over the record and overlay as
// they stand now: later observations and staging changes are not seen, so the
// view is the one the decision began with. maxResultBytes <= 0 selects
// DefaultMaxResultBytes; the limit is fixed for the reader, not per call.
func NewRefereeReader(j *journal.Store, fs *workspace.Confined, turnID string, maxResultBytes int) (*RefereeReader, error) {
	t := NewReadTools(j, fs, turnID, "")
	t.recordOnly = true
	f := &frozenView{obs: map[string]journal.Observation{}, staging: map[string]string{}}
	err := j.Tx(func(tx *journal.Tx) error {
		obs, err := tx.Observations(turnID)
		if err != nil {
			return err
		}
		for _, o := range obs {
			f.obs[o.Path] = o
		}
		st, err := tx.Staging(turnID)
		if err != nil {
			return err
		}
		for _, e := range st {
			f.staging[e.Path] = e.NewSHA256
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("tools: freeze referee view: %w", err)
	}
	t.frozen = f
	return &RefereeReader{t: t, lim: CallLimit{Bytes: maxResultBytes}}, nil
}

// Read executes the named read tool. A failure the referee is told about is a
// Result with an ErrorCode; any other error is a failure of the engine.
func (r *RefereeReader) Read(name string, raw json.RawMessage) (Result, error) {
	var content []byte
	var err error
	switch name {
	case NameReadFile:
		content, err = r.t.readFile(r.lim, raw)
	case NameListDir:
		content, err = r.t.listDir(r.lim, raw)
	case NameSearchFiles:
		content, err = r.t.searchFiles(r.lim, raw)
	default:
		return Result{}, fmt.Errorf("tools: %q is not a read tool", name)
	}
	res, _, err := outcome(content, err)
	return res, err
}
