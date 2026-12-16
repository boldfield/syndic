package engine

import (
	"crypto/rand"
	"math"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/budget"
	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/transport"
)

type allowanceFixture struct {
	e       *Engine
	pb      partBudget
	carrier allowanceCarrier
	calls   []journal.ToolCall
	maxOut  int
}

// newAllowanceFixture builds the author's next-request carrier for a step of
// n calls, with room tokens above the step at its reservations.
func newAllowanceFixture(t *testing.T, rate float64, overhead, n, room int, longIDs bool) *allowanceFixture {
	t.Helper()
	return newAllowanceFixtureFor(t, config.DialectChatCompletionsV1, rate, overhead, n, room, longIDs)
}

// newAllowanceFixtureFor is newAllowanceFixture for an endpoint of the given dialect.
func newAllowanceFixtureFor(t *testing.T, dialect string, rate float64, overhead, n, room int, longIDs bool) *allowanceFixture {
	t.Helper()
	return newAllowanceFixtureWith(t, dialect, rate, overhead, n, room, longIDs, nil)
}

// newAllowanceFixtureWith is newAllowanceFixtureFor for a request that already
// holds the messages prior after its first user message.
func newAllowanceFixtureWith(t *testing.T, dialect string, rate float64, overhead, n, room int, longIDs bool, prior []transport.Message) *allowanceFixture {
	t.Helper()
	pb := partBudget{
		tokensPerByteMax: rate, bytesPerToken: 1, dialect: dialect,
		overheads: budget.Overheads{MessageTokens: overhead, RequestTokens: 3},
	}
	e := &Engine{rand: rand.Reader}
	pad := ""
	if longIDs {
		pad = strings.Repeat("a", 300)
	}
	var calls []journal.ToolCall
	var tcs []transport.ToolCall
	for i := 0; i < n; i++ {
		id := pad + string(rune('a'+i))
		calls = append(calls, journal.ToolCall{Name: "read_file", ProviderCallID: id})
		args := `{"path":"` + pad + `"}`
		tcs = append(tcs, transport.ToolCall{ID: id, Type: "function", Function: transport.ToolCallFunction{Name: "read_file", Arguments: args}})
	}
	req := transport.CompleteRequest{Messages: []transport.Message{{Role: "system", Content: "sys"}, {Role: "user", Content: "do it"}}}
	req.Messages = append(req.Messages, prior...)
	defs := []transport.Tool{{Type: "function", Function: transport.ToolFunction{Name: "read_file", Description: "reads", Parameters: map[string]any{"type": "object"}}}}
	f := &allowanceFixture{e: e, pb: pb, calls: calls, maxOut: 11}
	f.carrier = e.authorNextCarrier(pb, "a", req, transport.CompleteResult{Text: "hi", ToolCalls: tcs}, defs, f.maxOut)
	msgs, d, err := f.carrier.render(stepSlots(calls, nil), nil)
	if err != nil {
		t.Fatal(err)
	}
	f.pb.contextBound = pb.admission(msgs, d) + f.maxOut + room
	f.carrier.pb = f.pb
	return f
}

// built builds the real request with the call at index holding l bytes and
// reports whether it passes admission.
func (f *allowanceFixture) built(delivered []toolCallOutcome, index, l int) bool {
	slots := stepSlots(f.calls, delivered)
	slots[index] = reservedOutcome(f.calls[index], max(l, resultReservation))
	return f.carrier.passes(slots)
}

