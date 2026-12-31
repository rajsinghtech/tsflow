package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/rajsinghtech/tsflow/backend/internal/database"
	"github.com/rajsinghtech/tsflow/backend/internal/services"
)

func TestNewPairsSeeThroughAlternateIDs(t *testing.T) {
	gin.SetMode(gin.TestMode)
	store := setupHandlerTestDB(t)
	poller := services.NewPoller(nil, store, services.DefaultPollerConfig())
	poller.GetDeviceCache().Update([]services.Device{
		{ID: "nA", LegacyID: "1001", Hostname: "alpha", Addresses: []string{"100.64.0.1"}},
		{ID: "nB", Hostname: "bravo", Addresses: []string{"100.64.0.2"}},
		{ID: "nC", Hostname: "charlie", Addresses: []string{"100.64.0.3"}},
		{ID: "nD", Hostname: "delta", Addresses: []string{"100.64.0.4"}},
	})
	h := &Handlers{store: store, poller: poller}
	start := time.Date(2026, 3, 2, 12, 0, 0, 0, time.UTC)
	before, in := start.Unix()-3600, start.Unix()+60
	row := func(at int64, src, dst string, tx, rx int64) database.NodePairAggregate {
		return database.NodePairAggregate{Bucket: at, SrcNodeID: src, DstNodeID: dst, TrafficType: "virtual", TxBytes: tx, RxBytes: rx, FlowCount: 1, Protocols: "[6]", ProtocolBytes: `{"6":1}`, Ports: "[]"}
	}
	if err := store.UpsertNodePairAggregates(context.Background(), database.DefaultTailnetID, []database.NodePairAggregate{
		// Earlier under an address, now under the device id.
		row(before, "100.64.0.1", "nB", 1, 0), row(in, "nA", "nB", 1, 0),
		// Earlier under the device id, now under a legacy id.
		row(before, "nA", "nC", 1, 0), row(in, "1001", "nC", 1, 0),
		// One device under two ids.
		row(in, "100.64.0.2", "nB", 1, 0),
		// Really new, stored under two forms in opposite order.
		row(in, "100.64.0.4", "nC", 10, 1), row(in+60, "nC", "nD", 2, 20),
		row(in+120, "nB", "nD", 5, 0),
	}); err != nil {
		t.Fatal(err)
	}
	get := func(extra string) (out struct {
		Pairs    []database.NewPair `json:"pairs"`
		Metadata newPairMetadata    `json:"metadata"`
	}) {
		code, body := serve(dataRouter(h), http.MethodGet, "/api/analytics/new-pairs"+rankWindow(start, start.Add(time.Hour))+extra)
		if code != http.StatusOK {
			t.Fatalf("status %d: %s", code, body)
		}
		if err := json.Unmarshal(body, &out); err != nil {
			t.Fatal(err)
		}
		return out
	}

	got := get("")
	if len(got.Pairs) != 2 {
		t.Fatalf("pairs = %+v, want 2", got.Pairs)
	}
	if p := got.Pairs[0]; p.SrcNodeID != "nB" || p.DstNodeID != "nD" {
		t.Fatalf("first pair = %+v", p)
	}
	p := got.Pairs[1]
	if p.SrcNodeID != "nC" || p.DstNodeID != "nD" || p.DstHostname != "delta" || p.TxBytes != 3 || p.RxBytes != 30 || p.TotalBytes != 33 || p.FirstSeen.Unix() != in {
		t.Fatalf("merged pair = %+v", p)
	}
	// Repeats are dropped before paging, so pages stay full.
	if page := get("&limit=3"); len(page.Pairs) != 2 || page.Metadata.HasMore {
		t.Fatalf("page = %+v", page)
	}
	if page := get("&limit=1&offset=2"); len(page.Pairs) != 1 || page.Pairs[0].DstHostname != "charlie" || page.Metadata.HasMore {
		t.Fatalf("last page = %+v", page)
	}
}
