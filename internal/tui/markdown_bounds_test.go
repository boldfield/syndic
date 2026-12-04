package tui

import (
	"fmt"
	"math"
	"runtime"
	"runtime/debug"
	"strings"
	"testing"
	"time"
)

const (
	boundsRuns       = 9
	boundsMinElapsed = 5 * time.Millisecond
	boundsMaxGrowth  = 3.0
)

// boundsMaxGrowthPerDrawn is the time allowed per unit of growth of the drawn
// output, for the fixtures measured against what they draw. The larger render
// of such a fixture draws about a megabyte, and on the CI runner it costs about
// 1.5 times more per drawn byte than the smaller one: a memory effect of the
// size crossing that is the same on every attempt, so a margin of 1.5 is too
// small and 2 holds, while work that is not proportional to the output still
// fails.
const boundsMaxGrowthPerDrawn = 2.0

// boundsAttempts is how many consecutive over-allowance comparisons fail a check.
const boundsAttempts = 3

// renderFunc is what a bounds check times: the input and the terminal width in,
// what was drawn out.
type renderFunc func(in string, width int) string

// leastRenderTime is the least of boundsRuns calls of render on in at width
// columns, and the length of what the call drew. The collector is run before
// each call and held off during it, so a collection is never counted against
// the input that happened to trigger it.
func leastRenderTime(render renderFunc, in string, width int) (time.Duration, int) {
	defer debug.SetGCPercent(debug.SetGCPercent(-1))
	least := time.Duration(math.MaxInt64)
	drawn := 0
	for i := 0; i < boundsRuns; i++ {
		runtime.GC()
		start := time.Now()
		out := render(in, width)
		least = min(least, time.Since(start))
		drawn = len(out)
	}
	return least, drawn
}

// boundsAttempt is one comparison of a size with its double.
type boundsAttempt struct {
	n            int
	small, large time.Duration
	limit        float64
}

func (a boundsAttempt) within() bool {
	return float64(a.large) <= a.limit*float64(a.small)
}

func (a boundsAttempt) String() string {
	return fmt.Sprintf("%d bytes took %v, %d bytes took %v (%.2fx, allowed %.2fx)",
		a.n, a.small, 2*a.n, a.large, float64(a.large)/float64(a.small), a.limit)
}

// measureBoundsAttempt finds the first size n where the render of gen(n) takes
// at least boundsMinElapsed, and measures it and gen(2n) afresh.
func measureBoundsAttempt(render renderFunc, byOutput bool, gen func(n int) (string, int)) (boundsAttempt, error) {
	least := func(n int) (time.Duration, int) {
		in, width := gen(n)
		return leastRenderTime(render, in, width)
	}
	n := 1 << 10
	var small time.Duration
	var smallDrawn int
	for ; n <= 1<<24; n *= 2 {
		if small, smallDrawn = least(n); small >= boundsMinElapsed {
			break
		}
	}
	if small < boundsMinElapsed {
		return boundsAttempt{}, fmt.Errorf("no input size up to %d bytes takes %v to render", n, boundsMinElapsed)
	}
	large, largeDrawn := least(2 * n)
	limit := boundsMaxGrowth
	if byOutput && smallDrawn > 0 {
		limit = boundsMaxGrowthPerDrawn * max(2, float64(largeDrawn)/float64(smallDrawn))
	}
	return boundsAttempt{n: n, small: small, large: large, limit: limit}, nil
}

// decideLinearTime passes at the first attempt within the allowance and fails
// only when boundsAttempts consecutive attempts all exceed it; each attempt
// measures afresh. The error lists every attempt that was made.
func decideLinearTime(render renderFunc, byOutput bool, gen func(n int) (string, int)) error {
	var failed []string
	for i := 0; i < boundsAttempts; i++ {
		a, err := measureBoundsAttempt(render, byOutput, gen)
		if err != nil {
			return err
		}
		if a.within() {
			return nil
		}
		failed = append(failed, fmt.Sprintf("attempt %d: %v", i+1, a))
	}
	return fmt.Errorf("%d consecutive attempts exceeded the allowance:\n%s", boundsAttempts, strings.Join(failed, "\n"))
}

// checkLinearTime is the one helper for the bounds fixtures: it renders the
// input gen(n) and gen(2n), each as the least of several runs, at a size n
// where the smaller run takes at least 5 ms, and fails when the larger takes
// more than three times the smaller on three consecutive attempts. gen takes
// the input's length in bytes (approximately), so doubling n doubles the input.
//
// byOutput is for the fixtures the addendum says render in time proportional
// to what they draw: the allowance is then boundsMaxGrowthPerDrawn times the
// growth of the drawn output, when that grows faster than the input (at least
// twice, as the input does).
func checkLinearTime(t *testing.T, name string, byOutput bool, gen func(n int) string) {
	t.Helper()
	checkLinearTimeAt(t, name, byOutput, func(n int) (string, int) { return gen(n), 80 })
}

