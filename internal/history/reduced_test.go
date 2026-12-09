package history

import (
	"strings"
	"testing"
)

func TestReducedLabelValidation(t *testing.T) {
	for _, l := range []string{"reviewed by 1 of 2", "reviewed by 2 of 3", "reviewed by 10 of 12"} {
		if err := ValidateLabel(l); err != nil {
			t.Errorf("%q refused: %v", l, err)
		}
	}
	for _, l := range []string{"reviewed by 2 of 2", "reviewed by 0 of 2", "reviewed by 3 of 2", "reviewed by 01 of 2", "reviewed by 1 of", "reviewed by -1 of 2", "reviewed by 1 of 2 "} {
		if err := ValidateLabel(l); err == nil {
			t.Errorf("%q accepted", l)
		}
	}
}

func TestV3CarriesReducedLabel(t *testing.T) {
	turn := Turn{ID: "t1", State: "approved", Input: []byte("q"), Answer: []byte("a"), Label: ReducedLabel(1, 2)}
	d := NewV3()
	if err := d.AddTurn(turn); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(d.String(), "syndic-history/v3\n") {
		t.Fatalf("preamble: %q", d.String())
	}
	back, err := Parse(d.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	if back.Hash() != d.Hash() || back.Included()[0].Label != "reviewed by 1 of 2" {
		t.Fatalf("round trip differs: %q", back.String())
	}
	if err := NewV2().AddTurn(turn); err == nil {
		t.Error("v2 document accepted a reduced label")
	}
}

func TestV2DocumentStillParses(t *testing.T) {
	d := NewV2()
	if err := d.AddTurn(Turn{ID: "t1", State: "approved", Input: []byte("q"), Answer: []byte("a"), Label: "reviewed"}); err != nil {
		t.Fatal(err)
	}
	back, err := Parse(d.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	if back.Hash() != d.Hash() || !strings.HasPrefix(back.String(), "syndic-history/v2\n") {
		t.Fatal("v2 document changed")
	}
}
