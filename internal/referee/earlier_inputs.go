package referee

import (
	"strconv"
	"strings"
)

// Framing constants for the earlier-inputs item.
const (
	hdrEarlierInput    = "earlier input "
	hdrEarlierOf       = " of "
	hdrEarlierOpen     = "["
	hdrEarlierNotShown = "earlier inputs not shown: "
)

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
