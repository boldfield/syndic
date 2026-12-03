package openai

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/evidence"
	"github.com/boldfield/syndic/internal/transport"
)

// toolStepBody builds a 2xx body of the Responses dialect for the tool step.
func toolStepBody(model, status string, output []any) (int, string) {
	b, _ := json.Marshal(map[string]any{"model": model, "status": status, "output": output,
		"usage": map[string]any{"input_tokens": 5, "output_tokens": 3}})
	return 200, string(b)
}

func probeCallItem(id, name string) map[string]any {
	return map[string]any{"type": "function_call", "call_id": id, "name": name, "arguments": `{"message":"PROBE"}`}
}

func probeTextItem(text string) map[string]any {
	return map[string]any{"type": "message", "status": "completed", "content": []any{map[string]any{"type": "output_text", "text": text}}}
}

func probeRefusalItem() map[string]any {
	return map[string]any{"type": "message", "status": "completed", "content": []any{map[string]any{"type": "refusal", "refusal": "no"}}}
}

func hasInput(req map[string]any) bool {
	items, _ := req["input"].([]any)
	for _, it := range items {
		if m, _ := it.(map[string]any); m["type"] == "function_call_output" {
			return true
		}
	}
	return false
}

// toolStepReply serves first for the step's first request and second for its
// continuation; every other request gets the default reply.
func toolStepReply(first, second func(req map[string]any) (int, string)) func(map[string]any) (int, string) {
	return func(req map[string]any) (int, string) {
		if _, ok := req["tools"]; !ok {
			return defaultResponsesReply(req)
		}
		if hasInput(req) {
			return second(req)
		}
		return first(req)
	}
}

func probeToolStep(t *testing.T, reply func(map[string]any) (int, string)) (transport.CapabilityRecord, []map[string]any) {
	t.Helper()
	s, a, _ := newResponsesProbe(t, "", reply)
	record, err := a.Probe(context.Background(), "ep", "m1", transport.ProbeOptions{DisableCalibration: true, DisableOverLength: true})
	if err != nil {
		t.Fatalf("probe: %v", err)
	}
	var toolReqs []map[string]any
	for _, r := range s.sent() {
		if _, ok := r["tools"]; ok {
			toolReqs = append(toolReqs, r)
		}
	}
	return record, toolReqs
}

func okSecond(req map[string]any) (int, string) {
	return toolStepBody("m1", "completed", []any{probeTextItem("done")})
}

func TestResponsesProbeToolCallsYes(t *testing.T) {
	record, reqs := probeToolStep(t, toolStepReply(func(map[string]any) (int, string) {
		return toolStepBody("m1", "completed", []any{probeCallItem("c1", "probe_tool")})
	}, okSecond))
	if record.ToolCalls != transport.TriYes {
		t.Fatalf("tool_calls %q", record.ToolCalls)
	}
	if len(reqs) != 2 {
		t.Fatalf("%d tool requests", len(reqs))
	}
	choice, _ := reqs[0]["tool_choice"].(map[string]any)
	if choice["type"] != "function" || choice["name"] != "probe_tool" {
		t.Errorf("first tool_choice %v", reqs[0]["tool_choice"])
	}
	if _, ok := reqs[1]["tool_choice"]; ok {
		t.Errorf("second request forces: %v", reqs[1]["tool_choice"])
	}
}

func TestResponsesProbeToolCallsSecondRequestShape(t *testing.T) {
	// Two calls and assistant text, and a reasoning item in the first response.
	record, reqs := probeToolStep(t, toolStepReply(func(map[string]any) (int, string) {
		return toolStepBody("m1", "completed", []any{
			map[string]any{"type": "reasoning", "encrypted_content": "opaque"},
			probeTextItem("calling"),
			probeCallItem("c1", "probe_tool"), probeCallItem("c2", "probe_tool"),
		})
	}, okSecond))
	if record.ToolCalls != transport.TriYes || len(reqs) != 2 {
		t.Fatalf("tool_calls %q, %d requests", record.ToolCalls, len(reqs))
	}
	items, _ := reqs[1]["input"].([]any)
	var kinds []string
	for _, it := range items {
		m := it.(map[string]any)
		switch m["type"] {
		case "function_call":
			kinds = append(kinds, "call:"+m["call_id"].(string))
		case "function_call_output":
			kinds = append(kinds, "out:"+m["call_id"].(string))
			if m["output"] == "" || m["output"] == nil {
				t.Errorf("empty output: %v", m)
			}
		case "reasoning":
			t.Errorf("reasoning item in the second request")
		default:
			kinds = append(kinds, m["role"].(string))
		}
	}
	if got, want := strings.Join(kinds, ","), "user,assistant,call:c1,call:c2,out:c1,out:c2"; got != want {
		t.Errorf("input %s, want %s", got, want)
	}
	if items[1].(map[string]any)["content"] != "calling" {
		t.Errorf("assistant text %v", items[1])
	}
	if _, ok := reqs[1]["reasoning"]; !ok {
		t.Errorf("effort is carried like any request")
	}
}

