package client

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/boldfield/syndic/internal/wire"
)

func TestSetWorkspaceHiddenInvalidUTF8IsNeverSent(t *testing.T) {
	c, srv, w, _ := newPipeClient(t)
	bad := "/tmp/\xff"
	_, err := c.SetWorkspaceHidden(context.Background(), &bad, true)
	if OutcomeOf(err) != OutcomeNeverSent {
		t.Fatalf("outcome of %v = %v, want never sent", err, OutcomeOf(err))
	}
	// Nothing was written: the next request is the first frame the server sees.
	call := make(chan error, 1)
	go func() {
		ok := "/tmp/ok"
		_, err := c.SetWorkspaceHidden(context.Background(), &ok, true)
		call <- err
	}()
	f := readFrame(t, srv)
	if f.Type != wire.RequestWorkspaceHidden {
		t.Fatalf("first frame = %s, want workspace_hidden", f.Type)
	}
	reply, _ := wire.NewReply(f.ID, wire.WorkspaceHiddenReply{Hidden: true})
	if err := w.Write(reply); err != nil {
		t.Fatal(err)
	}
	if err := <-call; err != nil || OutcomeOf(err) != OutcomeReply {
		t.Fatalf("err = %v, want a reply", err)
	}
}

func TestSetWorkspaceHiddenOutcomes(t *testing.T) {
	// Reply: an error carrying the request's id.
	c, srv, w, _ := newPipeClient(t)
	call := make(chan error, 1)
	ws := "/w/a"
	go func() {
		_, err := c.SetWorkspaceHidden(context.Background(), &ws, true)
		call <- err
	}()
	f := readFrame(t, srv)
	e, _ := wire.NewError(f.ID, &wire.Error{Code: wire.ErrorCodeBadRequest})
	if err := w.Write(e); err != nil {
		t.Fatal(err)
	}
	if err := <-call; OutcomeOf(err) != OutcomeReply || err == nil {
		t.Fatalf("err = %v, want an error reply", err)
	}

	// Unknown: the connection ends with no reply.
	c2, srv2, _, _ := newPipeClient(t)
	go func() {
		_, err := c2.SetWorkspaceHidden(context.Background(), &ws, true)
		call <- err
	}()
	readFrame(t, srv2)
	_ = c2.Close()
	if err := <-call; OutcomeOf(err) != OutcomeNoReply {
		t.Fatalf("outcome of %v = %v, want no reply", err, OutcomeOf(err))
	}
}

// Submit sends retry_of and leaves input out of a retry submit that has none.
func TestSubmitSendsRetryOfWithoutInput(t *testing.T) {
	c, srv, w, _ := newPipeClient(t)
	call := make(chan error, 1)
	go func() {
		_, err := c.Submit(context.Background(), wire.SubmitRequest{SubmissionID: "s", Workspace: "w", RetryOf: "t1"})
		call <- err
	}()
	f := readFrame(t, srv)
	if f.Type != wire.RequestSubmit {
		t.Fatalf("frame = %s, want submit", f.Type)
	}
	if want := `{"submission_id":"s","workspace":"w","retry_of":"t1"}`; string(f.Body) != want {
		t.Fatalf("body = %s, want %s", f.Body, want)
	}
	reply, _ := wire.NewReply(f.ID, json.RawMessage(`{}`))
	if err := w.Write(reply); err != nil {
		t.Fatal(err)
	}
	if err := <-call; err != nil {
		t.Fatal(err)
	}
}
