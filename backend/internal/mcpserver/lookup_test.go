package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/rajsinghtech/tsflow/backend/internal/database"
	"github.com/rajsinghtech/tsflow/backend/internal/handlers"
	"github.com/rajsinghtech/tsflow/backend/internal/services"
)

var lookupBase = time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)

func lookupWindow() (string, string) {
	return lookupBase.Format(time.RFC3339), lookupBase.Add(time.Hour).Format(time.RFC3339)
}

func TestDeviceToolsAcceptStoredEndpoints(t *testing.T) {
	svc, store, _ := setupMCP(t)
	ctx := context.Background()
	seedPair(t, store, database.DefaultTailnetID, lookupBase, "10.1.2.3", "ada", "subnet", 300)
	seedPair(t, store, database.DefaultTailnetID, lookupBase, "ada", "gone-node", "virtual", 20)
	seedPair(t, store, database.DefaultTailnetID, lookupBase, "ada", "internet", "exit", 10)
	start, end := lookupWindow()

	router := gin.New()
	Mount(router, Options{Enabled: true, Handlers: svc.h})
	server := httptest.NewServer(router)
	defer server.Close()
	session := connectMCP(t, server, nil)
	defer session.Close()

	var talkers talkersOut
	callTool(t, session, "top_talkers", map[string]any{"start": start, "end": end, "trafficTypes": []string{"subnet"}}, &talkers)
	var subnet string
	for _, talker := range talkers.Talkers {
		if talker.NodeID != "ada" {
			subnet = talker.NodeID
		}
	}
	var peers peersOut
	callTool(t, session, "device_peers", map[string]any{"device": subnet, "start": start, "end": end}, &peers)
	if peers.NodeID != "10.1.2.3" || peers.Name != "10.1.2.3" || len(peers.Peers) != 1 || peers.Peers[0].NodeID != "ada" || peers.Peers[0].TxBytes != 300 {
		t.Fatalf("subnet peers = %+v", peers)
	}
	var timeline timelineOut
	callTool(t, session, "device_timeline", map[string]any{"device": subnet, "start": start, "end": end}, &timeline)
	if timeline.BucketSeconds != 60 || len(timeline.Buckets) != 1 || timeline.Buckets[0].BytesByType["subnet"] != 300 {
		t.Fatalf("subnet timeline = %+v", timeline)
	}

	for id, name := range map[string]string{"gone-node": "gone-node", "internet": "Internet (exit node)"} {
		got, err := svc.devicePeers(ctx, Viewer{}, deviceIn{Device: id, Start: start, End: end})
		if err != nil || got.Name != name || len(got.Peers) != 1 {
			t.Errorf("peers of %s = %+v err %v", id, got, err)
		}
	}
	for _, id := range []string{"ada-laptp", "10.1.2.3", "internet"} {
		viewer := adaViewer()
		if id == "ada-laptp" {
			viewer = Viewer{}
		}
		if _, err := svc.devicePeers(ctx, viewer, deviceIn{Device: id, Start: start, End: end}); !errors.Is(err, errDeviceNotFound) {
			t.Errorf("peers of %s err = %v", id, err)
		}
		if _, err := svc.deviceTimeline(ctx, viewer, timelineIn{Device: id, Start: start, End: end}); !errors.Is(err, errDeviceNotFound) {
			t.Errorf("timeline of %s err = %v", id, err)
		}
	}
}

func TestFlowsBetweenRejectsUnknownHostnames(t *testing.T) {
	svc, store, poller := setupMCP(t)
	ctx := context.Background()
	poller.GetDeviceCache().Update([]services.Device{
		{ID: "ada", LegacyID: "1001", Hostname: "ada-laptop", Addresses: []string{"100.64.0.8"}},
	})
	seedPair(t, store, database.DefaultTailnetID, lookupBase, "1001", "gone-node", "virtual", 50)
	start, end := lookupWindow()
	_, err := svc.flowsBetween(ctx, Viewer{}, flowsBetweenIn{Start: start, End: end, A: "ada", B: "ada-laptp"})
	if !errors.Is(err, errDeviceNotFound) || !strings.Contains(err.Error(), "ada-laptp") {
		t.Fatalf("unknown hostname err = %v", err)
	}
	for _, a := range []string{"ada", "1001"} {
		got, err := svc.flowsBetween(ctx, Viewer{}, flowsBetweenIn{Start: start, End: end, A: a, B: "gone-node"})
		if err != nil || len(got.Flows) != 1 || got.Flows[0].SrcNodeID != "ada" {
			t.Fatalf("flows from %s = %+v err %v", a, got, err)
		}
	}
	got, err := svc.flowsBetween(ctx, Viewer{}, flowsBetweenIn{Start: start, End: end, A: "ada", B: "10.9.9.9"})
	if err != nil || got.Count != 0 {
		t.Fatalf("idle IP = %+v err %v", got, err)
	}
}

