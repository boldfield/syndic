package main

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/wire"
)

type fakeReloadClock struct{ now time.Time }

func (c *fakeReloadClock) Now() time.Time { return c.now }
func (c *fakeReloadClock) Sleep(_ context.Context, d time.Duration) {
	c.now = c.now.Add(d)
}

type fakeReloadSession struct {
	hello    wire.HelloReply
	accepted wire.ReloadAcceptedReply
	err      error
	force    *bool
}

func (s *fakeReloadSession) Reload(_ context.Context, force bool) (wire.ReloadAcceptedReply, error) {
	if s.force != nil {
		*s.force = force
	}
	return s.accepted, s.err
}
func (s *fakeReloadSession) Hello() wire.HelloReply { return s.hello }
func (s *fakeReloadSession) Close() error           { return nil }

// scriptedDialer answers the first dial as the engine that takes the request
// and each later dial from steps; a nil step is no engine answering. After the
// steps run out the last one repeats.
func scriptedDialer(first *fakeReloadSession, steps ...*wire.HelloReply) reloadDialer {
	n := 0
	return func(context.Context) (reloadSession, error) {
		if n == 0 {
			n++
			return first, nil
		}
		i := min(n-1, len(steps)-1)
		n++
		if steps[i] == nil {
			return nil, errors.New("connection refused")
		}
		return &fakeReloadSession{hello: *steps[i]}, nil
	}
}

func acceptedSession(force *bool) *fakeReloadSession {
	return &fakeReloadSession{
		hello:    wire.HelloReply{Features: []string{wire.FeatureTurns}, RunID: "old"},
		accepted: wire.ReloadAcceptedReply{RunID: "old", ReloadID: "rid", RosterFileSHA256: "filehash"},
		force:    force,
	}
}

func runReloadForTest(dial reloadDialer, force bool, wait time.Duration) (int, string, string) {
	var out, errb bytes.Buffer
	clock := &fakeReloadClock{now: time.Unix(1000, 0)}
	code := runReload(context.Background(), dial, clock, force, wait, &out, &errb)
	return code, out.String(), errb.String()
}

func TestReloadRoutes(t *testing.T) {
	if sub, _, ok := routeArgs([]string{"reload", "-force"}); !ok || sub != "reload" {
		t.Errorf("routeArgs(reload) = %q %v", sub, ok)
	}
}

func TestReloadConfirmedAtStartedNotWhileProbing(t *testing.T) {
	var forced bool
	dial := scriptedDialer(acceptedSession(&forced),
		nil,
		&wire.HelloReply{Features: []string{wire.FeatureTurns}, RunID: "old"},
		&wire.HelloReply{Features: []string{wire.FeatureTurns}, RunID: "new", ReloadID: "rid", State: "probing", RosterHash: "rh", RosterFileSHA256: "filehash"},
		&wire.HelloReply{Features: []string{wire.FeatureTurns}, RunID: "new", ReloadID: "rid", State: "started", RosterHash: "rh", RosterFileSHA256: "filehash"},
	)
	code, out, errb := runReloadForTest(dial, true, time.Minute)
	if code != 0 {
		t.Fatalf("exit %d, stderr %q", code, errb)
	}
	if !forced {
		t.Error("force was not sent")
	}
	for _, want := range []string{"reload_id rid", "run_id new", "roster_hash rh", "roster_file_sha256 filehash"} {
		if !strings.Contains(out, want) {
			t.Errorf("stdout lacks %q: %q", want, out)
		}
	}
	if strings.Contains(out, "changed after the check") {
		t.Errorf("unchanged file reported as changed: %q", out)
	}
}

func TestReloadPrintsChangedFileLine(t *testing.T) {
	dial := scriptedDialer(acceptedSession(nil),
		&wire.HelloReply{Features: []string{wire.FeatureTurns}, RunID: "new", ReloadID: "rid", State: "started", RosterHash: "rh", RosterFileSHA256: "other"})
	code, out, _ := runReloadForTest(dial, false, time.Minute)
	if code != 0 || !strings.Contains(out, "roster file changed after the check") {
		t.Fatalf("exit %d, stdout %q", code, out)
	}
}

func TestReloadProbingHeldPastWaitExits3NamingProbing(t *testing.T) {
	dial := scriptedDialer(acceptedSession(nil),
		&wire.HelloReply{Features: []string{wire.FeatureTurns}, RunID: "new", ReloadID: "rid", State: "probing"})
	code, out, errb := runReloadForTest(dial, false, 3*time.Second)
	if code != 3 {
		t.Fatalf("exit %d", code)
	}
	if strings.Contains(out, "reloaded") {
		t.Errorf("success reported while probing: %q", out)
	}
	if !strings.Contains(errb, "restart not confirmed within 3s") || !strings.Contains(errb, "probing") {
		t.Errorf("stderr %q", errb)
	}
	if strings.Contains(strings.ToLower(errb), "fail") {
		t.Errorf("states a failure: %q", errb)
	}
}

