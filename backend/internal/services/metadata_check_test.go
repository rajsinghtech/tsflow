package services

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"testing"
	"time"

	"github.com/rajsinghtech/tsflow/backend/internal/database"
)

type metadataScanCounter struct {
	database.Store
	scans int
	err   error
}

func (c *metadataScanCounter) GetObjectsNeedingMetadata(ctx context.Context, tailnetID string, limit int) ([]string, error) {
	c.scans++
	if c.err != nil {
		return nil, c.err
	}
	return c.Store.GetObjectsNeedingMetadata(ctx, tailnetID, limit)
}

func TestMetadataIndexIsScannedOncePerStart(t *testing.T) {
	base := time.Date(2026, 5, 8, 13, 0, 0, 0, time.UTC)
	var objects []testObject
	for i := 0; i < 5; i++ {
		key := "network/2026/05/08/2026-05-08-13-0" + strconv.Itoa(i) + "-00.ndjson"
		objects = append(objects, testFlowObjectAt(t, key, "node-a", base, 5, true))
	}
	source, server := newTestObjectStore(t, objects, 2)
	defer server.Close()
	poller, db := newObjectStoreTestPoller(t, source, 2)
	counter := &metadataScanCounter{Store: db.store}
	ctx := context.Background()
	poll := func(p *Poller, n int) {
		t.Helper()
		for i := 0; i < n; i++ {
			if err := p.pollObjectStore(ctx, base, base.Add(time.Hour)); err != nil {
				t.Fatal(err)
			}
		}
	}
	restart := func() *Poller {
		p := NewPoller(nil, counter, poller.config)
		p.ConfigureObjectStore(source)
		counter.scans = 0
		return p
	}

	poll(restart(), 4)
	if counter.scans != 1 {
		t.Fatalf("scans over four polls = %d, want 1", counter.scans)
	}

	raw, err := sql.Open("sqlite", db.dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	if _, err := raw.Exec("UPDATE ingested_objects SET metadata_hydrated = 0"); err != nil {
		t.Fatal(err)
	}
	// Five objects at two per poll take three passes, then the scans stop.
	poll(restart(), 6)
	if counter.scans != 3 {
		t.Fatalf("scans while repairing = %d, want 3", counter.scans)
	}
	left, err := db.store.GetObjectsNeedingMetadata(ctx, database.DefaultTailnetID, 10)
	if err != nil || len(left) != 0 {
		t.Fatalf("objects left unrepaired: %v %v", left, err)
	}

	// A failed scan is tried again on the next poll.
	p := restart()
	counter.err = errors.New("busy")
	poll(p, 2)
	counter.err = nil
	poll(p, 3)
	if counter.scans != 3 {
		t.Fatalf("scans around a failed scan = %d, want 3", counter.scans)
	}

	// Objects that can never be read do not keep the scans going.
	if _, err := raw.Exec("UPDATE ingested_objects SET metadata_hydrated = 0"); err != nil {
		t.Fatal(err)
	}
	gone, goneServer := newTestObjectStore(t, nil, 2)
	defer goneServer.Close()
	source.blobs = gone.blobs
	poll(restart(), 3)
	if counter.scans != 1 {
		t.Fatalf("scans with unreadable objects = %d, want 1", counter.scans)
	}
}
