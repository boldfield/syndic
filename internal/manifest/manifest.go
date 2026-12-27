package manifest

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"github.com/boldfield/syndic/internal/referee"
	"github.com/boldfield/syndic/internal/selector"
	"maps"
	"os"
	"slices"
	"sort"
	"time"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/evidence"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/sandbox"
	"github.com/boldfield/syndic/internal/tools"
	"github.com/boldfield/syndic/internal/transport"
)

// Input is the input to Build.
type Input struct {
	Store          *journal.Store
	Roster         *config.Roster
	RosterPath     string
	RosterFile     []byte
	EngineVersion  string
	StartedAt      time.Time
	AdapterVersion func(p config.Participant) string
	// Sandbox is how the run's commands are confined; nil when no preset
	// grants exec, and the manifest then has no exec_sandbox member.
	Sandbox *Sandbox
	// MCP is what the run records of its MCP servers; nil when the roster
	// configures none, and the manifest then has no mcp member.
	MCP *MCP
}

// MCP is what the run manifest records of MCP tools (v9 delta, section 2,
// "Pins"; section 3, "Revisions").
type MCP struct {
	// PinFileSHA256 is the hash of the pin file as read at engine start.
	PinFileSHA256 string
	// Servers is the revision in use with each configured server, by name.
	Servers map[string]MCPServer
}

// MCPServer is one server's record.
type MCPServer struct {
	// Revision is the protocol revision in use with the server; empty when
	// the listing at engine start did not establish one.
	Revision string
	// Detail says why Revision is empty.
	Detail string
}

// SandboxNoneNotice is the line the participants reply, the engine's start
// log and the run manifest carry under tools.exec.sandbox = "none" (v7 delta,
// section 3, "The opt-out").
const SandboxNoneNotice = sandbox.NoneNotice

// ConversationOptOutRosterLine is the line the participants reply carries with
// tools.exec.conversation_opt_out = true under sandbox = "required", whether or
// not any turn is open (v26 delta, section 7).
const ConversationOptOutRosterLine = "standing instructions and syndic's state are not protected from an unsandboxed conversation"

// ConversationOptOutNotice is the line the run manifest and the engine's start
// log carry with tools.exec.conversation_opt_out = true under
// sandbox = "required".
const ConversationOptOutNotice = "exec: conversations may opt out of the sandbox; a conversation that has runs unconfined"

// Sandbox is how commands are confined, as the run manifest records it
// (v7 delta, section 3, "Manifest"; section 4, last bullet).
type Sandbox struct {
	// Backend names the backend; empty when none is available.
	Backend string
	// Config is the backend's configuration.
	Config map[string]string
	// Presets is the confinement of each preset that grants exec, by preset
	// name. A preset's network_allow replaces the roster's, so each has its
	// own policy.
	Presets map[string]PresetSandbox
	// None is true under tools.exec.sandbox = "none".
	None bool
}

// PresetSandbox is the confinement of the commands of one preset.
type PresetSandbox struct {
	// Policy is the policy as one object, with the preset's network list;
	// the manifest records it with its hash.
	Policy sandbox.Policy
	// Proxy reports whether the per-call proxy is in use.
	Proxy bool
}

// Proxy reports whether the per-call proxy is in use for any preset.
func (sb *Sandbox) Proxy() bool {
	for _, p := range sb.Presets {
		if p.Proxy {
			return true
		}
	}
	return false
}

// NewSandbox returns the record of how the roster's commands are confined
// under backend, which may be nil when none is available. It returns nil
// when no preset grants exec.
func NewSandbox(roster *config.Roster, backend sandbox.Backend) *Sandbox {
	ex := roster.ExecSettings()
	sb := &Sandbox{
		Config:  map[string]string{},
		Presets: map[string]PresetSandbox{},
		None:    ex.Sandbox == config.ExecSandboxNone,
	}
	var caps sandbox.CapSet
	if backend != nil {
		sb.Backend = backend.Name()
		maps.Copy(sb.Config, backend.Config())
		caps, _ = backend.Capabilities()
	}
	for name, p := range roster.Presets {
		if len(p.ExecParticipants()) == 0 {
			continue
		}
		nets := orEmpty(roster.EffectiveNetworkAllow(p))
		proxy := !sb.None && len(nets) > 0 && caps.Has(sandbox.N2)
		names := slices.Clone(sandbox.FixedNames)
		if proxy {
			names = append(names, sandbox.ProxyVars...)
		}
		for _, n := range ex.EnvPassthrough {
			if !sandbox.ReservedName(n) && !slices.Contains(names, n) {
				names = append(names, n)
			}
		}
		sort.Strings(names)
		sb.Presets[name] = PresetSandbox{
			Policy: sandbox.Policy{
				Path:          ex.Path,
				ReadOnlyPaths: orEmpty(slices.Clone(ex.ReadOnlyPaths)),
				Devices:       slices.Clone(sandbox.DeviceNodes),
				EnvNames:      names,
				Capabilities:  caps,
				NetworkAllow:  nets,
			},
			Proxy: proxy,
		}
	}
	if len(sb.Presets) == 0 {
		return nil
	}
	return sb
}

// sandboxToMap is the exec_sandbox member of the manifest.
func sandboxToMap(sb *Sandbox) (map[string]interface{}, error) {
	var backend interface{}
	if sb.Backend != "" {
		backend = sb.Backend
	}
	cfg := map[string]string{}
	maps.Copy(cfg, sb.Config)
	presets := map[string]interface{}{}
	for name, p := range sb.Presets {
		policy, err := p.Policy.CanonicalJSON()
		if err != nil {
			return nil, fmt.Errorf("encode sandbox policy of preset %q: %w", name, err)
		}
		hash, err := p.Policy.Hash()
		if err != nil {
			return nil, fmt.Errorf("hash sandbox policy of preset %q: %w", name, err)
		}
		presets[name] = map[string]interface{}{
			"policy":        json.RawMessage(policy),
			"policy_hash":   hash,
			"network_allow": orEmpty(p.Policy.NetworkAllow),
			"proxy":         p.Proxy,
		}
	}
	m := map[string]interface{}{
		"backend": backend,
		"config":  cfg,
		"presets": presets,
		"proxy":   sb.Proxy(),
	}
	if sb.None {
		m["notice"] = SandboxNoneNotice
	}
	return m, nil
}

