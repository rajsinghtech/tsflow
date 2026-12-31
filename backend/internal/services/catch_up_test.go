package services

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rajsinghtech/tsflow/backend/internal/config"
	"github.com/rajsinghtech/tsflow/backend/internal/database"
)

// memBlobs is an in-memory object store that records reads.
type memBlobs struct {
	mu     sync.Mutex
	bodies map[string][]byte
	errs   map[string]error
	opened []string
	onOpen func(key string)
}

func (m *memBlobs) List(_ context.Context, prefix string) ([]blobObject, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []blobObject
	for key, body := range m.bodies {
		if strings.HasPrefix(key, prefix) {
			out = append(out, blobObject{Key: key, Size: int64(len(body))})
		}
	}
	return out, nil
}

func (m *memBlobs) Open(_ context.Context, key string) (io.ReadCloser, error) {
	if m.onOpen != nil {
		m.onOpen(key)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.opened = append(m.opened, key)
	if err := m.errs[key]; err != nil {
		return nil, err
	}
	return io.NopCloser(bytes.NewReader(m.bodies[key])), nil
}

func (m *memBlobs) put(t *testing.T, at time.Time) string {
	t.Helper()
	key := "network/" + at.UTC().Format("2006/01/02/2006-01-02-15-04-05") + ".ndjson"
	object := testFlowObjectAt(t, key, "node-a", at, 7, false)
	m.mu.Lock()
	defer m.mu.Unlock()
	m.bodies[key] = object.body
	return key
}

func (m *memBlobs) reads() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.opened...)
}

// newBacklog returns n objects one minute apart, starting at from.
func newBacklog(t *testing.T, from time.Time, n, maxObjects int) (*memBlobs, []string, *Poller, *objectStoreTestDB) {
	t.Helper()
	blobs := &memBlobs{bodies: map[string][]byte{}, errs: map[string]error{}}
	keys := make([]string, n)
	for i := range keys {
		keys[i] = blobs.put(t, from.Add(time.Duration(i)*time.Minute))
	}
	source := &ObjectStoreSource{
		cfg:   ObjectStoreConfig{Bucket: "bucket", Prefix: "network", Lookback: 15 * time.Minute, MaxObjects: maxObjects},
		blobs: blobs,
	}
	poller, db := newObjectStoreTestPoller(t, source, maxObjects)
	return blobs, keys, poller, db
}

func ingestedCount(t *testing.T, db *objectStoreTestDB, keys []string) int {
	t.Helper()
	n := 0
	for _, key := range keys {
		seen, err := db.store.IsObjectIngested(context.Background(), database.DefaultTailnetID, key)
		if err != nil {
			t.Fatal(err)
		}
		if seen {
			n++
		}
	}
	return n
}

