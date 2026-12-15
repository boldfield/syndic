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
	"crypto/sha256"
	"encoding/hex"
	"hash"
	"io"
	"math"
	"sort"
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

// Item is one item of a request.
type Item struct {
	Class          string
	SourceKind     string
	SourceID       string // "" where there is none
	Bytes          int
	RenderedSHA256 string // 64 lower-case hexadecimal characters
}

// ClassTotal is one class's counted bytes in a request.
type ClassTotal struct {
	Class string
	Bytes int
	Items int // the number of items of the class
}

// Totals is what Fold returns.
type Totals struct {
	PromptBytes int          // budget.PromptBytesFor for the request
	Classes     []ClassTotal // classes with at least one byte, in the order of Classes
	Items       []Item       // the request's items in request order; an item's ordinal is its index plus one
	Attribution string       // "exact" or "inexact"
	Difference  int          // the class bytes summed, less PromptBytes
}

const (
	attributionExact   = "exact"
	attributionInexact = "inexact"
)

// itemKey says which item a run of counted bytes belongs to. unique is
// non-zero for a run that is an item by itself.
type itemKey struct {
	class, kind, id string
	appearance      int
	unique          int
}

// itemState accumulates one item while the request is read in order.
type itemState struct {
	item Item
	hash hash.Hash
}

// folder reads a request in order, run by run.
type folder struct {
	known  map[string]bool
	states map[itemKey]*itemState
	order  []*itemState
	unique int
}

// put attributes the next counted bytes, in request order, to a key.
func (f *folder) put(key itemKey, data string) {
	if data == "" {
		return
	}
	st := f.states[key]
	if st == nil {
		st = &itemState{
			item: Item{Class: key.class, SourceKind: key.kind, SourceID: key.id},
			hash: sha256.New(),
		}
		f.states[key] = st
		f.order = append(f.order, st)
	}
	st.item.Bytes = addSat(st.item.Bytes, len(data))
	_, _ = io.WriteString(st.hash, data)
}

// alone attributes bytes to an item of their own.
func (f *folder) alone(class, kind string, data string) {
	f.unique++
	f.put(itemKey{class: class, kind: kind, unique: f.unique}, data)
}

// span attributes one span's bytes of content, clamped to it.
func (f *folder) span(s Span, content string) {
	if !f.known[s.Class] {
		return
	}
	start, end := max(s.Start, 0), min(s.End, len(content))
	if end <= start {
		return
	}
	key := itemKey{class: s.Class, kind: s.SourceKind}
	switch {
	case s.SourceID != "":
		key.id = s.SourceID
	case s.SourceKind == SourceGenerated || s.SourceKind == SourceDefinitions:
	case s.Appearance != 0:
		key.appearance = s.Appearance
	default:
		f.unique++
		key.unique = f.unique
	}
	f.put(key, content[start:end])
}

// Fold attributes the counted bytes of a request to classes by its ledger,
// and divides them into items. It never fails: whatever the ledger says, the
// result reports it through Attribution and Difference.
func Fold(dialect string, msgs []transport.Message, tools []transport.Tool, ledger *Ledger) Totals {
	f := &folder{
		known:  make(map[string]bool, len(Classes)),
		states: map[itemKey]*itemState{},
	}
	for _, c := range Classes {
		f.known[c] = true
	}
	encodable := true
	rowOf := func(callID string) string {
		if ledger == nil {
			return ""
		}
		return ledger.CallRows[callID]
	}
	// callRun attributes the bytes that count one call: to its row's item,
	// or to an item of their own where it has no row.
	callRun := func(callID, data string) {
		if row := rowOf(callID); row != "" {
			f.put(itemKey{class: ClassToolCalls, kind: SourceToolCall, id: row}, data)
		} else {
			f.alone(ClassToolCalls, SourceToolCall, data)
		}
	}

	for i, msg := range msgs {
		if msg.Role == "tool" {
			callRun(msg.ToolCallID, msg.ToolCallID)
		}
		if ledger != nil {
			spans := append([]Span(nil), ledger.Content[i]...)
			sort.SliceStable(spans, func(a, b int) bool { return spans[a].Start < spans[b].Start })
			for _, s := range spans {
				f.span(s, msg.Content)
			}
		}
		if msg.Role != "assistant" {
			continue
		}
		enc, ok := budget.EncodedCalls(dialect, msg.ToolCalls)
		if !ok {
			encodable = false
			continue
		}
		chat := dialect != config.DialectResponsesV1 && dialect != config.DialectAnthropicMessagesV1 && len(msg.ToolCalls) > 0
		generated := itemKey{class: ClassToolCalls, kind: SourceGenerated}
		if chat {
			f.put(generated, "[")
		}
		for j, each := range enc.Each {
			if chat && j > 0 {
				f.put(generated, ",")
			}
			callRun(msg.ToolCalls[j].ID, string(each))
		}
		if chat {
			f.put(generated, "]")
		}
	}

	if encoded, ok := budget.EncodedTools(dialect, tools); ok {
		f.put(itemKey{class: ClassToolDefinitions, kind: SourceDefinitions}, string(encoded))
	} else {
		encodable = false
	}

	totals := Totals{PromptBytes: budget.PromptBytesFor(dialect, msgs, tools)}
	bytesByClass := make(map[string]int, len(Classes))
	itemsByClass := make(map[string]int, len(Classes))
	for _, st := range f.order {
		st.item.RenderedSHA256 = hex.EncodeToString(st.hash.Sum(nil))
		totals.Items = append(totals.Items, st.item)
		bytesByClass[st.item.Class] = addSat(bytesByClass[st.item.Class], st.item.Bytes)
		itemsByClass[st.item.Class]++
	}
	sum := 0
	for _, c := range Classes {
		if n := bytesByClass[c]; n > 0 {
			totals.Classes = append(totals.Classes, ClassTotal{Class: c, Bytes: n, Items: itemsByClass[c]})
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
