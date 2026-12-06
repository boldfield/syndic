package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The README's search roster example loads, and its secret reference resolves
// from the environment.
func TestReadmeSearchExampleLoads(t *testing.T) {
	readme, err := os.ReadFile("../../README.md")
	if err != nil {
		t.Fatal(err)
	}
	text := string(readme)
	end := strings.Index(text, "[tools.web.search]")
	if end < 0 {
		t.Fatal("README has no [tools.web.search] example")
	}
	start := strings.LastIndex(text[:end], "```toml\n") + len("```toml\n")
	block := text[start : end+strings.Index(text[end:], "```")]
	base, err := os.ReadFile("testdata/example.toml")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "roster.toml")
	if err := os.WriteFile(path, append(append(base, '\n'), block...), 0o600); err != nil {
		t.Fatal(err)
	}
	roster, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if err := roster.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	sc := roster.Tools.Web.Search
	if sc == nil || sc.Provider != "brave" || sc.Host != "api.search.brave.com" || sc.Auth == nil {
		t.Fatalf("search config %+v", sc)
	}
	t.Setenv("BRAVE_SEARCH_API_KEY", "test-key")
	got, err := NewEnvFileResolver(t.TempDir()).Resolve(*sc.Auth)
	if err != nil || got != "test-key" {
		t.Fatalf("resolved %q err %v", got, err)
	}
}
