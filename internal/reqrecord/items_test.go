package reqrecord

import (
	"crypto/sha256"
	"encoding/hex"
	"reflect"
	"testing"

	"github.com/boldfield/syndic/internal/budget"
	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/transport"
)

func sha(parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		h.Write([]byte(p))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// itemsRequest is the request of the acceptance list: a system message, two
// earlier turns, an input, an assistant message with two calls that have
// rows, two results with row ids, and definitions.
func itemsRequest() ([]transport.Message, []transport.Tool, *Ledger) {
	var sys, user, asst, res1, res2 Text
	sys.System("You are an engine.")
	user.System("History:\n")
	user.Add(ClassHistory, SourceHistoryTurn, "turn-a", "first turn")
	user.Add(ClassHistory, SourceHistoryTurn, "turn-b", "second turn")
	user.System("\nPrompt:\n")
	user.Add(ClassCurrentInput, SourceInput, "turn-c", "now")
	asst.Add(ClassToolCalls, SourceAssistantText, "attempt-1", "thinking")
	res1.Add(ClassToolResults, SourceToolResult, "res-1", "result one")
	res2.Add(ClassToolResults, SourceToolResult, "res-2", "result two")
	msgs := []transport.Message{
		{Role: "system", Content: sys.String()},
		{Role: "user", Content: user.String()},
		{Role: "assistant", Content: asst.String(), ToolCalls: []transport.ToolCall{
			call("c1", "read", `{"p":1}`), call("c2", "write", `{"p":2}`),
		}},
		{Role: "tool", Content: res1.String(), ToolCallID: "c1"},
		{Role: "tool", Content: res2.String(), ToolCallID: "c2"},
	}
	tools := []transport.Tool{definition("read"), definition("write")}
	return msgs, tools, &Ledger{
		Content:  map[int][]Span{0: sys.Spans(), 1: user.Spans(), 2: asst.Spans(), 3: res1.Spans(), 4: res2.Spans()},
		CallRows: map[string]string{"c1": "row-1", "c2": "row-2"},
	}
}

func TestItemsChatCompletions(t *testing.T) {
	msgs, tools, ledger := itemsRequest()
	d := config.DialectChatCompletionsV1
	calls, _ := budget.EncodedCalls(d, msgs[2].ToolCalls)
	defs, _ := budget.EncodedTools(d, tools)
	got := Fold(d, msgs, tools, ledger)
	want := []Item{
		{ClassSystemText, SourceGenerated, "", len("You are an engine.") + len("History:\n") + len("\nPrompt:\n"), ""},
		{ClassHistory, SourceHistoryTurn, "turn-a", len("first turn"), sha("first turn")},
		{ClassHistory, SourceHistoryTurn, "turn-b", len("second turn"), sha("second turn")},
		{ClassCurrentInput, SourceInput, "turn-c", 3, sha("now")},
		{ClassToolCalls, SourceAssistantText, "attempt-1", len("thinking"), sha("thinking")},
		{ClassToolCalls, SourceToolCall, "row-1", len(calls.Each[0]) + 2, sha(string(calls.Each[0]), "c1")},
		{ClassToolCalls, SourceGenerated, "", 3, sha("[", ",", "]")},
		{ClassToolCalls, SourceToolCall, "row-2", len(calls.Each[1]) + 2, sha(string(calls.Each[1]), "c2")},
		{ClassToolResults, SourceToolResult, "res-1", len("result one"), sha("result one")},
		{ClassToolResults, SourceToolResult, "res-2", len("result two"), sha("result two")},
		{ClassToolDefinitions, SourceDefinitions, "", len(defs), sha(string(defs))},
	}
	want[0].RenderedSHA256 = sha("You are an engine.", "History:\n", "\nPrompt:\n")
	// An item's place is that of its first byte: the "[" opens the calls array
	// before the first call's object, so the generated item precedes row-1.
	want[5], want[6] = want[6], want[5]
	if !reflect.DeepEqual(got.Items, want) {
		t.Fatalf("got  %+v\nwant %+v", got.Items, want)
	}
	checkSums(t, got)
}

func checkSums(t *testing.T, got Totals) {
	t.Helper()
	bytes, count := map[string]int{}, map[string]int{}
	for _, it := range got.Items {
		bytes[it.Class] += it.Bytes
		count[it.Class]++
		if len(it.RenderedSHA256) != 64 || it.Bytes <= 0 {
			t.Fatalf("bad item %+v", it)
		}
	}
	for _, c := range got.Classes {
		if bytes[c.Class] != c.Bytes || count[c.Class] != c.Items {
			t.Fatalf("class %+v: items hold %d in %d", c, bytes[c.Class], count[c.Class])
		}
	}
	if len(bytes) != len(got.Classes) {
		t.Fatalf("classes %v vs %+v", bytes, got.Classes)
	}
}

func TestItemsResponses(t *testing.T) {
	msgs, tools, ledger := itemsRequest()
	d := config.DialectResponsesV1
	calls, _ := budget.EncodedCalls(d, msgs[2].ToolCalls)
	got := Fold(d, msgs, tools, ledger)
	var kinds []string
	for _, it := range got.Items {
		if it.Class == ClassToolCalls {
			kinds = append(kinds, it.SourceKind+"/"+it.SourceID)
			if it.SourceKind == SourceGenerated {
				t.Fatalf("generated tool_calls item in Responses")
			}
		}
	}
	if !reflect.DeepEqual(kinds, []string{"assistant_text/attempt-1", "tool_call/row-1", "tool_call/row-2"}) {
		t.Fatalf("%v", kinds)
	}
	for i, id := range []string{"row-1", "row-2"} {
		found := false
		for _, it := range got.Items {
			if it.SourceID == id {
				found = true
				if it.RenderedSHA256 != sha(string(calls.Each[i]), "c"+string(rune('1'+i))) {
					t.Fatalf("%s hash", id)
				}
			}
		}
		if !found {
			t.Fatalf("no item for %s", id)
		}
	}
	checkSums(t, got)
}

func TestItemsOrderDefinitionsLast(t *testing.T) {
	msgs, tools, ledger := itemsRequest()
	for _, d := range dialects {
		got := Fold(d, msgs, tools, ledger)
		if last := got.Items[len(got.Items)-1]; last.SourceKind != SourceDefinitions {
			t.Fatalf("%s: last %+v", d, last)
		}
	}
}

func TestItemsHashAcrossMessages(t *testing.T) {
	var a, b Text
	a.Add(ClassBlocks, SourceBlock, "b1", "one")
	a.System("-")
	b.System("+")
	b.Add(ClassBlocks, SourceBlock, "b1", "two")
	msgs := []transport.Message{{Role: "user", Content: a.String()}, {Role: "user", Content: b.String()}}
	got := Fold(config.DialectChatCompletionsV1, msgs, nil, &Ledger{Content: map[int][]Span{0: a.Spans(), 1: b.Spans()}})
	if got.Items[0].SourceID != "b1" || got.Items[0].RenderedSHA256 != sha("one", "two") || got.Items[0].Bytes != 6 {
		t.Fatalf("%+v", got.Items)
	}
	if got.Items[1].Class != ClassSystemText || got.Items[1].RenderedSHA256 != sha("-", "+") {
		t.Fatalf("%+v", got.Items)
	}
}

func TestItemsCallWithoutRow(t *testing.T) {
	msgs := []transport.Message{
		{Role: "assistant", ToolCalls: []transport.ToolCall{call("c9", "f", "{}")}},
		{Role: "tool", ToolCallID: "c9"},
	}
	for _, d := range dialects {
		got := Fold(d, msgs, nil, nil)
		n := 0
		for _, it := range got.Items {
			if it.SourceKind == SourceToolCall {
				n++
				if it.SourceID != "" {
					t.Fatalf("source id %+v", it)
				}
			}
		}
		if n != 2 {
			t.Fatalf("%s: %d call items: %+v", d, n, got.Items)
		}
		checkSums(t, got)
	}
}

func TestItemsAppearances(t *testing.T) {
	var a Text
	a.AddUnit(ClassCandidateDiffs, SourceEffect, 1, "ab")
	a.System("|")
	a.AddUnit(ClassCandidateDiffs, SourceEffect, 1, "cd")
	a.AddUnit(ClassCandidateDiffs, SourceEffect, 2, "ef")
	a.AddUnit(ClassCandidateDiffs, SourceEffect, 2, "gh")
	msgs := []transport.Message{{Role: "user", Content: a.String()}}
	count := func(spans []Span, class string) []Item {
		got := Fold(config.DialectChatCompletionsV1, msgs, nil, &Ledger{Content: map[int][]Span{0: spans}})
		checkSums(t, got)
		var out []Item
		for _, it := range got.Items {
			if it.Class == class {
				out = append(out, it)
			}
		}
		return out
	}
	two := count(a.Spans(), ClassCandidateDiffs)
	if len(two) != 2 || two[0].RenderedSHA256 != sha("ab", "cd") || two[1].RenderedSHA256 != sha("efgh") {
		t.Fatalf("%+v", two)
	}
	coarse := []Span{
		{Class: ClassCandidateDiffs, SourceKind: SourceEffect, Appearance: 1, Start: 0, End: 2},
		{Class: ClassSystemText, SourceKind: SourceGenerated, Start: 2, End: 3},
		{Class: ClassCandidateDiffs, SourceKind: SourceEffect, Appearance: 1, Start: 3, End: 5},
		{Class: ClassCandidateDiffs, SourceKind: SourceEffect, Appearance: 2, Start: 5, End: 9},
	}
	if !reflect.DeepEqual(count(coarse, ClassCandidateDiffs), two) {
		t.Fatalf("coarse differs")
	}

	var r Text
	r.AddUnit(ClassToolResults, SourceToolResult, 0, "x")
	r.AddUnit(ClassToolResults, SourceToolResult, 0, "y")
	msgs = []transport.Message{{Role: "user", Content: r.String()}}
	if got := count(r.Spans(), ClassToolResults); len(got) != 2 {
		t.Fatalf("%+v", got)
	}
}

func TestItemsEmptySourcesHaveNone(t *testing.T) {
	var a Text
	a.Add(ClassAttachments, SourceAttachment, "obs", "")
	a.System("fence")
	msgs := []transport.Message{{Role: "user", Content: a.String()}}
	ledger := &Ledger{Content: map[int][]Span{0: append(a.Spans(),
		Span{Class: ClassAttachments, SourceKind: SourceAttachment, SourceID: "empty", Start: 2, End: 2})}}
	got := Fold(config.DialectChatCompletionsV1, msgs, nil, ledger)
	if len(got.Items) != 1 || len(got.Classes) != 1 || got.Classes[0].Class != ClassSystemText {
		t.Fatalf("%+v", got)
	}
}

func TestItemsIndependentOfSplitting(t *testing.T) {
	for _, d := range dialects {
		msgs, tools, ledger := itemsRequest()
		coarse := Fold(d, msgs, tools, ledger)
		split := &Ledger{Content: map[int][]Span{}, CallRows: ledger.CallRows}
		for i, spans := range ledger.Content {
			for _, s := range spans {
				for k := s.Start; k < s.End; k++ {
					one := s
					one.Start, one.End = k, k+1
					split.Content[i] = append(split.Content[i], one)
				}
			}
		}
		if got := Fold(d, msgs, tools, split); !reflect.DeepEqual(got, coarse) {
			t.Fatalf("%s: split differs\n%+v\n%+v", d, got, coarse)
		}
	}
}

func TestItemsSumOnBadLedgers(t *testing.T) {
	msgs, tools, _ := itemsRequest()
	ledgers := []*Ledger{
		nil,
		{Content: map[int][]Span{1: {{Class: ClassHistory, SourceKind: SourceHistoryTurn, SourceID: "h", Start: 0, End: 9}, {Class: ClassBlocks, SourceKind: SourceBlock, Start: 2, End: 6}}}},
		{Content: map[int][]Span{1: {{Class: ClassHistory, Start: 9, End: 2}, {Class: "nonsense", Start: 0, End: 4}, {Class: ClassHistory, Start: -5, End: 1 << 40}}}},
	}
	for _, l := range ledgers {
		for _, d := range dialects {
			checkSums(t, Fold(d, msgs, tools, l))
		}
	}
}

// Within a tool message the call id precedes the content.
func TestItemsCallIDPrecedesToolContent(t *testing.T) {
	d := config.DialectChatCompletionsV1
	var res Text
	res.Add(ClassToolCalls, SourceToolCall, "row-1", "tail")
	msgs := []transport.Message{
		{Role: "assistant", ToolCalls: []transport.ToolCall{call("c1", "f", "{}")}},
		{Role: "tool", Content: res.String(), ToolCallID: "c1"},
	}
	ledger := &Ledger{Content: map[int][]Span{1: res.Spans()}, CallRows: map[string]string{"c1": "row-1"}}
	calls, _ := budget.EncodedCalls(d, msgs[0].ToolCalls)
	got := Fold(d, msgs, nil, ledger)
	for _, it := range got.Items {
		if it.SourceID == "row-1" && it.RenderedSHA256 != sha(string(calls.Each[0]), "c1", "tail") {
			t.Fatalf("hash %+v", it)
		}
	}

	// With no row, the call id's item precedes the message's content item.
	var res2 Text
	res2.Add(ClassToolResults, SourceToolResult, "res-1", "body")
	msgs[1].Content = res2.String()
	got = Fold(d, msgs, nil, &Ledger{Content: map[int][]Span{1: res2.Spans()}})
	var order []string
	for _, it := range got.Items {
		order = append(order, it.SourceKind)
	}
	want := []string{SourceGenerated, SourceToolCall, SourceToolCall, SourceToolResult}
	if !reflect.DeepEqual(order, want) {
		t.Fatalf("order %v, want %v", order, want)
	}
	checkSums(t, got)
}
