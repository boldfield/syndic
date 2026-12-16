package openai

import (
	"context"
	"reflect"
	"testing"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/transport"
)

// sentBody sends req through a Messages adapter with the given prompt_cache
// ("" is absent) to a server the test controls, and returns the body as the
// server received it.
func sentBody(t *testing.T, promptCache string, req transport.CompleteRequest) map[string]any {
	t.Helper()
	srv, got := messagesServer(t)
	p := messagesProfile(srv.URL, true)
	p.PromptCache = promptCache
	a := NewMessagesAdapter(p, &mockResolver{secret: "sk-123"})
	res, err := a.Complete(context.Background(), req)
	// The fake server answers `{}`, a body with no content array.
	if err != nil {
		t.Fatalf("Complete error = %v (result %+v)", err, res)
	}
	if res.HTTPStatus != 200 || res.TransportStatus != transport.TransportStatusMalformedBody {
		t.Errorf("result = %+v, want HTTPStatus 200 and a malformed body", res)
	}
	if len(*got) != 1 {
		t.Fatalf("requests = %d", len(*got))
	}
	r := (*got)[0]
	if r.path != "/messages" {
		t.Errorf("path = %q", r.path)
	}
	for k, want := range map[string]string{"X-Api-Key": "sk-123", "Anthropic-Version": "2023-06-01", "Content-Type": "application/json"} {
		if r.header.Get(k) != want {
			t.Errorf("%s = %q, want %q", k, r.header.Get(k), want)
		}
	}
	return decodeBody(t, r.body)
}

func sampleTools() []transport.Tool {
	mk := func(name string) transport.Tool {
		return transport.Tool{Type: "function", Function: transport.ToolFunction{
			Name: name, Description: name, Parameters: map[string]any{"type": "object"}}}
	}
	return []transport.Tool{mk("one"), mk("two")}
}

func system(s string) transport.Message { return transport.Message{Role: "system", Content: s} }

func asList(t *testing.T, v any) []any {
	t.Helper()
	l, ok := v.([]any)
	if !ok {
		t.Fatalf("not a list: %#v", v)
	}
	return l
}

// markedPaths returns where cache_control appears in the body, as
// "system/<i>", "tools/<i>" or "messages/<i>/<j>", with its value.
func markedPaths(t *testing.T, body map[string]any) map[string]any {
	t.Helper()
	out := map[string]any{}
	if _, ok := body["cache_control"]; ok {
		t.Errorf("top-level cache_control is sent")
	}
	for i, b := range asListOrNil(body["system"]) {
		if cc, ok := b.(map[string]any)["cache_control"]; ok {
			out["system/"+itoa(i)] = cc
		}
	}
	for i, b := range asListOrNil(body["tools"]) {
		if cc, ok := b.(map[string]any)["cache_control"]; ok {
			out["tools/"+itoa(i)] = cc
		}
	}
	for i, m := range asListOrNil(body["messages"]) {
		for j, b := range asListOrNil(m.(map[string]any)["content"]) {
			if cc, ok := b.(map[string]any)["cache_control"]; ok {
				out["messages/"+itoa(i)+"/"+itoa(j)] = cc
			}
		}
	}
	if len(out) > 2 {
		t.Errorf("more than two markers: %v", out)
	}
	return out
}

func asListOrNil(v any) []any {
	l, _ := v.([]any)
	return l
}

func itoa(i int) string { return string(rune('0' + i)) }

var (
	ephemeral5m = map[string]any{"type": "ephemeral"}
	ephemeral1h = map[string]any{"type": "ephemeral", "ttl": "1h"}
)

func TestMessagesMarkersOffSendsNone(t *testing.T) {
	req := msgReq(system("sys"), user("hi"))
	req.Tools = sampleTools()
	if got := markedPaths(t, sentBody(t, config.PromptCacheOff, req)); len(got) != 0 {
		t.Errorf("markers under off: %v", got)
	}
}

func TestMessagesStaticMarkerOnLastSystemBlock(t *testing.T) {
	req := msgReq(system("a"), system("b"), user("hi"))
	for pc, want := range map[string]any{"": ephemeral5m, config.PromptCache5m: ephemeral5m, config.PromptCache1h: ephemeral1h} {
		got := markedPaths(t, sentBody(t, pc, req))
		if !reflect.DeepEqual(got, map[string]any{"system/1": want}) {
			t.Errorf("prompt_cache %q: markers = %v", pc, got)
		}
	}
}

