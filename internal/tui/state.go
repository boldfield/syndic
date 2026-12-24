package tui

import (
	"encoding/json"
	"time"

	"github.com/boldfield/syndic/internal/wire"
)

// ConnectionState is where the socket connection stands.
type ConnectionState string

const (
	ConnStateConnecting   ConnectionState = "connecting"
	ConnStateConnected    ConnectionState = "connected"
	ConnStateReconnecting ConnectionState = "reconnecting"
)

// RunInfo holds information about the current engine run.
type RunInfo struct {
	ID            string
	RosterPath    string
	RosterHash    string
	ManifestHash  string
	ProvisionalDL bool
	RosterChanged bool
	DefaultPreset string
}

// ParticipantInfo holds participant state from status replies.
type ParticipantInfo struct {
	ID                       string
	Model                    string
	ReportedModel            string
	Identity                 string
	State                    string
	Detail                   string
	Pool                     string
	EligibleRoles            []string
	ProbeObservedAt          *time.Time
	ContextBound             *int64
	OutputBound              *int64
	BytesPerToken            *float64
	BytesPerTokenSource      string
	ContextSource            string
	EligibleRequiredReviewer string
	Estimate                 string
	DeclaredBilling          string
	SpendingControl          string
	FailingStep              string
	ServerStatus             string
	RetryCommand             string
	ProbeAtStart             bool
	AcceptUnknownTruncation  bool
	InDefaultPreset          bool
	// WebOff is why the web tools are not offered to the participant.
	WebOff string
	// MCPByIndex is, per preset, the deferred servers the participant holds a
	// tool of (wire.Participant.MCPByIndex).
	MCPByIndex []wire.MCPByIndex
	// WebFile is true when a preset gives the participant web while some role
	// of that preset holds read or write, and that web is offered: the
	// engine reports only a live exposure (wire.Participant.WebFile).
	WebFile bool
	// FetchedPages is the line the engine says of fetched pages beside WebFile.
	FetchedPages string
	// SearchOff is why web_search is not offered to the participant.
	SearchOff string
	// Endpoint is the participant's endpoint, as the roster names it.
	Endpoint string
	// Health is the row that is not healthy, the endpoint's when both are
	// (v10 delta, section 9); nil when the participant is healthy.
	Health *wire.ParticipantHealth
	// Cooling is the cooldown the participant is under; nil when none.
	Cooling *wire.ParticipantCooling
}

// ProbeSubjectInfo holds information about a probe target that isn't a participant.
type ProbeSubjectInfo struct {
	Kind                string
	Identity            string
	Endpoint            string
	Model               string
	State               string
	Detail              string
	ProbeObservedAt     *time.Time
	ProbeAtStart        bool
	FailingStep         string
	ServerStatus        string
	RetryCommand        string
	ReportedModel       string
	ContextBound        *int64
	OutputBound         *int64
	BytesPerToken       *float64
	BytesPerTokenSource string
}

// TurnInfo holds information about the current turn.
type TurnInfo struct {
	ID              string
	State           string
	Preset          string
	Phase           string // a deliberate turn's phase: propose, critique, integrate or review
	QuickProfile    *string
	ModeOverride    bool // true if /mode set the preset for this turn
	SubmittedAt     time.Time
	SubmitSeq       int64         // journal seq of turn_submitted; orders turns submitted within one second
	TurnDeadline    *time.Time    // submit time plus DeadlineDur
	DeadlineDur     time.Duration // the configured turn deadline
	EstimatedTokens int64
	LimitTokens     int64
	Author          string
	AuthorState     string
	Reviewers       []string
	ReviewerStates  map[string]string
	TerminalReason  *string
	CandidateHash   *string
	PhaseAtCancel   *string
	Round           int                     // revisions started so far: the larger of eventRounds and recordRound
	MaxRounds       int                     // the round limit the turn runs with; 0 when not known or the turn has no loop
	InputRef        string                  // content ref of what the user typed, once the record says
	ContextFrom     string                  // first earlier turn the turn's history included, once the record says
	ChangeSet       *wire.ChangeSetRecord   // the turn's frozen change set, once the record says
	EffectsState    string                  // the turn's effect set's state, once the record says
	Effects         []wire.EffectResult     // the turn's staged effects in order, once the record says
	Budget          *wire.BudgetRecord      // the turn record's budget figures, once the record says
	Attachments     []wire.AttachmentRecord // the attachments the engine admitted, once the record says
	WebFileAllowed  bool                    // the record states web and file content were combined
	RetryOf         string                  // the turn this one retries, from turn_submitted or the record
	AuthorTools     *wire.AuthorTools       // the author's tool account for the latest round, from the event or the record, the later replacing the earlier
	Selection       *wire.ModeSelection     // how a selected turn's preset was chosen, from mode_selected or the record; nil for any other turn
	// Sandbox is the turn's recorded sandbox state from the submit's reply or
	// the turn reply: "none", "unknown", or empty for a turn recorded required
	// and for one the TUI has not seen a reply for (v26 delta, section 4).
	Sandbox string
	// OptOutNotApplied says the reply that admitted the turn carried
	// opt_out_not_applied: the roster did not permit the conversation's stored
	// opt-out at that admission. It is a fact of the admission and of nothing later.
	OptOutNotApplied bool

	// The two round sources each count from the turn's start, so Round takes
	// the larger rather than adding them: a record fetched between replayed
	// events must not count a revision twice.
	eventRounds     int   // transitions into revision_dispatched applied (the engine repeats the state for each tool step of a revision)
	lastRevisionSeq int64 // seq of the last revision_dispatched applied; a resent frame is not counted again
	recordRound     int   // the latest turn record's round count
}