func TestFlowsBetweenCIDRCapCountsDevices(t *testing.T) {
	svc, store, poller := setupMCP(t)
	ctx := context.Background()
	devices := []services.Device{{ID: "hub", Addresses: []string{"100.64.9.1"}}}
	for i := 0; i < maxEndpoints; i++ {
		devices = append(devices, services.Device{
			ID: fmt.Sprintf("node-%d", i), LegacyID: fmt.Sprint(1000 + i),
			Addresses: []string{fmt.Sprintf("100.64.0.%d", i+1), fmt.Sprintf("fd7a:115c:a1e0::%x", i+1)},
		})
	}
	poller.GetDeviceCache().Update(devices)
	seedPair(t, store, database.DefaultTailnetID, lookupBase, "hub", "node-3", "virtual", 50)
	start, end := lookupWindow()
	in := flowsBetweenIn{Start: start, End: end, A: "hub", B: "100.64.0.0/24"}
	got, err := svc.flowsBetween(ctx, Viewer{}, in)
	if err != nil || got.Count != 1 {
		t.Fatalf("%d devices = %+v err %v", maxEndpoints, got, err)
	}
	// One stored address on top of the devices goes over the cap.
	seedPair(t, store, database.DefaultTailnetID, lookupBase, "100.64.0.200", "hub", "virtual", 5)
	if _, err := svc.flowsBetween(ctx, Viewer{}, in); err == nil || !strings.Contains(err.Error(), "more than 64 endpoints") {
		t.Fatalf("over cap err = %v", err)
	}
	poller.GetDeviceCache().Update(append(devices, services.Device{ID: "extra", Addresses: []string{"100.64.0.201"}}))
	if _, err := svc.flowsBetween(ctx, Viewer{}, in); err == nil || !strings.Contains(err.Error(), "more than 64 devices") {
		t.Fatalf("over device cap err = %v", err)
	}
}

func TestFlowsBetweenFlagsTruncatedPorts(t *testing.T) {
	svc, store, _ := setupMCP(t)
	ctx := context.Background()
	row := func(minute int, dst string, first, n int, total int64) database.NodePairAggregate {
		var ports []database.PortStat
		for i := 0; i < n; i++ {
			ports = append(ports, database.PortStat{Port: first + i, Proto: 6, Bytes: 10})
		}
		raw, _ := json.Marshal(ports)
		return database.NodePairAggregate{Bucket: lookupBase.Add(time.Duration(minute) * time.Minute).Unix(), SrcNodeID: "ada", DstNodeID: dst,
			TrafficType: "virtual", TxBytes: total, FlowCount: 1, Protocols: "[6]", ProtocolBytes: fmt.Sprintf(`{"6":%d}`, total), Ports: string(raw)}
	}
	if err := store.UpsertNodePairAggregates(ctx, database.DefaultTailnetID, []database.NodePairAggregate{
		row(0, "exact", 1000, 20, 200),
		row(0, "ingest", 1000, 20, 300),
		row(0, "merged", 1000, 15, 150), row(1, "merged", 2000, 15, 150),
		row(0, "few", 1000, 3, 30),
	}); err != nil {
		t.Fatal(err)
	}
	start, end := lookupWindow()
	for dst, want := range map[string]bool{"exact": false, "ingest": true, "merged": true, "few": false} {
		got, err := svc.flowsBetween(ctx, Viewer{}, flowsBetweenIn{Start: start, End: end, A: "ada", B: dst})
		if err != nil || len(got.Flows) != 1 {
			t.Fatalf("%s = %+v err %v", dst, got, err)
		}
		if f := got.Flows[0]; f.PortsTruncated != want || len(f.Ports) > maxPorts {
			t.Errorf("%s: truncated=%v ports=%d, want truncated=%v", dst, f.PortsTruncated, len(f.Ports), want)
		}
	}
}

