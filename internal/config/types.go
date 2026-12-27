package config

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"runtime"
	"slices"
	"sort"
	"time"
)

type Duration struct {
	time.Duration
}

func (d *Duration) UnmarshalText(text []byte) error {
	var err error
	d.Duration, err = time.ParseDuration(string(text))
	return err
}

func (d *Duration) MarshalText() ([]byte, error) {
	return []byte(d.String()), nil
}

type Role string

const (
	RoleAuthor   Role = "author"
	RoleReviewer Role = "reviewer"
)

var (
	ErrUnknownPreset       = errors.New("unknown preset")
	ErrUnknownQuickProfile = errors.New("unknown quick profile")
)

type SecretRef struct {
	Source string `toml:"source"` // "env" or "file"
	Name   string `toml:"name"`
}

func (s SecretRef) String() string {
	if s.Source == "env" {
		return "env:" + s.Name
	}
	if s.Source == "file" {
		return "file:" + s.Name
	}
	return "unknown:" + s.Name
}

type Deadlines struct {
	Attempt     *Duration `toml:"attempt"`
	Turn        *Duration `toml:"turn"`
	Delivery    *Duration `toml:"delivery"`
	Provisional *bool     `toml:"provisional"`
}

// DefaultTurnMaxEstimatedTokens is the turn budget when a roster leaves
// turn_max_estimated_tokens unset. The owner's ruling OQ-10 raised it far above
// its first value: an author attempt in a tool loop carries every earlier tool result.
const DefaultTurnMaxEstimatedTokens = 2000000

// Defaults of the deliberate-mode output bounds (v8 section 4).
const (
	DefaultProposerMaxOutputTokens   = 4096
	DefaultCritiqueMaxOutputTokens   = 2048
	DefaultIntegratorMaxOutputTokens = 6144
)

type Budgets struct {
	CalibrationSafety         *float64 `toml:"calibration_safety"`
	MessageOverheadTokens     *int     `toml:"message_overhead_tokens"`
	RequestOverheadTokens     *int     `toml:"request_overhead_tokens"`
	ContextMargin             *float64 `toml:"context_margin"`
	AuthorMaxOutputTokens     *int     `toml:"author_max_output_tokens"`
	ReviewerMaxOutputTokens   *int     `toml:"reviewer_max_output_tokens"`
	ProposerMaxOutputTokens   *int     `toml:"proposer_max_output_tokens"`
	CritiqueMaxOutputTokens   *int     `toml:"critique_max_output_tokens"`
	IntegratorMaxOutputTokens *int     `toml:"integrator_max_output_tokens"`
	DeliveryMaxTokens         *int     `toml:"delivery_max_tokens"`
	TurnMaxEstimatedTokens    *int     `toml:"turn_max_estimated_tokens"`
}

type Revision struct {
	MaxRounds        *int `toml:"max_rounds"`
	MaxRoundsCeiling *int `toml:"max_rounds_ceiling"`
}

type EngineSettings struct {
	StopGrace *Duration `toml:"stop_grace"`
	// MaxOpenTurns bounds the open turns the engine admits (v17 delta,
	// section 2). Nil means the default of 1; it is deliberately not filled
	// by ApplyDefaults so an absent setting leaves the manifest unchanged.
	MaxOpenTurns *int `toml:"max_open_turns"`
}

// DefaultMaxOpenTurns is the value of engine.max_open_turns when absent.
const DefaultMaxOpenTurns = 1

// EffectiveMaxOpenTurns returns engine.max_open_turns, or the default of 1
// when the setting is absent.
func (e EngineSettings) EffectiveMaxOpenTurns() int {
	if e.MaxOpenTurns == nil {
		return DefaultMaxOpenTurns
	}
	return *e.MaxOpenTurns
}

// Retry bounds the retries of one transport attempt (v10 delta, sections 2
// and 8).
type Retry struct {
	Max                  *int      `toml:"max"`                     // default 3
	MaxAfterPossibleWork *int      `toml:"max_after_possible_work"` // default 1, or 0 when max is 0
	Base                 *Duration `toml:"base"`                    // default 1s
	MaxDelay             *Duration `toml:"max_delay"`               // default 60s
	MaxServerWait        *Duration `toml:"max_server_wait"`         // default 120s
}

// Suspend governs when a member or endpoint is suspended and how often a
// suspended one is checked (v10 delta, sections 4 and 8).
type Suspend struct {
	After            *int      `toml:"after"`              // default 3
	CheckInterval    *Duration `toml:"check_interval"`     // default 30s
	CheckMaxInterval *Duration `toml:"check_max_interval"` // default 10m
}

type Pool struct {
	Concurrency           *int      `toml:"concurrency"`
	UncertainReleaseAfter *Duration `toml:"uncertain_release_after"`
}

type Participant struct {
	ID                      string   `toml:"id"`
	Model                   string   `toml:"model"`
	Route                   string   `toml:"route"` // "api" or "cli"
	Endpoint                string   `toml:"endpoint"`
	Binary                  string   `toml:"binary"`
	EligibleRoles           []Role   `toml:"eligible_roles"`
	Pool                    string   `toml:"pool"`
	ContextTokens           *int     `toml:"context_tokens"`
	BytesPerToken           *float64 `toml:"bytes_per_token"`
	AcceptUnknownTruncation *bool    `toml:"accept_unknown_truncation"`
	ReasoningEffort         string   `toml:"reasoning_effort"` // responses_v1 only; see ReasoningEfforts
}