// AttemptInfo holds information about one attempt.
type AttemptInfo struct {
	ID                  string
	TurnID              string
	Participant         string
	Phase               string
	Epoch               int64
	Deadline            time.Time
	MaxOutputTokens     int64
	EstimatedTokens     int64
	Status              string
	TransportStatus     string
	RepairOf            *string
	EstimatedPromptText string
	ReportedPrompt      *int64
	ReportedCompletion  *int64
	ScrubCount          int
	VerdictClass        string // validation status of the verdict recorded for it
	VerdictParsed       bool
	// RetryN is the retry the attempt waits for, from its last attempt_wait,
	// and RetryUntil the time that wait ends (the frame's time plus
	// delay_ms). RetryN is 0 when the attempt waits for none.
	RetryN     int
	RetryUntil time.Time
}

// VerdictInfo is one recorded verdict: its classification and whether its
// value parsed.
type VerdictInfo struct {
	ID        string
	AttemptID string
	Parsed    bool
	Class     string
	// Participant is the reviewer that gave the verdict, as verdict_evidence
	// names it. ResultIDs are the tool results it received before giving it.
	Participant string
	ResultIDs   []string
}

// BlockInfo holds information about a block.
type BlockInfo struct {
	ID       string
	Severity string
	State    string
}

// MessageInfo holds information about a message.
type MessageInfo struct {
	ID      string
	TurnID  string
	Phase   string
	Sender  string
	SHA256  string
	ByteLen int64
}

// ReloadState is the reload the TUI observes (v12 delta, section 6): from a
// reload_accepted reply or an engine_stopping event carrying a reload_id until
// an engine answers hello with that id and state started, or a started hello
// of another run shows some other start.
type ReloadState struct {
	// ID is the reload_id being observed.
	ID string
	// OldRun is the run that is ending. A started hello without the id from
	// another run is some other start; from this run it is the old engine
	// still stopping.
	OldRun string
	// Probing is set while the latest hello carried the id and state probing.
	Probing bool
	// Unconfirmed is set when no engine has answered hello for 15 seconds
	// since the connection was lost; the next answer clears it.
	Unconfirmed bool
}

// BudgetNotice holds the last budget event.
type BudgetNotice struct {
	Kind        string
	TurnID      string
	Participant *string
	Admitted    *int64
	Estimated   *int64
	Reported    *int64
	Limit       int64
	Charged     int64
}

// State holds what the UI knows about the engine.
type State struct {
	Hello       wire.HelloReply
	Status      *wire.StatusReply
	CurrentTurn string
	// UnsandboxedTurn is the open turn of the open conversation when it is
	// recorded none, else empty; the app sets it before a tab is drawn (v26
	// delta, section 7).
	UnsandboxedTurn string
	// StreamTurn is the turn the event stream is on: the last turn a decoded
	// event named before that turn's attempts, in the chat's scope or not. It is
	// not CurrentTurn, which is what the chat shows as open and which a submit
	// reply sets ahead of a replay still delivering older turns. Attempt and
	// tool events carry no turn id, so an attempt belongs to the stream's turn.
	// Only event frames set it; it clears when that turn goes terminal.
	StreamTurn          string
	LastSeq             int64
	ConnState           ConnectionState
	Reload              *ReloadState // the reload being observed, or nil
	TurnState           map[string]string
	Run                 RunInfo
	Participants        map[string]ParticipantInfo
	ProbeSubjects       map[string]ProbeSubjectInfo
	Pools               map[string]wire.Pool
	OrphanedHolds       []wire.Hold
	QuickProfiles       map[string]wire.QuickProfile
	Turns               map[string]TurnInfo
	Attempts            map[string]AttemptInfo
	Blocks              map[string]BlockInfo
	Verdicts            map[string]VerdictInfo
	Messages            map[string]MessageInfo
	LastBudgetNotice    *BudgetNotice
	LastBudgetExceeded  *struct{ Estimated, Reported int64 }
	LastBudgetExhausted *struct{ Charged, Limit int64 }
	UnapprovedProfile   *string
	NextPreset          string     // set by /mode: the preset of the next submit only
	QuickInvalid        string     // "quick: invalid <path>" when the project file cannot be used
	ModeSubmissionID    string     // submission id of the last submit that carried a /mode preset
	Auto                AutoChoice // whether this process asked for selection; the roster's default holds until it does

	// RoundLimit is the limit this process sends with a submit, when it set one.
	RoundLimit *int

	// ContextFrom is the turn /trim set as the start of the context later
	// submits see, sent as their context_from_turn; earlier turns of the chat
	// are not in context. Empty when this process set none, in which case
	// the newest turn record's trim point holds.
	ContextFrom string

	// Scope limits which turns the chat shows to the open conversation's. It
	// is nil when the app was not started on a conversation.
	Scope *TurnScope
	// TurnConversation is the conversation each turn belongs to, as far as
	// turn_submitted events and submit replies say. It names the conversation
	// of a running turn the chat no longer shows.
	TurnConversation map[string]string

	// ToolCalls are the tool calls the turns made, by call id, as events and
	// evidence pages report them. ResultCall maps a result id to its call.
	ToolCalls  map[string]ToolCallInfo
	ResultCall map[string]string

	// ProviderNames are the names each participant was offered MCP tools
	// under, by participant, one mapping per turn in the order they came.
	ProviderNames map[string][]providerMapping
}

// withTurnConversation records that the turn belongs to the conversation,
// without mutating m.
func withTurnConversation(m map[string]string, turnID, conversationID string) map[string]string {
	if turnID == "" || conversationID == "" || m[turnID] == conversationID {
		return m
	}
	out := copyMap(m)
	out[turnID] = conversationID
	return out
}