func TestAllowanceMatchesBuildingAndTesting(t *testing.T) {
	for _, rate := range []float64{1, 0.25, 0.3, 1.5, 0.37, 2} {
		for _, overhead := range []int{0, 9} {
			for _, longIDs := range []bool{false, true} {
				for _, room := range []int{0, 1, 2, 3, 100, 777, 5000} {
					f := newAllowanceFixture(t, rate, overhead, 1, room, longIDs)
					const maxResult = 1 << 20
					got, fits := allowance([]allowanceCarrier{f.carrier}, f.calls, nil, 0, maxResult)
					if !fits {
						t.Fatalf("rate %v room %d: reservation does not fit", rate, room)
					}
					if got >= maxResult {
						t.Fatalf("rate %v room %d: allowance %d is the setting", rate, room, got)
					}
					if !f.built(nil, 0, got) {
						t.Errorf("rate %v overhead %d ids %v room %d: %d bytes built does not pass", rate, overhead, longIDs, room, got)
					}
					if f.built(nil, 0, got+1) {
						t.Errorf("rate %v overhead %d ids %v room %d: %d bytes built passes", rate, overhead, longIDs, room, got+1)
					}
				}
			}
		}
	}
}

func TestAllowanceIsTheSettingWhenLesser(t *testing.T) {
	f := newAllowanceFixture(t, 1, 0, 1, 100000, false)
	for _, setting := range []int{0, 1, 100, 255, 256, 257, 4000} {
		got, fits := allowance([]allowanceCarrier{f.carrier}, f.calls, nil, 0, setting)
		if !fits || got != setting {
			t.Errorf("setting %d: got %d, %v", setting, got, fits)
		}
	}
}

func TestAllowanceReservationDoesNotFit(t *testing.T) {
	f := newAllowanceFixture(t, 1, 0, 1, 0, false)
	f.pb.contextBound--
	f.carrier.pb = f.pb
	got, fits := allowance([]allowanceCarrier{f.carrier}, f.calls, nil, 0, 1000)
	if fits || got != 0 {
		t.Fatalf("got %d, %v", got, fits)
	}
	if r := residual([]allowanceCarrier{f.carrier}, nil); r != 0 {
		t.Fatalf("residual %d", r)
	}
}

func TestAllowanceNearIntegerLimit(t *testing.T) {
	f := newAllowanceFixture(t, 1, 0, 1, 0, false)
	f.pb.contextBound = math.MaxInt
	f.carrier.pb = f.pb
	got, fits := allowance([]allowanceCarrier{f.carrier}, f.calls, nil, 0, 5000)
	if !fits || got != 5000 {
		t.Fatalf("got %d, %v", got, fits)
	}
	if r := residual([]allowanceCarrier{f.carrier}, nil); r <= 5000 {
		t.Fatalf("residual %d", r)
	}
	// A bound a little under the limit, with the admission of a result near it.
	f.pb.contextBound = math.MaxInt - 10
	f.pb.tokensPerByteMax = 0.5
	f.carrier.pb = f.pb
	if got, _ := allowance([]allowanceCarrier{f.carrier}, f.calls, nil, 0, 5000); got != 5000 {
		t.Fatalf("got %d", got)
	}
	// Saturated arithmetic: a result over the whole int range never fits.
	f.pb.contextBound = 1 << 40
	f.carrier.pb = f.pb
	r := residual([]allowanceCarrier{f.carrier}, nil)
	if r <= 0 || r >= math.MaxInt/2 {
		t.Fatalf("residual %d", r)
	}
}

func TestAllowanceBuiltNearIntegerLimit(t *testing.T) {
	for _, rate := range []float64{1, 0.37} {
		for _, room := range []int{0, 5, 300} {
			f := newAllowanceFixture(t, rate, 2, 1, room, false)
			msgs, defs, err := f.carrier.render(stepSlots(f.calls, nil), nil)
			if err != nil {
				t.Fatal(err)
			}
			base := f.pb.admission(msgs, defs)
			// An output bound that puts the context bound a few tokens under
			// the integer limit, leaving only room tokens above the step.
			f.maxOut = math.MaxInt - base - room - 5
			f.carrier.maxOut = f.maxOut
			f.pb.contextBound = base + f.maxOut + room
			f.carrier.pb = f.pb
			got, fits := allowance([]allowanceCarrier{f.carrier}, f.calls, nil, 0, 1<<20)
			if !fits || got >= 1<<20 {
				t.Fatalf("rate %v room %d: %d, %v", rate, room, got, fits)
			}
			if !f.built(nil, 0, got) || f.built(nil, 0, got+1) {
				t.Errorf("rate %v room %d: allowance %d is not the boundary of the built request", rate, room, got)
			}
		}
	}
}

