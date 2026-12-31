package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/netip"
	"sort"
	"strings"
	"time"

	"github.com/rajsinghtech/tsflow/backend/internal/access"
	"github.com/rajsinghtech/tsflow/backend/internal/database"
	"github.com/rajsinghtech/tsflow/backend/internal/handlers"
	"github.com/rajsinghtech/tsflow/backend/internal/services"
)

// flowEndpoint is what a device or endpoint argument resolved to.
type flowEndpoint struct {
	id, name string
	device   services.Device
	known    bool // a device from the device list
	ids      []string
}

// resolveEndpoint finds a device, or an endpoint that only exists in stored
// flows: a subnet or exit address, the internet stand-in, or the id of a
// device that has left the device list. Stored endpoints have no owner, so
// a scoped view does not resolve them.
func (s *Service) resolveEndpoint(ctx context.Context, filter *access.DeviceScope, binding handlers.TailnetBinding, devices []services.Device, raw string) (flowEndpoint, error) {
	raw = strings.TrimSpace(raw)
	device, err := findDevice(devices, filter, raw)
	if err == nil {
		return flowEndpoint{id: device.ID, name: displayName(device), device: device, known: true}, nil
	}
	if !errors.Is(err, errDeviceNotFound) {
		return flowEndpoint{}, err
	}
	if knownDevice(devices, raw) || filter != nil {
		return flowEndpoint{}, errDeviceNotFound
	}
	if _, shared := handlers.PseudoEndpointName(raw); shared {
		return s.storedEndpoint(binding, raw), nil
	}
	if entry := deviceEntry(binding.Poller, raw); entry != nil {
		ep := s.storedEndpoint(binding, entry.ID)
		ep.ids = dedupe(append(equivalentIDs(binding.Poller, entry.ID, entry.IPs), raw))
		return ep, nil
	}
	if addr, perr := netip.ParseAddr(raw); perr == nil {
		ep := s.storedEndpoint(binding, raw)
		ep.ids = dedupe([]string{raw, addr.Unmap().String()})
		return ep, nil
	}
	queryCtx, cancel := context.WithTimeout(ctx, handlers.DefaultQueryTimeout)
	defer cancel()
	stored, err := s.h.Store().HasNodeID(queryCtx, binding.ID, raw)
	if err != nil {
		log.Printf("ERROR mcp endpoint lookup: %v", err)
		return flowEndpoint{}, queryError("endpoint", err)
	}
	if !stored {
		return flowEndpoint{}, fmt.Errorf("%q: %w", raw, errDeviceNotFound)
	}
	return s.storedEndpoint(binding, raw), nil
}

func (s *Service) storedEndpoint(binding handlers.TailnetBinding, id string) flowEndpoint {
	canonical, name, _ := s.present(nil, binding.Poller, id)
	return flowEndpoint{id: canonical, name: name, ids: []string{id}}
}

// timelineBucketSeconds keeps hourly buckets for every window past two
// hours. The shared default drops to daily buckets after 48 hours, which
// leaves a week-long window with about eight points.
func timelineBucketSeconds(start, end time.Time) int64 {
	if end.Unix()-start.Unix() <= 2*3600 {
		return 60
	}
	return 3600
}

func storedAliases(poller *services.Poller) map[string]string {
	if poller == nil {
		return nil
	}
	aliases := poller.GetDeviceCache().StoredAliases()
	for id := range aliases {
		if _, shared := handlers.PseudoEndpointName(id); shared {
			delete(aliases, id)
		}
	}
	return aliases
}

func pairKey(a, b string) [2]string {
	if b < a {
		a, b = b, a
	}
	return [2]string{a, b}
}

// dropAliasRepeats removes new pairs that the lookback holds under another
// id of the same devices. ListNewPairs compares stored ids only.
func (s *Service) dropAliasRepeats(ctx context.Context, tailnet string, aliases map[string]string, pairs []database.NewPair, priorStart, start time.Time, types []string) ([]database.NewPair, error) {
	if len(aliases) == 0 || len(pairs) == 0 {
		return pairs, nil
	}
	canon := func(id string) string {
		if c, ok := aliases[id]; ok {
			return c
		}
		return id
	}
	forms := map[string][]string{}
	for alias, c := range aliases {
		forms[c] = append(forms[c], alias)
	}
	// A prior pair that differs from a candidate in stored form has at
	// least one end stored under a different id.
	var others []string
	seen := map[string]bool{}
	for _, p := range pairs {
		for _, id := range [2]string{p.SrcNodeID, p.DstNodeID} {
			if seen[id] {
				continue
			}
			seen[id] = true
			c := canon(id)
			if c != id {
				others = append(others, c)
			}
			for _, f := range forms[c] {
				if f != id {
					others = append(others, f)
				}
			}
		}
	}
	if len(others) == 0 {
		return pairs, nil
	}
	prior, err := s.h.Store().DistinctPairsTouching(ctx, tailnet, others, priorStart, start, types)
	if err != nil {
		return nil, err
	}
	if len(prior) == 0 {
		return pairs, nil
	}
	old := make(map[[2]string]struct{}, len(prior))
	for _, p := range prior {
		old[pairKey(canon(p[0]), canon(p[1]))] = struct{}{}
	}
	kept := pairs[:0]
	for _, p := range pairs {
		if _, ok := old[pairKey(canon(p.SrcNodeID), canon(p.DstNodeID))]; !ok {
			kept = append(kept, p)
		}
	}
	return kept, nil
}