// TurnScope is the set of turns that belong to the open conversation.
type TurnScope struct {
	ConversationID string          // empty until the first submit creates the conversation
	Turns          map[string]bool // turn ids in the conversation
	Submissions    map[string]bool // submission ids this process sent
	Order          []string        // turn ids, oldest first, as far as they are known
}

// add puts a turn into the scope, once.
func (sc *TurnScope) add(turnID string) {
	if sc.Turns[turnID] {
		return
	}
	sc.Turns[turnID] = true
	sc.Order = append(sc.Order, turnID)
}

// maxRounds is the round limit a new turn runs with: the one this process
// sends, else the roster's default.
func (s State) maxRounds() int {
	switch {
	case s.RoundLimit != nil:
		return *s.RoundLimit
	case s.Status != nil:
		return s.Status.Revision.Default
	}
	return 0
}

// inScope reports whether the chat may show the turn.
func (s State) inScope(turnID string) bool {
	return s.Scope == nil || s.Scope.Turns[turnID]
}

// NewState returns a fresh State.
func NewState() State {
	return State{
		TurnState:     make(map[string]string),
		Participants:  make(map[string]ParticipantInfo),
		ProbeSubjects: make(map[string]ProbeSubjectInfo),
		Pools:         make(map[string]wire.Pool),
		QuickProfiles: make(map[string]wire.QuickProfile),
		Turns:         make(map[string]TurnInfo),
		Attempts:      make(map[string]AttemptInfo),
		Blocks:        make(map[string]BlockInfo),
		Verdicts:      make(map[string]VerdictInfo),
		Messages:      make(map[string]MessageInfo),
		ToolCalls:     make(map[string]ToolCallInfo),
		ResultCall:    make(map[string]string),
	}
}

