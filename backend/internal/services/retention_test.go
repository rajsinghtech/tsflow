package services

import (
	"context"
	"errors"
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

func TestMinuteRetentionPerTailnet(t *testing.T) {
	ctx := context.Background()
	cfg := &config.Config{PollInterval: "5m", InitialBackfill: "6h", Retention: "96h", MinuteRetention: "12h"}
	base, err := PollerConfigFrom(cfg)
	if err != nil || base.MinuteRetention != 12*time.Hour {
		t.Fatalf("config = %v %v", base.MinuteRetention, err)
	}
	cfg.MinuteRetention = "96h"
	if _, err := PollerConfigFrom(cfg); err == nil {
		t.Error("minute retention as long as retention accepted")
	}

	store := newRegistryStore(t)
	short, off, own := 6*time.Hour, time.Duration(0), 24*time.Hour
	spec := func(id string, retention, minute *time.Duration) config.TailnetSpec {
		return config.TailnetSpec{ID: id, Name: id, APIURL: "http://127.0.0.1:1", Retention: retention, MinuteRetention: minute}
	}
	if _, err := NewRegistry(ctx, []config.TailnetSpec{spec("bad", &short, &own)}, store, base); err == nil {
		t.Error("conflicting tailnet settings accepted")
	}
	registry, err := NewRegistry(ctx, []config.TailnetSpec{
		spec("inherit", nil, nil), spec("short", &short, nil), spec("off", nil, &off), spec("own", nil, &own),
	}, store, base)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Hour)
	for id, want := range map[string]time.Duration{"inherit": 12 * time.Hour, "short": 0, "off": 0, "own": own} {
		entry, _ := registry.Get(id)
		if got := entry.Poller.config.MinuteRetention; got != want {
			t.Errorf("%s minute retention = %v, want %v", id, got, want)
		}
		var rows []database.NodePairAggregate
		for age := 40 * time.Hour; age > 0; age -= time.Hour {
			rows = append(rows, database.NodePairAggregate{Bucket: now.Add(-age).Unix(), SrcNodeID: "a", DstNodeID: "b", TrafficType: "virtual", TxBytes: 1, FlowCount: 1})
		}
		if err := store.UpsertNodePairAggregates(ctx, id, rows); err != nil {
			t.Fatal(err)
		}
		if err := entry.Poller.cleanup(ctx); err != nil {
			t.Fatal(err)
		}
		stop := entry.Poller.startCompaction(ctx, true)
		entry.Poller.requestCompaction()
		if want > 0 {
			waitFor(t, "compaction", func() bool {
				dr, err := store.GetDataRange(ctx, id)
				return err == nil && dr.HourlyUntil != nil
			})
		}
		stop()
		dr, err := store.GetDataRange(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if (dr.HourlyUntil != nil) != (want > 0) {
			t.Errorf("%s range = %+v", id, dr)
		}
		if want > 0 && !dr.Earliest.Equal(now.Add(-40*time.Hour)) {
			t.Errorf("%s earliest = %v", id, dr.Earliest)
		}
	}
}

type failingCleanupStore struct {
	database.Store
	compacted chan struct{}
}

func (f failingCleanupStore) Cleanup(context.Context, string, time.Duration) (int64, error) {
	return 0, errors.New("disk full")
}

func (f failingCleanupStore) CompactMinutes(context.Context, string, time.Duration) (int64, error) {
	f.compacted <- struct{}{}
	return 0, nil
}

func TestCompactionWaitsForSuccessfulCleanup(t *testing.T) {
	_, _, poller, db := newBacklog(t, time.Now(), 0, 10)
	store := failingCleanupStore{Store: db.store, compacted: make(chan struct{}, 10)}
	poller.store = store
	poller.config.MinuteRetention = time.Hour
	poller.config.CleanupInterval = 20 * time.Millisecond
	polled := make(chan struct{}, 10)
	poller.SetPollObserver(func(time.Duration, error) { polled <- struct{}{} })
	if err := poller.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer poller.Stop()
	<-polled
	select {
	case <-store.compacted:
		t.Fatal("compacted after a failed cleanup")
	case <-time.After(150 * time.Millisecond):
	}
}
