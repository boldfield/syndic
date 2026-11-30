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

// leastRenderTime is the least of boundsRuns renders of in at width columns, and
// the length of what the render drew. The collector is run before each render
// and held off during it, so a collection is never counted against the input
// that happened to trigger it.
func leastRenderTime(in string, width int) (time.Duration, int) {
	defer debug.SetGCPercent(debug.SetGCPercent(-1))
	least := time.Duration(math.MaxInt64)
	drawn := 0
	for i := 0; i < boundsRuns; i++ {
		runtime.GC()
		start := time.Now()
		out := RenderMarkdown(in, width, false)
		least = min(least, time.Since(start))
		drawn = len(out)
	}
	return least, drawn
}

// checkLinearTime is the one helper for the bounds fixtures: it renders the
// input gen(n) and gen(2n), each as the least of several runs, at a size n
// where the smaller run takes at least 5 ms, and fails when the larger takes
// more than three times the smaller. gen takes the input's length in bytes
// (approximately), so doubling n doubles the input.
//
// byOutput is for the fixtures the addendum says render in time proportional
// to what they draw: the allowance is then scaled the same way by the growth
// of the drawn output, when that grows faster than the input.
func checkLinearTime(t *testing.T, name string, byOutput bool, gen func(n int) string) {
	t.Helper()
	checkLinearTimeAt(t, name, byOutput, func(n int) (string, int) { return gen(n), 80 })
}

// checkLinearTimeAt is checkLinearTime for a fixture whose terminal width
// depends on its size: gen returns the input and the width to render it at.
func checkLinearTimeAt(t *testing.T, name string, byOutput bool, gen func(n int) (string, int)) {
	t.Helper()
	least := func(n int) (time.Duration, int) {
		in, width := gen(n)
		return leastRenderTime(in, width)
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
		t.Fatalf("%s: no input size up to %d bytes takes %v to render", name, n, boundsMinElapsed)
	}
	large, largeDrawn := least(2 * n)
	limit := boundsMaxGrowth
	if byOutput && smallDrawn > 0 {
		limit = boundsMaxGrowth / 2 * max(2, float64(largeDrawn)/float64(smallDrawn))
	}
	if float64(large) > limit*float64(small) {
		t.Errorf("%s: %d bytes took %v, %d bytes took %v (more than %.2fx)", name, n, small, 2*n, large, limit)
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
