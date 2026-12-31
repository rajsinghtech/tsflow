package services

// AuditPollerMetrics is one enabled audit poller's state for /metrics.
type AuditPollerMetrics struct {
	AuditPollerStatus
	PollErrors int64
}

// MetricsSnapshot lists the audit pollers that have a source. Tailnets with
// audit off are left out, so their idle pollers do not look broken.
func (m *AuditManager) MetricsSnapshot() []AuditPollerMetrics {
	if m == nil {
		return nil
	}
	var out []AuditPollerMetrics
	for _, id := range m.order {
		p := m.pollers[id]
		if !p.enabled() {
			continue
		}
		p.mu.Lock()
		out = append(out, AuditPollerMetrics{AuditPollerStatus: p.status, PollErrors: p.pollErrors})
		p.mu.Unlock()
	}
	return out
}
