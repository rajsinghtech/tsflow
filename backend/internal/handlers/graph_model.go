package handlers

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/rajsinghtech/tsflow/backend/internal/database"
	"github.com/rajsinghtech/tsflow/backend/internal/services"
)

// The graph model mirrors what the browser builds from the same flows:
// frontend/src/lib/utils/aggregate-logs.ts and network-processor.ts for
// nodes, links and totals, and frontend/src/lib/graph/aggregate.ts for
// groups. Keep the two in step so a grouped graph agrees with a full one.

const minGraphGroupSize = 2

var (
	graphIPv4Pattern  = regexp.MustCompile(`^\d{1,3}\.\d{1,3}\.\d{1,3}\.\d{1,3}(:\d+)?$`)
	graphULAPattern   = regexp.MustCompile(`^(f[cd][0-9a-f]{2}|fe[89ab][0-9a-f]):`)
	graphOpaqueNodeID = regexp.MustCompile(`^[A-Za-z0-9]{8,}CNTRL$`)
)

type graphNode struct {
	id          string
	index       int
	endpoints   []string
	name        string // display name for an endpoint that is not a listed device
	ip          string
	tags        []string
	user        string
	isTailscale bool
	tx, rx      int64
	connections int
	ports       map[int]struct{}
	links       []int
}

func (n *graphNode) total() int64 { return n.tx + n.rx }

type graphLink struct {
	src, dst    *graphNode // src.id <= dst.id
	trafficType string
	tx, rx      int64
	flows       []int
	ports       []int
}

func (l *graphLink) addPorts(ports []database.PortStat) {
	for _, p := range ports {
		if p.Port > 0 && !slices.Contains(l.ports, p.Port) {
			l.ports = append(l.ports, p.Port)
		}
	}
}

func (l *graphLink) usesPort(ranges [][2]int) bool {
	for _, p := range l.ports {
		for _, r := range ranges {
			if p >= r[0] && p <= r[1] {
				return true
			}
		}
	}
	return false
}

type trafficGraph struct {
	flows   []mergedFlow
	nodes   []*graphNode // sorted by id
	byID    map[string]*graphNode
	links   []*graphLink
	digest  string
	resolve *graphResolver
	// The services and records the node ids were derived from. namesRead
	// is false when no endpoint needed them.
	namesRead bool
	vips      map[string]services.VIPServiceInfo
	records   map[string]services.StaticRecordInfo
}

type graphEndpoint struct {
	nodeID      string
	address     string
	device      *services.Device
	service     *services.VIPServiceInfo
	isTailscale bool
	tags        []string
}

type graphResolver struct {
	devices  map[string]*services.Device
	byIP     map[string]*services.Device
	services map[string]graphNamedAddrs
	records  map[string]string
	cache    map[string]*graphEndpoint
}

type graphNamedAddrs struct {
	id   string
	info services.VIPServiceInfo
}

func graphIsIP(value string) bool {
	if value == "" {
		return false
	}
	return graphIPv4Pattern.MatchString(value) || strings.HasPrefix(value, "[") ||
		strings.Count(value, ":") > 1 || strings.HasPrefix(value, "100.")
}

func graphDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func graphIPv4(s string) ([4]int, bool) {
	var out [4]int
	parts := strings.Split(s, ".")
	if len(parts) != 4 {
		return out, false
	}
	for i, part := range parts {
		if !graphDigits(part) {
			return out, false
		}
		n, err := strconv.Atoi(part)
		if err != nil || n > 255 {
			return out, false
		}
		out[i] = n
	}
	return out, true
}

func graphValidPort(s string) bool {
	if !graphDigits(s) {
		return false
	}
	n, err := strconv.Atoi(s)
	return err == nil && n >= 1 && n <= 65535
}

