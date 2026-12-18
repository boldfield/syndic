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

// sandboxStateOfManifest reads the backend the manifest's exec_sandbox
// records: the unconfined backend means "none", any other named backend means
// "required". The writer records the backend as null when none was available,
// which gives no setting.
func sandboxStateOfManifest(manifest []byte) string {
	var m struct {
		ExecSandbox *struct {
			Backend *string `json:"backend"`
		} `json:"exec_sandbox"`
	}
	if len(manifest) == 0 || json.Unmarshal(manifest, &m) != nil || m.ExecSandbox == nil || m.ExecSandbox.Backend == nil || *m.ExecSandbox.Backend == "" {
		return TurnSandboxUnknown
	}
	if *m.ExecSandbox.Backend == sandbox.NoneName {
		return journal.TurnSandboxNone
	}
	return journal.TurnSandboxRequired
}
