package instructions

import (
	"io"
	"os"

	"golang.org/x/sys/unix"
)

// Reasons ReadFile reports besides the text tests' (v15 section 3).
const (
	ReasonNotRegular = "not_regular"
	ReasonTooLarge   = "too_large"
	ReasonUnreadable = "unreadable"
)

// ReadResult is what ReadFile found. Reason is "" when the bytes were read;
// otherwise it is one of the Reason constants and Data is nil.
type ReadResult struct {
	Data   []byte
	Reason string
	// Empty is true when the file holds zero bytes.
	Empty bool
	// Links is the file's link count, taken from the descriptor. It is zero
	// when the descriptor could not be examined.
	Links uint64
}

// ReadFile reads an already opened file: it checks on the descriptor that the
// file is regular, then reads at most maxBytes+1 bytes, trusting no size
// reported beforehand. A file that yields more than maxBytes is too_large,
// however it grew. A maxBytes outside the valid range is a caller error the
// roster check refuses earlier; it is reported as unreadable here only so the
// function never reads unbounded. It does not apply the text tests; see CheckText.
func ReadFile(f *os.File, maxBytes int64) ReadResult {
	if !ValidMaxBytes(maxBytes) {
		return ReadResult{Reason: ReasonUnreadable}
	}
	var st unix.Stat_t
	if err := unix.Fstat(int(f.Fd()), &st); err != nil {
		return ReadResult{Reason: ReasonUnreadable}
	}
	res := ReadResult{Links: uint64(st.Nlink)}
	if st.Mode&unix.S_IFMT != unix.S_IFREG {
		res.Reason = ReasonNotRegular
		return res
	}
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		res.Reason = ReasonUnreadable
		return res
	}
	if int64(len(data)) > maxBytes {
		res.Reason = ReasonTooLarge
		return res
	}
	if len(data) == 0 {
		res.Empty = true
	}
	res.Data = data
	return res
}