func graphExtractIP(address string) string {
	if strings.HasPrefix(address, "[") {
		if i := strings.Index(address, "]:"); i > 0 && graphValidPort(address[i+2:]) {
			return address[1:i]
		}
	}
	if !strings.Contains(address, "::") && strings.Count(address, ".") == 3 {
		if i := strings.LastIndex(address, ":"); i > 0 {
			if _, ok := graphIPv4(address[:i]); ok && graphValidPort(address[i+1:]) {
				return address[:i]
			}
		}
	}
	return address
}

func graphAddressKey(addr string) string {
	if !strings.Contains(addr, ":") {
		return addr
	}
	ip := strings.ToLower(strings.TrimSuffix(strings.TrimPrefix(addr, "["), "]"))
	pad := func(groups []string) []string {
		out := make([]string, len(groups))
		for i, g := range groups {
			if len(g) < 4 {
				g = strings.Repeat("0", 4-len(g)) + g
			}
			out[i] = g
		}
		return out
	}
	split := func(s string) []string {
		if s == "" {
			return nil
		}
		return strings.Split(s, ":")
	}
	left, right, compressed := strings.Cut(ip, "::")
	if !compressed {
		return strings.Join(pad(strings.Split(ip, ":")), ":")
	}
	l, r := pad(split(left)), pad(split(right))
	for len(l)+len(r) < 8 {
		l = append(l, "0000")
	}
	return strings.Join(append(l, r...), ":")
}

func graphIPCategory(ip string) string {
	if ip == derpRelayIP {
		return "derp"
	}
	v4, isV4 := graphIPv4(ip)
	if isV4 && v4[0] == 100 && v4[1] >= 64 && v4[1] <= 127 {
		return "tailscale"
	}
	lower := strings.ToLower(ip)
	if strings.HasPrefix(lower, "fd7a:115c:a1e0:") {
		return "tailscale"
	}
	if isV4 && (v4[0] == 10 || (v4[0] == 172 && v4[1] >= 16 && v4[1] <= 31) || (v4[0] == 192 && v4[1] == 168)) {
		return "private"
	}
	if strings.Contains(lower, ":") && graphULAPattern.MatchString(lower) {
		return "private"
	}
	return "public"
}

func sortedGraphKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func newGraphResolver(devices []services.Device, vips map[string]services.VIPServiceInfo, records map[string]services.StaticRecordInfo) *graphResolver {
	r := &graphResolver{
		devices:  make(map[string]*services.Device, len(devices)),
		byIP:     make(map[string]*services.Device, len(devices)*2),
		services: map[string]graphNamedAddrs{},
		records:  map[string]string{},
		cache:    map[string]*graphEndpoint{},
	}
	for i := range devices {
		d := &devices[i]
		if _, ok := r.devices[d.ID]; !ok {
			r.devices[d.ID] = d
		}
		for _, addr := range d.Addresses {
			if key := graphAddressKey(addr); r.byIP[key] == nil {
				r.byIP[key] = d
			}
		}
	}
	// encoding/json writes map keys sorted, which is the order the browser
	// searches them in.
	for _, name := range sortedGraphKeys(vips) {
		id := name
		if !strings.HasPrefix(id, "svc:") {
			id = "svc:" + id
		}
		for _, addr := range vips[name].Addrs {
			if key := graphAddressKey(addr); r.services[key].id == "" {
				r.services[key] = graphNamedAddrs{id: id, info: vips[name]}
			}
		}
	}
	for _, name := range sortedGraphKeys(records) {
		for _, addr := range records[name].Addrs {
			if key := graphAddressKey(addr); r.records[key] == "" {
				r.records[key] = "record:" + name
			}
		}
	}
	return r
}