type EndpointProfile struct {
	Name              string               `toml:"name"`
	BaseURL           string               `toml:"base_url"`
	Auth              *SecretRef           `toml:"auth"`
	ExtraHeaders      map[string]SecretRef `toml:"extra_headers"`
	DeclaredLocation  string               `toml:"declared_location"`  // "local", "lan", "corporate", "cloud"
	DeclaredExecution string               `toml:"declared_execution"` // "local", "remote", "unknown"
	DeclaredBilling   string               `toml:"declared_billing"`   // "none", "flat", "metered", "unknown"
	SpendingControl   string               `toml:"spending_control"`   // "", "external"
	NetworkDependency string               `toml:"network_dependency"` // "none", "vpn", "other"
	Dialect           string               `toml:"dialect"`            // DialectChatCompletionsV1, DialectResponsesV1 or DialectAnthropicMessagesV1
	PromptCache       string               `toml:"prompt_cache"`       // anthropic_messages_v1 only: "off", "5m", "1h"; absent is "5m"
	MaxTokensField    string               `toml:"max_tokens_field"`   // "max_tokens", "max_completion_tokens", ""
	Models            []string             `toml:"models"`
	TermsNote         string               `toml:"terms_note"`
	TokensPerByteMax  *float64             `toml:"tokens_per_byte_max"`
	RefereeModel      string               `toml:"referee_model"`    // model for web tool referee
	RefereeEndpoint   string               `toml:"referee_endpoint"` // optional local endpoint for referee
	BadGateway        string               `toml:"bad_gateway"`      // "uncertain" (default) or "server_fault"
	// MaxToolDefinitions is the most tool definitions one request to the
	// endpoint may carry (v13 delta, section 7); absent, nothing is checked.
	MaxToolDefinitions *int `toml:"max_tool_definitions"`

	RateLimitScope    *string `toml:"rate_limit_scope"`     // non-empty name when set; see ScopeKey
	RateLimitPerModel bool    `toml:"rate_limit_per_model"` // default false

	RefereeReasoningEffort string `toml:"referee_reasoning_effort"` // responses_v1 only; see ReasoningEfforts

	// ResolvedReasoningEfforts is the resolved effort of each model named for
	// this endpoint, filled by Roster.ApplyDefaults. TOML cannot set it; read it
	// through ReasoningEffort.
	ResolvedReasoningEfforts map[string]string `toml:"-"`
}

// The dialect names a profile may take.
const (
	DialectChatCompletionsV1   = "chat_completions_v1"
	DialectResponsesV1         = "responses_v1"
	DialectAnthropicMessagesV1 = "anthropic_messages_v1"
)

// The values prompt_cache takes, valid only under DialectAnthropicMessagesV1.
const (
	PromptCacheOff = "off"
	PromptCache5m  = "5m"
	PromptCache1h  = "1h"

	// DefaultPromptCache is the effective prompt_cache of an absent field.
	DefaultPromptCache = PromptCache5m
)

// PromptCacheValues lists the values prompt_cache takes. Absent is not one.
var PromptCacheValues = []string{PromptCacheOff, PromptCache5m, PromptCache1h}

// ReservedMessagesHeaders are the header names that belong to
// DialectAnthropicMessagesV1; extra_headers may not name them, in any case.
var ReservedMessagesHeaders = []string{"x-api-key", "anthropic-version", "content-type", "authorization"}

// EffectivePromptCache is the profile's prompt_cache: the written value, or
// DefaultPromptCache when absent. It is meaningful only under
// DialectAnthropicMessagesV1; under any other dialect it returns the empty
// string, meaning no cache setting.
func (e EndpointProfile) EffectivePromptCache() string {
	if e.Dialect != DialectAnthropicMessagesV1 {
		return ""
	}
	if e.PromptCache == "" {
		return DefaultPromptCache
	}
	return e.PromptCache
}

// DefaultReasoningEffort is the effective effort of an absent
// reasoning_effort or referee_reasoning_effort under responses_v1.
const DefaultReasoningEffort = "high"

// ReasoningEfforts lists the values reasoning_effort and
// referee_reasoning_effort take. Absent is not one of them.
var ReasoningEfforts = []string{"unset", "none", "minimal", "low", "medium", "high", "xhigh", "max"}

// EffectiveReasoningEffort is the effort a roster field means under the given
// dialect: the written value, or DefaultReasoningEffort when absent, under
// responses_v1; the empty string, meaning no effort, otherwise.
func EffectiveReasoningEffort(dialect, written string) string {
	if dialect != DialectResponsesV1 {
		return ""
	}
	if written == "" {
		return DefaultReasoningEffort
	}
	return written
}

// EffectiveReasoningEffort is the participant's effective effort on ep.
func (p Participant) EffectiveReasoningEffort(ep EndpointProfile) string {
	return EffectiveReasoningEffort(ep.Dialect, p.ReasoningEffort)
}

// EffectiveRefereeReasoningEffort is the effective effort of referee requests
// that execute on this endpoint.
func (e EndpointProfile) EffectiveRefereeReasoningEffort() string {
	return EffectiveReasoningEffort(e.Dialect, e.RefereeReasoningEffort)
}

// ReasoningEffort is the resolved effort of model on this endpoint: the value
// the loader recorded, or DefaultReasoningEffort for a model it holds none for
// under responses_v1; empty under the other dialect. A profile built in code
// without the loader holds none, so it answers DefaultReasoningEffort for every
// model under responses_v1.
func (e EndpointProfile) ReasoningEffort(model string) string {
	if e.Dialect != DialectResponsesV1 {
		return ""
	}
	if v, ok := e.ResolvedReasoningEfforts[model]; ok {
		return v
	}
	return DefaultReasoningEffort
}

// RefereeExecutionEndpoint is the endpoint a profile's referee executes on:
// its referee_endpoint when set, the profile itself otherwise.
func (e EndpointProfile) RefereeExecutionEndpoint() string {
	if e.RefereeEndpoint != "" {
		return e.RefereeEndpoint
	}
	return e.Name
}

// effortContribution is one roster entry's say in the effort of a pair.
type effortContribution struct {
	who    string // `participant "id"` or `referee of endpoint "name"`
	effort string
}

// effortContributions groups, by endpoint and model, the contributions to the
// effort of every pair of a responses_v1 endpoint and a model, sorted by who.
func (r *Roster) effortContributions() map[[2]string][]effortContribution {
	dialects := make(map[string]string, len(r.Endpoints))
	byName := make(map[string]EndpointProfile, len(r.Endpoints))
	for _, ep := range r.Endpoints {
		if _, dup := byName[ep.Name]; !dup {
			dialects[ep.Name] = ep.Dialect
			byName[ep.Name] = ep
		}
	}
	out := map[[2]string][]effortContribution{}
	for _, p := range r.Participants {
		if dialects[p.Endpoint] != DialectResponsesV1 {
			continue
		}
		k := [2]string{p.Endpoint, p.Model}
		out[k] = append(out[k], effortContribution{fmt.Sprintf("participant %q", p.ID), p.EffectiveReasoningEffort(byName[p.Endpoint])})
	}
	for _, ep := range r.Endpoints {
		if ep.RefereeModel == "" {
			continue
		}
		run := ep.RefereeExecutionEndpoint()
		exec, ok := byName[run]
		if !ok || exec.Dialect != DialectResponsesV1 {
			continue
		}
		k := [2]string{run, ep.RefereeModel}
		out[k] = append(out[k], effortContribution{fmt.Sprintf("referee of endpoint %q", ep.Name), exec.EffectiveRefereeReasoningEffort()})
	}
	for _, c := range out {
		sort.SliceStable(c, func(i, j int) bool { return c[i].who < c[j].who })
	}
	return out
}

