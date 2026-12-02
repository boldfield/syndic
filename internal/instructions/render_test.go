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
	with, _ := Render([]Source{{Kind: KindUser, Bytes: []byte("a\n")}}, RecipientAuthor, zeros)
	without, _ := Render([]Source{{Kind: KindUser, Bytes: []byte("a")}}, RecipientAuthor, zeros)
	if string(with) != string(without) {
		t.Fatalf("a file with and without a final line feed differ:\n%q\n%q", with, without)
	}
	if !strings.HasSuffix(string(with), "a\n===== "+zeros+" END INSTRUCTIONS =====") {
		t.Fatalf("unexpected tail: %q", with)
	}
	double, _ := Render([]Source{{Kind: KindUser, Bytes: []byte("a\n\n")}}, RecipientAuthor, zeros)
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
