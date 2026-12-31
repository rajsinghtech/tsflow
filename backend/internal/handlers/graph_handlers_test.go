package handlers

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/rajsinghtech/tsflow/backend/internal/database"
	"github.com/rajsinghtech/tsflow/backend/internal/services"
)

// The frontend checks the same fixture in src/lib/graph/server-graph.test.ts.
func TestGraphModelMatchesFrontend(t *testing.T) {
	type node struct {
		ID          string `json:"id"`
		TxBytes     int64  `json:"txBytes"`
		RxBytes     int64  `json:"rxBytes"`
		Connections int    `json:"connections"`
		Ports       []int  `json:"ports"`
	}
	type group struct {
		ID          string `json:"id"`
		Label       string `json:"label"`
		MemberCount int    `json:"memberCount"`
		TotalBytes  int64  `json:"totalBytes"`
		Connections int    `json:"connections"`
	}
	type edge struct {
		ID         string `json:"id"`
		TotalBytes int64  `json:"totalBytes"`
	}
	var fx struct {
		Devices   []services.Device                    `json:"devices"`
		Services  map[string]services.VIPServiceInfo   `json:"services"`
		Records   map[string]services.StaticRecordInfo `json:"records"`
		Flows     []mergedFlow                         `json:"flows"`
		Endpoints map[string][]string                  `json:"endpoints"`
		Expected  struct {
			Nodes          []node  `json:"nodes"`
			Groups         []group `json:"groups"`
			Edges          []edge  `json:"edges"`
			TailscaleNodes int     `json:"tailscaleNodes"`
		} `json:"expected"`
	}
	raw, err := os.ReadFile("testdata/graph-parity.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &fx); err != nil {
		t.Fatal(err)
	}
	g := buildTrafficGraph(fx.Flows, newGraphResolver(fx.Devices, fx.Services, fx.Records))
	v := g.view(nil, nil)
	var out graphJSON
	v.grouped(&graphRequest{}, &out)

	var nodes []node
	endpoints := map[string][]string{}
	for _, n := range g.nodes {
		j := n.json()
		nodes = append(nodes, node{j.ID, j.TxBytes, j.RxBytes, j.Connections, append([]int{}, j.Ports...)})
		if j.Endpoints != nil {
			endpoints[j.ID] = j.Endpoints
		}
	}
	var groups []group
	for _, j := range out.Groups {
		groups = append(groups, group{j.ID, j.Label, j.MemberCount, j.TotalBytes, j.Connections})
	}
	sort.Slice(groups, func(i, k int) bool { return groups[i].ID < groups[k].ID })
	var edges []edge
	for _, j := range out.Edges {
		edges = append(edges, edge{j.Source + "<->" + j.Target + "|" + j.TrafficType, j.TxBytes + j.RxBytes})
	}
	sort.Slice(edges, func(i, k int) bool { return edges[i].ID < edges[k].ID })
	stats, _ := v.stats()

	for name, pair := range map[string][2]any{
		"nodes": {nodes, fx.Expected.Nodes}, "groups": {groups, fx.Expected.Groups}, "edges": {edges, fx.Expected.Edges},
		"endpoints": {endpoints, fx.Endpoints}, "tailscale": {stats.TailscaleNodes, fx.Expected.TailscaleNodes},
	} {
		if !reflect.DeepEqual(pair[0], pair[1]) {
			t.Errorf("%s differ\n got %+v\nwant %+v", name, pair[0], pair[1])
		}
	}
}

type graphBody struct {
	Flows    []mergedFlow `json:"flows"`
	Graph    *graphJSON   `json:"graph"`
	Metadata struct {
		Count      int  `json:"count"`
		TotalCount int  `json:"totalCount"`
		Truncated  bool `json:"truncated"`
	} `json:"metadata"`
}

