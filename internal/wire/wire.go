package wire

import (
	"bufio"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"sync"
	"time"
)

const (
	ProtocolVersion     = 2
	MaxFrameBytes       = 1 << 20 // 1 MiB
	MaxContentPageBytes = 262144  // 256 KiB
	// MaxConversationListSize is the maximum number of conversation summaries that may be
	// returned in a ConversationsReply. conversations.limit follows the transcript convention:
	// absent or <= 0 means 200; a positive limit above 200 is clamped to 200. The server returns
	// at most that many items (see ConversationListLimit) and stops early to ensure the encoded reply fits within MaxFrameBytes, returning
	// next_cursor for remaining items. A page must always contain at least one item when
	// available; if a single item exceeds MaxFrameBytes, it is refused with error{code:"frame"}.
	MaxConversationListSize = 200
)

// ConversationListLimit resolves the optional conversations.limit to the page size:
// absent or non-positive yields MaxConversationListSize, larger values are clamped.
func ConversationListLimit(limit *int) int {
	if limit == nil || *limit <= 0 || *limit > MaxConversationListSize {
		return MaxConversationListSize
	}
	return *limit
}

// ErrVersion is returned, with the frame, when a frame's envelope version is
// not ProtocolVersion.
var ErrVersion = errors.New("unsupported protocol version")

var ErrFrameTooLarge = errors.New("frame exceeds 1 MiB")

type GroupMember struct {
	EndpointName string `json:"endpoint_name"`
	Model        string `json:"model"`
}

type Frame struct {
	V    int    `json:"v"`
	ID   string `json:"id,omitempty"`
	Type string `json:"type"`
	Seq  int64  `json:"seq,omitempty"`
	Kind string `json:"kind,omitempty"`
	At   string `json:"at,omitempty"`
	// TurnID is the turn an event frame belongs to; omitted when the row has
	// none.
	TurnID string `json:"turn_id,omitempty"`
	// Legacy marks an event from before turns were attributed; omitted when
	// false.
	Legacy bool            `json:"legacy,omitempty"`
	Body   json.RawMessage `json:"body,omitempty"`
}

type Writer struct {
	mu       sync.Mutex
	w        io.Writer
	observer func(int)
}

func NewWriter(w io.Writer) *Writer {
	return &Writer{w: w}
}

func (w *Writer) SetObserver(fn func(encodedLen int)) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.observer = fn
}

func (w *Writer) Write(f Frame) error {
	f.V = ProtocolVersion
	data, err := json.Marshal(f)
	if err != nil {
		return err
	}

	// Add newline
	data = append(data, '\n')

	if len(data) > MaxFrameBytes {
		return ErrFrameTooLarge
	}

	w.mu.Lock()
	defer w.mu.Unlock()

	// Observe before the write so a reader of the frame sees it counted.
	if w.observer != nil {
		w.observer(len(data))
	}

	if _, err := w.w.Write(data); err != nil {
		return err
	}

	return nil
}

type Reader struct {
	r        *bufio.Reader
	tooLarge bool
}

func NewReader(r io.Reader) *Reader {
	return &Reader{r: bufio.NewReaderSize(r, MaxFrameBytes+1)}
}

func (r *Reader) Read() (Frame, error) {
	if r.tooLarge {
		return Frame{}, ErrFrameTooLarge
	}

	line, err := r.r.ReadSlice('\n')
	if err != nil {
		if err == bufio.ErrBufferFull {
			r.tooLarge = true
			return Frame{}, ErrFrameTooLarge
		}
		return Frame{}, err
	}

	// Check encoded length including newline before modifying
	if len(line) > MaxFrameBytes {
		r.tooLarge = true
		return Frame{}, ErrFrameTooLarge
	}

	// Remove newline
	if len(line) > 0 && line[len(line)-1] == '\n' {
		line = line[:len(line)-1]
	}

	var f Frame
	if err := json.Unmarshal(line, &f); err != nil {
		return Frame{}, err
	}

	if f.V != ProtocolVersion {
		// The frame is returned with the error so a handshake can answer
		// a client of another version in kind.
		return f, ErrVersion
	}

	return f, nil
}

type Error struct {
	Code         string          `json:"code"`
	Detail       *string         `json:"detail,omitempty"`
	TurnID       *string         `json:"turn_id,omitempty"`
	Participant  *string         `json:"participant,omitempty"`
	QuickProfile *string         `json:"quick_profile,omitempty"`
	Budget       *string         `json:"budget,omitempty"`
	Phase        *string         `json:"phase,omitempty"`
	Admission    *int64          `json:"admission,omitempty"`
	Estimated    *int64          `json:"estimated,omitempty"`
	Limit        *int64          `json:"limit,omitempty"`
	Missing      *string         `json:"missing,omitempty"`
	Holds        json.RawMessage `json:"holds,omitempty"`
	Pool         *string         `json:"pool,omitempty"`
	AttemptID    *string         `json:"attempt_id,omitempty"`
	LastSeq      *int64          `json:"last_seq,omitempty"`
	Ceiling      *int            `json:"ceiling,omitempty"`
	Route        *string         `json:"route,omitempty"`
	// Cause and Until say why an author_unavailable refusal was made and,
	// for a cooldown, when it ends (v10 section 6).
	Cause *string `json:"cause,omitempty"`
	Until *string `json:"until,omitempty"`
	// Paths names the change-set paths a base_changed refusal found not at
	// their base.
	Paths []string `json:"paths,omitempty"`
	// Path and Reason say which attachment an attachment refusal is about
	// and why (v6 section 4).
	Path   *string `json:"path,omitempty"`
	Reason *string `json:"reason,omitempty"`
	// ClosedAt is when a closed submission_id was closed, on a
	// submission_closed refusal (v24 delta, section 2).
	ClosedAt *string `json:"closed_at,omitempty"`
	// ManifestHash is the run's current manifest hash, on a
	// configuration_changed refusal (v24 delta, section 4).
	ManifestHash *string `json:"manifest_hash,omitempty"`
	// Tip is the id of the conversation's tip on a tip_changed refusal (v28
	// delta, section 2); absent when the conversation has none.
	Tip *string `json:"tip,omitempty"`
	// ConversationID names the conversation a creation_conflict refusal found
	// stored for the creation_id (v24 delta, section 3).
	ConversationID *string `json:"conversation_id,omitempty"`
	// FitsWithoutHistory, on a budget refusal of the context budget, says
	// whether the projection with no history is within the limit (v24 delta,
	// section 4). A pointer so that false is still sent.
	FitsWithoutHistory *bool `json:"fits_without_history,omitempty"`
	// Refusals are the refusal lines of a roster_invalid error (v12 delta,
	// section 3).
	Refusals []string `json:"refusals,omitempty"`
	// Preset names the preset of a solo_exec_unsandboxed or
	// solo_local_server_unsandboxed refusal, and Server the local server of
	// the latter (v26 delta, sections 5 and 6).
	Preset *string `json:"preset,omitempty"`
	Server *string `json:"server,omitempty"`
}

func (e *Error) Error() string {
	return e.Code
}

type Hold struct {
	Pool      string        `json:"pool"`
	AttemptID string        `json:"attempt_id"`
	Group     []GroupMember `json:"group"`
}

type PoolHold struct {
	AttemptID string        `json:"attempt_id"`
	HeldSince string        `json:"held_since"`
	Group     []GroupMember `json:"group"`
}

func NewRequest(id, typ string, body any) (Frame, error) {
	var rawBody json.RawMessage
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return Frame{}, err
		}
		rawBody = b
	}
	return Frame{
		ID:   id,
		Type: typ,
		Body: rawBody,
	}, nil
}

func NewReply(id string, body any) (Frame, error) {
	var rawBody json.RawMessage
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return Frame{}, err
		}
		rawBody = b
	}
	return Frame{
		ID:   id,
		Type: "reply",
		Body: rawBody,
	}, nil
}

func NewError(id string, e *Error) (Frame, error) {
	body, err := json.Marshal(e)
	if err != nil {
		return Frame{}, err
	}
	return Frame{
		ID:   id,
		Type: "error",
		Body: body,
	}, nil
}

func NewEvent(seq int64, kind string, at time.Time, body json.RawMessage) Frame {
	return Frame{
		Type: "event",
		Seq:  seq,
		Kind: kind,
		At:   at.Format(time.RFC3339),
		Body: body,
	}
}

func EncodePage(raw []byte) string {
	return base64.StdEncoding.EncodeToString(raw)
}

func DecodePage(data string) ([]byte, error) {
	return base64.StdEncoding.DecodeString(data)
}

// Request/reply body types

type HelloRequest struct {
	Client        string `json:"client"`
	ClientVersion string `json:"client_version"`
	Protocol      int    `json:"protocol"`
	// Features names what the client understands beyond the base protocol;
	// the engine refuses a client without FeatureTurns (v17 delta, section 6).
	Features []string `json:"features,omitempty"`
}

type HelloReply struct {
	EngineVersion string  `json:"engine_version"`
	Protocol      int     `json:"protocol"`
	RunID         string  `json:"run_id"`
	RunFirstSeq   int64   `json:"run_first_seq"`
	RosterHash    string  `json:"roster_hash"`
	ManifestHash  *string `json:"manifest_hash"`
	State         string  `json:"state"`
	// Features names what the engine has beyond the base protocol; omitted
	// when empty.
	Features []string `json:"features,omitempty"`
	// ReloadID is present when the run was started by a reload; RosterFileSHA256
	// is the manifest's hash of the roster file as read (v12 delta, section 6).
	ReloadID         string `json:"reload_id,omitempty"`
	RosterFileSHA256 string `json:"roster_file_sha256"`
}

// FeatureTurns is the hello feature of several open turns, declared in both
// hello frames (v17 delta, section 6, "The declaration"). Each side refuses the
// other without it.
const FeatureTurns = "turns"

// FeatureConversationNames is the hello feature of the conversation_name
// request and of name on the items of conversations.
const FeatureConversationNames = "conversation_names"

// FeatureConversationSelect is the hello feature of the conversation_select
// request. An engine with it has FeatureConversationNames.
const FeatureConversationSelect = "conversation_select"

// FeatureWorkspaces is the hello feature of the workspaces request.
const FeatureWorkspaces = "workspaces"

// FeatureConversationHidden is the hello feature of hiding: the
// conversation_hidden and workspace_hidden requests, include_hidden on the two
// listings, and the showing of a hidden conversation by a newly admitted submit.
const FeatureConversationHidden = "conversation_hidden"

type StatusRequest struct{}

