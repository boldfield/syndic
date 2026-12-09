package server_test

import (
	"errors"
	"testing"

	"github.com/boldfield/syndic/internal/server"
	"github.com/boldfield/syndic/internal/wire"
)

// The seam that withholds a feature leaves the real server otherwise as it is:
// hello omits the feature, the items of conversations carry no name, and the
// requests of the feature are answered bad_request.
func TestWithholdFeatures(t *testing.T) {
	for _, tc := range []struct {
		name     string
		withhold []string
		names    bool
		selects  bool
	}{
		{"none", nil, true, true},
		{"select", []string{wire.FeatureConversationSelect}, true, false},
		{"names takes select with it", []string{wire.FeatureConversationNames}, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			seedConversations(t, h.Store, 1, 1)
			s := serveWith(t, h.Engine, h.Store, h.Hub, func(o *server.Options) { o.WithholdFeatures = tc.withhold })
			c := s.dial()
			if got := c.HelloHasFeature(wire.FeatureConversationNames); got != tc.names {
				t.Errorf("conversation_names in hello = %v", got)
			}
			if got := c.HelloHasFeature(wire.FeatureConversationSelect); got != tc.selects {
				t.Errorf("conversation_select in hello = %v", got)
			}
			list, err := c.Conversations(ctxT(t), nil, "", 10, false)
			if err != nil || len(list.Items) != 1 {
				t.Fatalf("list = %+v, %v", list, err)
			}
			if got := list.Items[0].Name.Listed; got != tc.names {
				t.Errorf("name listed = %v", got)
			}
			var we *wire.Error
			_, err = c.ConversationName(ctxT(t), list.Items[0].ID)
			if refused := errors.As(err, &we) && we.Code == wire.ErrorCodeBadRequest; refused == tc.names {
				t.Errorf("conversation_name: %v", err)
			}
		})
	}
}
