package mcp

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"
)

// maxSummaryBytes bounds the summary of an index line.
const maxSummaryBytes = 160

// DeferredTool is one tool offered by index: its place, the operator's class
// ("read" or "effect") and its pinned definition bytes (v13 delta, section 3).
type DeferredTool struct {
	Server     string
	Tool       string
	Class      string
	Definition []byte
}

// IndexLines builds the index's lines from pins, one per tool, sorted bytewise
// by server and then tool, each `<server>/<tool> <class>: <summary>`, joined by
// line feeds. scrub, when not nil, is applied to each description before it is
// cut to a summary, so no part of a value that straddles the cut survives.
func IndexLines(tools []DeferredTool, scrub *ScrubList) ([]string, error) {
	sorted := make([]DeferredTool, len(tools))
	copy(sorted, tools)
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].Server != sorted[j].Server {
			return sorted[i].Server < sorted[j].Server
		}
		return sorted[i].Tool < sorted[j].Tool
	})
	lines := make([]string, 0, len(sorted))
	for i, t := range sorted {
		if err := validateTool(Tool{Server: t.Server, Tool: t.Tool}); err != nil {
			return nil, err
		}
		if t.Class != "read" && t.Class != "effect" {
			return nil, fmt.Errorf("mcp: class %q of tool %q of server %q is neither read nor effect", t.Class, t.Tool, t.Server)
		}
		if i > 0 && sorted[i-1].Server == t.Server && sorted[i-1].Tool == t.Tool {
			return nil, fmt.Errorf("mcp: tool %q of server %q is listed twice", t.Tool, t.Server)
		}
		summary, err := Summary(t.Definition, scrub)
		if err != nil {
			return nil, fmt.Errorf("mcp: tool %q of server %q: %w", t.Tool, t.Server, err)
		}
		lines = append(lines, t.Server+"/"+t.Tool+" "+t.Class+": "+summary)
	}
	return lines, nil
}

// Summary derives an index summary from a pinned definition: the decoded
// description, scrubbed, up to its first line feed, with every byte below 0x20
// and 0x7F replaced by a space, cut to at most 160 bytes at a character
// boundary. An empty description gives an empty summary.
func Summary(definition []byte, scrub *ScrubList) (string, error) {
	var d struct {
		Description string `json:"description"`
	}
	if err := json.Unmarshal(definition, &d); err != nil {
		return "", fmt.Errorf("definition: %w", err)
	}
	desc := d.Description
	if scrub != nil {
		desc, _ = scrub.Scrub(desc)
	}
	if i := strings.IndexByte(desc, '\n'); i >= 0 {
		desc = desc[:i]
	}
	b := []byte(desc)
	for i, c := range b {
		if c < 0x20 || c == 0x7F {
			b[i] = ' '
		}
	}
	if len(b) > maxSummaryBytes {
		n := maxSummaryBytes
		for n > 0 && !utf8.RuneStart(b[n]) {
			n--
		}
		b = b[:n]
	}
	return string(b), nil
}