func TestMessagesStaticMarkerOnLastToolWithoutSystem(t *testing.T) {
	req := msgReq(user("hi"))
	req.Tools = sampleTools()
	got := markedPaths(t, sentBody(t, config.PromptCache1h, req))
	want := map[string]any{"tools/1": ephemeral1h, "messages/0/0": ephemeral1h}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("markers = %v, want %v", got, want)
	}
}

func TestMessagesNoStaticMarkerWithoutSystemAndTools(t *testing.T) {
	if got := markedPaths(t, sentBody(t, config.PromptCache5m, msgReq(user("hi")))); len(got) != 0 {
		t.Errorf("markers = %v", got)
	}
}

func TestMessagesTailMarkerOnTextBlockWithTools(t *testing.T) {
	req := msgReq(system("sys"), user("a"), user("b"))
	req.Tools = sampleTools()
	got := markedPaths(t, sentBody(t, config.PromptCache5m, req))
	want := map[string]any{"system/0": ephemeral5m, "messages/0/1": ephemeral5m}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("markers = %v, want %v", got, want)
	}
}

func TestMessagesTailMarkerOnToolResultBlock(t *testing.T) {
	req := msgReq(system("sys"), user("q"),
		transport.Message{Role: "assistant", ToolCalls: []transport.ToolCall{call("c1", "one", `{}`), call("c2", "two", `{}`)}},
		toolMsg("c1", "r1"), toolMsg("c2", "r2"))
	req.Tools = sampleTools()
	got := markedPaths(t, sentBody(t, config.PromptCache5m, req))
	want := map[string]any{"system/0": ephemeral5m, "messages/2/1": ephemeral5m}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("markers = %v, want %v", got, want)
	}
}

func TestMessagesNoTailMarkerWithoutTools(t *testing.T) {
	req := msgReq(system("sys"), user("a"))
	got := markedPaths(t, sentBody(t, config.PromptCache5m, req))
	if !reflect.DeepEqual(got, map[string]any{"system/0": ephemeral5m}) {
		t.Errorf("markers = %v", got)
	}
}

// The other blocks' bytes are the same with and without markers.
func TestMessagesMarkersChangeOnlyMarkedBlocks(t *testing.T) {
	req := msgReq(system("sys"), user("a"))
	req.Tools = sampleTools()
	off, err := buildMessagesRequestBody(req, config.PromptCacheOff)
	if err != nil {
		t.Fatal(err)
	}
	on, err := buildMessagesRequestBody(req, config.PromptCache5m)
	if err != nil {
		t.Fatal(err)
	}
	stripped := string(on)
	for _, m := range []string{cacheControlMember(config.PromptCache5m)} {
		for {
			i := indexOf(stripped, m)
			if i < 0 {
				break
			}
			stripped = stripped[:i] + stripped[i+len(m):]
		}
	}
	if stripped != string(off) {
		t.Errorf("body without markers differs:\n%s\n%s", stripped, off)
	}
}

func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}

// strippedMessages returns the body's native messages with cache_control
// removed from every block.
func strippedMessages(t *testing.T, body map[string]any) []any {
	t.Helper()
	msgs := asList(t, body["messages"])
	for _, m := range msgs {
		for _, b := range asList(t, m.(map[string]any)["content"]) {
			delete(b.(map[string]any), "cache_control")
		}
	}
	return msgs
}

// continuation appends what toolStepMessagesFrom (internal/engine/tools.go)
// appends: the assistant message and one tool message per result; with
// allowance true it also adds the one user message of v18 section 5 carrying
// the allowance line (the engine's allowanceLineFor text, which the step's
// stepTail appends to the continuation). It is written here
// with messages of exactly that shape because the function is unexported in
// package engine.
func continuation(msgs []transport.Message, step int, allowance bool) []transport.Message {
	id := "call-" + itoa(step)
	out := append([]transport.Message{}, msgs...)
	out = append(out, transport.Message{Role: "assistant", Content: "looking", ToolCalls: []transport.ToolCall{call(id+"a", "one", `{"k": 1}`), call(id+"b", "two", `{}`)}})
	out = append(out, toolMsg(id+"a", "result a"), toolMsg(id+"b", "result b"))
	if allowance {
		out = append(out, user("allowance: about 4096 bytes of further tool results in total"))
	}
	return out
}