// ReasoningEffort is the resolved effort of a pair of endpoint and model:
// the one effort the roster's contributions agree on, DefaultReasoningEffort
// for a responses_v1 pair the roster names no participant and no referee for,
// empty for an endpoint of the other dialect or one that does not exist. For a
// roster Validate refuses, the first contribution by name stands.
func (r *Roster) ReasoningEffort(endpoint, model string) string {
	for _, ep := range r.Endpoints {
		if ep.Name != endpoint {
			continue
		}
		if ep.Dialect != DialectResponsesV1 {
			return ""
		}
		if c := r.effortContributions()[[2]string{endpoint, model}]; len(c) > 0 {
			return c[0].effort
		}
		return DefaultReasoningEffort
	}
	return ""
}

// BadGatewayServerFault is the bad_gateway value that classes a 502 as a
// server fault.
const BadGatewayServerFault = "server_fault"

// ModeDeliberate is the preset mode in which proposers draft and an
// integrator merges (v8 section 1).
const ModeDeliberate = "deliberate"

type Preset struct {
	Mode              string     `toml:"mode"` // "solo", "review" or "deliberate"
	Author            string     `toml:"author"`
	Proposers         []string   `toml:"proposers"`  // deliberate only
	Integrator        string     `toml:"integrator"` // deliberate only
	RequiredReviewers []string   `toml:"required_reviewers"`
	Tools             []string   `toml:"tools"`               // subset of ["read", "web", "write"] for author
	ReviewerTools     []string   `toml:"reviewer_tools"`      // subset of ["read", "web"] for reviewers
	AllowWebWithRead  *bool      `toml:"allow_web_with_read"` // per-preset override for allow_web_with_read
	NetworkAllow      []string   `toml:"network_allow"`       // replaces tools.exec.network_allow for this preset
	Deadlines         *Deadlines `toml:"deadlines"`
	Budgets           *Budgets   `toml:"budgets"`
	Revision          *Revision  `toml:"revision"`
	// MinReviewers is the fewest required reviewers that may approve once
	// others are excused (v10 delta, section 5); absent, every one of them.
	MinReviewers *int `toml:"min_reviewers"`
	// Description is written by the operator for the selector's candidate
	// list (v11 delta, section 2); at most 200 bytes.
	Description string `toml:"description"`
	// MCPDeferred names the MCP servers whose tools the preset offers by
	// index rather than as provider tools (v13 delta, section 2).
	MCPDeferred []string `toml:"mcp_deferred"`
}

// EffectiveMinReviewers is min_reviewers, or, when absent, the number of
// required reviewers.
func (p Preset) EffectiveMinReviewers() int {
	if p.MinReviewers != nil {
		return *p.MinReviewers
	}
	return len(p.EffectiveRequiredReviewers())
}

// EffectiveRequiredReviewers is the explicit required_reviewers, or, when
// absent, every proposer other than the integrator in proposer order.
func (p Preset) EffectiveRequiredReviewers() []string {
	if p.RequiredReviewers != nil {
		return slices.Clone(p.RequiredReviewers)
	}
	out := []string{}
	for _, id := range p.Proposers {
		if id != p.Integrator {
			out = append(out, id)
		}
	}
	return out
}

// DeliberateProposers returns the proposers in roster order.
func (p Preset) DeliberateProposers() []string { return slices.Clone(p.Proposers) }

// DeliberateIntegrator returns the integrator id.
func (p Preset) DeliberateIntegrator() string { return p.Integrator }

// ProposersWithoutVote returns the proposers that are not required reviewers.
func (p Preset) ProposersWithoutVote() []string {
	reviewers := p.EffectiveRequiredReviewers()
	out := []string{}
	for _, id := range p.Proposers {
		if !slices.Contains(reviewers, id) {
			out = append(out, id)
		}
	}
	return out
}

// Content kinds that travel between the participants of a deliberate preset.
const (
	TextProposal    = "proposal"
	TextCritique    = "critique"
	TextDisposition = "disposition"
	TextCandidate   = "candidate"
)

// TextRoute is one ordered pair of participants between which text travels
// in a deliberate turn, and what travels.
type TextRoute struct {
	From, To string
	Content  string
}

// DeliberateTextRoutes returns every ordered pair of participants between
// which text travels (v8 section 3): each proposal goes to every other
// proposer, to the integrator and to every required reviewer; each critique
// goes to the integrator and to every required reviewer; each disposition and
// the candidate go from the integrator to every required reviewer.
func (p Preset) DeliberateTextRoutes() []TextRoute {
	reviewers := p.EffectiveRequiredReviewers()
	var out []TextRoute
	add := func(from, to, content string) {
		if from != to {
			out = append(out, TextRoute{From: from, To: to, Content: content})
		}
	}
	for _, from := range p.Proposers {
		for _, to := range p.Proposers {
			add(from, to, TextProposal)
		}
		for _, to := range reviewers {
			if !slices.Contains(p.Proposers, to) {
				add(from, to, TextProposal)
			}
		}
	}
	for _, from := range p.Proposers {
		add(from, p.Integrator, TextCritique)
		for _, to := range reviewers {
			add(from, to, TextCritique)
		}
	}
	for _, to := range reviewers {
		add(p.Integrator, to, TextDisposition)
		add(p.Integrator, to, TextCandidate)
	}
	return out
}

type QuickProfile struct {
	Preset                    string   `toml:"preset"`
	Drafts                    bool     `toml:"drafts"`
	Budgets                   *Budgets `toml:"budgets"`
	EligibleRequestCategories any      `toml:"eligible_request_categories"`
	ProtectedPaths            any      `toml:"protected_paths"`
	RequiredReviewTriggers    any      `toml:"required_review_triggers"`
	OutputEscalationRules     any      `toml:"output_escalation_rules"`
}

type Effective struct {
	PresetName   string
	Preset       Preset
	QuickProfile string
	Drafts       bool
	Deadlines    Deadlines
	Budgets      Budgets
	Revision     Revision
	Exec         ExecSettings
	NetworkAllow []string // the preset's effective exec network list
}

type RoutingPolicy struct {
	LocalOnly           bool     `toml:"local_only"`
	AllowedDestinations []string `toml:"allowed_destinations"`
}

