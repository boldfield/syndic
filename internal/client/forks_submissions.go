package client

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/boldfield/syndic/internal/wire"
)

// requireFeature refuses, before anything is sent, a request that needs a
// feature the engine's hello did not carry (v24 delta, section 5).
func (c *Client) requireFeature(feature, what string) error {
	if c.HelloHasFeature(feature) {
		return nil
	}
	return &engineOlderError{what: what}
}

// requireFeatureForRequest is requireFeature for the request types the v24
// delta adds, so that Prepare refuses them too.
func (c *Client) requireFeatureForRequest(typ string, body any) error {
	switch typ {
	case wire.RequestSubmit:
		// Inspect the serialized body, so that no Go representation of it
		// (a struct, a map, raw JSON) carries the member past the gate.
		var member struct {
			RequireManifestHash *json.RawMessage `json:"require_manifest_hash"`
		}
		if raw, err := json.Marshal(body); err == nil {
			_ = json.Unmarshal(raw, &member)
		}
		hash := member.RequireManifestHash
		if hash != nil {
			return c.requireFeature(wire.FeaturePresets, "require_manifest_hash")
		}
	case wire.RequestSubmission:
		return c.requireFeature(wire.FeatureSubmissions, "submission requests")
	case wire.RequestConversationCreate:
		return c.requireFeature(wire.FeatureForks, "conversation_create")
	case wire.RequestPreset:
		return c.requireFeature(wire.FeaturePresets, "preset requests")
	}
	return nil
}

// Submission looks the submit with this id up. It starts nothing.
func (c *Client) Submission(ctx context.Context, submissionID string) (wire.SubmissionReply, error) {
	return c.submission(ctx, wire.SubmissionRequest{SubmissionID: submissionID})
}

// CloseSubmission closes the id so that no turn is ever created for it, or
// reports the turn that exists. It never sends a submit. Only a received
// admitted or closed is final; the caller asks again otherwise.
func (c *Client) CloseSubmission(ctx context.Context, submissionID string) (wire.SubmissionReply, error) {
	return c.submission(ctx, wire.SubmissionRequest{SubmissionID: submissionID, Close: true})
}

func (c *Client) submission(ctx context.Context, req wire.SubmissionRequest) (wire.SubmissionReply, error) {
	var reply wire.SubmissionReply
	body, err := c.doRequest(ctx, wire.RequestSubmission, req)
	if err != nil {
		return reply, err
	}
	if err := json.Unmarshal(body, &reply); err != nil {
		return reply, fmt.Errorf("unmarshal submission reply: %w", err)
	}
	return reply, nil
}

// CreateConversation creates a conversation, a root or a fork. The creation_id
// is the caller's, kept by the caller to ask again; the client never mints one.
func (c *Client) CreateConversation(ctx context.Context, req wire.ConversationCreateRequest) (wire.ConversationCreateReply, error) {
	var reply wire.ConversationCreateReply
	body, err := c.doRequest(ctx, wire.RequestConversationCreate, req)
	if err != nil {
		return reply, err
	}
	if err := json.Unmarshal(body, &reply); err != nil {
		return reply, fmt.Errorf("unmarshal conversation_create reply: %w", err)
	}
	return reply, nil
}

// Preset reads what the preset is under the run's manifest.
func (c *Client) Preset(ctx context.Context, name string) (wire.PresetReply, error) {
	var reply wire.PresetReply
	body, err := c.doRequest(ctx, wire.RequestPreset, wire.PresetRequest{Name: name})
	if err != nil {
		return reply, err
	}
	if err := json.Unmarshal(body, &reply); err != nil {
		return reply, fmt.Errorf("unmarshal preset reply: %w", err)
	}
	return reply, nil
}