// apply folds one event frame into the state and returns the result. It is a
// pure function that tolerates unknown event kinds and unknown members. It does
// not call time.Now() and does not mutate shared input maps.
func apply(s State, f wire.Frame) State {
	if f.Seq > s.LastSeq {
		s.LastSeq = f.Seq
	}

	frameTime, _ := time.Parse(time.RFC3339, f.At)

	switch f.Kind {
	case wire.EventKindEngineStarted:
		var body wire.EvEngineStarted
		if json.Unmarshal(f.Body, &body) == nil {
			s.Run.ID = body.RunID
			s.Run.ManifestHash = body.ManifestHash
			s.Run.RosterHash = body.RosterHash
		}
	case wire.EventKindEngineStopping:
		// Engine stopping; no state update needed from this event alone.

	case wire.EventKindTurnSubmitted:
		var body wire.EvTurnSubmitted
		if json.Unmarshal(f.Body, &body) == nil {
			s.StreamTurn = body.TurnID
			s = setTurnState(s, body.TurnID, "submitted")
			s.TurnConversation = withTurnConversation(s.TurnConversation, body.TurnID, body.ConversationID)
			if sc := s.Scope; sc != nil && ((sc.ConversationID != "" && body.ConversationID == sc.ConversationID) || sc.Submissions[body.SubmissionID]) {
				sc.add(body.TurnID)
			}
			if s.inScope(body.TurnID) {
				s.CurrentTurn = body.TurnID
			}
			turns := copyMap(s.Turns)
			// A selected turn was created when it began selecting: its time
			// and its selection record carry over to the turn it becomes.
			submittedAt := frameTime
			var selection *wire.ModeSelection
			// The submit's reply can be handled before this event: what it
			// said of the turn's sandbox stays on the record it replaces.
			var sandbox string
			var optOutNotApplied bool
			if prior, ok := turns[body.TurnID]; ok {
				selection = prior.Selection
				sandbox, optOutNotApplied = prior.Sandbox, prior.OptOutNotApplied
				if prior.State == wire.StateSelecting && !prior.SubmittedAt.IsZero() {
					submittedAt = prior.SubmittedAt
				}
			}
			turns[body.TurnID] = TurnInfo{
				ID:               body.TurnID,
				State:            "submitted",
				Preset:           body.Preset,
				QuickProfile:     body.QuickProfile,
				ModeOverride:     s.ModeSubmissionID != "" && s.ModeSubmissionID == body.SubmissionID,
				Selection:        selection,
				Sandbox:          sandbox,
				OptOutNotApplied: optOutNotApplied,
				SubmittedAt:      submittedAt,
				SubmitSeq:        f.Seq,
				RetryOf:          body.RetryOf,
				EstimatedTokens:  body.EstimatedTokens,
				ReviewerStates:   make(map[string]string),
				MaxRounds:        s.maxRounds(),
			}
			s.Turns = turns
		}

	case wire.EventKindTurnState:
		var body wire.EvTurnState
		if json.Unmarshal(f.Body, &body) == nil {
			s.StreamTurn = body.TurnID
			s = setTurnState(s, body.TurnID, body.State)
			turns := copyMap(s.Turns)
			if _, ok := turns[body.TurnID]; !ok && body.State == wire.StateSelecting {
				// A selecting turn has no turn_submitted yet and no preset.
				turns[body.TurnID] = TurnInfo{ID: body.TurnID, State: body.State, SubmittedAt: frameTime, ReviewerStates: make(map[string]string)}
			}
			if ti, ok := turns[body.TurnID]; ok {
				prior := ti.State
				ti.State = body.State
				if body.State == "revision_dispatched" && f.Seq > ti.lastRevisionSeq {
					// The engine repeats the state after each tool step of a
					// revision; only the transition into it starts a round.
					if prior != "revision_dispatched" {
						ti.eventRounds++
					}
					ti.lastRevisionSeq = f.Seq
					ti.Round = max(ti.eventRounds, ti.recordRound)
				}
				if body.Reason != nil {
					ti.TerminalReason = body.Reason
				}
				turns[body.TurnID] = ti
			}
			s.Turns = turns
		}

	case wire.EventKindModeSelected:
		var body wire.EvModeSelected
		if json.Unmarshal(f.Body, &body) == nil {
			turns := copyMap(s.Turns)
			ti, ok := turns[body.TurnID]
			if !ok {
				ti = TurnInfo{ID: body.TurnID, State: wire.StateSelecting, SubmittedAt: frameTime, ReviewerStates: make(map[string]string)}
			}
			selection := body.ModeSelection
			ti.Selection = &selection
			turns[body.TurnID] = ti
			s.Turns = turns
		}

	case wire.EventKindParticipantState:
		var body wire.EvParticipantState
		if json.Unmarshal(f.Body, &body) == nil {
			participants := copyMap(s.Participants)
			if pi, ok := participants[body.Participant]; ok {
				pi.State = body.State
				if body.Detail != nil {
					pi.Detail = *body.Detail
				}
				participants[body.Participant] = pi
			}
			s.Participants = participants

			// Update author/reviewer states in the current turn if this participant is involved
			if s.CurrentTurn != "" {
				turns := copyMap(s.Turns)
				if ti, ok := turns[s.CurrentTurn]; ok {
					if ti.Author == body.Participant {
						ti.AuthorState = body.State
					}
					if _, ok := ti.ReviewerStates[body.Participant]; ok {
						ti.ReviewerStates = copyMap(ti.ReviewerStates)
						ti.ReviewerStates[body.Participant] = body.State
					} else if body.State == "queued" && ti.Author != body.Participant {
						ti = withQueuedParticipant(ti, body.Participant)
					}
					turns[s.CurrentTurn] = ti
				}
				s.Turns = turns
			}
		}

	case wire.EventKindAttemptBegun:
		var body wire.EvAttemptBegun
		if json.Unmarshal(f.Body, &body) == nil {
			deadline, _ := time.Parse(time.RFC3339, body.Deadline)
			attemptTurn := s.StreamTurn
			if attemptTurn == "" {
				attemptTurn = s.CurrentTurn
			}
			attempts := copyMap(s.Attempts)
			attempts[body.AttemptID] = AttemptInfo{
				ID:              body.AttemptID,
				TurnID:          attemptTurn,
				Participant:     body.Participant,
				Phase:           body.Phase,
				Epoch:           body.Epoch,
				Deadline:        deadline,
				MaxOutputTokens: body.MaxOutputTokens,
				EstimatedTokens: body.EstimatedPromptTokens,
				Status:          "in_progress",
				RepairOf:        body.RepairOf,
			}
			s.Attempts = attempts

			// Update turn author/reviewers based on attempt phase
			if attemptTurn != "" {
				turns := copyMap(s.Turns)
				if ti, ok := turns[attemptTurn]; ok {
					// A deliberate turn's author attempt is its integration, which
					// names the author whatever a queued participant suggested.
					if body.Phase == "author" && (ti.Author == "" || ti.Phase != "" && ti.Author != body.Participant) {
						ti.Author = body.Participant
						if pi, ok := s.Participants[body.Participant]; ok {
							ti.AuthorState = pi.State
						}
					} else if body.Phase == "review" {
						if _, seen := ti.ReviewerStates[body.Participant]; !seen {
							ti.Reviewers = append(append([]string(nil), ti.Reviewers...), body.Participant)
							reviewerStates := copyMap(ti.ReviewerStates)
							if pi, ok := s.Participants[body.Participant]; ok {
								reviewerStates[body.Participant] = pi.State
							} else {
								reviewerStates[body.Participant] = ""
							}
							ti.ReviewerStates = reviewerStates
						}
					}
					turns[attemptTurn] = ti
				}
				s.Turns = turns
			}
		}

	case wire.EventKindAttemptCompleted:
		var body wire.EvAttemptCompleted
		if json.Unmarshal(f.Body, &body) == nil {
			attempts := copyMap(s.Attempts)
			if ai, ok := attempts[body.AttemptID]; ok {
				ai.Status = body.Status
				ai.TransportStatus = body.TransportStatus
				ai.RetryN, ai.RetryUntil = 0, time.Time{}
				ai.ScrubCount = body.ScrubCount
				if body.Usage != nil {
					ai.ReportedPrompt = body.Usage.PromptTokens
					ai.ReportedCompletion = body.Usage.CompletionTokens
				}
				attempts[body.AttemptID] = ai
			}
			s.Attempts = attempts
		}

	case wire.EventKindAttemptWait:
		var body wire.EvAttemptWait
		if json.Unmarshal(f.Body, &body) == nil {
			attempts := copyMap(s.Attempts)
			if ai, ok := attempts[body.AttemptID]; ok {
				// The wait ends delay_ms after the frame's time (v10 delta,
				// section 2). A frame with no usable time gives nothing to
				// count down from, so the attempt is left as it was.
				if at, err := time.Parse(time.RFC3339Nano, f.At); err == nil {
					ai.RetryN = body.N
					ai.RetryUntil = at.Add(time.Duration(body.DelayMs) * time.Millisecond)
					attempts[body.AttemptID] = ai
				}
			}
			s.Attempts = attempts
		}

	case wire.EventKindAttemptUnknown:
		var body wire.EvAttemptUnknown
		if json.Unmarshal(f.Body, &body) == nil {
			attempts := copyMap(s.Attempts)
			if ai, ok := attempts[body.AttemptID]; ok {
				ai.Status = "unknown"
				ai.RetryN, ai.RetryUntil = 0, time.Time{}
				attempts[body.AttemptID] = ai
			}
			s.Attempts = attempts
		}

	case wire.EventKindMessageAppended:
		var body wire.EvMessageAppended
		if json.Unmarshal(f.Body, &body) == nil {
			if body.TurnID != "" {
				s.StreamTurn = body.TurnID
			}
			messages := copyMap(s.Messages)
			messages[body.MsgID] = MessageInfo{
				ID:      body.MsgID,
				TurnID:  body.TurnID,
				Phase:   body.Phase,
				Sender:  body.Sender,
				SHA256:  body.SHA256,
				ByteLen: body.ByteLen,
			}
			s.Messages = messages
		}

	case wire.EventKindCandidateFrozen:
		var body wire.EvCandidateFrozen
		if json.Unmarshal(f.Body, &body) == nil {
			turns := copyMap(s.Turns)
			if ti, ok := turns[body.TurnID]; ok {
				ti.CandidateHash = &body.CandidateHash
				if ti.Phase != "" {
					ti.Phase = "review" // a deliberate turn's candidate is under review
				}
				turns[body.TurnID] = ti
			}
			s.Turns = turns
		}

	case wire.EventKindAuthorTools:
		s = applyAuthorTools(s, f.Body)

	case wire.EventKindBlockOpened:
		var body wire.EvBlockOpened
		if json.Unmarshal(f.Body, &body) == nil {
			blocks := copyMap(s.Blocks)
			blocks[body.BlockID] = BlockInfo{
				ID:       body.BlockID,
				Severity: body.Severity,
				State:    "open",
			}
			s.Blocks = blocks
		}

	case wire.EventKindBlockState:
		var body wire.EvBlockState
		if json.Unmarshal(f.Body, &body) == nil {
			blocks := copyMap(s.Blocks)
			if bi, ok := blocks[body.BlockID]; ok {
				bi.State = body.State
				blocks[body.BlockID] = bi
			}
			s.Blocks = blocks
		}

	case wire.EventKindBudget:
		var body wire.EvBudget
		if json.Unmarshal(f.Body, &body) == nil {
			s.LastBudgetNotice = &BudgetNotice{
				Kind:        body.Budget,
				TurnID:      body.TurnID,
				Participant: body.Participant,
				Admitted:    body.Admission,
				Estimated:   body.Estimated,
				Limit:       body.Limit,
			}
			if ti, ok := s.Turns[body.TurnID]; ok && body.Limit > 0 {
				turns := copyMap(s.Turns)
				ti.LimitTokens = body.Limit
				turns[body.TurnID] = ti
				s.Turns = turns
			}
		}

	case wire.EventKindBudgetEstimateExceeded:
		var body wire.EvBudgetEstimateExceeded
		if json.Unmarshal(f.Body, &body) == nil {
			s.LastBudgetExceeded = &struct{ Estimated, Reported int64 }{
				Estimated: body.Estimated,
				Reported:  body.Reported,
			}
		}

	case wire.EventKindBudgetExhausted:
		var body wire.EvBudgetExhausted
		if json.Unmarshal(f.Body, &body) == nil {
			s.LastBudgetExhausted = &struct{ Charged, Limit int64 }{
				Charged: body.Charged,
				Limit:   body.Limit,
			}
		}

	case wire.EventKindOverride:
		var body wire.EvOverride
		if json.Unmarshal(f.Body, &body) == nil {
			turns := copyMap(s.Turns)
			if ti, ok := turns[body.TurnID]; ok {
				ti.State = "overridden"
				reason := body.Reason
				ti.TerminalReason = &reason
				turns[body.TurnID] = ti
			}
			s.Turns = turns
		}

	case wire.EventKindDeadline:
		var body wire.EvDeadline
		if json.Unmarshal(f.Body, &body) == nil && body.Kind == "turn" && body.TurnID != "" {
			// Update turn deadline from the remaining milliseconds
			if s.CurrentTurn == body.TurnID {
				turns := copyMap(s.Turns)
				if ti, ok := turns[body.TurnID]; ok {
					deadline := frameTime.Add(time.Duration(body.RemainingMs) * time.Millisecond)
					ti.TurnDeadline = &deadline
					if !ti.SubmittedAt.IsZero() {
						ti.DeadlineDur = deadline.Sub(ti.SubmittedAt)
					}
					turns[body.TurnID] = ti
					s.Turns = turns
				}
			}
		}

	case wire.EventKindVerdictRecorded:
		var body wire.EvVerdictRecorded
		if json.Unmarshal(f.Body, &body) == nil {
			verdicts := copyMap(s.Verdicts)
			// verdict_evidence can arrive first; what it said is kept.
			vi := verdicts[body.VerdictID]
			vi.ID, vi.AttemptID, vi.Parsed, vi.Class = body.VerdictID, body.AttemptID, body.Parsed, body.ValidationStatus
			verdicts[body.VerdictID] = vi
			s.Verdicts = verdicts
			attempts := copyMap(s.Attempts)
			if ai, ok := attempts[body.AttemptID]; ok {
				ai.VerdictClass = body.ValidationStatus
				ai.VerdictParsed = body.Parsed
				attempts[body.AttemptID] = ai
			}
			s.Attempts = attempts
		}

	case wire.EventKindToolCallAccepted, wire.EventKindToolResult, wire.EventKindWebRefereeDecision,
		wire.EventKindRefereeDecision, wire.EventKindVerdictEvidence, wire.EventKindExecResult,
		wire.EventKindExecAbandoned, wire.EventKindExecContainmentUnverified,
		wire.EventKindMCPCall, wire.EventKindMCPResult, wire.EventKindMCPError, wire.EventKindMCPAbandoned,
		wire.EventKindToolCallResolved:
		s = applyEvidence(s, "", f.Seq, f.Kind, f.Body)

	case eventKindMCPProviderNames:
		s = withProviderNames(s, f.Seq, f.Body)

	case wire.EventKindProposalsDispatched, wire.EventKindCritiquesDispatched, wire.EventKindIntegrationDispatched:
		s = setDeliberatePhase(s, f.Body, map[string]string{
			wire.EventKindProposalsDispatched:   "propose",
			wire.EventKindCritiquesDispatched:   "critique",
			wire.EventKindIntegrationDispatched: "integrate",
		}[f.Kind])

	case wire.EventKindCapacity, wire.EventKindVerdictsDelivered,
		wire.EventKindProposalsComplete, wire.EventKindCritiquesComplete:
		// These events don't directly update state; they're informational.
	}

	return s
}