// checkLinearTimeAt is checkLinearTime for a fixture whose terminal width
// depends on its size: gen returns the input and the width to render it at.
func checkLinearTimeAt(t *testing.T, name string, byOutput bool, gen func(n int) (string, int)) {
	t.Helper()
	render := func(in string, width int) string { return RenderMarkdown(in, width, false) }
	if err := decideLinearTime(render, byOutput, gen); err != nil {
		t.Errorf("%s: %v", name, err)
	}
}

// spinFor busy-waits for d, so a test function's time does not depend on the
// machine's speed.
func spinFor(d time.Duration) {
	for start := time.Now(); time.Since(start) < d; {
	}
}

func TestLinearTimeDecisionRule(t *testing.T) {
	gen := func(n int) (string, int) { return strings.Repeat("x", n), 80 }
	// 5 ms at 1,024 bytes, in proportion to the length (linear) or its square.
	linear := func(in string, _ int) string {
		spinFor(time.Duration(len(in)) * 5 * time.Millisecond / 1024)
		return in
	}
	quadratic := func(in string, _ int) string {
		spinFor(time.Duration(len(in)) * time.Duration(len(in)) * 5 * time.Millisecond / (1024 * 1024))
		return in
	}
	if err := decideLinearTime(linear, false, gen); err != nil {
		t.Errorf("linear work failed: %v", err)
	}
	err := decideLinearTime(quadratic, false, gen)
	if err == nil {
		t.Fatal("quadratic work passed")
	}
	if got := strings.Count(err.Error(), "attempt "); got != boundsAttempts {
		t.Errorf("the failure reports %d attempts, want %d: %v", got, boundsAttempts, err)
	}

	// The drawn output grows four times when the input doubles: len(in)^2/1024
	// bytes, precomputed for the two sizes the check measures.
	drawnSmall, drawnLarge := strings.Repeat("y", 1024), strings.Repeat("y", 4096)
	drawing := func(in string) string {
		if len(in) <= 1024 {
			return drawnSmall
		}
		return drawnLarge
	}
	// All of them take 5 ms at 1,024 drawn bytes.
	const atSmall = 5 * time.Millisecond
	// The CI runner's case: proportional to the drawn output, but 1.5 times
	// dearer per byte at the larger size (a ratio of about 6, allowed 8).
	dearerPerByte := func(in string, _ int) string {
		out := drawing(in)
		cost := time.Duration(len(out)) * atSmall / 1024
		if len(out) > 1024 {
			cost = cost * 3 / 2
		}
		spinFor(cost)
		return out
	}
	if err := decideLinearTime(dearerPerByte, true, gen); err != nil {
		t.Errorf("work proportional to the drawn output, dearer per byte at the larger size, failed: %v", err)
	}
	// Proportional to the square of the drawn output (a ratio of about 16).
	drawnQuadratic := func(in string, _ int) string {
		out := drawing(in)
		spinFor(time.Duration(len(out)) * time.Duration(len(out)) * atSmall / (1024 * 1024))
		return out
	}
	err = decideLinearTime(drawnQuadratic, true, gen)
	if err == nil {
		t.Fatal("work proportional to the square of the drawn output passed")
	}
	if got := strings.Count(err.Error(), "attempt "); got != boundsAttempts {
		t.Errorf("the failure reports %d attempts, want %d: %v", got, boundsAttempts, err)
	}
}

func TestMarkdownContainerBounds(t *testing.T) {
	t.Run("nested quotes", func(t *testing.T) {
		checkLinearTime(t, "nested quotes", false, func(n int) string {
			return strings.Repeat(">", n) + " x"
		})
	})
	t.Run("list items each indented one more", func(t *testing.T) {
		checkLinearTime(t, "indented items", false, func(n int) string {
			// The input is the sum of the indentations, about lines²/2.
			lines := int(math.Sqrt(float64(2 * n)))
			var b strings.Builder
			for i := 0; i < lines; i++ {
				b.WriteString(strings.Repeat(" ", i))
				b.WriteString("- x\n")
			}
			return b.String()
		})
	})
	t.Run("quotes and list items alternately", func(t *testing.T) {
		checkLinearTime(t, "alternating", false, func(n int) string {
			return strings.Repeat("> - ", n/4) + "x"
		})
	})
}

