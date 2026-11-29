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

// leastRenderTime is the least of boundsRuns renders of in at 80 columns. The
// collector is run before each render and held off during it, so a collection
// is never counted against the input that happened to trigger it.
func leastRenderTime(in string) time.Duration {
	defer debug.SetGCPercent(debug.SetGCPercent(-1))
	least := time.Duration(math.MaxInt64)
	for i := 0; i < boundsRuns; i++ {
		runtime.GC()
		start := time.Now()
		RenderMarkdown(in, 80, false)
		least = min(least, time.Since(start))
	}
	return least
}

// checkLinearTime is the one helper for the bounds fixtures: it renders the
// input gen(n) and gen(2n), each as the least of several runs, at a size n
// where the smaller run takes at least 5 ms, and fails when the larger takes
// more than three times the smaller. gen takes the input's length in bytes
// (approximately), so doubling n doubles the input.
func checkLinearTime(t *testing.T, name string, gen func(n int) string) {
	t.Helper()
	n := 1 << 10
	var small time.Duration
	for ; n <= 1<<24; n *= 2 {
		if small = leastRenderTime(gen(n)); small >= boundsMinElapsed {
			break
		}
	}
	if small < boundsMinElapsed {
		t.Fatalf("%s: no input size up to %d bytes takes %v to render", name, n, boundsMinElapsed)
	}
	large := leastRenderTime(gen(2 * n))
	if float64(large) > boundsMaxGrowth*float64(small) {
		t.Errorf("%s: %d bytes took %v, %d bytes took %v (more than %vx)", name, n, small, 2*n, large, boundsMaxGrowth)
	}
}

func TestMarkdownContainerBounds(t *testing.T) {
	t.Run("nested quotes", func(t *testing.T) {
		checkLinearTime(t, "nested quotes", func(n int) string {
			return strings.Repeat(">", n) + " x"
		})
	})
	t.Run("list items each indented one more", func(t *testing.T) {
		checkLinearTime(t, "indented items", func(n int) string {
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
		checkLinearTime(t, "alternating", func(n int) string {
			return strings.Repeat("> - ", n/4) + "x"
		})
	})
}