func (r *graphResolver) endpoint(id string) *graphEndpoint {
	if e, ok := r.cache[id]; ok {
		return e
	}
	e := &graphEndpoint{nodeID: id}
	key := graphAddressKey(graphExtractIP(id))
	if svc, ok := r.services[key]; ok {
		e.service = &svc.info
	}
	if graphIsIP(id) {
		e.address = graphExtractIP(id)
		e.nodeID = e.address
		if d := r.byIP[key]; d != nil {
			e.device, e.nodeID = d, d.ID
		} else if svc, ok := r.services[key]; ok {
			e.nodeID = svc.id
		} else if rec := r.records[key]; rec != "" {
			e.nodeID = rec
		}
	} else if d := r.devices[id]; d != nil {
		e.device = d
		if len(d.Addresses) > 0 && graphIsIP(d.Addresses[0]) {
			e.address = d.Addresses[0]
		}
	}
	// The browser lists every endpoint it cannot find as a device of its
	// own, so an endpoint that is not an address counts as a Tailscale node.
	known := e.device != nil || !graphIsIP(id)
	if e.address != "" {
		e.tags = append(e.tags, graphIPCategory(e.address))
	} else if graphOpaqueNodeID.MatchString(id) {
		e.tags = append(e.tags, "unresolved")
	}
	e.isTailscale = known || (e.address != "" && e.tags[0] == "tailscale")
	if e.device != nil {
		e.tags = append(e.tags, e.device.Tags...)
	}
	if e.service != nil {
		e.tags = append(e.tags, e.service.Tags...)
	}
	r.cache[id] = e
	return e
}

func graphTrafficType(t string) string {
	switch t {
	case "virtual", "exit", "subnet", "physical":
		return t
	}
	return "virtual"
}

func addLinkTotals(a, b *graphNode, ab, ba int64) {
	if a == b {
		a.tx += ab + ba
		return
	}
	a.tx += ab
	a.rx += ba
	b.tx += ba
	b.rx += ab
}

func (g *trafficGraph) node(endpoint, name string) *graphNode {
	e := g.resolve.endpoint(endpoint)
	n := g.byID[e.nodeID]
	if n == nil {
		n = &graphNode{id: e.nodeID, endpoints: []string{endpoint}, ip: e.address, tags: append([]string(nil), e.tags...),
			isTailscale: e.isTailscale, ports: map[int]struct{}{}}
		if e.device != nil {
			n.user = e.device.User
		} else if !graphIsIP(endpoint) {
			n.name = name
		}
		g.byID[e.nodeID] = n
		g.nodes = append(g.nodes, n)
		return n
	}
	for _, seen := range n.endpoints {
		if seen == endpoint {
			return n
		}
	}
	n.endpoints = append(n.endpoints, endpoint)
	if e.address != "" {
		n.tags = append(n.tags, e.tags...)
		if n.user == "" && e.device != nil {
			n.user = e.device.User
		}
	}
	return n
}

func (n *graphNode) addPorts(ports []database.PortStat) {
	for _, p := range ports {
		if p.Port > 0 {
			n.ports[p.Port] = struct{}{}
		}
	}
}

