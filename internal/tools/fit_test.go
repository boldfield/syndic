package tools

import (
	"math"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/journal"
)

func TestFitResultWithinLimitIsUnchanged(t *testing.T) {
	for _, lim := range []CallLimit{{Bytes: 5}, {Bytes: 5, FromAllowance: true}} {
		in := Result{Content: []byte("12345")}
		if got := FitResult(lim, in, ""); string(got.Content) != "12345" || got.ErrorCode != "" {
			t.Fatalf("%+v: got %q %q", lim, got.Content, got.ErrorCode)
		}
		in = Result{Content: []byte("oops"), ErrorCode: ErrCodeNotFound}
		if got := FitResult(lim, in, ""); string(got.Content) != "oops" || got.ErrorCode != ErrCodeNotFound {
			t.Fatalf("%+v: error: got %q %q", lim, got.Content, got.ErrorCode)
		}
	}
}

func TestFitResultOverConfiguredLimitIsTooLarge(t *testing.T) {
	for _, in := range []Result{
		{Content: []byte(strings.Repeat("x", 101))},
		{Content: []byte(strings.Repeat("x", 101)), ErrorCode: ErrCodeNotFound},
	} {
		got := FitResult(CallLimit{Bytes: 100}, in, "")
		if got.ErrorCode != ErrCodeTooLarge || string(got.Content) != "the result is over the result limit of 100 bytes" {
			t.Fatalf("got %q %q", got.Content, got.ErrorCode)
		}
	}
}

func TestFitResultOverAllowanceIsContextLimit(t *testing.T) {
	in := Result{Content: []byte(strings.Repeat("x", 101))}
	got := FitResult(CallLimit{Bytes: 100, FromAllowance: true}, in, "")
	if got.ErrorCode != ErrCodeContextLimit || string(got.Content) != "the result is 101 bytes and the allowance is 100 bytes" {
		t.Fatalf("got %q %q", got.Content, got.ErrorCode)
	}
	got = FitResult(CallLimit{Bytes: 100, FromAllowance: true}, in, "at least 101 bytes")
	if string(got.Content) != "the result is at least 101 bytes and the allowance is 100 bytes" {
		t.Fatalf("got %q", got.Content)
	}
}

func TestFitResultReplacementAtTinyLimitIsNotCompared(t *testing.T) {
	for _, n := range []int{1, 100, 255, 256} {
		got := FitResult(CallLimit{Bytes: n}, Result{Content: []byte(strings.Repeat("x", n+1))}, "")
		if got.ErrorCode != ErrCodeTooLarge || len(got.Content) > MaxFixedTextBytes {
			t.Fatalf("limit %d: got %q %q", n, got.Content, got.ErrorCode)
		}
	}
}

func TestFixedTextsFitTheirBoundWithNineteenDigits(t *testing.T) {
	n := math.MaxInt64 // nineteen digits
	if len(TooLargeText(n)) > MaxFixedTextBytes {
		t.Fatalf("too_large text is %d bytes", len(TooLargeText(n)))
	}
	if len(StagingRefusalText(n, n)) > MaxFixedTextBytes {
		t.Fatalf("staging refusal text is %d bytes", len(StagingRefusalText(n, n)))
	}
	for _, size := range []string{"%d bytes", "at least %d bytes", "more than %d bytes"} {
		text := ContextLimitText(strings.Replace(size, "%d", "9223372036854775807", 1), n)
		if len(text) > MaxFixedTextBytes {
			t.Fatalf("context_limit text for %q is %d bytes", size, len(text))
		}
	}
}

func TestReadFileRefusedForSizeKeepsItsObservation(t *testing.T) {
	f := newReadFixture(t, map[string]string{"big.txt": strings.Repeat("x", 50)}, 8)
	if res, _ := f.read(map[string]any{"path": "big.txt"}); res.ErrorCode != ErrCodeTooLarge {
		t.Fatalf("got %q %s", res.ErrorCode, res.Content)
	}
	if _, ok := f.observed()["big.txt"]; !ok {
		t.Fatalf("observations = %v", f.observed())
	}
}

func TestReadFileSizeErrorEchoingALongPathIsReplaced(t *testing.T) {
	name := strings.Repeat("d", 150) + ".txt"
	f := newReadFixture(t, map[string]string{name: strings.Repeat("x", 500)}, 100)
	res, tc := f.read(map[string]any{"path": name})
	if res.ErrorCode != ErrCodeTooLarge || string(res.Content) != TooLargeText(100) {
		t.Fatalf("got %q %s", res.Content, res.ErrorCode)
	}
	f.journaled(res, tc)
	checkLimitMembers(t, tc, 100, journal.LimitSourceConfigured)
}

func TestOrdinaryResultsAtTinyLimits(t *testing.T) {
	for _, n := range []int{1, 100, 255, 256} {
		f := newReadFixture(t, map[string]string{"in.txt": "x", "out.txt": strings.Repeat("x", n+1)}, n)
		res, tc := f.read(map[string]any{"path": "in.txt"})
		if res.ErrorCode != "" || string(res.Content) != "x" {
			t.Fatalf("limit %d within: got %q %s", n, res.Content, res.ErrorCode)
		}
		checkLimitMembers(t, tc, int64(n), journal.LimitSourceConfigured)
		res, tc = f.read(map[string]any{"path": "out.txt"})
		if res.ErrorCode != ErrCodeTooLarge || len(res.Content) > MaxFixedTextBytes {
			t.Fatalf("limit %d over: got %q %s", n, res.Content, res.ErrorCode)
		}
		f.journaled(res, tc)
		checkLimitMembers(t, tc, int64(n), journal.LimitSourceConfigured)
	}
}
