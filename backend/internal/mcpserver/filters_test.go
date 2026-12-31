package mcpserver

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/rajsinghtech/tsflow/backend/internal/access"
	"github.com/rajsinghtech/tsflow/backend/internal/config"
	"github.com/rajsinghtech/tsflow/backend/internal/database"
	"github.com/rajsinghtech/tsflow/backend/internal/handlers"
	"github.com/rajsinghtech/tsflow/backend/internal/services"
)

func setupFilterMCP(t *testing.T) *Service {
	t.Helper()
	svc, store, poller := setupMCP(t)
	poller.GetDeviceCache().Update([]services.Device{
		{ID: "ada", Hostname: "ada-laptop", User: "ada@example.com", Addresses: []string{"100.64.0.8"}},
		{ID: "ada2", Hostname: "ada-phone", User: "ada@example.com", Addresses: []string{"100.64.0.7"}},
		{ID: "web", Hostname: "web-1", User: "tagged-devices", Tags: []string{"tag:web"}, Addresses: []string{"100.64.0.20"}},
		{ID: "webx", Hostname: "webx-1", User: "tagged-devices", Tags: []string{"tag:webx"}, Addresses: []string{"100.64.0.21"}},
	})
	b := lookupBase.Unix()
	if err := store.UpsertNodePairAggregates(context.Background(), database.DefaultTailnetID, []database.NodePairAggregate{
		{Bucket: b, SrcNodeID: "ada", DstNodeID: "web", TrafficType: "virtual", TxBytes: 130, RxBytes: 70, FlowCount: 4,
			Protocols: "[6]", ProtocolBytes: `{"6":200}`,
			Ports:   `[{"port":443,"proto":6,"bytes":150},{"port":22,"proto":6,"bytes":50}]`,
			TxPorts: `[{"port":443,"proto":6,"bytes":100},{"port":22,"proto":6,"bytes":30}]`,
			RxPorts: `[{"port":443,"proto":6,"bytes":50},{"port":22,"proto":6,"bytes":20}]`, DirectionalPorts: true},
		{Bucket: b, SrcNodeID: "ada", DstNodeID: "webx", TrafficType: "virtual", TxBytes: 900, FlowCount: 1,
			Protocols: "[6]", ProtocolBytes: `{"6":900}`, Ports: `[{"port":2222,"proto":6,"bytes":900}]`},
		{Bucket: b, SrcNodeID: "ada2", DstNodeID: "web", TrafficType: "virtual", TxBytes: 10, FlowCount: 1,
			Protocols: "[6]", ProtocolBytes: `{"6":10}`, Ports: `[{"port":22,"proto":6,"bytes":10}]`},
		{Bucket: b, SrcNodeID: "ada", DstNodeID: "ada2", TrafficType: "virtual", TxBytes: 5, FlowCount: 1,
			Protocols: "[6]", ProtocolBytes: `{"6":5}`, Ports: `[{"port":22,"proto":6,"bytes":5}]`},
		{Bucket: b, SrcNodeID: "ada", DstNodeID: "web", TrafficType: "physical", TxBytes: 400, FlowCount: 1,
			Protocols: "[0]", ProtocolBytes: `{"0":400}`, Ports: `[{"port":22,"proto":0,"bytes":400}]`},
	}); err != nil {
		t.Fatal(err)
	}
	return svc
}