type Participant struct {
	ID                       string   `json:"id"`
	Model                    string   `json:"model"`
	Endpoint                 string   `json:"endpoint"`
	ReportedModel            string   `json:"reported_model"`
	Identity                 string   `json:"identity"`
	State                    string   `json:"state"`
	Detail                   *string  `json:"detail,omitempty"`
	Pool                     string   `json:"pool"`
	EligibleRoles            []string `json:"eligible_roles"`
	ProbeObservedAt          *string  `json:"probe_observed_at,omitempty"`
	ContextBound             *int64   `json:"context_bound,omitempty"`
	OutputBound              *int64   `json:"output_bound,omitempty"`
	DeclaredBilling          string   `json:"declared_billing"`
	SpendingControl          string   `json:"spending_control,omitempty"`
	BytesPerToken            *float64 `json:"bytes_per_token,omitempty"`
	BytesPerTokenSource      string   `json:"bytes_per_token_source"`
	ContextSource            string   `json:"context_source"`
	EligibleRequiredReviewer string   `json:"eligible_required_reviewer"`
	Estimate                 string   `json:"estimate"`
	FailingStep              *string  `json:"failing_step,omitempty"`
	ServerStatus             *string  `json:"server_status,omitempty"`
	RetryCommand             *string  `json:"retry_command,omitempty"`
	ProbeAtStart             bool     `json:"probe_at_start,omitempty"`
	AcceptUnknownTruncation  bool     `json:"accept_unknown_truncation,omitempty"`
	InDefaultPreset          bool     `json:"in_default_preset,omitempty"`
	// WebOff is why the web tools are not offered to a participant that a
	// preset gives them: its endpoint's referee is missing or has no usable
	// probe record (v5 delta section 6).
	WebOff *string `json:"web_off,omitempty"`
	// WebFile is true when a preset gives the participant web while some role
	// of that preset holds read or write, and that web is offered: file
	// content and the web are then both reachable by it, under the pre-send
	// checks and the referee (v5 delta section 6). Built-in web whose referee
	// is unusable (WebOff) reaches nothing, so it does not set this; a web MCP
	// tool, which the referee does not gate, does.
	WebFile bool `json:"web_file,omitempty"`
	// FetchedPages is set with WebFile: "fetched pages count as public" or
	// "fetched pages do not count as public", by tools.web.fetched_pages_public
	// (v27 delta section 6).
	FetchedPages string `json:"fetched_pages,omitempty"`
	// SearchOff is why web_search is not offered to a participant that a
	// preset gives web: no provider is configured under [tools.web.search],
	// the named provider is not one this build supports, or the provider host
	// fails a pre-send check or the allowlist (v5 delta section 6).
	SearchOff *string `json:"search_off,omitempty"`
	// MCPOff names each MCP tool a preset gives the participant that was not
	// offered at the last listing, and why (v9 delta, section 2, "Pins").
	MCPOff []MCPOff `json:"mcp_off,omitempty"`
	// MCPFileEgress names each server with file_egress = true that a preset
	// gives the participant a tool of: the participant is exposed to it, and
	// the canary and shape checks are skipped for its calls (v9 delta,
	// section 8).
	MCPFileEgress []string `json:"mcp_file_egress,omitempty"`
	// MCPByIndex names, for each preset in which the participant holds a
	// deferred MCP tool, the deferred servers it holds a tool of (v13 delta,
	// section 8).
	MCPByIndex []MCPByIndex `json:"mcp_by_index,omitempty"`
	// Health is the row that is not healthy, the endpoint's when both are
	// (v10 delta, section 9); absent when neither is.
	Health *ParticipantHealth `json:"health,omitempty"`
	// Cooling is the cooldown the participant is under; absent when none.
	Cooling *ParticipantCooling `json:"cooling,omitempty"`
}

// ParticipantHealth is the health row a participant shows. Row is "member" or
// "endpoint".
type ParticipantHealth struct {
	Row        string      `json:"row"`
	Cause      string      `json:"cause"`
	Since      string      `json:"since"`
	NextCheck  *string     `json:"next_check,omitempty"`
	Streak     int         `json:"streak"`
	LastResult *LastResult `json:"last_result,omitempty"`
}

// LastResult is what a result sent under a stale generation left on a row.
type LastResult struct {
	Class           string `json:"class"`
	TransportStatus string `json:"transport_status"`
	At              string `json:"at"`
}

// ParticipantCooling is the cooldown a participant is under: Until is absent
// when it is unbounded.
type ParticipantCooling struct {
	Until     *string `json:"until,omitempty"`
	Unbounded bool    `json:"unbounded,omitempty"`
	Cause     string  `json:"cause"`
}

// StatusHealth is one member_health row in the status reply.
type StatusHealth struct {
	Endpoint   string  `json:"endpoint"`
	Model      string  `json:"model"`
	State      string  `json:"state"`
	Cause      string  `json:"cause,omitempty"`
	Streak     int     `json:"streak"`
	NextCheck  *string `json:"next_check,omitempty"`
	Generation int64   `json:"generation"`
}

// SelectorStatus is the status reply's account of the selector (v11 delta,
// sections 2 and 4). It is absent when the roster has no [selector].
type SelectorStatus struct {
	Present bool `json:"present"`
	Default bool `json:"default"`
	Usable  bool `json:"usable"`
	// Detail says why the selector is not usable.
	Detail   string `json:"detail,omitempty"`
	Endpoint string `json:"endpoint"`
	Model    string `json:"model"`
	// State, Health and Cooling are a participant's: the identity's state,
	// its unhealthy row when it has one, and its cooldown.
	State   string              `json:"state"`
	Health  *ParticipantHealth  `json:"health,omitempty"`
	Cooling *ParticipantCooling `json:"cooling,omitempty"`
	// ReceivesSelectedInputs is true: the input of every selected turn is
	// sent to Endpoint, including turns whose participants are all local.
	ReceivesSelectedInputs bool `json:"receives_selected_inputs"`
}

// MCPByIndex is the deferred servers a participant holds a tool of in one
// preset, sorted.
type MCPByIndex struct {
	Preset  string   `json:"preset"`
	Servers []string `json:"servers"`
}

// MCPOff is one MCP tool that is not offered, with the reason.
type MCPOff struct {
	Server string `json:"server"`
	Tool   string `json:"tool"`
	Reason string `json:"reason"`
}

// ProbeSubject represents a probe target that is not a participant (e.g., a referee).
// It carries probe status and failure information without implying role capabilities.
type ProbeSubject struct {
	Kind                string   `json:"kind"` // "referee" or "selector"
	Identity            string   `json:"identity"`
	Endpoint            string   `json:"endpoint"`
	Model               string   `json:"model"`
	State               string   `json:"state"` // "probed", "unprobed", etc.
	Detail              *string  `json:"detail,omitempty"`
	ProbeObservedAt     *string  `json:"probe_observed_at,omitempty"`
	ProbeAtStart        bool     `json:"probe_at_start,omitempty"`
	FailingStep         *string  `json:"failing_step,omitempty"`
	ServerStatus        *string  `json:"server_status,omitempty"`
	RetryCommand        *string  `json:"retry_command,omitempty"`
	ReportedModel       string   `json:"reported_model,omitempty"`
	ContextBound        *int64   `json:"context_bound,omitempty"`
	OutputBound         *int64   `json:"output_bound,omitempty"`
	BytesPerToken       *float64 `json:"bytes_per_token,omitempty"`
	BytesPerTokenSource string   `json:"bytes_per_token_source,omitempty"`
}

type Pool struct {
	Name        string     `json:"name"`
	Concurrency int        `json:"concurrency"`
	Holds       []PoolHold `json:"holds"`
}

type Budgets struct {
	CalibrationSafety       *float64 `json:"calibration_safety,omitempty"`
	MessageOverheadTokens   *int64   `json:"message_overhead_tokens,omitempty"`
	RequestOverheadTokens   *int64   `json:"request_overhead_tokens,omitempty"`
	ContextMargin           *float64 `json:"context_margin,omitempty"`
	AuthorMaxOutputTokens   *int64   `json:"author_max_output_tokens,omitempty"`
	ReviewerMaxOutputTokens *int64   `json:"reviewer_max_output_tokens,omitempty"`
	DeliveryMaxTokens       *int64   `json:"delivery_max_tokens,omitempty"`
	TurnMaxEstimatedTokens  *int64   `json:"turn_max_estimated_tokens,omitempty"`
}

type QuickProfile struct {
	Name             string   `json:"name"`
	Preset           string   `json:"preset"`
	Drafts           bool     `json:"drafts"`
	Budgets          *Budgets `json:"budgets"`
	DefinitionSHA256 string   `json:"definition_sha256"`
}

type Revision struct {
	Default int `json:"default"`
	Ceiling int `json:"ceiling"`
}

type StatusReply struct {
	RunID                string         `json:"run_id"`
	RunStartedAt         string         `json:"run_started_at"`
	RosterPath           string         `json:"roster_path"`
	RosterHash           string         `json:"roster_hash"`
	RosterFileChanged    bool           `json:"roster_file_changed"`
	DefaultPreset        string         `json:"default_preset"`
	Presets              []string       `json:"presets"`
	DeadlinesProvisional bool           `json:"deadlines_provisional"`
	Participants         []Participant  `json:"participants"`
	ProbeSubjects        []ProbeSubject `json:"probe_subjects,omitempty"`
	Pools                []Pool         `json:"pools"`
	OrphanedHolds        []Hold         `json:"orphaned_holds"`
	QuickProfiles        []QuickProfile `json:"quick_profiles"`
	TurnsOpen            []string       `json:"turns_open"`
	EngineStartedAt      string         `json:"engine_started_at"`
	Revision             Revision       `json:"revision"`
	// Exec is the state of the exec tool group (v7 delta, sections 3 and 4).
	Exec *ExecStatus `json:"exec,omitempty"`
	// Deliberate describes each deliberate preset's roster (v8 delta, section 5).
	Deliberate []DeliberatePreset `json:"deliberate,omitempty"`
	// MCPServers lists every configured MCP server, sorted by name (v9
	// delta, sections 8 and 10).
	MCPServers []MCPServerStatus `json:"mcp_servers,omitempty"`
	// Cooldowns are the unexpired cooldown records; Health every health row
	// (v10 delta, section 9).
	Cooldowns []CooldownRecord `json:"cooldowns,omitempty"`
	Health    []StatusHealth   `json:"health,omitempty"`
	// Selector is the selector identity (v11 delta, section 2); absent
	// when the roster has no [selector].
	Selector *SelectorStatus `json:"selector,omitempty"`
}

