package server

import (
	"slices"

	"github.com/boldfield/syndic/internal/wire"
)

// withheldFeatures is the set a WithholdFeatures option names. A feature that
// needs another is withheld with it: conversation_select needs
// conversation_names.
func withheldFeatures(names []string) map[string]bool {
	set := make(map[string]bool, len(names)+1)
	for _, n := range names {
		set[n] = true
	}
	if set[wire.FeatureConversationNames] {
		set[wire.FeatureConversationSelect] = true
	}
	return set
}

// has reports whether the server does what feature names.
func (s *Server) has(feature string) bool { return !s.withheld[feature] }

// offeredFeatures is features without the withheld ones.
func (s *Server) offeredFeatures(features []string) []string {
	if len(s.withheld) == 0 {
		return features
	}
	return slices.DeleteFunc(slices.Clone(features), func(f string) bool { return s.withheld[f] })
}