func TestPortFilter(t *testing.T) {
	svc := setupFilterMCP(t)
	ctx := context.Background()
	start, end := lookupWindow()

	router := gin.New()
	Mount(router, Options{Enabled: true, Handlers: svc.h})
	server := httptest.NewServer(router)
	defer server.Close()
	session := connectMCP(t, server, nil)
	defer session.Close()

	var flows flowsOut
	callTool(t, session, "flows_between", map[string]any{"start": start, "end": end, "a": "ada", "b": "100.64.0.0/24", "port": 22,
		"trafficTypes": []string{"virtual", "physical"}}, &flows)
	if flows.Port != 22 || len(flows.Flows) != 2 {
		t.Fatalf("flows = %+v", flows)
	}
	f := flows.Flows[0]
	if f.DstNodeID != "web" || f.TxBytes != 30 || f.RxBytes != 20 || len(f.Ports) != 1 || f.Ports[0] != (portOut{Port: 22, Proto: 6, Bytes: 50}) ||
		len(f.Protocols) != 1 || f.Protocols[0].Bytes != 50 {
		t.Fatalf("flow = %+v", f)
	}

	// A filter never turns flows_between into a network-wide listing.
	for _, args := range []map[string]any{{"port": 22}, {"a": "ada", "port": 22}, {"a": "ada", "b": "", "tag": "web"}} {
		if _, isErr, _ := callToolRaw(t, session, "flows_between", args); !isErr {
			t.Fatalf("flows_between %v without both endpoints was accepted", args)
		}
	}

	talkers, err := svc.topTalkers(ctx, Viewer{}, rankedIn{Start: start, End: end, Port: 22})
	if err != nil {
		t.Fatal(err)
	}
	if len(talkers.Talkers) != 3 || talkers.Talkers[0].NodeID != "web" || talkers.Talkers[0].TotalBytes != 60 || talkers.Talkers[0].RxBytes != 40 {
		t.Fatalf("talkers = %+v", talkers.Talkers)
	}
	pairs, err := svc.topPairs(ctx, Viewer{}, rankedIn{Start: start, End: end, Port: 22, Tag: "web"})
	if err != nil || len(pairs.Pairs) != 2 || pairs.Pairs[0].TotalBytes != 50 {
		t.Fatalf("pairs = %+v err %v", pairs.Pairs, err)
	}
	peers, err := svc.devicePeers(ctx, Viewer{}, deviceIn{Start: start, End: end, Device: "web", Port: 22})
	if err != nil || len(peers.Peers) != 2 || peers.Peers[0].NodeID != "ada" || peers.Peers[0].TxBytes != 20 || peers.Peers[0].RxBytes != 30 {
		t.Fatalf("peers = %+v err %v", peers.Peers, err)
	}

	scoped, err := svc.flowsBetween(ctx, adaViewer(), flowsBetweenIn{Start: start, End: end, A: "ada", B: "100.64.0.0/24", Port: 22})
	if err != nil || len(scoped.Flows) != 1 || scoped.Flows[0].DstNodeID != "ada2" {
		t.Fatalf("scoped flows = %+v err %v", scoped.Flows, err)
	}
	none, err := svc.flowsBetween(ctx, Viewer{}, flowsBetweenIn{Start: start, End: end, A: "192.0.2.0/24", B: "ada", Port: 22})
	if err != nil || len(none.Flows) != 0 {
		t.Fatalf("empty CIDR widened: %+v err %v", none.Flows, err)
	}

	for _, bad := range []rankedIn{{Port: -1}, {Port: 70000}, {Port: 22, Sort: "flows"}, {Port: 22, TrafficTypes: []string{"physical"}}} {
		if _, err := svc.topPairs(ctx, Viewer{}, bad); err == nil {
			t.Errorf("%+v was accepted", bad)
		}
	}
}

