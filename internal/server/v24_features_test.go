package server_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/client"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/server"
	"github.com/boldfield/syndic/internal/wire"
)

// Acceptance of the lines of section 6 of
// docs/design/v24-delta-forks-and-submissions.md that FS-15 owns, through the
// client library against the real engine behind its control socket.
//
//	Case  Clause                                                         Test
//	27    hello names submissions, forks and presets                     TestV24ClientRefusesRequestsOfWithheldFeatures (none)
//	27    with each withheld, the client refuses that feature's          TestV24ClientRefusesRequestsOfWithheldFeatures,
//	      requests and builds the others                                 TestV24PrepareRefusesRequestsOfWithheldFeatures
//	—     each client method through the socket: one success each       TestV24ClientRefusesRequestsOfWithheldFeatures (none)
//	—     the seam refuses a withheld feature's request as unknown       TestV24WithheldRequestsAreUnknownRequests

var v24Features = []string{wire.FeatureSubmissions, wire.FeatureForks, wire.FeaturePresets}

// wantEngineOlder checks that err is the client's refusal of a request of
// feature: the engine is older, the words name the feature, nothing was sent.
func wantEngineOlder(t *testing.T, what string, err error, feature string) {
	t.Helper()
	if !errors.Is(err, client.ErrEngineOlder) || !errors.Is(err, client.ErrNeverSent) || client.OutcomeOf(err) != client.OutcomeNeverSent {
		t.Fatalf("%s: err = %v, want the engine-is-older refusal, never sent", what, err)
	}
	if want := "the engine does not support " + feature; !strings.Contains(err.Error(), want) {
		t.Fatalf("%s: err = %q, want it to say %q", what, err, want)
	}
}

func TestV24ClientRefusesRequestsOfWithheldFeatures(t *testing.T) {
	for _, withheld := range append([]string{""}, v24Features...) {
		name := withheld
		if name == "" {
			name = "none"
		}
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			var withhold []string
			if withheld != "" {
				withhold = []string{withheld}
			}
			s := serveWith(t, h.Engine, h.Store, h.Hub, func(o *server.Options) { o.WithholdFeatures = withhold })
			c := s.dial()
			ctx := ctxT(t)

			for _, f := range v24Features {
				if got, want := c.HelloHasFeature(f), f != withheld; got != want {
					t.Errorf("hello has %s = %v, want %v (features %v)", f, got, want, c.Hello().Features)
				}
			}
			hello := h.Engine.Hello()
			if hello.ManifestHash == nil || *hello.ManifestHash == "" {
				t.Fatal("engine has no manifest hash")
			}
			manifestHash := *hello.ManifestHash

			// The lookup.
			lookup, err := c.Submission(ctx, "never-seen")
			if withheld == wire.FeatureSubmissions {
				wantEngineOlder(t, "submission lookup", err, wire.FeatureSubmissions)
			} else if err != nil || lookup.Outcome != wire.SubmissionUnknown || lookup.SubmissionID != "never-seen" {
				t.Fatalf("submission lookup = %+v, %v; want unknown", lookup, err)
			}

			// The close, on its own: a close that was not sent wrote nothing.
			closed, err := c.CloseSubmission(ctx, "closed-1")
			if withheld == wire.FeatureSubmissions {
				wantEngineOlder(t, "submission close", err, wire.FeatureSubmissions)
				if got := lookupStatus(t, h.Store, "closed-1"); got != journal.SubmissionUnknown {
					t.Fatalf("after a refused close the journal holds %v for the id", got)
				}
			} else if err != nil || closed.Outcome != wire.SubmissionClosed || closed.ClosedAt == "" {
				t.Fatalf("submission close = %+v, %v; want closed", closed, err)
			}

			// The creation, with the caller's creation_id.
			ws := "/w/v24-features"
			created, err := c.CreateConversation(ctx, wire.ConversationCreateRequest{CreationID: "create-1", Workspace: &ws})
			if withheld == wire.FeatureForks {
				wantEngineOlder(t, "conversation_create", err, wire.FeatureForks)
				page, err := h.Store.ListConversationsPage(&ws, "", 10, true)
				if err != nil || len(page.Rows) != 0 {
					t.Fatalf("after a refused creation the workspace lists %+v, %v", page, err)
				}
			} else {
				if err != nil || !created.Created || created.ConversationID == "" {
					t.Fatalf("conversation_create = %+v, %v; want created", created, err)
				}
				again, err := c.CreateConversation(ctx, wire.ConversationCreateRequest{CreationID: "create-1", Workspace: &ws})
				if err != nil || again.Created || again.ConversationID != created.ConversationID {
					t.Fatalf("conversation_create sent again = %+v, %v; want the replay of %s", again, err, created.ConversationID)
				}
			}

			// The preset.
			preset, err := c.Preset(ctx, "review")
			if withheld == wire.FeaturePresets {
				wantEngineOlder(t, "preset", err, wire.FeaturePresets)
			} else if err != nil || preset.ManifestHash != manifestHash {
				t.Fatalf("preset = %+v, %v; want manifest_hash %s", preset, err, manifestHash)
			}

			// A submit that requires the manifest hash.
			req := reviewReq("hash-1")
			req.RequireManifestHash = &manifestHash
			reply, err := c.Submit(ctx, req)
			if withheld == wire.FeaturePresets {
				wantEngineOlder(t, "submit with require_manifest_hash", err, wire.FeaturePresets)
				if _, found, err := h.Store.FindSubmission("hash-1"); err != nil || found {
					t.Fatalf("after a refused submit the journal finds it: %v, %v", found, err)
				}
				// A submit without the member is built and admitted.
				reply, err = c.Submit(ctx, reviewReq("plain-1"))
			}
			if err != nil || reply.TurnID == "" {
				t.Fatalf("submit = %+v, %v; want admitted", reply, err)
			}
			waitTerminal(t, h, reply.TurnID)
		})
	}
}

