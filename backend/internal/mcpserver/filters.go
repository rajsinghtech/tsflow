package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"log"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/rajsinghtech/tsflow/backend/internal/access"
	"github.com/rajsinghtech/tsflow/backend/internal/database"
	"github.com/rajsinghtech/tsflow/backend/internal/handlers"
	"github.com/rajsinghtech/tsflow/backend/internal/services"
)

// flowFilter is the parsed port, tag and user arguments of one call.
type flowFilter struct {
	port int
	// byDevice is true when tag or user narrows the devices.
	byDevice bool
	// ids holds every stored id of the matching devices.
	ids  []string
	keep map[string]bool
}

func (f flowFilter) active() bool { return f.port > 0 || f.byDevice }

// empty reports a device filter that matches nothing in this view.
func (f flowFilter) empty() bool { return f.byDevice && len(f.ids) == 0 }

func (f flowFilter) keeps(id string) bool { return !f.byDevice || f.keep[id] }

func bareTag(tag string) string {
	return strings.TrimPrefix(strings.ToLower(strings.TrimSpace(tag)), "tag:")
}

func hasTag(tags []string, want string) bool {
	for _, t := range tags {
		if bareTag(t) == want {
			return true
		}
	}
	return false
}

// parseFlowFilter validates the filter arguments and resolves tag and user
// to devices. A tag or user that no device in the tailnet has is an error,
// so a typo does not read as an absence of traffic.
func (s *Service) parseFlowFilter(ctx context.Context, scope *access.DeviceScope, binding handlers.TailnetBinding, port int, tag, user string, types []string) (flowFilter, error) {
	f := flowFilter{port: port}
	if port < 0 || port > 65535 {
		return f, errors.New("port must be between 1 and 65535")
	}
	if port > 0 && len(types) == 1 && types[0] == "physical" {
		return f, errors.New("physical traffic has no service ports; drop port or include another traffic type")
	}
	rawTag, user := strings.TrimSpace(tag), strings.TrimSpace(user)
	if rawTag == "" && user == "" {
		return f, nil
	}
	tag = bareTag(rawTag)
	if rawTag != "" && tag == "" {
		return f, errors.New("tag needs a name, such as tag:web")
	}
	devices, err := s.devices(ctx, binding)
	if err != nil {
		log.Printf("ERROR mcp filter devices: %v", err)
		return f, errors.New("failed to list devices")
	}
	f.byDevice = true
	f.keep = map[string]bool{}
	add := func(id string) {
		if id != "" && !f.keep[id] {
			f.keep[id] = true
			f.ids = append(f.ids, id)
		}
	}
	// A tagged device belongs to its tags. Its user is only whoever
	// registered it, so user alone leaves it out. With tag, user picks
	// the tagged devices that login registered.
	registered := 0
	matches := func(d services.Device) bool {
		if tag != "" && !hasTag(d.Tags, tag) {
			return false
		}
		if user == "" {
			return true
		}
		if !strings.EqualFold(strings.TrimSpace(d.User), user) {
			return false
		}
		if tag == "" && len(d.Tags) > 0 {
			registered++
			return false
		}
		return true
	}
	matched := 0
	for _, d := range devices {
		if !matches(d) {
			continue
		}
		matched++
		if !scope.Matches(d.User, d.Tags) {
			continue
		}
		for _, id := range equivalentIDs(binding.Poller, d.ID, d.Addresses) {
			add(id)
		}
		add(d.NodeID)
		add(d.LegacyID)
	}
	for alias, c := range storedAliases(binding.Poller) {
		if f.keep[c] {
			add(alias)
		}
	}
	// The cache can drop a removed device shortly before its last flows
	// expire. Scoped views hide such devices, so only unscoped ones look.
	if binding.Poller != nil && scope == nil {
		queryCtx, cancel := context.WithTimeout(ctx, handlers.DefaultQueryTimeout)
		defer cancel()
		stored, err := s.h.Store().GetNodeMetadata(queryCtx, binding.ID)
		if err != nil {
			log.Printf("ERROR mcp filter metadata: %v", err)
			return f, queryError("device identities", err)
		}
		cache := binding.Poller.GetDeviceCache()
		gone := cache.Uncached(stored)
		for _, d := range gone.Devices() {
			if !matches(d) {
				continue
			}
			matched++
			for _, id := range gone.EquivalentIDs(d.ID) {
				add(id)
			}
			for _, addr := range d.Addresses {
				if cache.GetDeviceByIP(addr) == nil {
					add(addr)
				}
			}
		}
	}
	if matched == 0 && registered > 0 {
		return f, fmt.Errorf("%q owns no untagged devices in tailnet %q; that login registered tagged devices (%d), which user matches only together with tag", user, binding.ID, registered)
	}
	if matched == 0 {
		var what []string
		if tag != "" {
			what = append(what, "tag:"+tag)
		}
		if user != "" {
			what = append(what, fmt.Sprintf("owner %q", user))
		}
		return f, fmt.Errorf("no device in tailnet %q has %s; tag and user match exactly, and search_devices finds partial matches", binding.ID, strings.Join(what, " and "))
	}
	return f, nil
}