func waitFor(t *testing.T, what string, done func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !done() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestPollerDrainsBacklogWithoutWaitingForNextTick(t *testing.T) {
	from := time.Now().UTC().Add(-50 * time.Minute).Truncate(time.Minute)
	blobs, keys, poller, db := newBacklog(t, from, 20, 4)
	polls := make(chan error, 20)
	poller.SetPollObserver(func(_ time.Duration, err error) { polls <- err })
	if err := poller.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer poller.Stop()

	waitFor(t, "the whole backlog", func() bool { return ingestedCount(t, db, keys) == len(keys) })
	waitFor(t, "five polls", func() bool { return len(polls) == 5 })
	time.Sleep(50 * time.Millisecond)
	if got := len(polls); got != 5 {
		t.Fatalf("polls = %d, want 5 and then a wait for the next tick", got)
	}
	if got := blobs.reads()[:4]; strings.Join(got, ",") != strings.Join([]string{keys[18], keys[19], keys[0], keys[1]}, ",") {
		t.Fatalf("first batch read %v, want the newest objects first", got)
	}
}

func TestCatchUpStopsWhenNoProgressOrStoreFails(t *testing.T) {
	from := time.Now().UTC().Add(-50 * time.Minute).Truncate(time.Minute)
	ctx := context.Background()

	blobs, keys, poller, _ := newBacklog(t, from, 10, 4)
	for _, key := range keys {
		blobs.bodies[key] = []byte("{malformed\n")
	}
	if err := poller.poll(ctx); err == nil {
		t.Fatal("expected a read error")
	}
	if poller.catchUp.wanted {
		t.Fatal("catch-up wanted after a poll that ingested nothing")
	}

	blobs, keys, poller, _ = newBacklog(t, from, 10, 4)
	blobs.errs[keys[0]] = errors.New("slow down")
	if err := poller.poll(ctx); err == nil {
		t.Fatal("expected a read error")
	}
	if poller.catchUp.wanted {
		t.Fatal("catch-up wanted after a transient store error")
	}
}

func TestCatchUpPassesCorruptObjectWithoutSpendingItsRetries(t *testing.T) {
	from := time.Now().UTC().Add(-50 * time.Minute).Truncate(time.Minute)
	blobs, keys, poller, db := newBacklog(t, from, 20, 4)
	blobs.bodies[keys[0]] = []byte("{malformed\n")
	ctx := context.Background()

	if err := poller.poll(ctx); err == nil {
		t.Fatal("expected a read error")
	}
	for i := 0; i < 10 && poller.catchUpSlot() != nil; i++ {
		poller.catchUpSlot() <- struct{}{}
		poller.pollCatchUp(func() { _ = poller.poll(ctx) })
	}
	if got := ingestedCount(t, db, keys[1:]); got != len(keys)-1 {
		t.Fatalf("ingested %d of %d readable objects", got, len(keys)-1)
	}
	if got := poller.objectStore.readFailures[keys[0]]; got != 1 {
		t.Fatalf("counted %d failures for the corrupt object, want 1", got)
	}
}

func TestCatchUpWaitsForSharedSlot(t *testing.T) {
	from := time.Now().UTC().Add(-50 * time.Minute).Truncate(time.Minute)
	_, keys, poller, db := newBacklog(t, from, 12, 4)
	poller.catchUpSlots = make(chan struct{}, 1)
	poller.catchUpSlots <- struct{}{} // another tailnet is catching up
	polled := make(chan struct{}, 10)
	poller.SetPollObserver(func(time.Duration, error) { polled <- struct{}{} })
	if err := poller.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer poller.Stop()

	<-polled
	time.Sleep(50 * time.Millisecond)
	if got := ingestedCount(t, db, keys); got != 4 {
		t.Fatalf("ingested %d objects while the slot was taken, want 4", got)
	}
	<-poller.catchUpSlots
	waitFor(t, "the whole backlog", func() bool { return ingestedCount(t, db, keys) == len(keys) })
	poller.Stop()
	if len(poller.catchUpSlots) != 0 {
		t.Fatal("catch-up slot was not released")
	}
}

func TestRegistrySharesCatchUpSlots(t *testing.T) {
	specs := []config.TailnetSpec{{ID: "one", Name: "one", APIURL: "http://127.0.0.1:1"}, {ID: "two", Name: "two", APIURL: "http://127.0.0.1:1"}}
	registry, err := NewRegistry(context.Background(), specs, newRegistryStore(t), DefaultPollerConfig())
	if err != nil {
		t.Fatal(err)
	}
	list := registry.List()
	if list[0].Poller.catchUpSlots == nil || list[0].Poller.catchUpSlots != list[1].Poller.catchUpSlots {
		t.Fatal("tailnets do not share one catch-up limit")
	}
}

func TestObjectStoreCatchUpStartsAtRetention(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Minute)
	blobs, _, poller, db := newBacklog(t, now, 0, 100)
	poller.config.Retention = 2 * time.Hour
	expired := blobs.put(t, now.Add(-5*24*time.Hour))
	inLookback := blobs.put(t, now.Add(-2*time.Hour-5*time.Minute))
	kept := blobs.put(t, now.Add(-time.Hour))
	ctx := context.Background()
	if err := db.store.UpdatePollState(ctx, database.DefaultTailnetID, now.Add(-6*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := poller.poll(ctx); err != nil {
		t.Fatal(err)
	}
	if got := blobs.reads(); len(got) != 1 || got[0] != kept {
		t.Fatalf("read %v, want only %s (not %s or %s)", got, kept, expired, inLookback)
	}
}

func TestLiveShareCoversArrivals(t *testing.T) {
	for _, tc := range []struct{ max, arrivals, want int }{
		{12, 0, 6}, {12, 3, 6}, {12, 8, 8}, {12, 40, 11}, {1, 5, 0}, {2, 5, 1},
	} {
		if got := liveObjectShare(tc.max, tc.arrivals); got != tc.want {
			t.Errorf("liveObjectShare(%d, %d) = %d, want %d", tc.max, tc.arrivals, got, tc.want)
		}
	}

	base := time.Date(2026, 5, 8, 0, 0, 0, 0, time.UTC)
	blobs, _, poller, db := newBacklog(t, base, 100, 12)
	ctx := context.Background()
	end := base.Add(100 * time.Minute)
	if err := poller.pollObjectStore(ctx, base, end); err != nil {
		t.Fatal(err)
	}
	var arrived []string
	for cycle := 0; cycle < 6; cycle++ {
		for i := 0; i < 8; i++ {
			arrived = append(arrived, blobs.put(t, end.Add(time.Duration(i)*time.Minute)))
		}
		end = end.Add(8 * time.Minute)
		state, err := db.store.GetPollState(ctx, database.DefaultTailnetID)
		if err != nil {
			t.Fatal(err)
		}
		if err := poller.pollObjectStore(ctx, state.LastPollEnd, end); err != nil {
			t.Fatal(err)
		}
		if got := ingestedCount(t, db, arrived); got != len(arrived) {
			t.Fatalf("cycle %d: ingested %d of %d arrivals", cycle, got, len(arrived))
		}
	}
}

func TestOlderObjectsKeepNewerDeviceMetadata(t *testing.T) {
	base := time.Date(2026, 5, 8, 0, 0, 0, 0, time.UTC)
	blobs, keys, poller, db := newBacklog(t, base, 12, 4)
	for i, key := range keys {
		name := "old-name"
		if i >= 10 {
			name = "new-name"
		}
		blobs.bodies[key] = []byte(`{"nodeId":"n1","start":"2026-05-08T00:00:00Z","srcNode":{"nodeId":"n1","name":"` + name + `.example.ts.net","tags":["tag:` + name + `"]},` +
			`"dstNodes":[{"nodeId":"only-` + strconv.Itoa(i) + `","name":"peer.example.ts.net"}]}`)
	}
	ctx := context.Background()
	end := base.Add(time.Hour)
	for i := 0; i < 3; i++ {
		if err := poller.pollObjectStore(ctx, base, end); err != nil {
			t.Fatal(err)
		}
		nodes, err := db.store.GetNodeMetadata(ctx, database.DefaultTailnetID)
		if err != nil {
			t.Fatal(err)
		}
		if len(nodes) != 1+4*(i+1) {
			t.Fatalf("poll %d stored %d nodes, want every node seen", i, len(nodes))
		}
		for _, n := range nodes {
			if n.NodeID == "n1" && (n.Hostname != "new-name" || len(n.Tags) != 1 || n.Tags[0] != "tag:new-name") {
				t.Fatalf("poll %d: node = %+v, want the newest metadata", i, n)
			}
		}
	}
}
