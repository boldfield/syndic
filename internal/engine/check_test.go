package engine_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
)

func TestCheckRefusalLinesSanitizeSortAndCut(t *testing.T) {
	long := strings.Repeat("a", 511) + "é" + "tail" // é is two bytes: 511+2 > 512
	got := engine.CheckRefusalLines([]string{"b\x01c\x7fd\ne", long, "a"})
	want := []string{"a", strings.Repeat("a", 511), "b c d e"}
	if len(got) != len(want) {
		t.Fatalf("got %d lines %q", len(got), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("line %d = %q, want %q", i, got[i], want[i])
		}
	}
}

func TestCheckRefusalLinesCapAtSixtyFour(t *testing.T) {
	var in []string
	for i := 0; i < 100; i++ {
		in = append(in, fmt.Sprintf("refusal %03d", i))
	}
	got := engine.CheckRefusalLines(in)
	if len(got) != 64 {
		t.Fatalf("got %d lines", len(got))
	}
	if got[62] != "refusal 062" || got[63] != "… 37 more" {
		t.Fatalf("tail = %q, %q", got[62], got[63])
	}
	if exact := engine.CheckRefusalLines(in[:64]); len(exact) != 64 || exact[63] != "refusal 063" {
		t.Fatalf("exactly 64 refusals must all print, got %q", exact[len(exact)-1])
	}
}
