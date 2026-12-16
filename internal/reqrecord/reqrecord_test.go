package reqrecord

import (
	"math"
	"reflect"
	"testing"

	"github.com/boldfield/syndic/internal/budget"
	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/transport"
)

var dialects = []string{config.DialectChatCompletionsV1, config.DialectResponsesV1, config.DialectAnthropicMessagesV1}

func call(id, name, args string) transport.ToolCall {
	return transport.ToolCall{ID: id, Type: "function", Function: transport.ToolCallFunction{Name: name, Arguments: args}}
}

func definition(name string) transport.Tool {
	return transport.Tool{Type: "function", Function: transport.ToolFunction{
		Name: name, Description: "does " + name,
		Parameters: map[string]interface{}{"type": "object"},
	}}
}

// request is a request built with Text for every message.
func request() ([]transport.Message, []transport.Tool, *Ledger) {
	var sys, user, asst, res1, res2 Text
	sys.System("You are an engine.")
	user.System("Prompt:\n")
	user.Add(ClassCurrentInput, SourceInput, "turn-1", "héllo wörld, 你好")
	user.System("\nFiles:\n")
	user.Add(ClassAttachments, SourceAttachment, "obs-1", "file body")
	user.Add(ClassHistory, SourceHistoryTurn, "turn-0", "earlier")
	asst.Add(ClassToolCalls, SourceAssistantText, "attempt-1", "thinking")
	res1.Add(ClassToolResults, SourceToolResult, "res-1", "result one")
	res2.Add(ClassToolResults, SourceToolResult, "res-2", "result two")
	msgs := []transport.Message{
		{Role: "system", Content: sys.String()},
		{Role: "user", Content: user.String()},
		{Role: "assistant", Content: asst.String(), ToolCalls: []transport.ToolCall{
			call("c1", "read", `{"path":"a\"b"}`), call("c2", "write", `{"x":"line\nbreak"}`),
		}},
		{Role: "tool", Content: res1.String(), ToolCallID: "c1"},
		{Role: "tool", Content: res2.String(), ToolCallID: "c2"},
	}
	tools := []transport.Tool{definition("read"), definition("write"), definition("list")}
	ledger := &Ledger{Content: map[int][]Span{
		0: sys.Spans(), 1: user.Spans(), 2: asst.Spans(), 3: res1.Spans(), 4: res2.Spans(),
	}}
	return msgs, tools, ledger
}

func byClass(t Totals) map[string]int {
	m := map[string]int{}
	for _, c := range t.Classes {
		m[c.Class] = c.Bytes
	}
	return m
}

func TestFoldExactForEveryDialect(t *testing.T) {
	for _, d := range dialects {
		msgs, tools, ledger := request()
		got := Fold(d, msgs, tools, ledger)
		if got.PromptBytes != budget.PromptBytesFor(d, msgs, tools) {
			t.Fatalf("%s: PromptBytes %d", d, got.PromptBytes)
		}
		sum := 0
		for _, c := range got.Classes {
			sum += c.Bytes
		}
		if sum != got.PromptBytes || got.Attribution != "exact" || got.Difference != 0 {
			t.Fatalf("%s: sum %d prompt %d %s %d", d, sum, got.PromptBytes, got.Attribution, got.Difference)
		}
	}
}

func TestFoldBytesPerClass(t *testing.T) {
	var user, asst Text
	user.System("A:")
	user.Add(ClassCurrentInput, SourceInput, "t", "héllo 你好")
	asst.Add(ClassToolCalls, SourceAssistantText, "a", "hi")
	msgs := []transport.Message{
		{Role: "user", Content: user.String()},
		{Role: "assistant", Content: asst.String(), ToolCalls: []transport.ToolCall{
			call("c1", "f", `{"a":"q\"uote\n"}`), call("c2", "g", `{}`),
		}},
		{Role: "tool", Content: "", ToolCallID: "c1"},
	}
	ledger := &Ledger{Content: map[int][]Span{0: user.Spans(), 1: asst.Spans()}}
	const wantInput = 13 // h, é (2), llo, space, 你好 (6)

	chat1 := `{"function":{"arguments":"{\"a\":\"q\\\"uote\\n\"}","name":"f"},"id":"c1","type":"function"}`
	chat2 := `{"function":{"arguments":"{}","name":"g"},"id":"c2","type":"function"}`
	resp1 := `{"arguments":"{\"a\":\"q\\\"uote\\n\"}","call_id":"c1","name":"f","type":"function_call"}`
	resp2 := `{"arguments":"{}","call_id":"c2","name":"g","type":"function_call"}`
	// The tool_use block carries the stored arguments as bytes, with no
	// array framing between blocks (v25 delta, section 8).
	msg1 := `{"type":"tool_use","id":"c1","name":"f","input":{"a":"q\"uote\n"}}`
	msg2 := `{"type":"tool_use","id":"c2","name":"g","input":{}}`
	wantCalls := map[string]int{
		config.DialectChatCompletionsV1:   len("[" + chat1 + "," + chat2 + "]"),
		config.DialectResponsesV1:         len(resp1) + len(resp2),
		config.DialectAnthropicMessagesV1: len(msg1) + len(msg2),
	}
	for _, d := range dialects {
		got := byClass(Fold(d, msgs, nil, ledger))
		want := map[string]int{
			ClassSystemText:   2,
			ClassCurrentInput: wantInput,
			ClassToolCalls:    len("hi") + wantCalls[d] + len("c1"),
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("%s: got %v want %v", d, got, want)
		}
	}
}

