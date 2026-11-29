package engine

import (
	"net/url"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/command"
	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/history"
	"github.com/boldfield/syndic/internal/tools"
)

// Output that is not valid UTF-8 enters the canary in both forms: a URL
// carrying 16 of the raw bytes and a URL carrying 16 bytes of the rendered
// text with its U+FFFD are each refused.
func TestCommandOutputCanaryBothForms(t *testing.T) {
	kept := []byte("abcdefg\xffhijklmnop\xfeqrstuvwxyz")
	res := &command.Result{Kept: kept, Output: command.Render(kept)}
	if res.Output == string(kept) {
		t.Fatal("rendering did not differ from the raw bytes")
	}
	raw := kept[3:19]
	rendered := []byte(res.Output)[3:21]
	if !strings.Contains(string(rendered), "�") || len(rendered) < 16 {
		t.Fatalf("rendered slice %q lacks U+FFFD", rendered)
	}
	for name, v := range map[string]string{
		"raw":      url.QueryEscape(string(raw)),
		"rendered": url.QueryEscape(string(rendered)),
	} {
		s := tools.NewURLScreener(10)
		if s.Screen("https://example.com/?q="+v).Allowed == false {
			t.Fatalf("%s: refused before the output was recorded", name)
		}
		s = tools.NewURLScreener(10)
		(&Engine{}).exposeCommandOutput(&openTurn{screener: s}, res)
		verdict := s.Screen("https://example.com/?q=" + v)
		if verdict.Allowed || verdict.Rule != tools.RuleCanary {
			t.Errorf("%s: verdict %+v, want refused by the canary", name, verdict)
		}
	}
}

// Command output and the effect fields of history are in the set an MCP call's
// arguments are checked against: 16 bytes of either, in a string value or a
// member name, are refused by the same check the call runs before its referee.
func TestMCPPresendCheckSeesCommandOutputAndEffectFields(t *testing.T) {
	out := "build output line: token=zq81-mx44-pp07-wk92"
	res := &command.Result{Kept: []byte(out), Output: command.Render([]byte(out))}
	effectArgs := []byte(`{"title":"quarterly-report-final-v3","body":"line one\nline \"two\" here"}`)
	effectResult := []byte("ticket QX-99812-ALPHA-OMEGA created")

	s := tools.NewURLScreener(10)
	(&Engine{}).exposeCommandOutput(&openTurn{screener: s}, res)
	seedEffectFields(s, history.Turn{Effects: []history.Effect{{ID: "e1", Server: "docs", Tool: "t", Arguments: effectArgs, Result: effectResult}}})

	e := &Engine{}
	cfg := config.MCPServer{}
	turn := &openTurn{screener: s}
	for name, args := range map[string]string{
		"command output":      `{"q":"x ` + out[19:40] + `"}`,
		"command output name": `{"` + out[19:40] + `":1}`,
		"effect arguments":    `{"q":"quarterly-report-final"}`,
		"effect escaped arg":  `{"q":"one\nline \"two\" h"}`,
		"effect result":       `{"q":"` + string(effectResult[7:30]) + `"}`,
	} {
		if v := e.mcpPresendCheck(turn, cfg, []byte(args)); v.Allowed || v.Rule != tools.RuleMCPCanary {
			t.Errorf("%s: verdict %+v, want a canary refusal", name, v)
		}
	}
	if v := e.mcpPresendCheck(turn, cfg, []byte(`{"q":"unrelated text"}`)); !v.Allowed {
		t.Errorf("clean call refused: %+v", v)
	}
	cfg.FileEgress = true
	if v := e.mcpPresendCheck(turn, cfg, []byte(`{"q":"x `+out[19:40]+`"}`)); !v.Allowed {
		t.Errorf("file_egress call refused: %+v", v)
	}
}
