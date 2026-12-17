package config

import (
	"fmt"
	"math"
	"slices"
	"time"
)

// The selector's defaults and bounds (v11 delta, section 2).
const (
	DefaultSelectorTimeout         = 8 * time.Second
	DefaultSelectorMaxOutputTokens = 128
	MinSelectorCandidates          = 2
	MaxSelectorCandidates          = 8
	MaxPresetDescriptionBytes      = 200

	SelectorContextInput        = "input"
	SelectorContextPreviousMode = "previous_mode"
	SelectorContextHistory      = "history"
)

// Selector is [selector]: the model that chooses the mode of a turn among the
// operator's candidates. It is an API identity {endpoint, model} in the sense
// of the referee, not a participant (v11 delta, section 2). Absent keys are
// left as written; SelectorConfig resolves them.
type Selector struct {
	Model           string    `toml:"model"`
	Endpoint        string    `toml:"endpoint"`
	Pool            string    `toml:"pool"`
	Candidates      []string  `toml:"candidates"`
	Fallback        string    `toml:"fallback"`
	Timeout         *Duration `toml:"timeout"`
	MaxOutputTokens *int      `toml:"max_output_tokens"`
	Default         bool      `toml:"default"`
	Context         string    `toml:"context"`
	ContextTokens   *int      `toml:"context_tokens"`
	BytesPerToken   *float64  `toml:"bytes_per_token"`
}

// SelectorCandidate is one preset the selector may choose, with its mode and
// the operator's description.
type SelectorCandidate struct {
	Name        string
	Mode        string
	Description string
}

// SelectorSettings is the selector's configuration with every default applied.
type SelectorSettings struct {
	Model           string
	Endpoint        string
	Pool            string
	Candidates      []SelectorCandidate // lightest first, in the operator's order
	Fallback        string
	Timeout         time.Duration
	MaxOutputTokens int
	Default         bool
	Context         string
	ContextTokens   *int
	BytesPerToken   *float64
}

// selectorModeRank orders the modes lightest first.
var selectorModeRank = map[string]int{"solo": 0, "review": 1, ModeDeliberate: 2}

// SelectorConfig returns the resolved selector configuration, and false when
// the roster has no [selector].
func (r *Roster) SelectorConfig() (SelectorSettings, bool) {
	s := r.Selector
	if s == nil {
		return SelectorSettings{}, false
	}
	out := SelectorSettings{
		Model:           s.Model,
		Endpoint:        s.Endpoint,
		Pool:            s.Pool,
		Fallback:        s.Fallback,
		Timeout:         DefaultSelectorTimeout,
		MaxOutputTokens: DefaultSelectorMaxOutputTokens,
		Default:         s.Default,
		Context:         s.Context,
		ContextTokens:   s.ContextTokens,
		BytesPerToken:   s.BytesPerToken,
	}
	if out.Pool == "" {
		out.Pool = "default"
	}
	if out.Fallback == "" {
		out.Fallback = r.DefaultPreset
	}
	if out.Context == "" {
		out.Context = SelectorContextInput
	}
	if s.Timeout != nil {
		out.Timeout = s.Timeout.Duration
	}
	if s.MaxOutputTokens != nil {
		out.MaxOutputTokens = *s.MaxOutputTokens
	}
	for _, name := range s.Candidates {
		p := r.Presets[name]
		out.Candidates = append(out.Candidates, SelectorCandidate{Name: name, Mode: p.Mode, Description: p.Description})
	}
	return out, true
}

// SelectorFallback returns the preset a selected turn falls back to, and false
// when the roster has no [selector].
func (r *Roster) SelectorFallback() (string, bool) {
	s, ok := r.SelectorConfig()
	return s.Fallback, ok
}