func TestMarkdownTableBounds(t *testing.T) {
	t.Run("10,000 body lines in rows", func(t *testing.T) {
		checkLinearTime(t, "table in rows", true, func(n int) string {
			lines := n / 16
			return "| a | b | c |\n|---|:-:|--:|\n" + strings.Repeat("| x | yy | zzz |\n", lines)
		})
		in := "| a | b | c |\n|---|:-:|--:|\n" + strings.Repeat("| x | yy | zzz |\n", 10000)
		if rows := strings.Count(RenderMarkdown(in, 80, false), "\n") + 1; rows != 10002 {
			t.Errorf("drew %d rows, want 10002", rows)
		}
	})
	t.Run("stacked, header of m units", func(t *testing.T) {
		// 25 columns whose floors (6+24 and 72 of separators) do not fit 78
		stacked := func(n int) string {
			m := n / 100
			return "|" + strings.Repeat("h", m) + strings.Repeat("|b", 24) + "|\n" + strings.Repeat("|-", 25) + "|\n" +
				strings.Repeat("|1"+strings.Repeat("|2", 24)+"|\n", m)
		}
		if out := RenderMarkdown(stacked(1<<10), 80, false); strings.Contains(out, "┼") || !strings.Contains(out, ": 2") {
			t.Fatalf("the fixture is not drawn stacked: %q", out)
		}
		checkLinearTime(t, "stacked", true, stacked)
	})
	t.Run("two columns, first header m units, terminal m plus 6", func(t *testing.T) {
		checkLinearTimeAt(t, "narrowed first column", true, func(n int) (string, int) {
			m := n / 8
			return "|" + strings.Repeat("h", m) + "|b|\n|-|-|\n" + strings.Repeat("|1|2|\n", m), m + 6
		})
	})
	t.Run("one very wide cell among many columns", func(t *testing.T) {
		checkLinearTime(t, "wide cell", true, func(n int) string {
			return strings.Repeat("|"+strings.Repeat("w", n/64), 64) + "|\n" + strings.Repeat("|-", 64) + "|\n"
		})
	})
}

func TestMarkdownInlineBounds(t *testing.T) {
	repeated := func(unit string) func(n int) string {
		return func(n int) string { return strings.Repeat(unit, n/len(unit)) }
	}
	t.Run("unclosed ~~", func(t *testing.T) {
		checkLinearTime(t, "unclosed ~~", false, repeated("~~a "))
	})
	t.Run("unclosed $", func(t *testing.T) {
		checkLinearTime(t, "unclosed $", false, repeated("$a "))
	})
	t.Run("unclosed $$", func(t *testing.T) {
		checkLinearTime(t, "unclosed $$", false, repeated("$$a\n"))
	})
	t.Run("unclosed backslash-paren", func(t *testing.T) {
		checkLinearTime(t, "unclosed \\(", false, repeated(`\(a `))
	})
	t.Run("backtick runs of different lengths, none closed", func(t *testing.T) {
		checkLinearTime(t, "backtick runs", false, func(n int) string {
			// the input is the sum of the run lengths, about runs²/2
			runs := int(math.Sqrt(float64(2 * n)))
			var b strings.Builder
			for i := 1; i <= runs; i++ {
				b.WriteString(strings.Repeat("`", i))
				b.WriteString("a ")
			}
			return b.String()
		})
	})
	t.Run("the same fixtures across lines", func(t *testing.T) {
		checkLinearTime(t, "unclosed ~~ on lines", false, repeated("~~a\n"))
		checkLinearTime(t, "unclosed \\( on lines", false, repeated("\\(a\n"))
	})
}

func TestMarkdownLinkBounds(t *testing.T) {
	t.Run("100,000 [x] with no definitions", func(t *testing.T) {
		checkLinearTime(t, "[x] undefined", false, func(n int) string { return strings.Repeat("[x]", n/3) })
	})
	t.Run("2,000 definitions and 2,000 uses, the first 1,000 resolving", func(t *testing.T) {
		// m definitions, then m uses of the same labels, in about 16m bytes
		of := func(m int) string {
			var b strings.Builder
			for i := 0; i < m; i++ {
				fmt.Fprintf(&b, "[d%d]: u\n", i)
			}
			b.WriteString("\n")
			for i := 0; i < m; i++ {
				fmt.Fprintf(&b, "[d%d] ", i)
			}
			return b.String()
		}
		out := RenderMarkdown(of(2000), 80, false)
		if resolved := strings.Count(out, "\x1b[4mu\x1b[0m"); resolved != 1000 || !strings.Contains(out, " [d1999]") {
			t.Fatalf("%d labels resolve, want the first 1,000 and no other", resolved)
		}
		checkLinearTime(t, "definitions and uses", false, func(n int) string { return of(n / 16) })
	})
	t.Run("unfinished links", func(t *testing.T) {
		checkLinearTime(t, "[a](", false, func(n int) string { return strings.Repeat("[a](", n/4) })
		checkLinearTime(t, "[a](b (", false, func(n int) string { return strings.Repeat(`[a](b (`, n/7) })
		checkLinearTime(t, "[a][", false, func(n int) string { return strings.Repeat("[a][", n/4) })
	})
	t.Run("unclosed <", func(t *testing.T) {
		checkLinearTime(t, "<a:", false, func(n int) string { return strings.Repeat("<a:b", n/4) })
	})
}