func TestTagAndUserFilters(t *testing.T) {
	svc := setupFilterMCP(t)
	ctx := context.Background()
	start, end := lookupWindow()

	for _, tag := range []string{"tag:web", "WEB"} {
		talkers, err := svc.topTalkers(ctx, Viewer{}, rankedIn{Start: start, End: end, Tag: tag})
		if err != nil || len(talkers.Talkers) != 1 || talkers.Talkers[0].NodeID != "web" || talkers.Talkers[0].TotalBytes != 210 {
			t.Fatalf("tag %s talkers = %+v err %v", tag, talkers.Talkers, err)
		}
	}
	talkers, err := svc.topTalkers(ctx, Viewer{}, rankedIn{Start: start, End: end, User: "Ada@example.com"})
	if err != nil || len(talkers.Talkers) != 2 {
		t.Fatalf("user talkers = %+v err %v", talkers.Talkers, err)
	}
	pairs, err := svc.topPairs(ctx, Viewer{}, rankedIn{Start: start, End: end, Tag: "web"})
	if err != nil || len(pairs.Pairs) != 2 {
		t.Fatalf("pairs = %+v err %v", pairs.Pairs, err)
	}
	peers, err := svc.devicePeers(ctx, Viewer{}, deviceIn{Start: start, End: end, Device: "ada", Tag: "web"})
	if err != nil || len(peers.Peers) != 1 || peers.Peers[0].NodeID != "web" {
		t.Fatalf("peers = %+v err %v", peers.Peers, err)
	}
	peers, err = svc.devicePeers(ctx, Viewer{}, deviceIn{Start: start, End: end, Device: "web", Tag: "web"})
	if err != nil || len(peers.Peers) != 0 {
		t.Fatalf("peers with the device's own tag = %+v err %v", peers.Peers, err)
	}
	flows, err := svc.flowsBetween(ctx, Viewer{}, flowsBetweenIn{Start: start, End: end, A: "100.64.0.0/28", B: "100.64.0.16/28", Tag: "web", Limit: 1})
	if err != nil || len(flows.Flows) != 1 || !flows.HasMore || len(flows.Flows[0].Ports) != 2 {
		t.Fatalf("flows = %+v err %v", flows, err)
	}
	fresh, err := svc.newConnections(ctx, Viewer{}, newConnectionsIn{Start: start, End: end, Lookback: time.Hour.String(), Tag: "webx"})
	if err != nil || len(fresh.Pairs) != 1 || fresh.Pairs[0].DstNodeID != "webx" {
		t.Fatalf("new pairs = %+v err %v", fresh.Pairs, err)
	}

	for _, bad := range []rankedIn{{Tag: "nope"}, {Tag: "tag:"}, {User: "ada"}, {Tag: "web", User: "nobody@example.com"}} {
		if _, err := svc.topTalkers(ctx, Viewer{}, bad); err == nil {
			t.Errorf("%+v was accepted", bad)
		}
	}
	// A tag outside the scoped view matches nothing there.
	scoped, err := svc.topPairs(ctx, adaViewer(), rankedIn{Start: start, End: end, Tag: "web"})
	if err != nil || len(scoped.Pairs) != 0 {
		t.Fatalf("scoped pairs = %+v err %v", scoped.Pairs, err)
	}
	fresh, err = svc.newConnections(ctx, adaViewer(), newConnectionsIn{Start: start, End: end, Tag: "web"})
	if err != nil || len(fresh.Pairs) != 0 {
		t.Fatalf("scoped new pairs = %+v err %v", fresh.Pairs, err)
	}
}