// MCPServerStatus is the participants reply's account of one MCP server:
// where it is, what it is allowed, whether it is file-holding and why, and
// for a local server its instance, state, workspace and network settings.
type MCPServerStatus struct {
	Name      string `json:"name"`
	Transport string `json:"transport"`
	// URL is a remote server's; Command and Args a local server's.
	URL     string   `json:"url,omitempty"`
	Command string   `json:"command,omitempty"`
	Args    []string `json:"args,omitempty"`
	// Classes maps each configured tool to read or effect.
	Classes    map[string]string `json:"classes,omitempty"`
	FileEgress bool              `json:"file_egress"`
	// FileHolding is whether the server can have received workspace
	// content; FileHoldingWhy is config, destination or directory.
	FileHolding    bool   `json:"file_holding"`
	FileHoldingWhy string `json:"file_holding_why,omitempty"`
	// ServerIdentity is the identity read at the last listing; absent when
	// there was none.
	ServerIdentity string `json:"server_identity,omitempty"`
	// Pins gives each configured tool's pin state: pinned, unpinned or
	// changed.
	Pins map[string]string `json:"pins,omitempty"`
	// Exposed names the participants a preset gives a tool of a server with
	// file_egress = true: its canary and shape checks are skipped.
	Exposed      []string `json:"exposed,omitempty"`
	AddressAllow []string `json:"address_allow,omitempty"`
	AuthOrigins  []string `json:"auth_origins,omitempty"`
	// Local settings.
	Instance     string   `json:"instance,omitempty"`
	State        string   `json:"state,omitempty"`
	Workspace    string   `json:"workspace,omitempty"`
	NetworkAllow []string `json:"network_allow,omitempty"`
	// WorkspaceLine is set when the server is given the workspace; SharedLine
	// when its instance is shared by every participant (instance = "run");
	// NetworkLine when it holds both the workspace and a network list;
	// UnconfinedLine when it runs unconfined.
	WorkspaceLine  string `json:"workspace_line,omitempty"`
	SharedLine     string `json:"shared_line,omitempty"`
	NetworkLine    string `json:"network_line,omitempty"`
	UnconfinedLine string `json:"unconfined_line,omitempty"`
}

// DeliberatePreset is the participants reply's account of one deliberate
// preset: each participant's part, whether it has exactly one required
// reviewer (displays then carry `one non-author reviewer`), the proposers
// that are critics without a vote, and the projection per phase of the open
// turn that runs under the preset, when there is one.
type DeliberatePreset struct {
	Preset               string           `json:"preset"`
	Parts                []DeliberatePart `json:"parts"`
	OneNonAuthorReviewer bool             `json:"one_non_author_reviewer"`
	CriticsWithoutVote   []string         `json:"critics_without_vote"`
	Phases               []PhaseEstimate  `json:"phases,omitempty"`
}

// DeliberatePart is one participant's parts in a deliberate preset: any of
// proposer, integrator and required_reviewer.
type DeliberatePart struct {
	Participant string   `json:"participant"`
	Parts       []string `json:"parts"`
}

// ExecStatus is the participants reply's account of command execution: whether
// exec is offered for the run and, when it is not, why; the sandbox backend;
// the opt-out line under sandbox = "none"; and, for every participant holding
// exec under a non-empty network list, that participant named as exposed with
// the list (v7 delta, section 4, "What this does not do").
type ExecStatus struct {
	Offered bool `json:"offered"`
	// OffReason is why exec is offered to no one for the run; empty when
	// Offered. Its start is a stable code, a detail may follow after a colon.
	OffReason string `json:"off_reason,omitempty"`
	// Backend is the sandbox backend's name; empty when there is none.
	Backend string `json:"backend,omitempty"`
	// OptOut is the line carried under sandbox = "none"; empty otherwise.
	OptOut string `json:"opt_out,omitempty"`
	// Participants are the participants some preset gives exec, sorted.
	Participants []string `json:"participants,omitempty"`
	// Unoffered is the reason exec is not offered to a participant holding it
	// while it is offered to the run: the participant's or its referee's
	// tool_calls, or the open turn's failed self-test.
	Unoffered map[string]string `json:"unoffered,omitempty"`
	// Exposed names each participant offered exec under a non-empty network
	// list, with the list.
	Exposed []ExecExposure `json:"exposed,omitempty"`
	// ConversationOptOut is true under sandbox = "required" with
	// tools.exec.conversation_opt_out = true (v26 delta, section 7); absent
	// otherwise.
	ConversationOptOut bool `json:"conversation_opt_out,omitempty"`
	// OptOutLine is the roster's line carried with ConversationOptOut: it is
	// true of every conversation of the engine, sandboxed ones included.
	OptOutLine string `json:"conversation_opt_out_line,omitempty"`
	// Unsandboxed has one entry for each open turn recorded none, under
	// ConversationOptOut; absent while no such turn is open.
	Unsandboxed []UnsandboxedTurn `json:"unsandboxed,omitempty"`
}

// UnsandboxedTurn is an open turn recorded none, with the lines true of it
// (v26 delta, section 7).
type UnsandboxedTurn struct {
	ConversationID string `json:"conversation_id"`
	TurnID         string `json:"turn_id"`
	// Line is v7's line for a command that runs unconfined.
	Line string `json:"line"`
	// MCPLines is v9's line for each local server whose instance is "turn",
	// in the order of the server names.
	MCPLines []string `json:"mcp_lines,omitempty"`
}

// ExecExposure is one participant that holds exec under a network list.
type ExecExposure struct {
	Participant  string   `json:"participant"`
	NetworkAllow []string `json:"network_allow"`
}

type SubmitRequest struct {
	SubmissionID     string  `json:"submission_id"`
	Input            string  `json:"input"`
	Preset           *string `json:"preset,omitempty"`
	QuickProfile     *string `json:"quick_profile,omitempty"`
	AllowProvisional *bool   `json:"allow_provisional,omitempty"`
	Workspace        string  `json:"workspace"`
	ConversationID   *string `json:"conversation_id,omitempty"`
	ContextFromTurn  *string `json:"context_from_turn,omitempty"`
	MaxRounds        *int    `json:"max_rounds,omitempty"`
	// Attachments are at most 8 workspace-relative paths the engine reads at
	// submit and sends with the turn.
	Attachments []string `json:"attachments,omitempty"`
	// RetryOf is the id of the turn this submit retries (v23 delta, section
	// 2); empty for an ordinary submit. A retry may omit Input.
	RetryOf string `json:"retry_of,omitempty"`
	// RequireManifestHash makes the submit conditional on the run's
	// manifest_hash being equal to it (v24 delta, section 4); empty when the
	// submit has no condition.
	RequireManifestHash *string `json:"require_manifest_hash,omitempty"`
	// RequireTip makes the submit conditional on the conversation's tip (v28
	// delta, section 2). nil is "the member is absent"; a pointer to the empty
	// string is the member with the empty string, "no tip". It is never read
	// by decoding (the engine reads the member from the body's own bytes) and
	// MarshalJSON writes it exactly when it is not nil.
	RequireTip *string `json:"-"`
	// RequireTipFault is set by the server when the member's form is wrong; it
	// is never encoded or decoded.
	RequireTipFault bool `json:"-"`
	// Select asks the selector to choose the preset (v11 delta, section 3);
	// omitted when false.
	Select bool `json:"select,omitempty"`
}

// MarshalJSON omits input from a retry submit that carries none, so the
// client can send one; any other request encodes with its input as always.
func (r SubmitRequest) MarshalJSON() ([]byte, error) {
	type plain SubmitRequest
	tip := tipMember{RequireTip: r.RequireTip}
	if r.RetryOf != "" && r.Input == "" {
		return json.Marshal(struct {
			plain
			Input *string `json:"input,omitempty"`
			tipMember
		}{plain: plain(r), tipMember: tip})
	}
	return json.Marshal(struct {
		plain
		tipMember
	}{plain: plain(r), tipMember: tip})
}

// tipMember carries require_tip for encoding; a pointer to the empty string is
// not omitted.
type tipMember struct {
	RequireTip *string `json:"require_tip,omitempty"`
}

type SubmitReply struct {
	TurnID          string  `json:"turn_id"`
	Preset          string  `json:"preset"`
	QuickProfile    *string `json:"quick_profile,omitempty"`
	EstimatedTokens int64   `json:"estimated_tokens"`
	// WorstCaseEstimatedTokens is the projection across every configured
	// revision round; admission uses only EstimatedTokens.
	WorstCaseEstimatedTokens int64  `json:"worst_case_estimated_tokens"`
	ConversationID           string `json:"conversation_id"`
	ContextHash              string `json:"context_hash"`
	// Phases is the first-round projection of a deliberate turn, per phase.
	Phases []PhaseEstimate `json:"phases,omitempty"`
	// State is "selecting" in the reply to a selected submit, whose turn has
	// no preset and no estimate yet (v11 delta, section 4); empty otherwise.
	State string `json:"-"`
	// Sandbox is "none" when the turn is recorded with the sandbox state
	// none; absent for required and for a turn recorded before the state
	// existed (v26 delta, section 4, "In the replies").
	Sandbox string `json:"sandbox,omitempty"`
	// OptOutNotApplied is true when the turn was admitted with a stored
	// opt-out the roster did not permit.
	OptOutNotApplied bool `json:"opt_out_not_applied,omitempty"`
}

// StateSelecting is the state of a turn created by a selected submit, until
// it has a preset or ends.
const StateSelecting = "selecting"

// MarshalJSON encodes the reply to a selected submit as turn_id, state,
// conversation_id and context_hash, and the two sandbox members when they
// apply, and nothing else; any other reply encodes
// as it always has.
func (r SubmitReply) MarshalJSON() ([]byte, error) {
	if r.State == StateSelecting {
		return json.Marshal(struct {
			TurnID           string `json:"turn_id"`
			State            string `json:"state"`
			ConversationID   string `json:"conversation_id"`
			ContextHash      string `json:"context_hash"`
			Sandbox          string `json:"sandbox,omitempty"`
			OptOutNotApplied bool   `json:"opt_out_not_applied,omitempty"`
		}{r.TurnID, r.State, r.ConversationID, r.ContextHash, r.Sandbox, r.OptOutNotApplied})
	}
	type plain SubmitReply
	return json.Marshal(plain(r))
}

// UnmarshalJSON reads either form of the reply.
func (r *SubmitReply) UnmarshalJSON(data []byte) error {
	type plain SubmitReply
	aux := struct {
		*plain
		State string `json:"state"`
	}{plain: (*plain)(r)}
	if err := json.Unmarshal(data, &aux); err != nil {
		return err
	}
	r.State = aux.State
	return nil
}

// PhaseEstimate is one projected request of a deliberate turn: the estimate of
// its rendered prompt and its output bound.
type PhaseEstimate struct {
	Phase           string `json:"phase"`
	Participant     string `json:"participant"`
	EstimatedTokens int64  `json:"estimated_tokens"`
	MaxOutputTokens int64  `json:"max_output_tokens"`
}

type CancelRequest struct {
	TurnID string `json:"turn_id"`
}

type CancelReply struct {
	Accepted bool `json:"accepted"`
}

type OverrideRequest struct {
	TurnID string `json:"turn_id"`
	Reason string `json:"reason"`
}

type OverrideReply struct {
	State string `json:"state"`
}

// ApplyRequest asks to apply a turn's change set (v5 delta section 6).
type ApplyRequest struct {
	TurnID string `json:"turn_id"`
	// ContinueAfter names the stopping effect of a stopped effect set that
	// the human acknowledges before the apply goes on (v9 delta section 5).
	ContinueAfter string `json:"continue_after,omitempty"`
}