// validateSelector applies the roster-load rules of v11 delta section 2. Each
// error names its cause and the offending name.
func (r *Roster) validateSelector(endpoints map[string]EndpointProfile) []error {
	s := r.Selector
	if s == nil {
		return nil
	}
	var errs []error
	if s.Model == "" {
		errs = append(errs, fmt.Errorf("selector: model is empty"))
	}
	if _, ok := endpoints[s.Endpoint]; !ok {
		errs = append(errs, fmt.Errorf("selector: unknown endpoint %q", s.Endpoint))
	} else {
		allowed := make(map[string]bool)
		for _, d := range r.Policy.AllowedDestinations {
			allowed[d] = true
		}
		for _, reason := range r.routingRefusals(Participant{Route: "api", Endpoint: s.Endpoint}, endpoints, allowed) {
			errs = append(errs, fmt.Errorf("selector: its input would go to endpoint %q, which the routing policy refuses: %s", s.Endpoint, reason))
		}
	}
	if s.Pool != "" && s.Pool != "default" {
		if _, ok := r.Pools[s.Pool]; !ok {
			errs = append(errs, fmt.Errorf("selector: unknown pool %q", s.Pool))
		}
	}
	if s.Timeout != nil && s.Timeout.Duration <= 0 {
		errs = append(errs, fmt.Errorf("selector: timeout %s is not a positive duration", s.Timeout.Duration))
	}
	if s.MaxOutputTokens != nil && *s.MaxOutputTokens < 1 {
		errs = append(errs, fmt.Errorf("selector: max_output_tokens must be at least 1, got %d", *s.MaxOutputTokens))
	}
	if s.ContextTokens != nil && *s.ContextTokens < 1 {
		errs = append(errs, fmt.Errorf("selector: context_tokens must be at least 1, got %d", *s.ContextTokens))
	}
	if s.BytesPerToken != nil && math.IsInf(*s.BytesPerToken, 0) {
		errs = append(errs, fmt.Errorf("selector: bytes_per_token must be finite, got %v", *s.BytesPerToken))
	} else if s.BytesPerToken != nil && !(*s.BytesPerToken > 0) {
		errs = append(errs, fmt.Errorf("selector: bytes_per_token must be positive, got %v", *s.BytesPerToken))
	}
	switch s.Context {
	case "", SelectorContextInput, SelectorContextPreviousMode, SelectorContextHistory:
	default:
		errs = append(errs, fmt.Errorf("selector: context %q is not one of %q, %q, %q",
			s.Context, SelectorContextInput, SelectorContextPreviousMode, SelectorContextHistory))
	}

	n := len(s.Candidates)
	if n < MinSelectorCandidates {
		errs = append(errs, fmt.Errorf("selector: %d candidates, at least %d are required", n, MinSelectorCandidates))
	}
	if n > MaxSelectorCandidates {
		errs = append(errs, fmt.Errorf("selector: %d candidates, at most %d are allowed", n, MaxSelectorCandidates))
	}
	seen := make(map[string]bool)
	prevRank, prevName := -1, ""
	for _, name := range s.Candidates {
		if seen[name] {
			errs = append(errs, fmt.Errorf("selector: candidate %q is listed twice", name))
			continue
		}
		seen[name] = true
		p, ok := r.Presets[name]
		if !ok {
			errs = append(errs, fmt.Errorf("selector: candidate %q is not a preset", name))
			continue
		}
		rank, ok := selectorModeRank[p.Mode]
		if !ok {
			continue // the preset's own unknown mode is refused with the preset
		}
		if rank < prevRank {
			errs = append(errs, fmt.Errorf("selector: candidate %q (mode %s) follows %q (heavier); candidates must run solo, review, deliberate",
				name, p.Mode, prevName))
		}
		prevRank, prevName = rank, name
		if p.Mode == "solo" {
			errs = append(errs, r.selectorFloor(name, p)...)
		}
	}

	fallback := s.Fallback
	if fallback == "" {
		fallback = r.DefaultPreset
		if !seen[fallback] {
			errs = append(errs, fmt.Errorf("selector: no fallback is set and default_preset %q is not a candidate", fallback))
		}
	} else if !seen[fallback] {
		errs = append(errs, fmt.Errorf("selector: fallback %q is not a candidate", fallback))
	}
	if p, ok := r.Presets[fallback]; ok && p.Mode == "solo" {
		errs = append(errs, fmt.Errorf("selector: fallback %q is solo-mode", fallback))
	}
	return errs
}

// selectorFloor refuses a solo-mode candidate that could stage a change or run
// a command: write, exec, or an MCP grant resolving to an effect tool.
func (r *Roster) selectorFloor(name string, p Preset) []error {
	var errs []error
	for _, tool := range []string{"write", "exec"} {
		if slices.Contains(p.Tools, tool) {
			errs = append(errs, fmt.Errorf("selector: solo-mode candidate %q has the %s tool", name, tool))
		}
	}
	for _, t := range r.mcpToolsOf(p.Tools) {
		if t.Class == MCPClassEffect {
			errs = append(errs, fmt.Errorf("selector: solo-mode candidate %q is granted effect MCP tool %s/%s", name, t.Server, t.Tool))
		}
	}
	return errs
}

// validatePresetDescription refuses a description over 200 bytes.
func validatePresetDescription(name string, p Preset) []error {
	if len(p.Description) > MaxPresetDescriptionBytes {
		return []error{fmt.Errorf("preset %q: description is %d bytes, at most %d are allowed", name, len(p.Description), MaxPresetDescriptionBytes)}
	}
	return nil
}
