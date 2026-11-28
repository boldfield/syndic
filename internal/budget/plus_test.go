package budget

import (
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/transport"
)

// The Plus functions equal the plain ones over the request with the extra
// bytes built into its first user message.
func TestPlusMatchesPaddedMessage(t *testing.T) {
	o := Overheads{MessageTokens: 8, RequestTokens: 16}
	msgs := []transport.Message{{Role: "system", Content: "sys"}, {Role: "user", Content: "hello"}, {Role: "assistant", Content: "x"}}
	padded := append([]transport.Message(nil), msgs...)
	padded[1].Content += strings.Repeat("z", 1001)
	if got, want := RequestAdmissionTokensPlus(msgs, nil, 1001, 1.3, o), RequestAdmissionTokens(padded, nil, 1.3, o); got != want {
		t.Fatalf("admission %d, want %d", got, want)
	}
	if got, want := RequestEstimateTokensPlus(msgs, nil, 1001, 2.7, o), RequestEstimateTokens(padded, nil, 2.7, o); got != want {
		t.Fatalf("estimate %d, want %d", got, want)
	}
	if msgs[1].Content != "hello" {
		t.Fatal("caller's messages modified")
	}
	// No user message: the extra bytes are a message of their own.
	only := []transport.Message{{Role: "system", Content: "sys"}}
	with := append(only[:1:1], transport.Message{Role: "user", Content: strings.Repeat("z", 10)})
	if got, want := RequestEstimateTokensPlus(only, nil, 10, 2, o), RequestEstimateTokens(with, nil, 2, o); got != want {
		t.Fatalf("no user message: %d, want %d", got, want)
	}
}
