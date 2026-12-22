package tui

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/wire"
)

// The TUI does not send require_tip (v28 delta, section 6 is out of scope): a
// submit it builds has no RequireTip and its encoding has no such member.
func TestSubmitCmdCarriesNoRequireTip(t *testing.T) {
	eng := newSandboxEngine(t, sandboxFeature)
	r := newSandboxRig(t, eng)
	r.one("the connection")
	eng.submit.Store(&wire.SubmitReply{TurnID: "t9", ConversationID: sandboxConv})
	var observed []wire.SubmitRequest
	msg, ok := submitCmd(r.app.ctx, r.app.cl, submission{id: "sub-1", input: "hello"}, func(req wire.SubmitRequest) {
		observed = append(observed, req)
	})().(submitMsg)
	if !ok || msg.err != nil {
		t.Fatalf("the submit answered %+v", msg)
	}
	if len(observed) != 1 || observed[0].RequireTip != nil {
		t.Fatalf("observed %+v, want one submit without RequireTip", observed)
	}
	body, err := json.Marshal(observed[0])
	if err != nil || strings.Contains(string(body), "require_tip") {
		t.Fatalf("encoded submit %s (%v) carries require_tip", body, err)
	}
}