// seedGraph stores 3 web nodes that each call 2 db nodes, web-0 -> web-1,
// and one untagged client that calls web-0.
func seedGraph(t *testing.T, threshold int) func(extra string) (int, graphBody, string) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	previous := graphGroupThreshold
	graphGroupThreshold = threshold
	t.Cleanup(func() { graphGroupThreshold = previous })

	store := setupHandlerTestDB(t)
	base := time.Now().UTC().Truncate(time.Minute).Add(-10 * time.Minute)
	var devices []services.Device
	add := func(id string, tags ...string) {
		devices = append(devices, services.Device{ID: id, Name: id + ".example.ts.net", Hostname: id,
			Addresses: []string{fmt.Sprintf("100.64.%d.1", len(devices))}, Tags: tags})
	}
	for i := range 3 {
		add(fmt.Sprintf("web%d", i), "tag:web")
	}
	add("db0", "tag:db")
	add("db1", "tag:db")
	add("client")
	var rows []database.NodePairAggregate
	link := func(src, dst string, tx, rx int64) {
		port := 5432
		if src == "client" {
			port = 443
		}
		rows = append(rows, database.NodePairAggregate{Bucket: base.Unix(), SrcNodeID: src, DstNodeID: dst, TrafficType: "virtual",
			TxBytes: tx, RxBytes: rx, FlowCount: 1, Protocols: "[6]", ProtocolBytes: fmt.Sprintf(`{"6":%d}`, tx+rx),
			Ports: fmt.Sprintf(`[{"port":%d,"proto":6,"bytes":%d}]`, port, tx+rx)})
	}
	for i := range 3 {
		link(fmt.Sprintf("web%d", i), "db0", 100, 10)
		link(fmt.Sprintf("web%d", i), "db1", 100, 10)
	}
	link("web0", "web1", 50, 0)
	link("client", "web0", 1000, 0)
	if err := store.UpsertNodePairAggregates(context.Background(), database.DefaultTailnetID, rows); err != nil {
		t.Fatal(err)
	}
	poller := services.NewPoller(nil, store, services.DefaultPollerConfig())
	poller.GetDeviceCache().Update(devices)
	h := &Handlers{store: store, poller: poller}
	window := "start=" + base.Format(time.RFC3339) + "&end=" + base.Add(5*time.Minute).Format(time.RFC3339)
	return func(extra string) (int, graphBody, string) {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		query := window + extra
		if strings.HasPrefix(extra, "?") {
			query = extra[1:]
		}
		c.Request = httptest.NewRequest(http.MethodGet, "/api/flow-logs/aggregated?"+query, nil)
		c.Header("Cache-Control", "private, max-age=300")
		h.GetAggregatedFlowLogs(c)
		lastGraphCaching = w.Header().Get("Cache-Control")
		var body graphBody
		_ = json.Unmarshal(w.Body.Bytes(), &body)
		return w.Code, body, w.Body.String()
	}
}

var lastGraphCaching string

func graphEdgeTotals(g *graphJSON) map[string]int64 {
	out := map[string]int64{}
	for _, e := range g.Edges {
		out[e.Source+"<>"+e.Target] = e.TxBytes + e.RxBytes
	}
	return out
}

func TestGraphAutoKeepsSmallGraphsUnchanged(t *testing.T) {
	get := seedGraph(t, 6)
	_, _, plain := get("")
	code, _, auto := get("&graph=auto")
	if code != http.StatusOK || plain != auto {
		t.Fatalf("small graph changed:\n%s\n%s", plain, auto)
	}
	if lastGraphCaching != "private, max-age=300" {
		t.Fatalf("small graph caching = %q", lastGraphCaching)
	}
	if strings.Contains(plain, `"graph"`) || strings.Contains(plain, "totalCount") {
		t.Fatalf("default response gained fields: %s", plain)
	}
}

func TestGraphAutoGroupsLargeGraphs(t *testing.T) {
	get := seedGraph(t, 5)
	if _, plain, _ := get(""); plain.Graph != nil || len(plain.Flows) != 8 {
		t.Fatalf("default response must stay complete: %+v", plain)
	}
	_, body, raw := get("&graph=auto")
	g := body.Graph
	if g == nil || g.Mode != "grouped" {
		t.Fatalf("want grouped graph: %s", raw)
	}
	want := graphStatsJSON{TotalNodes: 6, TotalConnections: 8, TotalBytes: 1710, TailscaleNodes: 6}
	if *g.Stats != want || g.Peak.ID != "web0" {
		t.Fatalf("stats = %+v peak = %+v", *g.Stats, g.Peak)
	}
	wantEdges := map[string]int64{"group:tag:db<>group:tag:web": 660, "client<>group:tag:web": 1000}
	if got := graphEdgeTotals(g); !reflect.DeepEqual(got, wantEdges) {
		t.Fatalf("edges = %v", got)
	}
	for _, e := range g.Edges {
		if e.Source == "group:tag:db" && (e.TxBytes != 60 || e.RxBytes != 600) {
			t.Fatalf("edge direction lost: %+v", e)
		}
	}
	if len(g.Devices) != 1 || g.Devices[0].ID != "client" || len(g.FlowDevices) != 5 {
		t.Fatalf("devices = %+v flowDevices = %+v", g.Devices, g.FlowDevices)
	}

	_, open, _ := get("&graph=auto&snapshot=" + g.Snapshot + "&expand=group:tag:web&boundary=group:tag:web")
	if open.Graph.Snapshot != g.Snapshot || len(open.Flows) != 0 || len(open.Graph.Devices) != 4 {
		t.Fatalf("expand = %+v", open)
	}
	wantEdges["web0<>web1"] = 50
	if got := graphEdgeTotals(open.Graph); !reflect.DeepEqual(got, wantEdges) {
		t.Fatalf("expanded edges = %v", got)
	}
}

