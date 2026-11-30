package tui

import (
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

// leastRenderTime is the least of boundsRuns renders of in at 80 columns, and
// the length of what the render drew. The collector is run before each render
// and held off during it, so a collection is never counted against the input
// that happened to trigger it.
func leastRenderTime(in string) (time.Duration, int) {
	defer debug.SetGCPercent(debug.SetGCPercent(-1))
	least := time.Duration(math.MaxInt64)
	drawn := 0
	for i := 0; i < boundsRuns; i++ {
		runtime.GC()
		start := time.Now()
		out := RenderMarkdown(in, 80, false)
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
	n := 1 << 10
	var small time.Duration
	var smallDrawn int
	for ; n <= 1<<24; n *= 2 {
		if small, smallDrawn = leastRenderTime(gen(n)); small >= boundsMinElapsed {
			break
		}
	}
	if small < boundsMinElapsed {
		t.Fatalf("%s: no input size up to %d bytes takes %v to render", name, n, boundsMinElapsed)
	}
	large, largeDrawn := leastRenderTime(gen(2 * n))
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
