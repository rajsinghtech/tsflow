package database

import (
	"context"
	"testing"
	"time"
)

func TestMCPLookupReads(t *testing.T) {
	store := setupTestDB(t)
	ctx := context.Background()
	base := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	row := func(at time.Time, src, dst string) NodePairAggregate {
		return NodePairAggregate{Bucket: at.Unix(), SrcNodeID: src, DstNodeID: dst, TrafficType: "virtual", TxBytes: 10, FlowCount: 1, Protocols: "[6]", ProtocolBytes: `{"6":10}`}
	}
	if err := store.UpsertNodePairAggregates(ctx, DefaultTailnetID, []NodePairAggregate{
		row(base.Add(-10*time.Minute), "a", "b"),
		row(base, "a", "b"), row(base, "a", "c"), row(base, "d", "e"),
		row(base.Add(3*time.Hour), "a", "b"),
	}); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]bool{"a": true, "e": true, "zz": false} {
		if got, err := store.HasNodeID(ctx, DefaultTailnetID, id); err != nil || got != want {
			t.Errorf("HasNodeID(%s) = %v, %v", id, got, err)
		}
	}
	if got, _ := store.HasNodeID(ctx, "other", "a"); got {
		t.Error("HasNodeID crossed tailnets")
	}

	end := base.Add(4 * time.Hour)
	pairs, err := store.DistinctPairsTouching(ctx, DefaultTailnetID, []string{"a"}, base, end, nil)
	if err != nil || len(pairs) != 2 {
		t.Fatalf("touching = %v, %v", pairs, err)
	}

	if _, _, err := store.ListNewPairs(ctx, DefaultTailnetID, base, end, NewPairQuery{Lookback: 20 * time.Minute}); err == nil {
		t.Fatal("short lookback accepted without MaxLimit")
	}
	fresh, _, err := store.ListNewPairs(ctx, DefaultTailnetID, base, end, NewPairQuery{Lookback: 20 * time.Minute, MaxLimit: 1000, Limit: 1000, NodeIDs: []string{"c"}})
	if err != nil || len(fresh) != 1 || fresh[0].DstNodeID != "c" {
		t.Fatalf("filtered new pairs = %+v, %v", fresh, err)
	}
	fresh, _, err = store.ListNewPairs(ctx, DefaultTailnetID, base, end, NewPairQuery{Lookback: 20 * time.Minute, MaxLimit: 1000, Limit: 1000})
	if err != nil || len(fresh) != 2 {
		t.Fatalf("new pairs = %+v, %v", fresh, err)
	}

	buckets, used, err := store.GetNodeBandwidthBucketed(ctx, DefaultTailnetID, base, base.Add(96*time.Hour), "a", nil, 3600)
	if err != nil || used != 3600 || len(buckets) != 2 || buckets[0].TxBytes != 20 {
		t.Fatalf("hourly buckets = %+v, %d, %v", buckets, used, err)
	}
	if _, used, err := store.GetNodeBandwidthBucketed(ctx, DefaultTailnetID, base, base.Add(96*time.Hour), "nobody", nil, 0); err != nil || used != 86400 {
		t.Fatalf("default bucket size = %d, %v", used, err)
	}
}
