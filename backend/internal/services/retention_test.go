package services

import (
	"context"
	"testing"
	"time"

	"github.com/rajsinghtech/tsflow/backend/internal/config"
	"github.com/rajsinghtech/tsflow/backend/internal/database"
)

func TestRegistryAppliesPerTailnetRetention(t *testing.T) {
	store := newRegistryStore(t)
	ctx := context.Background()
	short, forever, backfill := 2*time.Hour, time.Duration(0), 30*time.Minute
	spec := func(id string, retention, initial *time.Duration) config.TailnetSpec {
		return config.TailnetSpec{ID: id, Name: id, APIURL: "http://127.0.0.1:1", Retention: retention, InitialBackfill: initial}
	}
	base := DefaultPollerConfig()
	base.Retention = 24 * time.Hour
	registry, err := NewRegistry(ctx, []config.TailnetSpec{
		spec("short", &short, &backfill), spec("forever", &forever, nil), spec("inherit", nil, nil),
	}, store, base)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Hour)
	want := map[string]struct {
		retention, backfill time.Duration
		kept                time.Duration
	}{
		"short":   {short, backfill, time.Hour},
		"forever": {0, base.InitialBackfill, 48 * time.Hour},
		"inherit": {24 * time.Hour, base.InitialBackfill, 12 * time.Hour},
	}
	for id, w := range want {
		var rows []database.NodePairAggregate
		for _, age := range []time.Duration{48 * time.Hour, 12 * time.Hour, time.Hour} {
			rows = append(rows, database.NodePairAggregate{Bucket: now.Add(-age).Unix(), SrcNodeID: "a", DstNodeID: "b", TrafficType: "virtual", TxBytes: 1, FlowCount: 1})
		}
		if err := store.UpsertNodePairAggregates(ctx, id, rows); err != nil {
			t.Fatal(err)
		}
		entry, _ := registry.Get(id)
		if c := entry.Poller.config; c.Retention != w.retention || c.InitialBackfill != w.backfill {
			t.Errorf("%s: retention %v backfill %v", id, c.Retention, c.InitialBackfill)
		}
		if err := entry.Poller.cleanup(ctx); err != nil {
			t.Fatal(err)
		}
		got, err := store.GetDataRange(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if !got.Earliest.Equal(now.Add(-w.kept)) {
			t.Errorf("%s: earliest = %v, want %v", id, got.Earliest, now.Add(-w.kept))
		}
	}
}
