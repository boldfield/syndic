package engine_test

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

// files lists the request's own absolute workspace with the roster's
// protected patterns (the harness roster protects ".env*" only), also in a
// subdirectory, and nothing else.
func TestEnumerateFilesUsesRequestWorkspace(t *testing.T) {
	h := newAttachHarness(t, map[string][]fake.Step{})
	dir := t.TempDir()
	for name, body := range map[string]string{"only.txt": "hello", ".env": "SECRET=1", "sub/.env.local": "x", "sub/.envrc": "y"} {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	page, err := h.Engine.EnumerateFiles(engine.FilesRequest{Workspace: dir}, engine.FilesBodyBudget("r1"))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(page)
	if string(b) != `{"entries":[{"path":"only.txt","size":5}],"truncated":false}` {
		t.Fatalf("reply = %s", b)
	}
}

// The workspace must be an existing absolute directory; a cursor that is not
// one the engine issued is a bad request.
func TestEnumerateFilesRefusals(t *testing.T) {
	h := newAttachHarness(t, map[string][]fake.Step{})
	dir := t.TempDir()
	file := filepath.Join(dir, "f")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	bad := "not a cursor"
	for _, tc := range []struct {
		req  engine.FilesRequest
		code string
	}{
		{engine.FilesRequest{}, wire.ErrorCodeBadRequest},
		{engine.FilesRequest{Workspace: "relative/dir"}, wire.ErrorCodeBadRequest},
		{engine.FilesRequest{Workspace: filepath.Join(dir, "missing")}, wire.ErrorCodeWorkspaceMissing},
		{engine.FilesRequest{Workspace: file}, wire.ErrorCodeWorkspaceMissing},
		{engine.FilesRequest{Workspace: dir, Cursor: &bad}, wire.ErrorCodeBadRequest},
	} {
		_, err := h.Engine.EnumerateFiles(tc.req, engine.FilesBodyBudget("r1"))
		var we *wire.Error
		if !errors.As(err, &we) || we.Code != tc.code {
			t.Errorf("%+v: err = %v, want %s", tc.req, err, tc.code)
		}
	}
}

func TestFilesLimitClamps(t *testing.T) {
	for _, tc := range []struct {
		in   *int
		want int
	}{{nil, 200}, {filesIntPtr(0), 200}, {filesIntPtr(-3), 200}, {filesIntPtr(7), 7}, {filesIntPtr(201), 200}} {
		if got := engine.FilesLimit(tc.in); got != tc.want {
			t.Errorf("FilesLimit(%v) = %d, want %d", tc.in, got, tc.want)
		}
	}
}

func filesIntPtr(n int) *int { return &n }
