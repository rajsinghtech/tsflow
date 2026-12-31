package handlers

import (
	"context"
	"encoding/base64"
	"fmt"
	"log"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/rajsinghtech/tsflow/backend/internal/services"
)

// Opt-in graph views of /api/flow-logs/aggregated. Without a `graph`
// parameter the endpoint answers as it always has.
//
//	graph=auto    every flow up to graphGroupThreshold nodes, a grouped graph above it
//	graph=nodes   every node of the window, for client-side search
//	graph=types   every node with the traffic types it has
//	graph=detail  every flow touching `node` (and `peer`, when set)
//
// `match` narrows a view to the flows touching the selected nodes and
// `ports` to the connections that used one of those ports.
// `expand` opens groups; `openMatched` opens every group holding a match.

// graphGroupThreshold matches FULL_GRAPH_NODE_THRESHOLD in the frontend.
var graphGroupThreshold = 1200

const (
	// graphTopFlows is how many of the largest flows a grouped graph carries.
	graphTopFlows     = 200
	graphCacheEntries = 3
	// graphCacheFlows bounds the flows held across cached graphs. The newest
	// graph is always kept.
	graphCacheFlows  = 500_000
	graphCacheTTL    = 5 * time.Minute
	graphLookupLimit = 10 * time.Second
	// maxGraphPortRanges bounds the ports filter, which is scanned for
	// every connection.
	maxGraphPortRanges = 64
)

type graphRequest struct {
	mode        string
	snapshot    string
	expand      map[string]bool
	boundary    string
	openMatched bool
	narrowed    bool
	match       []byte
	ports       [][2]int
	digest      string
	node, peer  string
	caching     string
}

// restoreCaching gives an ordinary full response its usual cache header.
func (r *graphRequest) restoreCaching(c *gin.Context) {
	if r.caching == "" {
		c.Writer.Header().Del("Cache-Control")
		return
	}
	c.Header("Cache-Control", r.caching)
}

func parseGraphRequest(c *gin.Context) (*graphRequest, error) {
	mode := c.Query("graph")
	if mode == "" {
		return nil, nil
	}
	// Follow-up views must come from the server's current snapshot, and a
	// cached node list would outlive the graph it describes.
	req := &graphRequest{mode: mode, snapshot: c.Query("snapshot"), caching: c.Writer.Header().Get("Cache-Control")}
	c.Header("Cache-Control", "no-store")
	ports, err := parseGraphPorts(c.Query("ports"))
	if err != nil {
		return nil, err
	}
	req.ports = ports
	switch mode {
	case "auto":
		req.expand = map[string]bool{}
		for _, id := range c.QueryArray("expand") {
			req.expand[id] = true
		}
		req.boundary = c.Query("boundary")
		req.openMatched = c.Query("openMatched") == "1"
		if digest := c.Query("digest"); digest != "" {
			bits, err := base64.RawURLEncoding.DecodeString(c.Query("match"))
			if err != nil {
				return nil, fmt.Errorf("invalid match bitmap")
			}
			req.narrowed, req.match, req.digest = true, bits, digest
		}
	case "nodes", "types":
	case "detail":
		req.node, req.peer = c.Query("node"), c.Query("peer")
		if req.node == "" {
			return nil, fmt.Errorf("graph=detail needs node")
		}
	default:
		return nil, fmt.Errorf("graph contains invalid value %q", mode)
	}
	return req, nil
}

// parseGraphPorts reads "443,8000-8100".
func parseGraphPorts(raw string) ([][2]int, error) {
	if raw == "" {
		return nil, nil
	}
	var out [][2]int
	for _, part := range strings.Split(raw, ",") {
		low, high, isRange := strings.Cut(part, "-")
		if !isRange {
			high = low
		}
		from, err1 := strconv.Atoi(low)
		to, err2 := strconv.Atoi(high)
		if err1 != nil || err2 != nil || from < 1 || to > 65535 || from > to {
			return nil, fmt.Errorf("ports contains invalid value %q", part)
		}
		if len(out) == maxGraphPortRanges {
			return nil, fmt.Errorf("ports lists more than %d ports or ranges", maxGraphPortRanges)
		}
		out = append(out, [2]int{from, to})
	}
	return out, nil
}

type graphSnapshot struct {
	id       string
	key      string
	built    time.Time
	graph    *trafficGraph
	metadata gin.H
}

