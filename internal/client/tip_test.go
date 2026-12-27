package client

import (
	"context"
	"encoding/json"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/wire"
)

// tipEngine is a fake engine whose hello lists features. Every request after
// the hello is counted and answered by reply.
func tipEngine(t *testing.T, features []string, reply func(wire.Frame) wire.Frame) (*Client, *atomic.Int32) {
	t.Helper()
	var sent atomic.Int32
	server := startTestServer(t, func(r *wire.Reader, w *wire.Writer) {
		for {
			frame, err := r.Read()
			if err != nil {
				return
			}
			if frame.Type == wire.RequestHello {
				hello, _ := wire.NewReply("", wire.HelloReply{
					EngineVersion: "1.0", Protocol: wire.ProtocolVersion, RunID: "run-1",
					RosterHash: "hash1", ManifestHash: ptrString("hash2"), State: "started",
					Features: append([]string{wire.FeatureTurns}, features...),
				})
				_ = w.Write(hello)
				continue
			}
			sent.Add(1)
			_ = w.Write(reply(frame))
		}
	})
	t.Cleanup(server.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, err := Dial(ctx, server.addr, "test-client", "1.0")
	if err != nil {
		t.Fatalf("Dial failed: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c, &sent
}

func submitOK(frame wire.Frame) wire.Frame {
	reply, _ := wire.NewReply(frame.ID, wire.SubmitReply{TurnID: "turn-1"})
	return reply
}

func TestRequireTipNeedsTipAndPresets(t *testing.T) {
	tip, hash := "turn-0", "hash2"
	cases := []struct {
		name     string
		features []string
		req      wire.SubmitRequest
		missing  string // "" means the submit is sent
	}{
		{"tip with tip", []string{wire.FeatureTip}, wire.SubmitRequest{RequireTip: &tip}, ""},
		{"tip without tip", []string{wire.FeaturePresets}, wire.SubmitRequest{RequireTip: &tip}, wire.FeatureTip},
		{"empty tip without tip", nil, wire.SubmitRequest{RequireTip: ptrString("")}, wire.FeatureTip},
		{"no member without tip", nil, wire.SubmitRequest{}, ""},
		{"both with both", []string{wire.FeatureTip, wire.FeaturePresets}, wire.SubmitRequest{RequireTip: &tip, RequireManifestHash: &hash}, ""},
		{"both with tip only", []string{wire.FeatureTip}, wire.SubmitRequest{RequireTip: &tip, RequireManifestHash: &hash}, wire.FeaturePresets},
		{"both with presets only", []string{wire.FeaturePresets}, wire.SubmitRequest{RequireTip: &tip, RequireManifestHash: &hash}, wire.FeatureTip},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, sent := tipEngine(t, tc.features, submitOK)
			_, err := c.Submit(context.Background(), tc.req)
			if tc.missing == "" {
				if err != nil || sent.Load() != 1 {
					t.Fatalf("submit: err = %v, sent = %d; want sent", err, sent.Load())
				}
				return
			}
			if !errors.Is(err, ErrEngineOlder) || !errors.Is(err, ErrNeverSent) || OutcomeOf(err) != OutcomeNeverSent {
				t.Fatalf("err = %v, want the engine-is-older refusal, never sent", err)
			}
			if want := "the engine does not support " + tc.missing; !contains(err.Error(), want) {
				t.Fatalf("err = %q, want it to name %s", err, tc.missing)
			}
			if sent.Load() != 0 {
				t.Fatalf("%d requests were sent, want none", sent.Load())
			}
			// SubmitToConversation is refused the same way, before its prefix lookup.
			_, err = c.SubmitToConversation(context.Background(), "conv", tc.req)
			if !errors.Is(err, ErrEngineOlder) || !errors.Is(err, ErrNeverSent) {
				t.Fatalf("SubmitToConversation: err = %v, want the refusal, never sent", err)
			}
			if sent.Load() != 0 {
				t.Fatalf("SubmitToConversation sent %d requests, want none", sent.Load())
			}
		})
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

// The member is matched byte for byte: Require_Tip is not require_tip.
func TestRequireTipMemberIsExactName(t *testing.T) {
	c, _ := tipEngine(t, nil, submitOK)
	for name, want := range map[string]bool{
		"require_tip": true, "Require_Tip": false, "REQUIRE_TIP": false, "require_tip ": false,
	} {
		body, _ := json.Marshal(map[string]any{name: "turn-0"})
		err := c.requireFeatures(wire.RequestSubmit, body)
		if got := errors.Is(err, ErrEngineOlder); got != want {
			t.Errorf("member %q: refused = %v, want %v (%v)", name, got, want, err)
		}
	}
	// An escaped spelling decodes to the member.
	escaped := json.RawMessage(`{"require\u005ftip":"x"}`)
	if err := c.requireFeatures(wire.RequestSubmit, escaped); !errors.Is(err, ErrEngineOlder) {
		t.Errorf("escaped member: err = %v, want refused", err)
	}
	if _, err := c.Prepare(wire.RequestSubmit, escaped); !errors.Is(err, ErrEngineOlder) {
		t.Errorf("Prepare of the escaped member: err = %v, want refused", err)
	}
}

// The client reads tip from a tip_changed refusal and from an item of
// conversations through the wire types.
func TestClientDecodesTip(t *testing.T) {
	c, _ := tipEngine(t, []string{wire.FeatureTip}, func(frame wire.Frame) wire.Frame {
		if frame.Type == wire.RequestConversations {
			reply, _ := wire.NewReply(frame.ID, wire.ConversationsReply{Items: []wire.ConversationSummary{{ID: "c1", Tip: "turn-9"}, {ID: "c2"}}})
			return reply
		}
		e, _ := wire.NewError(frame.ID, &wire.Error{Code: wire.ErrorCodeTipChanged, Tip: ptrString("turn-8")})
		return e
	})
	tip := "turn-7"
	_, err := c.Submit(context.Background(), wire.SubmitRequest{RequireTip: &tip})
	var we *wire.Error
	if !errors.As(err, &we) || we.Code != wire.ErrorCodeTipChanged || we.Tip == nil || *we.Tip != "turn-8" {
		t.Fatalf("submit err = %v, want tip_changed naming turn-8", err)
	}
	page, err := c.Conversations(context.Background(), nil, "", 10, false)
	if err != nil || len(page.Items) != 2 || page.Items[0].Tip != "turn-9" || page.Items[1].Tip != "" {
		t.Fatalf("conversations = %+v, %v; want tips turn-9 and none", page, err)
	}
}
