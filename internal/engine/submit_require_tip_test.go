package engine_test

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/lockfile"
	"github.com/boldfield/syndic/internal/server"
	"github.com/boldfield/syndic/internal/wire"
)

func wantRequireTipRefusal(t *testing.T, err error) {
	t.Helper()
	we := wantRefusal(t, err, wire.ErrorCodeBadRequest)
	if we.Detail == nil || *we.Detail != wire.DetailRequireTip {
		t.Fatalf("detail = %v, want require_tip", we.Detail)
	}
}

// Section 5 line 10 (v28 delta): a wrong form is bad_request/require_tip,
// writes nothing, and is answered before deduplication; a well-formed member
// changes nothing else.
func TestRequireTipFaultRefusedBeforeDeduplication(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, soloScriptN("a1", "a2"))
	first, err := h.Engine.Submit(soloIn("s1", "q", nil))
	if err != nil {
		t.Fatal(err)
	}
	h.WaitTurnState(first.TurnID, engine.StateSoloComplete)
	counts := tableCounts(t, h)

	bad := soloIn("fresh", "q", nil)
	bad.RequireTipFault = true
	_, err = h.Engine.Submit(bad)
	wantRequireTipRefusal(t, err)

	dup := soloIn("s1", "q", nil)
	dup.RequireTipFault = true
	_, err = h.Engine.Submit(dup)
	wantRequireTipRefusal(t, err)
	wantUnchanged(t, h, counts)

	// Missing submission_id is answered first.
	none := soloIn("", "q", nil)
	none.RequireTipFault = true
	_, err = h.Engine.Submit(none)
	we := wantRefusal(t, err, wire.ErrorCodeBadRequest)
	if we.Detail == nil || *we.Detail != "submission_id_required" {
		t.Fatalf("detail = %v", we.Detail)
	}

}

// Line 10: an engine that is probing answers probing to a faulty member.
func TestRequireTipFaultDuringProbingIsProbing(t *testing.T) {
	env := newProbeEnv(t, probeRoster("flat"), goodCapability(), "")
	eng := env.newEngine(nil)
	var submitErr error
	once := sync.Once{}
	env.spies["author"].onProbe = func(string) {
		once.Do(func() {
			_, submitErr = eng.Submit(wire.SubmitRequest{SubmissionID: "s1", Input: "q", RequireTipFault: true})
		})
	}
	if err := eng.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = eng.Stop(context.Background()) })
	var we *wire.Error
	if !errors.As(submitErr, &we) || we.Code != wire.ErrorCodeProbing {
		t.Fatalf("submit during probing = %v, want probing", submitErr)
	}
}

// Line 10 on the wire: each wrong form, sent as raw bytes through the server
// to an engine that is probing, is answered probing.
func TestRequireTipFaultRawBodiesDuringProbingAreProbing(t *testing.T) {
	env := newProbeEnv(t, probeRoster("flat"), goodCapability(), "")
	eng := env.newEngine(nil)
	dir, err := os.MkdirTemp("", "srv")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	paths := lockfile.Paths{Dir: dir, Socket: filepath.Join(dir, "engine.sock"), Lock: filepath.Join(dir, "engine.lock")}
	srv := server.New(server.Options{Paths: paths, Engine: eng, Store: env.store, Hub: env.hub})
	if err := srv.Listen(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = srv.Serve(ctx); close(done) }()
	t.Cleanup(func() {
		cancel()
		<-done
		_ = srv.Close()
	})

	const bs = `\`
	long := strings.Repeat("a", 257)
	members := []string{
		`"require_tip":5`,
		`"require_tip":null`,
		`"require_tip":"` + long + `"`,
		`"require_tip":"` + bs + `ud800"`,
		`"require_tip":"a","require_tip":"a"`,
		`"require_tip":"a","require` + bs + `u005ftip":"a"`,
	}
	var replies []string
	once := sync.Once{}
	env.spies["author"].onProbe = func(string) {
		once.Do(func() {
			c, err := net.Dial("unix", paths.Socket)
			if err != nil {
				replies = append(replies, "dial: "+err.Error())
				return
			}
			defer func() { _ = c.Close() }()
			rd := bufio.NewReader(c)
			send := func(id, typ, body string) string {
				line := fmt.Sprintf(`{"v":%d,"id":%q,"type":%q,"body":%s}`+"\n", wire.ProtocolVersion, id, typ, body)
				if _, err := c.Write([]byte(line)); err != nil {
					return "write: " + err.Error()
				}
				l, err := rd.ReadString('\n')
				if err != nil {
					return "read: " + err.Error()
				}
				return l
			}
			send("h", wire.RequestHello, fmt.Sprintf(`{"client":"raw","protocol":%d,"features":["turns"]}`, wire.ProtocolVersion))
			for i, m := range members {
				replies = append(replies, send(fmt.Sprint(i), wire.RequestSubmit, `{"submission_id":"s1","input":"q",`+m+`}`))
			}
		})
	}
	if err := eng.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = eng.Stop(context.Background()) })
	if len(replies) != len(members) {
		t.Fatalf("replies = %q", replies)
	}
	for i, r := range replies {
		var f wire.Frame
		var e wire.Error
		if json.Unmarshal([]byte(r), &f) != nil || f.Type != "error" || json.Unmarshal(f.Body, &e) != nil || e.Code != wire.ErrorCodeProbing {
			t.Errorf("%s: answered %s, want probing", members[i], r)
		}
	}
}