func TestReloadNoEngineAnsweringExits3(t *testing.T) {
	dial := scriptedDialer(acceptedSession(nil), nil)
	code, _, errb := runReloadForTest(dial, false, 2*time.Second)
	if code != 3 || !strings.Contains(errb, "restart not confirmed within 2s") || !strings.Contains(errb, "no engine answering") {
		t.Fatalf("exit %d, stderr %q", code, errb)
	}
}

func TestReloadAnotherStartIsNotTheReload(t *testing.T) {
	dial := scriptedDialer(acceptedSession(nil),
		&wire.HelloReply{Features: []string{wire.FeatureTurns}, RunID: "other", ReloadID: "different", State: "started"})
	code, out, errb := runReloadForTest(dial, false, 2*time.Second)
	if code != 3 || strings.Contains(out, "reloaded") || !strings.Contains(errb, "another start") {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, out, errb)
	}
}

func TestReloadRefusedWithLinesAsSafeText(t *testing.T) {
	s := acceptedSession(nil)
	s.err = &wire.Error{Code: wire.ErrorCodeRosterInvalid, Refusals: []string{"first", "bad\x1b[31m\nline"}}
	code, out, errb := runReloadForTest(scriptedDialer(s), false, time.Minute)
	if code != 1 || out != "" {
		t.Fatalf("exit %d, stdout %q", code, out)
	}
	if strings.Contains(errb, "\x1b") || strings.Count(errb, "\n") != 3 {
		t.Errorf("not safe text: %q", errb)
	}
	if strings.Index(errb, "first") > strings.Index(errb, "bad") {
		t.Errorf("lines out of order: %q", errb)
	}
}

func TestReloadRefusedBusyExits1(t *testing.T) {
	s := acceptedSession(nil)
	detail := wire.BusyDetailReload
	s.err = &wire.Error{Code: "busy", Detail: &detail}
	code, _, errb := runReloadForTest(scriptedDialer(s), false, time.Minute)
	if code != 1 || !strings.Contains(errb, "busy") {
		t.Fatalf("exit %d, stderr %q", code, errb)
	}
}

// crossingDialer answers the first dial as the engine that takes the request;
// the second dial advances the clock past the wait before it answers with h.
func crossingDialer(clock *fakeReloadClock, h wire.HelloReply, crossBy time.Duration) reloadDialer {
	n := 0
	return func(context.Context) (reloadSession, error) {
		n++
		if n == 1 {
			return acceptedSession(nil), nil
		}
		clock.now = clock.now.Add(crossBy)
		return &fakeReloadSession{hello: h}, nil
	}
}

func TestReloadConfirmationAfterTheWaitIsNotAConfirmation(t *testing.T) {
	clock := &fakeReloadClock{now: time.Unix(1000, 0)}
	dial := crossingDialer(clock, wire.HelloReply{Features: []string{wire.FeatureTurns}, RunID: "new", ReloadID: "rid", State: "started"}, 2*time.Second)
	var out, errb bytes.Buffer
	code := runReload(context.Background(), dial, clock, false, time.Second, &out, &errb)
	if code != 3 || strings.Contains(out.String(), "reloaded") || !strings.Contains(errb.String(), "restart not confirmed within 1s") {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, out.String(), errb.String())
	}
	if !strings.Contains(errb.String(), "no engine answering") {
		t.Errorf("last observation not preserved: %q", errb.String())
	}
}

func TestReloadObservationDialIsBoundedByTheRemainingWait(t *testing.T) {
	clock := &fakeReloadClock{now: time.Unix(1000, 0)}
	var bound time.Duration
	n := 0
	dial := func(ctx context.Context) (reloadSession, error) {
		n++
		if n == 1 {
			return acceptedSession(nil), nil
		}
		if d, ok := ctx.Deadline(); ok && bound == 0 {
			bound = time.Until(d)
		}
		return nil, errors.New("connection refused")
	}
	var out, errb bytes.Buffer
	if code := runReload(context.Background(), dial, clock, false, 2*time.Second, &out, &errb); code != 3 {
		t.Fatalf("exit %d", code)
	}
	if bound <= 0 || bound > 2*time.Second {
		t.Errorf("observation dial deadline %v, want within the 2s wait", bound)
	}
}
