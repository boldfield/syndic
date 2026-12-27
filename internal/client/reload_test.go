package client

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/boldfield/syndic/internal/wire"
)

func TestClassifyReloadHello(t *testing.T) {
	cases := []struct {
		name  string
		hello wire.HelloReply
		want  ReloadObservation
	}{
		{"confirmed", wire.HelloReply{Features: []string{wire.FeatureTurns}, ReloadID: "x", State: "started"}, ReloadConfirmed},
		{"probing", wire.HelloReply{Features: []string{wire.FeatureTurns}, ReloadID: "x", State: "probing"}, ReloadRestarting},
		{"other id", wire.HelloReply{Features: []string{wire.FeatureTurns}, ReloadID: "y", State: "started"}, ReloadOtherStart},
		{"no id", wire.HelloReply{Features: []string{wire.FeatureTurns}, State: "started"}, ReloadOtherStart},
		{"no id probing", wire.HelloReply{Features: []string{wire.FeatureTurns}, State: "probing"}, ReloadOtherStart},
	}
	for _, tc := range cases {
		if got := ClassifyReloadHello(tc.hello, "x"); got != tc.want {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
	if got := ClassifyReloadHello(wire.HelloReply{Features: []string{wire.FeatureTurns}, State: "started"}, ""); got != ReloadOtherStart {
		t.Errorf("empty reload id: %v", got)
	}
}

func TestReloadRoundTrip(t *testing.T) {
	server := startTestServer(t, helloThen(func(frame wire.Frame, w *wire.Writer) bool {
		var req wire.ReloadRequest
		_ = json.Unmarshal(frame.Body, &req)
		var f wire.Frame
		if req.Force {
			f, _ = wire.NewReply(frame.ID, wire.ReloadAcceptedReply{RunID: "r", ReloadID: "x", RosterFileSHA256: "h"})
		} else {
			f, _ = wire.NewError(frame.ID, &wire.Error{Code: wire.ErrorCodeRosterInvalid, Refusals: []string{"bad"}})
		}
		_ = w.Write(f)
		return true
	}))
	defer server.Close()
	c, ctx := dialTest(t, server)

	reply, err := c.Reload(ctx, true)
	if err != nil || reply.ReloadID != "x" || reply.RunID != "r" || reply.RosterFileSHA256 != "h" {
		t.Fatalf("reply %+v err %v", reply, err)
	}
	_, err = c.Reload(ctx, false)
	var we *wire.Error
	if !errors.As(err, &we) || we.Code != wire.ErrorCodeRosterInvalid || len(we.Refusals) != 1 || we.Refusals[0] != "bad" {
		t.Fatalf("err = %v", err)
	}
}
