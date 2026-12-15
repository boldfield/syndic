package acceptance

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/wire"
)

// Acceptance of the lines of section 6 of
// docs/design/v24-delta-forks-and-submissions.md that FS-12 owns, against the
// real engine behind its control socket.
//
//	Case  Clause                                                            Test
//	13a   two name members, none, a non-string: bad_request, probing too    TestV24PresetFormAndState
//	13a   one well-formed unknown name: probing, then preset_invalid        TestV24PresetFormAndState
//	rev.  a lone surrogate is bad_request; line\nbreak is well-formed and   TestV24PresetFormAndState
//	      preset_invalid with a manifest
//	24    file_holding, grants and bound members                            engine: TestDescribePresetFileHoldingGrowsAndNothingElseMoves,
//	                                                                        TestDescribePresetBoundMembersMatchATurn,
//	                                                                        TestDescribePresetBoundMembersFollowGrantsAndPolicy,
//	                                                                        TestDescribePresetMinReviewersIsWhatTheTurnApprovesWith,
//	                                                                        TestDescribePresetAllowWebWithReadIsWhatTheTurnIsAdmittedUnder,
//	                                                                        TestDescribePresetNetworkAllowIsWhatTheTurnsCommandRunsUnder
//	      a known preset's reply at the socket                              TestV24PresetFormAndState

func (p *rawPeer) presetRequest(requestID, bodyJSON string) wire.Frame {
	p.t.Helper()
	line := `{"v":` + string(rune('0'+wire.ProtocolVersion)) + `,"id":` + quoted(requestID) + `,"type":"preset","body":` + bodyJSON + "}\n"
	if _, err := p.conn.Write([]byte(line)); err != nil {
		p.t.Fatalf("write preset: %v", err)
	}
	return p.read()
}

func (p *rawPeer) presetRefused(requestID, bodyJSON, code string) {
	p.t.Helper()
	f := p.presetRequest(requestID, bodyJSON)
	var e wire.Error
	if f.Type != "error" || json.Unmarshal(f.Body, &e) != nil || e.Code != code {
		p.t.Fatalf("preset %.200s answered %s %.300s, want error %q", bodyJSON, f.Type, f.Body, code)
	}
}

func TestV24PresetFormAndState(t *testing.T) {
	t.Parallel()
	l := newLifecycle(t, lifecycleRoster("flat"))
	finish := l.bootProbing(lifeCfg{}, "reviewer")
	p := l.rawPeer(t, true)

	badForms := []string{
		`{"name":"review","name":"review"}`,
		`{"name":"review","name":"solo"}`,
		`{"n\u0061me":"review","name":"review"}`,
		`{"Name":"review"}`,
		`{}`,
		`{"name":null}`,
		`{"name":7}`,
		`{"name":"line\ud800break"}`,
		`{"name":"review"`,
	}
	for i, body := range badForms {
		p.presetRefused("b"+string(rune('a'+i)), body, wire.ErrorCodeBadRequest)
	}
	for i, body := range []string{`{"name":"review"}`, `{"name":"nope"}`, `{"name":"line\nbreak"}`, `{"name":""}`} {
		p.presetRefused("p"+string(rune('a'+i)), body, wire.ErrorCodeProbing)
	}
	finish()

	p = l.rawPeer(t, true)
	for i, body := range badForms {
		p.presetRefused("c"+string(rune('a'+i)), body, wire.ErrorCodeBadRequest)
	}
	for i, body := range []string{`{"name":"nope"}`, `{"name":"line\nbreak"}`, `{"name":""}`, `{"name":"Review"}`} {
		p.presetRefused("u"+string(rune('a'+i)), body, wire.ErrorCodePresetInvalid)
	}
	// A request id over 128 bytes is no form fault of preset (v24, section 1
	// bounds it for submission and conversation_create only).
	long := p.presetRequest(strings.Repeat("i", 129), `{"name":"review"}`)
	if long.Type != "reply" {
		t.Fatalf("preset with a 129-byte id = %s %.300s, want a reply", long.Type, long.Body)
	}
	f := p.presetRequest("ok", `{"name":"review","unknown":1}`)
	var reply wire.PresetReply
	if f.Type != "reply" || json.Unmarshal(f.Body, &reply) != nil {
		t.Fatalf("preset review = %s %.300s", f.Type, f.Body)
	}
	if reply.Name != "review" || reply.ManifestHash == "" || reply.Mode != "review" || reply.Author != "author" ||
		len(reply.RequiredReviewers) != 1 || reply.RequiredReviewers[0] != "reviewer" || reply.MinReviewers != 1 ||
		reply.Tools == nil || reply.ReviewerTools == nil || reply.NetworkAllow == nil || reply.FileHolding == nil {
		t.Fatalf("preset review = %+v", reply)
	}
}