type WebConfig struct {
	AllowedHosts []string      `toml:"allowed_hosts"` // allowlist patterns for web fetch
	Search       *SearchConfig `toml:"search"`        // the web_search provider; absent means web_search is not offered
	// FetchedPagesPublic says whether a fetched page counts as public for the
	// canary check (v27 delta section 3). Absent means true; a value that is
	// not a boolean is refused at load by the decoder.
	FetchedPagesPublic *bool `toml:"fetched_pages_public"`
}

// FetchedPagesPublic is the resolved value of tools.web.fetched_pages_public:
// true when the key is absent.
func (r *Roster) FetchedPagesPublic() bool {
	if r == nil || r.Tools == nil || r.Tools.Web == nil || r.Tools.Web.FetchedPagesPublic == nil {
		return true
	}
	return *r.Tools.Web.FetchedPagesPublic
}

// SearchConfig is [tools.web.search]: the search provider behind web_search
// (v5 delta section 6, "The tools" and pre-send check 6). web_search is
// offered only when this table is set, names a provider the engine was built
// with, and Host would pass the pre-send checks and the allowlist. The query
// is sent to Host whatever else is set: the provider receives it.
//
// The engine takes its provider implementations through an injection seam
// (engine.Options.SearchProviders) and the daemon injects one, "brave", so in
// this build any other provider name leaves web_search unoffered; the
// participants reply names the reason.
type SearchConfig struct {
	// Provider names the provider implementation to use. It must match the
	// name of an injected provider; an unknown name leaves web_search
	// unoffered rather than failing the roster, since which providers exist is
	// a property of the build, not of the roster.
	Provider string `toml:"provider"`
	// Host is the provider's hostname: no scheme, port, path or wildcard, and
	// not an IP literal. It is checked by the shape rules and the allowlist
	// before web_search is offered, resolved only after a query is allowed,
	// and the connection is pinned to the validated address.
	Host string `toml:"host"`
	// Auth is the required secret reference of the provider credential. The
	// credential is resolved when an allowed query is about to be sent, is
	// placed in the request to Host only, and is never journaled.
	Auth *SecretRef `toml:"auth"`
}

type RefereeConfig struct {
	MaxOutputTokens     *int `toml:"max_output_tokens"`      // default 64
	ExecMaxOutputTokens *int `toml:"exec_max_output_tokens"` // default 256
	MaxReads            *int `toml:"max_reads"`              // default 6, per command decision

	// EarlierInputsMaxBytes bounds the earlier inputs a referee is shown
	// (v5 addendum 2, section 2). Default 8192; 0 means off.
	EarlierInputsMaxBytes *int `toml:"earlier_inputs_max_bytes"`
}

// Bounds of tools.referee.earlier_inputs_max_bytes.
const (
	DefaultRefereeEarlierInputsMaxBytes = 8192
	MaxRefereeEarlierInputsMaxBytes     = 65536
)

// EffectiveEarlierInputsMaxBytes is tools.referee.earlier_inputs_max_bytes,
// 8192 when unset. It is safe on a nil roster-tools chain.
func (r *Roster) EffectiveEarlierInputsMaxBytes() int {
	if r != nil && r.Tools != nil && r.Tools.Referee != nil && r.Tools.Referee.EarlierInputsMaxBytes != nil {
		return *r.Tools.Referee.EarlierInputsMaxBytes
	}
	return DefaultRefereeEarlierInputsMaxBytes
}

// Exec sandbox modes (v7 section 3).
const (
	ExecSandboxRequired = "required"
	ExecSandboxNone     = "none"
)

// MaxExecCommandBytes is the longest command the exec tool accepts (v7
// section 2). It is a design constant, not a setting.
const MaxExecCommandBytes = 4096

// ExecConfig is [tools.exec] (v7 sections 2 to 5). Every absent value takes
// its design default in ApplyDefaults.
type ExecConfig struct {
	Sandbox           string   `toml:"sandbox"`             // "required" (default) or "none"
	TimeoutS          *int     `toml:"timeout_s"`           // default 120
	MaxTimeoutS       *int     `toml:"max_timeout_s"`       // default 600
	MaxOutputBytes    *int     `toml:"max_output_bytes"`    // default 61440
	MaxCalls          *int     `toml:"max_calls"`           // default 20, author per turn
	MaxReviewerCalls  *int     `toml:"max_reviewer_calls"`  // default 10, reviewer per round
	Path              string   `toml:"path"`                // default /usr/local/bin:/usr/bin:/bin
	ReadOnlyPaths     []string `toml:"read_only_paths"`     // default by platform
	EnvPassthrough    []string `toml:"env_passthrough"`     // default empty
	Exclude           []string `toml:"exclude"`             // default [".git/"]
	MaxWorkspaceBytes *int64   `toml:"max_workspace_bytes"` // default 1073741824
	MaxWorkspaceFiles *int     `toml:"max_workspace_files"` // default 100000
	KillGraceS        *int     `toml:"kill_grace_s"`        // default 5
	CleanupDeadlineS  *int     `toml:"cleanup_deadline_s"`  // default 10
	NetworkAllow      []string `toml:"network_allow"`       // host patterns, default empty
	// ConversationOptOut permits a conversation to leave the sandbox (v26
	// delta, section 2); default false.
	ConversationOptOut bool `toml:"conversation_opt_out"`
}

// ExecSettings is the resolved [tools.exec]: every value present.
type ExecSettings struct {
	Sandbox           string
	TimeoutS          int
	MaxTimeoutS       int
	MaxOutputBytes    int
	MaxCalls          int
	MaxReviewerCalls  int
	Path              string
	ReadOnlyPaths     []string
	EnvPassthrough    []string
	Exclude           []string
	MaxWorkspaceBytes int64
	MaxWorkspaceFiles int
	KillGraceS        int
	CleanupDeadlineS  int
	NetworkAllow      []string

	ConversationOptOut bool
}

// DefaultExecReadOnlyPaths returns the default tools.exec.read_only_paths for
// the platform (v7 section 3).
func DefaultExecReadOnlyPaths() []string {
	if runtime.GOOS == "darwin" {
		return []string{"/usr", "/System/Library", "/Library/Developer/CommandLineTools", "/private/etc/ssl"}
	}
	return []string{"/usr", "/lib", "/lib64", "/etc/ssl", "/etc/pki", "/etc/alternatives"}
}

