package referee

import (
	"strings"
	"testing"
)

const (
	oldFinalParagraph = "The reason is a single line of text explaining your decision. It is required and must follow the decision word with one space. Do not include anything else in your response."
	newFinalParagraph = "Your whole response is that one line. It begins with the word allow or the word deny, and nothing comes before it: no analysis, no restatement of the request, no list, no Markdown, no blank line. Reason silently. The reason follows the decision word after one space, stays on the same line, and is at most 30 words. Do not include anything else in your response."
	afterReadSentence = "After you have read what you need, your next response is that one line. Do not describe what you read."

	// Template hashes before the decision-line wording changed.
	oldWebTemplateHash     = "630cf8c677cd507d56e4fd888f01028ac7ca39d69d27cd32c586c1a44eda0683"
	oldCommandTemplateHash = "26613707739dc94f9df4f5bf5c078b08c5e4f4f31fec92e4f9f1d559ce3783da"
	oldMCPTemplateHash     = "2544ce30cb6633d85fce873e098ff0d028d61d7c44c86d62a084d84636c9c902"
)

func TestTemplatesEndWithDecisionLineParagraph(t *testing.T) {
	tests := []struct {
		name     string
		text     string
		hash     string
		oldHash  string
		wantRead bool
	}{
		{"web", systemText, TemplateHash(), oldWebTemplateHash, false},
		{"command", CommandSystemText(), CommandTemplateHash(), oldCommandTemplateHash, true},
		{"mcp", MCPSystemText(), MCPTemplateHash(), oldMCPTemplateHash, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if strings.Contains(tc.text, oldFinalParagraph) {
				t.Errorf("old final paragraph still present")
			}
			want := "\n\n" + newFinalParagraph
			if tc.wantRead {
				want += "\n\n" + afterReadSentence
			}
			if !strings.HasSuffix(tc.text, want) {
				t.Errorf("template does not end with the new paragraph (and read sentence %v)", tc.wantRead)
			}
			if strings.Count(tc.text, newFinalParagraph) != 1 {
				t.Errorf("new final paragraph must appear exactly once")
			}
			if !tc.wantRead && strings.Contains(tc.text, afterReadSentence) {
				t.Errorf("after-read sentence must be absent")
			}
			if tc.hash == tc.oldHash {
				t.Errorf("template hash unchanged from before the change")
			}
		})
	}
}