// graphCache keeps the last few grouped graphs so expanding a group or
// selecting a device reads the same data the overview was built from.
type graphCache struct {
	mu      sync.Mutex
	seq     int
	entries []*graphSnapshot
}

func (gc *graphCache) get(id, key string) *graphSnapshot {
	gc.mu.Lock()
	defer gc.mu.Unlock()
	gc.expire()
	var latest *graphSnapshot
	for _, e := range gc.entries {
		if e.key != key {
			continue
		}
		if e.id == id {
			return e
		}
		latest = e
	}
	// The asked-for graph expired; a newer one of the same window will do.
	return latest
}

func (gc *graphCache) put(key string, g *trafficGraph, metadata gin.H) *graphSnapshot {
	gc.mu.Lock()
	defer gc.mu.Unlock()
	gc.expire()
	gc.seq++
	now := time.Now()
	e := &graphSnapshot{id: strconv.FormatInt(now.UnixNano(), 36) + "-" + strconv.Itoa(gc.seq), key: key, built: now, graph: g, metadata: metadata}
	gc.entries = append(gc.entries, e)
	held, keep := len(g.flows), len(gc.entries)-1
	for keep > 0 && len(gc.entries)-keep < graphCacheEntries && held+len(gc.entries[keep-1].graph.flows) <= graphCacheFlows {
		keep--
		held += len(gc.entries[keep].graph.flows)
	}
	if keep > 0 {
		gc.entries = append([]*graphSnapshot(nil), gc.entries[keep:]...)
	}
	time.AfterFunc(graphCacheTTL+time.Second, func() {
		gc.mu.Lock()
		defer gc.mu.Unlock()
		gc.expire()
	})
	return e
}

func (gc *graphCache) expire() {
	kept := gc.entries[:0]
	for _, e := range gc.entries {
		if time.Since(e.built) < graphCacheTTL {
			kept = append(kept, e)
		}
	}
	clear(gc.entries[len(kept):])
	gc.entries = kept
}

// graphCacheKey uses the requested bounds. parseTimeRange clamps a future
// end to now, which would give every follow-up request a new key.
func graphCacheKey(c *gin.Context, tn tailnetScope) string {
	return strings.Join([]string{tn.id, c.Query("start"), c.Query("end"), c.Query("trafficTypes")}, "|")
}

func (h *Handlers) serveCachedGraph(c *gin.Context, tn tailnetScope, req *graphRequest) bool {
	if req.snapshot == "" {
		return false
	}
	snap := h.graphs.get(req.snapshot, graphCacheKey(c, tn))
	if snap == nil {
		return false
	}
	writeGraph(c, req, snap)
	return true
}

// serveGraph answers a graph request. It returns false when the caller
// should send the ordinary full response.
func (h *Handlers) serveGraph(c *gin.Context, tn tailnetScope, req *graphRequest, flows []mergedFlow, metadata gin.H) bool {
	overview := req.mode == "auto" && !req.narrowed && req.ports == nil && len(req.expand) == 0
	endpoints := map[string]struct{}{}
	needNames := false
	for i := range flows {
		endpoints[flows[i].SrcNodeID] = struct{}{}
		endpoints[flows[i].DstNodeID] = struct{}{}
	}
	if overview && len(endpoints) <= graphGroupThreshold {
		req.restoreCaching(c)
		return false
	}
	for id := range endpoints {
		if graphIsIP(id) {
			needNames = true
			break
		}
	}
	g, err := buildGraphFor(c.Request.Context(), tn, flows, needNames)
	if err != nil {
		return writeContextError(c, err)
	}
	if overview && len(g.nodes) <= graphGroupThreshold {
		req.restoreCaching(c)
		return false
	}
	writeGraph(c, req, h.graphs.put(graphCacheKey(c, tn), g, metadata))
	return true
}