// Settings returns the exec settings with every default applied, without
// modifying the receiver. A nil receiver yields the defaults.
func (e *ExecConfig) Settings() ExecSettings {
	var c ExecConfig
	if e != nil {
		c = *e
	}
	c.applyDefaults()
	return ExecSettings{
		Sandbox:           c.Sandbox,
		TimeoutS:          *c.TimeoutS,
		MaxTimeoutS:       *c.MaxTimeoutS,
		MaxOutputBytes:    *c.MaxOutputBytes,
		MaxCalls:          *c.MaxCalls,
		MaxReviewerCalls:  *c.MaxReviewerCalls,
		Path:              c.Path,
		ReadOnlyPaths:     slices.Clone(c.ReadOnlyPaths),
		EnvPassthrough:    slices.Clone(c.EnvPassthrough),
		Exclude:           slices.Clone(c.Exclude),
		MaxWorkspaceBytes: *c.MaxWorkspaceBytes,
		MaxWorkspaceFiles: *c.MaxWorkspaceFiles,
		KillGraceS:        *c.KillGraceS,
		CleanupDeadlineS:  *c.CleanupDeadlineS,
		NetworkAllow:      slices.Clone(c.NetworkAllow),

		ConversationOptOut: c.ConversationOptOut,
	}
}

func (e *ExecConfig) applyDefaults() {
	setInt := func(p **int, v int) {
		if *p == nil {
			*p = &v
		}
	}
	if e.Sandbox == "" {
		e.Sandbox = ExecSandboxRequired
	}
	setInt(&e.TimeoutS, 120)
	setInt(&e.MaxTimeoutS, 600)
	setInt(&e.MaxOutputBytes, defaultExecMaxOutputBytes)
	setInt(&e.MaxCalls, 20)
	setInt(&e.MaxReviewerCalls, 10)
	if e.Path == "" {
		e.Path = defaultExecPath
	}
	if e.ReadOnlyPaths == nil {
		e.ReadOnlyPaths = DefaultExecReadOnlyPaths()
	}
	if e.EnvPassthrough == nil {
		e.EnvPassthrough = []string{}
	}
	if e.Exclude == nil {
		e.Exclude = []string{".git/"}
	}
	if e.MaxWorkspaceBytes == nil {
		v := int64(1073741824)
		e.MaxWorkspaceBytes = &v
	}
	setInt(&e.MaxWorkspaceFiles, 100000)
	setInt(&e.KillGraceS, 5)
	setInt(&e.CleanupDeadlineS, 10)
}

// Defaults and bound of tools.result_floor_bytes and
// tools.reviewer_reserve_bytes (v18 delta, section 8).
const (
	DefaultResultFloorBytes     = 4096
	MinResultFloorBytes         = 512
	DefaultReviewerReserveBytes = 65536
)

// EffectiveResultFloorBytes is the floor in force: the lesser of
// tools.result_floor_bytes (4096 when unset) and tools.max_result_bytes
// (65536 when unset). It is safe on a nil roster-tools chain.
func (r *Roster) EffectiveResultFloorBytes() int {
	floor := DefaultResultFloorBytes
	maxResult := 65536
	if r != nil && r.Tools != nil {
		if r.Tools.ResultFloorBytes != nil {
			floor = *r.Tools.ResultFloorBytes
		}
		if r.Tools.MaxResultBytes != nil {
			maxResult = *r.Tools.MaxResultBytes
		}
	}
	return min(floor, maxResult)
}

// EffectiveReviewerReserveBytes is tools.reviewer_reserve_bytes, 65536 when
// unset, whatever tools.max_result_bytes is.
func (r *Roster) EffectiveReviewerReserveBytes() int {
	if r != nil && r.Tools != nil && r.Tools.ReviewerReserveBytes != nil {
		return *r.Tools.ReviewerReserveBytes
	}
	return DefaultReviewerReserveBytes
}

type ToolsConfig struct {
	AllowWebWithRead       *bool          `toml:"allow_web_with_read"`      // default true
	ProtectedPaths         []string       `toml:"protected_paths"`          // patterns to protect
	FileEgressDestinations []string       `toml:"file_egress_destinations"` // endpoints where file content can go
	MaxFetchesPerTurn      *int           `toml:"max_fetches_per_turn"`     // default 20
	MaxCallsPerTurn        *int           `toml:"max_calls_per_turn"`       // default 20
	MaxReviewerCalls       *int           `toml:"max_reviewer_calls"`       // default 10
	MaxResultBytes         *int           `toml:"max_result_bytes"`         // default 65536
	ResultFloorBytes       *int           `toml:"result_floor_bytes"`       // default 4096, at least 512
	ReviewerReserveBytes   *int           `toml:"reviewer_reserve_bytes"`   // default 65536, at least 0
	Web                    *WebConfig     `toml:"web"`
	Referee                *RefereeConfig `toml:"referee"`
	Exec                   *ExecConfig    `toml:"exec"`
}

type Roster struct {
	DefaultPreset string                  `toml:"default_preset"`
	Participants  []Participant           `toml:"participants"`
	Endpoints     []EndpointProfile       `toml:"endpoints"`
	Presets       map[string]Preset       `toml:"presets"`
	Policy        RoutingPolicy           `toml:"policy"`
	Deadlines     Deadlines               `toml:"deadlines"`
	Budgets       Budgets                 `toml:"budgets"`
	Revision      Revision                `toml:"revision"`
	Engine        EngineSettings          `toml:"engine"`
	Retry         Retry                   `toml:"retry"`
	Suspend       Suspend                 `toml:"suspend"`
	Pools         map[string]Pool         `toml:"pools"`
	Quick         map[string]QuickProfile `toml:"quick"`
	Tools         *ToolsConfig            `toml:"tools"`
	MCP           *MCPConfig              `toml:"mcp"`
	Selector      *Selector               `toml:"selector"`

	// mcpMarks is the file-holding marks the journal holds (SetMCPMarks).
	mcpMarks *MCPMarks
}

// String returns a string representation that never contains resolved secret values.
func (r *Roster) String() string {
	return fmt.Sprintf("Roster{DefaultPreset: %q, Participants: %d, Endpoints: %d, Presets: %d}",
		r.DefaultPreset, len(r.Participants), len(r.Endpoints), len(r.Presets))
}