func TestAllowanceThreeCalls(t *testing.T) {
	for _, room := range []int{300, 1000, 9000} {
		f := newAllowanceFixture(t, 1, 2, 3, room, false)
		cs := []allowanceCarrier{f.carrier}
		first, _ := allowance(cs, f.calls, nil, 0, 1<<20)
		// The first call delivers 700 bytes (or its limit): the second's
		// allowance accounts for it as delivered and the third at 256.
		take := min(first, 700)
		delivered := []toolCallOutcome{reservedOutcome(f.calls[0], take)}
		if take < resultReservation {
			delivered[0].content = delivered[0].content[:take]
		}
		second, fits := allowance(cs, f.calls, delivered, 1, 1<<20)
		if !fits {
			t.Fatalf("room %d: reservation does not fit", room)
		}
		if !f.built(delivered, 1, second) || f.built(delivered, 1, second+1) {
			t.Errorf("room %d: allowance %d is not the boundary of the built request", room, second)
		}
		// A reservation replaced by a result is not counted twice: the
		// allowance with the first call's 256 bytes delivered is the boundary
		// of the request built with them in place once.
		same := []toolCallOutcome{reservedOutcome(f.calls[0], resultReservation)}
		b, _ := allowance(cs, f.calls, same, 1, 1<<20)
		if !f.built(same, 1, b) || f.built(same, 1, b+1) {
			t.Errorf("room %d: allowance %d with the reservation's bytes delivered is not the boundary", room, b)
		}
		// A smaller delivered result leaves more room.
		if take > 100 {
			small := []toolCallOutcome{reservedOutcome(f.calls[0], take)}
			small[0].content = small[0].content[:take-100]
			if more, _ := allowance(cs, f.calls, small, 1, 1<<20); more < second+100 && second+100 < 1<<20 {
				t.Errorf("room %d: %d with 100 bytes less delivered, was %d", room, more, second)
			}
		}
	}
}

func TestAllowanceIgnoresDelimiter(t *testing.T) {
	figures := func(seed byte) (int, int) {
		f := newAllowanceFixture(t, 1, 2, 2, 800, false)
		f.e.rand = strings.NewReader(strings.Repeat(string([]byte{seed, seed + 1, seed + 2, 7}), 64))
		cs := []allowanceCarrier{f.carrier}
		a, fits := allowance(cs, f.calls, nil, 0, 1<<20)
		if !fits {
			t.Fatal("reservation does not fit")
		}
		return a, residual(cs, []toolCallOutcome{reservedOutcome(f.calls[0], 10), reservedOutcome(f.calls[1], 10)})
	}
	a1, r1 := figures(1)
	a2, r2 := figures(200)
	if a1 != a2 || r1 != r2 {
		t.Fatalf("allowance %d and %d, residual %d and %d", a1, a2, r1, r2)
	}
}

