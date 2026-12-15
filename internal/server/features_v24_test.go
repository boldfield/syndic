package server_test

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/boldfield/syndic/internal/client"
	"github.com/boldfield/syndic/internal/server"
	"github.com/boldfield/syndic/internal/wire"
)

// Case 27 of docs/design/v24-delta-forks-and-submissions.md, and one success
// of each client method against a running engine through the socket.
func TestV24ClientMethodsAgainstEngine(t *testing.T) {
	h := newHarness(t)
	s := serveWith(t, h.Engine, h.Store, h.Hub, nil)
	c := s.dial()
	for _, f := range []string{wire.FeatureSubmissions, wire.FeatureForks, wire.FeaturePresets} {
		if !c.HelloHasFeature(f) {
			t.Errorf("hello lacks %s", f)
		}
	}
	ctx := ctxT(t)
	if r, err := c.Submission(ctx, "never-sent"); err != nil || r.Outcome != wire.SubmissionUnknown {
		t.Errorf("Submission = %+v, %v", r, err)
	}
	if r, err := c.CloseSubmission(ctx, "never-sent"); err != nil || r.Outcome != wire.SubmissionClosed || r.ClosedAt == "" {
		t.Errorf("CloseSubmission = %+v, %v", r, err)
	}
	if r, err := c.CreateConversation(ctx, wire.ConversationCreateRequest{CreationID: "creation-1"}); err != nil || !r.Created || r.ConversationID == "" {
		t.Errorf("CreateConversation = %+v, %v", r, err)
	}
	if r, err := c.Preset(ctx, "review"); err != nil || r.Name != "review" || r.ManifestHash == "" {
		t.Errorf("Preset = %+v, %v", r, err)
	}
}

func TestV24ClientRefusesRequestsOfWithheldFeatures(t *testing.T) {
	hash := "abc"
	type request struct {
		feature string
		send    func(c *client.Client) error
		// succeeds is true when the request must succeed against the engine
		// if its feature is present; false when only reaching it is shown.
		succeeds bool
	}
	requests := map[string]request{
		"submission": {wire.FeatureSubmissions, func(c *client.Client) error {
			_, err := c.Submission(ctxT(t), "x")
			return err
		}, true},
		"close": {wire.FeatureSubmissions, func(c *client.Client) error {
			_, err := c.CloseSubmission(ctxT(t), "y")
			return err
		}, true},
		"create": {wire.FeatureForks, func(c *client.Client) error {
			_, err := c.CreateConversation(ctxT(t), wire.ConversationCreateRequest{CreationID: "c"})
			return err
		}, true},
		"preset": {wire.FeaturePresets, func(c *client.Client) error {
			_, err := c.Preset(ctxT(t), "review")
			return err
		}, true},
		"submit with require_manifest_hash": {wire.FeaturePresets, func(c *client.Client) error {
			_, err := c.Submit(ctxT(t), wire.SubmitRequest{SubmissionID: "s", Input: "i", Workspace: t.TempDir(), RequireManifestHash: &hash})
			return err
		}, false},
	}
	for _, withheld := range []string{wire.FeatureSubmissions, wire.FeatureForks, wire.FeaturePresets} {
		t.Run(withheld, func(t *testing.T) {
			h := newHarness(t)
			s := serveWith(t, h.Engine, h.Store, h.Hub, func(o *server.Options) { o.WithholdFeatures = []string{withheld} })
			c := s.dial()
			for name, r := range requests {
				err := r.send(c)
				switch {
				case r.feature == withheld:
					if !errors.Is(err, client.ErrEngineOlder) || !errors.Is(err, client.ErrNeverSent) {
						t.Errorf("%s: err = %v, want engine older and never sent", name, err)
					}
				case r.succeeds && err != nil:
					t.Errorf("%s failed though only %s is withheld: %v", name, withheld, err)
				case errors.Is(err, client.ErrEngineOlder):
					t.Errorf("%s refused though only %s is withheld: %v", name, withheld, err)
				}
			}
			if withheld == wire.FeaturePresets {
				if _, err := c.Submit(ctxT(t), wire.SubmitRequest{SubmissionID: "s2", Input: "i", Workspace: t.TempDir()}); errors.Is(err, client.ErrEngineOlder) {
					t.Errorf("submit without require_manifest_hash refused: %v", err)
				}
			}
		})
	}
}

// Prepare builds none of the new requests for an engine without their feature.
func TestV24PrepareRefusesRequestsOfWithheldFeatures(t *testing.T) {
	h := newHarness(t)
	s := serveWith(t, h.Engine, h.Store, h.Hub, func(o *server.Options) {
		o.WithholdFeatures = []string{wire.FeatureSubmissions, wire.FeatureForks, wire.FeaturePresets}
	})
	c := s.dial()
	for _, typ := range []string{wire.RequestSubmission, wire.RequestConversationCreate, wire.RequestPreset} {
		p, err := c.Prepare(typ, map[string]string{})
		if !errors.Is(err, client.ErrEngineOlder) || p != nil {
			t.Errorf("Prepare(%s) = %v, %v", typ, p, err)
		}
	}
	hash := "abc"
	for _, body := range []any{
		wire.SubmitRequest{SubmissionID: "s", RequireManifestHash: &hash},
		&wire.SubmitRequest{SubmissionID: "s", RequireManifestHash: &hash},
		map[string]any{"submission_id": "s", "require_manifest_hash": hash},
		json.RawMessage(`{"submission_id":"s","require_manifest_hash":"abc"}`),
	} {
		p, err := c.Prepare(wire.RequestSubmit, body)
		if !errors.Is(err, client.ErrEngineOlder) || p != nil {
			t.Errorf("Prepare(submit with require_manifest_hash, %T) = %v, %v", body, p, err)
		}
	}
	if p, err := c.Prepare(wire.RequestSubmit, wire.SubmitRequest{SubmissionID: "s"}); err != nil || p == nil {
		t.Errorf("Prepare(submit without require_manifest_hash) = %v, %v", p, err)
	}
}