func TestNewConnectionsCarryBytesAndFirstSeen(t *testing.T) {
	svc, store, _ := setupMCP(t)
	ctx := context.Background()
	tn := database.DefaultTailnetID
	// Seen in the lookback under ada's address, now under her id.
	seedPair(t, store, tn, lookupBase.Add(-30*time.Minute), "100.64.0.8", "bob", "virtual", 5)
	seedPair(t, store, tn, lookupBase, "ada", "bob", "virtual", 10)
	// One new pair stored under two ids.
	seedPair(t, store, tn, lookupBase.Add(5*time.Minute), "ada", "carol", "virtual", 30)
	seedPair(t, store, tn, lookupBase.Add(9*time.Minute), "100.64.0.8", "carol", "virtual", 7)
	seedPair(t, store, tn, lookupBase.Add(20*time.Minute), "bob", "dave", "virtual", 4)
	seedPair(t, store, tn, lookupBase.Add(20*time.Minute), "ada", "erin", "virtual", 8)
	start, end := lookupWindow()

	got, err := svc.newConnections(ctx, Viewer{}, newConnectionsIn{Start: start, End: end, Lookback: "1h"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Pairs) != 3 {
		t.Fatalf("pairs = %+v", got.Pairs)
	}
	if got.Pairs[0].DstNodeID != "erin" || got.Pairs[1].DstNodeID != "dave" {
		t.Fatalf("order = %+v", got.Pairs)
	}
	p := got.Pairs[2]
	if p.SrcNodeID != "ada" || p.DstNodeID != "carol" || p.TxBytes != 37 || p.TotalBytes != 37 || p.FlowCount != 2 || !p.FirstSeen.Equal(lookupBase.Add(5*time.Minute)) {
		t.Fatalf("merged pair = %+v", p)
	}

	scoped, err := svc.newConnections(ctx, adaViewer(), newConnectionsIn{Start: start, End: end, Lookback: "1h"})
	if err != nil || len(scoped.Pairs) != 0 {
		t.Fatalf("scoped pairs = %+v err %v", scoped.Pairs, err)
	}
	seedPair(t, store, tn, lookupBase, "ada", "internet", "exit", 3)
	scoped, err = svc.newConnections(ctx, adaViewer(), newConnectionsIn{Start: start, End: end, Lookback: "1h"})
	if err != nil || len(scoped.Pairs) != 1 || scoped.Pairs[0].DstNodeID != "internet" {
		t.Fatalf("scoped pairs = %+v err %v", scoped.Pairs, err)
	}
	if _, err := svc.newConnections(ctx, Viewer{}, newConnectionsIn{Start: start, End: end, Lookback: "1ms"}); err != nil {
		t.Fatalf("sub-second lookback: %v", err)
	}
}

func TestDeviceTimelineKeepsHourlyBucketsPastTwoDays(t *testing.T) {
	svc, store, _ := setupMCP(t)
	for i := 0; i < 96; i += 6 {
		seedPair(t, store, database.DefaultTailnetID, lookupBase.Add(time.Duration(i)*time.Hour), "ada", "bob", "virtual", 10)
	}
	got, err := svc.deviceTimeline(context.Background(), Viewer{}, timelineIn{Device: "ada",
		Start: lookupBase.Format(time.RFC3339), End: lookupBase.Add(96 * time.Hour).Format(time.RFC3339)})
	if err != nil {
		t.Fatal(err)
	}
	if got.BucketSeconds != 3600 || len(got.Buckets) != 16 || got.Buckets[1].TxBytes != 10 {
		t.Fatalf("timeline = %+v", got)
	}
}

// coarseStore answers with hourly buckets from its coarsenAt-th read on,
// as a store does for data kept only per hour.
type coarseStore struct {
	database.Store
	reads, coarsenAt int
	asked            []int64
}

func (c *coarseStore) GetNodeBandwidthBucketed(ctx context.Context, tailnet string, start, end time.Time, id string, types []string, size int64) ([]database.BandwidthBucket, int64, error) {
	c.reads++
	c.asked = append(c.asked, size)
	if c.reads >= c.coarsenAt {
		size = max(size, 3600)
	}
	return c.Store.GetNodeBandwidthBucketed(ctx, tailnet, start, end, id, types, size)
}

func TestDeviceTimelineReportsBucketSizeUsed(t *testing.T) {
	_, store, poller := setupMCP(t)
	seedPair(t, store, database.DefaultTailnetID, lookupBase, "ada", "bob", "virtual", 10)
	seedPair(t, store, database.DefaultTailnetID, lookupBase.Add(5*time.Minute), "ada", "bob", "subnet", 7)
	start, end := lookupWindow()
	for _, at := range []int{1, 2} {
		coarse := &coarseStore{Store: store, coarsenAt: at}
		svc := New(handlers.NewHandlers(nil, coarse, poller, "test"), "test")
		got, err := svc.deviceTimeline(context.Background(), Viewer{}, timelineIn{Device: "ada", Start: start, End: end})
		if err != nil {
			t.Fatal(err)
		}
		if got.BucketSeconds != 3600 || len(got.Buckets) != 1 || got.Buckets[0].TxBytes != 17 {
			t.Fatalf("coarsened at read %d: %+v", at, got)
		}
		if coarse.asked[len(coarse.asked)-1] != 3600 {
			t.Fatalf("later reads asked for %v", coarse.asked)
		}
		empty, err := svc.deviceTimeline(context.Background(), Viewer{}, timelineIn{Device: "10.9.9.9", Start: start, End: end})
		if err != nil || empty.BucketSeconds != 3600 {
			t.Fatalf("empty timeline = %+v err %v", empty, err)
		}
	}
}
