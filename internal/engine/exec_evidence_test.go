package engine

import (
	"net/url"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/command"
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
