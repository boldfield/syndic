package tools

import (
	"fmt"

	"github.com/boldfield/syndic/internal/journal"
)

// MaxFixedTextBytes bounds every fixed text the engine answers a call with in
// place of an outcome (v18 delta section 3): it is the bound on a replacement
// and on the engine's own answers, and the size a reservation prices.
const MaxFixedTextBytes = 256

// ErrCodeContextLimit is the code of a result refused because the allowance,
// and not tools.max_result_bytes, set the limit it was over.
const ErrCodeContextLimit = "context_limit"

// TooLargeText is the fixed text of a result over a configured limit.
func TooLargeText(limit int) string {
	return fmt.Sprintf("the result is over the result limit of %d bytes", limit)
}

// ContextLimitText is the fixed text of a result over an allowance-set limit;
// size is the result's size as the tool can state it.
func ContextLimitText(size string, limit int) string {
	return fmt.Sprintf("the result is %s and the allowance is %d bytes", size, limit)
}

// FitResult compares the outcome a tool made with the call's limit before it
// is recorded. An outcome within the limit is returned unchanged. One over it
// is replaced by a fixed text of at most MaxFixedTextBytes: context_limit
// where the allowance set the limit, and otherwise too_large. size states the
// outcome's size for the context_limit text; empty means the size the tool
// stated in res.Oversize, and failing that the outcome's length in bytes. A
// tool's own too_large error carries Oversize, so under an allowance it is
// replaced by context_limit although the error itself is short. The
// replacement is not itself compared with the limit.
func FitResult(lim CallLimit, res Result, size string) Result {
	limit := lim.Effective()
	over := len(res.Content) > limit
	if !over && (!lim.FromAllowance || res.Oversize == "") {
		return res
	}
	if lim.FromAllowance {
		if size == "" {
			size = res.Oversize
		}
		if size == "" {
			size = fmt.Sprintf("%d bytes", len(res.Content))
		}
		return Result{Content: []byte(ContextLimitText(size, limit)), ErrorCode: ErrCodeContextLimit}
	}
	return Result{Content: []byte(TooLargeText(limit)), ErrorCode: ErrCodeTooLarge}
}

// FitStatus is FitResult for an outcome journaled with a status: a
// replacement is an error's whatever the status was.
func FitStatus(lim CallLimit, res Result, status, size string) (Result, string) {
	fitted := FitResult(lim, res, size)
	if fitted.ErrorCode != res.ErrorCode {
		status = journal.ToolCallError
	}
	return fitted, status
}

// BashRefusalText is the fixed text of a bash call whose allowance is below
// the whole rendering bound of the output it asks for (v18 delta section 3,
// rule 2); outputBytes is the bound in effect.
func BashRefusalText(outputBytes, allowance int) string {
	return fmt.Sprintf("the command's output may be %d bytes and the allowance is %d; the command was not run; ask for less with max_output_bytes", outputBytes, allowance)
}

// StagingRefusalText is the fixed text of a staging call whose acknowledgement
// is over an allowance-set limit (v18 delta section 3, rule 3).
func StagingRefusalText(ackBytes, limit int) string {
	return fmt.Sprintf("the acknowledgement is %d bytes and the allowance is %d; nothing was staged", ackBytes, limit)
}

// FitAcknowledgement compares the acknowledgement a staging call has
// determined, as it will be rendered, with the call's limit before anything is
// staged. It returns false with a nil result when the acknowledgement fits.
// Otherwise the result is the fixed refusal: context_limit where the allowance
// set the limit and too_large where the configured limit did. It is delivered
// whatever the limit is and is not itself compared with it.
func FitAcknowledgement(lim CallLimit, ack []byte) (Result, bool) {
	limit := lim.Effective()
	if len(ack) <= limit {
		return Result{}, false
	}
	if lim.FromAllowance {
		return Result{Content: []byte(StagingRefusalText(len(ack), limit)), ErrorCode: ErrCodeContextLimit}, true
	}
	return Result{Content: []byte(TooLargeText(limit)), ErrorCode: ErrCodeTooLarge}, true
}

// stagingRefusal carries FitAcknowledgement's refusal out of a staging
// transaction, which it rolls back.
type stagingRefusal struct{ res Result }

func (*stagingRefusal) Error() string { return "acknowledgement over the limit; nothing was staged" }