// applyRetrySuspendDefaults fills the absent [retry] and [suspend] values.
// max_after_possible_work defaults to 1, or to retry.max when that is less,
// so a roster that sets only retry.max = 0 is valid.
func (r *Roster) applyRetrySuspendDefaults() {
	setInt := func(p **int, v int) {
		if *p == nil {
			*p = &v
		}
	}
	setDuration := func(p **Duration, v time.Duration) {
		if *p == nil {
			*p = &Duration{v}
		}
	}
	setInt(&r.Retry.Max, 3)
	setInt(&r.Retry.MaxAfterPossibleWork, max(0, min(1, *r.Retry.Max)))
	setDuration(&r.Retry.Base, time.Second)
	setDuration(&r.Retry.MaxDelay, 60*time.Second)
	setDuration(&r.Retry.MaxServerWait, 120*time.Second)
	setInt(&r.Suspend.After, 3)
	setDuration(&r.Suspend.CheckInterval, 30*time.Second)
	setDuration(&r.Suspend.CheckMaxInterval, 10*time.Minute)
}

// Warnings returns what the roster accepts but an operator should know, one
// line each.
func (r *Roster) Warnings() []string {
	var out []string
	if r.Retry.Max != nil && *r.Retry.Max == 0 {
		out = append(out, "retry: retry.max is 0, so no failed attempt is retried; unreachable then also gets no retry")
	}
	return out
}

// DefaultMaxReviewerCalls is tools.max_reviewer_calls when the roster sets none.
const DefaultMaxReviewerCalls = 10

// ApplyDefaults fills every absent value in Deadlines, Budgets and Engine with defaults.
func (r *Roster) ApplyDefaults() {
	r.resolveReasoningEfforts()
	// Deadlines defaults
	if r.Deadlines.Attempt == nil {
		d := 300 * time.Second
		r.Deadlines.Attempt = &Duration{d}
	}
	if r.Deadlines.Turn == nil {
		d := 900 * time.Second
		r.Deadlines.Turn = &Duration{d}
	}
	if r.Deadlines.Delivery == nil {
		d := 60 * time.Second
		r.Deadlines.Delivery = &Duration{d}
	}
	if r.Deadlines.Provisional == nil {
		prov := true
		r.Deadlines.Provisional = &prov
	}

	// Budgets defaults
	if r.Budgets.CalibrationSafety == nil {
		cs := 0.75
		r.Budgets.CalibrationSafety = &cs
	}
	if r.Budgets.MessageOverheadTokens == nil {
		mot := 8
		r.Budgets.MessageOverheadTokens = &mot
	}
	if r.Budgets.RequestOverheadTokens == nil {
		rot := 16
		r.Budgets.RequestOverheadTokens = &rot
	}
	if r.Budgets.ContextMargin == nil {
		cm := 0.10
		r.Budgets.ContextMargin = &cm
	}
	if r.Budgets.AuthorMaxOutputTokens == nil {
		amot := 4096
		r.Budgets.AuthorMaxOutputTokens = &amot
	}
	if r.Budgets.ReviewerMaxOutputTokens == nil {
		rmot := 2048
		r.Budgets.ReviewerMaxOutputTokens = &rmot
	}
	if r.Budgets.ProposerMaxOutputTokens == nil {
		v := DefaultProposerMaxOutputTokens
		r.Budgets.ProposerMaxOutputTokens = &v
	}
	if r.Budgets.CritiqueMaxOutputTokens == nil {
		v := DefaultCritiqueMaxOutputTokens
		r.Budgets.CritiqueMaxOutputTokens = &v
	}
	if r.Budgets.IntegratorMaxOutputTokens == nil {
		v := DefaultIntegratorMaxOutputTokens
		r.Budgets.IntegratorMaxOutputTokens = &v
	}
	if r.Budgets.DeliveryMaxTokens == nil {
		dmt := 64
		r.Budgets.DeliveryMaxTokens = &dmt
	}
	if r.Budgets.TurnMaxEstimatedTokens == nil {
		tmet := DefaultTurnMaxEstimatedTokens
		r.Budgets.TurnMaxEstimatedTokens = &tmet
	}

	// Engine defaults
	if r.Engine.StopGrace == nil {
		sg := 5 * time.Second
		r.Engine.StopGrace = &Duration{sg}
	}

	r.applyRetrySuspendDefaults()

	// Revision defaults
	if r.Revision.MaxRounds == nil {
		mr := 2
		r.Revision.MaxRounds = &mr
	}
	if r.Revision.MaxRoundsCeiling == nil {
		mrc := 5
		r.Revision.MaxRoundsCeiling = &mrc
	}

	// Tools defaults
	if r.Tools == nil {
		r.Tools = &ToolsConfig{}
	}
	if r.Tools.AllowWebWithRead == nil {
		awr := true
		r.Tools.AllowWebWithRead = &awr
	}
	if len(r.Tools.ProtectedPaths) == 0 {
		r.Tools.ProtectedPaths = []string{
			".git/",
			".syndic/",
			".env*",
			"**/*.key",
			"**/*.pem",
			"**/id_rsa",
			"**/id_dsa",
			"**/id_ecdsa",
			"**/id_ed25519",
			"**/id_ecdsa_sk",
			"**/id_ed25519_sk",
			"syndic.toml",
		}
	}
	if r.Tools.MaxFetchesPerTurn == nil {
		mfpt := 20
		r.Tools.MaxFetchesPerTurn = &mfpt
	}
	if r.Tools.MaxCallsPerTurn == nil {
		mcpt := 20
		r.Tools.MaxCallsPerTurn = &mcpt
	}
	if r.Tools.MaxReviewerCalls == nil {
		mrc := DefaultMaxReviewerCalls
		r.Tools.MaxReviewerCalls = &mrc
	}
	if r.Tools.MaxResultBytes == nil {
		mrb := 65536
		r.Tools.MaxResultBytes = &mrb
	}
	if r.Tools.ResultFloorBytes == nil {
		rfb := DefaultResultFloorBytes
		r.Tools.ResultFloorBytes = &rfb
	}
	if r.Tools.ReviewerReserveBytes == nil {
		rrb := DefaultReviewerReserveBytes
		r.Tools.ReviewerReserveBytes = &rrb
	}
	if r.Tools.Referee == nil {
		r.Tools.Referee = &RefereeConfig{}
	}
	if r.Tools.Referee.MaxOutputTokens == nil {
		mot := 64
		r.Tools.Referee.MaxOutputTokens = &mot
	}
	if r.Tools.Referee.ExecMaxOutputTokens == nil {
		emot := 256
		r.Tools.Referee.ExecMaxOutputTokens = &emot
	}
	if r.Tools.Referee.MaxReads == nil {
		mr := 6
		r.Tools.Referee.MaxReads = &mr
	}
	if r.Tools.Exec == nil {
		r.Tools.Exec = &ExecConfig{}
	}
	r.Tools.Exec.applyDefaults()
	if r.MCP != nil {
		r.MCP.applyDefaults()
	}
}

