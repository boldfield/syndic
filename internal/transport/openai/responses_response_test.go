package openai

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/transport"
)

func responsesBody(t *testing.T, fields map[string]any) []byte {
	t.Helper()
	b, err := json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func msgItem(parts ...any) map[string]any {
	return map[string]any{"type": "message", "status": "completed", "content": parts}
}

func textPart(s string) map[string]any { return map[string]any{"type": "output_text", "text": s} }

func callItem() map[string]any {
	return map[string]any{"type": "function_call", "status": "completed", "call_id": "c1", "name": "read", "arguments": "{}"}
}

func TestParseResponsesBodyRules(t *testing.T) {
	refusalMsg := msgItem(map[string]any{"type": "refusal", "refusal": "no"})
	cases := []struct {
		name   string
		fields map[string]any
		status transport.CompletionStatus
		finish string
		text   string
		calls  int
	}{
		{"rule1", map[string]any{"status": "incomplete", "incomplete_details": map[string]any{"reason": "max_output_tokens"}, "output": []any{msgItem(textPart("part")), callItem()}}, transport.StatusTruncated, "incomplete:max_output_tokens", "part", 0},
		{"rule1 malformed message beside well-formed", map[string]any{"status": "incomplete", "incomplete_details": map[string]any{"reason": "max_output_tokens"}, "output": []any{map[string]any{"type": "message", "status": "in_progress", "content": []any{textPart("bad")}}, msgItem(textPart("good"))}}, transport.StatusTruncated, "incomplete:max_output_tokens", "good", 0},
		{"rule2", map[string]any{"status": "incomplete", "incomplete_details": map[string]any{"reason": "content_filter"}, "output": []any{callItem()}}, transport.StatusRefused, "incomplete:content_filter", "", 0},
		{"rule3 failed", map[string]any{"status": "failed", "output": []any{}}, transport.StatusError, `other:["failed",null]`, "", 0},
		{"rule3 other reason", map[string]any{"status": "incomplete", "incomplete_details": map[string]any{"reason": "max_messages"}, "output": []any{callItem()}}, transport.StatusError, `other:["incomplete","max_messages"]`, "", 0},
		{"rule3 incomplete no reason", map[string]any{"status": "incomplete", "output": []any{}}, transport.StatusError, `other:["incomplete",null]`, "", 0},
		{"rule3 non-string reason", map[string]any{"status": "incomplete", "incomplete_details": map[string]any{"reason": 5}, "output": []any{}}, transport.StatusError, `other:["incomplete",null]`, "", 0},
		{"rule3 unknown status", map[string]any{"status": "weird", "output": []any{}}, transport.StatusError, `other:["weird",null]`, "", 0},
		{"rule3 status literal", map[string]any{"status": "completed:function_call", "output": []any{callItem()}}, transport.StatusError, `other:["completed:function_call",null]`, "", 0},
		{"rule3 literal without reason", map[string]any{"status": "incomplete:max_output_tokens", "output": []any{}}, transport.StatusError, `other:["incomplete:max_output_tokens",null]`, "", 0},
		{"rule4 unknown item beside text", map[string]any{"status": "completed", "output": []any{msgItem(textPart("verdict")), map[string]any{"type": "web_search_call"}}}, transport.StatusError, "completed:unrecognized", "", 0},
		{"rule4 non-object item", map[string]any{"status": "completed", "output": []any{"x"}}, transport.StatusError, "completed:unrecognized", "", 0},
		{"rule4 item without type", map[string]any{"status": "completed", "output": []any{map[string]any{"a": 1}}}, transport.StatusError, "completed:unrecognized", "", 0},
		{"rule4 unknown part", map[string]any{"status": "completed", "output": []any{msgItem(map[string]any{"type": "image"})}}, transport.StatusError, "completed:unrecognized", "", 0},
		{"rule4 part not object", map[string]any{"status": "completed", "output": []any{msgItem("x")}}, transport.StatusError, "completed:unrecognized", "", 0},
		{"rule4 call missing call_id", map[string]any{"status": "completed", "output": []any{map[string]any{"type": "function_call", "name": "n", "arguments": "{}"}}}, transport.StatusError, "completed:unrecognized", "", 0},
		{"rule4 call numeric arguments", map[string]any{"status": "completed", "output": []any{map[string]any{"type": "function_call", "call_id": "c", "name": "n", "arguments": 1}}}, transport.StatusError, "completed:unrecognized", "", 0},
		{"rule4 call empty name", map[string]any{"status": "completed", "output": []any{map[string]any{"type": "function_call", "call_id": "c", "name": "", "arguments": "{}"}}}, transport.StatusError, "completed:unrecognized", "", 0},
		{"rule4 call in_progress", map[string]any{"status": "completed", "output": []any{map[string]any{"type": "function_call", "status": "in_progress", "call_id": "c", "name": "n", "arguments": "{}"}}}, transport.StatusError, "completed:unrecognized", "", 0},
		{"rule4 message in_progress", map[string]any{"status": "completed", "output": []any{map[string]any{"type": "message", "status": "in_progress", "content": []any{}}}}, transport.StatusError, "completed:unrecognized", "", 0},
		{"rule4 message no content", map[string]any{"status": "completed", "output": []any{map[string]any{"type": "message"}}}, transport.StatusError, "completed:unrecognized", "", 0},
		{"rule4 text missing", map[string]any{"status": "completed", "output": []any{msgItem(textPart("ok"), map[string]any{"type": "output_text"})}}, transport.StatusError, "completed:unrecognized", "", 0},
		{"rule4 text null", map[string]any{"status": "completed", "output": []any{msgItem(textPart("ok"), map[string]any{"type": "output_text", "text": nil})}}, transport.StatusError, "completed:unrecognized", "", 0},
		{"rule4 text numeric", map[string]any{"status": "completed", "output": []any{msgItem(textPart("ok"), map[string]any{"type": "output_text", "text": 3})}}, transport.StatusError, "completed:unrecognized", "", 0},
		{"rule4 malformed part beside call", map[string]any{"status": "completed", "output": []any{msgItem(map[string]any{"type": "output_text"}), callItem()}}, transport.StatusError, "completed:unrecognized", "", 0},
		{"rule4 refusal part without string beside refusal", map[string]any{"status": "completed", "output": []any{msgItem(map[string]any{"type": "refusal", "refusal": "no"}, map[string]any{"type": "refusal"})}}, transport.StatusError, "completed:unrecognized", "", 0},
		{"rule4 beats refusal", map[string]any{"status": "completed", "output": []any{refusalMsg, map[string]any{"type": "other"}}}, transport.StatusError, "completed:unrecognized", "", 0},
		{"rule5 refusal beside call", map[string]any{"status": "completed", "output": []any{refusalMsg, callItem()}}, transport.StatusRefused, "completed:refusal", "", 0},
		{"rule6 call", map[string]any{"status": "completed", "output": []any{msgItem(textPart("hi")), callItem()}}, transport.StatusToolCalls, "completed:function_call", "hi", 1},
		{"rule7 complete", map[string]any{"status": "completed", "output": []any{msgItem(textPart("a"))}}, transport.StatusComplete, "completed", "a", 0},
		{"rule7 empty text part", map[string]any{"status": "completed", "output": []any{msgItem(textPart(""))}}, transport.StatusComplete, "completed", "", 0},
		{"rule7 text across messages", map[string]any{"status": "completed", "output": []any{msgItem(textPart("a"), textPart("b")), msgItem(textPart("c"))}}, transport.StatusComplete, "completed", "abc", 0},
		{"rule7 only reasoning", map[string]any{"status": "completed", "output": []any{map[string]any{"type": "reasoning", "status": "in_progress", "weird": []any{1}}}}, transport.StatusComplete, "completed", "", 0},
		{"reasoning beside message", map[string]any{"status": "completed", "output": []any{map[string]any{"type": "reasoning", "encrypted_content": "zz"}, msgItem(textPart("x"))}}, transport.StatusComplete, "completed", "x", 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, usable := parseResponsesBody(responsesBody(t, c.fields))
			if !usable {
				t.Fatal("body unexpectedly unusable")
			}
			if got.Status != c.status || got.NativeFinish != c.finish || got.Text != c.text || len(got.ToolCalls) != c.calls {
				t.Fatalf("got status=%q finish=%q text=%q calls=%d; want %q %q %q %d", got.Status, got.NativeFinish, got.Text, len(got.ToolCalls), c.status, c.finish, c.text, c.calls)
			}
		})
	}
}