func TestResidual(t *testing.T) {
	big := newAllowanceFixture(t, 1, 2, 1, 1<<20, false)
	delivered := []toolCallOutcome{reservedOutcome(big.calls[0], 50)}
	r := residual([]allowanceCarrier{big.carrier}, delivered)
	if r <= 1<<16 {
		t.Fatalf("residual %d with room for many results", r)
	}
	// It is the boundary of the built hypothetical request.
	small := newAllowanceFixture(t, 0.37, 3, 1, 5000, false)
	delivered = []toolCallOutcome{reservedOutcome(small.calls[0], 50)}
	r = residual([]allowanceCarrier{small.carrier}, delivered)
	hc := hypotheticalCall()
	call := journal.ToolCall{Name: hc.Function.Name, ProviderCallID: hc.ID}
	for _, tc := range []struct {
		n    int
		want bool
	}{{r, true}, {r + 1, false}} {
		msgs, defs, err := small.carrier.render(delivered, ptr(reservedOutcome(call, max(tc.n, resultReservation))))
		if err != nil {
			t.Fatal(err)
		}
		if got := budget.Fits(small.pb.admission(msgs, defs), small.maxOut, small.pb.usable()); got != tc.want {
			t.Errorf("hypothetical result of %d bytes passes: %v", tc.n, got)
		}
	}
	// The hypothetical request is the one the design describes: the step's
	// messages, the step's allowance line, the exchange with its limit
	// statement, and the allowance line of the exchange.
	msgs, _, err := small.carrier.render(delivered, ptr(reservedOutcome(call, 40)))
	if err != nil {
		t.Fatal(err)
	}
	var lines []int
	for i, m := range msgs {
		if m.Role == "user" && m.Content == strings.Repeat("x", allowanceLineBytes) {
			lines = append(lines, i)
		}
	}
	n := len(msgs)
	if len(lines) != 2 || lines[1] != n-1 || msgs[lines[0]+1].Role != "assistant" || msgs[lines[0]+2].Role != "tool" || lines[0]+3 >= lines[1] {
		t.Fatalf("allowance lines at %v of %d messages", lines, n)
	}
	// No room for the reservation.
	none := newAllowanceFixture(t, 1, 0, 1, 0, false)
	none.pb.contextBound -= 400
	none.carrier.pb = none.pb
	if r := residual([]allowanceCarrier{none.carrier}, nil); r != 0 {
		t.Fatalf("residual %d", r)
	}
}

func ptr[T any](v T) *T { return &v }

// On anthropic_messages_v1 the allowance is the boundary of the request built
// with this dialect's own count (v25 delta, sections 8 and 9, "Admission"),
// with earlier lines counted by content length and the new one priced at 96.
func TestAllowanceMessagesDialectIsTheBoundaryOfItsOwnCount(t *testing.T) {
	differs := false
	for _, rate := range []float64{1, 0.37, 2} {
		for _, overhead := range []int{0, 9} {
			for _, n := range []int{1, 3} {
				for _, room := range []int{0, 1, 3, 100, 777, 5000} {
					f := newAllowanceFixtureFor(t, config.DialectAnthropicMessagesV1, rate, overhead, n, room, false)
					cs := []allowanceCarrier{f.carrier}
					got, fits := allowance(cs, f.calls, nil, 0, 1<<20)
					if !fits {
						t.Fatalf("rate %v room %d: reservation does not fit", rate, room)
					}
					if !f.built(nil, 0, got) || f.built(nil, 0, got+1) {
						t.Errorf("rate %v overhead %d calls %d room %d: allowance %d is not the boundary of the built request", rate, overhead, n, room, got)
					}
					// At the same usable bound the two dialects, which count
					// calls and definitions differently, give different figures.
					chat := newAllowanceFixtureFor(t, config.DialectChatCompletionsV1, rate, overhead, n, room, false)
					f.pb.contextBound = chat.pb.contextBound
					f.carrier.pb = f.pb
					same, _ := allowance([]allowanceCarrier{f.carrier}, f.calls, nil, 0, 1<<20)
					if other, _ := allowance([]allowanceCarrier{chat.carrier}, chat.calls, nil, 0, 1<<20); other != same {
						differs = true
					}
				}
			}
		}
	}
	if !differs {
		t.Error("the two dialects' allowances never differ at the same room")
	}
}