// ChangePath is one path of a change set with its own outcome: pending,
// applied or conflict.
type ChangePath struct {
	Path    string `json:"path"`
	Outcome string `json:"outcome"`
}

// ApplyReply is the change set's state and per-path outcomes after an apply.
// For a turn with an effect set, EffectsState is the set's state and Effects
// each effect's state in order; State is then the change set's, or the effect
// set's when the turn has no change set.
type ApplyReply struct {
	State        string         `json:"state"`
	Paths        []ChangePath   `json:"paths"`
	EffectsState string         `json:"effects_state,omitempty"`
	Effects      []EffectResult `json:"effects,omitempty"`
}

// AuthorToolsInlineMax is the encoded size of the three lists above which an
// account is carried by AccountRef and not inline.
const AuthorToolsInlineMax = 16 << 10

// AuthorToolOffered is one tool of an account's offered list. A direct MCP
// tool carries ProviderName, the name its request definition and its evidence
// use. A tool v13 defers is offered by index: ByIndex is true and ProviderName
// is absent, for the tool has no provider name (v5 addendum 1, section 4).
type AuthorToolOffered struct {
	Name         string `json:"name"`
	ProviderName string `json:"provider_name,omitempty"`
	ByIndex      bool   `json:"by_index,omitempty"`
}

// AuthorToolReason is one tool of an account's withdrawn or withheld list.
type AuthorToolReason struct {
	Name   string `json:"name"`
	Reason string `json:"reason"`
}

// AuthorTools is the author's tool account for one round: the payload of the
// author_tools event and the author_tools field of the turn record (v5
// addendum 1, section 4). Line is the display state: withheld,
// nothing_withheld or none. When the three lists encode to more than
// AuthorToolsInlineMax bytes they are absent and AccountRef is the content
// ref of the account's canonical bytes, fetched with the content request.
// Calls, Bound and Limit are present once the candidate has them; the event
// never carries them.
type AuthorTools struct {
	TurnID      string              `json:"turn_id"`
	Round       int                 `json:"round"`
	Participant string              `json:"participant"`
	Line        string              `json:"line"`
	Offered     []AuthorToolOffered `json:"offered"`
	Withdrawn   []AuthorToolReason  `json:"withdrawn"`
	Withheld    []AuthorToolReason  `json:"withheld"`
	AccountRef  string              `json:"account_ref,omitempty"`
	Calls       *int                `json:"calls,omitempty"`
	Bound       *int                `json:"bound,omitempty"`
	Limit       string              `json:"limit,omitempty"`
}

// MarshalJSON leaves the three lists out when AccountRef stands in place of them.
func (a AuthorTools) MarshalJSON() ([]byte, error) {
	type plain AuthorTools
	if a.AccountRef == "" {
		return json.Marshal(plain(a))
	}
	return json.Marshal(struct {
		plain
		Offered   omitted `json:"offered,omitempty"`
		Withdrawn omitted `json:"withdrawn,omitempty"`
		Withheld  omitted `json:"withheld,omitempty"`
	}{plain: plain(a)})
}

// omitted is a field that is never encoded; it shadows a promoted field.
type omitted *struct{}

// EvAuthorTools is the author_tools event: the account of a round when its
// first author request is dispatched and again after each withdrawal.
type EvAuthorTools = AuthorTools

// MaxInlineBytes is the most bytes of an effect's arguments, a definition or
// a result a reply or event carries inline; more is a content reference
// that the content request pages (v9 delta, section 10).
const MaxInlineBytes = 4096

// BoundedContent is bytes a reply carries inline when they are at most
// MaxInlineBytes and by content reference otherwise, never both. SHA256 and
// ByteLen describe the whole.
type BoundedContent struct {
	Text    string `json:"text,omitempty"`
	Ref     string `json:"ref,omitempty"`
	SHA256  string `json:"sha256"`
	ByteLen int64  `json:"byte_len"`
}

// NewBoundedContent is body as a reply carries it: inline when it fits, else
// the content ref of its SHA-256.
func NewBoundedContent(sha256 string, body []byte) BoundedContent {
	c := BoundedContent{SHA256: sha256, ByteLen: int64(len(body))}
	if len(body) > MaxInlineBytes {
		c.Ref = ContentRef(sha256)
	} else {
		c.Text = string(body)
	}
	return c
}

// EffectResult is one effect of an effect set: its id, server, tool, state
// and, for an effect that was skipped, the rule that failed. Acknowledged is
// the state the human acknowledged, absent before. Arguments, Definition and
// Result are bounded content; Result is absent for an effect with no stored
// reply. A failed effect's Result is what the server reported, which does
// not show that nothing happened.
type EffectResult struct {
	EffectID       string `json:"effect_id"`
	Server         string `json:"server"`
	ServerIdentity string `json:"server_identity,omitempty"`
	Tool           string `json:"tool"`
	Pin            string `json:"pin,omitempty"`
	State          string `json:"state"`
	Rule           string `json:"rule,omitempty"`
	// CheckRule is, for a pending effect of a local server, the rule section 6's
	// check at apply would fail with now; absent when it would pass.
	CheckRule    string          `json:"check_rule,omitempty"`
	Acknowledged string          `json:"acknowledged,omitempty"`
	Arguments    *BoundedContent `json:"arguments,omitempty"`
	Definition   *BoundedContent `json:"definition,omitempty"`
	Result       *BoundedContent `json:"result,omitempty"`
}

// DiscardRequest asks to discard a turn's change set.
type DiscardRequest struct {
	TurnID string `json:"turn_id"`
}

// DiscardReply is the change set's state and per-path outcomes after a
// discard; discarding changes no path outcome.
type DiscardReply struct {
	State        string       `json:"state"`
	Paths        []ChangePath `json:"paths"`
	EffectsState string       `json:"effects_state,omitempty"`
}

type ReleaseRequest struct {
	Pool      string  `json:"pool"`
	AttemptID *string `json:"attempt_id,omitempty"`
	Reason    string  `json:"reason"`
}

type ReleaseReply struct {
	Released []string `json:"released"`
}

// MemberRef names a member: a model on an endpoint.
type MemberRef struct {
	Endpoint string `json:"endpoint"`
	Model    string `json:"model"`
}

// ResumeRequest names what to resume with exactly one of Participant, Member,
// Endpoint or Scope (v10 delta section 9). Scope is accepted only with
// ClearCooldown.
type ResumeRequest struct {
	Participant   *string    `json:"participant,omitempty"`
	Member        *MemberRef `json:"member,omitempty"`
	Endpoint      *string    `json:"endpoint,omitempty"`
	Scope         *string    `json:"scope,omitempty"`
	ClearCooldown bool       `json:"clear_cooldown,omitempty"`
}

// HealthRowRef is a health row a resume or suspend changed. Model is "*" for
// an endpoint row.
type HealthRowRef struct {
	Endpoint string `json:"endpoint"`
	Model    string `json:"model"`
	State    string `json:"state"`
}

// ResumeReply lists the rows changed and the cooldown records deleted.
type ResumeReply struct {
	Rows             []HealthRowRef `json:"rows"`
	CooldownsCleared int            `json:"cooldowns_cleared"`
}

// SuspendRequest names what to suspend with exactly one of Participant, Member
// or Endpoint.
type SuspendRequest struct {
	Participant *string    `json:"participant,omitempty"`
	Member      *MemberRef `json:"member,omitempty"`
	Endpoint    *string    `json:"endpoint,omitempty"`
	Reason      string     `json:"reason"`
}

// SuspendReply lists the rows suspended.
type SuspendReply struct {
	Rows []HealthRowRef `json:"rows"`
}

type TurnRequest struct {
	TurnID string `json:"turn_id"`
}

type TurnDeadlines struct {
	Attempt int64 `json:"attempt"`
	Turn    int64 `json:"turn"`
}

type AttemptRecord struct {
	ID                    string         `json:"id"`
	Participant           string         `json:"participant"`
	Phase                 string         `json:"phase"`
	Epoch                 int64          `json:"epoch"`
	Deadline              string         `json:"deadline"`
	MaxOutputTokens       int64          `json:"max_output_tokens"`
	EstimatedPromptTokens int64          `json:"estimated_prompt_tokens"`
	RepairOf              *string        `json:"repair_of,omitempty"`
	Status                string         `json:"status"`
	ScrubCount            int            `json:"scrub_count"`
	TransportStatus       string         `json:"transport_status"`
	Usage                 *ReportedUsage `json:"usage,omitempty"`
	Quarantined           bool           `json:"quarantined,omitempty"`
}

type ReportedUsage struct {
	PromptTokens     *int64 `json:"prompt_tokens,omitempty"`
	CompletionTokens *int64 `json:"completion_tokens,omitempty"`
	// CacheReadTokens and CacheWriteTokens are set only in an attempt's usage
	// in the turn reply, and only where the journal holds a value (v25 delta,
	// section 5). Events and the turn's aggregate usage do not carry them.
	CacheReadTokens  *int64 `json:"cache_read_tokens,omitempty"`
	CacheWriteTokens *int64 `json:"cache_write_tokens,omitempty"`
}

type VerdictRecord struct {
	ID               string `json:"id"`
	AttemptID        string `json:"attempt_id"`
	Parsed           bool   `json:"parsed"`
	ValidationStatus string `json:"validation_status"`
	Reason           string `json:"reason,omitempty"`
	// ResultIDs and ObservationIDs are the journal ids of the tool results
	// and observations the verdict's reviewer received before giving it. The
	// evidence request lists those records by id with their content hashes.
	ResultIDs      []string `json:"result_ids,omitempty"`
	ObservationIDs []string `json:"observation_ids,omitempty"`
}

// ChangeSetPathRecord is one path of a frozen change set: what it changes,
// the hashes that bind it to its base, and its own outcome. NewRef and
// BaseRef are content refs that the content request pages; BaseRef is absent
// for a created file.
type ChangeSetPathRecord struct {
	Path       string  `json:"path"`
	Op         string  `json:"op"`
	BaseSHA256 string  `json:"base_sha256,omitempty"`
	NewSHA256  string  `json:"new_sha256"`
	NewLen     int64   `json:"new_len"`
	BaseRef    *string `json:"base_ref,omitempty"`
	NewRef     string  `json:"new_ref"`
	Outcome    string  `json:"outcome"`
}

// ChangeSetRecord is a turn's frozen change set with its state.
type ChangeSetRecord struct {
	ID           string                `json:"id"`
	State        string                `json:"state"`
	ChangesHash  string                `json:"changes_hash"`
	SnapshotHash string                `json:"snapshot_hash"`
	Paths        []ChangeSetPathRecord `json:"paths"`
}

type OpenBlock struct {
	ID       string `json:"id"`
	Severity string `json:"severity"`
	State    string `json:"state"`
	Evidence string `json:"evidence,omitempty"`
	Remedy   string `json:"remedy,omitempty"`
}

