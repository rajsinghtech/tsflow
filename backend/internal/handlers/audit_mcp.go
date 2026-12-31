package handlers

import (
	"context"
	"errors"
	"time"

	"github.com/rajsinghtech/tsflow/backend/internal/audit"
	"github.com/rajsinghtech/tsflow/backend/internal/config"
)

// AuditSourceState says whether a tailnet's audit logs are being collected.
type AuditSourceState struct {
	// Enabled is false when the tailnet has no audit source.
	Enabled bool
	// Newest is the newest stored event. Only read when Enabled is false;
	// nil means nothing is stored.
	Newest *time.Time
}

// AuditSource reports the audit source of one tailnet for the MCP tools.
func (h *Handlers) AuditSource(ctx context.Context, binding TailnetBinding) (AuditSourceState, error) {
	if h == nil || h.audit == nil {
		return AuditSourceState{}, errors.New("audit logs are not enabled")
	}
	if src, ok := h.audit.Status(binding.ID); ok && src.Backend != "" && src.Backend != config.AuditBackendOff {
		return AuditSourceState{Enabled: true}, nil
	}
	page, err := h.audit.Store().Query(ctx, audit.Filter{TailnetID: binding.ID, Limit: 1})
	if err != nil {
		return AuditSourceState{}, err
	}
	if len(page.Events) == 0 {
		return AuditSourceState{}, nil
	}
	newest := page.Events[0].EventTime
	return AuditSourceState{Newest: &newest}, nil
}

// AuditEvent returns one event of the tailnet for the MCP tools.
func (h *Handlers) AuditEvent(ctx context.Context, binding TailnetBinding, id int64) (audit.Event, error) {
	if h == nil || h.audit == nil {
		return audit.Event{}, errors.New("audit logs are not enabled")
	}
	return h.audit.Store().Get(ctx, binding.ID, id)
}

// AuditNodesNamed finds devices by the name recorded in the audit log.
func (h *Handlers) AuditNodesNamed(ctx context.Context, binding TailnetBinding, name string, limit int) ([]audit.NodeRef, error) {
	if h == nil || h.audit == nil {
		return nil, errors.New("audit logs are not enabled")
	}
	return h.audit.Store().NodesNamed(ctx, binding.ID, name, limit)
}
