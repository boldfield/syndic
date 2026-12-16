package openai

import (
	"fmt"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/transport"
)

// ForDialect returns the adapter the profile's dialect names and that
// adapter's version string (v25 delta section 2). Any other dialect, the empty one included, is an
// error: there is no fallback from one dialect to the other (v16 delta
// section 2).
func ForDialect(profile config.EndpointProfile, resolver config.SecretResolver) (transport.Adapter, string, error) {
	switch profile.Dialect {
	case config.DialectChatCompletionsV1:
		return New(profile, resolver), AdapterVersion, nil
	case config.DialectResponsesV1:
		return NewResponsesAdapter(profile, resolver), ResponsesAdapterVersion, nil
	case config.DialectAnthropicMessagesV1:
		return NewMessagesAdapter(profile, resolver), MessagesAdapterVersion, nil
	default:
		return nil, "", fmt.Errorf("endpoint %q: unsupported dialect %q", profile.Name, profile.Dialect)
	}
}