func lookupStatus(t *testing.T, store *journal.Store, submissionID string) journal.SubmissionStatus {
	t.Helper()
	var lookup journal.SubmissionLookup
	if err := store.Tx(func(tx *journal.Tx) error {
		var err error
		lookup, err = tx.LookupSubmission(submissionID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return lookup.Status
}

// Prepare refuses what the client's own calls refuse, whatever Go value the
// body is given as: a submit is judged by the members of its encoded body.
func TestV24PrepareRefusesRequestsOfWithheldFeatures(t *testing.T) {
	hash := "abc"
	ws := "/w/v24-prepare"
	carriers := map[string]any{
		"struct":           wire.SubmitRequest{SubmissionID: "p", Input: "x", RequireManifestHash: &hash},
		"pointer":          &wire.SubmitRequest{SubmissionID: "p", Input: "x", RequireManifestHash: &hash},
		"map":              map[string]any{"submission_id": "p", "input": "x", "require_manifest_hash": "abc"},
		"map null":         map[string]any{"submission_id": "p", "input": "x", "require_manifest_hash": nil},
		"raw":              json.RawMessage(`{"submission_id":"p","input":"x","require_manifest_hash":"abc"}`),
		"raw null":         json.RawMessage(`{"submission_id":"p","input":"x","require_manifest_hash":null}`),
		"raw escaped name": json.RawMessage(`{"submission_id":"p","input":"x","\u0072equire_manifest\u005fhash":"abc"}`),
		"raw other case":   json.RawMessage(`{"submission_id":"p","input":"x","Require_Manifest_Hash":"abc"}`),
		"raw after nested": json.RawMessage(`{"input":{"a":[1,{"b":2}]},"submission_id":"p","require_manifest_hash":"abc"}`),
		"raw repeated":     json.RawMessage(`{"require_manifest_hash":"abc","require_manifest_hash":"abc","submission_id":"p","input":"x"}`),
	}
	for _, withheld := range v24Features {
		t.Run(withheld, func(t *testing.T) {
			h := newHarness(t)
			s := serveWith(t, h.Engine, h.Store, h.Hub, func(o *server.Options) { o.WithholdFeatures = []string{withheld} })
			c := s.dial()

			prepare := func(feature, what, typ string, body any) {
				t.Helper()
				p, err := c.Prepare(typ, body)
				if feature == withheld {
					if p != nil {
						t.Fatalf("%s: Prepare built a request", what)
					}
					wantEngineOlder(t, what, err, feature)
					return
				}
				if err != nil || p == nil {
					t.Fatalf("%s: Prepare = %v, %v; want it built", what, p, err)
				}
				p.Drop()
			}
			prepare(wire.FeatureSubmissions, "submission lookup", wire.RequestSubmission, wire.SubmissionRequest{SubmissionID: "p"})
			prepare(wire.FeatureSubmissions, "submission close", wire.RequestSubmission, wire.SubmissionRequest{SubmissionID: "p", Close: true})
			prepare(wire.FeatureForks, "conversation_create", wire.RequestConversationCreate, wire.ConversationCreateRequest{CreationID: "p", Workspace: &ws})
			prepare(wire.FeaturePresets, "preset", wire.RequestPreset, wire.PresetRequest{Name: "review"})
			for name, body := range carriers {
				prepare(wire.FeaturePresets, "submit carrying require_manifest_hash ("+name+")", wire.RequestSubmit, body)
			}
			// A submit without the member is built for every engine, and a
			// member that only resembles it is not the member.
			for _, body := range []any{
				wire.SubmitRequest{SubmissionID: "p", Input: "x"},
				json.RawMessage(`{"submission_id":"p","input":"require_manifest_hash","require_manifest_hashes":"abc"}`),
			} {
				p, err := c.Prepare(wire.RequestSubmit, body)
				if err != nil {
					t.Fatalf("Prepare submit %v: %v", body, err)
				}
				p.Drop()
			}

			// A built request is sent and answered.
			var typ string
			var body any
			switch withheld {
			case wire.FeatureSubmissions:
				typ, body = wire.RequestPreset, wire.PresetRequest{Name: "review"}
			default:
				typ, body = wire.RequestSubmission, wire.SubmissionRequest{SubmissionID: "p"}
			}
			p, err := c.Prepare(typ, body)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := p.Send(ctxT(t)); err != nil {
				t.Fatalf("send %s: %v", typ, err)
			}
		})
	}
}

// The seam makes the server one of an engine from before the feature: the
// feature's request is answered as an unknown request is.
func TestV24WithheldRequestsAreUnknownRequests(t *testing.T) {
	requests := map[string]struct {
		typ  string
		body any
	}{
		wire.FeatureSubmissions: {wire.RequestSubmission, wire.SubmissionRequest{SubmissionID: "raw-1", Close: true}},
		wire.FeatureForks:       {wire.RequestConversationCreate, map[string]any{"creation_id": "raw-1"}},
		wire.FeaturePresets:     {wire.RequestPreset, wire.PresetRequest{Name: "review"}},
	}
	h := newHarness(t)
	s := serveWith(t, h.Engine, h.Store, h.Hub, func(o *server.Options) { o.WithholdFeatures = v24Features })
	r := s.raw()
	r.send("hello", wire.RequestHello, wire.HelloRequest{Features: []string{wire.FeatureTurns}, Client: "test", ClientVersion: "0", Protocol: wire.ProtocolVersion})
	hello := r.read()
	var hr wire.HelloReply
	if err := json.Unmarshal(hello.Body, &hr); err != nil {
		t.Fatal(err)
	}
	for _, f := range v24Features {
		if strings.Contains(strings.Join(hr.Features, ","), f) {
			t.Fatalf("hello features %v name withheld %s", hr.Features, f)
		}
	}
	r.send("unknown", "no_such_request", map[string]any{})
	unknown := r.read()
	if unknown.Type != "error" {
		t.Fatalf("unknown request answered %s %s", unknown.Type, unknown.Body)
	}
	for feature, req := range requests {
		r.send("r", req.typ, req.body)
		got := r.read()
		if got.Type != "error" || !bytes.Equal(got.Body, unknown.Body) {
			t.Fatalf("%s without %s answered %s %s; an unknown request is answered %s", req.typ, feature, got.Type, got.Body, unknown.Body)
		}
	}
	if got := lookupStatus(t, h.Store, "raw-1"); got != journal.SubmissionUnknown {
		t.Fatalf("a refused close wrote %v", got)
	}
}
