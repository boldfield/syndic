package openai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/transport"
)

// ResponsesAdapterVersion identifies the Responses dialect's adapter in
// capability records.
const ResponsesAdapterVersion = "openai-responses-v1"

// ResponsesAdapter is the adapter of the Responses dialect (v16 delta). It
// embeds the Chat Completions adapter for what does not depend on the body's
// shape: credential handling, the client and redirect rule, Cancel, Usage and
// CheckModels.
type ResponsesAdapter struct {
	*Adapter
}

// NewResponsesAdapter takes the arguments of New.
func NewResponsesAdapter(profile config.EndpointProfile, resolver config.SecretResolver) *ResponsesAdapter {
	return &ResponsesAdapter{Adapter: New(profile, resolver)}
}

// Probe is not built for this dialect yet.
func (a *ResponsesAdapter) Probe(ctx context.Context, endpoint, model string, opts transport.ProbeOptions) (transport.CapabilityRecord, error) {
	return transport.CapabilityRecord{}, errors.New("the probe of the responses dialect is not built")
}

// Complete posts one request to {base_url}/responses and reads the reply
// (v16 delta sections 3 and 4).
func (a *ResponsesAdapter) Complete(ctx context.Context, req transport.CompleteRequest) (transport.CompleteResult, error) {
	if err := validateMessages(req.Messages); err != nil {
		return a.finish(newCompleteResult(req), transport.ClassifyInput{}, nil, err)
	}

	body, err := buildResponsesRequestBody(req, a.profile.ReasoningEffort(req.Model), nil)
	if err != nil {
		return a.finish(newCompleteResult(req), transport.ClassifyInput{}, nil, err)
	}
	bodyBytes, err := json.Marshal(body)
	if err != nil {
		return a.finish(newCompleteResult(req), transport.ClassifyInput{}, nil, fmt.Errorf("%w: %w", transport.ErrNotSent, err))
	}

	reply := a.exchange(ctx, req, "/responses", bodyBytes)
	if !reply.bodyReady {
		return a.finish(reply.result, reply.in, reply.header, reply.err)
	}
	return a.parseResponsesReply(reply)
}

// parseResponsesReply maps a 2xx body, read whole by exchange, onto the
// result and finishes it.
func (a *ResponsesAdapter) parseResponsesReply(reply exchangeReply) (transport.CompleteResult, error) {
	result, recv := reply.result, reply.in

	parsed, usable := parseResponsesBody(reply.rawBody)
	if !usable {
		result.Status = transport.StatusError
		result.TransportStatus = transport.TransportStatusMalformedBody
		recv.BodyRead = transport.BodyUnparsable
		return a.finish(result, recv, reply.header, nil)
	}

	result.Text, _ = transport.Scrub(parsed.Text, reply.secrets)
	result.ReportedModel = parsed.Model
	result.NativeFinish = parsed.NativeFinish
	result.Status = parsed.Status
	result.TransportStatus = transport.TransportStatusOK

	if len(parsed.ToolCalls) > 0 {
		result.ToolCalls = make([]transport.ToolCall, len(parsed.ToolCalls))
		for i, call := range parsed.ToolCalls {
			id, _ := transport.Scrub(call.ID, reply.secrets)
			name, _ := transport.Scrub(call.Function.Name, reply.secrets)
			args, _ := transport.Scrub(call.Function.Arguments, reply.secrets)
			result.ToolCalls[i] = transport.ToolCall{
				ID:   id,
				Type: call.Type,
				Function: transport.ToolCallFunction{
					Name:      name,
					Arguments: args,
				},
			}
		}
	}

	if parsed.Usage != nil {
		result.Usage = &transport.Usage{Prompt: parsed.Usage.Prompt, Completion: parsed.Usage.Completion}
		a.mu.Lock()
		a.lastUsage = &transport.Usage{Prompt: parsed.Usage.Prompt, Completion: parsed.Usage.Completion}
		a.mu.Unlock()
	}

	return a.finish(result, recv, reply.header, nil)
}