// Resolve resolves deadlines and budgets for a given preset and quick profile.
// presetName takes precedence; if empty, uses the quick profile's preset; if that's also empty, uses the default preset.
// quickProfile can be empty.
func (r *Roster) Resolve(presetName, quickProfile string) (Effective, error) {
	// Determine which preset to use
	effectivePresetName := presetName
	var quickProf QuickProfile
	var hasQuickProf bool

	if effectivePresetName == "" {
		// Try to get preset from quick profile
		if quickProfile != "" {
			qp, ok := r.Quick[quickProfile]
			if !ok {
				return Effective{}, fmt.Errorf("quick profile %q: %w", quickProfile, ErrUnknownQuickProfile)
			}
			quickProf = qp
			hasQuickProf = true
			effectivePresetName = qp.Preset
		}
		if effectivePresetName == "" {
			effectivePresetName = r.DefaultPreset
		}
	} else if quickProfile != "" {
		// Explicit preset takes precedence, but we still need the quick profile for overrides
		qp, ok := r.Quick[quickProfile]
		if !ok {
			return Effective{}, fmt.Errorf("quick profile %q: %w", quickProfile, ErrUnknownQuickProfile)
		}
		quickProf = qp
		hasQuickProf = true
	}

	// Look up the preset
	preset, ok := r.Presets[effectivePresetName]
	if !ok {
		return Effective{}, fmt.Errorf("preset %q: %w", effectivePresetName, ErrUnknownPreset)
	}

	// Build the Effective result by applying overrides in order
	result := Effective{
		PresetName: effectivePresetName,
		Preset:     preset,
		Drafts:     false,
	}

	result.Exec = r.ExecSettings()
	result.NetworkAllow = r.EffectiveNetworkAllow(preset)

	if hasQuickProf {
		result.QuickProfile = quickProfile
		result.Drafts = quickProf.Drafts
	}

	// Copy roster-level deadlines, budgets, and revision
	result.Deadlines = r.Deadlines
	result.Budgets = r.Budgets
	result.Revision = r.Revision

	// Apply preset overrides to deadlines
	if preset.Deadlines != nil {
		if preset.Deadlines.Attempt != nil {
			result.Deadlines.Attempt = preset.Deadlines.Attempt
		}
		if preset.Deadlines.Turn != nil {
			result.Deadlines.Turn = preset.Deadlines.Turn
		}
		if preset.Deadlines.Delivery != nil {
			result.Deadlines.Delivery = preset.Deadlines.Delivery
		}
		if preset.Deadlines.Provisional != nil {
			result.Deadlines.Provisional = preset.Deadlines.Provisional
		}
	}

	// Apply preset overrides to budgets
	if preset.Budgets != nil {
		if preset.Budgets.CalibrationSafety != nil {
			result.Budgets.CalibrationSafety = preset.Budgets.CalibrationSafety
		}
		if preset.Budgets.MessageOverheadTokens != nil {
			result.Budgets.MessageOverheadTokens = preset.Budgets.MessageOverheadTokens
		}
		if preset.Budgets.RequestOverheadTokens != nil {
			result.Budgets.RequestOverheadTokens = preset.Budgets.RequestOverheadTokens
		}
		if preset.Budgets.ContextMargin != nil {
			result.Budgets.ContextMargin = preset.Budgets.ContextMargin
		}
		if preset.Budgets.AuthorMaxOutputTokens != nil {
			result.Budgets.AuthorMaxOutputTokens = preset.Budgets.AuthorMaxOutputTokens
		}
		if preset.Budgets.ReviewerMaxOutputTokens != nil {
			result.Budgets.ReviewerMaxOutputTokens = preset.Budgets.ReviewerMaxOutputTokens
		}
		if preset.Budgets.ProposerMaxOutputTokens != nil {
			result.Budgets.ProposerMaxOutputTokens = preset.Budgets.ProposerMaxOutputTokens
		}
		if preset.Budgets.CritiqueMaxOutputTokens != nil {
			result.Budgets.CritiqueMaxOutputTokens = preset.Budgets.CritiqueMaxOutputTokens
		}
		if preset.Budgets.IntegratorMaxOutputTokens != nil {
			result.Budgets.IntegratorMaxOutputTokens = preset.Budgets.IntegratorMaxOutputTokens
		}
		if preset.Budgets.DeliveryMaxTokens != nil {
			result.Budgets.DeliveryMaxTokens = preset.Budgets.DeliveryMaxTokens
		}
		if preset.Budgets.TurnMaxEstimatedTokens != nil {
			result.Budgets.TurnMaxEstimatedTokens = preset.Budgets.TurnMaxEstimatedTokens
		}
	}

	// Apply preset overrides to revision
	if preset.Revision != nil {
		if preset.Revision.MaxRounds != nil {
			result.Revision.MaxRounds = preset.Revision.MaxRounds
		}
		if preset.Revision.MaxRoundsCeiling != nil {
			result.Revision.MaxRoundsCeiling = preset.Revision.MaxRoundsCeiling
		}
	}

	// Apply quick profile budget overrides (quick profile has no deadline overrides)
	if hasQuickProf && quickProf.Budgets != nil {
		if quickProf.Budgets.CalibrationSafety != nil {
			result.Budgets.CalibrationSafety = quickProf.Budgets.CalibrationSafety
		}
		if quickProf.Budgets.MessageOverheadTokens != nil {
			result.Budgets.MessageOverheadTokens = quickProf.Budgets.MessageOverheadTokens
		}
		if quickProf.Budgets.RequestOverheadTokens != nil {
			result.Budgets.RequestOverheadTokens = quickProf.Budgets.RequestOverheadTokens
		}
		if quickProf.Budgets.ContextMargin != nil {
			result.Budgets.ContextMargin = quickProf.Budgets.ContextMargin
		}
		if quickProf.Budgets.AuthorMaxOutputTokens != nil {
			result.Budgets.AuthorMaxOutputTokens = quickProf.Budgets.AuthorMaxOutputTokens
		}
		if quickProf.Budgets.ReviewerMaxOutputTokens != nil {
			result.Budgets.ReviewerMaxOutputTokens = quickProf.Budgets.ReviewerMaxOutputTokens
		}
		if quickProf.Budgets.ProposerMaxOutputTokens != nil {
			result.Budgets.ProposerMaxOutputTokens = quickProf.Budgets.ProposerMaxOutputTokens
		}
		if quickProf.Budgets.CritiqueMaxOutputTokens != nil {
			result.Budgets.CritiqueMaxOutputTokens = quickProf.Budgets.CritiqueMaxOutputTokens
		}
		if quickProf.Budgets.IntegratorMaxOutputTokens != nil {
			result.Budgets.IntegratorMaxOutputTokens = quickProf.Budgets.IntegratorMaxOutputTokens
		}
		if quickProf.Budgets.DeliveryMaxTokens != nil {
			result.Budgets.DeliveryMaxTokens = quickProf.Budgets.DeliveryMaxTokens
		}
		if quickProf.Budgets.TurnMaxEstimatedTokens != nil {
			result.Budgets.TurnMaxEstimatedTokens = quickProf.Budgets.TurnMaxEstimatedTokens
		}
	}

	return result, nil
}