func TestSearchDevicesAcrossTailnets(t *testing.T) {
	ctx := context.Background()
	store := newStore(t)
	broken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "nope", http.StatusForbidden)
	}))
	defer broken.Close()
	reg, err := services.NewRegistry(ctx, []config.TailnetSpec{
		{ID: "alpha", Name: "alpha", APIURL: broken.URL, APIKey: "k"},
		{ID: "beta", Name: "beta", APIURL: broken.URL, APIKey: "k"},
		{ID: "secret", Name: "secret", APIURL: broken.URL, APIKey: "k"},
		{ID: "down", Name: "down", APIURL: broken.URL, APIKey: "k"},
	}, store, services.DefaultPollerConfig())
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"alpha", "beta", "secret"} {
		entry, _ := reg.Get(id)
		entry.Poller.GetDeviceCache().Update([]services.Device{
			{ID: id + "-1", Hostname: "web", User: "ada@example.com"},
			{ID: id + "-2", Hostname: "db", User: "bob@example.com"},
		})
	}
	h := handlers.NewHandlers(nil, store, nil, "test")
	h.UseRegistry(reg)
	svc := New(h, "test")

	viewer := func(ids ...string) Viewer {
		var allow access.Allow
		allow.Add(config.Grant{Tailnets: ids})
		return Viewer{Restricted: true, Ident: access.Identity{Login: "ada@example.com", Allow: allow}}
	}
	got, err := svc.searchDevices(ctx, viewer("alpha", "beta"), searchDevicesIn{AllTailnets: true, Query: "web"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Tailnet != "*" || !slices.Equal(got.Tailnets, []string{"alpha", "beta"}) || len(got.Devices) != 2 ||
		got.Devices[0].Tailnet != "alpha" || got.Devices[1].ID != "beta-1" || got.Devices[1].Tailnet != "beta" {
		t.Fatalf("search = %+v", got)
	}

	mine := viewer("beta")
	mine.Ident.DeviceScope = &access.DeviceScope{Owners: []string{"ada@example.com"}}
	got, err = svc.searchDevices(ctx, mine, searchDevicesIn{AllTailnets: true})
	if err != nil || len(got.Devices) != 1 || got.Devices[0].ID != "beta-1" || got.Scope != "mine" {
		t.Fatalf("scoped search = %+v err %v", got, err)
	}
	got, err = svc.searchDevices(ctx, mine, searchDevicesIn{AllTailnets: true, Scope: "all"})
	if err != nil || len(got.Devices) != 2 || !slices.Equal(got.Tailnets, []string{"beta"}) {
		t.Fatalf("scope=all search = %+v err %v", got, err)
	}

	got, err = svc.searchDevices(ctx, Viewer{}, searchDevicesIn{AllTailnets: true, Limit: 4})
	if err != nil || len(got.Devices) != 4 || !got.HasMore || len(got.Tailnets) != 3 || !slices.Equal(got.UnavailableTailnets, []string{"down"}) {
		t.Fatalf("open search = %+v err %v", got, err)
	}

	for name, c := range map[string]struct {
		v  Viewer
		in searchDevicesIn
	}{
		"no grants":   {Viewer{Restricted: true}, searchDevicesIn{AllTailnets: true}},
		"both":        {viewer("alpha"), searchDevicesIn{AllTailnets: true, Tailnet: "secret"}},
		"all down":    {viewer("down"), searchDevicesIn{AllTailnets: true}},
		"other grant": {viewer("elsewhere"), searchDevicesIn{AllTailnets: true}},
	} {
		if out, err := svc.searchDevices(ctx, c.v, c.in); err == nil {
			t.Errorf("%s: accepted, %+v", name, out)
		} else if strings.Contains(err.Error(), "secret") {
			t.Errorf("%s: error names a hidden tailnet: %v", name, err)
		}
	}

	one, err := svc.searchDevices(ctx, viewer("alpha"), searchDevicesIn{Tailnet: "alpha"})
	if err != nil || one.Devices[0].Tailnet != "" || one.Tailnets != nil {
		t.Fatalf("single search changed: %+v err %v", one, err)
	}
}

func TestPortFilterBoundsWork(t *testing.T) {
	svc := setupFilterMCP(t)
	ctx := context.Background()
	start, end := lookupWindow()
	old := maxPortGroups
	maxPortGroups = 2
	defer func() { maxPortGroups = old }()

	in := rankedIn{Start: start, End: end, Port: 22}
	if _, err := svc.topPairs(ctx, Viewer{}, in); !errors.Is(err, errTooManyPortFlows) {
		t.Fatalf("pairs over cap err = %v", err)
	}
	if _, err := svc.topTalkers(ctx, Viewer{}, in); !errors.Is(err, errTooManyPortFlows) {
		t.Fatalf("talkers over cap err = %v", err)
	}
	if _, err := svc.flowsBetween(ctx, Viewer{}, flowsBetweenIn{Start: start, End: end, A: "100.64.0.0/24", B: "100.64.0.0/24", Port: 22}); !errors.Is(err, errTooManyPortFlows) {
		t.Fatalf("flows over cap err = %v", err)
	}
	// Rows outside the scope do not count toward the cap.
	if got, err := svc.topPairs(ctx, adaViewer(), in); err != nil || len(got.Pairs) != 1 {
		t.Fatalf("scoped pairs = %+v err %v", got.Pairs, err)
	}

	maxPortGroups = old
	for i := 0; i < cap(portScans); i++ {
		portScans <- struct{}{}
	}
	waitCtx, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	_, err := svc.topPairs(waitCtx, Viewer{}, in)
	for i := 0; i < cap(portScans); i++ {
		<-portScans
	}
	if err == nil || !strings.Contains(err.Error(), "shorter window") {
		t.Fatalf("scan did not wait for a free slot: %v", err)
	}
	if _, err := svc.topPairs(ctx, Viewer{}, in); err != nil {
		t.Fatal(err)
	}
}

func TestFilterFindsDevicesDroppedFromCache(t *testing.T) {
	svc, store, _ := setupMCP(t)
	ctx := context.Background()
	tn := database.DefaultTailnetID
	if err := store.UpsertNodeMetadata(ctx, tn, []database.NodeMetadata{
		{NodeID: "nGONE001CNTRL", Hostname: "gone", Owner: "carol@example.com", Tags: []string{"tag:batch"}, IPs: []string{"100.64.0.50"}},
		// A stale row for a cached device must not bring back an old tag.
		{NodeID: "ada", Hostname: "ada-laptop", Tags: []string{"tag:stale"}, IPs: []string{"100.64.0.8"}},
	}); err != nil {
		t.Fatal(err)
	}
	seedPair(t, store, tn, lookupBase, "ada", "nGONE001CNTRL", "virtual", 40)
	start, end := lookupWindow()
	for _, in := range []rankedIn{{Tag: "batch"}, {User: "carol@example.com", Tag: "batch"}} {
		in.Start, in.End = start, end
		got, err := svc.topTalkers(ctx, Viewer{}, in)
		if err != nil || len(got.Talkers) != 1 || got.Talkers[0].NodeID != "nGONE001CNTRL" || got.Talkers[0].TotalBytes != 40 {
			t.Fatalf("%+v = %+v err %v", in, got.Talkers, err)
		}
	}
	if _, err := svc.topTalkers(ctx, Viewer{}, rankedIn{Start: start, End: end, Tag: "stale"}); err == nil {
		t.Fatal("stale tag of a cached device matched")
	}
}

func TestPortFilterOnAnonymizedExitTraffic(t *testing.T) {
	svc, store, _ := setupMCP(t)
	ctx := context.Background()
	seedPair(t, store, database.DefaultTailnetID, lookupBase, "bob", "internet", "exit", 100)
	start, end := lookupWindow()

	if _, err := svc.flowsBetween(ctx, Viewer{}, flowsBetweenIn{Start: start, End: end, A: "bob", B: "internet", Port: 443}); !errors.Is(err, errNoExitPorts) {
		t.Fatalf("internet err = %v", err)
	}
	pairs, err := svc.topPairs(ctx, Viewer{}, rankedIn{Start: start, End: end, Port: 443})
	if err != nil || !strings.Contains(pairs.Warning, "exit traffic") {
		t.Fatalf("pairs warning = %q err %v", pairs.Warning, err)
	}
	talkers, err := svc.topTalkers(ctx, Viewer{}, rankedIn{Start: start, End: end, Port: 443})
	if err != nil || talkers.Warning == "" {
		t.Fatalf("talkers warning = %q err %v", talkers.Warning, err)
	}
	for _, in := range []rankedIn{
		{Start: start, End: end},
		{Start: start, End: end, Port: 443, TrafficTypes: []string{"virtual"}},
		{Start: start, End: end, Port: 443, Tag: "eng"},
	} {
		if got, err := svc.topPairs(ctx, Viewer{}, in); err != nil || got.Warning != "" {
			t.Errorf("%+v warning = %q err %v", in, got.Warning, err)
		}
	}
	if got, _ := svc.topPairs(ctx, adaViewer(), rankedIn{Start: start, End: end, Port: 443}); got.Warning != "" {
		t.Errorf("scoped warning = %q", got.Warning)
	}
	for device, want := range map[string]bool{"bob": true, "ada": false} {
		got, err := svc.devicePeers(ctx, Viewer{}, deviceIn{Start: start, End: end, Device: device, Port: 443})
		if err != nil || (got.Warning != "") != want {
			t.Errorf("%s peers warning = %q err %v", device, got.Warning, err)
		}
	}
}

func TestSearchAcrossTailnetsSkipsSlowTailnet(t *testing.T) {
	ctx := context.Background()
	store := newStore(t)
	release := make(chan struct{})
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer slow.Close()
	defer close(release)
	reg, err := services.NewRegistry(ctx, []config.TailnetSpec{
		{ID: "slow", Name: "slow", APIURL: slow.URL, APIKey: "k"},
		{ID: "fast", Name: "fast", APIURL: slow.URL, APIKey: "k"},
	}, store, services.DefaultPollerConfig())
	if err != nil {
		t.Fatal(err)
	}
	fast, _ := reg.Get("fast")
	fast.Poller.GetDeviceCache().Update([]services.Device{{ID: "f1", Hostname: "web"}})
	h := handlers.NewHandlers(nil, store, nil, "test")
	h.UseRegistry(reg)
	old := tailnetListTimeout
	tailnetListTimeout = 100 * time.Millisecond
	defer func() { tailnetListTimeout = old }()

	callCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	got, err := New(h, "test").searchDevices(callCtx, Viewer{}, searchDevicesIn{AllTailnets: true})
	if err != nil || len(got.Devices) != 1 || !slices.Equal(got.UnavailableTailnets, []string{"slow"}) {
		t.Fatalf("search = %+v err %v", got, err)
	}
}

func TestUserFilterLeavesOutTaggedDevices(t *testing.T) {
	svc, store, poller := setupMCP(t)
	ctx := context.Background()
	tn := database.DefaultTailnetID
	poller.GetDeviceCache().Update([]services.Device{
		{ID: "laptop", Hostname: "laptop", User: "ada@example.com"},
		{ID: "server", Hostname: "server", User: "ada@example.com", Tags: []string{"tag:prod"}},
		{ID: "builder", Hostname: "builder", User: "bob@example.com", Tags: []string{"tag:ci"}},
	})
	if err := store.UpsertNodeMetadata(ctx, tn, []database.NodeMetadata{
		{NodeID: "nGONE001CNTRL", Hostname: "gone", Owner: "ada@example.com", Tags: []string{"tag:prod"}},
	}); err != nil {
		t.Fatal(err)
	}
	seedPair(t, store, tn, lookupBase, "laptop", "sink", "virtual", 10)
	seedPair(t, store, tn, lookupBase, "server", "sink", "virtual", 500)
	seedPair(t, store, tn, lookupBase, "nGONE001CNTRL", "sink", "virtual", 300)
	seedPair(t, store, tn, lookupBase, "builder", "sink", "virtual", 100)
	start, end := lookupWindow()

	got, err := svc.topTalkers(ctx, Viewer{}, rankedIn{Start: start, End: end, User: "ada@example.com"})
	if err != nil || len(got.Talkers) != 1 || got.Talkers[0].NodeID != "laptop" {
		t.Fatalf("user only = %+v err %v", got.Talkers, err)
	}
	got, err = svc.topTalkers(ctx, Viewer{}, rankedIn{Start: start, End: end, User: "ada@example.com", Tag: "prod"})
	if err != nil || len(got.Talkers) != 2 || got.Talkers[0].NodeID != "server" {
		t.Fatalf("user and tag = %+v err %v", got.Talkers, err)
	}
	_, err = svc.topTalkers(ctx, Viewer{}, rankedIn{Start: start, End: end, User: "bob@example.com"})
	if err == nil || !strings.Contains(err.Error(), "registered tagged devices (1)") {
		t.Fatalf("only tagged devices err = %v", err)
	}
}