// maxPortGroups bounds the distinct devices or pairs one port-filtered
// read accumulates. Past it the read fails and asks for a shorter window.
var maxPortGroups = 250000

// portScans limits how many tailnet-wide port reads run at once.
var portScans = make(chan struct{}, 2)

var errTooManyPortFlows = errors.New("too many flows match this port; try a shorter window (start/end) or add a tag or user filter")

func filterQueryError(what string, err error) error {
	if errors.Is(err, database.ErrTooManyFlows) {
		return errTooManyPortFlows
	}
	return queryError(what, err)
}

type flowSums struct{ tx, rx, flows int64 }

func (f *flowSums) add(tx, rx, flows int64) {
	f.tx += tx
	f.rx += rx
	f.flows += flows
}

// foldPortFlows streams the traffic on f.port through fold, holding one of
// the port scan slots when wide is set.
func (s *Service) foldPortFlows(ctx context.Context, tailnet string, start, end time.Time, q database.FlowQuery, wide bool, fold func(src, dst string, tx, rx, flows int64) error) error {
	if wide {
		select {
		case portScans <- struct{}{}:
			defer func() { <-portScans }()
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return s.h.Store().ScanPortFlows(ctx, tailnet, start, end, q, fold)
}

type shownNode struct {
	id string
	ok bool
}

// presenter memoizes present for one read.
func (s *Service) presenter(scope *access.DeviceScope, poller *services.Poller) func(string) shownNode {
	memo := map[string]shownNode{}
	return func(id string) shownNode {
		n, hit := memo[id]
		if !hit {
			n.id, _, n.ok = s.present(scope, poller, id)
			memo[id] = n
		}
		return n
	}
}

func (s *Service) filteredTalkers(ctx context.Context, f flowFilter, scope *access.DeviceScope, binding handlers.TailnetBinding, start, end time.Time, types []string, sortKey string) ([]database.RankedTalker, bool, error) {
	tailnet := binding.ID
	if f.empty() {
		return nil, false, nil
	}
	if f.port == 0 {
		if !f.byDevice {
			return s.scanTalkers(ctx, tailnet, start, end, types, sortKey)
		}
		queryCtx, cancel := context.WithTimeout(ctx, handlers.DefaultQueryTimeout)
		defer cancel()
		q := scanQuery(sortKey, types)
		q.NodeIDs = f.ids
		return s.h.Store().ListRankedTalkers(queryCtx, tailnet, start, end, q)
	}
	queryCtx, cancel := context.WithTimeout(ctx, handlers.AggregationQueryTimeout)
	defer cancel()
	show := s.presenter(scope, binding.Poller)
	sums := map[string]*flowSums{}
	add := func(id string, tx, rx, flows int64) error {
		if !f.keeps(id) {
			return nil
		}
		if _, shared := handlers.PseudoEndpointName(id); shared && scope != nil {
			return nil
		}
		n := show(id)
		if !n.ok {
			return nil
		}
		t := sums[n.id]
		if t == nil {
			if len(sums) >= maxPortGroups {
				return database.ErrTooManyFlows
			}
			t = &flowSums{}
			sums[n.id] = t
		}
		t.add(tx, rx, flows)
		return nil
	}
	err := s.foldPortFlows(queryCtx, tailnet, start, end, database.FlowQuery{TrafficTypes: types, Touching: f.ids, Port: f.port}, true,
		func(src, dst string, tx, rx, flows int64) error {
			if err := add(src, tx, rx, flows); err != nil {
				return err
			}
			if dst != src {
				return add(dst, rx, tx, flows)
			}
			return nil
		})
	if err != nil {
		return nil, false, err
	}
	out := make([]database.RankedTalker, 0, len(sums))
	for id, t := range sums {
		out = append(out, database.RankedTalker{NodeID: id, TxBytes: t.tx, RxBytes: t.rx, TotalBytes: t.tx + t.rx, FlowCount: t.flows})
	}
	return out, false, nil
}

func (s *Service) filteredPairs(ctx context.Context, f flowFilter, scope *access.DeviceScope, binding handlers.TailnetBinding, start, end time.Time, types []string, sortKey string) ([]database.RankedPair, bool, error) {
	tailnet := binding.ID
	if f.empty() {
		return nil, false, nil
	}
	if f.port == 0 {
		if !f.byDevice {
			return s.scanPairs(ctx, tailnet, start, end, types, sortKey)
		}
		queryCtx, cancel := context.WithTimeout(ctx, handlers.DefaultQueryTimeout)
		defer cancel()
		q := scanQuery(sortKey, types)
		q.NodeIDs = f.ids
		return s.h.Store().ListRankedPairs(queryCtx, tailnet, start, end, q)
	}
	queryCtx, cancel := context.WithTimeout(ctx, handlers.AggregationQueryTimeout)
	defer cancel()
	show := s.presenter(scope, binding.Poller)
	sums := map[[2]string]*flowSums{}
	err := s.foldPortFlows(queryCtx, tailnet, start, end, database.FlowQuery{TrafficTypes: types, Touching: f.ids, Port: f.port}, true,
		func(src, dst string, tx, rx, flows int64) error {
			a, b := show(src), show(dst)
			if !a.ok || !b.ok {
				return nil
			}
			key := [2]string{a.id, b.id}
			t := sums[key]
			if t == nil {
				if len(sums) >= maxPortGroups {
					return database.ErrTooManyFlows
				}
				t = &flowSums{}
				sums[key] = t
			}
			t.add(tx, rx, flows)
			return nil
		})
	if err != nil {
		return nil, false, err
	}
	out := make([]database.RankedPair, 0, len(sums))
	for k, t := range sums {
		out = append(out, database.RankedPair{SrcNodeID: k[0], DstNodeID: k[1], TxBytes: t.tx, RxBytes: t.rx, TotalBytes: t.tx + t.rx, FlowCount: t.flows})
	}
	return out, false, nil
}

func (s *Service) filteredPeers(ctx context.Context, f flowFilter, tailnet string, ids []string, start, end time.Time, types []string, limit int) ([]database.DevicePeer, error) {
	if !f.active() {
		return s.h.Store().ListDevicePeers(ctx, tailnet, ids, start, end, types, limit)
	}
	if f.empty() {
		return nil, nil
	}
	q := database.FlowQuery{TrafficTypes: types, A: ids, Touching: f.ids, Port: f.port}
	self := map[string]bool{}
	for _, id := range ids {
		self[id] = true
	}
	sums := map[string]*database.DevicePeer{}
	fold := func(src, dst string, tx, rx, flows int64) error {
		peer := dst
		if !self[src] {
			peer, tx, rx = src, rx, tx
		}
		if self[peer] || !f.keeps(peer) {
			return nil
		}
		p := sums[peer]
		if p == nil {
			if f.port > 0 && len(sums) >= maxPortGroups {
				return database.ErrTooManyFlows
			}
			p = &database.DevicePeer{PeerID: peer}
			sums[peer] = p
		}
		p.TxBytes += tx
		p.RxBytes += rx
		p.TotalBytes += tx + rx
		p.FlowCount += flows
		return nil
	}
	if f.port > 0 {
		if err := s.foldPortFlows(ctx, tailnet, start, end, q, false, fold); err != nil {
			return nil, err
		}
	} else {
		rows, _, err := s.h.Store().QueryFlows(ctx, tailnet, start, end, q)
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			_ = fold(r.SrcNodeID, r.DstNodeID, r.TxBytes, r.RxBytes, r.FlowCount)
		}
	}
	out := make([]database.DevicePeer, 0, len(sums))
	for _, p := range sums {
		out = append(out, *p)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].TotalBytes != out[j].TotalBytes {
			return out[i].TotalBytes > out[j].TotalBytes
		}
		return out[i].PeerID < out[j].PeerID
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// tailnetListTimeout bounds how long a cross-tailnet search waits for one
// tailnet's device list.
var tailnetListTimeout = handlers.ShortQueryTimeout

// searchAllTailnets runs search_devices over every tailnet the viewer may
// query. Each tailnet goes through the same binding check as a direct call.
func (s *Service) searchAllTailnets(ctx context.Context, v Viewer, in searchDevicesIn) (searchDevicesOut, error) {
	if s == nil || s.h == nil {
		return searchDevicesOut{}, errors.New("server is not configured")
	}
	if strings.TrimSpace(in.Tailnet) != "" {
		return searchDevicesOut{}, errors.New("pass tailnet or allTailnets, not both")
	}
	filter, scopeName, err := deviceFilter(v, in.Scope)
	if err != nil {
		return searchDevicesOut{}, err
	}
	limit, offset, err := parsePage(in.Limit, in.Offset)
	if err != nil {
		return searchDevicesOut{}, err
	}
	visible := s.h.VisibleTailnets(v.Restricted, v.Ident.Allow)
	if len(visible) == 0 {
		return searchDevicesOut{}, errors.New("no permitted tailnets")
	}
	out := searchDevicesOut{Tailnet: "*", Scope: scopeName, Limit: limit, Offset: offset}
	matched := make([]deviceOut, 0)
	type listing struct {
		id      string
		devices []services.Device
		err     error
	}
	var listings []*listing
	var wg sync.WaitGroup
	for _, item := range visible {
		binding, err := s.bind(v, item.ID)
		if err != nil {
			continue
		}
		l := &listing{id: binding.ID}
		listings = append(listings, l)
		wg.Go(func() {
			listCtx, cancel := context.WithTimeout(ctx, tailnetListTimeout)
			defer cancel()
			l.devices, l.err = s.devices(listCtx, binding)
		})
	}
	wg.Wait()
	if ctx.Err() != nil {
		return searchDevicesOut{}, ctx.Err()
	}
	for _, l := range listings {
		if l.err != nil {
			log.Printf("ERROR mcp search_devices %s: %v", l.id, l.err)
			out.UnavailableTailnets = append(out.UnavailableTailnets, l.id)
			continue
		}
		out.Tailnets = append(out.Tailnets, l.id)
		for _, device := range l.devices {
			if !filter.Matches(device.User, device.Tags) || !deviceMatchesQuery(device, in.Query) {
				continue
			}
			d := toDeviceOut(device)
			d.Tailnet = l.id
			matched = append(matched, d)
		}
	}
	if len(out.Tailnets) == 0 {
		if len(out.UnavailableTailnets) > 0 {
			return searchDevicesOut{}, errors.New("failed to list devices")
		}
		return searchDevicesOut{}, errors.New("no permitted tailnets")
	}
	sort.Slice(matched, func(i, j int) bool {
		a, b := matched[i], matched[j]
		if a.Hostname != b.Hostname {
			return a.Hostname < b.Hostname
		}
		if a.Tailnet != b.Tailnet {
			return a.Tailnet < b.Tailnet
		}
		return a.ID < b.ID
	})
	out.Devices, out.HasMore = page(matched, offset, limit)
	out.Count = len(out.Devices)
	return out, nil
}

// filteredFlows reads flows_between rows when a filter is set. Both ends
// stay required, as without a filter.
func (s *Service) filteredFlows(ctx context.Context, f flowFilter, tailnet string, aIDs, bIDs []string, start, end time.Time, types []string) ([]database.NodePairAggregate, error) {
	if !f.active() {
		return s.h.Store().FlowsBetween(ctx, tailnet, aIDs, bIDs, start, end, types)
	}
	if f.port > 0 && (slices.Contains(aIDs, services.ExitInternetEndpoint) || slices.Contains(bIDs, services.ExitInternetEndpoint)) {
		return nil, errNoExitPorts
	}
	if f.empty() || len(aIDs) == 0 || len(bIDs) == 0 {
		return nil, nil
	}
	var rows []database.NodePairAggregate
	var err error
	if f.port > 0 {
		rows, _, err = s.h.Store().QueryFlows(ctx, tailnet, start, end, database.FlowQuery{TrafficTypes: types, A: aIDs, B: bIDs, Touching: f.ids, Port: f.port, MaxGroups: maxPortGroups})
	} else {
		rows, err = s.h.Store().FlowsBetween(ctx, tailnet, aIDs, bIDs, start, end, types)
	}
	if err != nil {
		return nil, err
	}
	kept := rows[:0]
	for _, r := range rows {
		if f.keeps(r.SrcNodeID) || f.keeps(r.DstNodeID) {
			kept = append(kept, r)
		}
	}
	return kept, nil
}

var errNoExitPorts = errors.New("traffic with the internet endpoint is anonymized exit traffic, which is recorded without ports; drop the port filter")

// portNote warns when a port-filtered read covers anonymized exit traffic,
// which has no ports and so never matches. ids narrows the check to the
// devices read; empty means the whole tailnet.
func (s *Service) portNote(ctx context.Context, f flowFilter, scope *access.DeviceScope, binding handlers.TailnetBinding, ids []string, start, end time.Time, types []string) string {
	if f.port == 0 || f.empty() || (len(types) > 0 && !slices.Contains(types, "exit")) {
		return ""
	}
	if len(ids) == 0 {
		ids = f.ids
	}
	if len(ids) == 0 && scope != nil {
		if ids = scopedIDs(scope, binding.Poller, storedAliases(binding.Poller)); len(ids) == 0 {
			return ""
		}
	}
	queryCtx, cancel := context.WithTimeout(ctx, handlers.ShortQueryTimeout)
	defer cancel()
	found, err := s.h.Store().HasFlows(queryCtx, binding.ID, start, end, database.FlowQuery{
		TrafficTypes: []string{"exit"}, A: []string{services.ExitInternetEndpoint}, B: ids,
	})
	if err != nil {
		log.Printf("WARN mcp port note: %v", err)
	} else if !found {
		return ""
	}
	return "Anonymized exit traffic is recorded without ports, so this port filter leaves it out."
}
