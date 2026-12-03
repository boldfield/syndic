package instructions

import (
	"errors"
	"strings"
	"testing"
)

const zeros = "00000000000000000000000000000000"

func TestTemplateHashIsPinned(t *testing.T) {
	const want = "f826ad0226379c601a826f7ed6d0cbf5157c364d75f71b722bdb87d868bda308"
	if got := TemplateHash(); got != want {
		t.Fatalf("template hash = %s, want %s", got, want)
	}
}

func TestRenderTrailingLineFeed(t *testing.T) {
	with, err := Render([]Source{{Kind: KindUser, Bytes: []byte("a\n")}}, RecipientAuthor, zeros)
	if err != nil {
		t.Fatal(err)
	}
	without, err := Render([]Source{{Kind: KindUser, Bytes: []byte("a")}}, RecipientAuthor, zeros)
	if err != nil {
		t.Fatal(err)
	}
	if string(with) != string(without) {
		t.Fatalf("a file with and without a final line feed differ:\n%q\n%q", with, without)
	}
	if !strings.HasSuffix(string(with), "a\n===== "+zeros+" END INSTRUCTIONS =====") {
		t.Fatalf("unexpected tail: %q", with)
	}
	double, err := Render([]Source{{Kind: KindUser, Bytes: []byte("a\n\n")}}, RecipientAuthor, zeros)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(double), "a\n\n=====") {
		t.Fatalf("a final blank line must be kept: %q", double)
	}
}

func TestRenderClosingParagraphsForTheirRolesOnly(t *testing.T) {
	src := []Source{{Kind: KindUser, Bytes: []byte("u\n")}}
	closings := map[string]string{
		RecipientReviewer:   reviewerClosing,
		RecipientCritic:     criticClosing,
		RecipientIntegrator: integratorClosing,
	}
	for _, r := range []string{RecipientAuthor, RecipientReviewer, RecipientCritic, RecipientIntegrator} {
		out, err := Render(src, r, zeros)
		if err != nil {
			t.Fatal(err)
		}
		for owner, c := range closings {
			has := strings.HasSuffix(string(out), "\n\n"+c)
			if has != (owner == r) {
				t.Errorf("recipient %s: closing of %s present=%v", r, owner, has)
			}
		}
		if strings.HasSuffix(string(out), "\n") {
			t.Errorf("recipient %s: section ends in a line feed", r)
		}
	}
}

func TestRenderDelimiterCollision(t *testing.T) {
	_, err := Render([]Source{{Kind: KindWorkspace, Name: "AGENTS.md", Bytes: []byte("x" + zeros + "y")}}, RecipientAuthor, zeros)
	if !errors.Is(err, ErrDelimiterCollision) {
		t.Fatalf("err = %v, want collision", err)
	}
}

func TestRenderLabelsAndOrder(t *testing.T) {
	out, err := Render([]Source{
		{Kind: KindUser, Bytes: []byte("u")},
		{Kind: KindWorkspace, Name: "AGENTS.md", Bytes: []byte("w")},
	}, RecipientAuthor, zeros)
	if err != nil {
		t.Fatal(err)
	}
	want := openingParagraph + "\n\nOperator's instructions:\n===== " + zeros + " BEGIN INSTRUCTIONS =====\nu\n===== " + zeros + " END INSTRUCTIONS =====" +
		"\n\nInstructions kept in the workspace, in AGENTS.md, accepted by the operator:\n===== " + zeros + " BEGIN INSTRUCTIONS =====\nw\n===== " + zeros + " END INSTRUCTIONS ====="
	if string(out) != want {
		t.Fatalf("got\n%q\nwant\n%q", out, want)
	}
}

func TestRenderRejectsUnknowns(t *testing.T) {
	if _, err := Render(nil, "nobody", zeros); err == nil {
		t.Error("unknown recipient accepted")
	}
	if _, err := Render([]Source{{Kind: "other"}}, RecipientAuthor, zeros); err == nil {
		t.Error("unknown kind accepted")
	}
}

// The template hash changes when a word of a paragraph, a label, the order of
// blocks or the framing changes (v15 section 10, "Recording").
func TestTemplateHashChangesWithTheText(t *testing.T) {
	pinned := TemplateHash()
	variant := func(edit func(string) string) func([]Source, string, string) ([]byte, error) {
		return func(src []Source, r, d string) ([]byte, error) {
			out, err := Render(src, r, d)
			return []byte(edit(string(out))), err
		}
	}
	cases := map[string]func(string) string{
		"opening paragraph word": func(s string) string { return strings.Replace(s, "standing instructions", "standing orders", 1) },
		"closing paragraph word": func(s string) string { return strings.Replace(s, "same instructions", "same orders", 1) },
		"user label": func(s string) string {
			return strings.Replace(s, "Operator's instructions:", "Operator instructions:", 1)
		},
		"workspace label": func(s string) string {
			return strings.Replace(s, "accepted by the operator:", "accepted by operator:", 1)
		},
		"order of blocks": func(s string) string {
			i := strings.Index(s, "\n\n")
			return s[i+2:] + "\n\n" + s[:i]
		},
		"fence":         func(s string) string { return strings.ReplaceAll(s, "===== ", "==== ") },
		"join":          func(s string) string { return strings.ReplaceAll(s, "\n\n", "\n") },
		"final newline": func(s string) string { return s + "\n" },
	}
	for name, edit := range cases {
		if got := templateHash(variant(edit)); got == pinned {
			t.Errorf("%s: the template hash did not change", name)
		}
	}
	if got := templateHash(Render); got != pinned {
		t.Fatalf("the real renderer's hash is not stable: %s", got)
	}
}