func TestResponsesProbeToolCallsUnknownCases(t *testing.T) {
	call := func(model string) func(map[string]any) (int, string) {
		return func(map[string]any) (int, string) {
			return toolStepBody(model, "completed", []any{probeCallItem("c1", "probe_tool")})
		}
	}
	cases := map[string]struct {
		first, second func(map[string]any) (int, string)
		secondSent    bool
	}{
		"second refused 4xx": {call("m1"), func(map[string]any) (int, string) { return 400, `{"error":{"message":"needs reasoning"}}` }, true},
		"second refusal part": {call("m1"), func(map[string]any) (int, string) {
			return toolStepBody("m1", "completed", []any{probeRefusalItem()})
		}, true},
		"second truncated": {call("m1"), func(map[string]any) (int, string) {
			return toolStepBody("m1", "incomplete", nil)
		}, true},
		"second other model": {call("m1"), func(map[string]any) (int, string) {
			return toolStepBody("other", "completed", []any{probeTextItem("x")})
		}, true},
		"first truncated": {func(map[string]any) (int, string) {
			b, _ := json.Marshal(map[string]any{"model": "m1", "status": "incomplete", "incomplete_details": map[string]any{"reason": "max_output_tokens"}, "output": []any{}})
			return 200, string(b)
		}, okSecond, false},
		"first other model with call": {call("other"), okSecond, false},
		"first no model with call":    {call(""), okSecond, false},
		"forced complete other model": {func(map[string]any) (int, string) {
			return toolStepBody("other", "completed", []any{probeTextItem("x")})
		}, okSecond, false},
		"forced complete no model": {func(map[string]any) (int, string) {
			return toolStepBody("", "completed", []any{probeTextItem("x")})
		}, okSecond, false},
		"call to another tool": {func(map[string]any) (int, string) {
			return toolStepBody("m1", "completed", []any{probeCallItem("c1", "elsewhere")})
		}, okSecond, false},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			record, reqs := probeToolStep(t, toolStepReply(c.first, c.second))
			if record.ToolCalls != transport.TriUnknown {
				t.Errorf("tool_calls %q", record.ToolCalls)
			}
			if (len(reqs) == 2) != c.secondSent {
				t.Errorf("%d tool requests", len(reqs))
			}
		})
	}
}

func TestResponsesProbeToolCallsAutoWithoutCallIsUnknown(t *testing.T) {
	record, reqs := probeToolStep(t, toolStepReply(func(req map[string]any) (int, string) {
		if req["tool_choice"] != "auto" {
			return 400, `{"error":{"message":"tool_choice: forced choice is not supported","param":"tool_choice"}}`
		}
		return toolStepBody("m1", "completed", []any{probeTextItem("no call")})
	}, okSecond))
	if record.ToolCalls != transport.TriUnknown {
		t.Errorf("tool_calls %q", record.ToolCalls)
	}
	if len(reqs) != 2 || reqs[1]["tool_choice"] != "auto" {
		t.Fatalf("requests %v", reqs)
	}
	if len(record.ToolRestrictions) != 1 || record.ToolRestrictions[0] != "forced_tool_choice_unsupported" {
		t.Errorf("restrictions %v", record.ToolRestrictions)
	}
}

func TestResponsesProbeToolCallsRefusedForcedFallsBackToAuto(t *testing.T) {
	record, reqs := probeToolStep(t, toolStepReply(func(req map[string]any) (int, string) {
		if req["tool_choice"] != "auto" {
			return 422, `{"error":{"message":"tool_choice not supported"}}`
		}
		return toolStepBody("m1", "completed", []any{probeCallItem("c1", "probe_tool")})
	}, okSecond))
	if record.ToolCalls != transport.TriYes || len(reqs) != 3 {
		t.Fatalf("tool_calls %q, %d requests", record.ToolCalls, len(reqs))
	}
	if len(record.ToolRestrictions) != 1 || record.ToolRestrictions[0] != "forced_tool_choice_unsupported" {
		t.Errorf("restrictions %v", record.ToolRestrictions)
	}
	for _, step := range []string{"tool_calls", "tool_calls_auto", "tool_calls_result"} {
		if !strings.Contains(string(record.Raw), `"`+step+`"`) {
			t.Errorf("raw record lacks step %s", step)
		}
	}
}

func TestResponsesProbeFinishVocabularyHoldsThreeSteps(t *testing.T) {
	// A plain completion (output bound), a refusal (system role) and a tool step.
	calls := 0
	_, a, _ := newResponsesProbe(t, "", func(req map[string]any) (int, string) {
		calls++
		if calls == 2 {
			return toolStepBody("m1", "completed", []any{probeRefusalItem()})
		}
		return toolStepReply(func(map[string]any) (int, string) {
			return toolStepBody("m1", "completed", []any{probeCallItem("c1", "probe_tool")})
		}, okSecond)(req)
	})
	record, err := a.Probe(context.Background(), "ep", "m1", transport.ProbeOptions{DisableCalibration: true, DisableOverLength: true})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]transport.CompletionStatus{
		"completed":               transport.StatusComplete,
		"completed:refusal":       transport.StatusRefused,
		"completed:function_call": transport.StatusToolCalls,
	}
	if len(record.FinishReasons) != 3 {
		t.Fatalf("finish reasons %v", record.FinishReasons)
	}
	for k, v := range want {
		if record.FinishReasons[k] != v {
			t.Errorf("%s: %v", k, record.FinishReasons)
		}
	}
	record.Endpoint = "ep"
	export, err := evidence.Redact(record, config.EndpointProfile{Name: "ep", BaseURL: "http://localhost:8000", DeclaredLocation: "local"})
	if err != nil {
		t.Fatal(err)
	}
	exported, err := json.Marshal(export)
	if err != nil {
		t.Fatal(err)
	}
	var round evidence.Export
	if err := json.Unmarshal(exported, &round); err != nil {
		t.Fatal(err)
	}
	if len(export.FinishReasons) != 3 || len(round.FinishReasons) != 3 {
		t.Fatalf("export finish reasons %v, round trip %v", export.FinishReasons, round.FinishReasons)
	}
	for k, v := range want {
		if export.FinishReasons[k] != v || round.FinishReasons[k] != v {
			t.Errorf("%s: export %v, round trip %v", k, export.FinishReasons, round.FinishReasons)
		}
	}
}