func TestGraphDetailAndNarrowing(t *testing.T) {
	get := seedGraph(t, 4)
	_, body, _ := get("&graph=auto")
	snap := "&snapshot=" + body.Graph.Snapshot

	_, detail, _ := get("&graph=detail&node=web0" + snap)
	if len(detail.Flows) != 4 || len(detail.Graph.Devices) != 5 {
		t.Fatalf("detail = %d flows, %d devices", len(detail.Flows), len(detail.Graph.Devices))
	}
	if _, pair, _ := get("&graph=detail&node=web0&peer=db1" + snap); len(pair.Flows) != 1 {
		t.Fatalf("pair detail = %d flows", len(pair.Flows))
	}
	if code, none, _ := get("&graph=detail&node=missing" + snap); code != 200 || len(none.Flows) != 0 {
		t.Fatalf("unknown node = %d", code)
	}

	_, dir, _ := get("&graph=nodes" + snap)
	match := func(ids ...string) string {
		bits := make([]byte, 1)
		for i, d := range dir.Graph.Devices {
			for _, id := range ids {
				if d.ID == id {
					bits[i/8] |= 1 << (i % 8)
				}
			}
		}
		return "&graph=auto&digest=" + dir.Graph.Digest + "&match=" + base64.RawURLEncoding.EncodeToString(bits) + snap
	}
	_, narrow, _ := get(match("client"))
	if narrow.Graph.Mode != "full" || len(narrow.Flows) != 1 {
		t.Fatalf("narrow = %+v", narrow)
	}
	for _, d := range narrow.Graph.Devices {
		if d.ID == "web0" && d.Connections != 4 {
			t.Fatalf("neighbor lost its other connections: %+v", d)
		}
	}
	_, broad, _ := get(match("db0", "db1", "client") + "&openMatched=1")
	if broad.Graph.Mode != "grouped" || len(broad.Graph.CollapsedEdges) != 2 {
		t.Fatalf("broad = %+v", broad.Graph)
	}
	for _, grp := range broad.Graph.Groups {
		if grp.Expanded != (grp.ID == "group:tag:db") {
			t.Fatalf("group %s expanded=%v", grp.ID, grp.Expanded)
		}
	}
	if code, _, _ := get("&graph=auto&digest=stale&match=AQ" + snap); code != http.StatusConflict {
		t.Fatalf("stale digest = %d", code)
	}
}

func TestGraphRejectsBadRequests(t *testing.T) {
	get := seedGraph(t, 1)
	for _, q := range []string{"&graph=bogus", "&graph=detail", "&graph=auto&digest=x&match=" + url.QueryEscape("!!"), "&graph=auto&ports=9-1", "&graph=auto&ports=x"} {
		if code, _, _ := get(q); code != http.StatusBadRequest {
			t.Errorf("%s = %d, want 400", q, code)
		}
	}
}

func TestGraphTopFlowsAreCapped(t *testing.T) {
	var flows []mergedFlow
	for i := range graphTopFlows + 5 {
		flows = append(flows, mergedFlow{SrcNodeID: "hub", DstNodeID: fmt.Sprintf("n%d", i), TrafficType: "virtual", TotalTxBytes: int64(1000 - i)})
	}
	g := buildTrafficGraph(flows, newGraphResolver(nil, nil, nil))
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	writeGraph(c, &graphRequest{mode: "auto"}, &graphSnapshot{graph: g, metadata: gin.H{}})
	var body graphBody
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Flows) != graphTopFlows || !body.Metadata.Truncated || body.Metadata.TotalCount != graphTopFlows+5 || body.Flows[0].DstNodeID != "n0" {
		t.Fatalf("metadata = %+v", body.Metadata)
	}
}