type BudgetRecord struct {
	Projected          *int64 `json:"projected,omitempty"`
	WorstCaseProjected *int64 `json:"worst_case_projected,omitempty"`
	Reserved           *int64 `json:"reserved,omitempty"`
	Charged            *int64 `json:"charged,omitempty"`
	Limit              *int64 `json:"limit,omitempty"`
	Exhausted          bool   `json:"exhausted"`
	// Phases is the first-round projection of a deliberate turn, per phase.
	Phases []PhaseEstimate `json:"phases,omitempty"`
}

type TurnReply struct {
	// Sandbox is the turn's sandbox state, "none" or "unknown"; absent for a
	// turn whose state is "required" (v26 delta, section 4).
	Sandbox       string        `json:"sandbox,omitempty"`
	State         string        `json:"state"`
	Mode          string        `json:"mode"`
	Preset        string        `json:"preset"`
	QuickProfile  *string       `json:"quick_profile,omitempty"`
	Deadlines     TurnDeadlines `json:"deadlines"`
	CandidateHash *string       `json:"candidate_hash,omitempty"`
	CandidateID   *string       `json:"candidate_id,omitempty"`
	// DeliberationHash is the newest candidate's deliberation hash; absent
	// outside deliberate mode.
	DeliberationHash *string `json:"deliberation_hash,omitempty"`
	// Phase is the current phase of a deliberate turn: propose, critique,
	// integrate or review; absent outside deliberate mode.
	Phase                 *string         `json:"phase,omitempty"`
	Attempts              []AttemptRecord `json:"attempts"`
	ScrubCount            int             `json:"scrub_count"`
	EstimatedPromptTokens int64           `json:"estimated_prompt_tokens"`
	ReportedUsage         *ReportedUsage  `json:"reported_usage,omitempty"`
	Verdicts              []VerdictRecord `json:"verdicts"`
	OpenBlocks            []OpenBlock     `json:"open_blocks"`
	TerminalReason        *string         `json:"terminal_reason,omitempty"`
	Budget                BudgetRecord    `json:"budget"`
	// InputRef is the content ref of what the user typed, when it is journaled.
	InputRef *string `json:"input_ref,omitempty"`
	// Attachments are the turn's admitted attachment records, in ascending
	// byte order of path; absent for a turn with none.
	Attachments []AttachmentRecord `json:"attachments,omitempty"`
	// WebFileAllowed is the admission-time fact that web and file content
	// were combined on the turn: it was admitted with attachments under a
	// preset that gives a participant web (v6 delta section 4).
	WebFileAllowed bool `json:"web_file_allowed,omitempty"`
	// Round is the revision round of the newest candidate: 0 for the first.
	Round int `json:"round,omitempty"`
	// MaxRounds is the round limit the turn was submitted with; absent for a
	// turn that has no revision loop.
	MaxRounds *int `json:"max_rounds,omitempty"`
	// ContextFromTurn is the first earlier turn the turn's history included:
	// the context_from_turn it was submitted with, or the conversation's first
	// turn when nothing was trimmed. Absent for a turn with no history.
	ContextFromTurn *string `json:"context_from_turn,omitempty"`
	// ChangeSet is the turn's frozen change set, absent when it has none.
	ChangeSet *ChangeSetRecord `json:"change_set,omitempty"`
	// EffectsState is the turn's effect set's state and Effects its effects
	// in order; absent when the turn has no effect set (v9 delta, section 10).
	EffectsState string         `json:"effects_state,omitempty"`
	Effects      []EffectResult `json:"effects,omitempty"`
	// AuthorTools is the author's tool account for the turn's latest round,
	// with its figures once the candidate has them; absent for a turn with no
	// account (v5 addendum 1, section 4).
	AuthorTools *AuthorTools `json:"author_tools,omitempty"`
	// Excused is every reviewer left out of a round, in round and then
	// roster order; absent when none was (v10 delta, section 5).
	Excused []Excusal `json:"excused,omitempty"`
	// RetryOf is the turn this one retries; absent for an ordinary turn.
	RetryOf string `json:"retry_of,omitempty"`
	// Selection is the turn's selection record; absent for a turn that was
	// not selected, and for a selected turn that has none yet (v11 delta,
	// section 6).
	Selection *ModeSelection `json:"selection,omitempty"`
	// TurnID, ConversationID and SubmissionID say which turn this is, of
	// which conversation, and which submit made it; SubmissionID is absent for
	// a turn that has none (v24 delta, section 2).
	TurnID         string `json:"turn_id,omitempty"`
	ConversationID string `json:"conversation_id,omitempty"`
	SubmissionID   string `json:"submission_id,omitempty"`
	// AnswerRef is the content ref of the bytes a later turn's history would
	// carry as this turn's answer; present exactly for an approved,
	// overridden or solo_complete turn (v24 delta, section 2).
	AnswerRef *string `json:"answer_ref,omitempty"`
}

// ContentRef is the content ref of stored tool evidence with the given
// SHA-256: the ref the content request pages.
func ContentRef(sha256 string) string { return "content:" + sha256 }

// EvidenceRequest asks for a page of a turn's tool, referee, evidence and
// change-set events, oldest first.
type EvidenceRequest struct {
	TurnID string  `json:"turn_id"`
	Cursor *string `json:"cursor,omitempty"`
	Limit  *int    `json:"limit,omitempty"`
}

// EvidenceItem is one journaled event of the turn. Data is the event's
// payload as journaled: it names bytes by SHA-256 (args_sha256, sha256,
// reason_sha256, base_sha256, new_sha256) and never carries them, so an item
// stays small whatever the evidence's size; ContentRef of a hash gives the
// ref that pages the bytes.
type EvidenceItem struct {
	Seq  int64           `json:"seq"`
	Kind string          `json:"kind"`
	Data json.RawMessage `json:"data"`
}

// EvidenceReply is one page of EvidenceItems in journal order. NextCursor
// resumes after the last item; absent when the page is the last.
type EvidenceReply struct {
	Items      []EvidenceItem `json:"items"`
	NextCursor *string        `json:"next_cursor,omitempty"`
}

type TranscriptRequest struct {
	TurnID string  `json:"turn_id"`
	Cursor *string `json:"cursor,omitempty"`
	Limit  *int    `json:"limit,omitempty"`
}

type TranscriptItem struct {
	ID      string `json:"id"`
	Ref     string `json:"ref"`
	SHA256  string `json:"sha256"`
	ByteLen int64  `json:"byte_len"`
}

type TranscriptReply struct {
	Items      []TranscriptItem `json:"items"`
	NextCursor *string          `json:"next_cursor,omitempty"`
}

type ContentRequest struct {
	Ref    string `json:"ref"`
	Offset int64  `json:"offset"`
	Limit  int64  `json:"limit"`
}

type ContentReply struct {
	Ref    string `json:"ref"`
	Offset int64  `json:"offset"`
	Data   string `json:"data"`
	Total  int64  `json:"total"`
	SHA256 string `json:"sha256"`
}

type SubscribeRequest struct {
	SinceSeq int64 `json:"since_seq"`
}

type SubscribeReply struct {
	OK          bool  `json:"ok"`
	LiveFromSeq int64 `json:"live_from_seq"`
}

type UnsubscribeRequest struct{}

type UnsubscribeReply struct {
	OK bool `json:"ok"`
}

type ConversationsRequest struct {
	Workspace *string `json:"workspace,omitempty"`
	Cursor    *string `json:"cursor,omitempty"`
	Limit     *int    `json:"limit,omitempty"`
	// IncludeHidden asks for the inclusive listing (v22 section 3). The engine
	// reads the member from the request's own bytes, not through this field.
	IncludeHidden bool `json:"include_hidden,omitempty"`
}

type ConversationSummary struct {
	ID        string  `json:"id"`
	CreatedAt string  `json:"created_at"`
	Workspace *string `json:"workspace"`
	// LastSubmittedAt is null for a conversation with no turn (v24 delta,
	// section 3); a client that reads it into a string reads the empty string.
	LastSubmittedAt *string `json:"last_submitted_at"`
	TurnCount       int     `json:"turn_count"`
	Running         bool    `json:"running"`
	Preview         string  `json:"preview"`
	// Name is what the list says of the conversation's name: not at all (the
	// member is missing), none (null), or the text.
	Name ListedName `json:"name,omitzero"`
	// Hidden is on every item of an inclusive listing but one that, alone on
	// its page, did not fit with it; nil is "the list does not say", not false.
	// A default listing never carries it.
	Hidden *bool `json:"hidden,omitempty"`
	// Parent is the fork point of a child conversation; absent for a root
	// (v24 delta, section 3).
	Parent *ConversationParent `json:"parent,omitempty"`
	// SandboxOptOut is true for a conversation whose newest conversation_sandbox
	// row sets the opt-out; omitted otherwise (v26 delta, section 3).
	SandboxOptOut bool `json:"sandbox_opt_out,omitempty"`
	// Tip is the id of the conversation's last turn; omitted when the
	// conversation has no tip (v28 delta, section 3).
	Tip string `json:"tip,omitempty"`
}

// ConversationParent is the fork point of a child conversation: the parent
// and the parent's turn it was forked at.
type ConversationParent struct {
	ConversationID string `json:"conversation_id"`
	TurnID         string `json:"turn_id"`
}

// ListedName keeps apart the three things an item of conversations can say of
// a name: the member is missing (the zero value, "the list does not say"), it
// is null (Listed, Text nil: "no name"), or it is the text.
type ListedName struct {
	Listed bool
	Text   *string
}

// IsZero reports a missing member, which omitzero leaves off the item.
func (n ListedName) IsZero() bool { return !n.Listed }

func (n ListedName) MarshalJSON() ([]byte, error) { return json.Marshal(n.Text) }

func (n *ListedName) UnmarshalJSON(data []byte) error {
	n.Listed = true
	n.Text = nil
	return json.Unmarshal(data, &n.Text)
}

type ConversationsReply struct {
	Items      []ConversationSummary `json:"items"`
	NextCursor *string               `json:"next_cursor,omitempty"`
}

// WorkspacesRequest asks for a page of the workspaces that have a
// conversation (v21 section 3).
type WorkspacesRequest struct {
	Cursor *string `json:"cursor,omitempty"`
	Limit  *int    `json:"limit,omitempty"`
	// IncludeHidden asks for the inclusive listing (v22 section 3). The engine
	// reads the member from the request's own bytes, not through this field.
	IncludeHidden bool `json:"include_hidden,omitempty"`
}

// WorkspaceItem is one workspace. Workspace is null for the conversations that
// have none. LastSubmittedAt is the latest submission of any turn of any of
// them, in UTC in RFC 3339 form with the fraction the journal recorded, or null.
type WorkspaceItem struct {
	Workspace       *string `json:"workspace"`
	Conversations   int     `json:"conversations"`
	LastSubmittedAt *string `json:"last_submitted_at"`
	Running         bool    `json:"running"`
	// HiddenConversations is on every item of an inclusive listing: how many
	// of the workspace's conversations are hidden. A default listing never
	// carries it.
	HiddenConversations *int `json:"hidden_conversations,omitempty"`
}