// QuickDefinitionSHA256 returns the SHA-256 hash of the quick profile's fully resolved definition.
// It hashes {"preset": ..., "drafts": ..., "budgets": {...}} with budget keys using TOML names.
func (r *Roster) QuickDefinitionSHA256(name string) (string, error) {
	resolved, err := r.Resolve("", name)
	if err != nil {
		return "", err
	}

	// Build budget object using TOML key names
	budgetsMap := make(map[string]interface{})
	if resolved.Budgets.CalibrationSafety != nil {
		budgetsMap["calibration_safety"] = *resolved.Budgets.CalibrationSafety
	}
	if resolved.Budgets.MessageOverheadTokens != nil {
		budgetsMap["message_overhead_tokens"] = *resolved.Budgets.MessageOverheadTokens
	}
	if resolved.Budgets.RequestOverheadTokens != nil {
		budgetsMap["request_overhead_tokens"] = *resolved.Budgets.RequestOverheadTokens
	}
	if resolved.Budgets.ContextMargin != nil {
		budgetsMap["context_margin"] = *resolved.Budgets.ContextMargin
	}
	if resolved.Budgets.AuthorMaxOutputTokens != nil {
		budgetsMap["author_max_output_tokens"] = *resolved.Budgets.AuthorMaxOutputTokens
	}
	if resolved.Budgets.ReviewerMaxOutputTokens != nil {
		budgetsMap["reviewer_max_output_tokens"] = *resolved.Budgets.ReviewerMaxOutputTokens
	}
	// Omitted at its default so a definition that sets none of the deliberate
	// bounds keeps the hash it had before they existed.
	if resolved.Budgets.ProposerMaxOutputTokens != nil && *resolved.Budgets.ProposerMaxOutputTokens != DefaultProposerMaxOutputTokens {
		budgetsMap["proposer_max_output_tokens"] = *resolved.Budgets.ProposerMaxOutputTokens
	}
	// Omitted at its default so a definition that sets none of the deliberate
	// bounds keeps the hash it had before they existed.
	if resolved.Budgets.CritiqueMaxOutputTokens != nil && *resolved.Budgets.CritiqueMaxOutputTokens != DefaultCritiqueMaxOutputTokens {
		budgetsMap["critique_max_output_tokens"] = *resolved.Budgets.CritiqueMaxOutputTokens
	}
	// Omitted at its default so a definition that sets none of the deliberate
	// bounds keeps the hash it had before they existed.
	if resolved.Budgets.IntegratorMaxOutputTokens != nil && *resolved.Budgets.IntegratorMaxOutputTokens != DefaultIntegratorMaxOutputTokens {
		budgetsMap["integrator_max_output_tokens"] = *resolved.Budgets.IntegratorMaxOutputTokens
	}
	if resolved.Budgets.DeliveryMaxTokens != nil {
		budgetsMap["delivery_max_tokens"] = *resolved.Budgets.DeliveryMaxTokens
	}
	if resolved.Budgets.TurnMaxEstimatedTokens != nil {
		budgetsMap["turn_max_estimated_tokens"] = *resolved.Budgets.TurnMaxEstimatedTokens
	}

	// Build the JSON object to hash with TOML key names
	hashObj := map[string]interface{}{
		"preset":  resolved.PresetName,
		"drafts":  resolved.Drafts,
		"budgets": budgetsMap,
	}

	// json.Marshal sorts map keys, producing canonical form
	jsonBytes, err := json.Marshal(hashObj)
	if err != nil {
		return "", fmt.Errorf("failed to marshal quick profile definition: %w", err)
	}

	hash := sha256.Sum256(jsonBytes)
	return hex.EncodeToString(hash[:]), nil
}

// PoolFor returns the named pool's concurrency and uncertain_release_after values,
// or 1 and 0 for a pool with no table or with absent members.
func (r *Roster) PoolFor(name string) (concurrency int, uncertainReleaseAfter time.Duration) {
	if name == "" {
		name = "default"
	}

	pool, exists := r.Pools[name]
	if !exists {
		return 1, 0
	}

	concurrency = 1
	if pool.Concurrency != nil {
		concurrency = *pool.Concurrency
	}

	uncertainReleaseAfter = 0
	if pool.UncertainReleaseAfter != nil {
		uncertainReleaseAfter = pool.UncertainReleaseAfter.Duration
	}

	return concurrency, uncertainReleaseAfter
}

type SecretResolver interface {
	Resolve(ref SecretRef) (string, error)
}

type EnvFileResolver struct {
	fileDir string
}

func NewEnvFileResolver(fileDir string) *EnvFileResolver {
	return &EnvFileResolver{fileDir: fileDir}
}

func (r *EnvFileResolver) Resolve(ref SecretRef) (string, error) {
	switch ref.Source {
	case "env":
		return resolveEnv(ref.Name)
	case "file":
		return resolveFile(r.fileDir, ref.Name)
	default:
		return "", fmt.Errorf("unknown secret source: %s", ref.Source)
	}
}

// resolveReasoningEfforts fills each endpoint's ResolvedReasoningEfforts with
// the resolved effort of every model the roster names for it.
func (r *Roster) resolveReasoningEfforts() {
	contributions := r.effortContributions()
	for i := range r.Endpoints {
		ep := &r.Endpoints[i]
		ep.ResolvedReasoningEfforts = nil
		if ep.Dialect != DialectResponsesV1 {
			continue
		}
		ep.ResolvedReasoningEfforts = map[string]string{}
		for _, m := range ep.Models {
			ep.ResolvedReasoningEfforts[m] = DefaultReasoningEffort
		}
		for k, c := range contributions {
			if k[0] == ep.Name {
				ep.ResolvedReasoningEfforts[k[1]] = c[0].effort
			}
		}
	}
}