func TestGraphCacheIsBoundedAndScoped(t *testing.T) {
	var gc graphCache
	first := gc.put("a", &trafficGraph{}, nil)
	if gc.get(first.id, "b") != nil || gc.get(first.id, "a") == nil {
		t.Fatal("snapshot must match its key")
	}
	var last *graphSnapshot
	for range graphCacheEntries {
		last = gc.put("a", &trafficGraph{}, nil)
	}
	if len(gc.entries) != graphCacheEntries || gc.get(first.id, "a") != last {
		t.Fatal("an evicted snapshot should fall back to the newest of its key")
	}
	huge := gc.put("a", &trafficGraph{flows: make([]mergedFlow, graphCacheFlows+1)}, nil)
	if len(gc.entries) != 1 || gc.entries[0] != huge {
		t.Fatal("cache exceeded its flow budget")
	}
}

func TestGraphPortsFlowsAndTypes(t *testing.T) {
	get := seedGraph(t, 4)
	_, body, _ := get("&graph=auto")
	if lastGraphCaching != "no-store" {
		t.Fatalf("graph caching = %q", lastGraphCaching)
	}
	snap := "&snapshot=" + body.Graph.Snapshot

	_, one, _ := get("&graph=auto&ports=443" + snap)
	if one.Graph.Mode != "full" || len(one.Flows) != 1 {
		t.Fatalf("port 443 = %+v", one)
	}
	for _, d := range one.Graph.Devices {
		if d.Connections != 1 || d.TxBytes+d.RxBytes != 1000 {
			t.Fatalf("totals include other ports: %+v", d)
		}
	}
	_, many, _ := get("&graph=auto&ports=5000-6000&openMatched=1" + snap)
	if many.Graph.Mode != "grouped" || many.Graph.Stats.TotalConnections != 7 || many.Graph.Stats.TotalBytes != 710 {
		t.Fatalf("port range = %+v", many.Graph.Stats)
	}
	for _, grp := range many.Graph.Groups {
		if !grp.Expanded {
			t.Fatalf("group %s stayed closed", grp.ID)
		}
	}

	if _, some, _ := get("&graph=auto&ports=5432" + snap); len(some.Flows) != 7 || some.Metadata.Truncated {
		t.Fatalf("flows on 5432 = %d", len(some.Flows))
	}
	_, types, _ := get("&graph=types&ports=443" + snap)
	if len(types.Graph.Devices) != 2 || !reflect.DeepEqual(types.Graph.Devices[0].Types, []string{"virtual"}) {
		t.Fatalf("types = %+v", types.Graph.Devices)
	}
}

func TestGraphCacheHitsForFutureEnd(t *testing.T) {
	get := seedGraph(t, 4)
	now := time.Now().UTC()
	window := "?start=" + now.Add(-time.Hour).Format(time.RFC3339) + "&end=" + now.Add(time.Hour).Format(time.RFC3339)
	_, first, raw := get(window + "&graph=auto")
	if first.Graph == nil {
		t.Fatalf("no graph: %s", raw)
	}
	_, next, _ := get(window + "&graph=nodes&snapshot=" + first.Graph.Snapshot)
	if next.Graph.Snapshot != first.Graph.Snapshot {
		t.Fatal("follow-up rebuilt the graph")
	}
}

func TestGraphCarriesTheNamesItUsed(t *testing.T) {
	flows := []mergedFlow{{SrcNodeID: "a", DstNodeID: "100.100.0.1", TrafficType: "virtual", TotalTxBytes: 1}}
	vips := map[string]services.VIPServiceInfo{"svc:api": {Name: "svc:api", Addrs: []string{"100.100.0.1"}}}
	g := buildTrafficGraph(flows, newGraphResolver(nil, vips, nil))
	g.namesRead, g.vips = true, vips
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	writeGraph(c, &graphRequest{mode: "auto"}, &graphSnapshot{graph: g, metadata: gin.H{}})
	if !strings.Contains(w.Body.String(), `"names":{"services":{"svc:api"`) || !strings.Contains(w.Body.String(), `"records":{}`) {
		t.Fatalf("names missing: %s", w.Body.String())
	}
}