// mergeNewPairs presents new pairs under canonical ids, merging rows stored
// under several ids of the same devices. Newest first, then by volume.
func (s *Service) mergeNewPairs(filter *access.DeviceScope, poller *services.Poller, rows []database.NewPair) []newPairOut {
	type shown struct {
		id, name string
		ok       bool
	}
	memo := map[string]shown{}
	present := func(id string) shown {
		v, hit := memo[id]
		if !hit {
			v.id, v.name, v.ok = s.present(filter, poller, id)
			memo[id] = v
		}
		return v
	}
	index := map[[2]string]int{}
	out := make([]newPairOut, 0, len(rows))
	merged := false
	for _, row := range rows {
		src, dst := present(row.SrcNodeID), present(row.DstNodeID)
		if !src.ok || !dst.ok {
			continue
		}
		// A device talking to itself, under one id or two of its ids, is
		// not a new connection.
		if src.id == dst.id {
			continue
		}
		key := pairKey(src.id, dst.id)
		if i, ok := index[key]; ok {
			p := &out[i]
			tx, rx := row.TxBytes, row.RxBytes
			if p.SrcNodeID != src.id {
				tx, rx = rx, tx
			}
			p.TxBytes += tx
			p.RxBytes += rx
			p.TotalBytes += row.TotalBytes
			p.FlowCount += row.FlowCount
			if row.FirstSeen.Before(p.FirstSeen) {
				p.FirstSeen = row.FirstSeen
			}
			merged = true
			continue
		}
		index[key] = len(out)
		out = append(out, newPairOut{
			SrcNodeID: src.id, SrcName: src.name, DstNodeID: dst.id, DstName: dst.name,
			TxBytes: row.TxBytes, RxBytes: row.RxBytes, TotalBytes: row.TotalBytes, FlowCount: row.FlowCount,
			FirstSeen: row.FirstSeen,
		})
	}
	if merged {
		sort.SliceStable(out, func(i, j int) bool {
			if !out[i].FirstSeen.Equal(out[j].FirstSeen) {
				return out[i].FirstSeen.After(out[j].FirstSeen)
			}
			return out[i].TotalBytes > out[j].TotalBytes
		})
	}
	return out
}

// scopedIDs lists every stored id of the devices a scoped view keeps.
func scopedIDs(filter *access.DeviceScope, poller *services.Poller, aliases map[string]string) []string {
	if poller == nil {
		return nil
	}
	keep := map[string]bool{}
	var ids []string
	for _, d := range poller.GetDeviceCache().Devices() {
		if filter.Matches(d.User, d.Tags) {
			keep[d.ID] = true
			ids = append(ids, d.ID)
		}
	}
	for alias, c := range aliases {
		if keep[c] {
			ids = append(ids, alias)
		}
	}
	return ids
}

// portsDroppedAtIngest reports whether ingest cut a full port list. Ingest
// keeps 20 ports per pair and minute without recording what it dropped,
// but the TCP and UDP totals then exceed the bytes the kept ports hold.
func portsDroppedAtIngest(protocols []protocolOut, ports []portOut) bool {
	if len(ports) < maxPorts {
		return false
	}
	hasPorts := func(proto int) bool { return proto == 6 || proto == 17 }
	var total, kept int64
	for _, p := range protocols {
		if hasPorts(p.Protocol) {
			total += p.Bytes
		}
	}
	for _, p := range ports {
		if hasPorts(p.Proto) {
			kept += p.Bytes
		}
	}
	return total > kept
}

type timelinePart struct {
	trafficType string
	rows        []database.BandwidthBucket
}

// timelineSeries reads each id's series per traffic type and returns the
// bucket size the store used. The store may answer with coarser buckets
// than asked. If that changes between reads, all are read again at the
// coarser size so one result never mixes sizes.
func (s *Service) timelineSeries(ctx context.Context, tailnet string, ids, types []string, start, end time.Time, size int64) ([]timelinePart, int64, error) {
	for {
		var parts []timelinePart
		mixed := false
		for _, typ := range types {
			for _, id := range ids {
				rows, used, err := s.h.Store().GetNodeBandwidthBucketed(ctx, tailnet, start, end, id, []string{typ}, size)
				if err != nil {
					return nil, 0, err
				}
				if used > size {
					size = used
					mixed = len(parts) > 0
				}
				parts = append(parts, timelinePart{typ, rows})
			}
		}
		if !mixed {
			return parts, size, nil
		}
	}
}
