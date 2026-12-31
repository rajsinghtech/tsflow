package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/rajsinghtech/tsflow/backend/internal/audit"
	"github.com/rajsinghtech/tsflow/backend/internal/handlers"
	"github.com/rajsinghtech/tsflow/backend/internal/services"
)

const (
	// maxAuditDiff caps one event's diff in a search result.
	maxAuditDiff = 8000
	// maxAuditEventDiff caps the diff when one event is read by id.
	maxAuditEventDiff = 32000
	// maxAuditPageDiffs ends a search page early once its diffs reach this
	// size, so every diff on the page is shown.
	maxAuditPageDiffs = 64000
)

// bindAudit binds the tailnet for an audit tool. A tailnet with no audit
// source and nothing stored is an error, since an empty result would read
// as "nothing happened". With older events stored, warning says so.
func (s *Service) bindAudit(ctx context.Context, v Viewer, raw string) (handlers.TailnetBinding, string, error) {
	binding, warning, missing, err := s.bindAuditSource(ctx, v, raw)
	if err == nil && missing {
		return binding, "", errNoAuditSource(binding.ID)
	}
	return binding, warning, err
}

func errNoAuditSource(tailnet string) error {
	return fmt.Errorf("audit logs are not collected for tailnet %q: it has no audit source configured", tailnet)
}

// bindAuditSource is bindAudit, reporting a missing source instead of
// failing on it.
func (s *Service) bindAuditSource(ctx context.Context, v Viewer, raw string) (binding handlers.TailnetBinding, warning string, missing bool, err error) {
	binding, err = s.bind(v, raw)
	if err != nil {
		return binding, "", false, err
	}
	src, err := s.h.AuditSource(ctx, binding)
	if err != nil {
		log.Printf("ERROR mcp audit source: %v", err)
		return binding, "", false, errors.New("failed to read audit logs")
	}
	if src.Enabled {
		return binding, "", false, nil
	}
	if src.Newest == nil {
		return binding, "", true, nil
	}
	return binding, fmt.Sprintf("Audit logs are no longer collected for tailnet %q. Only events stored earlier are shown; the newest is from %s.",
		binding.ID, src.Newest.Format(time.RFC3339)), false, nil
}

// checkAuditCategories rejects unknown categories the way the REST route
// does. Values may be comma separated and in any case.
func checkAuditCategories(values []string) error {
	for _, value := range values {
		for _, part := range strings.Split(value, ",") {
			part = strings.TrimSpace(part)
			if part == "" || audit.KnownCategory(strings.ToLower(part)) {
				continue
			}
			valid := make([]string, 0, len(audit.Categories))
			for _, c := range audit.Categories {
				valid = append(valid, string(c.ID))
			}
			return fmt.Errorf("unknown category %q. Valid categories: %s", part, strings.Join(valid, ", "))
		}
	}
	return nil
}

// auditEventDiff diffs policy edits, and other events with a value too
// long to show whole. A long value on a create or delete event diffs
// against nothing, so all of it can still be read.
func auditEventDiff(e audit.Event) audit.Diff {
	if len(e.Old) == 0 && len(e.New) == 0 {
		return audit.Diff{}
	}
	if e.Category != audit.CategoryPolicy && len(e.Old) <= maxAuditValue && len(e.New) <= maxAuditValue {
		return audit.Diff{}
	}
	return audit.EventDiff(e.Old, e.New)
}

func (o *auditEventOut) setDiff(d audit.Diff, offset, limit int) {
	if d.Text == "" {
		return
	}
	o.LinesAdded, o.LinesRemoved = d.Added, d.Removed
	rest := d.Text[offset:]
	if len(rest) <= limit {
		o.Diff = rest
		return
	}
	cut := strings.LastIndexByte(rest[:limit], '\n') + 1
	if cut == 0 {
		cut = limit
		for cut > 0 && !utf8.RuneStart(rest[cut]) {
			cut--
		}
	}
	o.Diff = rest[:cut]
	o.DiffTruncated = true
	o.NextDiffOffset = offset + cut
}

