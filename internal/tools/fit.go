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
// outcome's size for the context_limit text; empty means its length in bytes.
// The replacement is not itself compared with the limit.
func FitResult(lim CallLimit, res Result, size string) Result {
	limit := lim.Effective()
	if len(res.Content) <= limit {
		return res
	}
	if lim.FromAllowance {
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
