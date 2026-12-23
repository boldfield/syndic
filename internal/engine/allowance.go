package engine

import (
	"fmt"
	"math"
	"strings"

	"github.com/boldfield/syndic/internal/budget"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/tools"
	"github.com/boldfield/syndic/internal/transport"
)

// Names of the carriers of a tool result (v18 delta, section 2).
const (
	carrierNext         = "next"
	carrierRepair       = "repair"
	carrierReview       = "review"
	carrierReviewRepair = "review_repair"
)

const (
	// resultReservation is the content bytes a call to run is priced at when
	// its slot is not yet filled: the bound on every fixed text.
	resultReservation = 256
	// allowanceLineBytes is what the allowance line of a caller's next
	// request is priced at, as a message of its own.
	allowanceLineBytes = 96
	// hypotheticalNameBytes is the length of the name and the provider call id
	// of the residual's hypothetical call.
	hypotheticalNameBytes = 64
)

// allowanceCarrier is a request a tool result will be added to. render builds
// it, with the builder that will build the real one, from the outcome that
// occupies each call's slot of the step in order and, for the residual, the
// outcome of one hypothetical further call.
type allowanceCarrier struct {
	participant string
	name        string
	pb          partBudget
	maxOut      int
	// reserve is the bytes of result content treated as already present in
	// the request: a reviewer's reserve (v18 delta, section 2).
	reserve int
	render  func(slots []toolCallOutcome, hypothetical *toolCallOutcome) ([]transport.Message, []transport.Tool, error)
}

// passes builds the request with the given slots and tests it as any request
// is: the admission of its messages and definitions, with its output bound,
// within the usable bound.
func (c allowanceCarrier) passes(slots []toolCallOutcome) bool {
	msgs, defs, err := c.render(slots, nil)
	if err != nil {
		return false
	}
	return budget.Fits(c.admit(msgs, defs), c.maxOut, c.pb.usable())
}

// admit is the admission of the request with the carrier's reserve counted as
// content already present.
func (c allowanceCarrier) admit(msgs []transport.Message, defs []transport.Tool) int {
	return budget.RequestAdmissionTokensPlusFor(c.pb.dialect, msgs, defs, c.reserve, c.pb.tokensPerByteMax, c.pb.overheads)
}

// reservedOutcome is the outcome that occupies the slot of a call not yet
// answered, with n bytes of content: of the statuses that can be delivered,
// the one whose framing renders longer.
func reservedOutcome(call journal.ToolCall, n int) toolCallOutcome {
	executed := toolCallOutcome{call: call, status: journal.ToolCallExecuted}
	refused := toolCallOutcome{call: call, status: journal.ToolCallError, errorCode: tools.ErrCodeContextLimit}
	o := executed
	if len(refused.status)+len(refused.errorCode) > len(executed.status) {
		o = refused
	}
	o.content = []byte(strings.Repeat("x", n))
	return o
}

// stepSlots are the slots of a step's calls: the first len(delivered) as
// delivered, the rest at their reservations.
func stepSlots(calls []journal.ToolCall, delivered []toolCallOutcome) []toolCallOutcome {
	slots := make([]toolCallOutcome, len(calls))
	for i, call := range calls {
		if i < len(delivered) {
			slots[i] = delivered[i]
		} else {
			slots[i] = reservedOutcome(call, resultReservation)
		}
	}
	return slots
}

