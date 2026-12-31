package services

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rajsinghtech/tsflow/backend/internal/config"
	"github.com/rajsinghtech/tsflow/backend/internal/database"
)

// upgradedStore returns a store whose seeded rows look as if an earlier
// release wrote them.
func upgradedStore(t *testing.T, seed func(*database.SQLiteStore)) *database.SQLiteStore {
	t.Helper()
	path := filepath.Join(t.TempDir(), "tsflow.db")
	open := func() *database.SQLiteStore {
		store, err := database.NewSQLiteStore(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := store.Init(context.Background()); err != nil {
			t.Fatal(err)
		}
		return store
	}
	store := open()
	seed(store)
	store.Close()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`DROP TABLE retention_review`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	store = open()
	t.Cleanup(func() { store.Close() })
	return store
}

func seedFlow(t *testing.T, store *database.SQLiteStore, id string, at time.Time, object bool) {
	t.Helper()
	rows := []database.NodePairAggregate{{Bucket: at.Unix(), SrcNodeID: "a", DstNodeID: "b", TrafficType: "virtual", TxBytes: 1, FlowCount: 1}}
	var err error
	if object {
		err = store.CommitObjectIngest(context.Background(), id, database.ObjectIngestResult{Key: "network/x", LastModified: at, PollEnd: at, NodePairs: rows})
	} else {
		err = store.UpsertNodePairAggregates(context.Background(), id, rows)
	}
	if err != nil {
		t.Fatal(err)
	}
}

func TestCheckRetentionDefault(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Hour)
	day := 24 * time.Hour
	forever := time.Duration(0)
	for _, tc := range []struct {
		name, backend, retention string
		own                      *time.Duration
		age                      time.Duration
		object, refuse           bool
	}{
		{name: "empty", backend: "gcs"},
		{name: "recent object store data", backend: "s3", age: day, object: true},
		{name: "old object store data", backend: "gcs", age: 40 * day, object: true, refuse: true},
		{name: "just past retention", backend: "s3", age: 30*day + time.Hour, object: true, refuse: true},
		{name: "objects under an api backend", backend: "api", age: 30*day + time.Hour, object: true, refuse: true},
		{name: "explicit retention", backend: "gcs", retention: "720h", age: 40 * day, object: true},
		{name: "own retention", backend: "gcs", own: &forever, age: 40 * day, object: true},
		{name: "api entry under an object store process", backend: "s3", age: 40 * day, refuse: true},
		{name: "old api data", backend: "api", age: 40 * day},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := upgradedStore(t, func(s *database.SQLiteStore) {
				if tc.age > 0 {
					seedFlow(t, s, "lab", now.Add(-tc.age), tc.object)
				}
			})
			base := DefaultPollerConfig()
			base.FlowBackend = tc.backend
			cfg := &config.Config{Retention: tc.retention}
			specs := []config.TailnetSpec{{ID: "lab", Retention: tc.own}}
			// A start without this tailnet must not settle it.
			if err := CheckRetentionDefault(ctx, store, cfg, []config.TailnetSpec{{ID: "other"}}, base, now); err != nil {
				t.Fatal(err)
			}
			err := CheckRetentionDefault(ctx, store, cfg, specs, base, now)
			if tc.refuse {
				if err == nil || !strings.Contains(err.Error(), "720h") || !strings.Contains(err.Error(), "lab") {
					t.Fatalf("err = %v", err)
				}
				if err := CheckRetentionDefault(ctx, store, cfg, specs, base, now); err == nil {
					t.Fatal("second start passed without a choice")
				}
				cfg.Retention = "0"
				err = CheckRetentionDefault(ctx, store, cfg, specs, base, now)
			}
			if err != nil {
				t.Fatal(err)
			}
			// Once settled, a long outage does not block startup.
			if err := CheckRetentionDefault(ctx, store, &config.Config{}, specs, base, now.Add(90*day)); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestRetentionDefaultSkipsNewDatabases(t *testing.T) {
	store := newRegistryStore(t)
	now := time.Now().UTC().Truncate(time.Hour)
	seedFlow(t, store, "lab", now.Add(-40*24*time.Hour), true)
	if err := store.Init(context.Background()); err != nil {
		t.Fatal(err)
	}
	base := DefaultPollerConfig()
	base.FlowBackend = "s3"
	if err := CheckRetentionDefault(context.Background(), store, &config.Config{}, []config.TailnetSpec{{ID: "lab"}}, base, now); err != nil {
		t.Fatal(err)
	}
}