type WorkspacesReply struct {
	Items      []WorkspaceItem `json:"items"`
	NextCursor *string         `json:"next_cursor,omitempty"`
}

type ConversationRequest struct {
	ID string `json:"id"`
}

// ConversationNameRequest is what a client sends to read (Name nil), set or
// remove (Name empty after trimming) a conversation's name. The engine reads
// the body from its own bytes, not through this type.
type ConversationNameRequest struct {
	ID   string  `json:"id"`
	Name *string `json:"name,omitempty"`
}

// ConversationSelectRequest asks which conversation a text the operator gave
// is: an id, a prefix of one, or a name looked up from Workspace.
type ConversationSelectRequest struct {
	Selector  string `json:"selector"`
	Workspace string `json:"workspace"`
}

// ConversationSelectReply is the full id of the one conversation selected.
type ConversationSelectReply struct {
	ID string `json:"id"`
}

// ConversationNameReply is the reply to both a read and a change: the
// conversation's name now (null when it has none, always present) and the seq
// of the newest change of its name, 0 when it was never changed.
type ConversationNameReply struct {
	ID   string  `json:"id"`
	Name *string `json:"name"`
	Seq  int64   `json:"seq"`
}

// ConversationHiddenRequest is what a client sends to read (Hidden nil) or set
// whether a conversation is hidden. The engine reads the body from its own
// bytes, not through this type.
type ConversationHiddenRequest struct {
	ID     string `json:"id"`
	Hidden *bool  `json:"hidden,omitempty"`
}

// ConversationHiddenReply is the reply to both a read and a set: whether the
// conversation is hidden now and the seq of the newest change of that, 0 when
// it was never changed.
type ConversationHiddenReply struct {
	ID     string `json:"id"`
	Hidden bool   `json:"hidden"`
	Seq    int64  `json:"seq"`
}

// WorkspaceHiddenRequest is what a client sends to hide or show every
// conversation a workspace has now. Workspace nil stands for the conversations
// with no workspace. The engine reads the body from its own bytes, not through
// this type.
type WorkspaceHiddenRequest struct {
	Workspace *string `json:"workspace"`
	Hidden    bool    `json:"hidden"`
}

// WorkspaceHiddenReply carries the two values as sent and how many
// conversations a row was stored for.
type WorkspaceHiddenReply struct {
	Workspace *string `json:"workspace"`
	Hidden    bool    `json:"hidden"`
	Changed   int     `json:"changed"`
}

type ConversationTurnSummary struct {
	ID          string `json:"id"`
	State       string `json:"state"`
	ReviewCount *int   `json:"review_count,omitempty"`
	// SubmissionID is the submit that made the turn; absent for a turn that
	// has none (v24 delta, section 2).
	SubmissionID string `json:"submission_id,omitempty"`
}

type ConversationReply struct {
	ID string `json:"id"`
	// Turns is the complete turn list; paging for the turn list is not specified in the design.
	// The frame cap (MaxFrameBytes) bounds the reply size; a turn list that does not fit
	// is refused with error{code: "frame"} as specified in the v4 delta's Framing section.
	Turns []ConversationTurnSummary `json:"turns"`
	// Parent is the fork point of a child conversation, absent for a root;
	// Inherited is the count of inherited turns, present for a child (v24
	// delta, section 3). A child forked at its parent's first turn inherits
	// none of the grandparent's, so a count of 0 is still sent.
	Parent    *ConversationParent `json:"parent,omitempty"`
	Inherited *int                `json:"inherited,omitempty"`
	// SandboxOptOut is true when the conversation has the sandbox opt-out;
	// omitted otherwise (v26 delta, section 3).
	SandboxOptOut bool `json:"sandbox_opt_out,omitempty"`
}

// Event body types

type EvRunOpened struct {
	RunID      string `json:"run_id"`
	RosterHash string `json:"roster_hash"`
}

type EvProbeStarted struct {
	Participant string `json:"participant"`
}

type EvProbeFinished struct {
	Participant string  `json:"participant"`
	Outcome     string  `json:"outcome"`
	Detail      *string `json:"detail,omitempty"`
}

type EvEngineStarted struct {
	RunID             string   `json:"run_id"`
	ManifestHash      string   `json:"manifest_hash"`
	RosterHash        string   `json:"roster_hash"`
	RecoveredAttempts int      `json:"recovered_attempts"`
	UncertainCapacity []string `json:"uncertain_capacity"`
	OrphanedHolds     []Hold   `json:"orphaned_holds"`
	Unprobed          []string `json:"unprobed"`
	// Cooldowns are the records read from the journal that stop an endpoint of
	// the roster; UnmatchedCooldowns those that match none.
	Cooldowns          []CooldownRecord `json:"cooldowns,omitempty"`
	UnmatchedCooldowns []CooldownRecord `json:"unmatched_cooldowns,omitempty"`
	// SuspendedRows are the member_health rows that are not healthy.
	SuspendedRows []EvMemberHealth `json:"suspended_rows,omitempty"`
	// ReloadID is present when the run was started by a reload (v12 delta,
	// section 3).
	ReloadID string `json:"reload_id,omitempty"`
}

// CooldownRecord is one cooldowns row as an event lists it.
type CooldownRecord struct {
	ScopeKey  string  `json:"scope_key"`
	Identity  string  `json:"identity"`
	Model     string  `json:"model"`
	NotBefore *string `json:"not_before,omitempty"`
	Unbounded bool    `json:"unbounded,omitempty"`
	Cause     string  `json:"cause"`
}

// EvCooldown reports a cooldown recorded or extended for a rate-limit scope.
type EvCooldown struct {
	ScopeKey  string  `json:"scope_key"`
	Model     string  `json:"model"`
	NotBefore *string `json:"not_before,omitempty"`
	Unbounded bool    `json:"unbounded,omitempty"`
	Cause     string  `json:"cause"`
}

// EvCooldownCleared reports a cooldown record deleted by the operator.
type EvCooldownCleared struct {
	ScopeKey string `json:"scope_key"`
	Identity string `json:"identity"`
	Model    string `json:"model"`
	By       string `json:"by"`
}

// EvReviewerExcused reports a reviewer left out of a round (v10 delta, section
// 5). AttemptID is absent when no attempt was created.
type EvReviewerExcused struct {
	TurnID      string  `json:"turn_id"`
	Round       int     `json:"round"`
	Participant string  `json:"participant"`
	Cause       string  `json:"cause"`
	AttemptID   *string `json:"attempt_id,omitempty"`
}

// Excusal is one reviewer excused in one round, as a turn reply carries it.
type Excusal struct {
	Participant string `json:"participant"`
	Cause       string `json:"cause"`
	Round       int    `json:"round"`
}

// EvHealthCheck reports one background health check of a suspended row. Status
// is the HTTP status of the response; zero when none was received.
type EvHealthCheck struct {
	EndpointName string `json:"endpoint_name"`
	Model        string `json:"model"`
	OK           bool   `json:"ok"`
	Status       int    `json:"status"`
}

// EvMemberHealth reports a change of a member_health row: a member row, or an
// endpoint row whose model is "*".
type EvMemberHealth struct {
	EndpointName string  `json:"endpoint_name"`
	Model        string  `json:"model"`
	State        string  `json:"state"`
	Cause        string  `json:"cause,omitempty"`
	Since        *string `json:"since,omitempty"`
	Streak       int     `json:"streak"`
	NextCheck    *string `json:"next_check,omitempty"`
	Generation   int64   `json:"generation"`
}

type EvEngineStopping struct {
	RunID string `json:"run_id"`
	// ReloadID is present when the stop is the first half of a reload (v12
	// delta, section 3).
	ReloadID string `json:"reload_id,omitempty"`
}

type EvTurnSubmitted struct {
	TurnID          string  `json:"turn_id"`
	SubmissionID    string  `json:"submission_id"`
	Preset          string  `json:"preset"`
	QuickProfile    *string `json:"quick_profile,omitempty"`
	EstimatedTokens int64   `json:"estimated_tokens"`
	ConversationID  string  `json:"conversation_id"`
	// RetryOf is the turn this one retries; absent for an ordinary turn.
	RetryOf string `json:"retry_of,omitempty"`
}

// ExcludedCandidate is a candidate the evaluation found inadmissible, with
// its refusal.
type ExcludedCandidate struct {
	Preset  string `json:"preset"`
	Refusal string `json:"refusal"`
}

// ModeSelection is the immutable record of how a turn's preset was chosen
// (v11 delta, section 6): the members of mode_selected after the turn id, and
// of the turn reply's selection.
type ModeSelection struct {
	Preset string `json:"preset"`
	// By is selector, only_candidate or fallback; Cause says why a fallback
	// was chosen.
	By    string `json:"by"`
	Cause string `json:"cause,omitempty"`
	// Offered is the candidates listed to the selector, or evaluated as
	// admissible when none was asked; Excluded each inadmissible one.
	Offered  []string            `json:"offered"`
	Excluded []ExcludedCandidate `json:"excluded"`
	Fallback string              `json:"fallback"`
	// Context is the configured context and ContextSent what a request
	// carried, "none" when no request was sent.
	Context     string `json:"context"`
	ContextSent string `json:"context_sent"`
	AttemptID   string `json:"attempt_id,omitempty"`
	// ReasonSHA256 is the content reference of the selector's reason.
	ReasonSHA256 string `json:"reason_sha256,omitempty"`
}

// EvModeSelected is the mode_selected event, written before any participant
// attempt of the turn.
type EvModeSelected struct {
	TurnID string `json:"turn_id"`
	ModeSelection
}

type EvConversationCreated struct {
	ConversationID string `json:"conversation_id"`
	// FromTurn is the fork point of a conversation made by
	// conversation_create with from_turn (v24 delta, section 3).
	FromTurn string `json:"from_turn,omitempty"`
}

type EvTurnState struct {
	TurnID string  `json:"turn_id"`
	State  string  `json:"state"`
	Reason *string `json:"reason,omitempty"`
	// Excused is every reviewer left out of a round of the turn, in round and
	// then roster order; absent when none was (v10 delta, section 5).
	Excused []Excusal `json:"excused,omitempty"`
}

type EvParticipantState struct {
	Participant string  `json:"participant"`
	State       string  `json:"state"`
	Detail      *string `json:"detail,omitempty"`
}

type EvAttemptBegun struct {
	AttemptID             string  `json:"attempt_id"`
	Participant           string  `json:"participant"`
	Phase                 string  `json:"phase"`
	Epoch                 int64   `json:"epoch"`
	Deadline              string  `json:"deadline"`
	MaxOutputTokens       int64   `json:"max_output_tokens"`
	EstimatedPromptTokens int64   `json:"estimated_prompt_tokens"`
	RepairOf              *string `json:"repair_of,omitempty"`
}

