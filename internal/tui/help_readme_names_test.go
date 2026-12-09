package tui

import (
	"os"
	"strings"
	"testing"
)

// TestHelpAndReadmeListNameAndWorkspacesAndTheSelector asserts that /help and
// the README's command table agree on /name, /workspaces and the selector
// that /switch takes.
func TestHelpAndReadmeListNameAndWorkspacesAndTheSelector(t *testing.T) {
	raw, err := os.ReadFile("../../README.md")
	if err != nil {
		t.Fatal(err)
	}
	readme := string(raw)
	table := readme[strings.Index(readme, "### Commands"):]
	table = table[:strings.Index(table, "### Conversations")]

	helpLine := func(prefix string) string {
		for _, l := range commandHelp {
			if strings.HasPrefix(l, prefix+" ") {
				return l
			}
		}
		return ""
	}
	readmeRow := func(prefix string) string {
		for _, l := range strings.Split(table, "\n") {
			if strings.HasPrefix(l, "| `"+prefix) {
				return l
			}
		}
		return ""
	}
	for _, command := range []string{"/name", "/workspaces", "/switch"} {
		if helpLine(command) == "" {
			t.Errorf("/help does not list %s", command)
		}
		if readmeRow(command) == "" {
			t.Errorf("the README's command table does not list %s", command)
		}
	}
	if !strings.Contains(helpLine("/name"), "--clear") || !strings.Contains(readmeRow("/name"), "--clear") {
		t.Errorf("/name forms: help %q, README %q", helpLine("/name"), readmeRow("/name"))
	}
	for name, text := range map[string]string{"/help": helpLine("/switch"), "README": readmeRow("/switch"), "usage": switchUsage} {
		if !strings.Contains(text, "<id or name>") {
			t.Errorf("%s for /switch does not name the selector: %q", name, text)
		}
	}
}
