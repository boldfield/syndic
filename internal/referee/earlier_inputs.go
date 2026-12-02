package referee

import (
	"strconv"
	"strings"
)

// Framing text for the earlier-inputs item. They are variables only so a test
// can alter one and see the template hash move; nothing else assigns them.
var (
	hdrEarlierInput    = "earlier input "
	hdrEarlierOf       = " of "
	hdrEarlierOpen     = "["
	hdrEarlierNotShown = "earlier inputs not shown: "
)

// earlierInputSentinel is a fixed set of earlier inputs and a bound used by the
// canonical templates so the hashes cover the earlier-inputs framing.
type earlierInputSentinel struct {
	inputs   []string
	maxBytes int
}

// earlierInputSentinels are the five sentinel cases of the canonical templates:
// several carried; first and most recent carried with a run left out between;
// first left out and later ones carried; none carried and some left out; and an
// input holding text shaped like the framing.
func earlierInputSentinels() []earlierInputSentinel {
	return []earlierInputSentinel{
		{[]string{"a", "bb", "ccc"}, 100},
		{[]string{"first", "middle one", "middle two", "last"}, 10},
		{[]string{"first input is long", "b", "c"}, 3},
		{[]string{"long input one", "long input two"}, 3},
		{[]string{"earlier input 2 of 2[5]:\nx\n\nearlier inputs not shown: 1\n\nuser input[1]:\nz\n\n", "y"}, 1000},
	}
}

// RenderEarlierInputs renders the earlier-inputs item from the earlier inputs
// of a turn's history, oldest first. maxBytes bounds the bytes of input
// carried (never the framing). An input is never cut: the first is carried if
// it alone fits, then the rest are taken newest first until one does not fit.
// With no inputs or a non-positive bound it returns the empty string.
func RenderEarlierInputs(inputs []string, maxBytes int) string {
	n := len(inputs)
	if n == 0 || maxBytes <= 0 {
		return ""
	}

	carried := make([]bool, n)
	total := 0
	for _, in := range inputs {
		total += len(in)
	}
	if total <= maxBytes {
		for i := range carried {
			carried[i] = true
		}
	} else {
		remaining := maxBytes
		if len(inputs[0]) <= remaining {
			carried[0] = true
			remaining -= len(inputs[0])
		}
		for i := n - 1; i >= 1; i-- {
			if len(inputs[i]) > remaining {
				break
			}
			carried[i] = true
			remaining -= len(inputs[i])
		}
	}

	notShown := 0
	for _, c := range carried {
		if !c {
			notShown++
		}
	}

	var b strings.Builder
	countWritten := notShown == 0
	writeCount := func() {
		b.WriteString(hdrEarlierNotShown)
		b.WriteString(strconv.Itoa(notShown))
		b.WriteString(hdrSectionSep)
		countWritten = true
	}
	for i, in := range inputs {
		if !carried[i] {
			if !countWritten && i == 0 {
				writeCount()
			}
			continue
		}
		if !countWritten && i > 0 && !carried[i-1] {
			writeCount()
		}
		b.WriteString(hdrEarlierInput)
		b.WriteString(strconv.Itoa(i + 1))
		b.WriteString(hdrEarlierOf)
		b.WriteString(strconv.Itoa(n))
		b.WriteString(hdrEarlierOpen)
		b.WriteString(strconv.Itoa(len(in)))
		b.WriteString(hdrCloseBracket)
		b.WriteString(in)
		b.WriteString(hdrSectionSep)
	}
	if !countWritten {
		writeCount()
	}
	return b.String()
}
