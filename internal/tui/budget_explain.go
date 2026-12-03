package tui

import (
	"fmt"
	"strings"

	"github.com/boldfield/syndic/internal/wire"
)

// turnToolResults is what the UI recorded of a turn's tool results: how many,
// and the sum of their byte lengths.
type turnToolResults struct {
	Count int
	Bytes int64
	// Seen is whether this client saw the turn's own submission, so that the
	// absence of tool calls is knowledge and not a gap from attaching late.
	Seen bool
}

// toolResultsOf counts the results the UI has recorded for turnID.
func toolResultsOf(s State, turnID string) turnToolResults {
	t := turnToolResults{Seen: s.Turns[turnID].SubmitSeq > 0}
	for _, c := range s.ToolCalls {
		if c.TurnID == turnID && c.Status != "" {
			t.Count++
			t.Bytes += c.ByteLen
		}
	}
	return t
}

// budgetExplanation says which budget refused a dispatch and what raises it,
// for a turn whose reason begins "budget:". The figures come from the budget
// event when this process saw it for the turn, else from the turn record; a
// figure not known is left out of the sentence. The text is raw: the caller
// draws it as safe text.
func budgetExplanation(turnID, reason string, notice *BudgetNotice, rec *wire.BudgetRecord, tools turnToolResults) string {
	seen := notice != nil && notice.TurnID == turnID
	positive := func(n *int64) *int64 {
		if n == nil || *n <= 0 {
			return nil
		}
		return n
	}
	first := func(ns ...*int64) *int64 {
		for _, n := range ns {
			if n = positive(n); n != nil {
				return n
			}
		}
		return nil
	}
	// The engine sets Admission (the request's need) for budget:context. Its
	// Estimated for budget:turn includes the refused reservation, which the
	// record never holds, so the turn's used figure comes only from the record's
	// Charged and the line reads the same live and after a restart.
	var admitted, noticeLimit *int64
	if seen {
		admitted = notice.Admitted
		if notice.Limit > 0 {
			noticeLimit = &notice.Limit
		}
	}
	var charged, recLimit *int64
	if rec != nil {
		charged, recLimit = rec.Charged, rec.Limit
	}

	switch {
	case reason == "budget:turn":
		used := first(charged)
		limit := first(noticeLimit, recLimit)
		s := "the turn's token budget was reached"
		if used != nil && limit != nil {
			s += fmt.Sprintf(": %d of %d tokens", *used, *limit)
		} else if limit != nil {
			s += fmt.Sprintf(": the limit is %d tokens", *limit)
		} else if used != nil {
			s += fmt.Sprintf(": %d tokens used", *used)
		}
		return s + ". Raise turn_max_estimated_tokens under [budgets] in the roster and restart syndicd."
	case strings.HasPrefix(reason, "budget:context:"):
		participant := strings.TrimPrefix(reason, "budget:context:")
		// The record holds no context figures, only the turn's.
		needed, limit := first(admitted), first(noticeLimit)
		s := "the request to " + participant + " did not fit its context"
		if needed != nil && limit != nil {
			s += fmt.Sprintf(": %d of %d tokens", *needed, *limit)
		} else if limit != nil {
			s += fmt.Sprintf(": its context is %d tokens", *limit)
		} else if needed != nil {
			s += fmt.Sprintf(": it needed %d tokens", *needed)
		}
		if tools.Count > 0 {
			results := "tool results"
			if tools.Count == 1 {
				results = "tool result"
			}
			return s + fmt.Sprintf(". The request held %d %s totalling %s. Ask again with a narrower request (the failed turn's tool results are not carried into later turns), lower max_calls_per_turn or max_result_bytes under [tools] in the roster, or use a participant with a larger context.",
				tools.Count, results, formatResultSize(tools.Bytes))
		}
		s += ". The conversation's history filled the request. Use /trim <turn> to start the history later, start a new conversation with /new, or use a participant with a larger context."
		if !tools.Seen {
			// This client attached after the turn began, so it holds no tool
			// calls for it and cannot say whether it made any.
			s += " Tool results, if the turn made any, are not known to this client."
		}
		return s
	}
	return ""
}

// formatResultSize prints a byte count in KB or MB.
func formatResultSize(n int64) string {
	if n < 1<<20 {
		return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
	}
	return formatAttachmentSize(n)
}