func orEmpty(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// Participant describes the manifest state of a roster participant.
type Participant struct {
	ID                       string
	Usable                   bool
	Detail                   string
	Expected                 transport.Expected
	EligibleRequiredReviewer transport.Tri
	ToolCalls                transport.Tri
	ProbeObservedAt          *time.Time
	ContextBound             *int
	ContextSource            string
	OutputBound              *int
	BytesPerToken            *float64
	BytesPerTokenSource      string
	// CalibratedBytesPerToken is the probe's calibration before the safety
	// factor; nil unless BytesPerTokenSource is "probe".
	CalibratedBytesPerToken *float64
	FailingStep             *string
	ServerStatus            *string
	// ReasoningEffort is the resolved effort of the participant's pair on a
	// responses_v1 endpoint; empty on any other dialect, and then absent from
	// the manifest.
	ReasoningEffort string
}

// Referee describes the manifest state of the referee an endpoint profile
// names (v5 delta section 6). A referee is no participant: it has a model and
// a probe record, read exactly as a participant on its endpoint would be.
type Referee struct {
	// Endpoint is the profile that names the referee model; its callers'
	// web calls are refereed. RunEndpoint is where the referee runs: the
	// same profile, or the local one its referee_endpoint names.
	Endpoint    string
	RunEndpoint string
	Model       string
	// TemplateHash is the hash of the fixed referee prompt template.
	TemplateHash string
	// CommandTemplateHash is the hash of the fixed command referee template.
	CommandTemplateHash string
	// MCPTemplateHash is the hash of the fixed MCP referee template.
	MCPTemplateHash string
	// Participant carries the probe record state: usability, detail, the
	// expected identity and the bounds, as for a participant.
	Participant
}

// RefereeLabel names a referee identity in probe records and events, as
// "referee:<endpoint>:<model>".
func RefereeLabel(endpoint, model string) string {
	return "referee:" + endpoint + ":" + model
}

// Selector describes the manifest state of the selector (v11 delta section
// 2). It is an API identity like a referee: no participant, with a probe
// record read as a participant on its endpoint would be.
type Selector struct {
	Endpoint string
	Model    string
	Pool     string
	// TemplateHash is the hash of the fixed selector request template.
	TemplateHash string
	// Participant carries the probe record state: usability, detail, the
	// expected identity and the bounds, as for a participant.
	Participant
}

// SelectorLabel names the selector identity in probe records and events, as
// "selector:<endpoint>:<model>".
func SelectorLabel(endpoint, model string) string {
	return "selector:" + endpoint + ":" + model
}

// selectorTemplateHash is the template hash the manifest records; a variable
// so a test can show that the hash follows the template.
var selectorTemplateHash = selector.TemplateHash

// Built is the output of Build.
type Built struct {
	JSON             json.RawMessage
	RosterHash       string
	RosterFileSHA256 string
	Participants     map[string]Participant
	// Referees is each endpoint profile's referee, by the profile's name, for
	// every profile that names a referee model.
	Referees map[string]Referee
	// Selector is the selector identity; nil when the roster has no
	// [selector].
	Selector *Selector
}

// Build constructs an engine run manifest from the roster and probe records.
func Build(in Input) (Built, error) {
	participants := make(map[string]Participant)
	probeManifests := make(map[string]*evidence.ProbeManifest)

	for _, p := range in.Roster.Participants {
		participant, probeManifest, err := buildParticipant(in, p)
		if err != nil {
			return Built{}, err
		}
		participants[p.ID] = participant
		if probeManifest != nil {
			probeManifests[p.ID] = probeManifest
		}
	}

	referees := make(map[string]Referee)
	refereeRecords := make(map[string]*evidence.ProbeManifest)
	for _, ep := range in.Roster.Endpoints {
		if ep.RefereeModel == "" {
			continue
		}
		ref, probeManifest, err := buildReferee(in, ep)
		if err != nil {
			return Built{}, err
		}
		fillRefereeFigures(in.Roster, participants, &ref)
		referees[ep.Name] = ref
		if probeManifest != nil {
			refereeRecords[ep.Name] = probeManifest
		}
	}

	var sel *Selector
	var selectorRecord *evidence.ProbeManifest
	if settings, ok := in.Roster.SelectorConfig(); ok {
		built, probeManifest, err := buildSelector(in, settings)
		if err != nil {
			return Built{}, err
		}
		sel, selectorRecord = &built, probeManifest
	}

	manifestJSON, rosterHash, rosterFileSHA256, err := buildManifestJSON(in, participants, probeManifests, refereeRecords, referees, sel, selectorRecord)
	if err != nil {
		return Built{}, err
	}

	return Built{
		JSON:             manifestJSON,
		RosterHash:       rosterHash,
		RosterFileSHA256: rosterFileSHA256,
		Participants:     participants,
		Referees:         referees,
		Selector:         sel,
	}, nil
}

// buildSelector reads the probe record of the selector identity as
// buildParticipant reads a participant's. The roster's context_tokens and
// bytes_per_token stand where the probe record lacks the figure.
func buildSelector(in Input, sel config.SelectorSettings) (Selector, *evidence.ProbeManifest, error) {
	identity := config.Participant{ID: SelectorLabel(sel.Endpoint, sel.Model), Endpoint: sel.Endpoint, Model: sel.Model, Route: "api", ContextTokens: sel.ContextTokens, BytesPerToken: sel.BytesPerToken}
	out := Selector{Endpoint: sel.Endpoint, Model: sel.Model, Pool: sel.Pool, TemplateHash: selectorTemplateHash()}
	if findEndpoint(in.Roster, sel.Endpoint) == nil {
		// Roster validation refuses this.
		out.Participant = Participant{ID: identity.ID, Detail: "endpoint_not_found"}
		return out, nil, nil
	}
	p, probeManifest, err := buildParticipant(in, identity)
	if err != nil {
		return Selector{}, nil, err
	}
	out.Participant = p
	return out, probeManifest, nil
}

// buildReferee reads the probe record of the referee the endpoint profile
// names, as buildParticipant reads a participant's. The referee runs on the
// profile itself or on its referee_endpoint.
func buildReferee(in Input, ep config.EndpointProfile) (Referee, *evidence.ProbeManifest, error) {
	run := ep.Name
	if ep.RefereeEndpoint != "" {
		run = ep.RefereeEndpoint
	}
	identity := config.Participant{ID: RefereeLabel(run, ep.RefereeModel), Endpoint: run, Model: ep.RefereeModel, Route: "api"}
	if findEndpoint(in.Roster, run) == nil {
		// Roster validation refuses this; a referee that cannot be read has
		// no usable record.
		return Referee{Endpoint: ep.Name, RunEndpoint: run, Model: ep.RefereeModel, TemplateHash: referee.TemplateHash(), CommandTemplateHash: referee.CommandTemplateHash(), MCPTemplateHash: referee.MCPTemplateHash(),
			Participant: Participant{ID: identity.ID, Detail: "endpoint_not_found"}}, nil, nil
	}
	p, probeManifest, err := buildParticipant(in, identity)
	if err != nil {
		return Referee{}, nil, err
	}
	return Referee{
		Endpoint:            ep.Name,
		RunEndpoint:         run,
		Model:               ep.RefereeModel,
		TemplateHash:        referee.TemplateHash(),
		CommandTemplateHash: referee.CommandTemplateHash(), MCPTemplateHash: referee.MCPTemplateHash(),
		Participant: p,
	}, probeManifest, nil
}

// fillRefereeFigures gives a usable referee the context bound and the
// bytes-per-token figure its own probe record lacks, taken from the roster
// participants that run the same model on the endpoint the referee runs on
// (OQ-12). Each figure is the smallest among those participants that have
// one, so a reservation never understates a request. A figure the referee's
// own record supplies is never replaced, and a source is recorded as it is
// for a participant.
func fillRefereeFigures(roster *config.Roster, participants map[string]Participant, ref *Referee) {
	if !ref.Usable || (ref.ContextBound != nil && ref.BytesPerToken != nil) {
		return
	}
	var context *int
	var bytesPerToken *float64
	var contextSource, bytesSource string
	for _, rp := range roster.Participants {
		if rp.Endpoint != ref.RunEndpoint || rp.Model != ref.Model {
			continue
		}
		mp := participants[rp.ID]
		if mp.ContextBound != nil && (context == nil || *mp.ContextBound < *context) {
			v := *mp.ContextBound
			context, contextSource = &v, mp.ContextSource
		}
		if mp.BytesPerToken != nil && (bytesPerToken == nil || *mp.BytesPerToken < *bytesPerToken) {
			v := *mp.BytesPerToken
			bytesPerToken, bytesSource = &v, mp.BytesPerTokenSource
		}
	}
	if ref.ContextBound == nil && context != nil {
		ref.ContextBound, ref.ContextSource = context, contextSource
	}
	if ref.BytesPerToken == nil && bytesPerToken != nil {
		ref.BytesPerToken, ref.BytesPerTokenSource = bytesPerToken, bytesSource
	}
}

// buildParticipant constructs a Participant from a roster entry and probe records.
// It returns the participant, the parsed probe manifest (if usable), and an error.
func buildParticipant(in Input, rosterParticipant config.Participant) (Participant, *evidence.ProbeManifest, error) {
	p := Participant{
		ID: rosterParticipant.ID,
	}

	endpoint := findEndpoint(in.Roster, rosterParticipant.Endpoint)
	if endpoint == nil {
		return Participant{}, nil, fmt.Errorf("endpoint %q not found", rosterParticipant.Endpoint)
	}
	if endpoint.Dialect == config.DialectResponsesV1 {
		p.ReasoningEffort = endpoint.ReasoningEffort(rosterParticipant.Model)
	}

	record, found, err := in.Store.LatestProbeRecord(endpoint.Name, rosterParticipant.Model)
	if err != nil {
		return Participant{}, nil, fmt.Errorf("lookup probe record for %s/%s: %w", endpoint.Name, rosterParticipant.Model, err)
	}

	if !found {
		p.Detail = "no_record"
		return p, nil, nil
	}

	probeManifest, hasFingerprint, err := evidence.ParseProbeManifest(record.Manifest)
	if err != nil {
		return Participant{}, nil, fmt.Errorf("parse probe manifest for %s/%s: %w", endpoint.Name, rosterParticipant.Model, err)
	}

	if !hasFingerprint {
		p.Detail = "no_fingerprint"
		return p, nil, nil
	}

	currentFingerprint, err := evidence.ConfigFingerprint(*endpoint, rosterParticipant.Model, in.AdapterVersion(rosterParticipant))
	if err != nil {
		return Participant{}, nil, fmt.Errorf("compute fingerprint for %s/%s: %w", endpoint.Name, rosterParticipant.Model, err)
	}

	if probeManifest.ConfigFingerprint != currentFingerprint {
		p.Detail = "fingerprint_mismatch"
		return p, nil, nil
	}

	p.Usable = true
	p.Expected = transport.Expected{
		Identity:      probeManifest.Export.Identity,
		ReportedModel: probeManifest.Export.ReportedModel,
	}
	p.EligibleRequiredReviewer = probeManifest.Export.EligibleRequiredReviewer
	p.ToolCalls = probeManifest.Export.ToolCalls
	p.ProbeObservedAt = &probeManifest.Export.ObservedAt

	if probeManifest.Export.ContextBound != nil {
		p.ContextBound = probeManifest.Export.ContextBound
		p.ContextSource = "probe"
	} else if rosterParticipant.ContextTokens != nil {
		p.ContextBound = rosterParticipant.ContextTokens
		p.ContextSource = "roster"
	}

	if probeManifest.Export.OutputBound != nil {
		p.OutputBound = probeManifest.Export.OutputBound
	}

	calibrationSafety := 0.75
	if in.Roster.Budgets.CalibrationSafety != nil {
		calibrationSafety = *in.Roster.Budgets.CalibrationSafety
	}

	if probeManifest.Calibration.Available {
		bytesPerToken := probeManifest.Calibration.BytesPerToken * calibrationSafety
		p.BytesPerToken = &bytesPerToken
		p.BytesPerTokenSource = "probe"
		calibrated := probeManifest.Calibration.BytesPerToken
		p.CalibratedBytesPerToken = &calibrated
	} else if rosterParticipant.BytesPerToken != nil {
		p.BytesPerToken = rosterParticipant.BytesPerToken
		p.BytesPerTokenSource = "roster"
	}

	return p, &probeManifest, nil
}

// findEndpoint finds an endpoint profile by name.
func findEndpoint(roster *config.Roster, name string) *config.EndpointProfile {
	for i := range roster.Endpoints {
		if roster.Endpoints[i].Name == name {
			return &roster.Endpoints[i]
		}
	}
	return nil
}

// marshalWithEffort marshals a probe record, adding a reasoning_effort entry
// when effort is not empty; an empty effort leaves the bytes as json.Marshal
// writes them.
func marshalWithEffort(pm *evidence.ProbeManifest, effort string) ([]byte, error) {
	data, err := json.Marshal(pm)
	if err != nil || effort == "" {
		return data, err
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(data, &obj); err != nil {
		return nil, err
	}
	obj["reasoning_effort"], err = json.Marshal(effort)
	if err != nil {
		return nil, err
	}
	return json.Marshal(obj)
}

// buildManifestJSON builds the canonical manifest JSON with sorted keys.
func buildManifestJSON(in Input, participants map[string]Participant, probeManifests map[string]*evidence.ProbeManifest, refereeRecords map[string]*evidence.ProbeManifest, referees map[string]Referee, sel *Selector, selectorRecord *evidence.ProbeManifest) (json.RawMessage, string, string, error) {
	rosterFileSHA256 := hashBytes(in.RosterFile)

	rosterMap, err := rosterToMap(in.Roster)
	if err != nil {
		return nil, "", "", fmt.Errorf("convert roster to map: %w", err)
	}

	probeRecords := make(map[string]json.RawMessage)
	expectedMap := make(map[string]map[string]interface{})

	for id, p := range participants {
		if p.Usable {
			if probeManifest, ok := probeManifests[id]; ok {
				probeData, err := marshalWithEffort(probeManifest, p.ReasoningEffort)
				if err != nil {
					return nil, "", "", fmt.Errorf("marshal probe manifest for %s: %w", id, err)
				}
				probeRecords[id] = json.RawMessage(probeData)

				expectedMap[id] = map[string]interface{}{
					"identity":       p.Expected.Identity,
					"reported_model": p.Expected.ReportedModel,
				}
			}
		}
	}

	// The referee's probe record, by the endpoint profile that names it. The
	// referee model and template hash are in that profile's roster entry.
	refereeProbeRecords := make(map[string]json.RawMessage)
	for name, probeManifest := range refereeRecords {
		probeData, err := marshalWithEffort(probeManifest, referees[name].ReasoningEffort)
		if err != nil {
			return nil, "", "", fmt.Errorf("marshal referee probe manifest for %s: %w", name, err)
		}
		refereeProbeRecords[name] = json.RawMessage(probeData)
	}

	manifest := map[string]interface{}{
		"kind":               "engine",
		"engine_version":     in.EngineVersion,
		"started_at":         in.StartedAt.UTC().Format(time.RFC3339Nano),
		"roster":             rosterMap,
		"roster_path":        in.RosterPath,
		"roster_file_sha256": rosterFileSHA256,
		"probe_records":      probeRecords,
		"expected":           expectedMap,
		// The definitions hash is recorded whenever the manifest is built,
		// whatever the presets enable, so a change to any tool definition
		// changes the manifest.
		"tool_definitions_hash": tools.DefinitionsHash(),
	}
	// The hash of mcp_describe and mcp_call is recorded only when some preset
	// defers an MCP server (v13 delta, section 6); otherwise the manifest is
	// as it was.
	for _, preset := range in.Roster.Presets {
		if preset.MCPDeferred != nil {
			manifest["mcp_deferred_tool_definitions_hash"] = tools.DeferredDefinitionsHash()
			break
		}
	}
	if len(refereeProbeRecords) > 0 {
		manifest["referee_probe_records"] = refereeProbeRecords
	}
	// The selector's selected probe record and expected identity, as the
	// referee's are recorded; its configuration and template hash are in the
	// roster entry.
	if sel != nil && selectorRecord != nil && sel.Usable {
		probeData, err := marshalWithEffort(selectorRecord, sel.ReasoningEffort)
		if err != nil {
			return nil, "", "", fmt.Errorf("marshal selector probe manifest: %w", err)
		}
		manifest["selector_probe_record"] = json.RawMessage(probeData)
		manifest["selector_expected"] = map[string]interface{}{
			"identity":       sel.Expected.Identity,
			"reported_model": sel.Expected.ReportedModel,
		}
	}
	// The effective bound on the earlier inputs a referee is shown, recorded
	// once for all referees (v5 addendum 2, section 5); a roster with no
	// referee records nothing.
	for _, ep := range in.Roster.Endpoints {
		if ep.RefereeModel != "" {
			manifest["referee_earlier_inputs_max_bytes"] = in.Roster.EffectiveEarlierInputsMaxBytes()
			break
		}
	}
	if in.Sandbox != nil {
		sb, err := sandboxToMap(in.Sandbox)
		if err != nil {
			return nil, "", "", err
		}
		manifest["exec_sandbox"] = sb
	}

	if ex := in.Roster.ExecSettings(); ex.ConversationOptOut {
		manifest["conversation_opt_out"] = true
		if ex.Sandbox == config.ExecSandboxRequired {
			manifest["conversation_opt_out_notice"] = ConversationOptOutNotice
		}
	}

	if in.MCP != nil {
		servers := make(map[string]interface{}, len(in.MCP.Servers))
		for name, srv := range in.MCP.Servers {
			rec := map[string]interface{}{"revision": srv.Revision}
			if srv.Detail != "" {
				rec["detail"] = srv.Detail
			}
			servers[name] = rec
		}
		manifest["mcp"] = map[string]interface{}{
			"pin_file_sha256": in.MCP.PinFileSHA256,
			"servers":         servers,
		}
	}

	manifestJSON, err := canonicalJSON(manifest)
	if err != nil {
		return nil, "", "", fmt.Errorf("marshal manifest: %w", err)
	}

	rosterHash, err := computeRosterHash(rosterMap)
	if err != nil {
		return nil, "", "", fmt.Errorf("compute roster hash: %w", err)
	}

	return json.RawMessage(manifestJSON), rosterHash, rosterFileSHA256, nil
}

// rosterToMap converts a Roster to a map suitable for JSON marshaling.
func rosterToMap(roster *config.Roster) (map[string]interface{}, error) {
	roMap := make(map[string]interface{})

	participants := make([]map[string]interface{}, len(roster.Participants))
	for i, p := range roster.Participants {
		pMap := map[string]interface{}{
			"id":             p.ID,
			"model":          p.Model,
			"route":          p.Route,
			"endpoint":       p.Endpoint,
			"eligible_roles": p.EligibleRoles,
			"pool":           p.Pool,
		}
		if p.Binary != "" {
			pMap["binary"] = p.Binary
		}
		if p.ContextTokens != nil {
			pMap["context_tokens"] = *p.ContextTokens
		}
		if p.BytesPerToken != nil {
			pMap["bytes_per_token"] = *p.BytesPerToken
		}
		if p.ReasoningEffort != "" {
			pMap["reasoning_effort"] = p.ReasoningEffort
		}
		participants[i] = pMap
	}
	roMap["participants"] = participants

	endpoints := make([]map[string]interface{}, len(roster.Endpoints))
	for i, e := range roster.Endpoints {
		eMap := map[string]interface{}{
			"name":               e.Name,
			"base_url":           e.BaseURL,
			"declared_location":  e.DeclaredLocation,
			"declared_execution": e.DeclaredExecution,
			"declared_billing":   e.DeclaredBilling,
			"network_dependency": e.NetworkDependency,
			"dialect":            e.Dialect,
			"max_tokens_field":   e.MaxTokensField,
		}
		if e.Auth != nil {
			eMap["auth"] = e.Auth.String()
		}
		if len(e.ExtraHeaders) > 0 {
			headers := make(map[string]string)
			for k, v := range e.ExtraHeaders {
				headers[k] = v.String()
			}
			eMap["extra_headers"] = headers
		}
		if len(e.Models) > 0 {
			eMap["models"] = e.Models
		}
		if e.TermsNote != "" {
			eMap["terms_note"] = e.TermsNote
		}
		if e.TokensPerByteMax != nil {
			eMap["tokens_per_byte_max"] = *e.TokensPerByteMax
		}
		if e.SpendingControl != "" {
			eMap["spending_control"] = e.SpendingControl
		}
		if e.RefereeModel != "" {
			eMap["referee_model"] = e.RefereeModel
			eMap["referee_template_hash"] = referee.TemplateHash()
			eMap["referee_command_template_hash"] = referee.CommandTemplateHash()
			eMap["referee_mcp_template_hash"] = referee.MCPTemplateHash()
		}
		if e.RateLimitScope != nil {
			eMap["rate_limit_scope"] = *e.RateLimitScope
		}
		if e.RateLimitPerModel {
			eMap["rate_limit_per_model"] = true
		}
		if e.BadGateway != "" {
			eMap["bad_gateway"] = e.BadGateway
		}
		if e.RefereeEndpoint != "" {
			eMap["referee_endpoint"] = e.RefereeEndpoint
		}
		if e.Dialect == config.DialectAnthropicMessagesV1 {
			eMap["prompt_cache"] = e.EffectivePromptCache()
		}
		if e.RefereeReasoningEffort != "" {
			eMap["referee_reasoning_effort"] = e.RefereeReasoningEffort
		}
		if e.MaxToolDefinitions != nil {
			eMap["max_tool_definitions"] = *e.MaxToolDefinitions
		}
		endpoints[i] = eMap
	}
	roMap["endpoints"] = endpoints

	presets := make(map[string]map[string]interface{})
	for name, preset := range roster.Presets {
		pMap := map[string]interface{}{
			"mode":   preset.Mode,
			"author": preset.Author,
		}
		if len(preset.Proposers) > 0 {
			pMap["proposers"] = preset.Proposers
		}
		if preset.Integrator != "" {
			pMap["integrator"] = preset.Integrator
		}
		if len(preset.RequiredReviewers) > 0 {
			pMap["required_reviewers"] = preset.RequiredReviewers
		}
		if len(preset.Tools) > 0 {
			pMap["tools"] = preset.Tools
		}
		if len(preset.ReviewerTools) > 0 {
			pMap["reviewer_tools"] = preset.ReviewerTools
		}
		if preset.MCPDeferred != nil {
			pMap["mcp_deferred"] = preset.MCPDeferred
		}
		if preset.Deadlines != nil {
			dMap := make(map[string]interface{})
			if preset.Deadlines.Attempt != nil {
				dMap["attempt"] = preset.Deadlines.Attempt.String()
			}
			if preset.Deadlines.Turn != nil {
				dMap["turn"] = preset.Deadlines.Turn.String()
			}
			if preset.Deadlines.Delivery != nil {
				dMap["delivery"] = preset.Deadlines.Delivery.String()
			}
			if preset.Deadlines.Provisional != nil {
				dMap["provisional"] = *preset.Deadlines.Provisional
			}
			if len(dMap) > 0 {
				pMap["deadlines"] = dMap
			}
		}
		if preset.Budgets != nil {
			bMap := make(map[string]interface{})
			if preset.Budgets.CalibrationSafety != nil {
				bMap["calibration_safety"] = *preset.Budgets.CalibrationSafety
			}
			if preset.Budgets.MessageOverheadTokens != nil {
				bMap["message_overhead_tokens"] = *preset.Budgets.MessageOverheadTokens
			}
			if preset.Budgets.RequestOverheadTokens != nil {
				bMap["request_overhead_tokens"] = *preset.Budgets.RequestOverheadTokens
			}
			if preset.Budgets.ContextMargin != nil {
				bMap["context_margin"] = *preset.Budgets.ContextMargin
			}
			if preset.Budgets.AuthorMaxOutputTokens != nil {
				bMap["author_max_output_tokens"] = *preset.Budgets.AuthorMaxOutputTokens
			}
			if preset.Budgets.ReviewerMaxOutputTokens != nil {
				bMap["reviewer_max_output_tokens"] = *preset.Budgets.ReviewerMaxOutputTokens
			}
			if preset.Budgets.ProposerMaxOutputTokens != nil {
				bMap["proposer_max_output_tokens"] = *preset.Budgets.ProposerMaxOutputTokens
			}
			if preset.Budgets.CritiqueMaxOutputTokens != nil {
				bMap["critique_max_output_tokens"] = *preset.Budgets.CritiqueMaxOutputTokens
			}
			if preset.Budgets.IntegratorMaxOutputTokens != nil {
				bMap["integrator_max_output_tokens"] = *preset.Budgets.IntegratorMaxOutputTokens
			}
			if preset.Budgets.DeliveryMaxTokens != nil {
				bMap["delivery_max_tokens"] = *preset.Budgets.DeliveryMaxTokens
			}
			if preset.Budgets.TurnMaxEstimatedTokens != nil {
				bMap["turn_max_estimated_tokens"] = *preset.Budgets.TurnMaxEstimatedTokens
			}
			if len(bMap) > 0 {
				pMap["budgets"] = bMap
			}
		}
		if preset.AllowWebWithRead != nil {
			pMap["allow_web_with_read"] = *preset.AllowWebWithRead
		}
		// Absent, min_reviewers is the number of required reviewers, which
		// the manifest already holds.
		if preset.MinReviewers != nil {
			pMap["min_reviewers"] = *preset.MinReviewers
		}
		if preset.Description != "" {
			pMap["description"] = preset.Description
		}
		presets[name] = pMap
	}
	roMap["presets"] = presets

	if sel, ok := roster.SelectorConfig(); ok {
		candidates := make([]map[string]interface{}, len(sel.Candidates))
		for i, c := range sel.Candidates {
			candidates[i] = map[string]interface{}{"name": c.Name, "mode": c.Mode, "description": c.Description}
		}
		selMap := map[string]interface{}{
			"model":             sel.Model,
			"endpoint":          sel.Endpoint,
			"pool":              sel.Pool,
			"candidates":        candidates,
			"fallback":          sel.Fallback,
			"timeout":           sel.Timeout.String(),
			"max_output_tokens": sel.MaxOutputTokens,
			"default":           sel.Default,
			"context":           sel.Context,
		}
		if sel.ContextTokens != nil {
			selMap["context_tokens"] = *sel.ContextTokens
		}
		if sel.BytesPerToken != nil {
			selMap["bytes_per_token"] = *sel.BytesPerToken
		}
		selMap["template_hash"] = selectorTemplateHash()
		roMap["selector"] = selMap
	}

	policy := map[string]interface{}{
		"local_only": roster.Policy.LocalOnly,
	}
	if len(roster.Policy.AllowedDestinations) > 0 {
		policy["allowed_destinations"] = roster.Policy.AllowedDestinations
	}
	roMap["policy"] = policy

	deadlines := make(map[string]interface{})
	if roster.Deadlines.Attempt != nil {
		deadlines["attempt"] = roster.Deadlines.Attempt.String()
	}
	if roster.Deadlines.Turn != nil {
		deadlines["turn"] = roster.Deadlines.Turn.String()
	}
	if roster.Deadlines.Delivery != nil {
		deadlines["delivery"] = roster.Deadlines.Delivery.String()
	}
	if roster.Deadlines.Provisional != nil {
		deadlines["provisional"] = *roster.Deadlines.Provisional
	}
	roMap["deadlines"] = deadlines

	budgets := make(map[string]interface{})
	if roster.Budgets.CalibrationSafety != nil {
		budgets["calibration_safety"] = *roster.Budgets.CalibrationSafety
	}
	if roster.Budgets.MessageOverheadTokens != nil {
		budgets["message_overhead_tokens"] = *roster.Budgets.MessageOverheadTokens
	}
	if roster.Budgets.RequestOverheadTokens != nil {
		budgets["request_overhead_tokens"] = *roster.Budgets.RequestOverheadTokens
	}
	if roster.Budgets.ContextMargin != nil {
		budgets["context_margin"] = *roster.Budgets.ContextMargin
	}
	if roster.Budgets.AuthorMaxOutputTokens != nil {
		budgets["author_max_output_tokens"] = *roster.Budgets.AuthorMaxOutputTokens
	}
	if roster.Budgets.ReviewerMaxOutputTokens != nil {
		budgets["reviewer_max_output_tokens"] = *roster.Budgets.ReviewerMaxOutputTokens
	}
	if roster.Budgets.ProposerMaxOutputTokens != nil {
		budgets["proposer_max_output_tokens"] = *roster.Budgets.ProposerMaxOutputTokens
	}
	if roster.Budgets.CritiqueMaxOutputTokens != nil {
		budgets["critique_max_output_tokens"] = *roster.Budgets.CritiqueMaxOutputTokens
	}
	if roster.Budgets.IntegratorMaxOutputTokens != nil {
		budgets["integrator_max_output_tokens"] = *roster.Budgets.IntegratorMaxOutputTokens
	}
	if roster.Budgets.DeliveryMaxTokens != nil {
		budgets["delivery_max_tokens"] = *roster.Budgets.DeliveryMaxTokens
	}
	if roster.Budgets.TurnMaxEstimatedTokens != nil {
		budgets["turn_max_estimated_tokens"] = *roster.Budgets.TurnMaxEstimatedTokens
	}
	roMap["budgets"] = budgets

	engine := make(map[string]interface{})
	if roster.Engine.StopGrace != nil {
		engine["stop_grace"] = roster.Engine.StopGrace.String()
	}
	if roster.Engine.MaxOpenTurns != nil {
		engine["max_open_turns"] = *roster.Engine.MaxOpenTurns
	}
	roMap["engine"] = engine

	retry := make(map[string]interface{})
	if roster.Retry.Max != nil {
		retry["max"] = *roster.Retry.Max
	}
	if roster.Retry.MaxAfterPossibleWork != nil {
		retry["max_after_possible_work"] = *roster.Retry.MaxAfterPossibleWork
	}
	if roster.Retry.Base != nil {
		retry["base"] = roster.Retry.Base.String()
	}
	if roster.Retry.MaxDelay != nil {
		retry["max_delay"] = roster.Retry.MaxDelay.String()
	}
	if roster.Retry.MaxServerWait != nil {
		retry["max_server_wait"] = roster.Retry.MaxServerWait.String()
	}
	if len(retry) > 0 {
		roMap["retry"] = retry
	}

	suspend := make(map[string]interface{})
	if roster.Suspend.After != nil {
		suspend["after"] = *roster.Suspend.After
	}
	if roster.Suspend.CheckInterval != nil {
		suspend["check_interval"] = roster.Suspend.CheckInterval.String()
	}
	if roster.Suspend.CheckMaxInterval != nil {
		suspend["check_max_interval"] = roster.Suspend.CheckMaxInterval.String()
	}
	if len(suspend) > 0 {
		roMap["suspend"] = suspend
	}

	pools := make(map[string]map[string]interface{})
	for name, pool := range roster.Pools {
		pMap := make(map[string]interface{})
		if pool.Concurrency != nil {
			pMap["concurrency"] = *pool.Concurrency
		}
		if pool.UncertainReleaseAfter != nil {
			pMap["uncertain_release_after"] = pool.UncertainReleaseAfter.String()
		}
		pools[name] = pMap
	}
	roMap["pools"] = pools

	quick := make(map[string]map[string]interface{})
	for name, qp := range roster.Quick {
		qMap := map[string]interface{}{
			"preset": qp.Preset,
			"drafts": qp.Drafts,
		}
		if qp.Budgets != nil {
			bMap := make(map[string]interface{})
			if qp.Budgets.CalibrationSafety != nil {
				bMap["calibration_safety"] = *qp.Budgets.CalibrationSafety
			}
			if qp.Budgets.MessageOverheadTokens != nil {
				bMap["message_overhead_tokens"] = *qp.Budgets.MessageOverheadTokens
			}
			if qp.Budgets.RequestOverheadTokens != nil {
				bMap["request_overhead_tokens"] = *qp.Budgets.RequestOverheadTokens
			}
			if qp.Budgets.ContextMargin != nil {
				bMap["context_margin"] = *qp.Budgets.ContextMargin
			}
			if qp.Budgets.AuthorMaxOutputTokens != nil {
				bMap["author_max_output_tokens"] = *qp.Budgets.AuthorMaxOutputTokens
			}
			if qp.Budgets.ReviewerMaxOutputTokens != nil {
				bMap["reviewer_max_output_tokens"] = *qp.Budgets.ReviewerMaxOutputTokens
			}
			if qp.Budgets.ProposerMaxOutputTokens != nil {
				bMap["proposer_max_output_tokens"] = *qp.Budgets.ProposerMaxOutputTokens
			}
			if qp.Budgets.CritiqueMaxOutputTokens != nil {
				bMap["critique_max_output_tokens"] = *qp.Budgets.CritiqueMaxOutputTokens
			}
			if qp.Budgets.IntegratorMaxOutputTokens != nil {
				bMap["integrator_max_output_tokens"] = *qp.Budgets.IntegratorMaxOutputTokens
			}
			if qp.Budgets.DeliveryMaxTokens != nil {
				bMap["delivery_max_tokens"] = *qp.Budgets.DeliveryMaxTokens
			}
			if qp.Budgets.TurnMaxEstimatedTokens != nil {
				bMap["turn_max_estimated_tokens"] = *qp.Budgets.TurnMaxEstimatedTokens
			}
			if len(bMap) > 0 {
				qMap["budgets"] = bMap
			}
		}
		if qp.EligibleRequestCategories != nil {
			qMap["eligible_request_categories"] = qp.EligibleRequestCategories
		}
		if qp.ProtectedPaths != nil {
			qMap["protected_paths"] = qp.ProtectedPaths
		}
		if qp.RequiredReviewTriggers != nil {
			qMap["required_review_triggers"] = qp.RequiredReviewTriggers
		}
		if qp.OutputEscalationRules != nil {
			qMap["output_escalation_rules"] = qp.OutputEscalationRules
		}
		quick[name] = qMap
	}
	roMap["quick"] = quick

	if roster.Tools != nil {
		toolsMap := make(map[string]interface{})
		if roster.Tools.AllowWebWithRead != nil {
			toolsMap["allow_web_with_read"] = *roster.Tools.AllowWebWithRead
		}
		if len(roster.Tools.ProtectedPaths) > 0 {
			toolsMap["protected_paths"] = roster.Tools.ProtectedPaths
		}
		if len(roster.Tools.FileEgressDestinations) > 0 {
			toolsMap["file_egress_destinations"] = roster.Tools.FileEgressDestinations
		}
		if roster.Tools.MaxFetchesPerTurn != nil {
			toolsMap["max_fetches_per_turn"] = *roster.Tools.MaxFetchesPerTurn
		}
		if roster.Tools.MaxCallsPerTurn != nil {
			toolsMap["max_calls_per_turn"] = *roster.Tools.MaxCallsPerTurn
		}
		if roster.Tools.MaxReviewerCalls != nil {
			toolsMap["max_reviewer_calls"] = *roster.Tools.MaxReviewerCalls
		}
		if roster.Tools.MaxResultBytes != nil {
			toolsMap["max_result_bytes"] = *roster.Tools.MaxResultBytes
		}
		if roster.Tools.ResultFloorBytes != nil {
			toolsMap["result_floor_bytes"] = *roster.Tools.ResultFloorBytes
		}
		if roster.Tools.ReviewerReserveBytes != nil {
			toolsMap["reviewer_reserve_bytes"] = *roster.Tools.ReviewerReserveBytes
		}
		if roster.Tools.Web != nil {
			webMap := make(map[string]interface{})
			if len(roster.Tools.Web.AllowedHosts) > 0 {
				webMap["allowed_hosts"] = roster.Tools.Web.AllowedHosts
			}
			// The search provider and host, never the credential reference's
			// value: the manifest records what the roster configures.
			if sc := roster.Tools.Web.Search; sc != nil {
				webMap["search"] = map[string]interface{}{"provider": sc.Provider, "host": sc.Host}
			}
			// Recorded only when false: absent and true leave the bytes as they were.
			if fp := roster.Tools.Web.FetchedPagesPublic; fp != nil && !*fp {
				webMap["fetched_pages_public"] = false
			}
			if len(webMap) > 0 {
				toolsMap["web"] = webMap
			}
		}
		if roster.Tools.Referee != nil {
			refereeMap := make(map[string]interface{})
			if roster.Tools.Referee.MaxOutputTokens != nil {
				refereeMap["max_output_tokens"] = *roster.Tools.Referee.MaxOutputTokens
			}
			if len(refereeMap) > 0 {
				toolsMap["referee"] = refereeMap
			}
		}
		if len(toolsMap) > 0 {
			roMap["tools"] = toolsMap
		}
	}

	roMap["default_preset"] = roster.DefaultPreset

	return roMap, nil
}

// canonicalJSON marshals an object to canonical JSON with sorted keys at every level.
func canonicalJSON(v interface{}) ([]byte, error) {
	data, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var obj interface{}
	if err := dec.Decode(&obj); err != nil {
		return nil, err
	}
	return encodeCanonical(obj)
}

// encodeCanonical encodes a value to canonical JSON with sorted keys at every level.
func encodeCanonical(v interface{}) ([]byte, error) {
	switch val := v.(type) {
	case map[string]interface{}:
		keys := make([]string, 0, len(val))
		for k := range val {
			keys = append(keys, k)
		}
		sort.Strings(keys)

		var buf bytes.Buffer
		buf.WriteString("{")
		for i, k := range keys {
			if i > 0 {
				buf.WriteString(",")
			}
			keyBytes, err := json.Marshal(k)
			if err != nil {
				return nil, err
			}
			buf.Write(keyBytes)
			buf.WriteString(":")
			valBytes, err := encodeCanonical(val[k])
			if err != nil {
				return nil, err
			}
			buf.Write(valBytes)
		}
		buf.WriteString("}")
		return buf.Bytes(), nil

	case []interface{}:
		var buf bytes.Buffer
		buf.WriteString("[")
		for i, item := range val {
			if i > 0 {
				buf.WriteString(",")
			}
			itemBytes, err := encodeCanonical(item)
			if err != nil {
				return nil, err
			}
			buf.Write(itemBytes)
		}
		buf.WriteString("]")
		return buf.Bytes(), nil

	default:
		return json.Marshal(v)
	}
}

// computeRosterHash computes the SHA-256 hash of the roster member.
func computeRosterHash(roster map[string]interface{}) (string, error) {
	data, err := canonicalJSON(roster)
	if err != nil {
		return "", err
	}
	hash := sha256.Sum256(data)
	return hex.EncodeToString(hash[:]), nil
}

// hashBytes computes SHA-256 hash of bytes.
func hashBytes(data []byte) string {
	hash := sha256.Sum256(data)
	return hex.EncodeToString(hash[:])
}

// RosterFileChanged reports whether the file at path has a different SHA-256 from sha256AtStart.
// A file that cannot be read is reported as changed, with nil error only when the cause is that it does not exist.
func RosterFileChanged(path, sha256AtStart string) (bool, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return true, nil
		}
		return true, err
	}
	currentSHA256 := hashBytes(data)
	return currentSHA256 != sha256AtStart, nil
}
