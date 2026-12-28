package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/boldfield/syndic/internal/wire"
)

// ErrEngineOlder is the error of a request the client refuses to build because
// the engine's hello lacks the feature it belongs to (v24 delta, section 5).
// Nothing is sent; the error also holds ErrNeverSent.
var ErrEngineOlder = errors.New("client: the engine is older than this client")

// ErrEngineLacksTurns is the error of a Dial whose hello reply lacks the turns
// feature (v17 delta, section 6): the engine is older than the client. The
// connection is closed before any other request is sent or event read. It is
// ErrEngineOlder.
var ErrEngineLacksTurns = fmt.Errorf("%w: its hello does not declare %s", ErrEngineOlder, wire.FeatureTurns)

type engineOlderError struct{ feature string }

func (e *engineOlderError) Error() string {
	return fmt.Sprintf("%v: the engine does not support %s", ErrEngineOlder, e.feature)
}

func (e *engineOlderError) Is(target error) bool {
	return target == ErrEngineOlder || target == ErrNeverSent
}

// requireFeatures refuses a request the engine's hello says it cannot honour:
// submission without submissions, conversation_create without forks, preset
// without presets, and a submit that carries require_manifest_hash without
// presets, which an older engine would ignore and admit. The member is looked
// for in the encoded body, whatever the Go value it came from, by its decoded
// name and as the engine's decoder matches names, whatever its value. A submit
// that carries require_tip needs tip, matched byte for byte (v28 delta,
// section 4); one that carries both members needs both features.
func (c *Client) requireFeatures(typ string, body json.RawMessage) error {
	var feature string
	var lacking []string
	switch typ {
	case wire.RequestSubmission:
		feature = wire.FeatureSubmissions
	case wire.RequestConversationCreate:
		feature = wire.FeatureForks
	case wire.RequestPreset:
		feature = wire.FeaturePresets
	case wire.RequestConversationSandbox:
		feature = wire.FeatureConversationSandbox
	case wire.RequestSubmit:
		if hasMemberFold(body, "require_manifest_hash") && !c.HelloHasFeature(wire.FeaturePresets) {
			lacking = append(lacking, wire.FeaturePresets)
		}
		if hasMemberExact(body, "require_tip") && !c.HelloHasFeature(wire.FeatureTip) {
			lacking = append(lacking, wire.FeatureTip)
		}
	}
	if feature != "" && !c.HelloHasFeature(feature) {
		lacking = append(lacking, feature)
	}
	if len(lacking) == 0 {
		return nil
	}
	return &engineOlderError{feature: strings.Join(lacking, ", ")}
}

// hasMemberFold reports whether body is an object with a member whose decoded
// name equals name under case folding, as encoding/json matches a struct
// field. A body that is not an object has no member.
func hasMemberFold(body json.RawMessage, name string) bool {
	return hasMember(body, func(key string) bool { return strings.EqualFold(key, name) })
}

// hasMemberExact reports whether body is an object with a member whose decoded
// name equals name byte for byte, as the engine identifies require_tip: no case
// folding, so Require_Tip is not the member.
func hasMemberExact(body json.RawMessage, name string) bool {
	return hasMember(body, func(key string) bool { return key == name })
}

func hasMember(body json.RawMessage, match func(string) bool) bool {
	dec := json.NewDecoder(bytes.NewReader(body))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return false
	}
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return false
		}
		if key, ok := tok.(string); ok && match(key) {
			return true
		}
		var skip json.RawMessage
		if err := dec.Decode(&skip); err != nil {
			return false
		}
	}
	return false
}

// newRequest builds the frame of a request, refusing one of a feature the
// engine lacks.
func (c *Client) newRequest(id, typ string, body any) (wire.Frame, error) {
	frame, err := wire.NewRequest(id, typ, body)
	if err != nil {
		return wire.Frame{}, fmt.Errorf("create request: %w", err)
	}
	if err := c.requireFeatures(typ, frame.Body); err != nil {
		return wire.Frame{}, err
	}
	return frame, nil
}

// Submission looks up what became of submissionID: admitted, with its turn
// and conversation, closed, or unknown. It writes nothing.
func (c *Client) Submission(ctx context.Context, submissionID string) (wire.SubmissionReply, error) {
	return c.submission(ctx, wire.SubmissionRequest{SubmissionID: submissionID})
}

// CloseSubmission closes submissionID so that no submit of it is ever
// admitted, or reports that one already was. It sends a submission request
// with close and never a submit.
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

// CreateConversation creates a conversation: a root in req.Workspace, or a
// fork at req.FromTurn. req.CreationID is the caller's, sent as given and
// never made up here, so that sending the same request again after a lost
// reply is a replay.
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

// Preset reads what the preset name is under the run's manifest, with the
// manifest_hash a submit may require.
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