// copyMap creates a shallow copy of a map to avoid mutation.
func copyMap[K comparable, V any](m map[K]V) map[K]V {
	result := make(map[K]V, len(m))
	for k, v := range m {
		result[k] = v
	}
	return result
}

// withQueuedParticipant adds a participant the scheduler queued before its
// attempt began to the turn's roster, so the progress line marks it queued.
// The engine runs one turn at a time, so a queued dispatch is the open
// turn's: its author while the turn is authoring, else one of its reviewers.
// A deliberate turn has no author before integration: a participant queued
// while proposing or critiquing is a proposer.
func withQueuedParticipant(ti TurnInfo, id string) TurnInfo {
	if ti.Phase == "propose" || ti.Phase == "critique" {
		return ti
	}
	switch ti.State {
	case "submitted", "author_dispatched":
		if ti.Author == "" {
			ti.Author = id
			ti.AuthorState = "queued"
		}
	case "candidate_frozen", "reviewers_dispatched":
		ti.Reviewers = append(append([]string(nil), ti.Reviewers...), id)
		ti.ReviewerStates = copyMap(ti.ReviewerStates)
		ti.ReviewerStates[id] = "queued"
	}
	return ti
}

// setDeliberatePhase records the phase a deliberate-turn event starts.
func setDeliberatePhase(s State, body json.RawMessage, phase string) State {
	var ev wire.EvDeliberation
	if json.Unmarshal(body, &ev) != nil {
		return s
	}
	turns := copyMap(s.Turns)
	if ti, ok := turns[ev.TurnID]; ok {
		ti.Phase = phase
		// Before integration there is no author; one inferred from a queued
		// participant was a proposer, so the integrator replaces it.
		if !hasAuthorAttempt(s, ev.TurnID) {
			ti.Author, ti.AuthorState = "", ""
		}
		turns[ev.TurnID] = ti
		s.Turns = turns
	}
	return s
}