func buildTrafficGraph(flows []mergedFlow, resolver *graphResolver) *trafficGraph {
	g := &trafficGraph{flows: flows, byID: map[string]*graphNode{}, resolve: resolver}
	type linkKey struct {
		a, b *graphNode
		t    string
	}
	links := make(map[linkKey]int, len(flows))
	for i := range flows {
		f := &flows[i]
		f.protocolBytes = nil
		if f.SrcNodeID == "" || f.DstNodeID == "" || (f.TotalTxBytes <= 0 && f.TotalRxBytes <= 0) {
			continue
		}
		tx, rx := max(f.TotalTxBytes, 0), max(f.TotalRxBytes, 0)
		var src, dst *graphNode
		if tx > 0 || f.SrcNodeID == f.DstNodeID {
			src = g.node(f.SrcNodeID, f.SrcDisplayName)
			dst = g.node(f.DstNodeID, f.DstDisplayName)
		} else {
			dst = g.node(f.DstNodeID, f.DstDisplayName)
			src = g.node(f.SrcNodeID, f.SrcDisplayName)
		}
		fwdPorts, revPorts := f.Ports, []database.PortStat(nil)
		if f.Directional {
			fwdPorts, revPorts = f.TxPorts, f.RxPorts
		}
		self := f.SrcNodeID == f.DstNodeID
		if self {
			tx, rx = tx+rx, 0
			dst.addPorts(revPorts)
		}
		if tx > 0 {
			dst.addPorts(fwdPorts)
		}
		if rx > 0 {
			src.addPorts(revPorts)
		}
		a, b, ab, ba := src, dst, tx, rx
		if b.id < a.id {
			a, b, ab, ba = dst, src, rx, tx
		}
		key := linkKey{a, b, graphTrafficType(f.TrafficType)}
		idx, ok := links[key]
		if !ok {
			idx = len(g.links)
			links[key] = idx
			g.links = append(g.links, &graphLink{src: a, dst: b, trafficType: key.t})
			a.links = append(a.links, idx)
			a.connections++
			if a != b {
				b.links = append(b.links, idx)
				b.connections++
			}
		}
		l := g.links[idx]
		l.tx += ab
		l.rx += ba
		l.flows = append(l.flows, i)
		if tx > 0 {
			l.addPorts(fwdPorts)
		}
		if rx > 0 || self {
			l.addPorts(revPorts)
		}
		addLinkTotals(a, b, ab, ba)
	}
	sort.Slice(g.nodes, func(i, j int) bool { return g.nodes[i].id < g.nodes[j].id })
	sum := sha256.New()
	for i, n := range g.nodes {
		n.index = i
		sum.Write([]byte(n.id))
		sum.Write([]byte{0})
	}
	g.digest = hex.EncodeToString(sum.Sum(nil)[:8])
	g.resolve = nil
	return g
}

type graphGroup struct {
	id, kind, label string
	members         []*graphNode
}

func graphTagKey(n *graphNode) string {
	best := ""
	for _, tag := range n.tags {
		name, ok := strings.CutPrefix(tag, "tag:")
		if ok && name != "" && (best == "" || name < best) {
			best = name
		}
	}
	return best
}

func graphSubnetLabel(ip string) string {
	if ip == "" {
		return "unknown"
	}
	if strings.Contains(ip, ":") {
		head := []string{}
		for _, part := range strings.Split(ip, ":") {
			if len(head) == 4 || part == "" {
				break
			}
			head = append(head, strings.ToLower(part))
		}
		for len(head) < 4 {
			head = append(head, "0")
		}
		return strings.Join(head, ":") + "::/64"
	}
	parts := strings.Split(ip, ".")
	if len(parts) == 4 && graphDigits(parts[0]) && graphDigits(parts[1]) && graphDigits(parts[2]) && graphDigits(parts[3]) {
		return parts[0] + "." + parts[1] + "." + parts[2] + ".0/24"
	}
	return "unknown"
}

// groupGraphNodes collapses by tag, then user, then subnet. A bucket of one
// falls through to the next kind and finally stays a device.
func groupGraphNodes(nodes []*graphNode) (groups []*graphGroup, groupOf map[*graphNode]*graphGroup) {
	groupOf = make(map[*graphNode]*graphGroup, len(nodes))
	passes := []struct {
		kind, prefix string
		key          func(*graphNode) string
	}{
		{"tag", "tag:", graphTagKey},
		{"user", "", func(n *graphNode) string { return strings.TrimSpace(n.user) }},
		{"subnet", "", func(n *graphNode) string { return graphSubnetLabel(n.ip) }},
	}
	rest := nodes
	for _, pass := range passes {
		buckets := map[string][]*graphNode{}
		var next []*graphNode
		for _, n := range rest {
			if key := pass.key(n); key != "" {
				buckets[key] = append(buckets[key], n)
			} else {
				next = append(next, n)
			}
		}
		for _, key := range sortedGraphKeys(buckets) {
			members := buckets[key]
			if len(members) < minGraphGroupSize {
				next = append(next, members...)
				continue
			}
			group := &graphGroup{id: "group:" + pass.kind + ":" + key, kind: pass.kind, label: pass.prefix + key, members: members}
			groups = append(groups, group)
			for _, n := range members {
				groupOf[n] = group
			}
		}
		rest = next
	}
	return groups, groupOf
}