type EvAttemptCompleted struct {
	AttemptID       string         `json:"attempt_id"`
	Status          string         `json:"status"`
	ScrubCount      int            `json:"scrub_count"`
	TransportStatus string         `json:"transport_status"`
	Usage           *ReportedUsage `json:"usage,omitempty"`
}

type EvAttemptUnknown struct {
	AttemptID string `json:"attempt_id"`
}

// EvAttemptWait reports a retried result: the attempt waits delay_ms for retry
// n. ServerWaitMs is the wait the server stated, when it stated one.
type EvAttemptWait struct {
	AttemptID       string `json:"attempt_id"`
	N               int    `json:"n"`
	Class           string `json:"class"`
	TransportStatus string `json:"transport_status"`
	DelayMs         int64  `json:"delay_ms"`
	ServerWaitMs    *int64 `json:"server_wait_ms,omitempty"`
}

type EvMessageAppended struct {
	MsgID   string `json:"msg_id"`
	TurnID  string `json:"turn_id"`
	Phase   string `json:"phase"`
	Sender  string `json:"sender"`
	SHA256  string `json:"sha256"`
	ByteLen int64  `json:"byte_len"`
}

// EvDeliberation is the payload of the five deliberate-turn events.
type EvDeliberation struct {
	TurnID string `json:"turn_id"`
}

type EvCandidateFrozen struct {
	TurnID        string `json:"turn_id"`
	CandidateHash string `json:"candidate_hash"`
}

type EvVerdictRecorded struct {
	VerdictID        string `json:"verdict_id"`
	AttemptID        string `json:"attempt_id"`
	Parsed           bool   `json:"parsed"`
	ValidationStatus string `json:"validation_status"`
}

type EvVerdictsDelivered struct {
	TurnID     string   `json:"turn_id"`
	Recipients []string `json:"recipients"`
}

type EvBlockOpened struct {
	BlockID  string `json:"block_id"`
	Severity string `json:"severity"`
}

type EvBlockState struct {
	BlockID string `json:"block_id"`
	State   string `json:"state"`
}

type EvCapacity struct {
	Pool          string  `json:"pool"`
	HeldByAttempt string  `json:"held_by_attempt"`
	State         string  `json:"state"`
	How           *string `json:"how,omitempty"`
	Reason        *string `json:"reason,omitempty"`
}

type EvDeadline struct {
	TurnID      string  `json:"turn_id"`
	Kind        string  `json:"kind"`
	AttemptID   *string `json:"attempt_id,omitempty"`
	RemainingMs int64   `json:"remaining_ms"`
}

type EvBudget struct {
	TurnID      string  `json:"turn_id"`
	Budget      string  `json:"budget"`
	Participant *string `json:"participant,omitempty"`
	Admission   *int64  `json:"admission,omitempty"`
	Estimated   *int64  `json:"estimated,omitempty"`
	Limit       int64   `json:"limit"`
}

type EvBudgetEstimateExceeded struct {
	TurnID    string `json:"turn_id"`
	AttemptID string `json:"attempt_id"`
	Estimated int64  `json:"estimated"`
	Reported  int64  `json:"reported"`
}

type EvBudgetExhausted struct {
	TurnID  string `json:"turn_id"`
	Charged int64  `json:"charged"`
	Limit   int64  `json:"limit"`
}

type EvOverride struct {
	TurnID string `json:"turn_id"`
	Reason string `json:"reason"`
}

// String constants for request types
const (
	RequestHello         = "hello"
	RequestStatus        = "status"
	RequestSubmit        = "submit"
	RequestCancel        = "cancel"
	RequestOverride      = "override"
	RequestRelease       = "release"
	RequestResume        = "resume"
	RequestSuspend       = "suspend"
	RequestTurn          = "turn"
	RequestTranscript    = "transcript"
	RequestContent       = "content"
	RequestSubscribe     = "subscribe"
	RequestUnsubscribe   = "unsubscribe"
	RequestConversations = "conversations"
	RequestConversation  = "conversation"
	RequestReviews       = "reviews"
	RequestApply         = "apply"
	RequestDiscard       = "discard"
	RequestEvidence      = "evidence"
	RequestDeliberation  = "deliberation"
	// RequestConversationName reads, sets or removes a conversation's name
	// (v21 section 2).
	RequestConversationName = "conversation_name"
	// RequestConversationHidden reads or sets whether a conversation is
	// hidden (v22 section 2).
	RequestConversationHidden = "conversation_hidden"
	// RequestWorkspaceHidden hides or shows every conversation a workspace has
	// now (v22 section 2).
	RequestWorkspaceHidden = "workspace_hidden"
	// RequestConversationSelect resolves an id, a prefix or a name to one
	// conversation (v21 section 2).
	RequestConversationSelect = "conversation_select"
	// RequestWorkspaces lists the workspaces that have a conversation (v21
	// section 3).
	RequestWorkspaces = "workspaces"
	// RequestSubmission looks a submit up, or closes its id (v24 delta,
	// section 2). Not served yet.
	RequestSubmission = "submission"
	// RequestConversationCreate creates a conversation, a root or a fork (v24
	// delta, section 3).
	RequestConversationCreate = "conversation_create"
	// RequestPreset reads what a preset is under the run's manifest (v24
	// delta, section 4). Not served yet.
	RequestPreset = "preset"
	// RequestConversationSandbox reads, sets or removes a conversation's
	// sandbox opt-out (v26 delta, section 3).
	RequestConversationSandbox = "conversation_sandbox"
)

// String constants for error codes
const (
	ErrorCodeProtocol            = "protocol"
	ErrorCodeStopping            = "stopping"
	ErrorCodeBusy                = "busy"
	ErrorCodeOrphanedHolds       = "orphaned_holds"
	ErrorCodeQuickProfileUnknown = "quick_profile_unknown"
	ErrorCodePresetInvalid       = "preset_invalid"
	ErrorCodeUnprobed            = "unprobed"
	ErrorCodePolicy              = "policy"
	ErrorCodeBudget              = "budget"
	ErrorCodeProvisional         = "provisional"
	ErrorCodeNotIncomplete       = "not_incomplete"
	ErrorCodeReasonRequired      = "reason_required"
	ErrorCodeNoHold              = "no_hold"
	ErrorCodeAmbiguous           = "ambiguous"
	ErrorCodeNoSuchHold          = "no_such_hold"
	ErrorCodeFrame               = "frame"
	ErrorCodeLagging             = "lagging"
	ErrorCodeSubmissionConflict  = "submission_conflict"
	ErrorCodeInternal            = "internal"
	ErrorCodeNotOpen             = "not_open"
	ErrorCodeNotFound            = "not_found"
	ErrorCodeBadRequest          = "bad_request"
	ErrorCodeProbing             = "probing"
	ErrorCodeWorkspaceMismatch   = "workspace_mismatch"
	ErrorCodeMaxRounds           = "max_rounds"
	ErrorCodeEgress              = "egress"
	ErrorCodeBaseChanged         = "base_changed"
	ErrorCodeWorkspaceMissing    = "workspace_missing"
	ErrorCodeNotAppliable        = "not_appliable"
	ErrorCodeAttachment          = "attachment"
	ErrorCodeInvalidName         = "invalid_name"
	ErrorCodeNoSuchParticipant   = "no_such_participant"
	ErrorCodeNoSuchMember        = "no_such_member"
	ErrorCodeNoSuchEndpoint      = "no_such_endpoint"
	ErrorCodeNoSuchScope         = "no_such_scope"
	ErrorCodeAuthorUnavailable   = "author_unavailable"
	ErrorCodeParticipantUnavail  = "participant_unavailable"
	ErrorCodeNotRetryable        = "not_retryable"
	ErrorCodeSubmissionClosed    = "submission_closed"
	ErrorCodeConfigChanged       = "configuration_changed"
	// ErrorCodeTipChanged refuses a submit whose require_tip is not the
	// conversation's tip (v28 delta, section 2).
	ErrorCodeTipChanged       = "tip_changed"
	ErrorCodeCreationConflict = "creation_conflict"
	ErrorCodeNotForkable      = "not_forkable"
	// ErrorCodeSandboxOptOutNotPermitted refuses an opt-out the roster's
	// tools.exec.conversation_opt_out does not permit (v26 delta, section 3).
	ErrorCodeSandboxOptOutNotPermitted = "sandbox_opt_out_not_permitted"
	// ErrorCodeSoloExecUnsandboxed refuses a submit with a solo preset that
	// holds exec to a conversation whose turn would be recorded none (v26
	// delta, section 5).
	ErrorCodeSoloExecUnsandboxed = "solo_exec_unsandboxed"
	// ErrorCodeSoloLocalServerUnsandboxed is the like refusal for a solo
	// preset that grants a local server with a turn instance (v26 delta,
	// section 6).
	ErrorCodeSoloLocalServerUnsandboxed = "solo_local_server_unsandboxed"
)

// The reasons of an invalid_name error (v21 section 2, "The text").
const (
	NameReasonMalformed        = "malformed"
	NameReasonControlCharacter = "control_character"
	NameReasonTooLong          = "too_long"
)

