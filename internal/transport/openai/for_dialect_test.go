package openai

import (
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/config"
)

func TestForDialectChoosesAdapterByDialect(t *testing.T) {
	chat, chatVersion, err := ForDialect(config.EndpointProfile{Name: "c", Dialect: config.DialectChatCompletionsV1}, &mockResolver{})
	if err != nil {
		t.Fatalf("chat_completions_v1: %v", err)
	}
	if _, ok := chat.(*Adapter); !ok {
		t.Errorf("chat_completions_v1 built %T, want *Adapter", chat)
	}
	if chatVersion != "openai-v2" {
		t.Errorf("chat_completions_v1 version %q, want openai-v2", chatVersion)
	}

	responses, responsesVersion, err := ForDialect(config.EndpointProfile{Name: "r", Dialect: config.DialectResponsesV1}, &mockResolver{})
	if err != nil {
		t.Fatalf("responses_v1: %v", err)
	}
	if _, ok := responses.(*ResponsesAdapter); !ok {
		t.Errorf("responses_v1 built %T, want *ResponsesAdapter", responses)
	}
	if responsesVersion != ResponsesAdapterVersion {
		t.Errorf("responses_v1 version %q, want %q", responsesVersion, ResponsesAdapterVersion)
	}

	messages, messagesVersion, err := ForDialect(config.EndpointProfile{Name: "m", Dialect: config.DialectAnthropicMessagesV1}, &mockResolver{})
	if err != nil {
		t.Fatalf("anthropic_messages_v1: %v", err)
	}
	if _, ok := messages.(*MessagesAdapter); !ok {
		t.Errorf("anthropic_messages_v1 built %T, want *MessagesAdapter", messages)
	}
	if messagesVersion != "anthropic-messages-v1" {
		t.Errorf("anthropic_messages_v1 version %q, want anthropic-messages-v1", messagesVersion)
	}
}

func TestForDialectRefusesOtherDialects(t *testing.T) {
	for _, dialect := range []string{"", "responses", "chat_completions_v2"} {
		a, version, err := ForDialect(config.EndpointProfile{Name: "x", Dialect: dialect}, &mockResolver{})
		if err == nil {
			t.Errorf("dialect %q: no error", dialect)
			continue
		}
		if a != nil || version != "" {
			t.Errorf("dialect %q: adapter %v version %q alongside an error", dialect, a, version)
		}
		if !strings.Contains(err.Error(), `"x"`) {
			t.Errorf("dialect %q: error %q does not name the endpoint", dialect, err)
		}
	}
}