func TestParseResponsesBodyUnusable(t *testing.T) {
	for name, raw := range map[string]string{
		"not json":       "nope",
		"truncated":      `{"status":"completed","output":[`,
		"not object":     `[]`,
		"null":           `null`,
		"no status":      `{"output":[]}`,
		"numeric status": `{"status":1,"output":[]}`,
		"no output":      `{"status":"completed"}`,
		"output object":  `{"status":"completed","output":{}}`,
		"output null":    `{"status":"completed","output":null}`,
	} {
		if _, usable := parseResponsesBody([]byte(raw)); usable {
			t.Errorf("%s: want unusable", name)
		}
	}
}

func TestParseResponsesBodyCallContract(t *testing.T) {
	got, _ := parseResponsesBody(responsesBody(t, map[string]any{"status": "completed", "output": []any{
		map[string]any{"type": "function_call", "call_id": "call_9", "name": "read_file", "arguments": `{"p": 1}`},
		callItem(),
	}}))
	want := []transport.ToolCall{
		{ID: "call_9", Type: "function", Function: transport.ToolCallFunction{Name: "read_file", Arguments: `{"p": 1}`}},
		{ID: "c1", Type: "function", Function: transport.ToolCallFunction{Name: "read", Arguments: "{}"}},
	}
	if !reflect.DeepEqual(got.ToolCalls, want) {
		t.Fatalf("calls = %+v", got.ToolCalls)
	}
}