// String constants for event kinds
const (
	EventKindRunOpened              = "run_opened"
	EventKindProbeStarted           = "probe_started"
	EventKindProbeFinished          = "probe_finished"
	EventKindEngineStarted          = "engine_started"
	EventKindEngineStopping         = "engine_stopping"
	EventKindTurnSubmitted          = "turn_submitted"
	EventKindTurnState              = "turn_state"
	EventKindParticipantState       = "participant_state"
	EventKindAttemptBegun           = "attempt_begun"
	EventKindAttemptCompleted       = "attempt_completed"
	EventKindAttemptUnknown         = "attempt_unknown"
	EventKindAttemptWait            = "attempt_wait"
	EventKindCooldown               = "cooldown"
	EventKindCooldownCleared        = "cooldown_cleared"
	EventKindMemberHealth           = "member_health"
	EventKindHealthCheck            = "health_check"
	EventKindReviewerExcused        = "reviewer_excused"
	EventKindMessageAppended        = "message_appended"
	EventKindCandidateFrozen        = "candidate_frozen"
	EventKindVerdictRecorded        = "verdict_recorded"
	EventKindVerdictsDelivered      = "verdicts_delivered"
	EventKindBlockOpened            = "block_opened"
	EventKindBlockState             = "block_state"
	EventKindCapacity               = "capacity"
	EventKindDeadline               = "deadline"
	EventKindBudget                 = "budget"
	EventKindBudgetEstimateExceeded = "budget_estimate_exceeded"
	EventKindBudgetExhausted        = "budget_exhausted"
	EventKindOverride               = "override"
	EventKindConversationCreated    = "conversation_created"
	// EventKindConversationSandboxChanged is sent when a conversation's
	// sandbox opt-out is written (v26 delta, section 3).
	EventKindConversationSandboxChanged = "conversation_sandbox_changed"

	// Tool, referee, evidence and change-set state (v5 delta section 6). The
	// web referee's decision has a kind of its own: referee_decision is the
	// bash referee's (v7 delta).
	EventKindToolCallAccepted   = "tool_call_accepted"
	EventKindToolResult         = "tool_result"
	EventKindObservation        = "observation"
	EventKindStaged             = "staged"
	EventKindUnstaged           = "unstaged"
	EventKindWebRefereeDecision = "web_referee_decision"
	EventKindRefereeDecision    = "referee_decision"
	EventKindVerdictEvidence    = "verdict_evidence"
	EventKindChangeSetFrozen    = "change_set_frozen"
	EventKindApplyStarted       = "apply_started"
	EventKindApplyFile          = "apply_file"
	EventKindApplyFinished      = "apply_finished"
	EventKindApplyRecovered     = "apply_recovered"
	EventKindChangeSetDiscarded = "change_set_discarded"

	// Command evidence (v7 delta, section 8): a bash call with its referee
	// decision, the command, and its result or the outcome that delivered none.
	EventKindRefereeRead               = "referee_read"
	EventKindExecCall                  = "exec_call"
	EventKindExecResult                = "exec_result"
	EventKindExecAbandoned             = "exec_abandoned"
	EventKindExecContainmentUnverified = "exec_containment_unverified"

	// MCP calls and effect sets (v9 delta, sections 4, 5 and 10). A call's
	// events carry its server, tool, referee decision and outcome; an
	// effect's events carry the effect id and its state, and name bytes by
	// SHA-256, never carrying them.
	EventKindMCPCall      = "mcp_call"
	EventKindMCPResult    = "mcp_result"
	EventKindMCPError     = "mcp_error"
	EventKindMCPAbandoned = "mcp_abandoned"
	// EventKindToolCallResolved carries the resolved record of an mcp_call
	// (v13 delta, section 5): the server and tool the call stands for. A client
	// that does not know the kind ignores it.
	EventKindToolCallResolved   = "tool_call_resolved"
	EventKindEffectSetCreated   = "effect_set_created"
	EventKindEffectSkipped      = "effect_skipped"
	EventKindEffectDispatch     = "effect_dispatch"
	EventKindEffectOutcome      = "effect_outcome"
	EventKindEffectAcknowledged = "effect_acknowledged"
	EventKindEffectSetDiscarded = "effect_set_discarded"

	// Deliberate-turn events (v8 delta, section 5).
	EventKindProposalsDispatched   = "proposals_dispatched"
	EventKindProposalsComplete     = "proposals_complete"
	EventKindCritiquesDispatched   = "critiques_dispatched"
	EventKindCritiquesComplete     = "critiques_complete"
	EventKindIntegrationDispatched = "integration_dispatched"

	// EventKindAuthorTools carries an author tool account (v5 addendum 1,
	// section 4). A client that does not know the kind ignores it.
	EventKindAuthorTools = "author_tools"
	// EventKindModeSelected records how a selected turn's preset was chosen
	// (v11 delta, section 6). A client that does not know the kind ignores it.
	EventKindModeSelected = "mode_selected"
)

// EvidenceEventKinds are the event kinds an evidence request returns.
var EvidenceEventKinds = []string{
	EventKindToolCallAccepted,
	EventKindToolResult,
	EventKindObservation,
	EventKindStaged,
	EventKindUnstaged,
	EventKindWebRefereeDecision,
	EventKindRefereeDecision,
	EventKindVerdictEvidence,
	EventKindChangeSetFrozen,
	EventKindApplyStarted,
	EventKindApplyFile,
	EventKindApplyFinished,
	EventKindApplyRecovered,
	EventKindChangeSetDiscarded,
	EventKindRefereeRead,
	EventKindExecCall,
	EventKindExecResult,
	EventKindExecAbandoned,
	EventKindExecContainmentUnverified,
	EventKindMCPCall,
	EventKindMCPResult,
	EventKindMCPError,
	EventKindMCPAbandoned,
	EventKindToolCallResolved,
	EventKindEffectSetCreated,
	EventKindEffectSkipped,
	EventKindEffectDispatch,
	EventKindEffectOutcome,
	EventKindEffectAcknowledged,
	EventKindEffectSetDiscarded,
}

var EventKinds = []string{
	EventKindRunOpened,
	EventKindProbeStarted,
	EventKindProbeFinished,
	EventKindEngineStarted,
	EventKindEngineStopping,
	EventKindTurnSubmitted,
	EventKindTurnState,
	EventKindParticipantState,
	EventKindAttemptBegun,
	EventKindAttemptCompleted,
	EventKindAttemptUnknown,
	EventKindAttemptWait,
	EventKindCooldown,
	EventKindCooldownCleared,
	EventKindMemberHealth,
	EventKindHealthCheck,
	EventKindReviewerExcused,
	EventKindMessageAppended,
	EventKindCandidateFrozen,
	EventKindVerdictRecorded,
	EventKindVerdictsDelivered,
	EventKindBlockOpened,
	EventKindBlockState,
	EventKindCapacity,
	EventKindDeadline,
	EventKindBudget,
	EventKindBudgetEstimateExceeded,
	EventKindBudgetExhausted,
	EventKindOverride,
	EventKindConversationCreated,
	EventKindConversationSandboxChanged,
	EventKindToolCallAccepted,
	EventKindToolResult,
	EventKindObservation,
	EventKindStaged,
	EventKindUnstaged,
	EventKindWebRefereeDecision,
	EventKindRefereeDecision,
	EventKindVerdictEvidence,
	EventKindChangeSetFrozen,
	EventKindApplyStarted,
	EventKindApplyFile,
	EventKindApplyFinished,
	EventKindApplyRecovered,
	EventKindChangeSetDiscarded,
	EventKindRefereeRead,
	EventKindExecCall,
	EventKindExecResult,
	EventKindExecAbandoned,
	EventKindExecContainmentUnverified,
	EventKindMCPCall,
	EventKindMCPResult,
	EventKindMCPError,
	EventKindMCPAbandoned,
	EventKindToolCallResolved,
	EventKindEffectSetCreated,
	EventKindEffectSkipped,
	EventKindEffectDispatch,
	EventKindEffectOutcome,
	EventKindEffectAcknowledged,
	EventKindEffectSetDiscarded,
	EventKindProposalsDispatched,
	EventKindProposalsComplete,
	EventKindCritiquesDispatched,
	EventKindCritiquesComplete,
	EventKindIntegrationDispatched,
	EventKindAuthorTools,
}

// FeatureRetry is the hello feature of retry (v23 delta, section 2).
const FeatureRetry = "retry"

// FeatureCacheUsage is the hello feature of cache_read_tokens and
// cache_write_tokens in an attempt's usage in the turn reply (v25 delta,
// section 5).
const FeatureCacheUsage = "cache_usage"

// The hello features of v24 (delta, section 5). hello does not list them
// until the engine has the whole of each.
const (
	// FeatureSubmissions: the submission request, submission_closed, and
	// turn_id, conversation_id, submission_id and answer_ref in replies.
	FeatureSubmissions = "submissions"
	// FeatureForks: conversation_create, parent and inherited.
	FeatureForks = "forks"
	// FeaturePresets: the preset request, require_manifest_hash and
	// fits_without_history.
	FeaturePresets = "presets"
)

// FeatureConversationSandbox is the hello feature of the conversation_sandbox
// request, its event and the members that go with them (v26 delta, section 7,
// "Discovery").
const FeatureConversationSandbox = "conversation_sandbox"

// FeatureCanaryPublic is the hello feature of canary_public, the member of a
// web call's tool_result event that says check 1 passed the call by the public
// set (v27 delta, section 6, "Discovery").
const FeatureCanaryPublic = "canary_public"

// FeatureTip is the hello feature of require_tip on submit, the tip_changed
// refusal and the tip member of conversations (v28 delta, section 4). It is
// sent only by an engine that has the whole of section 2 and the member; a
// client must not send require_tip to an engine without it.
const FeatureTip = "tip"

// The outcomes of a submission reply (v24 delta, section 2).
const (
	SubmissionAdmitted = "admitted"
	SubmissionClosed   = "closed"
	SubmissionUnknown  = "unknown"
)

// SubmissionRequest looks a submit up by its id, or with Close closes the id
// so that no turn is ever created for it (v24 delta, section 2).
type SubmissionRequest struct {
	SubmissionID string `json:"submission_id"`
	// Close, when present, is the JSON value true.
	Close bool `json:"close,omitempty"`
}

// SubmissionReply says what became of a submission_id. TurnID and
// ConversationID are present for admitted, ClosedAt for closed.
type SubmissionReply struct {
	SubmissionID   string `json:"submission_id"`
	Outcome        string `json:"outcome"`
	TurnID         string `json:"turn_id,omitempty"`
	ConversationID string `json:"conversation_id,omitempty"`
	ClosedAt       string `json:"closed_at,omitempty"`
}

// ConversationCreateRequest creates a conversation, a root with no turn or,
// with FromTurn, a child forked at that turn (v24 delta, section 3). A member
// that is absent and one that is null are the same.
type ConversationCreateRequest struct {
	CreationID string  `json:"creation_id"`
	Workspace  *string `json:"workspace,omitempty"`
	FromTurn   *string `json:"from_turn,omitempty"`
	Name       *string `json:"name,omitempty"`
}

// ConversationCreateReply names the conversation. Created is false for a
// replay of a stored creation_id. Parent is present for a child.
type ConversationCreateReply struct {
	ConversationID string              `json:"conversation_id"`
	Created        bool                `json:"created"`
	Parent         *ConversationParent `json:"parent,omitempty"`
}

// PresetRequest reads one preset (v24 delta, section 4).
type PresetRequest struct {
	Name string `json:"name"`
}

// PresetReply is a preset as a turn submitted now with its name and no quick
// profile would run under it. Participants are named by id. Every member
// except FileHolding is fixed by ManifestHash for the preset's name;
// FileHolding is not, and is always sent, empty as [] when no server is
// file-holding.
type PresetReply struct {
	Name         string   `json:"name"`
	ManifestHash string   `json:"manifest_hash"`
	Mode         string   `json:"mode"`
	Author       string   `json:"author,omitempty"`
	Proposers    []string `json:"proposers,omitempty"`
	Integrator   string   `json:"integrator,omitempty"`
	// RequiredReviewers and MinReviewers are after the engine's own
	// resolution, including those a deliberate preset implies.
	RequiredReviewers []string `json:"required_reviewers"`
	MinReviewers      int      `json:"min_reviewers"`
	// Tools and ReviewerTools are the grants as the roster spells them.
	Tools            []string `json:"tools"`
	ReviewerTools    []string `json:"reviewer_tools"`
	AllowWebWithRead bool     `json:"allow_web_with_read"`
	NetworkAllow     []string `json:"network_allow"`
	FileHolding      []string `json:"file_holding"`
}
