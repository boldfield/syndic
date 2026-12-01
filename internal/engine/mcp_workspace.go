package engine

import (
	"github.com/boldfield/syndic/internal/mcp"
	"github.com/boldfield/syndic/internal/observation"
	"github.com/boldfield/syndic/internal/scratch"
	"github.com/boldfield/syndic/internal/workspace"
)

// mcpWorkspaceSource is the source of the workspace copy of a local server
// with workspace = "scratch" for caller's calls in t (v9 delta, section 6,
// "The workspace copy"): the copy is built as v7 builds a command's scratch
// directory, under the caller's overlay at the time of the build.
func (e *Engine) mcpWorkspaceSource(fs *workspace.Confined, t *openTurn, caller, attemptID string) *mcp.WorkspaceSource {
	rec := scratch.Record{Journal: e.store, Store: observation.NewStore(e.store), FS: fs, TurnID: t.id, AttemptID: attemptID}
	return &mcp.WorkspaceSource{
		Overlay: func() (string, error) {
			staged, err := e.execOverlay(t, caller)
			if err != nil {
				return "", err
			}
			return scratch.OverlayHash(rec, scratch.Overlay(staged))
		},
		Build: func(dir string) (mcp.WorkspaceView, error) {
			staged, err := e.execOverlay(t, caller)
			if err != nil {
				return mcp.WorkspaceView{}, err
			}
			ex := e.roster.ExecSettings()
			view, err := scratch.Build(dir, rec, scratch.Overlay(staged),
				scratch.Config{MaxBytes: ex.MaxWorkspaceBytes, MaxFiles: int64(ex.MaxWorkspaceFiles), Exclude: ex.Exclude, SubmitTime: t.submitTime})
			if err != nil {
				return mcp.WorkspaceView{}, err
			}
			return mcp.WorkspaceView{SnapshotVersion: view.SnapshotVersion, OverlaySHA256: view.OverlaySHA256, ModesSHA256: view.ModesSHA256}, nil
		},
	}
}