func setTurnState(s State, turnID, state string) State {
	ts := copyMap(s.TurnState)
	ts[turnID] = state
	s.TurnState = ts
	if isTerminalState(state) && s.CurrentTurn == turnID {
		s.CurrentTurn = ""
	}
	if isTerminalState(state) && s.StreamTurn == turnID {
		s.StreamTurn = ""
	}
	return s
}

func isTerminalState(state string) bool {
	switch state {
	case "approved", "solo_complete", "incomplete", "cancelled", "overridden":
		return true
	}
	return false
}

// MergeStatus merges a status reply into the state and returns the result.
// This is a pure function that creates new maps.
func MergeStatus(s State, status *wire.StatusReply) State {
	s.Status = status
	s.Run.RosterHash = status.RosterHash
	s.Run.RosterPath = status.RosterPath
	s.Run.RosterChanged = status.RosterFileChanged
	s.Run.ProvisionalDL = status.DeadlinesProvisional
	s.Run.DefaultPreset = status.DefaultPreset

	// Populate participants from status
	participants := copyMap(s.Participants)
	for _, p := range status.Participants {
		var obsAt *time.Time
		if p.ProbeObservedAt != nil {
			t, _ := time.Parse(time.RFC3339, *p.ProbeObservedAt)
			obsAt = &t
		}
		failingStep := ""
		if p.FailingStep != nil {
			failingStep = *p.FailingStep
		}
		serverStatus := ""
		if p.ServerStatus != nil {
			serverStatus = *p.ServerStatus
		}
		retryCommand := ""
		if p.RetryCommand != nil {
			retryCommand = *p.RetryCommand
		}
		webOff := ""
		if p.WebOff != nil {
			webOff = *p.WebOff
		}
		searchOff := ""
		if p.SearchOff != nil {
			searchOff = *p.SearchOff
		}
		participants[p.ID] = ParticipantInfo{
			ID:                       p.ID,
			Model:                    p.Model,
			ReportedModel:            p.ReportedModel,
			Identity:                 p.Identity,
			State:                    p.State,
			Detail:                   getDetail(p.Detail),
			Pool:                     p.Pool,
			EligibleRoles:            p.EligibleRoles,
			ProbeObservedAt:          obsAt,
			ContextBound:             p.ContextBound,
			OutputBound:              p.OutputBound,
			BytesPerToken:            p.BytesPerToken,
			BytesPerTokenSource:      p.BytesPerTokenSource,
			ContextSource:            p.ContextSource,
			EligibleRequiredReviewer: p.EligibleRequiredReviewer,
			Estimate:                 p.Estimate,
			DeclaredBilling:          p.DeclaredBilling,
			SpendingControl:          p.SpendingControl,
			FailingStep:              failingStep,
			ServerStatus:             serverStatus,
			RetryCommand:             retryCommand,
			ProbeAtStart:             p.ProbeAtStart,
			AcceptUnknownTruncation:  p.AcceptUnknownTruncation,
			InDefaultPreset:          p.InDefaultPreset,
			WebOff:                   webOff,
			MCPByIndex:               p.MCPByIndex,
			WebFile:                  p.WebFile,
			FetchedPages:             p.FetchedPages,
			SearchOff:                searchOff,
			Endpoint:                 p.Endpoint,
			Health:                   p.Health,
			Cooling:                  p.Cooling,
		}
	}
	s.Participants = participants

	// Populate probe subjects from status
	subjects := make(map[string]ProbeSubjectInfo, len(status.ProbeSubjects))
	for _, subj := range status.ProbeSubjects {
		var obsAt *time.Time
		if subj.ProbeObservedAt != nil {
			t, _ := time.Parse(time.RFC3339, *subj.ProbeObservedAt)
			obsAt = &t
		}
		detail := ""
		if subj.Detail != nil {
			detail = *subj.Detail
		}
		failingStep := ""
		if subj.FailingStep != nil {
			failingStep = *subj.FailingStep
		}
		serverStatus := ""
		if subj.ServerStatus != nil {
			serverStatus = *subj.ServerStatus
		}
		retryCommand := ""
		if subj.RetryCommand != nil {
			retryCommand = *subj.RetryCommand
		}
		key := subj.Kind + ":" + subj.Endpoint + ":" + subj.Model
		subjects[key] = ProbeSubjectInfo{
			Kind:                subj.Kind,
			Identity:            subj.Identity,
			Endpoint:            subj.Endpoint,
			Model:               subj.Model,
			State:               subj.State,
			Detail:              detail,
			ProbeObservedAt:     obsAt,
			ProbeAtStart:        subj.ProbeAtStart,
			FailingStep:         failingStep,
			ServerStatus:        serverStatus,
			RetryCommand:        retryCommand,
			ReportedModel:       subj.ReportedModel,
			ContextBound:        subj.ContextBound,
			OutputBound:         subj.OutputBound,
			BytesPerToken:       subj.BytesPerToken,
			BytesPerTokenSource: subj.BytesPerTokenSource,
		}
	}
	s.ProbeSubjects = subjects

	// The open turn's roles show their participant's state as of this reply.
	if ti, ok := s.Turns[s.CurrentTurn]; ok {
		turns := copyMap(s.Turns)
		if p, ok := participants[ti.Author]; ok && ti.Author != "" {
			ti.AuthorState = p.State
		}
		states := copyMap(ti.ReviewerStates)
		for id := range states {
			if p, ok := participants[id]; ok {
				states[id] = p.State
			}
		}
		ti.ReviewerStates = states
		turns[s.CurrentTurn] = ti
		s.Turns = turns
	}

	// Populate pools from status
	pools := make(map[string]wire.Pool)
	for _, pool := range status.Pools {
		pools[pool.Name] = pool
	}
	s.Pools = pools

	// Populate orphaned holds
	s.OrphanedHolds = status.OrphanedHolds

	// Populate quick profiles
	quickProfiles := make(map[string]wire.QuickProfile)
	for _, qp := range status.QuickProfiles {
		quickProfiles[qp.Name] = qp
	}
	s.QuickProfiles = quickProfiles

	return s
}