// auditSearchEvent answers audit_search for one event id.
func (s *Service) auditSearchEvent(ctx context.Context, binding handlers.TailnetBinding, in auditSearchIn) (auditSearchOut, error) {
	if in.EventID < 0 {
		return auditSearchOut{}, errors.New("eventId must be positive")
	}
	if in.Start != "" || in.End != "" || len(in.Actor)+len(in.Target)+len(in.Event)+len(in.Category)+len(in.ActorType) > 0 ||
		in.Ephemeral || in.FailedOnly || in.Query != "" || in.Cursor != "" {
		return auditSearchOut{}, errors.New("eventId reads one event; leave out the other filters")
	}
	e, err := s.h.AuditEvent(ctx, binding, in.EventID)
	if errors.Is(err, audit.ErrNotFound) {
		return auditSearchOut{}, fmt.Errorf("audit event %d not found", in.EventID)
	}
	if err != nil {
		log.Printf("ERROR mcp audit_search event: %v", err)
		return auditSearchOut{}, errors.New("failed to read audit logs")
	}
	d := auditEventDiff(e)
	if in.DiffOffset < 0 || (in.DiffOffset > 0 && in.DiffOffset >= len(d.Text)) {
		return auditSearchOut{}, errors.New("diffOffset is outside this event's diff; pass nextDiffOffset from an earlier result")
	}
	out := toAuditEventOut(e)
	out.setDiff(d, in.DiffOffset, maxAuditEventDiff)
	at := e.EventTime.Format(time.RFC3339)
	return auditSearchOut{Tailnet: binding.ID, Start: at, End: at, Events: []auditEventOut{out}}, nil
}

// resolveAuditNode finds the audit history of a device given by node id,
// hostname, name or IP. The device list is asked first, then the names
// recorded in the audit log, which still know removed devices. note
// explains an empty history for a current device.
func (s *Service) resolveAuditNode(ctx context.Context, binding handlers.TailnetBinding, raw string, limit int) (summary *audit.NodeSummary, page audit.Page, note string, err error) {
	read := func(id string) (*audit.NodeSummary, audit.Page, string, error) {
		summary, page, err := s.h.AuditNode(ctx, binding, id, limit)
		if err != nil {
			log.Printf("ERROR mcp device_audit: %v", err)
			return nil, audit.Page{}, "", errors.New("failed to read audit logs")
		}
		return summary, page, "", nil
	}
	named := func(name string) ([]audit.NodeRef, error) {
		nodes, err := s.h.AuditNodesNamed(ctx, binding, name, 10)
		if err != nil {
			log.Printf("ERROR mcp device_audit lookup: %v", err)
			return nil, errors.New("failed to read audit logs")
		}
		return nodes, nil
	}
	if summary, page, _, err = read(raw); err != nil || summary != nil {
		return summary, page, "", err
	}

	devices, listErr := s.devices(ctx, binding)
	if listErr != nil {
		log.Printf("WARN mcp device_audit devices: %v", listErr)
	}
	name := strings.TrimSuffix(raw, ".")
	device, earlier, found, findErr := findAuditDevice(binding, devices, name)
	if findErr != nil {
		return nil, audit.Page{}, "", findErr
	}
	if found {
		ids := dedupe(append([]string{device.NodeID, device.ID, device.LegacyID}, equivalentIDs(binding.Poller, device.ID, nil)...))
		for _, id := range ids {
			if id == raw {
				continue
			}
			if summary, page, _, err = read(id); err != nil {
				return nil, audit.Page{}, "", err
			}
			if summary != nil {
				if len(earlier) > 0 {
					note = fmt.Sprintf("Showing the current device %s. Earlier devices that also match %q: %s.", ids[0], raw, describeAuditDevices(earlier))
				}
				return summary, page, note, nil
			}
		}
		note = fmt.Sprintf("No audit events are stored for device %s.", ids[0])
		others, err := named(displayName(device))
		if err != nil {
			return nil, audit.Page{}, "", err
		}
		if len(others) > 0 {
			note += " Other devices recorded under this name: " + describeAuditNodes(others) + "."
		} else if len(earlier) > 0 {
			note += " Earlier devices that also match: " + describeAuditDevices(earlier) + "."
		}
		return nil, audit.Page{Events: []audit.Event{}}, note, nil
	}

	nodes, err := named(name)
	if err != nil {
		return nil, audit.Page{}, "", err
	}
	switch {
	case len(nodes) == 1:
		return read(nodes[0].ID)
	case len(nodes) > 1:
		return nil, audit.Page{}, "", fmt.Errorf("%q matches several devices in the audit log; pass one node id: %s", raw, describeAuditNodes(nodes))
	case listErr != nil:
		return nil, audit.Page{}, "", errors.New("failed to list devices; pass the device's node id")
	}
	return nil, audit.Page{}, "", fmt.Errorf("no device or audit history found for %q; pass a node id or hostname from search_devices, or search with audit_search target", raw)
}