// graphResolverFor reads the same devices, services and records the
// browser gets from /api/devices and /api/services-records.
func buildGraphFor(ctx context.Context, tn tailnetScope, flows []mergedFlow, needNames bool) (*trafficGraph, error) {
	lookup, cancel := context.WithTimeout(ctx, graphLookupLimit)
	defer cancel()
	var devices []services.Device
	if tn.poller != nil {
		devices = tn.poller.GetDeviceCache().Devices()
	}
	var vips map[string]services.VIPServiceInfo
	var records map[string]services.StaticRecordInfo
	if tn.service != nil {
		if len(devices) == 0 {
			if resp, err := tn.service.GetDevicesWithContext(lookup); err != nil {
				log.Printf("WARNING graph devices: %v", err)
			} else if resp != nil {
				devices = resp.Devices
			}
		}
		if needNames {
			var err error
			if vips, records, err = tn.service.ServicesAndRecords(lookup); err != nil {
				log.Printf("WARNING graph services and records: %v", err)
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	g := buildTrafficGraph(flows, newGraphResolver(devices, vips, records))
	g.namesRead, g.vips, g.records = needNames, vips, records
	return g, nil
}

type graphDeviceJSON struct {
	ID string `json:"id"`
	// Endpoints lists the flow endpoints behind ID when they are not just ID.
	Endpoints   []string `json:"endpoints,omitempty"`
	Name        string   `json:"name,omitempty"`
	TxBytes     int64    `json:"txBytes"`
	RxBytes     int64    `json:"rxBytes"`
	Connections int      `json:"connections"`
	Ports       []int    `json:"ports,omitempty"`
	Group       string   `json:"group,omitempty"`
	Types       []string `json:"types,omitempty"`
}

type graphNamesJSON struct {
	Services map[string]services.VIPServiceInfo   `json:"services"`
	Records  map[string]services.StaticRecordInfo `json:"records"`
}

type graphGroupJSON struct {
	ID          string `json:"id"`
	Kind        string `json:"kind"`
	Label       string `json:"label"`
	MemberCount int    `json:"memberCount"`
	TotalBytes  int64  `json:"totalBytes"`
	Connections int    `json:"connections"`
	Expanded    bool   `json:"expanded,omitempty"`
}

type graphEdgeJSON struct {
	Source      string `json:"source"`
	Target      string `json:"target"`
	TrafficType string `json:"trafficType"`
	TxBytes     int64  `json:"txBytes"`
	RxBytes     int64  `json:"rxBytes"`
}

type graphStatsJSON struct {
	TotalNodes       int   `json:"totalNodes"`
	TotalConnections int   `json:"totalConnections"`
	TotalBytes       int64 `json:"totalBytes"`
	TailscaleNodes   int   `json:"tailscaleNodes"`
	ExternalNodes    int   `json:"externalNodes"`
}

type graphJSON struct {
	Mode     string            `json:"mode"`
	Snapshot string            `json:"snapshot"`
	Digest   string            `json:"digest,omitempty"`
	Groups   []graphGroupJSON  `json:"groups,omitempty"`
	Devices  []graphDeviceJSON `json:"devices"`
	Edges    []graphEdgeJSON   `json:"edges,omitempty"`
	// CollapsedEdges is the edge list with every group closed, sent when
	// openMatched opened some.
	CollapsedEdges []graphEdgeJSON `json:"collapsedEdges,omitempty"`
	// FlowDevices describes the endpoints of `flows` that Devices omits.
	FlowDevices []graphDeviceJSON `json:"flowDevices,omitempty"`
	Stats       *graphStatsJSON   `json:"stats,omitempty"`
	Peak        *graphDeviceJSON  `json:"peak,omitempty"`
	// Names lets the browser derive the same node ids.
	Names *graphNamesJSON `json:"names,omitempty"`
}

func (n *graphNode) json() graphDeviceJSON {
	out := graphDeviceJSON{ID: n.id, Name: n.name, TxBytes: n.tx, RxBytes: n.rx, Connections: n.connections}
	if len(n.endpoints) != 1 || n.endpoints[0] != n.id {
		out.Endpoints = n.endpoints
	}
	for p := range n.ports {
		out.Ports = append(out.Ports, p)
	}
	sort.Ints(out.Ports)
	return out
}

// graphView is the part of a graph one response describes.
type graphView struct {
	g       *trafficGraph
	nodes   []*graphNode
	links   []*graphLink
	matched map[*graphNode]bool
}

func (g *trafficGraph) view(matched map[*graphNode]bool, ports [][2]int) *graphView {
	if matched == nil && ports == nil {
		return &graphView{g: g, nodes: g.nodes, links: g.links}
	}
	v := &graphView{g: g, matched: matched}
	seen := map[*graphNode]bool{}
	// Under a port filter a node counts only the connections kept.
	counted := map[*graphNode]*graphNode{}
	recount := func(n *graphNode) *graphNode {
		c := counted[n]
		if c == nil {
			c = &graphNode{id: n.id, index: n.index, endpoints: n.endpoints, name: n.name, ip: n.ip, tags: n.tags,
				user: n.user, isTailscale: n.isTailscale, ports: n.ports}
			counted[n] = c
		}
		return c
	}
	for _, l := range g.links {
		if matched != nil && !matched[l.src] && !matched[l.dst] {
			continue
		}
		if ports != nil {
			if !l.usesPort(ports) {
				continue
			}
			kept := *l
			kept.src, kept.dst = recount(l.src), recount(l.dst)
			addLinkTotals(kept.src, kept.dst, kept.tx, kept.rx)
			kept.src.connections++
			if kept.src != kept.dst {
				kept.dst.connections++
			}
			l = &kept
		}
		v.links = append(v.links, l)
		seen[l.src], seen[l.dst] = true, true
	}
	for _, n := range g.nodes {
		if ports != nil {
			n = counted[n]
		}
		if n != nil && seen[n] {
			v.nodes = append(v.nodes, n)
		}
	}
	if ports != nil && matched != nil {
		v.matched = map[*graphNode]bool{}
		for n, c := range counted {
			if matched[n] {
				v.matched[c] = true
			}
		}
	} else if ports != nil {
		v.matched = seen
	}
	return v
}

// topFlows returns up to limit of the largest flows in the view, in the
// endpoint's usual order, and how many flows the view holds.
func (v *graphView) topFlows(limit int) ([]mergedFlow, int, []*graphNode) {
	var idx []int
	owner := map[int]*graphLink{}
	for _, l := range v.links {
		for _, i := range l.flows {
			idx = append(idx, i)
			owner[i] = l
		}
	}
	sort.Ints(idx)
	total := len(idx)
	if limit > 0 && total > limit {
		idx = idx[:limit]
	}
	flows := make([]mergedFlow, 0, len(idx))
	var nodes []*graphNode
	seen := map[*graphNode]bool{}
	for _, i := range idx {
		flows = append(flows, v.g.flows[i])
		for _, n := range []*graphNode{owner[i].src, owner[i].dst} {
			if !seen[n] {
				seen[n] = true
				nodes = append(nodes, n)
			}
		}
	}
	return flows, total, nodes
}

func (v *graphView) stats() (*graphStatsJSON, *graphDeviceJSON) {
	s := &graphStatsJSON{TotalNodes: len(v.nodes), TotalConnections: len(v.links)}
	for _, l := range v.links {
		s.TotalBytes += l.tx + l.rx
	}
	var peak *graphNode
	for _, n := range v.nodes {
		if n.isTailscale {
			s.TailscaleNodes++
		}
		if peak == nil || n.total() > peak.total() {
			peak = n
		}
	}
	s.ExternalNodes = s.TotalNodes - s.TailscaleNodes
	if peak == nil {
		return s, nil
	}
	p := peak.json()
	return s, &p
}

func (v *graphView) grouped(req *graphRequest, out *graphJSON) map[*graphNode]bool {
	groups, groupOf := groupGraphNodes(v.nodes)
	open := map[*graphGroup]bool{}
	for _, grp := range groups {
		j := graphGroupJSON{ID: grp.id, Kind: grp.kind, Label: grp.label, MemberCount: len(grp.members), Expanded: req.expand[grp.id]}
		for _, n := range grp.members {
			j.TotalBytes += n.total()
			j.Connections += n.connections
			if req.openMatched && v.matched[n] {
				j.Expanded = true
			}
		}
		open[grp] = j.Expanded
		out.Groups = append(out.Groups, j)
	}
	shown := map[*graphNode]bool{}
	for _, n := range v.nodes {
		grp := groupOf[n]
		if grp != nil && !open[grp] {
			continue
		}
		d := n.json()
		if grp != nil {
			d.Group = grp.id
		}
		out.Devices = append(out.Devices, d)
		shown[n] = true
	}
	rep := func(n *graphNode) string {
		if grp := groupOf[n]; grp != nil && !open[grp] {
			return grp.id
		}
		return n.id
	}
	inBoundary := func(n *graphNode) bool {
		grp := groupOf[n]
		return grp != nil && open[grp] && grp.id == req.boundary
	}
	type edgeKey struct{ a, b, t string }
	edges := map[edgeKey]*graphEdgeJSON{}
	var order []*graphEdgeJSON
	for _, l := range v.links {
		a, b := rep(l.src), rep(l.dst)
		if a == b {
			continue
		}
		// Edges leaving the group being opened are drawn from its boundary.
		if inA, inB := inBoundary(l.src), inBoundary(l.dst); inA != inB {
			if inA {
				a = req.boundary
			} else {
				b = req.boundary
			}
		}
		tx, rx := l.tx, l.rx
		if b < a {
			a, b, tx, rx = b, a, rx, tx
		}
		key := edgeKey{a, b, l.trafficType}
		e := edges[key]
		if e == nil {
			e = &graphEdgeJSON{Source: a, Target: b, TrafficType: l.trafficType}
			edges[key] = e
			order = append(order, e)
		}
		e.TxBytes += tx
		e.RxBytes += rx
	}
	for _, e := range order {
		out.Edges = append(out.Edges, *e)
	}
	return shown
}

func writeGraph(c *gin.Context, req *graphRequest, snap *graphSnapshot) {
	g := snap.graph
	out := graphJSON{Snapshot: snap.id, Devices: []graphDeviceJSON{}}
	flows := []mergedFlow{}
	total := 0

	switch req.mode {
	case "nodes":
		out.Mode, out.Digest = "nodes", g.digest
		for _, n := range g.nodes {
			out.Devices = append(out.Devices, n.json())
		}
	case "types":
		out.Mode = "types"
		for _, n := range g.nodes {
			var types []string
			for _, i := range n.links {
				l := g.links[i]
				if (req.ports == nil || l.usesPort(req.ports)) && !slices.Contains(types, l.trafficType) {
					types = append(types, l.trafficType)
				}
			}
			if len(types) == 0 {
				continue
			}
			sort.Strings(types)
			d := n.json()
			d.Types, d.Ports = types, nil
			out.Devices = append(out.Devices, d)
		}
	case "detail":
		v := &graphView{g: g}
		if n := g.byID[req.node]; n != nil {
			for _, i := range n.links {
				l := g.links[i]
				if req.ports != nil && !l.usesPort(req.ports) {
					continue
				}
				if req.peer != "" && !((l.src.id == req.node && l.dst.id == req.peer) || (l.dst.id == req.node && l.src.id == req.peer)) {
					continue
				}
				v.links = append(v.links, l)
			}
		}
		var nodes []*graphNode
		flows, total, nodes = v.topFlows(0)
		out.Mode = "detail"
		for _, n := range nodes {
			out.Devices = append(out.Devices, n.json())
		}
	default:
		var matched map[*graphNode]bool
		if req.narrowed {
			if req.digest != g.digest || len(req.match) > (len(g.nodes)+7)/8 {
				c.JSON(http.StatusConflict, gin.H{"error": "graph nodes changed; fetch graph=nodes again"})
				return
			}
			matched = map[*graphNode]bool{}
			for i, n := range g.nodes {
				if i/8 < len(req.match) && req.match[i/8]&(1<<(i%8)) != 0 {
					matched[n] = true
				}
			}
		}
		v := g.view(matched, req.ports)
		out.Stats, out.Peak = v.stats()
		if (req.narrowed || req.ports != nil) && len(v.nodes) <= graphGroupThreshold {
			out.Mode = "full"
			flows, total, _ = v.topFlows(0)
			for _, n := range v.nodes {
				out.Devices = append(out.Devices, n.json())
			}
			break
		}
		out.Mode = "grouped"
		if g.namesRead && !req.narrowed && req.ports == nil && len(req.expand) == 0 {
			out.Names = &graphNamesJSON{Services: g.vips, Records: g.records}
			if out.Names.Services == nil {
				out.Names.Services = map[string]services.VIPServiceInfo{}
			}
			if out.Names.Records == nil {
				out.Names.Records = map[string]services.StaticRecordInfo{}
			}
		}
		shown := v.grouped(req, &out)
		if req.openMatched {
			for _, grp := range out.Groups {
				if grp.Expanded {
					var closed graphJSON
					v.grouped(&graphRequest{}, &closed)
					out.CollapsedEdges = closed.Edges
					break
				}
			}
		}
		if len(req.expand) > 0 {
			break
		}
		var nodes []*graphNode
		flows, total, nodes = v.topFlows(graphTopFlows)
		for _, n := range nodes {
			if !shown[n] {
				out.FlowDevices = append(out.FlowDevices, n.json())
			}
		}
	}

	metadata := gin.H{}
	for k, val := range snap.metadata {
		metadata[k] = val
	}
	metadata["count"] = len(flows)
	metadata["totalCount"] = total
	metadata["truncated"] = len(flows) < total
	c.JSON(http.StatusOK, gin.H{"flows": flows, "graph": out, "metadata": metadata})
}