// MergeTurn merges a turn reply into the state and returns the result.
// This is a pure function. It also populates author and reviewers from attempts.
// The now parameter is used to calculate absolute deadlines from relative values.
func MergeTurn(s State, turnID string, turn *wire.TurnReply, now time.Time) State {
	turns := copyMap(s.Turns)
	ti, ok := turns[turnID]
	if !ok {
		ti = TurnInfo{ID: turnID}
	}

	// A terminal reply is the authoritative final record. A reply fetched
	// while the turn was open is a snapshot that events may already have
	// outrun, so it only supplies what events do not carry (limit, deadline)
	// and adds records the TUI does not know yet; it never overwrites.
	// An incomplete turn is overridden by an event; a reply read before the
	// override can arrive after it and must not reopen the turn as incomplete.
	final := isTerminalState(turn.State) && (ti.State != "overridden" || turn.State != "incomplete")
	if final {
		ti.State = turn.State
		ti.Preset = turn.Preset
		ti.QuickProfile = turn.QuickProfile
		ti.TerminalReason = turn.TerminalReason
		ti.CandidateHash = turn.CandidateHash
	} else {
		if ti.State == "" {
			ti.State = turn.State
		}
		if ti.Preset == "" {
			ti.Preset = turn.Preset
		}
		if ti.QuickProfile == nil {
			ti.QuickProfile = turn.QuickProfile
		}
		if ti.CandidateHash == nil {
			ti.CandidateHash = turn.CandidateHash
		}
	}
	// The reply's figure sums the attempts it holds, while turn_submitted
	// carries the whole-turn projection. A terminal reply is authoritative; an
	// open one only fills a missing estimate.
	// The turn record is where a reopened or reattached turn gets its round
	// count, limit and input; events only cover what this process watched.
	if turn.Phase != nil && (final || ti.Phase == "") {
		ti.Phase = *turn.Phase
	}
	// The turn reply is the authority for a turn's sandbox state at any time
	// (v26 delta, section 4): "none", "unknown", or omitted for required.
	ti.Sandbox = turn.Sandbox
	ti.recordRound = max(ti.recordRound, turn.Round)
	ti.Round = max(ti.eventRounds, ti.recordRound)
	switch {
	case turn.Mode == "solo":
		ti.MaxRounds = 0
	case turn.MaxRounds != nil:
		ti.MaxRounds = *turn.MaxRounds
	}
	if turn.InputRef != nil {
		ti.InputRef = *turn.InputRef
	}
	if turn.RetryOf != "" {
		ti.RetryOf = turn.RetryOf
	}
	// The selection record is immutable once written, so a record that has
	// none yet never takes the one the event gave away.
	if turn.Selection != nil {
		ti.Selection = turn.Selection
	}
	// Both are fixed at admission, so a record that omits one never takes it
	// away, and the two are updated independently.
	if len(turn.Attachments) > 0 {
		ti.Attachments = turn.Attachments
	}
	if turn.WebFileAllowed {
		ti.WebFileAllowed = true
	}
	if turn.AuthorTools != nil {
		ti.AuthorTools = mergeAuthorTools(ti.AuthorTools, *turn.AuthorTools)
	}
	if turn.ContextFromTurn != nil {
		ti.ContextFrom = *turn.ContextFromTurn
	}
	// A record read before the change set froze can arrive after one that has
	// it, so only a terminal record takes the change set away.
	if turn.ChangeSet != nil || final {
		ti.ChangeSet = turn.ChangeSet
	}
	// The effect set follows the change set's rule.
	if len(turn.Effects) > 0 || final {
		ti.EffectsState, ti.Effects = turn.EffectsState, turn.Effects
	}
	if turn.EstimatedPromptTokens > 0 && (final || ti.EstimatedTokens == 0) {
		ti.EstimatedTokens = turn.EstimatedPromptTokens
	}

	budget := turn.Budget
	if final || ti.Budget == nil || budget.Projected != nil || budget.Charged != nil || budget.Reserved != nil || budget.Limit != nil || budget.Exhausted {
		ti.Budget = &budget
	}
	if turn.Budget.Limit != nil {
		ti.LimitTokens = *turn.Budget.Limit
	}

	if turn.Deadlines.Turn > 0 {
		ti.DeadlineDur = time.Duration(turn.Deadlines.Turn) * time.Millisecond
		if !ti.SubmittedAt.IsZero() {
			deadline := ti.SubmittedAt.Add(ti.DeadlineDur)
			ti.TurnDeadline = &deadline
		}
	}

	// Author and reviewers come from the attempts; what events already
	// established stays, and the reply only adds to it.
	reviewers := append([]string(nil), ti.Reviewers...)
	states := copyMap(ti.ReviewerStates)
	for _, ar := range turn.Attempts {
		switch ar.Phase {
		case "author":
			if ti.Author == "" || ti.Phase != "" && ti.Author != ar.Participant {
				ti.Author = ar.Participant
				ti.AuthorState = s.Participants[ar.Participant].State
			}
		case "review":
			if _, seen := states[ar.Participant]; !seen {
				reviewers = append(reviewers, ar.Participant)
				states[ar.Participant] = s.Participants[ar.Participant].State
			}
		}
	}
	ti.Reviewers = reviewers
	ti.ReviewerStates = states

	turns[turnID] = ti
	s.Turns = turns

	// Merge attempts from turn reply
	attempts := copyMap(s.Attempts)
	for _, ar := range turn.Attempts {
		deadline, _ := time.Parse(time.RFC3339, ar.Deadline)
		ai := AttemptInfo{
			ID:              ar.ID,
			TurnID:          turnID,
			Participant:     ar.Participant,
			Phase:           ar.Phase,
			Epoch:           ar.Epoch,
			Deadline:        deadline,
			MaxOutputTokens: ar.MaxOutputTokens,
			EstimatedTokens: ar.EstimatedPromptTokens,
			Status:          ar.Status,
			TransportStatus: ar.TransportStatus,
			RepairOf:        ar.RepairOf,
			ScrubCount:      ar.ScrubCount,
		}
		if ar.Usage != nil {
			ai.ReportedPrompt = ar.Usage.PromptTokens
			ai.ReportedCompletion = ar.Usage.CompletionTokens
		}
		if _, known := attempts[ar.ID]; known && !final {
			continue
		}
		attempts[ar.ID] = ai
	}
	s.Attempts = attempts

	verdicts := copyMap(s.Verdicts)
	for _, v := range turn.Verdicts {
		if _, known := verdicts[v.ID]; known && !final {
			continue
		}
		// The record's result ids are the engine's whole list; events may have
		// said the same earlier, and never more.
		vi := verdicts[v.ID]
		vi.ID, vi.AttemptID, vi.Parsed, vi.Class = v.ID, v.AttemptID, v.Parsed, v.ValidationStatus
		if len(v.ResultIDs) > 0 {
			vi.ResultIDs = append([]string(nil), v.ResultIDs...)
		}
		verdicts[v.ID] = vi
		if ai, ok := attempts[v.AttemptID]; ok {
			ai.VerdictClass = v.ValidationStatus
			ai.VerdictParsed = v.Parsed
			attempts[v.AttemptID] = ai
		}
	}
	s.Verdicts = verdicts

	// Merge blocks from turn reply
	blocks := copyMap(s.Blocks)
	for _, ob := range turn.OpenBlocks {
		if _, known := blocks[ob.ID]; known && !final {
			continue
		}
		blocks[ob.ID] = BlockInfo{
			ID:       ob.ID,
			Severity: ob.Severity,
			State:    ob.State,
		}
	}
	s.Blocks = blocks

	return s
}

// Remaining is the time left to the turn deadline at now, or zero when no
// deadline is known or it has passed.
func (ti TurnInfo) Remaining(now time.Time) time.Duration {
	if ti.TurnDeadline == nil {
		return 0
	}
	if d := ti.TurnDeadline.Sub(now); d > 0 {
		return d
	}
	return 0
}

func getDetail(detail *string) string {
	if detail == nil {
		return ""
	}
	return *detail
}

// hasAuthorAttempt reports whether the turn has begun an author attempt.
func hasAuthorAttempt(s State, turnID string) bool {
	for _, ai := range s.Attempts {
		if ai.TurnID == turnID && ai.Phase == "author" {
			return true
		}
	}
	return false
}