func TestMessagesAppendingProperty(t *testing.T) {
	for _, pc := range []string{config.PromptCacheOff, config.PromptCache5m, config.PromptCache1h} {
		for _, allowance := range []bool{false, true} {
			base := []transport.Message{system("sys"), system("sys2"), user("question")}
			steps := [][]transport.Message{base}
			steps = append(steps, continuation(base, 1, false))
			steps = append(steps, continuation(steps[1], 2, allowance))

			var prev map[string]any
			var prevMsgs []any
			for n, msgs := range steps {
				req := msgReq(msgs...)
				req.Tools = sampleTools()
				body := sentBody(t, pc, req)
				native := strippedMessages(t, body)
				if prev != nil {
					if !reflect.DeepEqual(body["tools"], prev["tools"]) || !reflect.DeepEqual(body["system"], prev["system"]) {
						t.Errorf("step %d: tools or system differ", n)
					}
					if len(native) <= len(prevMsgs) {
						t.Fatalf("step %d: %d native messages after %d", n, len(native), len(prevMsgs))
					}
					if !reflect.DeepEqual(native[:len(prevMsgs)], prevMsgs) {
						t.Errorf("pc=%s allowance=%v step %d: earlier native messages changed:\n%v\n%v", pc, allowance, n, native[:len(prevMsgs)], prevMsgs)
					}
					if native[len(prevMsgs)].(map[string]any)["role"] != "assistant" {
						t.Errorf("step %d: first new native message is not assistant", n)
					}
				}
				prev, prevMsgs = body, native
			}
		}
	}
}

// tools and system equal the previous request's, markers included, because
// the static marker's place depends only on system and tools.
func TestMessagesAppendingPropertyToolsAndSystemEqual(t *testing.T) {
	for _, withSystem := range []bool{true, false} {
		base := []transport.Message{user("question")}
		if withSystem {
			base = append([]transport.Message{system("sys")}, base...)
		}
		r1 := msgReq(base...)
		r1.Tools = sampleTools()
		r2 := msgReq(continuation(base, 1, true)...)
		r2.Tools = sampleTools()
		b1 := sentBody(t, config.PromptCache5m, r1)
		b2 := sentBody(t, config.PromptCache5m, r2)
		if !reflect.DeepEqual(b1["system"], b2["system"]) || !reflect.DeepEqual(b1["tools"], b2["tools"]) {
			t.Errorf("withSystem=%v: tools or system differ", withSystem)
		}
	}
}

// No request has more than two markers, whatever the setting and the shape of
// the request (v25 delta, section 9, "Markers").
func TestMessagesNoRequestHasMoreThanTwoMarkers(t *testing.T) {
	withTools := func(msgs ...transport.Message) transport.CompleteRequest {
		req := msgReq(msgs...)
		req.Tools = sampleTools()
		return req
	}
	loop := continuation([]transport.Message{system("s1"), system("s2"), user("q")}, 1, true)
	loop = continuation(loop, 2, false)
	shapes := map[string]transport.CompleteRequest{
		"bare":                  msgReq(user("a")),
		"system":                msgReq(system("s"), user("a")),
		"two systems and tools": withTools(system("s1"), system("s2"), user("a")),
		"tools no system":       withTools(user("a")),
		"tool loop":             withTools(loop...),
		"tool loop no tools":    msgReq(loop...),
	}
	for _, cache := range []string{config.PromptCacheOff, config.PromptCache5m, config.PromptCache1h} {
		for name, req := range shapes {
			n := len(markedPaths(t, sentBody(t, cache, req)))
			if n > 2 {
				t.Errorf("%s under %s: %d markers", name, cache, n)
			}
			if cache == config.PromptCacheOff && n != 0 {
				t.Errorf("%s under off: %d markers", name, n)
			}
		}
	}
}