func TestFoldSpanOffByOne(t *testing.T) {
	for _, d := range dialects {
		msgs, tools, ledger := request()
		base := byClass(Fold(d, msgs, tools, ledger))

		short := cloneLedger(ledger)
		short.Content[1][1].End-- // current_input one short
		got := Fold(d, msgs, tools, short)
		if got.Attribution != "inexact" || got.Difference != -1 {
			t.Fatalf("short: %s %d", got.Attribution, got.Difference)
		}
		m := byClass(got)
		for c, n := range base {
			want := n
			if c == ClassCurrentInput {
				want--
			}
			if m[c] != want {
				t.Fatalf("short %s: %d want %d", c, m[c], want)
			}
		}

		long := cloneLedger(ledger)
		long.Content[1][0].End++ // system_text one long, into the input
		got = Fold(d, msgs, tools, long)
		if got.Attribution != "inexact" || got.Difference != 1 {
			t.Fatalf("long: %s %d", got.Attribution, got.Difference)
		}

		both := cloneLedger(ledger)
		both.Content[1][1].End--
		both.Content[1][0].End++
		got = Fold(d, msgs, tools, both)
		if got.Attribution != "exact" {
			t.Fatalf("cancel: %s", got.Attribution)
		}
		m = byClass(got)
		if m[ClassCurrentInput] != base[ClassCurrentInput]-1 || m[ClassSystemText] != base[ClassSystemText]+1 {
			t.Fatalf("cancel not caught per class: %v vs %v", m, base)
		}
	}
}

func cloneLedger(l *Ledger) *Ledger {
	c := &Ledger{Content: map[int][]Span{}, CallRows: l.CallRows}
	for i, s := range l.Content {
		c.Content[i] = append([]Span(nil), s...)
	}
	return c
}

func TestFoldBadLedgers(t *testing.T) {
	msgs, tools, _ := request()
	n := len(msgs[1].Content)
	ledgers := map[string]*Ledger{
		"nil":          nil,
		"empty":        {},
		"no message":   {Content: map[int][]Span{99: {{Class: ClassHistory, Start: 0, End: 5}}, -1: {{Class: ClassHistory, Start: 0, End: 5}}}},
		"outside":      {Content: map[int][]Span{1: {{Class: ClassHistory, Start: n + 5, End: n + 9}}}},
		"past end":     {Content: map[int][]Span{1: {{Class: ClassHistory, Start: 0, End: n + 100}}}},
		"negative":     {Content: map[int][]Span{1: {{Class: ClassHistory, Start: -50, End: 3}}}},
		"inverted":     {Content: map[int][]Span{1: {{Class: ClassHistory, Start: 9, End: 2}}}},
		"huge":         {Content: map[int][]Span{1: {{Class: ClassHistory, Start: math.MinInt, End: math.MaxInt}}}},
		"overlap":      {Content: map[int][]Span{1: {{Class: ClassHistory, Start: 0, End: 5}, {Class: ClassBlocks, Start: 2, End: 6}}}},
		"unknown":      {Content: map[int][]Span{1: {{Class: "nonsense", Start: 0, End: 5}}}},
		"nil callrows": {CallRows: nil},
	}
	for name, l := range ledgers {
		for _, d := range dialects {
			got := Fold(d, msgs, tools, l)
			valid := map[string]bool{}
			for _, c := range Classes {
				valid[c] = true
			}
			for _, c := range got.Classes {
				if c.Bytes <= 0 || !valid[c.Class] {
					t.Fatalf("%s: bad class %+v", name, c)
				}
			}
		}
	}
	d := config.DialectChatCompletionsV1
	if got := Fold(d, msgs, tools, ledgers["past end"]); byClass(got)[ClassHistory] != n {
		t.Fatalf("past end should clamp to %d, got %v", n, byClass(got))
	}
	if got := Fold(d, msgs, tools, ledgers["negative"]); byClass(got)[ClassHistory] != 3 {
		t.Fatalf("negative start should clamp: %v", byClass(got))
	}
	if got := Fold(d, msgs, tools, ledgers["inverted"]); byClass(got)[ClassHistory] != 0 {
		t.Fatalf("inverted should count none: %v", byClass(got))
	}
	if got := Fold(d, msgs, tools, ledgers["unknown"]); got.Difference >= 0 && byClass(got)["nonsense"] != 0 {
		t.Fatalf("unknown class kept")
	}
	over := Fold(d, msgs, tools, ledgers["overlap"])
	if byClass(over)[ClassHistory] != 5 || byClass(over)[ClassBlocks] != 4 {
		t.Fatalf("overlap: %v", byClass(over))
	}
}