// slotReach is the largest content length of the call at index in this
// carrier, with the earlier calls as delivered and the later ones at their
// reservations. index == len(calls) is the hypothetical call.
func (c allowanceCarrier) slotReach(slots []toolCallOutcome, hypothetical *toolCallOutcome, index int) (int, bool) {
	msgs, defs, err := c.render(slots, hypothetical)
	if err != nil {
		return 0, false
	}
	base := c.admit(msgs, defs)
	if !budget.Fits(base, c.maxOut, c.pb.usable()) {
		return 0, false
	}
	// The probed slot's message is the one that grows by a byte when the
	// slot's content does: a tool message, or the message that frames the
	// result as evidence.
	var grownSlots []toolCallOutcome
	var grownHypo *toolCallOutcome
	if hypothetical == nil {
		grownSlots = append([]toolCallOutcome(nil), slots...)
		grownSlots[index] = reservedOutcome(slots[index].call, resultReservation+1)
	} else {
		grownSlots = slots
		h := reservedOutcome(hypothetical.call, resultReservation+1)
		grownHypo = &h
	}
	grown, _, err := c.render(grownSlots, grownHypo)
	if err != nil || len(grown) != len(msgs) {
		return 0, false
	}
	at := -1
	for i := range msgs {
		if len(grown[i].Content) == len(msgs[i].Content)+1 {
			at = i
			break
		}
	}
	if at < 0 {
		if hypothetical == nil && isDescribeResult(slots[index].call.Name, slots[index].status, slots[index].errorCode) {
			// A describe is not evidence this carrier's reader is sent, so
			// its result is not bounded here.
			return math.MaxInt, true
		}
		return 0, false
	}
	msg := msgs[at]
	rate := c.pb.tokensPerByteMax
	// The bytes of the message, as budget.messageBytes counts them, saturated
	// as admission saturates them.
	size := satAdd(len(msg.Content), len(msg.ToolCallID))
	if at == firstUserIndex(msgs) {
		// The reserve rides in the first user message, so it rounds with it.
		size = satAdd(size, c.reserve)
	}
	// Admission sums non-negative terms saturating, so base is exact unless it
	// is math.MaxInt, and then every growth of the slot is math.MaxInt too.
	without := base - budget.TokensForBytes(size, rate)
	usable := c.pb.usable()
	fitsAt := func(n int) bool {
		at := satAdd(without, budget.TokensForBytes(satAdd(size, n-resultReservation), rate))
		return budget.Fits(at, c.maxOut, usable)
	}
	lo, hi := resultReservation, math.MaxInt
	if fitsAt(hi) {
		return hi, true
	}
	for lo+1 < hi {
		mid := lo + (hi-lo)/2
		if fitsAt(mid) {
			lo = mid
		} else {
			hi = mid
		}
	}
	return lo, true
}

// allowance is the largest number of bytes L of result content, at most
// maxResultBytes, that the call at index may have with every carrier passing:
// its slot holds max(L, resultReservation) bytes, the calls before it are as
// delivered and the calls after it are at their reservations. The second
// result is whether the reservation itself fits every carrier.
func allowance(carriers []allowanceCarrier, calls []journal.ToolCall, delivered []toolCallOutcome, index, maxResultBytes int) (int, bool) {
	if index < 0 || index >= len(calls) || index > len(delivered) {
		panic(fmt.Sprintf("allowance: call %d of %d with %d delivered", index, len(calls), len(delivered)))
	}
	return allowanceIn(carriers, stepSlots(calls, delivered[:index]), index, maxResultBytes)
}

// allowanceIn is allowance over slots already laid out: the calls before index
// as delivered, the others as the caller prices them.
func allowanceIn(carriers []allowanceCarrier, slots []toolCallOutcome, index, maxResultBytes int) (int, bool) {
	limit := maxResultBytes
	for _, c := range carriers {
		reach, fits := c.slotReach(slots, nil, index)
		if !fits {
			return 0, false
		}
		limit = min(limit, reach)
	}
	return max(limit, 0), true
}

// hypotheticalCall is the call of the residual's hypothetical further
// exchange: a name and a provider call id of 64 letters x and arguments {}.
func hypotheticalCall() transport.ToolCall {
	name := strings.Repeat("x", hypotheticalNameBytes)
	return transport.ToolCall{ID: name, Type: "function", Function: transport.ToolCallFunction{Name: name, Arguments: "{}"}}
}

// residual is the largest content a hypothetical further exchange could hold
// with every carrier passing, after all the step's results as delivered. It
// is not held to tools.max_result_bytes, and is 0 when the reservation does
// not fit.
func residual(carriers []allowanceCarrier, delivered []toolCallOutcome) int {
	hc := hypotheticalCall()
	hypo := reservedOutcome(journal.ToolCall{Name: hc.Function.Name, ProviderCallID: hc.ID}, resultReservation)
	limit := math.MaxInt
	for _, c := range carriers {
		reach, fits := c.slotReach(delivered, &hypo, len(delivered))
		if !fits {
			return 0
		}
		limit = min(limit, reach)
	}
	return limit
}

