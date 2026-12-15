package openai

import (
	"context"
	"net/http"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/transport"
)

// MessagesAdapterVersion identifies the Messages dialect's adapter in
// capability records (v25 delta section 2).
const MessagesAdapterVersion = "anthropic-messages-v1"

// messagesVersionHeader is the value of anthropic-version (v25 delta section 3).
const messagesVersionHeader = "2023-06-01"

// MessagesAdapter is the adapter of the Messages dialect (v25 delta). It
// embeds the Chat Completions adapter for what does not depend on the dialect:
// the client and redirect rule, the exchange, Cancel and Usage.
type MessagesAdapter struct {
	*Adapter
}

// NewMessagesAdapter takes the arguments of New.
func NewMessagesAdapter(profile config.EndpointProfile, resolver config.SecretResolver) *MessagesAdapter {
	a := &MessagesAdapter{Adapter: New(profile, resolver)}
	a.headerFn = a.messagesHeaders
	return a
}

// messagesHeaders builds the headers of every request the adapter sends
// (v25 delta section 3), and returns the secret values it resolved. There is
// no Authorization header and no anthropic-beta header of the adapter's own;
// x-api-key is the profile's auth secret and is absent without one.
func (a *MessagesAdapter) messagesHeaders() (http.Header, []string, error) {
	headers := make(http.Header)
	var secrets []string
	for name, ref := range a.profile.ExtraHeaders {
		val, err := a.resolver.Resolve(ref)
		if err != nil {
			return nil, secrets, err
		}
		secrets = append(secrets, val)
		headers.Set(name, val)
	}
	if a.profile.Auth != nil {
		val, err := a.resolver.Resolve(*a.profile.Auth)
		if err != nil {
			return nil, secrets, err
		}
		secrets = append(secrets, val)
		headers.Set("x-api-key", val)
	}
	headers.Set("anthropic-version", messagesVersionHeader)
	headers.Set("content-type", "application/json")
	return headers, secrets, nil
}

// Complete posts one request to {base_url}/messages (v25 delta section 3).
// The reply is read as v25 delta section 4 says.
func (a *MessagesAdapter) Complete(ctx context.Context, req transport.CompleteRequest) (transport.CompleteResult, error) {
	bodyBytes, err := buildMessagesRequestBody(req, a.profile.EffectivePromptCache())
	if err != nil {
		return a.finish(newCompleteResult(req), transport.ClassifyInput{}, nil, err)
	}
	reply := a.exchange(ctx, req, "/messages", bodyBytes)
	if !reply.bodyReady {
		return a.finish(reply.result, reply.in, reply.header, reply.err)
	}
	return a.parseMessagesReply(reply)
}

// parseMessagesReply maps a 2xx body, read whole by exchange, onto the result
// and finishes it. The reported model and the native finish are not scrubbed.
func (a *MessagesAdapter) parseMessagesReply(reply exchangeReply) (transport.CompleteResult, error) {
	result, recv := reply.result, reply.in

	parsed, usable := parseMessagesBody(reply.rawBody)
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

	result.Usage = parsed.Usage.Copy()
	a.mu.Lock()
	a.lastUsage = parsed.Usage.Copy()
	a.mu.Unlock()

	return a.finish(result, recv, reply.header, nil)
}
