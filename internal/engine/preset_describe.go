package engine

import (
	"errors"
	"slices"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/wire"
)

// DescribePreset answers preset{name} (v24 delta, section 4, "Reading a
// preset"): the preset as a turn submitted now under that name with no quick
// profile would run under it. It reads no journal row and writes nothing. The
// name's form has been judged by the caller; the run having no manifest is
// refused probing whatever the name, and with one an unknown name is
// preset_invalid.
func (e *Engine) DescribePreset(name string) (wire.PresetReply, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.manifestHash == "" {
		return wire.PresetReply{}, refusal(wire.ErrorCodeProbing)
	}
	// The resolution Submit uses for a name with no quick profile. Resolve
	// reads an empty name as the default preset; a request names one, and no
	// preset is called "".
	var eff config.Effective
	var err error
	if name == "" {
		err = config.ErrUnknownPreset
	} else {
		eff, err = e.roster.Resolve(name, "")
	}
	switch {
	case errors.Is(err, config.ErrUnknownPreset):
		invalid := refusal(wire.ErrorCodePresetInvalid)
		invalid.Detail = strPtr(err.Error())
		return wire.PresetReply{}, invalid
	case err != nil:
		return wire.PresetReply{}, err
	}
	p := eff.Preset
	reply := wire.PresetReply{
		Name:             eff.PresetName,
		ManifestHash:     e.manifestHash,
		Mode:             p.Mode,
		Tools:            nonNil(p.Tools),
		ReviewerTools:    nonNil(p.ReviewerTools),
		AllowWebWithRead: e.roster.AllowWebWithFile(p),
		NetworkAllow:     nonNil(eff.NetworkAllow),
		FileHolding:      e.fileHoldingServers(p),
	}
	required := p.RequiredReviewers
	if p.Mode == config.ModeDeliberate {
		reply.Proposers = p.DeliberateProposers()
		reply.Integrator = p.DeliberateIntegrator()
		required = p.EffectiveRequiredReviewers()
	} else {
		reply.Author = p.Author
	}
	reply.RequiredReviewers = nonNil(required)
	reply.MinReviewers = len(required)
	if p.MinReviewers != nil {
		reply.MinReviewers = *p.MinReviewers
	}
	return reply, nil
}

// fileHoldingServers names, sorted, the MCP servers among those whose tools
// either list of the preset grants that are file-holding now. Never nil.
func (e *Engine) fileHoldingServers(p config.Preset) []string {
	out := []string{}
	for _, set := range [][]string{p.Tools, p.ReviewerTools} {
		for _, entry := range set {
			if !config.IsMCPGrant(entry) {
				continue
			}
			refs, _ := e.roster.MCPGrantTools(entry)
			for _, ref := range refs {
				if e.roster.MCPFileHolding(ref.Server) && !slices.Contains(out, ref.Server) {
					out = append(out, ref.Server)
				}
			}
		}
	}
	slices.Sort(out)
	return out
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return slices.Clone(s)
}