func TestParseResponsesBodyNativeFinishStrings(t *testing.T) {
	finish := func(status string) string {
		got, _ := parseResponsesBody(responsesBody(t, map[string]any{"status": status, "output": []any{}}))
		if got.Status != transport.StatusError {
			t.Fatalf("status %q mapped to %q", status, got.Status)
		}
		return got.NativeFinish
	}

	long := strings.Repeat("a", 200)
	if got, want := finish(long), `other:["`+long[:64]+`",null]`; got != want {
		t.Errorf("200 bytes: got %q", got)
	}

	// "é" is two bytes; 63 ASCII bytes then é crosses byte 64.
	multi := strings.Repeat("a", 63) + "é" + "tail"
	if got, want := finish(multi), `other:["`+strings.Repeat("a", 63)+`",null]`; got != want {
		t.Errorf("multibyte: got %q", got)
	}

	tricky := `a"b\c`
	got := finish(tricky)
	var pair []any
	if err := json.Unmarshal([]byte(strings.TrimPrefix(got, "other:")), &pair); err != nil || len(pair) != 2 || pair[0] != tricky || pair[1] != nil {
		t.Errorf("escaping: %q -> %v %v", got, pair, err)
	}

	shared := strings.Repeat("x", 64)
	if a, b := finish(shared+"one"), finish(shared+"two"); a != b {
		t.Errorf("shared prefix: %q != %q", a, b)
	}
}

func TestParseResponsesBodyReasonCut(t *testing.T) {
	long := strings.Repeat("r", 100)
	got, _ := parseResponsesBody(responsesBody(t, map[string]any{"status": "incomplete", "incomplete_details": map[string]any{"reason": long}, "output": []any{}}))
	if want := `other:["incomplete","` + long[:64] + `"]`; got.NativeFinish != want {
		t.Errorf("got %q", got.NativeFinish)
	}
}

func TestParseResponsesBodyModelAndUsage(t *testing.T) {
	got, _ := parseResponsesBody(responsesBody(t, map[string]any{
		"status": "completed", "output": []any{}, "model": "gpt-x",
		"usage": map[string]any{"input_tokens": 11, "output_tokens": 7},
	}))
	if got.Model != "gpt-x" || got.Usage == nil || got.Usage.Prompt != 11 || got.Usage.Completion != 7 {
		t.Fatalf("got %+v usage=%+v", got, got.Usage)
	}
	got, _ = parseResponsesBody(responsesBody(t, map[string]any{"status": "completed", "output": []any{}}))
	if got.Usage != nil || got.Model != "" {
		t.Fatalf("absent usage/model: %+v", got)
	}
}
