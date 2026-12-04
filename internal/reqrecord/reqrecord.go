// Package reqrecord says what the counted bytes of a request are.
//
// A ledger records, for the content of each message of a request, which
// bytes belong to which class and which source. Fold reads a request and
// its ledger and returns the request's counted bytes by class, with a check
// that the classes add up to what admission counts.
//
// Admission never reads a ledger: the count admission uses is
// budget.PromptBytesFor, computed from the request alone. A ledger is
// evidence about that count and can be wrong without changing it.
package reqrecord

import (
	"math"
	"strings"

	"github.com/boldfield/syndic/internal/budget"
	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/transport"
)

// The fourteen classes, in the order of the design's class table.
const (
	ClassSystemText         = "system_text"
	ClassToolDefinitions    = "tool_definitions"
	ClassHistory            = "history"
	ClassCurrentInput       = "current_input"
	ClassAttachments        = "attachments"
	ClassToolCalls          = "tool_calls"
	ClassToolResults        = "tool_results"
	ClassCandidate          = "candidate"
	ClassCandidateDiffs     = "candidate_diffs"
	ClassReviewerFeedback   = "reviewer_feedback"
	ClassBlocks             = "blocks"
	ClassRepairMaterial     = "repair_material"
	ClassDeliberateMaterial = "deliberate_material"
	ClassInstructions       = "instructions"
)

// Classes lists the classes in the order of the design's class table.
var Classes = []string{
	ClassSystemText,
	ClassToolDefinitions,
	ClassHistory,
	ClassCurrentInput,
	ClassAttachments,
	ClassToolCalls,
	ClassToolResults,
	ClassCandidate,
	ClassCandidateDiffs,
	ClassReviewerFeedback,
	ClassBlocks,
	ClassRepairMaterial,
	ClassDeliberateMaterial,
	ClassInstructions,
}

// The seventeen source kinds of the design's item table.
const (
	SourceHistoryTurn     = "history_turn"
	SourceAttachment      = "attachment"
	SourceToolCall        = "tool_call"
	SourceAssistantText   = "assistant_text"
	SourceToolResult      = "tool_result"
	SourceDiff            = "diff"
	SourceEffect          = "effect"
	SourceReviewerOutput  = "reviewer_output"
	SourceBlock           = "block"
	SourceProposal        = "proposal"
	SourceCritique        = "critique"
	SourceDisposition     = "disposition"
	SourceCandidate       = "candidate"
	SourceInput           = "input"
	SourceMalformedOutput = "malformed_output"
	SourceDefinitions     = "definitions"
	SourceGenerated       = "generated"
)

// Span attributes the bytes [Start, End) of one message's Content.
type Span struct {
	Class      string
	SourceKind string
	SourceID   string // "" where there is no journal row
	Appearance int    // 0, or a mark shared by the spans of one appearance of a unit that has no row
	Start, End int
}

// Ledger says what a request's counted bytes are.
type Ledger struct {
	// Content holds, for a message index, the spans of that message's Content.
	Content map[int][]Span
	// CallRows maps a provider call id to the id of the call's row in the
	// journal's tool_calls. A call that is not in the map has no row.
	CallRows map[string]string
}

// Text builds one message's content and its spans together.
type Text struct {
	buf   strings.Builder
	spans []Span
}

// Add appends text and records a span of the given class and source over
// exactly those bytes. Empty text records nothing.
func (t *Text) Add(class, sourceKind, sourceID, text string) {
	t.add(Span{Class: class, SourceKind: sourceKind, SourceID: sourceID}, text)
}

// AddUnit is Add for a unit with no journal row; appearance marks the spans
// of one appearance of it.
func (t *Text) AddUnit(class, sourceKind string, appearance int, text string) {
	t.add(Span{Class: class, SourceKind: sourceKind, Appearance: appearance}, text)
}

// System appends text the engine wrote.
func (t *Text) System(text string) {
	t.Add(ClassSystemText, SourceGenerated, "", text)
}

func (t *Text) add(span Span, text string) {
	if text == "" {
		return
	}
	span.Start = t.buf.Len()
	t.buf.WriteString(text)
	span.End = t.buf.Len()
	t.spans = append(t.spans, span)
}

// String returns the content built so far.
func (t *Text) String() string { return t.buf.String() }

// Spans returns the recorded spans in order.
func (t *Text) Spans() []Span { return append([]Span(nil), t.spans...) }

// ClassTotal is one class's counted bytes in a request.
type ClassTotal struct {
	Class string
	Bytes int
}

// Totals is what Fold returns.
type Totals struct {
	PromptBytes int          // budget.PromptBytesFor for the request
	Classes     []ClassTotal // classes with at least one byte, in the order of Classes
	Attribution string       // "exact" or "inexact"
	Difference  int          // the class bytes summed, less PromptBytes
}

const (
	attributionExact   = "exact"
	attributionInexact = "inexact"
)

// Fold attributes the counted bytes of a request to classes by its ledger.
// It never fails: whatever the ledger says, the result reports it through
// Attribution and Difference.
func Fold(dialect string, msgs []transport.Message, tools []transport.Tool, ledger *Ledger) Totals {
	bytesByClass := make(map[string]int, len(Classes))
	known := make(map[string]bool, len(Classes))
	for _, c := range Classes {
		known[c] = true
	}
	add := func(class string, n int) {
		if n > 0 {
			bytesByClass[class] = addSat(bytesByClass[class], n)
		}
	}
	encodable := true

	if ledger != nil {
		for i, spans := range ledger.Content {
			if i < 0 || i >= len(msgs) {
				continue
			}
			size := len(msgs[i].Content)
			for _, s := range spans {
				if !known[s.Class] {
					continue
				}
				start, end := max(s.Start, 0), min(s.End, size)
				if end > start {
					add(s.Class, end-start)
				}
			}
		}
	}

	for _, msg := range msgs {
		switch msg.Role {
		case "tool":
			add(ClassToolCalls, len(msg.ToolCallID))
		case "assistant":
			enc, ok := budget.EncodedCalls(dialect, msg.ToolCalls)
			if !ok {
				encodable = false
				continue
			}
			if dialect == config.DialectResponsesV1 {
				for _, each := range enc.Each {
					add(ClassToolCalls, len(each))
				}
			} else {
				add(ClassToolCalls, len(enc.Array))
			}
		}
	}

	if encoded, ok := budget.EncodedTools(dialect, tools); ok {
		add(ClassToolDefinitions, len(encoded))
	} else {
		encodable = false
	}

	totals := Totals{PromptBytes: budget.PromptBytesFor(dialect, msgs, tools)}
	sum := 0
	for _, c := range Classes {
		if n := bytesByClass[c]; n > 0 {
			totals.Classes = append(totals.Classes, ClassTotal{Class: c, Bytes: n})
			sum = addSat(sum, n)
		}
	}
	totals.Difference = sum - totals.PromptBytes
	totals.Attribution = attributionInexact
	if encodable && totals.Difference == 0 {
		totals.Attribution = attributionExact
	}
	return totals
}

// addSat adds two non-negative ints, saturating at math.MaxInt.
func addSat(a, b int) int {
	if a > math.MaxInt-b {
		return math.MaxInt
	}
	return a + b
}
