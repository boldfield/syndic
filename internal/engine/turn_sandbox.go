package engine

import (
	"encoding/json"

	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/sandbox"
)

// TurnSandboxUnknown is the sandbox state of a turn from before the migration
// whose admitting run's manifest does not give the roster's setting (v26
// delta, section 4).
const TurnSandboxUnknown = "unknown"

// SandboxStateOfTurn is the sandbox state of a turn: "required", "none" or
// "unknown" (v26 delta, section 4). A turn with a recorded state has it. A
// turn with an empty column, one from before the migration, has the state its
// own run's manifest gives, derived each time and written nowhere; the roster
// loaded now is never read. The state is "unknown" when the manifest has no
// exec_sandbox, when the run has no manifest, and when the manifest or the run
// cannot be read.
func SandboxStateOfTurn(store *journal.Store, row *journal.TurnRow) string {
	if row.SandboxState != "" {
		return row.SandboxState
	}
	run, err := store.GetRun(row.RunID)
	if err != nil || run == nil {
		return TurnSandboxUnknown
	}
	return sandboxStateOfManifest(run.Manifest)
}

// sandboxStateOfManifest reads the exec_sandbox the manifest records: the
// unconfined backend means "none", any other backend means "required". The
// writer records the backend as null when the roster's setting was "required"
// and no backend was available (under "none" the backend is always the
// unconfined one), so a null backend is "required" too. A manifest without an
// exec_sandbox, or one whose exec_sandbox has no backend member, gives no
// setting.
func sandboxStateOfManifest(manifest []byte) string {
	var top struct {
		ExecSandbox map[string]json.RawMessage `json:"exec_sandbox"`
	}
	if len(manifest) == 0 || json.Unmarshal(manifest, &top) != nil {
		return TurnSandboxUnknown
	}
	raw, ok := top.ExecSandbox["backend"]
	if !ok {
		return TurnSandboxUnknown
	}
	var backend *string
	if json.Unmarshal(raw, &backend) != nil {
		return TurnSandboxUnknown
	}
	if backend != nil && *backend == sandbox.NoneName {
		return journal.TurnSandboxNone
	}
	return journal.TurnSandboxRequired
}
