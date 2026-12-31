package services

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/rajsinghtech/tsflow/backend/internal/config"
	"github.com/rajsinghtech/tsflow/backend/internal/database"
)

// spacedBacklog returns n objects five minutes apart ending near now.
func spacedBacklog(t *testing.T, n, maxObjects int) (*memBlobs, []string, time.Time, *Poller) {
	t.Helper()
	blobs, _, poller, _ := newBacklog(t, time.Now(), 0, maxObjects)
	from := time.Now().UTC().Truncate(time.Minute).Add(-time.Duration(n) * 5 * time.Minute)
	keys := make([]string, n)
	for i := range keys {
		keys[i] = blobs.put(t, from.Add(time.Duration(i)*5*time.Minute))
	}
	poller.config.InitialBackfill = time.Since(from) + time.Minute
	return blobs, keys, from, poller
}

func TestIngestProgressReportsBacklogGap(t *testing.T) {
	blobs, keys, from, poller := spacedBacklog(t, 60, 20)
	at := func(i int) time.Time { return from.Add(time.Duration(i) * 5 * time.Minute) }
	ctx := context.Background()

	var during IngestProgress
	blobs.onOpen = func(key string) {
		if key == keys[0] {
			during = poller.IngestProgress()
		}
	}
	if err := poller.poll(ctx); err != nil {
		t.Fatal(err)
	}
	if during.PendingObjects != 50 || during.Unfilled == nil || !during.Unfilled.Start.Equal(at(-1)) || !during.Unfilled.End.Equal(at(50)) {
		t.Fatalf("progress during the batch = %+v %+v, want 50 objects from %v to %v", during, during.Unfilled, at(-1), at(50))
	}

	got := poller.IngestProgress()
	want := TimeSpan{Start: at(9), End: at(50)}
	if got.PendingObjects != 40 || got.Unfilled == nil || *got.Unfilled != want || !got.Cursor.Equal(at(10)) {
		t.Fatalf("progress = %+v %+v, want 40 objects in %v and cursor %v", got, got.Unfilled, want, at(10))
	}
	stats := poller.Stats()
	if stats["pendingObjects"] != 40 || stats["unfilled"] != want || stats["cursor"] != at(10) {
		t.Fatalf("stats = %v", stats)
	}

	// A fresh arrival read in the next batch does not stretch the gap.
	fresh := blobs.put(t, at(59).Add(time.Minute))
	blobs.onOpen = func(key string) {
		if key == fresh {
			during = poller.IngestProgress()
		}
	}
	if err := poller.poll(ctx); err != nil {
		t.Fatal(err)
	}
	if during.Unfilled == nil || during.Unfilled.End.After(at(50)) {
		t.Fatalf("gap during the second batch = %+v, want it to end by %v", during.Unfilled, at(50))
	}

	for i := 0; i < 3; i++ {
		if err := poller.poll(ctx); err != nil {
			t.Fatal(err)
		}
	}
	got = poller.IngestProgress()
	if got.PendingObjects != 0 || got.Unfilled != nil {
		t.Fatalf("progress after catch-up = %+v", got)
	}
	if _, ok := poller.Stats()["unfilled"]; ok {
		t.Fatal("stats still report an unfilled span")
	}
}

func TestIngestProgressIgnoresNormalArrivals(t *testing.T) {
	blobs, _, _, poller := spacedBacklog(t, 2, 20)
	var during IngestProgress
	blobs.onOpen = func(string) { during = poller.IngestProgress() }
	if err := poller.poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if during.Unfilled != nil || during.PendingObjects != 0 {
		t.Fatalf("progress during a normal poll = %+v", during)
	}
}

func TestIngestProgressReportsUnreadableObject(t *testing.T) {
	blobs, keys, from, poller := spacedBacklog(t, 4, 20)
	blobs.bodies[keys[1]] = []byte("{malformed\n")
	if err := poller.poll(context.Background()); err == nil {
		t.Fatal("expected a read error")
	}
	got := poller.IngestProgress()
	if got.PendingObjects != 1 || got.Unfilled == nil || !got.Unfilled.Start.Equal(from) || !got.Unfilled.End.Equal(from.Add(10*time.Minute)) {
		t.Fatalf("progress = %+v %+v", got, got.Unfilled)
	}
}

func TestIngestProgressKnownBeforeFirstPoll(t *testing.T) {
	_, _, poller, db := newBacklog(t, time.Now(), 0, 10)
	cursor := time.Now().UTC().Add(-6 * time.Hour).Truncate(time.Second)
	ctx := context.Background()
	if err := db.store.UpdatePollState(ctx, database.DefaultTailnetID, cursor); err != nil {
		t.Fatal(err)
	}
	poller.seedIngest(ctx)
	got := poller.IngestProgress()
	if !got.Cursor.Equal(cursor) || got.Unfilled == nil || !got.Unfilled.Start.Equal(cursor) {
		t.Fatalf("progress before the first poll = %+v", got)
	}
	// A quiet source that was examined has nothing missing.
	if err := poller.poll(ctx); err != nil {
		t.Fatal(err)
	}
	if got := poller.IngestProgress(); got.Unfilled != nil {
		t.Fatalf("progress after an empty listing = %+v", got.Unfilled)
	}
}

func TestIngestProgressFollowsAPIBackfill(t *testing.T) {
	cursor := time.Now().UTC().Add(-3 * time.Hour).Truncate(time.Second)
	stop := cursor.Add(maxPollChunk)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("start") == stop.Format(time.RFC3339) {
			http.Error(w, "upstream failure", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"logs":[]}`))
	}))
	defer server.Close()
	store := newRegistryStore(t)
	ctx := context.Background()
	if err := store.UpdatePollState(ctx, database.DefaultTailnetID, cursor); err != nil {
		t.Fatal(err)
	}
	poller := NewPoller(NewTailscaleService(&config.Config{TailscaleAPIURL: server.URL, TailscaleTailnet: "example.com"}), store, DefaultPollerConfig())
	poller.seedIngest(ctx)
	if err := poller.poll(ctx); err == nil {
		t.Fatal("expected the second chunk to fail")
	}
	got := poller.IngestProgress()
	if !got.Cursor.Equal(stop) || got.Unfilled == nil || !got.Unfilled.Start.Equal(stop) {
		t.Fatalf("progress = %+v %+v, want unfilled from %v", got, got.Unfilled, stop)
	}
	if !got.Missing(stop.Add(time.Minute), stop.Add(time.Hour)) || got.Missing(cursor, stop) {
		t.Fatalf("Missing disagrees with %+v", got.Unfilled)
	}
}
