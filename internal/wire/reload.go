package wire

// RequestReload ends the run and starts a new one in the same process (v12
// delta, section 3).
const RequestReload = "reload"

// ReloadRequest is the body of a reload. Force ends an open turn incomplete
// and a terminal delivery in flight instead of refusing busy.
type ReloadRequest struct {
	Force bool `json:"force,omitempty"`
}

// ReloadAcceptedReply is the reply of an admitted reload: the run that is
// ending, the identifier the next run will carry, and the roster file hash the
// check printed.
type ReloadAcceptedReply struct {
	RunID            string `json:"run_id"`
	ReloadID         string `json:"reload_id"`
	RosterFileSHA256 string `json:"roster_file_sha256"`
}

// The error codes of a refused reload.
const (
	// ErrorCodeRosterInvalid carries the check's refusal lines in refusals.
	ErrorCodeRosterInvalid = "roster_invalid"
	// ErrorCodeReloadUnavailable carries one of the ReloadDetail words in
	// detail.
	ErrorCodeReloadUnavailable = "reload_unavailable"
)

// The detail words of a reload_unavailable error.
const (
	ReloadDetailNoExecutable      = "no_executable"
	ReloadDetailCheckNotStarted   = "check_not_started"
	ReloadDetailCheckTimeout      = "check_timeout"
	ReloadDetailCheckOutput       = "check_output"
	ReloadDetailCheckError        = "check_error"
	ReloadDetailExecutableChanged = "executable_changed"
)

// The detail words of a busy error that a reload gives.
const (
	BusyDetailReload   = "reload"
	BusyDetailApply    = "apply"
	BusyDetailDelivery = "delivery"
)