func TestFoldNilLedger(t *testing.T) {
	for _, d := range dialects {
		msgs, tools, ledger := request()
		got := Fold(d, msgs, tools, nil)
		m := byClass(got)
		if m[ClassToolCalls] == 0 || m[ClassToolDefinitions] == 0 {
			t.Fatalf("%s: %v", d, m)
		}
		content := 0
		for _, msg := range msgs {
			content += len(msg.Content)
		}
		if got.Attribution != "inexact" || got.Difference != -content {
			t.Fatalf("%s: %s %d, content %d", d, got.Attribution, got.Difference, content)
		}
		full := byClass(Fold(d, msgs, tools, ledger))
		if m[ClassToolDefinitions] != full[ClassToolDefinitions] {
			t.Fatalf("definitions differ")
		}
	}
}

func TestFoldUnencodable(t *testing.T) {
	msgs := []transport.Message{{Role: "assistant", Content: "x", ToolCalls: []transport.ToolCall{call("c", "f", "{}")}}}
	tools := []transport.Tool{{Type: "function", Function: transport.ToolFunction{
		Name: "f", Parameters: map[string]interface{}{"bad": make(chan int)},
	}}}
	var text Text
	text.System("x")
	ledger := &Ledger{Content: map[int][]Span{0: text.Spans()}}
	got := Fold(config.DialectChatCompletionsV1, msgs, tools, ledger)
	if got.PromptBytes != math.MaxInt || got.Attribution != "inexact" {
		t.Fatalf("%+v", got)
	}
	if byClass(got)[ClassToolDefinitions] != 0 || byClass(got)[ClassToolCalls] == 0 {
		t.Fatalf("%v", byClass(got))
	}
	if got.Difference >= 0 {
		t.Fatalf("difference %d", got.Difference)
	}
}

func TestFoldAbsentClasses(t *testing.T) {
	var text Text
	text.System("only")
	msgs := []transport.Message{{Role: "user", Content: text.String()}}
	got := Fold(config.DialectChatCompletionsV1, msgs, nil, &Ledger{Content: map[int][]Span{0: text.Spans()}})
	want := []ClassTotal{{ClassSystemText, 4, 1}}
	if !reflect.DeepEqual(got.Classes, want) || got.Attribution != "exact" {
		t.Fatalf("%+v", got)
	}
}

func TestClassOrder(t *testing.T) {
	want := []string{"system_text", "tool_definitions", "history", "current_input", "attachments",
		"tool_calls", "tool_results", "candidate", "candidate_diffs", "reviewer_feedback",
		"blocks", "repair_material", "deliberate_material", "instructions"}
	if !reflect.DeepEqual(Classes, want) {
		t.Fatalf("%v", Classes)
	}
	var text Text
	text.Add(ClassBlocks, SourceBlock, "b", "bb")
	text.Add(ClassHistory, SourceHistoryTurn, "h", "h")
	text.Add(ClassSystemText, SourceGenerated, "", "s")
	msgs := []transport.Message{{Role: "user", Content: text.String()}}
	got := Fold(config.DialectChatCompletionsV1, msgs, nil, &Ledger{Content: map[int][]Span{0: text.Spans()}})
	order := []string{}
	for _, c := range got.Classes {
		order = append(order, c.Class)
	}
	if !reflect.DeepEqual(order, []string{ClassSystemText, ClassHistory, ClassBlocks}) {
		t.Fatalf("%v", order)
	}
}

func TestText(t *testing.T) {
	var text Text
	text.Add(ClassHistory, SourceHistoryTurn, "h", "")
	text.Add(ClassHistory, SourceHistoryTurn, "h", "é")
	text.AddUnit(ClassCandidateDiffs, SourceEffect, 2, "ab")
	text.System("z")
	if text.String() != "éabz" {
		t.Fatalf("%q", text.String())
	}
	want := []Span{
		{Class: ClassHistory, SourceKind: SourceHistoryTurn, SourceID: "h", Start: 0, End: 2},
		{Class: ClassCandidateDiffs, SourceKind: SourceEffect, Appearance: 2, Start: 2, End: 4},
		{Class: ClassSystemText, SourceKind: SourceGenerated, Start: 4, End: 5},
	}
	if !reflect.DeepEqual(text.Spans(), want) {
		t.Fatalf("%+v", text.Spans())
	}
}
