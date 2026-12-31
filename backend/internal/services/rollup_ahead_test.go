package services

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/rajsinghtech/tsflow/backend/internal/database"
)

func TestBacklogPollRollsUpHoursAhead(t *testing.T) {
	blobs, _, poller, db := newBacklog(t, time.Now(), 0, 48)
	// End the fixture an hour back. Hours are rolled ahead only up to one
	// object interval before the poll end, so the hour that just closed is
	// held back during the first five minutes of the next one.
	end := time.Now().UTC().Truncate(time.Hour).Add(-time.Hour)
	from := end.Add(-12 * time.Hour)
	for at := from; at.Before(end); at = at.Add(5 * time.Minute) {
		blobs.put(t, at)
	}
	poller.config.InitialBackfill = time.Since(from) + time.Minute
	raw, err := sql.Open("sqlite", db.dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	rolled := func(lo, hi time.Time) (n int) {
		t.Helper()
		if err := raw.QueryRow(`SELECT COUNT(DISTINCT bucket) FROM node_pair_hours WHERE bucket >= ? AND bucket < ?`, lo.Unix(), hi.Unix()).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	ctx := context.Background()

	// Two hours from each end of a twelve hour backlog.
	if err := poller.poll(ctx); err != nil {
		t.Fatal(err)
	}
	if n := rolled(from, from.Add(2*time.Hour)); n != 2 {
		t.Errorf("hours rolled behind the cursor = %d, want 2", n)
	}
	if n := rolled(from.Add(2*time.Hour), from.Add(10*time.Hour)); n != 0 {
		t.Errorf("hours rolled inside the backlog = %d, want 0", n)
	}
	if n := rolled(from.Add(10*time.Hour), end); n != 2 {
		t.Errorf("hours rolled ahead of the backlog = %d, want 2", n)
	}

	for i := 0; i < 3; i++ {
		if err := poller.poll(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if n := rolled(from, end); n != 12 {
		t.Errorf("hours rolled after catch-up = %d, want 12", n)
	}
	pairs, err := db.store.GetNodePairAggregates(ctx, database.DefaultTailnetID, from, end)
	if err != nil {
		t.Fatal(err)
	}
	if len(pairs) != 1 || pairs[0].FlowCount != 144 || pairs[0].TxBytes != 144*7 {
		t.Fatalf("pairs = %+v, want 144 flows", pairs)
	}
}