// A request holding two earlier allowance lines and a new one is counted with
// each line's content length, and the allowance computed before the new line
// is written prices that one line at 96 bytes: it is the boundary of the
// request built with the earlier lines at their length, on each dialect at its
// own count (v25 delta, section 9, "Admission").
func TestAllowanceWithTwoEarlierLinesCountsEachByContentLength(t *testing.T) {
	earlier := []transport.Message{
		{Role: "user", Content: allowanceLineFor(8192)},
		{Role: "user", Content: allowanceLineFor(1 << 20)},
	}
	if a, b := len(earlier[0].Content), len(earlier[1].Content); a == allowanceLineBytes || b == allowanceLineBytes || a == b {
		t.Fatalf("earlier lines of %d and %d bytes do not tell content length from the price %d", a, b, allowanceLineBytes)
	}
	for _, dialect := range []string{config.DialectChatCompletionsV1, config.DialectAnthropicMessagesV1} {
		for _, room := range []int{0, 1, 5, 100, 777} {
			bare := newAllowanceFixtureWith(t, dialect, 1, 0, 1, room, false, nil)
			f := newAllowanceFixtureWith(t, dialect, 1, 0, 1, room, false, earlier)
			slots := stepSlots(f.calls, nil)
			with, defs, err := f.carrier.render(slots, nil)
			if err != nil {
				t.Fatal(err)
			}
			without, _, err := bare.carrier.render(slots, nil)
			if err != nil {
				t.Fatal(err)
			}
			if last := with[len(with)-1].Content; len(last) != allowanceLineBytes {
				t.Fatalf("%s: new line is %d bytes, want %d", dialect, len(last), allowanceLineBytes)
			}
			want := len(earlier[0].Content) + len(earlier[1].Content)
			if got := budget.PromptBytesFor(dialect, with, defs) - budget.PromptBytesFor(dialect, without, defs); got != want {
				t.Errorf("%s: two earlier lines add %d bytes, want %d", dialect, got, want)
			}
			got, fits := allowance([]allowanceCarrier{f.carrier}, f.calls, nil, 0, 1<<20)
			if !fits {
				t.Fatalf("%s room %d: reservation does not fit", dialect, room)
			}
			if !f.built(nil, 0, got) || f.built(nil, 0, got+1) {
				t.Errorf("%s room %d: allowance %d is not the boundary of the request with the earlier lines at their length and the new one at %d", dialect, room, got, allowanceLineBytes)
			}
		}
	}
	// At the same residual the two dialects count the same messages differently.
	chat := newAllowanceFixtureWith(t, config.DialectChatCompletionsV1, 1, 0, 1, 100, false, earlier)
	msgs := newAllowanceFixtureWith(t, config.DialectAnthropicMessagesV1, 1, 0, 1, 100, false, earlier)
	cm, cd, _ := chat.carrier.render(stepSlots(chat.calls, nil), nil)
	mm, md, _ := msgs.carrier.render(stepSlots(msgs.calls, nil), nil)
	if budget.PromptBytesFor(config.DialectChatCompletionsV1, cm, cd) == budget.PromptBytesFor(config.DialectAnthropicMessagesV1, mm, md) {
		t.Error("the two dialects count the same request alike")
	}
}

// The allowance figure computed before the new line is written, with two
// earlier lines in the request, equals the figure the same arithmetic gives on
// chat_completions_v1 for the same messages: each dialect is given the same
// room above its own count of the request, and the earlier lines and the new
// one cost the same bytes on both (v25 delta, section 9, "Admission").
func TestAllowanceWithEarlierLinesEqualsChatCompletionsFigure(t *testing.T) {
	earlier := []transport.Message{
		{Role: "user", Content: allowanceLineFor(8192)},
		{Role: "user", Content: allowanceLineFor(1 << 20)},
	}
	for _, room := range []int{0, 1, 5, 100, 777, 5000} {
		chat := newAllowanceFixtureWith(t, config.DialectChatCompletionsV1, 1, 0, 1, room, false, earlier)
		msgs := newAllowanceFixtureWith(t, config.DialectAnthropicMessagesV1, 1, 0, 1, room, false, earlier)
		want, fits := allowance([]allowanceCarrier{chat.carrier}, chat.calls, nil, 0, 1<<20)
		if !fits {
			t.Fatalf("room %d: chat_completions_v1 reservation does not fit", room)
		}
		got, fits := allowance([]allowanceCarrier{msgs.carrier}, msgs.calls, nil, 0, 1<<20)
		if !fits {
			t.Fatalf("room %d: messages reservation does not fit", room)
		}
		if got != want {
			t.Errorf("room %d: anthropic_messages_v1 allowance %d, chat_completions_v1 %d", room, got, want)
		}
	}
}
