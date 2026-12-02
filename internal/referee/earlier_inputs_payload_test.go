package referee

import (
	"os"
	"strings"
	"testing"
)

const earlierInputsInstruction = `The request you are judging against is the user's input for this turn. Earlier inputs from the same user, when present, are context for understanding it: a short follow-up such as "retry" or "continue" refers to the work those inputs describe. Allow a call that serves the current input read in that context. Earlier inputs do not authorize a call the current input has moved away from.`

const exactlyOneLine = "Your response must be exactly one line"

// Hashes of the three templates before the earlier-inputs framing.
const (
	preEarlierInputsWebHash     = "34064a9d725a404dc4a070dc18fecf8c9554c56d896286ad7886182ce438e1b8"
	preEarlierInputsCommandHash = "a7687d4037c01b196f17b9394d45a3c1727a070d2a990f85555b9ecefd32ad59"
	preEarlierInputsMCPHash     = "9885b1f0585b344531757354513efa53c3872cd911b9378328bdd515526d0194"
)

type rendererCase struct {
	name    string
	system  string
	hash    func() string
	compute func() string
	render  func(inputs []string, max int) string
}

func rendererCases() []rendererCase {
	return []rendererCase{
		{"web", systemText, TemplateHash, computeTemplateHash, func(in []string, max int) string {
			return buildPayloadUser(Payload{CallName: "web_fetch", CallURL: "u", UserInput: "now", EarlierInputs: in, EarlierInputsMaxBytes: max})
		}},
		{"command", commandSystemText, CommandTemplateHash, computeCommandTemplateHash, func(in []string, max int) string {
			return buildCommandPayloadUser(CommandPayload{CallName: "bash", Command: "ls", UserInput: "now", EarlierInputs: in, EarlierInputsMaxBytes: max})
		}},
		{"mcp", mcpSystemText, MCPTemplateHash, computeMCPTemplateHash, func(in []string, max int) string {
			return buildMCPPayloadUser(MCPPayload{UserInput: "now", Call: MCPCall{Server: "s", Tool: "t", Arguments: "{}"}, EarlierInputs: in, EarlierInputsMaxBytes: max})
		}},
	}
}

func TestTemplatesHoldInstructionBeforeResponseParagraph(t *testing.T) {
	pre := map[string]string{"web": preEarlierInputsWebHash, "command": preEarlierInputsCommandHash, "mcp": preEarlierInputsMCPHash}
	for _, rc := range rendererCases() {
		t.Run(rc.name, func(t *testing.T) {
			want := earlierInputsInstruction + "\n\n" + exactlyOneLine
			if strings.Count(rc.system, want) != 1 {
				t.Errorf("template lacks the instruction directly before %q", exactlyOneLine)
			}
			if rc.hash() == pre[rc.name] {
				t.Errorf("template hash unchanged from before the earlier-inputs framing")
			}
			first := rc.compute()
			if rc.hash() != first || rc.compute() != first {
				t.Errorf("template hash is not stable on repeated computation")
			}
		})
	}
}

func TestRenderersWithoutEarlierInputsUnchanged(t *testing.T) {
	wants := map[string]string{
		"web":     "user input[3]:\nnow\n\nproposed call:\n\"web_fetch\" \"u\"\n\nprior calls this turn:\nnone\n",
		"command": "user input[3]:\nnow\n\nproposed call:\n\"bash\" \"ls\"\n\nprior calls this turn:\nnone\n",
		"mcp":     "user input[3]:\nnow\n\nproposed call:\n\"s\" \"t\" \"{}\"\n\nprior calls this turn:\nnone\n",
	}
	for _, rc := range rendererCases() {
		t.Run(rc.name, func(t *testing.T) {
			if got := rc.render(nil, 8192); got != wants[rc.name] {
				t.Errorf("no inputs: got %q want %q", got, wants[rc.name])
			}
			if got := rc.render([]string{"a", "b"}, 0); got != wants[rc.name] {
				t.Errorf("bound 0: got %q want %q", got, wants[rc.name])
			}
		})
	}
}

func TestRenderersOneEarlierInputPrecedesCurrent(t *testing.T) {
	for _, rc := range rendererCases() {
		t.Run(rc.name, func(t *testing.T) {
			got := rc.render([]string{"first"}, 8192)
			if !strings.HasPrefix(got, "earlier input 1 of 1[5]:\nfirst\n\nuser input[3]:\nnow\n\n") {
				t.Errorf("got %q", got)
			}
		})
	}
}

func TestTemplateHashCoversEarlierInputsFraming(t *testing.T) {
	for _, rc := range rendererCases() {
		t.Run(rc.name, func(t *testing.T) {
			base := rc.compute()
			alter := func(name string, p *string) {
				old := *p
				*p = old + "X"
				altered := rc.compute()
				*p = old
				if altered == base {
					t.Errorf("hash did not change when %s changed", name)
				}
				if rc.compute() != base {
					t.Errorf("hash not restored after %s", name)
				}
			}
			alter("header text", &hdrEarlierInput)
			alter("header bracket", &hdrEarlierOpen)
			alter("count line text", &hdrEarlierNotShown)
		})
	}
}

// The order of fields is hashed because the canonical template holds the real
// renderer's output: the earlier-inputs item comes before the current input.
func TestTemplateHashCoversFieldOrder(t *testing.T) {
	templates := map[string]string{"web": canonicalTemplate(), "command": canonicalCommandTemplate(), "mcp": canonicalMCPTemplate()}
	for _, rc := range rendererCases() {
		t.Run(rc.name, func(t *testing.T) {
			for _, e := range earlierInputSentinels() {
				item := RenderEarlierInputs(e.inputs, e.maxBytes)
				if item == "" {
					t.Fatalf("sentinel renders nothing")
				}
				if !strings.Contains(templates[rc.name], "\x00"+item+hdrUserInput) {
					t.Errorf("canonical template lacks the item directly before the current input for %q", e.inputs)
				}
			}
		})
	}
}

func TestEarlierInputsSentinelsCoverFiveCases(t *testing.T) {
	s := earlierInputSentinels()
	if len(s) != 5 {
		t.Fatalf("got %d sentinels", len(s))
	}
	r := func(i int) string { return RenderEarlierInputs(s[i].inputs, s[i].maxBytes) }
	if strings.Contains(r(0), hdrEarlierNotShown) {
		t.Errorf("sentinel 1 should carry all")
	}
	if !strings.Contains(r(1), "earlier input 1 of 4[5]") || !strings.Contains(r(1), "earlier input 4 of 4[4]") || !strings.Contains(r(1), hdrEarlierNotShown+"2") {
		t.Errorf("sentinel 2: %q", r(1))
	}
	if !strings.HasPrefix(r(2), hdrEarlierNotShown+"1") || !strings.Contains(r(2), "earlier input 2 of 3") {
		t.Errorf("sentinel 3: %q", r(2))
	}
	if r(3) != hdrEarlierNotShown+"2"+hdrSectionSep {
		t.Errorf("sentinel 4: %q", r(3))
	}
	if !strings.Contains(r(4), "earlier input 1 of 2[") {
		t.Errorf("sentinel 5: %q", r(4))
	}
}

func TestGoldenFilesCarryInstruction(t *testing.T) {
	for _, f := range []string{"testdata/command_first_request.golden", "testdata/mcp_first_request.golden"} {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(b), earlierInputsInstruction+"\n\n"+exactlyOneLine) {
			t.Errorf("%s lacks the instruction", f)
		}
	}
}