// authorNextCarrier is the author's own next request: the request the step
// answered, the step's assistant message and one tool message per slot, the
// limit statement counted as present, and the allowance line as a user
// message of its own, with the author's definitions and output bound.
func (e *Engine) authorNextCarrier(pb partBudget, participant string, req transport.CompleteRequest, res transport.CompleteResult, defs []transport.Tool, maxOut int) allowanceCarrier {
	return e.loopNextCarrier(pb, participant, req, res, defs, maxOut, func(statement bool) []transport.Message {
		line := transport.Message{Role: "user", Content: allowanceLine()}
		if statement {
			return []transport.Message{{Role: "user", Content: toolLimitStatement}, line}
		}
		return []transport.Message{line}
	})
}

// allowanceLinePrefix begins every allowance line.
const allowanceLinePrefix = "allowance: about "

// allowanceLineFor is the line that tells a caller how much room is left:
// the residual rounded down to a multiple of 1,024.
func allowanceLineFor(residual int) string {
	return fmt.Sprintf("%s%d bytes of further tool results in total", allowanceLinePrefix, residual/1024*1024)
}

// allowanceLine is the allowance line as priced: allowanceLineBytes of text.
func allowanceLine() string { return strings.Repeat("x", allowanceLineBytes) }

// loopNextCarrier is a caller's own next request in its loop: the request the
// step answered, the step's assistant message and one tool message per slot,
// then what closing returns, which is what that role's continuation adds to
// the tool messages. closing(true) is the last request, with the statement of
// section 4 counted as present; closing(false) is the request the
// hypothetical exchange extends, which carries the step's own line only.
func (e *Engine) loopNextCarrier(pb partBudget, participant string, req transport.CompleteRequest, res transport.CompleteResult, defs []transport.Tool, maxOut int, closing func(statement bool) []transport.Message) allowanceCarrier {
	return allowanceCarrier{
		participant: participant,
		name:        carrierNext,
		pb:          pb,
		maxOut:      maxOut,
		render: func(slots []toolCallOutcome, hypothetical *toolCallOutcome) ([]transport.Message, []transport.Tool, error) {
			// Rendering draws no randomness from the engine: the delimiter is
			// derived from the content, and is 32 characters whichever it is.
			texts := make([]string, 0, len(slots)+1)
			for _, s := range slots {
				texts = append(texts, string(s.content))
			}
			if hypothetical != nil {
				texts = append(texts, string(hypothetical.content))
			}
			rnd := standInReader(standInDelimiter(nil, texts...))
			msgs, _, err := toolStepMessagesFrom(rnd, req, res, toolStepOutcome{results: slots}, false)
			if err != nil {
				return nil, nil, err
			}
			if hypothetical != nil {
				// The statement follows the last exchange only; the step's own
				// allowance line stays in the request the exchange extends.
				msgs = append(msgs, closing(false)...)
				msgs, _, err = toolStepMessagesFrom(rnd, transport.CompleteRequest{Messages: msgs}, transport.CompleteResult{ToolCalls: []transport.ToolCall{hypotheticalCall()}}, toolStepOutcome{results: []toolCallOutcome{*hypothetical}}, false)
				if err != nil {
					return nil, nil, err
				}
			}
			msgs = append(msgs, closing(true)...)
			return msgs, defs, nil
		},
	}
}

// firstUserIndex is the index of the first user message, which carries the
// reserve in admit, or -1.
func firstUserIndex(msgs []transport.Message) int {
	for i, m := range msgs {
		if m.Role == "user" {
			return i
		}
	}
	return -1
}

// refusal is the budget:context refusal of the carrier's request with slots in
// place, as a dispatch that does not fit is refused, naming its participant.
func (c allowanceCarrier) refusal(slots []toolCallOutcome) *budgetRefusal {
	r := &budgetRefusal{kind: budgetContext, participant: c.participant, limit: c.pb.usable()}
	if msgs, defs, err := c.render(slots, nil); err == nil {
		r.admission = satAdd(c.admit(msgs, defs), c.maxOut)
	}
	return r
}