func describeAuditNodes(nodes []audit.NodeRef) string {
	parts := make([]string, 0, len(nodes))
	for _, n := range nodes {
		parts = append(parts, fmt.Sprintf("%s (%s, last event %s)", n.ID, n.Name, n.LastEvent.Format(time.RFC3339)))
	}
	return strings.Join(parts, ", ")
}

// findAuditDevice picks the device raw names. The device cache also keeps
// removed devices for a while, so an id or address goes to the device the
// cache resolves it to, and a name goes to the device in the live list.
// earlier lists the removed devices that matched too.
func findAuditDevice(binding handlers.TailnetBinding, devices []services.Device, raw string) (device services.Device, earlier []services.Device, found bool, err error) {
	var cache *services.DeviceCache
	if binding.Poller != nil {
		cache = binding.Poller.GetDeviceCache()
	}
	byID := func(match func(services.Device) bool) []services.Device {
		var out []services.Device
		for _, d := range devices {
			if match(d) {
				out = append(out, d)
			}
		}
		sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
		return out
	}
	if cache != nil {
		if entry := deviceEntry(binding.Poller, raw); entry != nil {
			matches := byID(func(d services.Device) bool { return d.ID == entry.ID || hasAddress(d, raw) })
			for i, d := range matches {
				if d.ID == entry.ID {
					return d, append(matches[:i:i], matches[i+1:]...), true, nil
				}
			}
		}
	}
	if matches := byID(func(d services.Device) bool { return d.ID == raw || d.NodeID == raw || hasAddress(d, raw) }); len(matches) > 0 {
		return matches[0], matches[1:], true, nil
	}
	matches := byID(func(d services.Device) bool { return nameMatch(d, raw) })
	switch len(matches) {
	case 0:
		return device, nil, false, nil
	case 1:
		return matches[0], nil, true, nil
	}
	var live []services.Device
	if cache != nil {
		for _, d := range matches {
			if cache.InDeviceList(d.ID) {
				live = append(live, d)
			} else {
				earlier = append(earlier, d)
			}
		}
	}
	if len(live) == 1 {
		return live[0], earlier, true, nil
	}
	if len(live) > 1 {
		matches = live
	}
	return device, nil, false, fmt.Errorf("%q matches %d devices; pass one node id: %s", raw, len(matches), describeAuditDevices(matches))
}

func describeAuditDevices(devices []services.Device) string {
	const most = 10
	var parts []string
	for i, d := range devices {
		if i == most {
			parts = append(parts, fmt.Sprintf("and %d more", len(devices)-most))
			break
		}
		id := d.NodeID
		if id == "" {
			id = d.ID
		}
		desc := d.Name
		if desc == "" {
			desc = d.Hostname
		}
		if len(d.Addresses) > 0 {
			desc += ", " + d.Addresses[0]
		}
		parts = append(parts, fmt.Sprintf("%s (%s)", id, desc))
	}
	return strings.Join(parts, ", ")
}
