package engine

import (
	"testing"
	"time"
)

type fill byte

func (f fill) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = byte(f)
	}
	return len(p), nil
}

func TestBackoff(t *testing.T) {
	for _, tc := range []struct {
		n    int
		want time.Duration
	}{{1, time.Second}, {2, 2 * time.Second}, {3, 4 * time.Second}, {4, 5 * time.Second}, {80, 5 * time.Second}} {
		if got := backoff(time.Second, 5*time.Second, tc.n); got != tc.want {
			t.Errorf("backoff(n=%d) = %v, want %v", tc.n, got, tc.want)
		}
	}
}

// Jitter is never negative and at most a quarter of the delay, so a capped
// delay plus jitter exceeds the cap by at most a quarter.
func TestJitterBounds(t *testing.T) {
	const capped = 60 * time.Second
	if got := jitterOf(fill(0), capped); got != 0 {
		t.Errorf("minimum jitter = %v, want 0", got)
	}
	got := jitterOf(fill(0xff), capped)
	if got < 0 || got > capped/4 || got < capped/4-time.Millisecond {
		t.Errorf("maximum jitter = %v, want just under %v", got, capped/4)
	}
}
