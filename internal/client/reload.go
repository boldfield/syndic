package client

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/boldfield/syndic/internal/wire"
)

// Reload asks the engine to end the run and start a new one in the same
// process. A refusal comes back as a *wire.Error.
func (c *Client) Reload(ctx context.Context, force bool) (wire.ReloadAcceptedReply, error) {
	var reply wire.ReloadAcceptedReply
	body, err := c.doRequest(ctx, wire.RequestReload, wire.ReloadRequest{Force: force})
	if err != nil {
		return reply, err
	}
	if err := json.Unmarshal(body, &reply); err != nil {
		return reply, fmt.Errorf("unmarshal reload reply: %w", err)
	}
	return reply, nil
}

// ReloadObservation is what a hello says about a reload being waited for.
type ReloadObservation int

const (
	// ReloadOtherStart: the engine answered without the reload_id, so it is
	// some other start (or the run that has not yet ended).
	ReloadOtherStart ReloadObservation = iota
	// ReloadRestarting: the engine carries the reload_id and is probing; it is
	// not failed and not confirmed.
	ReloadRestarting
	// ReloadConfirmed: the engine carries the reload_id and is started.
	ReloadConfirmed
)

// ClassifyReloadHello classifies a hello against the reload_id of a
// reload_accepted (v12 delta, section 6).
func ClassifyReloadHello(h wire.HelloReply, reloadID string) ReloadObservation {
	if reloadID == "" || h.ReloadID != reloadID {
		return ReloadOtherStart
	}
	if h.State == "started" {
		return ReloadConfirmed
	}
	return ReloadRestarting
}
