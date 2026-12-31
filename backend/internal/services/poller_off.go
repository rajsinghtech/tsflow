package services

import (
	"context"
	"errors"

	"github.com/rajsinghtech/tsflow/backend/internal/database"
)

const flowBackendOff = "off"

var errFlowsOff = errors.New("flow collection is off for this tailnet")

// FlowsOff reports whether this tailnet is configured to collect no flow logs.
func (p *Poller) FlowsOff() bool {
	return p != nil && p.config.FlowBackend == flowBackendOff
}

// flowsOffStore is the store of a poller that collects no flow logs. Device
// identities and retention cleanup work as usual. The poll cursor is
// withheld, so anything that measures missing flow data from that cursor
// finds nothing to measure and reports no backlog for a tailnet that will
// never poll. The saved cursor itself is left untouched.
type flowsOffStore struct {
	database.Store
}

func (flowsOffStore) GetPollState(context.Context, string) (*database.PollState, error) {
	return nil, errFlowsOff
}
